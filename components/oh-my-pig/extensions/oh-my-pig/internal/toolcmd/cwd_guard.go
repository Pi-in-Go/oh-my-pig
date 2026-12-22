package toolcmd

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// upstream: packages/coding-agent/src/exec/tool-command-host.ts (PATH_ARGUMENT,
// mayHoldPath, cwdRelativePathArgument, shellCwdDiffers, applyShellCwd)

// pathArgumentRE names the parameters a tool resolves against a directory.
var pathArgumentRE = regexp.MustCompile(`(?:^|_)(?:paths?|files?|dirs?|directory|cwd)$|[a-z](?:Paths?|Files?|Dirs?|Directory|Cwd)$`)

// schemeLikeRE matches a value with a scheme or a host (`https://x`, `host:path`).
var schemeLikeRE = regexp.MustCompile(`^[^/\\]*:`)

// mayHoldPath reports whether a property schema can hold a path: a string, or an
// array of them. A schema that does not say (no type, `$ref`) may; a field typed
// only as a number, boolean or object cannot, whatever its name (`max_per_file`).
func mayHoldPath(schema any) bool {
	m, ok := schema.(map[string]any)
	if !ok {
		return true
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		if variants, ok := m[key].([]any); ok {
			any := false
			for _, v := range variants {
				if mayHoldPath(v) {
					any = true
					break
				}
			}
			if !any {
				return false
			}
		}
	}
	if all, ok := m["allOf"].([]any); ok {
		for _, v := range all {
			if !mayHoldPath(v) {
				return false
			}
		}
	}
	var values []any
	hasValues := false
	if c, ok := m["const"]; ok {
		values, hasValues = []any{c}, true
	} else if e, ok := m["enum"].([]any); ok {
		values, hasValues = e, true
	}
	if hasValues {
		found := false
		for _, v := range values {
			if _, ok := v.(string); ok {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	var types []string
	switch t := m["type"].(type) {
	case string:
		types = []string{t}
	case []any:
		for _, v := range t {
			if s, ok := v.(string); ok {
				types = append(types, s)
			}
		}
		if types == nil {
			types = []string{}
		}
	default:
		return true
	}
	hasArray := false
	for _, t := range types {
		if t == "string" {
			return true
		}
		if t == "array" {
			hasArray = true
		}
	}
	return hasArray && mayHoldPath(m["items"])
}

// schemaProperties returns the top-level `properties` of a tool schema and
// their declaration order, or nil when the schema has none.
func schemaProperties(schema any) (map[string]any, []string) {
	var raw []byte
	switch s := schema.(type) {
	case nil:
		return nil, nil
	case json.RawMessage:
		raw = s
	case []byte:
		raw = s
	default:
		b, err := json.Marshal(s)
		if err != nil {
			return nil, nil
		}
		raw = b
	}
	var top struct {
		Properties json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(raw, &top) != nil || len(top.Properties) == 0 {
		return nil, nil
	}
	var props map[string]any
	if json.Unmarshal(top.Properties, &props) != nil || props == nil {
		return nil, nil
	}
	// Declaration order, as JS object key order gives upstream.
	var order []string
	dec := json.NewDecoder(strings.NewReader(string(top.Properties)))
	if tok, err := dec.Token(); err == nil && tok == json.Delim('{') {
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				break
			}
			key, ok := keyTok.(string)
			if !ok {
				break
			}
			order = append(order, key)
			var skip json.RawMessage
			if dec.Decode(&skip) != nil {
				break
			}
		}
	}
	if len(order) != len(props) {
		order = order[:0]
		for k := range props {
			order = append(order, k)
		}
		sort.Strings(order)
	}
	return props, order
}

// cwdRelativePathArgument returns the first argument that may resolve against
// the session cwd, including omitted path parameters whose defaults may use it.
// Only path-named fields whose schema can hold a string count. Explicitly
// non-local paths and values with a scheme or host are exempt.
func cwdRelativePathArgument(args map[string]any, props map[string]any, order []string) (string, bool) {
	keys := append([]string(nil), order...)
	seen := make(map[string]bool, len(keys))
	for _, k := range keys {
		seen[k] = true
	}
	extra := make([]string, 0, len(args))
	for k := range args {
		if !seen[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	keys = append(keys, extra...)
	if props == nil {
		keys = extra
	}
	for _, key := range keys {
		if !pathArgumentRE.MatchString(key) {
			continue
		}
		var property any
		hasProperty := false
		if props != nil {
			property, hasProperty = props[key]
		}
		if pm, ok := property.(map[string]any); ok {
			if b, ok := pm["x-omp-path"].(bool); ok && !b {
				continue
			}
		}
		if hasProperty && !mayHoldPath(property) {
			continue
		}
		value, present := args[key]
		if !present {
			return "--" + key + " (omitted)", true
		}
		items, isList := value.([]any)
		if !isList {
			items = []any{value}
		}
		for _, item := range items {
			s, ok := item.(string)
			if !ok || s == "" || filepath.IsAbs(s) || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~") {
				continue
			}
			if schemeLikeRE.MatchString(s) {
				continue
			}
			return "--" + key + " " + s, true
		}
	}
	return "", false
}

// shellCwdDiffers reports whether the shell's directory differs from the
// session's, with aliases (symlinks, macOS `/tmp`) resolved.
func shellCwdDiffers(shellCwd, sessionCwd string) bool {
	if shellCwd == sessionCwd {
		return false
	}
	real := func(dir string) string {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			return r
		}
		return filepath.Clean(dir)
	}
	return real(shellCwd) != real(sessionCwd)
}

// applyShellCwd forwards the shell cwd into the parameter a tool marks
// `"x-omp-path": "cwd"` (the tool resolves its relative paths against that
// parameter); otherwise it names a path argument that would resolve against the
// wrong directory. The forwarding is opt-in, never inferred from a parameter
// named `cwd`. An MCP server resolves its arguments independently of either
// local directory, so an MCP tool keeps the explicit opt-in and skips the
// path-name check.
func applyShellCwd(args map[string]any, schema any, isMCP bool, shellCwd, sessionCwd string) (string, bool) {
	if shellCwd == "" || sessionCwd == "" || shellCwd == sessionCwd {
		return "", false
	}
	props, order := schemaProperties(schema)
	cwdKey, hasCwdKey := "", false
	for _, key := range order {
		if pm, ok := props[key].(map[string]any); ok {
			if s, ok := pm["x-omp-path"].(string); ok && s == "cwd" {
				cwdKey, hasCwdKey = key, true
				break
			}
		}
	}
	if hasCwdKey {
		value, present := args[cwdKey]
		if !present {
			if shellCwdDiffers(shellCwd, sessionCwd) {
				args[cwdKey] = shellCwd
			}
			return "", false
		}
		if s, ok := value.(string); ok && (filepath.IsAbs(s) || strings.HasPrefix(s, "/")) {
			return "", false
		}
	}
	if isMCP {
		return "", false
	}
	found, ok := cwdRelativePathArgument(args, props, order)
	if ok && shellCwdDiffers(shellCwd, sessionCwd) {
		return found, true
	}
	return "", false
}

// isMCPTool reports whether a registered tool is served by an MCP server:
// PiG names those `mcp__<server>__<tool>` and gives them an `mcp:<server>` source.
func isMCPTool(name, source string) bool {
	return strings.HasPrefix(name, "mcp__") || strings.HasPrefix(source, "mcp:")
}
