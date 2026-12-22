// Package dirs holds the path spelling omp shows for directories and files.
//
// upstream: packages/utils/src/dirs.ts (standardizeMacOSPath)
package dirs

import (
	"path/filepath"
	"runtime"
	"strings"
)

const privatePrefix = "/private"

// StandardizeMacOSPath is the spelling omp prints for p on macOS: without the
// leading /private when both spellings name the same place (/private/tmp/x and
// /tmp/x), and p itself otherwise and on every other system.
//
// omp standardizes its project directory once and derives other paths from
// it, so a path below that directory that does not exist yet still carries
// the short spelling. PiG hands the extension the long spelling, so this
// function decides by the deepest ancestor of p that exists.
func StandardizeMacOSPath(p string) string {
	if runtime.GOOS != "darwin" {
		return p
	}
	return standardize(p, filepath.EvalSymlinks)
}

func standardize(p string, realpath func(string) (string, error)) string {
	if !strings.HasPrefix(p, privatePrefix+"/") {
		return p
	}
	stripped := p[len(privatePrefix):]
	long, short := p, stripped
	for {
		realLong, err := realpath(long)
		if err == nil {
			realShort, err := realpath(short)
			if err == nil && realLong == realShort {
				return stripped
			}
			return p
		}
		parent := filepath.Dir(long)
		if parent == long || parent == privatePrefix {
			return p
		}
		long, short = parent, filepath.Dir(short)
	}
}

// NormalizePathForComparison is the spelling to compare two paths by when the
// question is whether they name the same place: absolute, with symbolic links
// resolved when the path exists, and lower-cased on Windows. A path that does
// not exist (or cannot be resolved) is compared by its absolute spelling. Only
// compare the results with each other; do not show them or store them.
//
// upstream: packages/utils/src/dirs.ts (normalizePathForComparison,
// resolveEquivalentPath without throughMissing, comparablePath)
//
// Not ported: expansion of Windows 8.3 short names (omp's expandWindowsLongPath),
// so on Windows C:\PROGRA~1 and C:\Program Files compare as different.
func NormalizePathForComparison(p string) string {
	return comparablePath(p, runtime.GOOS, filepath.Abs, filepath.EvalSymlinks)
}

// SamePath reports whether a and b name the same place, as
// NormalizePathForComparison sees them: /tmp/x and /private/tmp/x are the same
// directory on macOS. omp v19.8.8 compares session working directories this way
// on resume and session switch (session/session-manager.ts, agent-session.ts),
// where it used to compare absolute spellings.
func SamePath(a, b string) bool {
	return NormalizePathForComparison(a) == NormalizePathForComparison(b)
}

func comparablePath(p, goos string, abs func(string) (string, error), realpath func(string) (string, error)) string {
	if goos == "windows" {
		p = stripWindowsExtendedLengthPrefix(p)
	}
	resolved, err := abs(p)
	if err != nil {
		resolved = filepath.Clean(p)
	}
	if real, err := realpath(resolved); err == nil {
		resolved = real
	}
	if goos == "windows" {
		return strings.ToLower(resolved)
	}
	return resolved
}

// stripWindowsExtendedLengthPrefix drops the extended-length prefix
// (`\\?\C:\x` becomes `C:\x`, `\\?\UNC\host\share` becomes `\\host\share`), so
// prefixed and plain spellings of one path agree. Other device paths
// (`\\?\Volume{...}\x`) have no plain spelling and stay as they are.
// upstream: packages/utils/src/dirs.ts (stripWindowsExtendedLengthPrefix)
func stripWindowsExtendedLengthPrefix(p string) string {
	const prefix = `\\?\`
	if !strings.HasPrefix(p, prefix) {
		return p
	}
	rest := p[len(prefix):]
	if len(rest) >= 2 && rest[1] == ':' && (rest[0]|0x20) >= 'a' && (rest[0]|0x20) <= 'z' {
		return rest
	}
	if len(rest) >= 4 && strings.EqualFold(rest[:4], `unc\`) {
		return `\\` + rest[4:]
	}
	return p
}
