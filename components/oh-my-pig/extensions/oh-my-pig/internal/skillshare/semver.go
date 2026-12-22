package skillshare

import (
	"fmt"
	"strconv"
	"strings"
)

// Semver represents a parsed SemVer 2.0.0 version.
type Semver struct {
	Major      int
	Minor      int
	Patch      int
	Prerelease []string
	Build      string
}

// ParseSemver parses a SemVer 2.0.0 version string (allowing an optional leading "v").
func ParseSemver(raw string) (Semver, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return Semver{}, false
	}
	var build string
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		build = s[idx+1:]
		if build == "" {
			return Semver{}, false
		}
		s = s[:idx]
	}
	var pre []string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		preStr := s[idx+1:]
		if preStr == "" {
			return Semver{}, false
		}
		pre = strings.Split(preStr, ".")
		for _, id := range pre {
			if id == "" || !isValidPrereleaseID(id) {
				return Semver{}, false
			}
		}
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return Semver{}, false
	}
	maj, ok1 := parseNonNegInt(parts[0])
	min, ok2 := parseNonNegInt(parts[1])
	pat, ok3 := parseNonNegInt(parts[2])
	if !ok1 || !ok2 || !ok3 {
		return Semver{}, false
	}
	return Semver{Major: maj, Minor: min, Patch: pat, Prerelease: pre, Build: build}, true
}

func isValidPrereleaseID(id string) bool {
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '-') {
			return false
		}
	}
	return true
}

func parseNonNegInt(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// CompareSemver compares two parsed SemVer versions according to SemVer 2.0.0 precedence.
// Build metadata is ignored. Returns -1, 0, or +1.
func CompareSemver(a, b Semver) int {
	if a.Major != b.Major {
		return cmpInt(a.Major, b.Major)
	}
	if a.Minor != b.Minor {
		return cmpInt(a.Minor, b.Minor)
	}
	if a.Patch != b.Patch {
		return cmpInt(a.Patch, b.Patch)
	}
	if len(a.Prerelease) == 0 && len(b.Prerelease) == 0 {
		return 0
	}
	if len(a.Prerelease) == 0 {
		return 1
	}
	if len(b.Prerelease) == 0 {
		return -1
	}
	n := len(a.Prerelease)
	if len(b.Prerelease) < n {
		n = len(b.Prerelease)
	}
	for i := 0; i < n; i++ {
		pa, pb := a.Prerelease[i], b.Prerelease[i]
		if pa == pb {
			continue
		}
		na, aNum := isAllDigits(pa), false
		nb := isAllDigits(pb)
		if na && nb {
			ia, _ := strconv.Atoi(pa)
			ib, _ := strconv.Atoi(pb)
			if ia != ib {
				return cmpInt(ia, ib)
			}
			continue
		}
		_ = aNum
		if na != nb {
			// Numeric identifiers always have lower precedence than non-numeric identifiers.
			if na {
				return -1
			}
			return 1
		}
		if pa < pb {
			return -1
		}
		return 1
	}
	return cmpInt(len(a.Prerelease), len(b.Prerelease))
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// CompareSemverStrings parses and compares two version strings.
func CompareSemverStrings(a, b string) (int, bool) {
	va, ok := ParseSemver(a)
	if !ok {
		return 0, false
	}
	vb, ok := ParseSemver(b)
	if !ok {
		return 0, false
	}
	return CompareSemver(va, vb), true
}

type semverOp int

const (
	opEq semverOp = iota
	opLT
	opLE
	opGT
	opGE
)

type semverComparator struct {
	op  semverOp
	ver Semver
	any bool // true for "*" / ">=0.0.0" wildcard
}

func (c semverComparator) matches(v Semver) bool {
	if c.any {
		return true
	}
	cmp := CompareSemver(v, c.ver)
	switch c.op {
	case opEq:
		return cmp == 0
	case opLT:
		return cmp < 0
	case opLE:
		return cmp <= 0
	case opGT:
		return cmp > 0
	case opGE:
		return cmp >= 0
	default:
		return false
	}
}

// SatisfiesSemver reports whether version satisfies an npm-style semver range expression.
// Supports `||`, hyphen ranges (`1.2.3 - 2.3.4`), caret (`^`), tilde (`~`), x-ranges (`1.x`, `*`),
// and comparator intersections (`>=1.2.0 <2.0.0-0`), including npm's prerelease matching rules.
func SatisfiesSemver(version, rangeExpr string) (bool, error) {
	v, ok := ParseSemver(version)
	if !ok {
		return false, fmt.Errorf("invalid semver version %q", version)
	}
	trimmed := strings.TrimSpace(rangeExpr)
	if trimmed == "" {
		// Empty range matches any non-prerelease version (like "*").
		return len(v.Prerelease) == 0, nil
	}
	orParts := strings.Split(trimmed, "||")
	for _, part := range orParts {
		comps, err := parseComparatorSet(part)
		if err != nil {
			return false, err
		}
		if matchesComparatorSet(v, comps) {
			return true, nil
		}
	}
	return false, nil
}

func matchesComparatorSet(v Semver, comps []semverComparator) bool {
	for _, c := range comps {
		if !c.matches(v) {
			return false
		}
	}
	if len(v.Prerelease) > 0 {
		allowed := false
		for _, c := range comps {
			if len(c.ver.Prerelease) > 0 &&
				c.ver.Major == v.Major &&
				c.ver.Minor == v.Minor &&
				c.ver.Patch == v.Patch {
				allowed = true
				break
			}
		}
		if !allowed {
			return false
		}
	}
	return true
}

func parseComparatorSet(raw string) ([]semverComparator, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return []semverComparator{{any: true, op: opGE}}, nil
	}
	// Collapse spaces around operators like ">= 1.2.3" or "^ 1.2.3" or "~ 1.2.3".
	tokens := tokenizeRange(s)
	// Handle hyphen range: `<A> - <B>`
	if len(tokens) == 3 && tokens[1] == "-" {
		return expandHyphenRange(tokens[0], tokens[2])
	}
	var comps []semverComparator
	for _, tok := range tokens {
		expanded, err := expandComparator(tok)
		if err != nil {
			return nil, err
		}
		comps = append(comps, expanded...)
	}
	return comps, nil
}

func tokenizeRange(s string) []string {
	fields := strings.Fields(s)
	var out []string
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if (f == ">=" || f == "<=" || f == ">" || f == "<" || f == "=" || f == "^" || f == "~") && i+1 < len(fields) {
			out = append(out, f+fields[i+1])
			i++
			continue
		}
		out = append(out, f)
	}
	return out
}

type partialVer struct {
	major   int
	hasMaj  bool
	minor   int
	hasMin  bool
	patch   int
	hasPat  bool
	pre     []string
	isWild  bool
	partial bool
}

func parsePartial(raw string) (partialVer, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "=")
	if s == "" || s == "*" || s == "x" || s == "X" {
		return partialVer{isWild: true, partial: true}, true
	}
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	var pre []string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		preStr := s[idx+1:]
		if preStr == "" {
			return partialVer{}, false
		}
		pre = strings.Split(preStr, ".")
		for _, id := range pre {
			if id == "" || !isValidPrereleaseID(id) {
				return partialVer{}, false
			}
		}
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) > 3 {
		return partialVer{}, false
	}
	var pv partialVer
	pv.pre = pre
	isWildSeg := func(seg string) bool {
		return seg == "*" || seg == "x" || seg == "X"
	}
	if len(parts) >= 1 {
		if isWildSeg(parts[0]) {
			pv.isWild = true
			pv.partial = true
			return pv, true
		}
		n, ok := parseNonNegInt(parts[0])
		if !ok {
			return partialVer{}, false
		}
		pv.major, pv.hasMaj = n, true
	}
	if len(parts) >= 2 {
		if isWildSeg(parts[1]) {
			pv.partial = true
			return pv, len(parts) == 2 || isWildSeg(parts[2])
		}
		n, ok := parseNonNegInt(parts[1])
		if !ok {
			return partialVer{}, false
		}
		pv.minor, pv.hasMin = n, true
	} else {
		pv.partial = true
		return pv, true
	}
	if len(parts) == 3 {
		if isWildSeg(parts[2]) {
			pv.partial = true
			return pv, true
		}
		n, ok := parseNonNegInt(parts[2])
		if !ok {
			return partialVer{}, false
		}
		pv.patch, pv.hasPat = n, true
	} else {
		pv.partial = true
	}
	return pv, true
}

func expandHyphenRange(fromRaw, toRaw string) ([]semverComparator, error) {
	fromPV, ok := parsePartial(fromRaw)
	if !ok || fromPV.isWild {
		return nil, fmt.Errorf("invalid hyphen range start %q", fromRaw)
	}
	toPV, ok := parsePartial(toRaw)
	if !ok || toPV.isWild {
		return nil, fmt.Errorf("invalid hyphen range end %q", toRaw)
	}
	fromVer := Semver{Major: fromPV.major, Minor: fromPV.minor, Patch: fromPV.patch, Prerelease: fromPV.pre}
	var comps []semverComparator
	comps = append(comps, semverComparator{op: opGE, ver: fromVer})
	if !toPV.hasMin {
		comps = append(comps, semverComparator{op: opLT, ver: Semver{Major: toPV.major + 1, Prerelease: []string{"0"}}})
	} else if !toPV.hasPat {
		comps = append(comps, semverComparator{op: opLT, ver: Semver{Major: toPV.major, Minor: toPV.minor + 1, Prerelease: []string{"0"}}})
	} else {
		comps = append(comps, semverComparator{op: opLE, ver: Semver{Major: toPV.major, Minor: toPV.minor, Patch: toPV.patch, Prerelease: toPV.pre}})
	}
	return comps, nil
}

func expandComparator(tok string) ([]semverComparator, error) {
	switch {
	case strings.HasPrefix(tok, "^"):
		return expandCaret(tok[1:])
	case strings.HasPrefix(tok, "~"):
		return expandTilde(tok[1:])
	case strings.HasPrefix(tok, ">="):
		return expandPrimitive(opGE, tok[2:])
	case strings.HasPrefix(tok, "<="):
		return expandPrimitive(opLE, tok[2:])
	case strings.HasPrefix(tok, ">"):
		return expandPrimitive(opGT, tok[1:])
	case strings.HasPrefix(tok, "<"):
		return expandPrimitive(opLT, tok[1:])
	case strings.HasPrefix(tok, "="):
		return expandXRange(tok[1:])
	default:
		return expandXRange(tok)
	}
}

func expandCaret(raw string) ([]semverComparator, error) {
	pv, ok := parsePartial(raw)
	if !ok {
		return nil, fmt.Errorf("invalid caret range %q", "^"+raw)
	}
	if pv.isWild {
		return []semverComparator{{any: true, op: opGE}}, nil
	}
	low := Semver{Major: pv.major, Minor: pv.minor, Patch: pv.patch, Prerelease: pv.pre}
	var high Semver
	if !pv.hasMin {
		high = Semver{Major: pv.major + 1, Prerelease: []string{"0"}}
	} else if !pv.hasPat {
		if pv.major == 0 {
			high = Semver{Major: 0, Minor: pv.minor + 1, Prerelease: []string{"0"}}
		} else {
			high = Semver{Major: pv.major + 1, Prerelease: []string{"0"}}
		}
	} else if pv.major > 0 {
		high = Semver{Major: pv.major + 1, Prerelease: []string{"0"}}
	} else if pv.minor > 0 {
		high = Semver{Major: 0, Minor: pv.minor + 1, Prerelease: []string{"0"}}
	} else {
		high = Semver{Major: 0, Minor: 0, Patch: pv.patch + 1, Prerelease: []string{"0"}}
	}
	return []semverComparator{
		{op: opGE, ver: low},
		{op: opLT, ver: high},
	}, nil
}

func expandTilde(raw string) ([]semverComparator, error) {
	pv, ok := parsePartial(raw)
	if !ok {
		return nil, fmt.Errorf("invalid tilde range %q", "~"+raw)
	}
	if pv.isWild {
		return []semverComparator{{any: true, op: opGE}}, nil
	}
	low := Semver{Major: pv.major, Minor: pv.minor, Patch: pv.patch, Prerelease: pv.pre}
	var high Semver
	if !pv.hasMin {
		high = Semver{Major: pv.major + 1, Prerelease: []string{"0"}}
	} else {
		high = Semver{Major: pv.major, Minor: pv.minor + 1, Prerelease: []string{"0"}}
	}
	return []semverComparator{
		{op: opGE, ver: low},
		{op: opLT, ver: high},
	}, nil
}

func expandXRange(raw string) ([]semverComparator, error) {
	pv, ok := parsePartial(raw)
	if !ok {
		return nil, fmt.Errorf("invalid semver range %q", raw)
	}
	if pv.isWild {
		return []semverComparator{{any: true, op: opGE}}, nil
	}
	if !pv.partial {
		return []semverComparator{{op: opEq, ver: Semver{Major: pv.major, Minor: pv.minor, Patch: pv.patch, Prerelease: pv.pre}}}, nil
	}
	low := Semver{Major: pv.major, Minor: pv.minor}
	var high Semver
	if !pv.hasMin {
		high = Semver{Major: pv.major + 1, Prerelease: []string{"0"}}
	} else {
		high = Semver{Major: pv.major, Minor: pv.minor + 1, Prerelease: []string{"0"}}
	}
	return []semverComparator{
		{op: opGE, ver: low},
		{op: opLT, ver: high},
	}, nil
}

func expandPrimitive(op semverOp, raw string) ([]semverComparator, error) {
	pv, ok := parsePartial(raw)
	if !ok {
		return nil, fmt.Errorf("invalid semver comparator %q", raw)
	}
	if pv.isWild {
		switch op {
		case opLT, opGT:
			// <* or >* matches nothing
			return []semverComparator{{op: opLT, ver: Semver{Major: 0, Prerelease: []string{"0"}}}, {op: opGT, ver: Semver{Major: 0}}}, nil
		default:
			return []semverComparator{{any: true, op: opGE}}, nil
		}
	}
	if !pv.partial {
		return []semverComparator{{op: op, ver: Semver{Major: pv.major, Minor: pv.minor, Patch: pv.patch, Prerelease: pv.pre}}}, nil
	}
	switch op {
	case opGE:
		return []semverComparator{{op: opGE, ver: Semver{Major: pv.major, Minor: pv.minor}}}, nil
	case opLT:
		return []semverComparator{{op: opLT, ver: Semver{Major: pv.major, Minor: pv.minor, Prerelease: []string{"0"}}}}, nil
	case opGT:
		if !pv.hasMin {
			return []semverComparator{{op: opGE, ver: Semver{Major: pv.major + 1}}}, nil
		}
		return []semverComparator{{op: opGE, ver: Semver{Major: pv.major, Minor: pv.minor + 1}}}, nil
	case opLE:
		if !pv.hasMin {
			return []semverComparator{{op: opLT, ver: Semver{Major: pv.major + 1, Prerelease: []string{"0"}}}}, nil
		}
		return []semverComparator{{op: opLT, ver: Semver{Major: pv.major, Minor: pv.minor + 1, Prerelease: []string{"0"}}}}, nil
	default:
		return expandXRange(raw)
	}
}
