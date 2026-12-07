package secrets

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	placeholderAlphabet  = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	placeholderCodeLen   = 12
	friendlyPrefixMaxLen = 32
	// MinPlainSecretLen is the minimum length for plain obfuscation secrets.
	// upstream: packages/coding-agent/src/secrets/placeholder.ts:6 (`s$e`)
	MinPlainSecretLen = 8
)

var (
	placeholderKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	// PlaceholderRe matches internal `$$[<FRIENDLY>_]<CODE>[:<U|L|C|M>]$$` placeholders.
	// upstream: packages/coding-agent/src/secrets/placeholder.ts:249 (`js`)
	PlaceholderRe = regexp.MustCompile(`\$\$(?:[A-Z0-9]+_)?[A-Z0-9]{4,}(?::[ULCM])?\$\$`)
	// stripFriendlyRe strips `<FRIENDLY>_` from a placeholder.
	stripFriendlyRe = regexp.MustCompile(`^\$\$[A-Z0-9]+_([A-Z0-9]{4,}(?::[ULCM])?)\$\$$`)
	// partialPlaceholderTailRe matches a possibly incomplete placeholder at string end.
	partialPlaceholderTailRe = regexp.MustCompile(`(?:\$\$(?:[A-Z0-9]+_)?[A-Z0-9]*(?::[ULCM]?)?|\$)$`)
	reNonAlnum               = regexp.MustCompile(`[^A-Za-z0-9]`)
)

var (
	placeholderKeyCacheMu sync.Mutex
	placeholderKeyCache   = map[string]string{}
	ephemeralProcessKey   string
)

// RandomPlaceholderKey generates a 32-byte base64url HMAC key (43 chars).
func RandomPlaceholderKey() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// LoadOrCreatePlaceholderKey loads or atomically creates `<keyDir>/secret-placeholder.key`
// with mode 0600, retrying up to 50x10ms on concurrent creation races.
// Falls back to a process-ephemeral key if persistence fails.
// upstream: packages/coding-agent/src/secrets/index.ts:8-86 (`SXe`/`Evn`)
func LoadOrCreatePlaceholderKey(keyDir string) string {
	return LoadOrCreatePlaceholderKeyWithFallback(keyDir, "")
}

// LoadOrCreatePlaceholderKeyWithFallback loads `<keyDir>/secret-placeholder.key`;
// if absent and fallbackDir has a valid key, it returns that key read-only
// without touching fallbackDir; otherwise it atomically creates `<keyDir>/secret-placeholder.key`.
func LoadOrCreatePlaceholderKeyWithFallback(keyDir, fallbackDir string) string {
	path := filepath.Join(keyDir, "secret-placeholder.key")
	placeholderKeyCacheMu.Lock()
	if k, ok := placeholderKeyCache[path]; ok {
		placeholderKeyCacheMu.Unlock()
		return k
	}
	placeholderKeyCacheMu.Unlock()

	if k, ok := readValidPlaceholderKey(path); ok {
		cachePlaceholderKey(path, k)
		return k
	}
	if fallbackDir != "" && filepath.Clean(fallbackDir) != filepath.Clean(keyDir) {
		if k, ok := readValidPlaceholderKey(filepath.Join(fallbackDir, "secret-placeholder.key")); ok {
			cachePlaceholderKey(path, k)
			return k
		}
	}
	candidate := RandomPlaceholderKey()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_, werr := f.WriteString(candidate)
			cerr := f.Close()
			if werr == nil && cerr == nil {
				cachePlaceholderKey(path, candidate)
				return candidate
			}
		} else if errors.Is(err, os.ErrExist) {
			for i := 0; i < 50; i++ {
				if k, ok := readValidPlaceholderKey(path); ok {
					cachePlaceholderKey(path, k)
					return k
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
	}

	placeholderKeyCacheMu.Lock()
	defer placeholderKeyCacheMu.Unlock()
	if ephemeralProcessKey == "" {
		ephemeralProcessKey = RandomPlaceholderKey()
	}
	return ephemeralProcessKey
}

func readValidPlaceholderKey(path string) (string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	s := strings.TrimSpace(string(b))
	if placeholderKeyRe.MatchString(s) {
		return s, true
	}
	return "", false
}

func cachePlaceholderKey(path, key string) {
	placeholderKeyCacheMu.Lock()
	placeholderKeyCache[path] = key
	placeholderKeyCacheMu.Unlock()
}

// SanitizeFriendlyPrefix strips non-alphanumerics, uppercases, and caps at 32 chars.
// upstream: packages/coding-agent/src/secrets/placeholder.ts:16-18 (`Tie`)
func SanitizeFriendlyPrefix(name string) string {
	s := strings.ToUpper(reNonAlnum.ReplaceAllString(name, ""))
	if len(s) > friendlyPrefixMaxLen {
		s = s[:friendlyPrefixMaxLen]
	}
	return s
}

// CaseShape classifies ASCII letter casing of s: "U" (all upper), "L" (all lower),
// "C" (first letter upper, rest lower), "M" (mixed), or "" (no ASCII letters).
// upstream: packages/coding-agent/src/secrets/placeholder.ts:211-244 (`PHt`)
func CaseShape(s string) string {
	hasLetter := false
	hasUpper := false
	hasLower := false
	isCap := true
	seenLetter := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		upper := c >= 'A' && c <= 'Z'
		lower := c >= 'a' && c <= 'z'
		if !upper && !lower {
			continue
		}
		hasLetter = true
		if upper {
			hasUpper = true
			if seenLetter {
				isCap = false
			}
		} else {
			hasLower = true
			if !seenLetter {
				isCap = false
			}
		}
		seenLetter = true
	}
	if !hasLetter {
		return ""
	}
	if hasUpper && !hasLower {
		return "U"
	}
	if hasLower && !hasUpper {
		return "L"
	}
	if isCap {
		return "C"
	}
	return "M"
}

// ComputePlaceholderCode computes the 12-char base36 HMAC-SHA256 code.
// upstream: packages/coding-agent/src/secrets/placeholder.ts:185-197 (`l$e`)
func ComputePlaceholderCode(key, value string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(value))
	sum := mac.Sum(nil)
	n := binary.BigEndian.Uint64(sum[:8])
	const base = uint64(len(placeholderAlphabet))
	var out [placeholderCodeLen]byte
	for i := 0; i < placeholderCodeLen; i++ {
		out[i] = placeholderAlphabet[n%base]
		n /= base
	}
	return string(out[:])
}

// FormatPlaceholder formats `$$[<FRIENDLY>_]<CODE>[:<SHAPE>]$$`.
// upstream: packages/coding-agent/src/secrets/placeholder.ts:245-248 (`Mdt`)
func FormatPlaceholder(shape, code, friendlyPrefix string) string {
	prefix := ""
	if friendlyPrefix != "" {
		prefix = friendlyPrefix + "_"
	}
	if shape != "" {
		return fmt.Sprintf("$$%s%s:%s$$", prefix, code, shape)
	}
	return fmt.Sprintf("$$%s%s$$", prefix, code)
}

// StripFriendlyPrefix converts `$$FOO_ABCD12345678:M$$` -> `$$ABCD12345678:M$$`.
// Returns ("", false) if the placeholder has no friendly prefix.
// upstream: packages/coding-agent/src/secrets/placeholder.ts:253-256 (`hS`)
func StripFriendlyPrefix(placeholder string) (string, bool) {
	m := stripFriendlyRe.FindStringSubmatch(placeholder)
	if len(m) != 2 {
		return "", false
	}
	return "$$" + m[1] + "$$", true
}

// TrimIncompletePlaceholderTail returns the prefix of s before any trailing partial placeholder.
// upstream: packages/coding-agent/src/secrets/placeholder.ts:265-270 (`Cie`)
func TrimIncompletePlaceholderTail(s string) string {
	loc := partialPlaceholderTailRe.FindStringIndex(s)
	if loc == nil {
		return s
	}
	return s[:loc[0]]
}

// DeterministicReplace produces a same-length irreversible `ZZ...` replacement string
// that does not equal value.
// upstream: packages/coding-agent/src/secrets/replacement.ts (`_ie`, `Vxe`)
func DeterministicReplace(value string) string {
	n := len(value)
	if n == 0 {
		return ""
	}
	if n <= 2 {
		if value == strings.Repeat("Z", n) {
			return strings.Repeat("Y", n)
		}
		return strings.Repeat("Z", n)
	}
	sum := sha256.Sum256([]byte("omp-secret-replace\x00" + value))
	var b strings.Builder
	b.Grow(n)
	b.WriteString("ZZ")
	const alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	for i := 2; i < n; i++ {
		idx := (i - 2) % len(sum)
		if idx == 0 && i > 2 {
			sum = sha256.Sum256(sum[:])
		}
		b.WriteByte(alpha[int(sum[idx])%len(alpha)])
	}
	out := b.String()
	if out == value {
		last := out[len(out)-1]
		if last == 'A' {
			out = out[:len(out)-1] + "B"
		} else {
			out = out[:len(out)-1] + "A"
		}
	}
	return out
}
