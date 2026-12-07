package snapcompact

import (
	"fmt"
	"strings"
)

// upstream: packages/agent/src/compaction/compaction.ts:533 (`generateShortSummary`)

// BuildShortSummary generates a concise 2-3 sentence summary of kept recent
// messages for compaction cards and notifications, capping output tokens to
// `min(512, floor(0.2 * reserveTokens))` (rendered as ~4 chars/token).
func BuildShortSummary(recentMessages []map[string]any, reserveTokens int) string {
	if reserveTokens <= 0 {
		reserveTokens = 16384
	}
	maxTokens := int(float64(reserveTokens) * 0.2)
	if maxTokens > 512 {
		maxTokens = 512
	}
	if maxTokens < 64 {
		maxTokens = 64
	}
	maxChars := maxTokens * 4

	var userSnippets []string
	var assistantSnippets []string
	for _, m := range recentMessages {
		role, _ := m["role"].(string)
		txt := extractMessagePlainText(m)
		txt = strings.Join(strings.Fields(txt), " ")
		if txt == "" {
			continue
		}
		if len(txt) > 160 {
			txt = txt[:160] + "…"
		}
		switch role {
		case "user":
			userSnippets = append(userSnippets, txt)
		case "assistant":
			assistantSnippets = append(assistantSnippets, txt)
		}
	}
	var parts []string
	if len(userSnippets) > 0 {
		parts = append(parts, fmt.Sprintf("Recent request: %s", userSnippets[len(userSnippets)-1]))
	}
	if len(assistantSnippets) > 0 {
		parts = append(parts, fmt.Sprintf("Latest progress: %s", assistantSnippets[len(assistantSnippets)-1]))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("Compacted conversation history (%d recent message(s) retained).", len(recentMessages))
	}
	out := strings.Join(parts, " ")
	if len(out) > maxChars {
		out = out[:maxChars] + "…"
	}
	return out
}

func extractMessagePlainText(m map[string]any) string {
	if s, ok := m["content"].(string); ok {
		return s
	}
	if blocks, ok := m["content"].([]any); ok {
		var b strings.Builder
		for _, item := range blocks {
			if bm, ok := item.(map[string]any); ok {
				if bm["type"] == "text" {
					if t, ok := bm["text"].(string); ok {
						if b.Len() > 0 {
							b.WriteByte(' ')
						}
						b.WriteString(t)

					}
				}
			}
		}
		return b.String()
	}
	return ""
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
