package skillshare

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	tarBlock     = 512
	tarNameMax   = 100
	tarPrefixMax = 155
	// TarPathMax is the longest path the ustar name + prefix fields can carry.
	TarPathMax = 255
)

// TarEntry is one regular file inside a Skillshare tar archive.
// upstream: packages/coding-agent/src/skillshare/tar.ts:17-22
type TarEntry struct {
	Path       string
	Content    []byte
	Executable bool
}

// AssertTarPath returns an error when p is not a safe, normalized, relative POSIX path.
// upstream: packages/coding-agent/src/skillshare/tar.ts:34-44
func AssertTarPath(p string) error {
	if len(p) == 0 {
		return errors.New("tar: empty entry path")
	}
	if strings.ContainsRune(p, '\x00') {
		return fmt.Errorf("tar: entry path contains NUL: %q", p)
	}
	if strings.ContainsRune(p, '\\') {
		return fmt.Errorf("tar: entry path contains a backslash: %s", p)
	}
	if strings.HasPrefix(p, "/") {
		return fmt.Errorf("tar: absolute entry path: %s", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("tar: entry path is not normalized: %s", p)
		}
	}
	return nil
}

func splitTarPath(p string) (name, prefix []byte, err error) {
	b := []byte(p)
	if len(b) <= tarNameMax {
		return b, nil, nil
	}
	if len(b) > TarPathMax {
		return nil, nil, fmt.Errorf("tar: path exceeds %d bytes: %s", TarPathMax, p)
	}
	for slash := len(b) - tarNameMax - 1; slash <= tarPrefixMax && slash < len(b); slash++ {
		if slash > 0 && b[slash] == '/' {
			return b[slash+1:], b[:slash], nil
		}
	}
	return nil, nil, fmt.Errorf("tar: path cannot be split into ustar prefix/name fields: %s", p)
}

func writeTarOctal(header []byte, offset, width, value int) error {
	maxVal := 1 << (3 * (width - 1))
	if value < 0 || value >= maxVal {
		return fmt.Errorf("tar: value %d does not fit a %d-byte field", value, width)
	}
	digits := fmt.Sprintf("%0*o", width-1, value)
	copy(header[offset:offset+width-1], digits)
	header[offset+width-1] = 0
	return nil
}

func tarChecksum(header []byte) int {
	sum := 0
	for i := 0; i < tarBlock; i++ {
		if i >= 148 && i < 156 {
			sum += 0x20
		} else {
			sum += int(header[i])
		}
	}
	return sum
}

// WriteTar serializes entries to an uncompressed deterministic POSIX ustar archive.
// upstream: packages/coding-agent/src/skillshare/tar.ts:83-122
func WriteTar(entries []TarEntry) ([]byte, error) {
	sorted := make([]TarEntry, len(entries))
	for i, e := range entries {
		if err := AssertTarPath(e.Path); err != nil {
			return nil, err
		}
		sorted[i] = e
	}
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].Path < sorted[j].Path
	})

	total := tarBlock * 2
	for i, e := range sorted {
		if i > 0 && sorted[i-1].Path == e.Path {
			return nil, fmt.Errorf("tar: duplicate entry path: %s", e.Path)
		}
		blocks := (len(e.Content) + tarBlock - 1) / tarBlock
		total += tarBlock + blocks*tarBlock
	}

	out := make([]byte, total)
	offset := 0
	for _, e := range sorted {
		header := out[offset : offset+tarBlock]
		name, prefix, err := splitTarPath(e.Path)
		if err != nil {
			return nil, err
		}
		copy(header[0:tarNameMax], name)
		mode := 0o644
		if e.Executable {
			mode = 0o755
		}
		if err := writeTarOctal(header, 100, 8, mode); err != nil {
			return nil, err
		}
		_ = writeTarOctal(header, 108, 8, 0)
		_ = writeTarOctal(header, 116, 8, 0)
		if err := writeTarOctal(header, 124, 12, len(e.Content)); err != nil {
			return nil, err
		}
		_ = writeTarOctal(header, 136, 12, 0)
		header[156] = '0'
		copy(header[257:263], "ustar\x00")
		copy(header[263:265], "00")
		if len(prefix) > 0 {
			copy(header[345:345+tarPrefixMax], prefix)
		}
		sum := fmt.Sprintf("%06o", tarChecksum(header))
		copy(header[148:154], sum)
		header[154] = 0
		header[155] = 0x20
		offset += tarBlock
		copy(out[offset:], e.Content)
		blocks := (len(e.Content) + tarBlock - 1) / tarBlock
		offset += blocks * tarBlock
	}
	return out, nil
}

// WriteTarGz serializes entries to a deterministic gzipped tar archive with RFC 1952 OS byte pinned to 255.
// upstream: packages/coding-agent/src/skillshare/pack.ts:352-355
func WriteTarGz(entries []TarEntry) ([]byte, error) {
	raw, err := WriteTar(entries)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		_ = gz.Close()
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if len(out) > 9 {
		out[9] = 255
	}
	return out, nil
}

func readTarString(block []byte, offset, width int) (string, error) {
	field := block[offset : offset+width]
	if end := bytes.IndexByte(field, 0); end >= 0 {
		field = field[:end]
	}
	if !utf8.Valid(field) {
		return "", errors.New("tar: invalid UTF-8 string in header")
	}
	return string(field), nil
}

func readTarOctal(block []byte, offset, width int, label string) (int, error) {
	field := block[offset : offset+width]
	if len(field) > 0 && (field[0]&0x80) != 0 {
		return 0, fmt.Errorf("tar: base-256 %s fields are not supported", label)
	}
	if end := bytes.IndexByte(field, 0); end >= 0 {
		field = field[:end]
	}
	text := strings.TrimSpace(string(field))
	if text == "" {
		return 0, nil
	}
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '7' {
			return 0, fmt.Errorf("tar: invalid %s field %q", label, text)
		}
	}
	val, err := strconv.ParseInt(text, 8, 64)
	if err != nil {
		return 0, fmt.Errorf("tar: invalid %s field %q: %w", label, text, err)
	}
	return int(val), nil
}

func isZeroBlock(block []byte) bool {
	for _, b := range block {
		if b != 0 {
			return false
		}
	}
	return true
}

func parsePAXPath(body []byte) (string, bool, error) {
	var p string
	var has bool
	offset := 0
	for offset < len(body) {
		if body[offset] == 0 {
			break
		}
		space := bytes.IndexByte(body[offset:], ' ')
		if space < 0 {
			return "", false, errors.New("tar: malformed PAX record")
		}
		space += offset
		lengthStr := string(body[offset:space])
		length, err := strconv.Atoi(lengthStr)
		if err != nil || length <= space-offset+1 || offset+length > len(body) {
			return "", false, errors.New("tar: malformed PAX record length")
		}
		recordBytes := body[space+1 : offset+length-1]
		if !utf8.Valid(recordBytes) {
			return "", false, errors.New("tar: invalid UTF-8 in PAX record")
		}
		record := string(recordBytes)
		eq := strings.IndexByte(record, '=')
		if eq < 0 {
			return "", false, errors.New("tar: malformed PAX record")
		}
		if record[:eq] == "path" {
			p = record[eq+1:]
			has = true
		}
		offset += length
	}
	return p, has, nil
}

func normalizeTarReadPath(raw string) (string, error) {
	p := raw
	for strings.HasPrefix(p, "./") {
		p = p[2:]
	}
	if err := AssertTarPath(p); err != nil {
		return "", err
	}
	return p, nil
}

// ReadTar parses an uncompressed tar archive into validated regular-file entries.
// Directories are skipped; symlinks, hard links, non-regular entries, checksum
// mismatches, path traversal, absolute paths, and duplicates are rejected.
// upstream: packages/coding-agent/src/skillshare/tar.ts:178-232
func ReadTar(data []byte) ([]TarEntry, error) {
	var entries []TarEntry
	seen := make(map[string]struct{})
	offset := 0
	var pendingPath string
	hasPendingPath := false

	for offset+tarBlock <= len(data) {
		header := data[offset : offset+tarBlock]
		if isZeroBlock(header) {
			break
		}
		stored, err := readTarOctal(header, 148, 8, "checksum")
		if err != nil {
			return nil, err
		}
		if stored != tarChecksum(header) {
			return nil, fmt.Errorf("tar: header checksum mismatch at offset %d", offset)
		}
		size, err := readTarOctal(header, 124, 12, "size")
		if err != nil {
			return nil, err
		}
		dataStart := offset + tarBlock
		dataEnd := dataStart + size
		if dataEnd > len(data) {
			return nil, errors.New("tar: truncated archive")
		}
		body := data[dataStart:dataEnd]
		blocks := (size + tarBlock - 1) / tarBlock
		offset = dataStart + blocks*tarBlock

		typ := header[156]
		if typ == 'x' {
			pax, ok, err := parsePAXPath(body)
			if err != nil {
				return nil, err
			}
			if ok {
				pendingPath = pax
				hasPendingPath = true
			}
			continue
		}
		if typ == 'g' {
			continue
		}
		if typ == 'L' {
			end := bytes.IndexByte(body, 0)
			if end >= 0 {
				body = body[:end]
			}
			if !utf8.Valid(body) {
				return nil, errors.New("tar: invalid UTF-8 in GNU long name")
			}
			pendingPath = string(body)
			hasPendingPath = true
			continue
		}

		var entryPath string
		if hasPendingPath {
			entryPath = pendingPath
			pendingPath = ""
			hasPendingPath = false
		} else {
			name, err := readTarString(header, 0, tarNameMax)
			if err != nil {
				return nil, err
			}
			magic, err := readTarString(header, 257, 6)
			if err != nil {
				return nil, err
			}
			prefix := ""
			if magic == "ustar" {
				prefix, err = readTarString(header, 345, tarPrefixMax)
				if err != nil {
					return nil, err
				}
			}
			if prefix != "" {
				entryPath = prefix + "/" + name
			} else {
				entryPath = name
			}
		}

		if typ == '5' {
			continue
		}
		if typ != '0' && typ != 0 && typ != '7' {
			var kind string
			switch typ {
			case '2':
				kind = "symlink"
			case '1':
				kind = "hard link"
			default:
				kind = fmt.Sprintf("type %q", string(typ))
			}
			return nil, fmt.Errorf("tar: unsupported entry (%s): %s", kind, entryPath)
		}
		if strings.HasSuffix(entryPath, "/") {
			return nil, fmt.Errorf("tar: file entry with directory path: %s", entryPath)
		}

		normalized, err := normalizeTarReadPath(entryPath)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[normalized]; dup {
			return nil, fmt.Errorf("tar: duplicate entry path: %s", normalized)
		}
		seen[normalized] = struct{}{}

		mode, err := readTarOctal(header, 100, 8, "mode")
		if err != nil {
			return nil, err
		}
		content := make([]byte, len(body))
		copy(content, body)
		entries = append(entries, TarEntry{
			Path:       normalized,
			Content:    content,
			Executable: (mode & 0o111) != 0,
		})
	}
	return entries, nil
}

// ReadTarGz gunzips tgz (enforcing the unpacked size limit) and parses the tar entries.
func ReadTarGz(tgz []byte) ([]TarEntry, error) {
	gz, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return nil, fmt.Errorf("tar: invalid gzip stream: %w", err)
	}
	defer gz.Close()

	// Allow generous overhead for tar headers on top of UnpackedBytes.
	maxStream := int64(SkillLimits.UnpackedBytes) + int64(SkillLimits.Files+4)*tarBlock*2
	raw, err := io.ReadAll(io.LimitReader(gz, maxStream+1))
	if err != nil {
		return nil, fmt.Errorf("tar: gzip decompression failed: %w", err)
	}
	if int64(len(raw)) > maxStream {
		return nil, fmt.Errorf("tar: unpacked archive exceeds %d bytes", SkillLimits.UnpackedBytes)
	}
	entries, err := ReadTar(raw)
	if err != nil {
		return nil, err
	}
	if len(entries) > SkillLimits.Files {
		return nil, fmt.Errorf("skill package exceeds %d files", SkillLimits.Files)
	}
	var totalBytes int
	for _, e := range entries {
		totalBytes += len(e.Content)
		if totalBytes > SkillLimits.UnpackedBytes {
			return nil, fmt.Errorf("skill package exceeds %d bytes unpacked", SkillLimits.UnpackedBytes)
		}
	}
	return entries, nil
}
