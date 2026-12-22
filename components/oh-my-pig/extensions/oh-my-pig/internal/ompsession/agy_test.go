package ompsession

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func agyTestStep(stepIndex *int, typ string, extra map[string]any) map[string]any {
	src := "MODEL"
	switch typ {
	case "USER_INPUT":
		src = "USER_EXPLICIT"
	case "SYSTEM_MESSAGE":
		src = "SYSTEM"
	}
	sec := 0
	if stepIndex != nil {
		sec = *stepIndex
	}
	m := map[string]any{
		"source":     src,
		"type":       typ,
		"status":     "DONE",
		"created_at": time.Date(2026, 12, 9, 21, 1, sec%60, 0, time.UTC).Format(time.RFC3339),
	}
	if stepIndex != nil {
		m["step_index"] = *stepIndex
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func intPtr(v int) *int { return &v }

func writeAgyJSONL(t *testing.T, filePath string, rows []map[string]any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, r := range rows {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(b))
	}
	if err := os.WriteFile(filePath, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readImportedJSONL(t *testing.T, filePath string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("invalid jsonl line %q: %v", line, err)
		}
		out = append(out, rec)
	}
	return out
}

func TestDefaultAgyAppDataDirEnv(t *testing.T) {
	custom := filepath.Join(t.TempDir(), "custom-gemini")
	got := DefaultAgyAppDataDirEnv(func(k string) string {
		if k == "ANTIGRAVITY_GEMINI_DIR" {
			return custom
		}
		return ""
	}, "/home/user")
	want := filepath.Join(custom, "antigravity-cli")
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	gotDef := DefaultAgyAppDataDirEnv(func(string) string { return "" }, "/home/user")
	wantDef := filepath.Join("/home/user", ".gemini", "antigravity-cli")
	if gotDef != wantDef {
		t.Fatalf("default got %q, want %q", gotDef, wantDef)
	}
}

func TestAgyStoreListAndAnnotations(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".gemini", "antigravity-cli")
	id1 := "99195086-3d87-4ce8-902d-20c3337ad91c"
	id2 := "bad79f30-5c08-48b3-b6bc-86b32b914687"
	idNoTranscript := "00000000-0000-0000-0000-000000000000"
	workspace := filepath.Join(t.TempDir(), "agy-work")

	writeAgyJSONL(t, filepath.Join(root, "brain", id1, ".system_generated", "logs", "transcript_full.jsonl"), []map[string]any{
		agyTestStep(intPtr(0), "USER_INPUT", map[string]any{"content": "hello", "created_at": "2026-12-09T20:00:00Z"}),
	})
	writeAgyJSONL(t, filepath.Join(root, "brain", id2, ".system_generated", "logs", "transcript_full.jsonl"), []map[string]any{
		agyTestStep(intPtr(0), "USER_INPUT", map[string]any{"content": "world", "created_at": "2026-12-09T20:05:00Z"}),
	})
	if err := os.MkdirAll(filepath.Join(root, "brain", idNoTranscript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "annotations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "annotations", id1+".pbtxt"), []byte("title: \"Agy \\\"Showcase\\\"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeAgyJSONL(t, filepath.Join(root, "history.jsonl"), []map[string]any{
		{"display": "/logout", "timestamp": 1796849628174, "workspace": workspace, "type": "slash_command", "conversationId": ""},
		{"display": "first prompt", "timestamp": 1796850068948, "workspace": workspace, "conversationId": id1},
	})

	store := NewAgyStore(root)
	sessions, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 {
		t.Fatalf("listed %d sessions, want 2: %+v", len(sessions), sessions)
	}
	var found1 *AgySessionInfo
	for i := range sessions {
		if sessions[i].ID == id1 {
			found1 = &sessions[i]
		}
	}
	if found1 == nil {
		t.Fatalf("missing session %s", id1)
	}
	if found1.Cwd != workspace || found1.Title != `Agy "Showcase"` || found1.FirstMessage != "first prompt" {
		t.Fatalf("unexpected info: %+v", found1)
	}
	if found1.Created.UTC().Format(time.RFC3339) != "2026-12-09T20:00:00Z" {
		t.Fatalf("created = %v, want 2026-12-09T20:00:00Z", found1.Created)
	}
}

func TestFromAgyOutOfOrderStepsAndDeferredContext(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".gemini", "antigravity-cli")
	id := "99195086-3d87-4ce8-902d-20c3337ad91c"
	src := filepath.Join(root, "brain", id, ".system_generated", "logs", "transcript_full.jsonl")
	dst := filepath.Join(t.TempDir(), "out.jsonl")

	writeAgyJSONL(t, src, []map[string]any{
		agyTestStep(intPtr(0), "USER_INPUT", map[string]any{
			"content": "<USER_REQUEST>\nlist files\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: now.\n</ADDITIONAL_METADATA>",
		}),
		agyTestStep(intPtr(1), "PLANNER_RESPONSE", map[string]any{
			"model":             "mystery-model",
			"input_tokens":      100,
			"output_tokens":     20,
			"cache_read_tokens": 5,
			"thinking":          "Plan the listing",
			"content":           "Listing now.",
			"tool_calls": []map[string]any{
				{"name": "run_command", "args": map[string]any{"CommandLine": "ls", "WaitMsBeforeAsync": 5000}},
				{"name": "read_file", "args": map[string]any{"Path": "missing.txt"}},
			},
		}),
		agyTestStep(intPtr(3), "GENERIC", map[string]any{
			"status":  "ERROR",
			"content": "Created At: a\nCompleted At: b\nfile not found",
		}),
		agyTestStep(intPtr(4), "SYSTEM_MESSAGE", map[string]any{
			"content": "subagent finished",
		}),
		agyTestStep(intPtr(2), "GENERIC", map[string]any{
			"content": "Step Id: 2\nCreated At: a\nCompleted At: b\nCommand exited with code 0.",
		}),
		agyTestStep(intPtr(5), "ERROR_MESSAGE", map[string]any{
			"source": "SYSTEM",
			"error":  "HTTP 429",
		}),
		agyTestStep(intPtr(6), "PLANNER_RESPONSE", map[string]any{
			"model":   "mystery-model",
			"content": "Done.",
		}),
	})

	res, err := FromAgy(src, dst)
	if err != nil {
		t.Fatal(err)
	}
	if res.SourceID != id || res.Entries == 0 {
		t.Fatalf("unexpected result: %+v", res)
	}

	records := readImportedJSONL(t, dst)
	if records[0]["type"] != "session" || records[0]["version"] != float64(3) {
		t.Fatalf("unexpected header: %+v", records[0])
	}

	var roles []string
	var toolResults []map[string]any
	var customMsg map[string]any
	var firstAssistant map[string]any
	var errorAssistant map[string]any
	for _, r := range records[1:] {
		typ, _ := r["type"].(string)
		if typ == "custom" {
			continue
		}
		if typ == "message" {
			msg := r["message"].(map[string]any)
			role, _ := msg["role"].(string)
			roles = append(roles, role)
			switch role {
			case "assistant":
				if firstAssistant == nil {
					firstAssistant = msg
				} else if msg["stopReason"] == "error" {
					errorAssistant = msg
				}
			case "toolResult":
				toolResults = append(toolResults, msg)
			}
		} else {
			roles = append(roles, typ)
			if typ == "custom_message" {
				customMsg = r
			}
		}
	}

	wantRoles := []string{"user", "assistant", "toolResult", "toolResult", "custom_message", "assistant", "assistant"}
	if !reflect.DeepEqual(roles, wantRoles) {
		t.Fatalf("roles = %v, want %v", roles, wantRoles)
	}

	userMsg := records[1]["message"].(map[string]any)
	userContent := userMsg["content"].([]any)
	if userContent[0].(map[string]any)["text"] != "list files" {
		t.Fatalf("user text = %v, want 'list files'", userContent[0])
	}

	blocks := firstAssistant["content"].([]any)
	if len(blocks) != 4 {
		t.Fatalf("expected 4 content blocks on planner, got %d: %+v", len(blocks), blocks)
	}
	if blocks[2].(map[string]any)["id"] != "agy-1-0" || blocks[2].(map[string]any)["name"] != "bash" {
		t.Fatalf("unexpected bash call: %+v", blocks[2])
	}
	if blocks[3].(map[string]any)["id"] != "agy-1-1" || blocks[3].(map[string]any)["name"] != "read" {
		t.Fatalf("unexpected read call: %+v", blocks[3])
	}
	if toolResults[0]["toolCallId"] != "agy-1-0" || toolResults[0]["isError"] != false {
		t.Fatalf("unexpected first toolResult: %+v", toolResults[0])
	}
	if toolResults[0]["content"].([]any)[0].(map[string]any)["text"] != "(no output, exit code 0)" {
		t.Fatalf("unexpected bash empty output: %+v", toolResults[0]["content"])
	}
	if toolResults[1]["toolCallId"] != "agy-1-1" || toolResults[1]["isError"] != true {
		t.Fatalf("unexpected second toolResult: %+v", toolResults[1])
	}
	if toolResults[1]["content"].([]any)[0].(map[string]any)["text"] != "file not found" {
		t.Fatalf("unexpected read error output: %+v", toolResults[1]["content"])
	}
	if errorAssistant == nil || errorAssistant["errorMessage"] != "HTTP 429" {
		t.Fatalf("unexpected errorAssistant: %+v", errorAssistant)
	}
	if customMsg == nil || customMsg["customType"] != "agy-system" {
		t.Fatalf("unexpected customMsg: %+v", customMsg)
	}
}

func TestFromAgyWithoutStepIndexAndFailedCancelledTurns(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "transcript_full.jsonl")
	dst := filepath.Join(dir, "out.jsonl")

	writeAgyJSONL(t, src, []map[string]any{
		agyTestStep(nil, "USER_INPUT", map[string]any{"content": "go"}),
		agyTestStep(nil, "PLANNER_RESPONSE", map[string]any{
			"tool_calls": []map[string]any{
				{"name": "a", "args": map[string]any{}},
				{"name": "b", "args": map[string]any{}},
			},
		}),
		agyTestStep(nil, "GENERIC", map[string]any{"content": "result a"}),
		agyTestStep(nil, "SYSTEM_MESSAGE", map[string]any{"content": "notice"}),
		agyTestStep(nil, "GENERIC", map[string]any{"content": "result b"}),
		agyTestStep(nil, "EPHEMERAL_MESSAGE", map[string]any{"content": "ephemeral hint"}),
		agyTestStep(nil, "PLANNER_RESPONSE", map[string]any{"status": "ERROR", "error": "model overloaded"}),
		agyTestStep(nil, "PLANNER_RESPONSE", map[string]any{"status": "CANCELED"}),
		agyTestStep(nil, "CHECKPOINT", map[string]any{"source": "SYSTEM", "content": "Summary of work."}),
	})

	if _, err := ImportAgySession(src, dst); err != nil {
		t.Fatal(err)
	}
	records := readImportedJSONL(t, dst)

	var types []string
	var toolIDs = map[string]bool{}
	var hasEphemeralExcluded bool
	var hasCancelledEmpty bool
	var hasCompaction bool
	for _, r := range records[1:] {
		typ, _ := r["type"].(string)
		if typ == "custom" {
			continue
		}
		if typ == "message" {
			msg := r["message"].(map[string]any)
			role, _ := msg["role"].(string)
			types = append(types, role)
			if role == "assistant" {
				for _, b := range msg["content"].([]any) {
					bm := b.(map[string]any)
					if bm["type"] == "toolCall" {
						toolIDs[bm["id"].(string)] = true
					}
				}
				if msg["stopReason"] == "aborted" && len(msg["content"].([]any)) == 0 {
					hasCancelledEmpty = true
				}
			}
		} else {
			types = append(types, typ)
			if typ == "custom_message" && r["excludeFromContext"] == true {
				hasEphemeralExcluded = true
			}
			if typ == "compaction" && r["summary"] == "Summary of work." {
				hasCompaction = true
			}
		}
	}

	want := []string{"user", "assistant", "toolResult", "toolResult", "custom_message", "custom_message", "assistant", "assistant", "compaction"}
	if !reflect.DeepEqual(types, want) {
		t.Fatalf("types = %v, want %v", types, want)
	}
	if len(toolIDs) != 2 {
		t.Fatalf("expected 2 unique toolCall ids, got %v", toolIDs)
	}
	if !hasEphemeralExcluded || !hasCancelledEmpty || !hasCompaction {
		t.Fatalf("missing expected flags: ephemeral=%v cancelled=%v compaction=%v", hasEphemeralExcluded, hasCancelledEmpty, hasCompaction)
	}
}

func TestFromAgyMediaChunkedAndCompactTools(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".gemini", "antigravity-cli")
	id := "c3f45192-b569-4b33-bc7b-ef6df90a8772"
	logs := filepath.Join(root, "brain", id, ".system_generated", "logs")
	mediaDir := filepath.Join(logs, "media")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 13, 0x49, 0x48, 0x44, 0x52, 0, 0, 0, 1, 0, 0, 0, 1, 8, 2, 0, 0, 0}
	saved := filepath.Join(mediaDir, "step_0.png")
	outside := filepath.Join(t.TempDir(), "outside.png")
	if err := os.WriteFile(saved, png, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, png, 0o600); err != nil {
		t.Fatal(err)
	}

	// Torn top-level file -> must fall back to sorted chunks/transcript_full/*.jsonl.
	if err := os.WriteFile(filepath.Join(logs, "transcript_full.jsonl"), []byte("{torn\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	chunksDir := filepath.Join(logs, "chunks", "transcript_full")
	writeAgyJSONL(t, filepath.Join(chunksDir, "00000001.jsonl"), []map[string]any{
		agyTestStep(intPtr(1), "PLANNER_RESPONSE", map[string]any{
			"tool_calls": []map[string]any{
				{"name": "run_command", "args": map[string]any{"CommandLine": "make", "toolSummary": "Build"}},
				{"name": "read_file", "args": map[string]any{"Path": "/w/a.ts", "StartLine": 3, "EndLine": 4}},
				{"name": "edit_file", "args": map[string]any{"Path": "/w/a.ts", "Target": "beta", "Replacement": "gamma"}},
				{"name": "run_command", "args": map[string]any{"CommandLine": "false"}},
			},
		}),
		agyTestStep(intPtr(2), "GENERIC", map[string]any{"content": "Created At: a\nCommand exited with code 0.\n\nCommand output:\nok\r\ndone\r\n"}),
		agyTestStep(intPtr(3), "GENERIC", map[string]any{"content": "Created At: a\nShowing lines 3-4 of 9\n3: alpha\n4: beta"}),
		agyTestStep(intPtr(4), "GENERIC", map[string]any{"content": "Created At: a\nMade 1 replacement in /w/a.ts starting at line 4 (+1/-1 lines)."}),
		agyTestStep(intPtr(5), "GENERIC", map[string]any{"content": "Created At: a\nCommand exited with code 1.\n\nNo output from the command."}),
	})
	writeAgyJSONL(t, filepath.Join(chunksDir, "00000000.jsonl"), []map[string]any{
		agyTestStep(intPtr(0), "USER_INPUT", map[string]any{
			"source":  "USER_IMPLICIT",
			"content": "<USER_REQUEST>\nreview this\n</USER_REQUEST>",
			"media": []map[string]any{
				{"mime_type": "image/png", "uri": "file://" + filepath.ToSlash(saved)},
				{"mime_type": "image/png", "uri": "file://" + filepath.ToSlash(outside)},
				{"mime_type": "image/png", "uri": "file://" + filepath.ToSlash(filepath.Join(mediaDir, "gone.png"))},
			},
		}),
	})

	dst := filepath.Join(t.TempDir(), "chunked.jsonl")
	if _, err := FromAgy(id, dst, AgyImportOptions{Root: root}); err != nil {
		t.Fatal(err)
	}
	records := readImportedJSONL(t, dst)
	user := records[1]["message"].(map[string]any)
	if user["synthetic"] != true {
		t.Fatalf("expected synthetic=true, got %v", user["synthetic"])
	}
	uContent := user["content"].([]any)
	wantBase64 := base64.StdEncoding.EncodeToString(png)
	if len(uContent) != 4 || uContent[3].(map[string]any)["data"] != wantBase64 {
		t.Fatalf("unexpected user media content: %+v", uContent)
	}

	readRes := records[4]["message"].(map[string]any)
	if readRes["content"].([]any)[0].(map[string]any)["text"] != "3:alpha\n4:beta" {
		t.Fatalf("unexpected read content: %+v", readRes["content"])
	}
	editRes := records[5]["message"].(map[string]any)
	editDet := editRes["details"].(map[string]any)
	if editDet["diff"] != "-4|beta\n+4|gamma" || editDet["firstChangedLine"] != float64(4) {
		t.Fatalf("unexpected edit details: %+v", editDet)
	}
	failRes := records[6]["message"].(map[string]any)
	if failRes["isError"] != true || failRes["content"].([]any)[0].(map[string]any)["text"] != "(no output)\n\n[exit code 1]" {
		t.Fatalf("unexpected failed bash result: %+v", failRes)
	}

	// Compact transcript fallback with empty chunks dir and JSON-encoded arguments.
	root2 := filepath.Join(t.TempDir(), ".gemini", "antigravity-cli")
	logs2 := filepath.Join(root2, "brain", id, ".system_generated", "logs")
	if err := os.MkdirAll(filepath.Join(logs2, "chunks", "transcript_full"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeAgyJSONL(t, filepath.Join(logs2, "transcript.jsonl"), []map[string]any{
		agyTestStep(intPtr(0), "USER_INPUT", map[string]any{"content": "check build"}),
		agyTestStep(intPtr(1), "PLANNER_RESPONSE", map[string]any{
			"tool_calls": []map[string]any{
				{"name": "run_command", "args": map[string]any{"CommandLine": `"go test"`, "WaitMsBeforeAsync": "5000"}},
				{"name": "read_file", "args": map[string]any{"Path": `"a.go"`, "StartLine": "3", "EndLine": "5"}},
			},
		}),
	})
	dst2 := filepath.Join(t.TempDir(), "compact.jsonl")
	if _, err := FromAgy(id, dst2, AgyImportOptions{Root: root2}); err != nil {
		t.Fatal(err)
	}
	rec2 := readImportedJSONL(t, dst2)
	asst2 := rec2[2]["message"].(map[string]any)["content"].([]any)
	if asst2[0].(map[string]any)["arguments"].(map[string]any)["command"] != "go test" {
		t.Fatalf("compact command not unquoted: %+v", asst2[0])
	}
	if asst2[1].(map[string]any)["arguments"].(map[string]any)["path"] != "a.go:3-5" {
		t.Fatalf("compact read path mismatch: %+v", asst2[1])
	}
}

func TestFromAgyErrorPaths(t *testing.T) {
	if _, err := FromAgy("", filepath.Join(t.TempDir(), "out.jsonl")); err == nil {
		t.Fatal("expected error for empty src")
	}
	if _, err := FromAgy("/nonexistent/transcript.jsonl", ""); err == nil {
		t.Fatal("expected error for empty dst")
	}
	missing := filepath.Join(t.TempDir(), "missing.jsonl")
	if _, err := FromAgy(missing, filepath.Join(t.TempDir(), "out.jsonl")); err == nil || !strings.Contains(err.Error(), "no readable steps") {
		t.Fatalf("expected 'no readable steps' error, got %v", err)
	}
	torn := filepath.Join(t.TempDir(), "torn.jsonl")
	if err := os.WriteFile(torn, []byte("{broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := FromAgy(torn, filepath.Join(t.TempDir(), "out.jsonl")); err == nil || !strings.Contains(err.Error(), "no readable steps") {
		t.Fatalf("expected 'no readable steps' error for torn file, got %v", err)
	}
	store := NewAgyStore(t.TempDir())
	if _, err := store.Import(AgySessionInfo{Source: "claude", ID: "x", Path: torn}, filepath.Join(t.TempDir(), "out.jsonl")); err == nil || !strings.Contains(err.Error(), "cannot load claude session") {
		t.Fatalf("expected source mismatch error, got %v", err)
	}
}
