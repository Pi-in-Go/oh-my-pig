package secrets

import (
	"math"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
)

// EnvKeySecretRe matches environment variable names that typically hold secrets.
// upstream: packages/coding-agent/src/secrets/patterns.ts:2 (`VQ`)
var EnvKeySecretRe = regexp.MustCompile(`(?i)(?:KEY|SECRET|TOKEN|PASSWORD|PASS|AUTH|CREDENTIAL|PRIVATE|OAUTH)(?:_|$)`)

// URLPasswordRe matches `<scheme>://<user>:<password>@` URLs (anchored).
// upstream: packages/coding-agent/src/secrets/patterns.ts:3 (`XQ`)
var URLPasswordRe = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*://[^/:@?#\s]*:([^/?#\s]+)@`)

// URLPasswordUnanchoredRe matches `<scheme>://<user>:<password>@` anywhere in text.
var URLPasswordUnanchoredRe = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^/:@?#\s]*:([^/?#\s]+)@`)

// FastPrefixHint is an entry in omp's 19-entry fast-prefix table.
// upstream: packages/coding-agent/src/secrets/patterns.ts:7-27 (`ehe`)
type FastPrefixHint struct {
	Source string
	Mode   string // "token" | "line" | "bearer-token"
}

// FastPrefixHints mirrors upstream's 19 fast-prefix secret hints.
var FastPrefixHints = []FastPrefixHint{
	{Source: "sk-ant-", Mode: "token"},
	{Source: "sk-proj-", Mode: "token"},
	{Source: "sk-", Mode: "token"},
	{Source: "gh[opusr]_", Mode: "token"},
	{Source: "github_pat_", Mode: "token"},
	{Source: "glpat-", Mode: "token"},
	{Source: "xox[abprs]-", Mode: "token"},
	{Source: "AKIA", Mode: "token"},
	{Source: "ASIA", Mode: "token"},
	{Source: "AIza", Mode: "token"},
	{Source: "npm_", Mode: "token"},
	{Source: "hf_", Mode: "token"},
	{Source: "whsec_", Mode: "token"},
	{Source: "rk_live_", Mode: "token"},
	{Source: "sk_live_", Mode: "token"},
	{Source: "sk_test_", Mode: "token"},
	{Source: "eyJ", Mode: "token"},
	{Source: "-----BEGIN", Mode: "line"},
	{Source: "Bearer ", Mode: "bearer-token"},
}

// BuiltinPattern is one of omp's 12 built-in credential patterns.
// upstream: packages/coding-agent/src/secrets/patterns.ts:28-63 (`xb`)
type BuiltinPattern struct {
	Name            string
	Regex           *regexp.Regexp
	LiteralPrefixes []string
	// TokenBoundary indicates matches must not be preceded/followed by [A-Za-z0-9_-].
	TokenBoundary bool
	// BearerPrefix indicates the regex matches `Bearer <token>` and group 1 is the token.
	BearerPrefix  bool
	SuggestedName string
}

func isTokenBoundaryChar(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func camelToKebab(name string) string {
	re1 := regexp.MustCompile(`([A-Z]+)([A-Z][a-z])`)
	re2 := regexp.MustCompile(`([a-z0-9])([A-Z])`)
	s := re1.ReplaceAllString(name, "$1-$2")
	s = re2.ReplaceAllString(s, "$1-$2")
	id, _ := NormalizeID(s)
	return id
}

// BuiltinPatterns are omp's 12 built-in credential regex patterns.
// Go RE2 lacks lookbehind/lookahead, so token boundary checks are enforced
// in FindMatches() identically to JS `(?<![A-Za-z0-9_-])` / `(?![A-Za-z0-9_-])`.
var BuiltinPatterns = []BuiltinPattern{
	{
		Name:            "Credential",
		Regex:           regexp.MustCompile(`(?i)(?:gh[opusr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{22,}|glpat-[A-Za-z0-9_-]{20,}|sk-(?:ant-|proj-)?[A-Za-z0-9_-]{20,})`),
		LiteralPrefixes: []string{"gho_", "ghp_", "ghu_", "ghs_", "ghr_", "github_pat_", "glpat-", "sk-"},
		TokenBoundary:   true,
	},
	{
		Name:            "AWSAccessKey",
		Regex:           regexp.MustCompile(`(?:AKIA|ASIA)[A-Z0-9]{16}`),
		LiteralPrefixes: []string{"AKIA", "ASIA"},
		TokenBoundary:   true,
	},
	{
		Name:            "GoogleAPIKey",
		Regex:           regexp.MustCompile(`AIza[A-Za-z0-9_-]{30,}`),
		LiteralPrefixes: []string{"AIza"},
		TokenBoundary:   true,
	},
	{
		Name:            "SlackToken",
		Regex:           regexp.MustCompile(`xox[abprs]-[A-Za-z0-9-]{10,}`),
		LiteralPrefixes: []string{"xoxa-", "xoxb-", "xoxp-", "xoxr-", "xoxs-"},
		TokenBoundary:   true,
	},
	{
		Name:            "NpmToken",
		Regex:           regexp.MustCompile(`npm_[A-Za-z0-9]{30,}`),
		LiteralPrefixes: []string{"npm_"},
		TokenBoundary:   true,
	},
	{
		Name:            "StripeKey",
		Regex:           regexp.MustCompile(`(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{20,}`),
		LiteralPrefixes: []string{"sk_live_", "sk_test_", "rk_live_", "rk_test_"},
		TokenBoundary:   true,
	},
	{
		Name:            "StripeWebhookSecret",
		Regex:           regexp.MustCompile(`whsec_[A-Za-z0-9]{20,}`),
		LiteralPrefixes: []string{"whsec_"},
		TokenBoundary:   true,
	},
	{
		Name:            "HuggingFaceToken",
		Regex:           regexp.MustCompile(`hf_[A-Za-z0-9]{30,}`),
		LiteralPrefixes: []string{"hf_"},
		TokenBoundary:   true,
	},
	{
		Name:            "SendGridKey",
		Regex:           regexp.MustCompile(`SG\.[A-Za-z0-9_-]{22}\.[A-Za-z0-9_-]{43}`),
		LiteralPrefixes: []string{"SG."},
		TokenBoundary:   true,
	},
	{
		Name:            "JWT",
		Regex:           regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
		LiteralPrefixes: []string{"eyJ"},
		TokenBoundary:   true,
	},
	{
		Name:            "BearerToken",
		Regex:           regexp.MustCompile(`(?i)\bBearer ([A-Za-z0-9._~+/=-]{20,})`),
		LiteralPrefixes: []string{"Bearer "},
		BearerPrefix:    true,
		TokenBoundary:   true,
	},
	{
		Name:            "PrivateKey",
		Regex:           regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`),
		LiteralPrefixes: []string{"-----BEGIN "},
	},
}

func init() {
	for i := range BuiltinPatterns {
		BuiltinPatterns[i].SuggestedName = camelToKebab(BuiltinPatterns[i].Name)
	}
}

// FindMatches returns byte [start, end] spans matching p in text, respecting token boundaries.
func (p BuiltinPattern) FindMatches(text string) [][2]int {
	if p.BearerPrefix {
		subs := p.Regex.FindAllStringSubmatchIndex(text, -1)
		if len(subs) == 0 {
			return nil
		}
		var out [][2]int
		for _, loc := range subs {
			if len(loc) < 4 || loc[2] < 0 {
				continue
			}
			s, e := loc[2], loc[3]
			if p.TokenBoundary && e < len(text) && isTokenBoundaryChar(text[e]) {
				continue
			}
			out = append(out, [2]int{s, e})
		}
		return out
	}
	locs := p.Regex.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return nil
	}
	var out [][2]int
	for _, loc := range locs {
		s, e := loc[0], loc[1]
		if p.TokenBoundary {
			if s > 0 && isTokenBoundaryChar(text[s-1]) {
				continue
			}
			if e < len(text) && isTokenBoundaryChar(text[e]) {
				continue
			}
		}
		out = append(out, [2]int{s, e})
	}
	return out
}

// DetectionKind mirrors upstream paste-detection match kinds.
type DetectionKind string

const (
	KindPattern       DetectionKind = "pattern"
	KindURLPassword   DetectionKind = "url-password"
	KindEnvAssignment DetectionKind = "env-assignment"
	KindHighEntropy   DetectionKind = "high-entropy"
)

var detectionPriority = map[DetectionKind]int{
	KindPattern:       0,
	KindURLPassword:   1,
	KindEnvAssignment: 2,
	KindHighEntropy:   3,
}

// DetectedSecret is one match returned by DetectSecrets.
// upstream: packages/coding-agent/src/secrets/detect.ts
type DetectedSecret struct {
	Start         int
	End           int
	Value         string
	Kind          DetectionKind
	Label         string
	SuggestedName string
}

var (
	reEnvAssign       = regexp.MustCompile(`(?:^|[\s;,])(?:export\s+)?([A-Z][A-Z0-9_]*)\s*=\s*(?:"([^"\n]{8,})"|'([^'\n]{8,})'|([^\s"'` + "`" + `;#]{8,}))`)
	reAlreadyPlace    = regexp.MustCompile(`(?s)^\$\$.*\$\$$`)
	reShellVarRef     = regexp.MustCompile(`(?i)^\$(?:[a-z_]\w*|\{[a-z_]\w*\})$`)
	rePlaceholderWord = regexp.MustCompile(`(?i)^(?:change[-_ ]?me|your[-_ ](?:api[-_ ]?key|token|password)|replace[-_ ]?me|<[^>]*>)$`)
	reUUID            = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	reURILike         = regexp.MustCompile(`(?i)^(?:@s:|[a-z][a-z0-9+.-]*://|\.{1,2}/|~/|[a-z]:[\\/]|[a-z_]\w*=[^=])`)
	reEmailLike       = regexp.MustCompile(`^[^@]+@[^@]+\.[^@]+$`)
	rePathSep         = regexp.MustCompile(`[^/\\]+[/\\][^/\\]+`)
	reSlugPart        = regexp.MustCompile(`^(?:[a-z]+|[A-Z]+|[a-zA-Z]{4,}|\d+|[a-zA-Z]\d{1,4}|\d{3,4}[a-zA-Z])$`)
	reThreeLower      = regexp.MustCompile(`[a-z]{3}`)
	reSlugSplit       = regexp.MustCompile(`[-_.]+`)
	reFileExt         = regexp.MustCompile(`\.(?:[a-z][a-z0-9]{0,4}|[A-Z][A-Z0-9]{0,4})$`)
	rePrintableASCII  = regexp.MustCompile(`^[\x21-\x7e]+$`)
	reHexOnly         = regexp.MustCompile(`(?i)^[a-f0-9]+$`)
	reAlphaNumStrip   = regexp.MustCompile(`[^a-z0-9]`)
)

func isRepeatedChar(s string) bool {
	if len(s) == 0 {
		return false
	}
	first := s[0]
	for i := 1; i < len(s); i++ {
		if s[i] != first {
			return false
		}
	}
	return true
}

func isHexHash(s string) bool {
	n := len(s)
	return (n == 32 || n == 40 || n == 64) && reHexOnly.MatchString(s)
}

func looksLikeSlug(s string) bool {
	base := s
	hasExt := false
	if loc := reFileExt.FindStringIndex(s); loc != nil {
		base = s[:loc[0]]
		hasExt = true
	}
	if hasExt && isHexHash(base) {
		return true
	}
	hasWord := false
	for _, part := range reSlugSplit.Split(base, -1) {
		if part == "" {
			continue
		}
		if !reSlugPart.MatchString(part) {
			return false
		}
		if reThreeLower.MatchString(part) {
			hasWord = true
		}
	}
	return hasWord
}

// DetectSecrets runs omp's 4-stage paste detector:
// 1. pattern (12 built-in credential regexes)
// 2. url-password (`scheme://user:pass@`, len >= 8)
// 3. env-assignment (`[export ]VAR=val` with secret-named var, len >= 8)
// 4. high-entropy fallback (only when stages 1-3 found nothing)
// Overlapping spans are resolved by priority then longest span.
// upstream: packages/coding-agent/src/secrets/detect.ts:22-154 (`Zme`)
func DetectSecrets(text string) []DetectedSecret {
	var found []DetectedSecret

	// Stage 1: built-in credential patterns
	for _, p := range BuiltinPatterns {
		for _, span := range p.FindMatches(text) {
			found = append(found, DetectedSecret{
				Start:         span[0],
				End:           span[1],
				Value:         text[span[0]:span[1]],
				Kind:          KindPattern,
				Label:         p.Name,
				SuggestedName: p.SuggestedName,
			})
		}
	}

	// Stage 2: URL passwords
	for _, loc := range URLPasswordUnanchoredRe.FindAllStringSubmatchIndex(text, -1) {
		if len(loc) < 4 || loc[2] < 0 {
			continue
		}
		pw := text[loc[2]:loc[3]]
		if len(pw) < MinPlainSecretLen {
			continue
		}
		full := text[loc[0]:loc[1]]
		scheme := full
		if idx := strings.IndexByte(full, ':'); idx >= 0 {
			scheme = full[:idx]
		}
		sug, _ := NormalizeID(scheme + "-password")
		found = append(found, DetectedSecret{
			Start:         loc[2],
			End:           loc[3],
			Value:         pw,
			Kind:          KindURLPassword,
			Label:         "URL password",
			SuggestedName: sug,
		})
	}

	// Stage 3: env assignments
	for _, loc := range reEnvAssign.FindAllStringSubmatchIndex(text, -1) {
		if len(loc) < 10 || loc[2] < 0 {
			continue
		}
		varName := text[loc[2]:loc[3]]
		if !EnvKeySecretRe.MatchString(varName) {
			continue
		}
		var vs, ve int
		switch {
		case loc[4] >= 0:
			vs, ve = loc[4], loc[5]
		case loc[6] >= 0:
			vs, ve = loc[6], loc[7]
		case loc[8] >= 0:
			vs, ve = loc[8], loc[9]
		default:
			continue
		}
		val := text[vs:ve]
		if reAlreadyPlace.MatchString(val) || reShellVarRef.MatchString(val) || rePlaceholderWord.MatchString(val) || isRepeatedChar(val) {
			continue
		}
		sug, _ := NormalizeID(varName)
		found = append(found, DetectedSecret{
			Start:         vs,
			End:           ve,
			Value:         val,
			Kind:          KindEnvAssignment,
			Label:         "Environment assignment",
			SuggestedName: sug,
		})
	}

	if len(found) > 1 {
		return resolveOverlaps(found)
	}
	if len(found) == 0 {
		if he, ok := detectHighEntropy(text); ok {
			found = append(found, he)
		}
	}
	return found
}

func detectHighEntropy(text string) (DetectedSecret, bool) {
	trimmed := strings.TrimSpace(text)
	n := len(trimmed)
	if n < 20 || n > 512 || !rePrintableASCII.MatchString(trimmed) {
		return DetectedSecret{}, false
	}
	slugCheck := trimmed
	if strings.HasPrefix(slugCheck, "@") {
		slugCheck = slugCheck[1:]
	}
	if reAlreadyPlace.MatchString(trimmed) ||
		reURILike.MatchString(trimmed) ||
		reEmailLike.MatchString(trimmed) ||
		rePathSep.MatchString(trimmed) ||
		reUUID.MatchString(trimmed) ||
		isHexHash(trimmed) ||
		looksLikeSlug(slugCheck) {
		return DetectedSecret{}, false
	}

	hasLower, hasUpper, hasDigit, hasSym := false, false, false, false
	counts := make(map[byte]int, 64)
	for i := 0; i < n; i++ {
		c := trimmed[i]
		counts[c]++
		switch {
		case c >= 'a' && c <= 'z':
			hasLower = true
		case c >= 'A' && c <= 'Z':
			hasUpper = true
		case c >= '0' && c <= '9':
			hasDigit = true
		default:
			hasSym = true
		}
	}
	classes := 0
	if hasLower {
		classes++
	}
	if hasUpper {
		classes++
	}
	if hasDigit {
		classes++
	}
	if hasSym {
		classes++
	}
	if classes < 3 && !(n >= 32 && hasDigit && (hasLower || hasUpper)) {
		return DetectedSecret{}, false
	}

	var entropy float64
	fn := float64(n)
	for _, c := range counts {
		p := float64(c) / fn
		entropy -= p * math.Log2(p)
	}
	if entropy < 3.6 {
		return DetectedSecret{}, false
	}
	lead := len(text) - len(strings.TrimLeft(text, " \t\r\n"))
	return DetectedSecret{
		Start: lead,
		End:   lead + n,
		Value: trimmed,
		Kind:  KindHighEntropy,
		Label: "High-entropy token",
	}, true
}

// resolveOverlaps merges overlapping spans by priority (pattern < url-password <
// env-assignment < high-entropy), then longest span first.
// upstream: packages/coding-agent/src/secrets/detect.ts:129-154 (`Z`)
func resolveOverlaps(in []DetectedSecret) []DetectedSecret {
	sorted := make([]DetectedSecret, len(in))
	copy(sorted, in)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].Start < sorted[j].Start
	})
	var out []DetectedSecret
	for i := 0; i < len(sorted); {
		end := sorted[i].End
		j := i + 1
		for j < len(sorted) && sorted[j].Start < end {
			if sorted[j].End > end {
				end = sorted[j].End
			}
			j++
		}
		if j == i+1 {
			out = append(out, sorted[i])
		} else {
			cluster := make([]DetectedSecret, j-i)
			copy(cluster, sorted[i:j])
			sort.Slice(cluster, func(a, b int) bool {
				pa, pb := detectionPriority[cluster[a].Kind], detectionPriority[cluster[b].Kind]
				if pa != pb {
					return pa < pb
				}
				la, lb := cluster[a].End-cluster[a].Start, cluster[b].End-cluster[b].Start
				return la > lb
			})
			var chosen []DetectedSecret
			for _, cand := range cluster {
				overlaps := false
				for _, keep := range chosen {
					if cand.Start < keep.End && cand.End > keep.Start {
						overlaps = true
						break
					}
				}
				if !overlaps {
					chosen = append(chosen, cand)
				}
			}
			sort.Slice(chosen, func(a, b int) bool {
				return chosen[a].Start < chosen[b].Start
			})
			out = append(out, chosen...)
		}
		i = j
	}
	return out
}

// LooksLikeSecret returns true if value triggers DetectSecrets or shares an
// 8+ char normalized alphanumeric substring/superstring with id.
// upstream: packages/coding-agent/src/secrets/detect.ts:155-163 (`cT`)
func LooksLikeSecret(value, id string) bool {
	if len(DetectSecrets(value)) > 0 {
		return true
	}
	normVal := reAlphaNumStrip.ReplaceAllString(strings.ToLower(value), "")
	if len(normVal) < MinPlainSecretLen {
		return false
	}
	normID := reAlphaNumStrip.ReplaceAllString(strings.ToLower(id), "")
	return len(normID) > 0 && (strings.Contains(normID, normVal) || strings.Contains(normVal, normID))
}

// ScanEnvSecrets scans env pairs (e.g. os.Environ()) for secret-named env vars
// and URL passwords (including URL-decoded variants), returning plain obfuscate rules.
// upstream: packages/coding-agent/src/secrets/index.ts:124-155 (`kXe`)
func ScanEnvSecrets(environ []string) []Rule {
	if environ == nil {
		environ = os.Environ()
	}
	seen := map[string]bool{}
	var rules []Rule
	for _, entry := range environ {
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		k, v := entry[:eq], entry[eq+1:]
		if len(v) < MinPlainSecretLen {
			continue
		}
		if EnvKeySecretRe.MatchString(k) && !seen[v] {
			seen[v] = true
			rules = append(rules, Rule{Type: RulePlain, Content: v, Mode: ModeObfuscate})
		}
	}
	for _, entry := range environ {
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		v := entry[eq+1:]
		m := URLPasswordRe.FindStringSubmatch(v)
		if len(m) < 2 {
			continue
		}
		pw := m[1]
		if len(pw) >= MinPlainSecretLen && !seen[pw] {
			seen[pw] = true
			rules = append(rules, Rule{Type: RulePlain, Content: pw, Mode: ModeObfuscate})
		}
		if dec, err := url.QueryUnescape(pw); err == nil && dec != pw && len(dec) >= MinPlainSecretLen && !seen[dec] {
			seen[dec] = true
			rules = append(rules, Rule{Type: RulePlain, Content: dec, Mode: ModeObfuscate})
		}
	}
	return rules
}
