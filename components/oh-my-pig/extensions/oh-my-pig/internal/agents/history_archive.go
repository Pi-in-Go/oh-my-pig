package agents

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/jobs"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/snapcompact"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/urls"
)

// history://current/archive reads the tool calls and results covered by the
// caller's SnapCompact archive on its live branch.
// upstream: packages/coding-agent/src/internal-urls/snapcompact-archive.ts,
//           packages/coding-agent/src/internal-urls/history-protocol.ts

type snapcompactArchiveSpan struct {
	start        int
	end          int
	compactionID string
}

func snapcompactArchiveSpanOf(entries []map[string]any) (snapcompactArchiveSpan, bool) {
	start := 0
	for i, entry := range entries {
		if t, _ := entry["type"].(string); t == "reset_boundary" {
			start = i + 1
		}
	}
	for i := len(entries) - 1; i >= start; i-- {
		entry := entries[i]
		if t, _ := entry["type"].(string); t != "compaction" {
			continue
		}
		if _, ok := snapcompact.ExtractArchiveFromDetails(entry["details"]); !ok {
			if _, ok := snapcompact.ExtractArchiveFromDetails(entry["preserveData"]); !ok {
				continue
			}
		}
		firstKept, _ := entry["firstKeptEntryId"].(string)
		for end := i - 1; end >= start; end-- {
			if id, _ := entries[end]["id"].(string); id == firstKept {
				cid, _ := entry["id"].(string)
				return snapcompactArchiveSpan{start: start, end: end, compactionID: cid}, true
			}
		}
	}
	return snapcompactArchiveSpan{}, false
}

func isReplacedAttempt(msg map[string]any) bool {
	rr, ok := msg["retryRecovery"].(map[string]any)
	if !ok {
		return false
	}
	status, _ := rr["status"].(string)
	return status != "continued"
}

func hasField(msg map[string]any, key string) bool {
	v, ok := msg[key]
	return ok && v != nil
}

func historyCodeFence(text, language string) string {
	longest, cur := 0, 0
	for i := 0; i < len(text); i++ {
		if text[i] == '`' {
			cur++
			if cur > longest {
				longest = cur
			}
		} else {
			cur = 0
		}
	}
	fence := strings.Repeat("`", max(3, longest+1))
	return fence + language + "\n" + text + "\n" + fence
}

func appendArchivedArguments(lines *[]string, rawArgs any) {
	args, _ := rawArgs.(map[string]any)
	start := len(*lines)
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		label := jobs.EscapeHarnessTags(key)
		value := args[key]
		text := ""
		lang := "json"
		if s, ok := value.(string); ok {
			text = jobs.EscapeHarnessTags(s)
			lang = "text"
		} else if b, err := json.MarshalIndent(value, "", "  "); err == nil {
			text = jobs.EscapeHarnessTags(string(b))
		} else {
			text = jobs.EscapeHarnessTags(fmt.Sprint(value))
			lang = "text"
		}
		if strings.Contains(text, "\n") {
			*lines = append(*lines, label+":", historyCodeFence(text, lang))
		} else {
			*lines = append(*lines, label+": "+text)
		}
	}
	if len(*lines) == start {
		*lines = append(*lines, "(no arguments)")
	}
}

func appendArchivedResult(lines *[]string, msg map[string]any, entryID string) {
	toolCallID, _ := msg["toolCallId"].(string)
	toolName, _ := msg["toolName"].(string)
	isErr, _ := msg["isError"].(bool)
	errSuffix := ""
	if isErr {
		errSuffix = " · error"
	}
	*lines = append(*lines,
		fmt.Sprintf("## result %s · %s · entry %s%s", jobs.EscapeHarnessTags(toolCallID), jobs.EscapeHarnessTags(toolName), entryID, errSuffix),
		"",
	)
	collapsedStub, _ := msg["collapsedStub"].(bool)
	if hasField(msg, "prunedAt") || collapsedStub {
		*lines = append(*lines, "[result pruned]")
		return
	}
	var texts []string
	nonText := 0
	switch content := msg["content"].(type) {
	case string:
		if content != "" {
			texts = append(texts, content)
		}
	case []any:
		for _, raw := range content {
			block, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if t, _ := block["type"].(string); t == "text" {
				if txt, _ := block["text"].(string); txt != "" {
					texts = append(texts, txt)
				}
			} else {
				nonText++
			}
		}
	}
	if len(texts) > 0 {
		*lines = append(*lines, historyCodeFence(jobs.EscapeHarnessTags(strings.Join(texts, "\n")), "text"))
	}
	if nonText > 0 {
		plural := "s"
		if nonText == 1 {
			plural = ""
		}
		*lines = append(*lines, fmt.Sprintf("[%d non-text block%s omitted]", nonText, plural))
	}
	if len(texts) == 0 && nonText == 0 {
		*lines = append(*lines, "(empty)")
	}
}

// formatSnapcompactArchive renders tool calls and results on [start, end) of
// the branch, oldest first. Prose, reasoning, summaries and retried attempts
// stay out; exchanges whose result was collapsed out of context are hidden.
func formatSnapcompactArchive(entries []map[string]any, span snapcompactArchiveSpan) string {
	lines := []string{
		"# Current branch — SnapCompact archive",
		"",
		fmt.Sprintf("Tool calls and results before the retained tail of compaction %s. Historical evidence only.", span.compactionID),
		"",
	}
	hiddenCalls := map[string]bool{}
	for i := span.start; i < span.end; i++ {
		entry := entries[i]
		if t, _ := entry["type"].(string); t != "message" {
			continue
		}
		msg, _ := entry["message"].(map[string]any)
		if role, _ := msg["role"].(string); role == "toolResult" && hasField(msg, "collapsedAt") {
			if id, _ := msg["toolCallId"].(string); id != "" {
				hiddenCalls[id] = true
			}
		}
	}
	count := 0
	for i := span.start; i < span.end; i++ {
		entry := entries[i]
		if t, _ := entry["type"].(string); t != "message" {
			continue
		}
		msg, _ := entry["message"].(map[string]any)
		entryID, _ := entry["id"].(string)
		switch role, _ := msg["role"].(string); role {
		case "assistant":
			if isReplacedAttempt(msg) {
				continue
			}
			content, _ := msg["content"].([]any)
			for _, raw := range content {
				block, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				bType, _ := block["type"].(string)
				if bType != "toolCall" && bType != "tool_use" {
					continue
				}
				id, _ := block["id"].(string)
				if hiddenCalls[id] {
					continue
				}
				name, _ := block["name"].(string)
				args := block["arguments"]
				if args == nil {
					args = block["input"]
				}
				lines = append(lines, fmt.Sprintf("## call %s · %s · entry %s", jobs.EscapeHarnessTags(id), jobs.EscapeHarnessTags(name), entryID), "")
				appendArchivedArguments(&lines, args)
				lines = append(lines, "")
				count++
			}
		case "toolResult":
			if hasField(msg, "collapsedAt") {
				continue
			}
			appendArchivedResult(&lines, msg, entryID)
			lines = append(lines, "")
			count++
		}
	}
	if count == 0 {
		lines = append(lines, "(no tool calls archived)")
	}
	return strings.TrimSpace(strings.Join(lines, "\n")) + "\n"
}

func (h *HistoryURLHandler) resolveCurrentArchive(c urls.Context, u urls.URL) (*urls.Resource, error) {
	var zero sdk.Context
	if c.SDK == zero {
		return nil, errors.New("history://current/archive: no SnapCompact archive on the caller's own live session")
	}
	entries, ok, err := activeBranchRawEntries(c.SDK)
	if err != nil {
		return nil, fmt.Errorf("history://current/archive: %w", err)
	}
	if !ok {
		return nil, errors.New("history://current/archive: no SnapCompact archive on the caller's own live session")
	}
	span, found := snapcompactArchiveSpanOf(entries)
	if !found {
		return nil, errors.New("history://current/archive: no SnapCompact archive on the caller's own live session")
	}
	content := formatSnapcompactArchive(entries, span)
	return &urls.Resource{
		URL:         u.Href,
		Content:     content,
		ContentType: "text/markdown",
		Notes:       []string{"Source: caller-bound live session branch (SnapCompact archive, tool calls and results)"},
	}, nil
}
