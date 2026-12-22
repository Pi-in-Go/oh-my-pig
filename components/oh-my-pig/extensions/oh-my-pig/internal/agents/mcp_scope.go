package agents

import (
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/MichaelKinsy/PiG/extensions/sdk"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/settings"
)

// MCP server scoping for subagents.
//
// An agent declares the MCP servers its sessions see with frontmatter `mcp:`;
// the `task.agentMcp` setting replaces that declaration per agent. A child
// never sees a server its parent's declaration left out: scopes only narrow
// down the spawn tree.
//
// upstream: packages/coding-agent/src/discovery/helpers.ts (parseAgentMcp),
// packages/coding-agent/src/task/executor.ts (`task.agentMcp`, intersectMCPServers)

// McpScope is the set of MCP servers a session may use. The zero value is
// "every server"; Restricted with no Servers is "none".
type McpScope struct {
	Restricted bool
	Servers    []string
}

// ParseAgentMcp reads an `mcp:` declaration: absent, `*` or true is every
// server; `none`, false or an empty list is none; else the named servers. Any
// other value (YAML null, a number, a map) grants no server instead of
// widening access.
func ParseAgentMcp(raw any, present bool) McpScope {
	if !present {
		return McpScope{}
	}
	switch v := raw.(type) {
	case bool:
		return McpScope{Restricted: !v}
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "*", "true", "yes", "on":
			return McpScope{}
		case "none", "false", "no", "off", "":
			return McpScope{Restricted: true}
		}
		return McpScope{Restricted: true, Servers: parseStringListOrCSV(v)}
	case []string, []any:
		return McpScope{Restricted: true, Servers: parseStringListOrCSV(v)}
	}
	return McpScope{Restricted: true}
}

// Intersect is the scope that both s and other allow.
func (s McpScope) Intersect(other McpScope) McpScope {
	if !s.Restricted {
		return other
	}
	if !other.Restricted {
		return s
	}
	out := McpScope{Restricted: true}
	for _, name := range s.Servers {
		key := mcpServerKey(name)
		if slices.ContainsFunc(other.Servers, func(o string) bool { return mcpServerKey(o) == key }) {
			out.Servers = append(out.Servers, name)
		}
	}
	return out
}

// mcpToolNameAlphabet is every character a host MCP tool name can hold: the
// host replaces all others with `_` (PiG internal/mcpshared/naming.go).
const mcpToolNameAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_"

// mcpResourceTools reach every server's resources, so a restricted scope
// loses them (PiG coding/extension/tool_filter.go).
var mcpResourceTools = []string{"list_mcp_resources", "list_mcp_resource_templates", "read_mcp_resource"}

// mcpServerKey is a server name as it appears in tool names.
func mcpServerKey(server string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(server) {
		if r < 0x80 && strings.ContainsRune(mcpToolNameAlphabet, r) {
			b.WriteRune(r)
			continue
		}
		b.WriteString(strings.Repeat("_", utf16.RuneLen(r)))
	}
	return b.String()
}

// ExcludePatterns are the `ExcludeTools` entries that keep a child session
// inside the scope. The host has a deny list with `*` wildcards only, so the
// patterns spell out the complement: every `mcp__` name that does not start
// with an allowed `mcp__<server>__`. A server nobody listed, whatever its
// name, is denied without having to be known here. knownServers are the
// servers registered with the parent; one whose name extends an allowed name
// (`a__b` next to `a`) would share its tool prefix, so it is denied by name.
func (s McpScope) ExcludePatterns(knownServers []string) []string {
	if !s.Restricted {
		return nil
	}
	out := append([]string(nil), mcpResourceTools...)
	var prefixes []string
	for _, name := range s.Servers {
		if key := mcpServerKey(name); key != "" {
			prefixes = append(prefixes, "mcp__"+key+"__")
		}
	}
	if len(prefixes) == 0 {
		return append(out, "mcp__*")
	}
	// Walk the trie of allowed prefixes from the shared root `mcp__`.
	seen := map[string]bool{}
	for _, prefix := range prefixes {
		for i := len("mcp__"); i < len(prefix); i++ {
			node := prefix[:i]
			if seen[node] {
				continue
			}
			seen[node] = true
			if slices.Contains(prefixes, node) {
				continue // everything below an allowed prefix is allowed
			}
			out = append(out, node) // the bare node is not a tool of an allowed server
			for _, c := range mcpToolNameAlphabet {
				next := node + string(c)
				if !slices.ContainsFunc(prefixes, func(p string) bool {
					return strings.HasPrefix(p, next) || strings.HasPrefix(next, p)
				}) {
					out = append(out, next+"*")
				}
			}
		}
	}
	for _, known := range knownServers {
		key := mcpServerKey(known)
		if key == "" || slices.Contains(prefixes, "mcp__"+key+"__") {
			continue
		}
		for _, prefix := range prefixes {
			if strings.HasPrefix("mcp__"+key+"__", prefix) {
				out = append(out, "mcp__"+key+"__*")
			}
		}
	}
	return out
}

// Allows reports whether the scope lets a session call the named tool. It is
// the reading of ExcludePatterns that tests and callers can ask directly.
func (s McpScope) Allows(toolName string) bool {
	if !s.Restricted {
		return true
	}
	if slices.Contains(mcpResourceTools, toolName) {
		return false
	}
	if !strings.HasPrefix(toolName, "mcp__") {
		return true
	}
	for _, name := range s.Servers {
		if key := mcpServerKey(name); key != "" && strings.HasPrefix(toolName, "mcp__"+key+"__") {
			return true
		}
	}
	return false
}

// agentMcpSetting returns the `task.agentMcp` entry for an agent, if any.
func agentMcpSetting(raw any, agentName string) (any, bool) {
	switch m := raw.(type) {
	case map[string]any:
		v, ok := m[agentName]
		return v, ok
	case map[string]string:
		v, ok := m[agentName]
		return v, ok
	}
	return nil, false
}

// ResolveChildMcpScope is the MCP scope of a child session: the agent's
// declaration, replaced by its `task.agentMcp` entry when there is one, and
// never wider than the scope the parent session itself runs under.
func ResolveChildMcpScope(agent AgentDefinition, agentMcpSettingValue any, parent McpScope) McpScope {
	declared := agent.Mcp
	if raw, ok := agentMcpSetting(agentMcpSettingValue, agent.Name); ok {
		declared = ParseAgentMcp(raw, true)
	}
	return parent.Intersect(declared)
}

// childMcpScope resolves the scope for a run and the servers known to its parent.
func childMcpScope(req RunRequest, reg *Registry) (McpScope, []string) {
	var parent McpScope
	if req.TaskDepth > 0 {
		// The parent is itself a subagent. Its scope must be on record; a
		// parent whose record is missing gives its children no server.
		parent = McpScope{Restricted: true}
	}
	if reg != nil {
		if meta, ok := reg.ChildMeta(req.ParentSessionID); ok {
			parent = meta.Mcp
		}
	}
	var setting, operatorSetting any
	var known []string
	if req.SDK != (sdk.Context{}) {
		setting, operatorSetting = taskAgentMcpSetting(req.SDK)
		if servers, err := req.SDK.GetMcpServers(); err == nil {
			for _, srv := range servers {
				known = append(known, srv.Name)
			}
		}
	}
	// A project settings file may narrow an agent's servers but not widen
	// them: the result also stays inside what the agent's own declaration and
	// the operator's settings (global, runtime, env) give it.
	scope := ResolveChildMcpScope(req.Agent, setting, parent)
	return scope.Intersect(ResolveChildMcpScope(req.Agent, operatorSetting, parent)), known
}

// taskAgentMcpSetting reads `task.agentMcp`: the effective value and the one
// from operator layers only. Tests replace it.
var taskAgentMcpSetting = func(ctx sdk.Context) (effective, operator any) {
	st := settings.StoreFor(ctx)
	if st == nil {
		return nil, nil
	}
	effective, _ = st.Get("task.agentMcp")
	operator, _ = st.GetOperator("task.agentMcp")
	return effective, operator
}
