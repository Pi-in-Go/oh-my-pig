package files

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/dirs"
)

// upstream: packages/coding-agent/src/tools/read.ts (SQLite, video, 7z/rar readers)

var (
	sqliteMagic = []byte("SQLite format 3\x00")
	sevenZMagic = []byte{'7', 'z', 0xBC, 0xAF, 0x27, 0x1C}
	rarMagic    = []byte{'R', 'a', 'r', '!', 0x1A, 0x07}
)

var videoExtensions = map[string]bool{
	".mp4": true, ".mov": true, ".mkv": true, ".webm": true,
	".avi": true, ".m4v": true, ".flv": true, ".wmv": true, ".ts": true,
}

func isSQLiteFile(absPath string, header []byte) bool {
	if len(header) >= len(sqliteMagic) && bytes.Equal(header[:len(sqliteMagic)], sqliteMagic) {
		return true
	}
	ext := strings.ToLower(filepath.Ext(absPath))
	return ext == ".sqlite" || ext == ".sqlite3" || ext == ".db"
}

func isVideoFile(absPath string) bool {
	return videoExtensions[strings.ToLower(filepath.Ext(absPath))]
}

func isSevenZOrRarFile(absPath string, header []byte) string {
	ext := strings.ToLower(filepath.Ext(absPath))
	if ext == ".7z" || (len(header) >= len(sevenZMagic) && bytes.Equal(header[:len(sevenZMagic)], sevenZMagic)) {
		return "7z"
	}
	if ext == ".rar" || (len(header) >= len(rarMagic) && bytes.Equal(header[:len(rarMagic)], rarMagic)) {
		return "rar"
	}
	return ""
}

// readSQLiteFile inspects a SQLite database via `sqlite3` CLI (tables/schema
// listing or optional `:table` / `:sql:...` selector).
func readSQLiteFile(ctx context.Context, absPath, displayPath string, selStr string, fileSize int64, suffixRes *SuffixResolution) (sdk.ToolResult, error) {
	bin, err := exec.LookPath("sqlite3")
	if err != nil {
		return sdk.ToolResult{
			Content: prependSuffixResolutionNotice(fmt.Sprintf("[SQLite database '%s' (%s); `sqlite3` CLI not found on PATH]", displayPath, formatBytes(fileSize)), suffixRes),
			Details: map[string]any{"resolvedPath": dirs.StandardizeMacOSPath(absPath), "format": "sqlite"},
		}, nil
	}
	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	sel := strings.TrimPrefix(strings.TrimSpace(selStr), ":")
	var sqlQuery string
	var modeArgs []string
	if strings.HasPrefix(strings.ToLower(sel), "sql:") {
		sqlQuery = strings.TrimSpace(sel[4:])
		modeArgs = []string{"-readonly", "-header", "-column"}
	} else if sel != "" && !strings.HasPrefix(sel, "raw") && !isNumericSelector(sel) {
		// Table name preview (first 50 rows).
		safeTable := strings.ReplaceAll(sel, `"`, `""`)
		sqlQuery = fmt.Sprintf(`SELECT * FROM "%s" LIMIT 50;`, safeTable)
		modeArgs = []string{"-readonly", "-header", "-column"}
	} else {
		// Schema overview: tables + row counts + CREATE statements.
		sqlQuery = `SELECT type, name, sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY type, name;`
		modeArgs = []string{"-readonly", "-json"}
	}

	args := append(modeArgs, absPath, sqlQuery)
	cmd := exec.CommandContext(tctx, bin, args...)
	out, runErr := cmd.CombinedOutput()
	if runErr != nil {
		return sdk.ToolResult{}, fmt.Errorf("sqlite3 query failed on '%s': %s", displayPath, strings.TrimSpace(string(out)))
	}

	var rendered string
	if sqlQuery == `SELECT type, name, sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY type, name;` {
		var rows []struct {
			Type string `json:"type"`
			Name string `json:"name"`
			SQL  string `json:"sql"`
		}
		if json.Unmarshal(out, &rows) == nil {
			var b strings.Builder
			fmt.Fprintf(&b, "SQLite database: %s (%s, %d schema object(s))\n", displayPath, formatBytes(fileSize), len(rows))
			for _, r := range rows {
				fmt.Fprintf(&b, "\n-- %s %s\n%s;\n", r.Type, r.Name, strings.TrimSuffix(strings.TrimSpace(r.SQL), ";"))
			}
			rendered = b.String()
		} else {
			rendered = strings.TrimSpace(string(out))
		}
	} else {
		rendered = strings.TrimSpace(string(out))
		if rendered == "" {
			rendered = "(0 rows)"
		}
	}

	details := map[string]any{
		"resolvedPath": dirs.StandardizeMacOSPath(absPath),
		"format":       "sqlite",
		"fileSize":     fileSize,
	}
	if suffixRes != nil {
		details["suffixResolution"] = suffixRes.toMap()
	}
	setMetaSource(details, "path", absPath)
	return sdk.ToolResult{
		Content: prependSuffixResolutionNotice(rendered, suffixRes),
		Details: details,
	}, nil
}

func isNumericSelector(s string) bool {
	if s == "" {
		return false
	}
	c := s[0]
	return (c >= '0' && c <= '9') || c == '-'
}

// readVideoFile extracts video container/stream metadata via `ffprobe` when available.
func readVideoFile(ctx context.Context, absPath, displayPath string, fileSize int64, suffixRes *SuffixResolution) (sdk.ToolResult, error) {
	bin, err := exec.LookPath("ffprobe")
	if err != nil {
		return sdk.ToolResult{
			Content: prependSuffixResolutionNotice(fmt.Sprintf("[Video file '%s' (%s); `ffprobe` not found on PATH]", displayPath, formatBytes(fileSize)), suffixRes),
			Details: map[string]any{"resolvedPath": dirs.StandardizeMacOSPath(absPath), "format": "video", "fileSize": fileSize},
		}, nil
	}
	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(tctx, bin, "-v", "quiet", "-print_format", "json", "-show_format", "-show_streams", absPath)
	out, runErr := cmd.Output()
	if runErr != nil {
		return sdk.ToolResult{
			Content: prependSuffixResolutionNotice(fmt.Sprintf("[Video file '%s' (%s); ffprobe failed: %v]", displayPath, formatBytes(fileSize), runErr), suffixRes),
			Details: map[string]any{"resolvedPath": dirs.StandardizeMacOSPath(absPath), "format": "video", "fileSize": fileSize},
		}, nil
	}
	var probe struct {
		Format struct {
			FormatName string `json:"format_name"`
			Duration   string `json:"duration"`
			BitRate    string `json:"bit_rate"`
		} `json:"format"`
		Streams []struct {
			CodecType  string `json:"codec_type"`
			CodecName  string `json:"codec_name"`
			Width      int    `json:"width"`
			Height     int    `json:"height"`
			RFrameRate string `json:"r_frame_rate"`
			SampleRate string `json:"sample_rate"`
			Channels   int    `json:"channels"`
		} `json:"streams"`
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Video file: %s (%s)\n", displayPath, formatBytes(fileSize))
	if json.Unmarshal(out, &probe) == nil {
		if probe.Format.FormatName != "" {
			fmt.Fprintf(&b, "Format: %s", probe.Format.FormatName)
			if d, err := strconv.ParseFloat(probe.Format.Duration, 64); err == nil && d > 0 {
				fmt.Fprintf(&b, ", duration: %.2fs", d)
			}
			b.WriteByte('\n')
		}
		for i, st := range probe.Streams {
			switch st.CodecType {
			case "video":
				fmt.Fprintf(&b, "Stream #%d [video]: %s %dx%d (%s fps)\n", i, st.CodecName, st.Width, st.Height, st.RFrameRate)
			case "audio":
				fmt.Fprintf(&b, "Stream #%d [audio]: %s %sHz %dch\n", i, st.CodecName, st.SampleRate, st.Channels)
			default:
				fmt.Fprintf(&b, "Stream #%d [%s]: %s\n", i, st.CodecType, st.CodecName)
			}
		}
	}
	details := map[string]any{
		"resolvedPath": dirs.StandardizeMacOSPath(absPath),
		"format":       "video",
		"fileSize":     fileSize,
	}
	if suffixRes != nil {
		details["suffixResolution"] = suffixRes.toMap()
	}
	setMetaSource(details, "path", absPath)
	return sdk.ToolResult{
		Content: prependSuffixResolutionNotice(strings.TrimSpace(b.String()), suffixRes),
		Details: details,
	}, nil
}

// readSevenZOrRarListing lists entries of a .7z or .rar archive via `7z`/`7zz`/`unrar`/`bsdtar`.
func readSevenZOrRarListing(ctx context.Context, absPath, displayPath, kind string, fileSize int64, suffixRes *SuffixResolution) (sdk.ToolResult, error) {
	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	switch kind {
	case "7z":
		for _, cand := range []string{"7zz", "7z", "7za", "bsdtar"} {
			if p, err := exec.LookPath(cand); err == nil {
				if cand == "bsdtar" {
					cmd = exec.CommandContext(tctx, p, "-tf", absPath)
				} else {
					cmd = exec.CommandContext(tctx, p, "l", "-ba", absPath)
				}
				break
			}
		}
	case "rar":
		for _, cand := range []string{"unrar", "rar", "7zz", "7z", "bsdtar"} {
			if p, err := exec.LookPath(cand); err == nil {
				switch cand {
				case "unrar", "rar":
					cmd = exec.CommandContext(tctx, p, "lb", absPath)
				case "bsdtar":
					cmd = exec.CommandContext(tctx, p, "-tf", absPath)
				default:
					cmd = exec.CommandContext(tctx, p, "l", "-ba", absPath)
				}
				break
			}
		}
	}
	if cmd == nil {
		return sdk.ToolResult{
			Content: prependSuffixResolutionNotice(fmt.Sprintf("[%s archive '%s' (%s); no compatible archive CLI (`7z`/`7zz`/`unrar`/`bsdtar`) found on PATH]", strings.ToUpper(kind), displayPath, formatBytes(fileSize)), suffixRes),
			Details: map[string]any{"resolvedPath": dirs.StandardizeMacOSPath(absPath), "format": kind, "fileSize": fileSize},
		}, nil
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return sdk.ToolResult{}, fmt.Errorf("failed to list %s archive '%s': %s", kind, displayPath, strings.TrimSpace(string(out)))
	}
	rendered := fmt.Sprintf("Archive: %s (%s, %s)\n%s", displayPath, kind, formatBytes(fileSize), strings.TrimSpace(string(out)))
	details := map[string]any{
		"resolvedPath": dirs.StandardizeMacOSPath(absPath),
		"format":       kind,
		"fileSize":     fileSize,
	}
	if suffixRes != nil {
		details["suffixResolution"] = suffixRes.toMap()
	}
	setMetaSource(details, "path", absPath)
	return sdk.ToolResult{
		Content: prependSuffixResolutionNotice(rendered, suffixRes),
		Details: details,
	}, nil
}

// extractSevenZOrRarMember extracts a single member's bytes from a .7z or .rar archive.
func extractSevenZOrRarMember(archiveAbs, memberPath, kind string) ([]byte, error) {
	tctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	norm := strings.TrimPrefix(strings.ReplaceAll(memberPath, "\\", "/"), "/")
	var cmd *exec.Cmd
	switch kind {
	case "7z":
		for _, cand := range []string{"7zz", "7z", "7za", "bsdtar"} {
			if p, err := exec.LookPath(cand); err == nil {
				if cand == "bsdtar" {
					cmd = exec.CommandContext(tctx, p, "-xOf", archiveAbs, norm)
				} else {
					cmd = exec.CommandContext(tctx, p, "e", "-so", archiveAbs, norm)
				}
				break
			}
		}
	case "rar":
		for _, cand := range []string{"unrar", "rar", "7zz", "7z", "bsdtar"} {
			if p, err := exec.LookPath(cand); err == nil {
				switch cand {
				case "unrar", "rar":
					cmd = exec.CommandContext(tctx, p, "p", "-inul", archiveAbs, norm)
				case "bsdtar":
					cmd = exec.CommandContext(tctx, p, "-xOf", archiveAbs, norm)
				default:
					cmd = exec.CommandContext(tctx, p, "e", "-so", archiveAbs, norm)
				}
				break
			}
		}
	}
	if cmd == nil {
		return nil, fmt.Errorf("no %s extraction CLI found on PATH", kind)
	}
	return cmd.Output()
}
