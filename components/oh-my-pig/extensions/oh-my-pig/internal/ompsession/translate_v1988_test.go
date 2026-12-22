package ompsession

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// omp v19.8 session files hold two things v19.6 files did not: `committed-head` custom entries (a copy of the
// system prompt and tool definitions of a request) and `model_preset` entries.
// upstream: packages/coding-agent/src/session/session-entries.ts COMMITTED_HEAD_CUSTOM_TYPE, ModelPresetEntry
func TestTranslateDropsCommittedHeadsAndKeepsModelPresets(t *testing.T) {
	session := []string{
		`{"type":"title","v":1,"title":"T","source":"auto","pad":" "}`,
		`{"type":"session","version":3,"id":"sess-1","timestamp":"2026-12-20T09:00:00Z","cwd":"/tmp/proj"}`,
		`{"type":"model_change","id":"e1","parentId":null,"timestamp":"t1","model":"anthropic/claude-sonnet-4-5"}`,
		`{"type":"model_preset","id":"p1","parentId":"e1","timestamp":"t2","preset":"cheap","roles":{"smol":null}}`,
		`{"type":"custom","id":"h1","parentId":"p1","timestamp":"t3","customType":"committed-head","data":{"version":1,"modelKey":"m","systemPrompt":["SECRET-RULES-OF-THE-OTHER-AGENT"],"wire":{"tools":[]}}}`,
		`{"type":"message","id":"e2","parentId":"h1","timestamp":"t4","message":{"role":"user","content":"hello"}}`,
		`{"type":"custom","id":"k1","parentId":"e2","timestamp":"t5","customType":"todo_hud_state","data":{"visibility":"revealed"}}`,
		`{"type":"custom","id":"h2","parentId":"k1","timestamp":"t6","customType":"committed-head","data":{"systemPrompt":["SECRET-RULES-OF-THE-OTHER-AGENT v2"]}}`,
		`{"type":"message","id":"e3","parentId":"h2","timestamp":"t7","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}`,
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "2026-12-20T09-00-00-000Z_sess-1.jsonl")
	if err := os.WriteFile(src, []byte(strings.Join(session, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "out.jsonl")
	res, err := Translate(src, dst, Options{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "SECRET-RULES") || strings.Contains(string(data), "committed-head") {
		t.Fatalf("omp's saved request head was carried into the PiG session:\n%s", data)
	}
	records, raw := readSession(t, dst)
	entries := byID(records)
	// The children of a dropped head hang from what the head hung from.
	if e := entries["e2"]; e == nil || e["parentId"] != "p1" {
		t.Errorf("e2 = %v", e)
	}
	if e := entries["e3"]; e == nil || e["parentId"] != "k1" {
		t.Errorf("e3 = %v", e)
	}
	// Any other custom entry, and the preset record, are omp's bytes.
	joined := strings.Join(raw, "\n")
	for _, line := range []string{session[3], session[6]} {
		if !strings.Contains(joined, line) {
			t.Errorf("entry was dropped or rewritten: %s", line)
		}
	}
	// title, header, two heads.
	if res.Dropped != 4 || res.Entries != 5 {
		t.Errorf("dropped %d, entries %d", res.Dropped, res.Entries)
	}
}

// omp keeps a custom message marked excludeFromContext out of every request. PiG has no such mark on a
// custom_message entry and would send it.
// upstream: packages/agent/src/compaction/messages.ts getMessageFromEntry, convertMessageToLlm
func TestTranslateKeepsExcludedCustomMessagesOutOfContext(t *testing.T) {
	session := []string{
		`{"type":"session","version":3,"id":"sess-1","timestamp":"2026-12-20T09:00:00Z","cwd":"/tmp/proj"}`,
		`{"type":"message","id":"e1","parentId":null,"timestamp":"t1","message":{"role":"user","content":"hello"}}`,
		`{"type":"message","id":"e2","parentId":"e1","timestamp":"t2","message":{"role":"custom","customType":"note","content":"PRIVATE-A","display":true,"excludeFromContext":true}}`,
		`{"type":"custom_message","id":"e3","parentId":"e2","timestamp":"t3","customType":"note","content":"PRIVATE-B","display":true,"excludeFromContext":true}`,
		`{"type":"custom_message","id":"e4","parentId":"e3","timestamp":"t4","customType":"note","content":"sent","display":true}`,
		`{"type":"message","id":"e5","parentId":"e4","timestamp":"t5","message":{"role":"custom","customType":"note","content":"sent too","display":true}}`,
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "2026-12-20T09-00-00-000Z_sess-1.jsonl")
	if err := os.WriteFile(src, []byte(strings.Join(session, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "out.jsonl")
	if _, err := Translate(src, dst, Options{Full: true}); err != nil {
		t.Fatal(err)
	}
	records, raw := readSession(t, dst)
	entries := byID(records)
	for id, content := range map[string]string{"e2": "PRIVATE-A", "e3": "PRIVATE-B"} {
		e := entries[id]
		data, _ := e["data"].(map[string]any)
		if e["type"] != "custom" || e["customType"] != "note" || e["content"] != nil || data["content"] != content {
			t.Errorf("%s = %v", id, e)
		}
	}
	if e := entries["e4"]; e["type"] != "custom_message" || !strings.Contains(strings.Join(raw, "\n"), session[4]) {
		t.Errorf("e4 = %v", e)
	}
	if e := entries["e5"]; e["type"] != "custom_message" || e["content"] != "sent too" || e["parentId"] != "e4" {
		t.Errorf("e5 = %v", e)
	}
}
