package agents

import (
	"strings"
	"testing"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/urls"
)

func mustURL(t *testing.T, raw string) urls.URL {
	t.Helper()
	u, err := urls.Parse(raw)
	if err != nil {
		t.Fatalf("parse %s: %v", raw, err)
	}
	return u
}

func TestHistoryCurrentArchiveRoute(t *testing.T) {
	u := mustURL(t, "history://current/archive")
	route, err := historyCurrentRoute(u)
	if err != nil || route != "archive" {
		t.Fatalf("historyCurrentRoute(archive) = %q, %v", route, err)
	}
	if _, err := historyCurrentRoute(mustURL(t, "history://current/archive?x=1")); err == nil || !strings.Contains(err.Error(), "Invalid history://current route") {
		t.Fatalf("archive with query must be rejected, got %v", err)
	}
}

func TestFormatSnapcompactArchive(t *testing.T) {
	entries := []map[string]any{
		{"id": "e1", "type": "message", "message": map[string]any{
			"role":    "assistant",
			"content": []any{map[string]any{"type": "toolCall", "id": "c1", "name": "read", "arguments": map[string]any{"path": "a.go", "n": float64(2)}}},
		}},
		{"id": "e2", "type": "message", "message": map[string]any{
			"role": "toolResult", "toolCallId": "c1", "toolName": "read", "content": "file body",
		}},
		{"id": "e3", "type": "message", "message": map[string]any{
			"role":    "assistant",
			"content": []any{map[string]any{"type": "toolCall", "id": "c2", "name": "bash", "arguments": map[string]any{}}},
		}},
		{"id": "e4", "type": "message", "message": map[string]any{
			"role": "toolResult", "toolCallId": "c2", "toolName": "bash", "content": "hidden", "collapsedAt": "t",
		}},
		{"id": "e5", "type": "message", "message": map[string]any{"role": "user", "content": "kept"}},
		{"id": "comp", "type": "compaction", "firstKeptEntryId": "e5", "details": map[string]any{"snapcompact": map[string]any{"text": "archive"}}},
	}
	span, ok := snapcompactArchiveSpanOf(entries)
	if !ok {
		t.Fatal("expected a snapcompact archive span")
	}
	out := formatSnapcompactArchive(entries, span)
	for _, want := range []string{
		"# Current branch — SnapCompact archive",
		"before the retained tail of compaction comp",
		"## call c1 · read · entry e1",
		"path: a.go",
		"n: 2",
		"## result c1 · read · entry e2",
		"file body",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("archive missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "hidden") || strings.Contains(out, "## call c2") {
		t.Errorf("collapsed exchange must be hidden:\n%s", out)
	}
}
