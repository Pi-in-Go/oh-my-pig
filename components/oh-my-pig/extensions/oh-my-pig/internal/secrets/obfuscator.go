package secrets

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// RuleType is "plain" or "regex".
type RuleType string

const (
	RulePlain RuleType = "plain"
	RuleRegex RuleType = "regex"
)

// RuleMode is "obfuscate" (reversible) or "replace" (irreversible).
type RuleMode string

const (
	ModeObfuscate RuleMode = "obfuscate"
	ModeReplace   RuleMode = "replace"
)

// Rule configures one plain or regex secret rule.
type Rule struct {
	Type            RuleType
	Content         string
	Flags           string
	Mode            RuleMode
	Replacement     string
	HasReplacement  bool
	FriendlyName    string
	LiteralPrefixes []string
}

// NamedSecretInfo describes a registered named (`@s:<id>`) secret.
type NamedSecretInfo struct {
	ID          string
	Value       string
	Ephemeral   bool
	N           int
	Placeholder string
}

type compiledRegexRule struct {
	re           *regexp.Regexp
	mode         RuleMode
	replacement  string
	hasRepl      bool
	friendlyName string
}

// Obfuscator maps secrets to deterministic `$$...$$` placeholders (or irreversible
// `ZZ...` replacements) and reverses placeholders back to original secret values.
// upstream: packages/coding-agent/src/secrets/obfuscator.ts (`Jme`)
type Obfuscator struct {
	mu             sync.RWMutex
	key            string
	plainRules     []Rule
	regexRules     []compiledRegexRule
	useBuiltins    bool
	valToPlace     map[string]string
	placeToVal     map[string]string
	namedByID      map[string]*NamedSecretInfo
	placeToNamedID map[string]string
	nextEphemeralN int
}

// NewObfuscator creates an Obfuscator with the given HMAC placeholder key and rules.
// If key is empty, a random process-ephemeral key is generated.
func NewObfuscator(key string, rules []Rule, useBuiltins bool) *Obfuscator {
	if key == "" {
		key = RandomPlaceholderKey()
	}
	o := &Obfuscator{
		key:            key,
		useBuiltins:    useBuiltins,
		valToPlace:     make(map[string]string),
		placeToVal:     make(map[string]string),
		namedByID:      make(map[string]*NamedSecretInfo),
		placeToNamedID: make(map[string]string),
	}
	for _, r := range rules {
		mode := r.Mode
		if mode == "" {
			mode = ModeObfuscate
		}
		if r.Type == RuleRegex {
			expr := r.Content
			if strings.Contains(r.Flags, "i") && !strings.HasPrefix(expr, "(?i)") {
				expr = "(?i)" + expr
			}
			re, err := regexp.Compile(expr)
			if err != nil {
				continue
			}
			o.regexRules = append(o.regexRules, compiledRegexRule{
				re:           re,
				mode:         mode,
				replacement:  r.Replacement,
				hasRepl:      r.HasReplacement,
				friendlyName: r.FriendlyName,
			})
			continue
		}
		if len(r.Content) < MinPlainSecretLen && mode == ModeObfuscate {
			continue
		}
		if len(r.Content) == 0 {
			continue
		}
		r.Mode = mode
		o.plainRules = append(o.plainRules, r)
	}
	// Longest plain rules first to avoid partial shadowing.
	sort.SliceStable(o.plainRules, func(i, j int) bool {
		return len(o.plainRules[i].Content) > len(o.plainRules[j].Content)
	})
	return o
}

// RegisterNamedSecret registers a persisted or ephemeral `@s:<id>` secret.
// Forbids registering the HMAC placeholder key itself.
// upstream: packages/coding-agent/src/secrets/obfuscator.ts:192 (`registerNamedSecret`)
func (o *Obfuscator) RegisterNamedSecret(id, value string, ephemeral bool) (string, error) {
	if value == "" {
		return "", fmt.Errorf("secret value cannot be empty")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if value == o.key {
		return "", fmt.Errorf("cannot register the secret placeholder key itself")
	}
	friendly := ""
	if !ephemeral {
		friendly = SanitizeFriendlyPrefix(id)
		if o.isUnsafeFriendlyPrefixLocked(friendly) {
			friendly = ""
		}
	}
	ph := o.ensurePlaceholderLocked(value, friendly)
	info := &NamedSecretInfo{
		ID:          id,
		Value:       value,
		Ephemeral:   ephemeral,
		Placeholder: ph,
	}
	if ephemeral {
		o.nextEphemeralN++
		info.N = o.nextEphemeralN
	}
	o.namedByID[id] = info
	o.placeToNamedID[ph] = id
	return ph, nil
}

// RemoveNamedSecret unregisters a named secret by ID.
func (o *Obfuscator) RemoveNamedSecret(id string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	info, ok := o.namedByID[id]
	if !ok {
		return false
	}
	delete(o.namedByID, id)
	if cur, exists := o.placeToNamedID[info.Placeholder]; exists && cur == id {
		delete(o.placeToNamedID, info.Placeholder)
	}
	return true
}

// PlaceholderForNamedSecret returns the active placeholder for id, if registered.
func (o *Obfuscator) PlaceholderForNamedSecret(id string) (string, bool) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	info, ok := o.namedByID[id]
	if !ok {
		return "", false
	}
	return info.Placeholder, true
}

// DescribePlaceholder returns metadata for a placeholder if known.
func (o *Obfuscator) DescribePlaceholder(ph string) (*NamedSecretInfo, bool) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	if id, ok := o.placeToNamedID[ph]; ok {
		if info, ok := o.namedByID[id]; ok {
			cp := *info
			return &cp, true
		}
	}
	if stripped, ok := StripFriendlyPrefix(ph); ok {
		if id, ok := o.placeToNamedID[stripped]; ok {
			if info, ok := o.namedByID[id]; ok {
				cp := *info
				return &cp, true
			}
		}
	}
	if val, ok := o.placeToVal[ph]; ok {
		return &NamedSecretInfo{Value: val, Placeholder: ph}, true
	}
	return nil, false
}

// FindNamedSecretIDByValue returns the ID of a registered named secret matching value.
func (o *Obfuscator) FindNamedSecretIDByValue(value string) (string, bool) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	for id, info := range o.namedByID {
		if info.Value == value {
			return id, true
		}
	}
	return "", false
}

func (o *Obfuscator) isUnsafeFriendlyPrefixLocked(friendly string) bool {
	if friendly == "" {
		return false
	}
	for _, r := range o.plainRules {
		if strings.Contains(SanitizeFriendlyPrefix(r.Content), friendly) && len(friendly) >= 4 {
			return true
		}
	}
	for _, p := range BuiltinPatterns {
		if len(p.FindMatches(friendly)) > 0 {
			return true
		}
	}
	return false
}

func (o *Obfuscator) ensurePlaceholderLocked(value, friendly string) string {
	if existing, ok := o.valToPlace[value]; ok {
		return existing
	}
	shape := CaseShape(value)
	for salt := 0; ; salt++ {
		input := value
		if salt > 0 {
			input = fmt.Sprintf("%s\x00%d", value, salt)
		}
		code := ComputePlaceholderCode(o.key, input)
		ph := FormatPlaceholder(shape, code, friendly)
		if prev, taken := o.placeToVal[ph]; !taken || prev == value {
			o.valToPlace[value] = ph
			o.placeToVal[ph] = value
			if stripped, ok := StripFriendlyPrefix(ph); ok {
				if _, taken2 := o.placeToVal[stripped]; !taken2 {
					o.placeToVal[stripped] = value
				}
			}
			return ph
		}
	}
}

// Obfuscate replaces all registered named secrets, plain rules, regex rules, and
// (when enabled) built-in credential patterns in s.
func (o *Obfuscator) Obfuscate(s string) string {
	if o == nil || s == "" {
		return s
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	out := s

	// 1. Named secrets (longest value first)
	if len(o.namedByID) > 0 {
		named := make([]*NamedSecretInfo, 0, len(o.namedByID))
		for _, info := range o.namedByID {
			named = append(named, info)
		}
		sort.Slice(named, func(i, j int) bool {
			return len(named[i].Value) > len(named[j].Value)
		})
		for _, info := range named {
			if strings.Contains(out, info.Value) {
				out = strings.ReplaceAll(out, info.Value, info.Placeholder)
			}
		}
	}

	// 2. Plain rules (already sorted longest-first)
	for _, r := range o.plainRules {
		if !strings.Contains(out, r.Content) {
			continue
		}
		if r.Mode == ModeReplace {
			repl := r.Replacement
			if !r.HasReplacement {
				repl = DeterministicReplace(r.Content)
			}
			out = strings.ReplaceAll(out, r.Content, repl)
			continue
		}
		friendly := SanitizeFriendlyPrefix(r.FriendlyName)
		if o.isUnsafeFriendlyPrefixLocked(friendly) {
			friendly = ""
		}
		ph := o.ensurePlaceholderLocked(r.Content, friendly)
		out = strings.ReplaceAll(out, r.Content, ph)
	}

	// 3. Custom regex rules
	for _, rr := range o.regexRules {
		out = rr.re.ReplaceAllStringFunc(out, func(match string) string {
			if match == "" || reAlreadyPlace.MatchString(match) {
				return match
			}
			if rr.mode == ModeReplace {
				if rr.hasRepl {
					return rr.replacement
				}
				return DeterministicReplace(match)
			}
			friendly := SanitizeFriendlyPrefix(rr.friendlyName)
			if o.isUnsafeFriendlyPrefixLocked(friendly) {
				friendly = ""
			}
			return o.ensurePlaceholderLocked(match, friendly)
		})
	}

	// 4. Built-in 12 credential patterns (when secrets.enabled == "on")
	if o.useBuiltins {
		for _, p := range BuiltinPatterns {
			spans := p.FindMatches(out)
			if len(spans) == 0 {
				continue
			}
			var b strings.Builder
			last := 0
			for _, sp := range spans {
				if sp[0] < last {
					continue
				}
				b.WriteString(out[last:sp[0]])
				val := out[sp[0]:sp[1]]
				if reAlreadyPlace.MatchString(val) {
					b.WriteString(val)
				} else {
					b.WriteString(o.ensurePlaceholderLocked(val, ""))
				}
				last = sp[1]
			}
			b.WriteString(out[last:])
			out = b.String()
		}
	}

	return out
}

// Deobfuscate restores placeholders back to original secret values (multi-pass for nested).
func (o *Obfuscator) Deobfuscate(s string) string {
	if o == nil || !strings.Contains(s, "$$") {
		return s
	}
	o.mu.RLock()
	defer o.mu.RUnlock()
	out := s
	for pass := 0; pass < 4; pass++ {
		changed := false
		next := PlaceholderRe.ReplaceAllStringFunc(out, func(ph string) string {
			if val, ok := o.placeToVal[ph]; ok {
				changed = true
				return val
			}
			if stripped, ok := StripFriendlyPrefix(ph); ok {
				if val, ok := o.placeToVal[stripped]; ok {
					changed = true
					return val
				}
			}
			return ph
		})
		out = next
		if !changed {
			break
		}
	}
	return out
}

// ObfuscateValue recursively obfuscates strings inside maps and slices.
func (o *Obfuscator) ObfuscateValue(v any) any {
	if o == nil || v == nil {
		return v
	}
	switch x := v.(type) {
	case string:
		return o.Obfuscate(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = o.ObfuscateValue(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = o.ObfuscateValue(val)
		}
		return out
	default:
		return v
	}
}

// DeobfuscateValue recursively deobfuscates strings inside maps and slices.
func (o *Obfuscator) DeobfuscateValue(v any) any {
	if o == nil || v == nil {
		return v
	}
	switch x := v.(type) {
	case string:
		return o.Deobfuscate(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = o.DeobfuscateValue(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = o.DeobfuscateValue(val)
		}
		return out
	default:
		return v
	}
}

// WireAliasProjector maps internal `$$...$$` placeholders to compact `$$SEC<n>$$`
// wire aliases for outbound provider payloads and canonicalizes them back on inbound.
// upstream: packages/coding-agent/src/secrets/wire-aliases.ts (`hVe`, `gVe`)
type WireAliasProjector struct {
	mu         sync.Mutex
	obf        *Obfuscator
	placeToNum map[string]int
	numToPlace map[int]string
	nextNum    int
}

var wireAliasRe = regexp.MustCompile(`\$\$SEC([1-9][0-9]*)\$\$`)

// NewWireAliasProjector creates a WireAliasProjector backed by obf.
func NewWireAliasProjector(obf *Obfuscator) *WireAliasProjector {
	return &WireAliasProjector{
		obf:        obf,
		placeToNum: make(map[string]int),
		numToPlace: make(map[int]string),
	}
}

// ProjectOutbound replaces known internal placeholders with `$$SEC<n>$$` aliases.
func (p *WireAliasProjector) ProjectOutbound(s string) string {
	if p == nil || p.obf == nil || !strings.Contains(s, "$$") {
		return s
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return PlaceholderRe.ReplaceAllStringFunc(s, func(ph string) string {
		if _, ok := p.obf.DescribePlaceholder(ph); !ok {
			return ph
		}
		canonical := ph
		if stripped, ok := StripFriendlyPrefix(ph); ok {
			canonical = stripped
		}
		n, ok := p.placeToNum[canonical]
		if !ok {
			p.nextNum++
			n = p.nextNum
			p.placeToNum[canonical] = n
			p.numToPlace[n] = ph
		}
		return fmt.Sprintf("$$SEC%d$$", n)
	})
}

// CanonicalizeInbound replaces `$$SEC<n>$$` aliases back to internal placeholders.
func (p *WireAliasProjector) CanonicalizeInbound(s string) string {
	if p == nil || !strings.Contains(s, "$$SEC") {
		return s
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return wireAliasRe.ReplaceAllStringFunc(s, func(m string) string {
		var n int
		if _, err := fmt.Sscanf(m, "$$SEC%d$$", &n); err == nil {
			if ph, ok := p.numToPlace[n]; ok {
				return ph
			}
		}
		return m
	})
}
