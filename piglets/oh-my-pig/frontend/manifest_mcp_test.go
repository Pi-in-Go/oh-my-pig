package frontend

import (
	"os"
	"strings"
	"testing"
)

// A Piglet that lists `extensions:` hides every MCP tool, and the MCP resource
// tools, unless the list names the `pig-mcp-adapter` entry (PiG's Piglet tool
// scope). Without the entry a connected server's tools are never registered:
// the model is not told of them and a call answers "Tool ... not found".
// The entry carries no `tools:` list, which would keep only the names in it.
func TestManifestKeepsMCPTools(t *testing.T) {
	raw, err := os.ReadFile("../piglet.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var section []string
	in := false
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "extensions:") {
			in = true
			continue
		}
		if in {
			if line != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "#") {
				break
			}
			section = append(section, line)
		}
	}
	if len(section) == 0 {
		// No `extensions:` section keeps every MCP tool.
		return
	}
	at := -1
	for i, line := range section {
		if strings.TrimSpace(line) == "- name: pig-mcp-adapter" {
			at = i
		}
	}
	if at < 0 {
		t.Fatalf("piglet.yaml lists extensions without `pig-mcp-adapter`: every MCP tool is hidden\n%s", strings.Join(section, "\n"))
	}
	for _, line := range section[at+1:] {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- ") {
			break
		}
		if strings.HasPrefix(trimmed, "tools:") {
			t.Fatalf("the `pig-mcp-adapter` entry has a `tools:` list, which hides the MCP tools it does not name: %s", trimmed)
		}
	}
}
