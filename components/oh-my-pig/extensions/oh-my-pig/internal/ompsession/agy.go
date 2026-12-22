package ompsession

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	agyAppDataDirName    = "antigravity-cli"
	agyFullTranscript    = "transcript_full.jsonl"
	agyCompactTranscript = "transcript.jsonl"
	agyProvider          = "antigravity-cli"
	agyAPI               = "antigravity-acp"
	agyMaxImageBytes     = 20 * 1024 * 1024
)

var (
	agyToolOutputHeaderRe = regexp.MustCompile(`^(?:Step Id: \d+\n)?Created At: [^\n]*\n(?:Completed At: [^\n]*\n)?`)
	agyUserRequestRe      = regexp.MustCompile(`<USER_REQUEST>\n?([\s\S]*?)\n?</USER_REQUEST>`)
	agyAnnotationTitleRe  = regexp.MustCompile(`(?m)^title:\s*"((?:[^"\\]|\\.)*)"`)
	agyTruncatedRe        = regexp.MustCompile(`^The tool's output was truncated[^\n]*\n\nHere is a preview with the middle of the output truncated:\n`)
	agyExitRe             = regexp.MustCompile(`^Command exited with code (-?\d+)\.(?:\n\n(?:Command output:\n|No output from the command\.))?`)
	agyReadHeaderRe       = regexp.MustCompile(`^Showing lines \d+-\d+ of \d+\n`)
	agyReadRowRe          = regexp.MustCompile(`^(\d+): ?(.*)$`)
	agyReplacedAtRe       = regexp.MustCompile(`^Made 1 replacement in .* starting at line (\d+) `)
	agyWhitespaceRe       = regexp.MustCompile(`\s+`)
)

// AgySessionInfo describes one discovered Antigravity CLI (`agy`) conversation.
// upstream: packages/coding-agent/src/session/foreign-session-store.ts ForeignSessionInfo
type AgySessionInfo struct {
	Source       string
	ID           string
	Path         string
	Cwd          string
	Title        string
	Created      time.Time
	Modified     time.Time
	FirstMessage string
}

// AgyImportOptions configures FromAgy / ImportAgySession.
type AgyImportOptions struct {
	// Root overrides the agy app data directory (defaults to DefaultAgyAppDataDir(),
	// or is inferred from a `.../brain/<id>/.system_generated/logs/...` path).
	Root string
	// SessionID sets the target PiG session ID (random hex ID when empty).
	SessionID string
	// SourceID sets the original agy conversation ID recorded in provenance.
	SourceID string
	// Cwd overrides the working directory recorded in the PiG session header.
	Cwd string
	// Title overrides the session title written to session_info.
	Title string
}

// AgyImportResult describes a written PiG session imported from Antigravity CLI.
type AgyImportResult struct {
	SessionID string
	SourceID  string
	Title     string
	Cwd       string
	Entries   int
	Bytes     int64
}

// DefaultAgyAppDataDir returns agy's app data directory:
// `$ANTIGRAVITY_GEMINI_DIR/antigravity-cli` or `~/.gemini/antigravity-cli`.
// upstream: packages/coding-agent/src/session/agy-session-store.ts:171-173
func DefaultAgyAppDataDir() string {
	home, _ := os.UserHomeDir()
	return DefaultAgyAppDataDirEnv(os.Getenv, home)
}

// DefaultAgyAppDataDirEnv is DefaultAgyAppDataDir with injectable env and home directory.
func DefaultAgyAppDataDirEnv(getenv func(string) string, home string) string {
	base := ""
	if getenv != nil {
		base = strings.TrimSpace(getenv("ANTIGRAVITY_GEMINI_DIR"))
	}
	if base == "" {
		if home == "" {
			base = ".gemini"
		} else {
			base = filepath.Join(home, ".gemini")
		}
	}
	return filepath.Join(base, agyAppDataDirName)
}

// AgyStore lists and imports Antigravity CLI (`agy`) JSONL sessions without SQLite.
// upstream: packages/coding-agent/src/session/agy-session-store.ts AgySessionStore
type AgyStore struct {
	root string
}

// NewAgyStore constructs an AgyStore rooted at root (defaults to DefaultAgyAppDataDir when empty).
func NewAgyStore(root string) *AgyStore {
	if strings.TrimSpace(root) == "" {
		root = DefaultAgyAppDataDir()
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	return &AgyStore{root: filepath.Clean(root)}
}

type agyIndexEntry struct {
	title        string
	firstMessage string
	cwd          string
	modifiedMs   int64
}

// List discovers conversations from `history.jsonl` and `brain/<id>` transcripts on disk.
// Sorted by Modified descending, then ID ascending.
func (s *AgyStore) List() ([]AgySessionInfo, error) {
	index := make(map[string]*agyIndexEntry)
	readAgyHistoryIndex(s.root, index)

	if entries, err := os.ReadDir(filepath.Join(s.root, "brain")); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			if _, ok := index[entry.Name()]; !ok {
				index[entry.Name()] = &agyIndexEntry{}
			}
		}
	}

	fallbackCwd, err := os.Getwd()
	if err != nil {
		fallbackCwd = "."
	}

	var sessions []AgySessionInfo
	for id, entry := range index {
		transcriptPath, modTime, ok := findAgyTranscript(s.root, id)
		if !ok {
			continue
		}
		createdMs, hasCreated := firstAgyStepTimeMs(transcriptPath)
		if !hasCreated {
			createdMs = modTime.UnixMilli()
		}
		modMs := max(entry.modifiedMs, modTime.UnixMilli())
		cwd := entry.cwd
		if cwd == "" {
			cwd = fallbackCwd
		}
		title := entry.title
		if title == "" {
			title = readAgyAnnotationTitle(s.root, id)
		}
		sessions = append(sessions, AgySessionInfo{
			Source:       "agy",
			ID:           id,
			Path:         transcriptPath,
			Cwd:          cwd,
			Title:        title,
			Created:      time.UnixMilli(createdMs).UTC(),
			Modified:     time.UnixMilli(modMs).UTC(),
			FirstMessage: entry.firstMessage,
		})
	}

	sort.Slice(sessions, func(i, j int) bool {
		ti := sessions[i].Modified.UnixMilli()
		tj := sessions[j].Modified.UnixMilli()
		if ti != tj {
			return ti > tj
		}
		return sessions[i].ID < sessions[j].ID
	})
	return sessions, nil
}

// Import converts one listed AgySessionInfo into a PiG v3 JSONL session at dst.
func (s *AgyStore) Import(info AgySessionInfo, dst string, opts ...AgyImportOptions) (AgyImportResult, error) {
	if info.Source != "" && info.Source != "agy" {
		return AgyImportResult{}, fmt.Errorf("cannot load %s session with Agy store", info.Source)
	}
	var opt AgyImportOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	if opt.Root == "" {
		opt.Root = s.root
	}
	if opt.SourceID == "" {
		opt.SourceID = info.ID
	}
	if opt.Cwd == "" {
		opt.Cwd = info.Cwd
	}
	if opt.Title == "" {
		opt.Title = info.Title
	}
	return importAgyResolved(info.Path, info.Created, dst, opt)
}

// FromAgy imports an Antigravity CLI (`agy`) JSONL transcript (or conversation ID under
// DefaultAgyAppDataDir / opts.Root) into a PiG v3 JSONL session file at dst.
// upstream: packages/coding-agent/src/session/agy-session-store.ts (PR #22386)
func FromAgy(src, dst string, opts ...AgyImportOptions) (AgyImportResult, error) {
	var opt AgyImportOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	src = strings.TrimSpace(src)
	if src == "" {
		return AgyImportResult{}, errors.New("agy source path or conversation ID is required")
	}

	// Allow passing a bare conversation ID when src does not exist on disk.
	if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) && !strings.ContainsAny(src, `/\`) && !strings.HasSuffix(src, ".jsonl") {
		root := opt.Root
		if root == "" {
			root = DefaultAgyAppDataDir()
		}
		if transcriptPath, _, ok := findAgyTranscript(root, src); ok {
			if opt.Root == "" {
				opt.Root = root
			}
			if opt.SourceID == "" {
				opt.SourceID = src
			}
			src = transcriptPath
		}
	}

	if abs, err := filepath.Abs(src); err == nil {
		src = abs
	}
	inferredRoot, inferredID := inferAgyRootAndID(src)
	if opt.Root == "" {
		opt.Root = inferredRoot
	}
	if opt.SourceID == "" {
		opt.SourceID = inferredID
	}

	return importAgyResolved(src, time.Time{}, dst, opt)
}

// ImportAgySession imports an Antigravity CLI (`agy`) session into a PiG v3 JSONL session at dst.
func ImportAgySession(src, dst string, opts ...AgyImportOptions) (AgyImportResult, error) {
	return FromAgy(src, dst, opts...)
}

func importAgyResolved(srcPath string, createdHint time.Time, dst string, opt AgyImportOptions) (AgyImportResult, error) {
	if strings.TrimSpace(dst) == "" {
		return AgyImportResult{}, errors.New("destination path is required")
	}

	// Build ordered transcript candidates: srcPath first, then any sibling form under root/brain/<id>.
	candidates := []string{srcPath}
	if opt.Root != "" && opt.SourceID != "" {
		for _, cand := range agyTranscriptCandidates(opt.Root, opt.SourceID) {
			if cand != srcPath {
				candidates = append(candidates, cand)
			}
		}
	}

	var (
		steps   []map[string]any
		source  string
		failure error
	)
	for _, cand := range candidates {
		loaded, err := readAgySteps(cand)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) && failure == nil {
				failure = err
			}
			continue
		}
		if len(loaded) == 0 {
			continue
		}
		steps = loaded
		source = cand
		break
	}
	if len(steps) == 0 {
		idLabel := opt.SourceID
		if idLabel == "" {
			idLabel = srcPath
		}
		if failure != nil {
			return AgyImportResult{}, fmt.Errorf("Antigravity session %s at %s has no readable steps: %w", idLabel, srcPath, failure)
		}
		return AgyImportResult{}, fmt.Errorf("Antigravity session %s at %s has no readable steps", idLabel, srcPath)
	}

	steps = orderAgySteps(steps)
	compact := filepath.Base(source) == agyCompactTranscript

	var mediaDir string
	if logsDir := resolveAgyLogsDir(source, opt.Root, opt.SourceID); logsDir != "" {
		if realMedia, err := filepath.EvalSymlinks(filepath.Join(logsDir, "media")); err == nil {
			if st, serr := os.Stat(realMedia); serr == nil && st.IsDir() {
				mediaDir = realMedia
			}
		}
	}

	title := opt.Title
	if title == "" && opt.Root != "" && opt.SourceID != "" {
		title = readAgyAnnotationTitle(opt.Root, opt.SourceID)
	}

	cwd := opt.Cwd
	if cwd == "" && opt.Root != "" && opt.SourceID != "" {
		idx := make(map[string]*agyIndexEntry)
		readAgyHistoryIndex(opt.Root, idx)
		if e, ok := idx[opt.SourceID]; ok && e.cwd != "" {
			cwd = e.cwd
		}
	}
	if cwd == "" {
		if wd, err := os.Getwd(); err == nil {
			cwd = wd
		} else {
			cwd = "."
		}
	}

	fallbackMs := createdHint.UnixMilli()
	if fallbackMs <= 0 {
		if firstMs, ok := firstAgyStepTimeFromSlice(steps); ok {
			fallbackMs = firstMs
		} else {
			fallbackMs = time.Now().UnixMilli()
		}
	}

	converted := convertAgySteps(steps, compact, mediaDir, fallbackMs)
	sessionID := opt.SessionID
	if sessionID == "" {
		sessionID = newRandomHexID()
	}

	headerTS := time.UnixMilli(fallbackMs).UTC().Format(time.RFC3339Nano)
	return writeAgyPigSession(dst, sessionID, headerTS, cwd, title, opt.SourceID, source, converted)
}

type agyConvertedKind int

const (
	agyKindMessage agyConvertedKind = iota
	agyKindContext
	agyKindCompaction
)

type agyConvertedEntry struct {
	kind      agyConvertedKind
	timestamp int64
	message   map[string]any
	context   *agyContextEntry
	summary   string
}

type agyContextEntry struct {
	content            []map[string]any
	details            map[string]any
	excludeFromContext bool
}

type agyToolCall struct {
	id        string
	name      string
	args      map[string]any
	intent    string
	origName  string
	rawArgs   map[string]any
	hasNative bool
}

func convertAgySteps(steps []map[string]any, compact bool, mediaDir string, fallbackMs int64) []agyConvertedEntry {
	var converted []agyConvertedEntry
	var deferred []agyConvertedEntry
	var calls []*agyToolCall
	pending := 0
	var plannerIndex *int
	resultOrdinal := 0
	plannerOrdinal := 0
	modelLabel := "unknown"
	fallback := fallbackMs

	closeBatch := func() {
		calls = nil
		pending = 0
		converted = append(converted, deferred...)
		deferred = nil
	}
	pushContext := func(entry agyConvertedEntry) {
		if pending > 0 {
			deferred = append(deferred, entry)
		} else {
			converted = append(converted, entry)
		}
	}

	for _, step := range steps {
		stepType := agyStringField(step, "type", "UNSPECIFIED")
		source := agyStringField(step, "source", "")
		status := agyStringField(step, "status", "")
		stepIndex, hasStepIndex := agyIntField(step, "step_index")
		ts := agyTimestampMs(step["created_at"], fallback)
		if ts > fallback {
			fallback = ts
		}
		content, _ := step["content"].(string)
		errText := agyStringField(step, "error", "")
		images, notes := agyMediaParts(step["media"], mediaDir)
		failed := status == "ERROR" || status == "INVALID" || status == "CANCELED" || status == "INTERRUPTED"

		switch stepType {
		case "USER_INPUT":
			closeBatch()
			parts := agyTextParts(agyUserRequestText(content), notes, images)
			if len(parts) == 0 {
				continue
			}
			msg := map[string]any{
				"role":      "user",
				"content":   parts,
				"timestamp": ts,
			}
			if source == "USER_IMPLICIT" {
				msg["synthetic"] = true
			}
			converted = append(converted, agyConvertedEntry{
				kind:      agyKindMessage,
				timestamp: ts,
				message:   msg,
			})
			continue

		case "PLANNER_RESPONSE":
			closeBatch()
			plannerOrdinal++
			if label := agyStringField(step, "model", ""); label != "" && label != modelLabel {
				modelLabel = label
			}
			key := fmt.Sprintf("p%d", plannerOrdinal)
			if hasStepIndex {
				key = strconv.Itoa(stepIndex)
			}

			var blocks []map[string]any
			if thinking := agyStringField(step, "thinking", ""); thinking != "" {
				blocks = append(blocks, map[string]any{
					"type":     "thinking",
					"thinking": thinking,
				})
			}
			if content != "" {
				blocks = append(blocks, map[string]any{
					"type": "text",
					"text": content,
				})
			}
			blocks = append(blocks, agyAssistantMediaNotes(notes, len(images))...)

			rawCalls, _ := step["tool_calls"].([]any)
			calls = make([]*agyToolCall, len(rawCalls))
			for ordinal, raw := range rawCalls {
				rawMap, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				name := agyStringField(rawMap, "name", "")
				if name == "" {
					continue
				}
				rawArgs := agyToolArguments(rawMap["args"], compact)
				tc := translateAgyToolCall(fmt.Sprintf("agy-%s-%d", key, ordinal), name, rawArgs)
				callBlock := map[string]any{
					"type":      "toolCall",
					"id":        tc.id,
					"name":      tc.name,
					"arguments": tc.args,
				}
				if tc.intent != "" {
					callBlock["intent"] = tc.intent
				}
				blocks = append(blocks, callBlock)
				calls[ordinal] = tc
				pending++
			}
			if hasStepIndex {
				idxCopy := stepIndex
				plannerIndex = &idxCopy
			} else {
				plannerIndex = nil
			}
			resultOrdinal = 0

			stopReason := "stop"
			switch {
			case status == "ERROR" || status == "INVALID":
				stopReason = "error"
			case status == "CANCELED" || status == "INTERRUPTED":
				stopReason = "aborted"
			case pending > 0:
				stopReason = "toolUse"
			}
			if len(blocks) == 0 && stopReason != "error" && stopReason != "aborted" {
				continue
			}
			if blocks == nil {
				blocks = []map[string]any{}
			}
			msg := map[string]any{
				"role":       "assistant",
				"content":    blocks,
				"api":        agyAPI,
				"provider":   agyProvider,
				"model":      modelLabel,
				"usage":      agyUsage(step),
				"stopReason": stopReason,
				"timestamp":  ts,
			}
			if stopReason == "error" {
				if errText != "" {
					msg["errorMessage"] = errText
				} else {
					msg["errorMessage"] = "Antigravity planner step failed"
				}
			}
			converted = append(converted, agyConvertedEntry{
				kind:      agyKindMessage,
				timestamp: ts,
				message:   msg,
			})
			continue

		case "ERROR_MESSAGE":
			blocks := agyAssistantMediaNotes(notes, len(images))
			if blocks == nil {
				blocks = []map[string]any{}
			}
			errMsg := errText
			if errMsg == "" {
				if content != "" {
					errMsg = content
				} else {
					errMsg = "Antigravity reported an error"
				}
			}
			msg := map[string]any{
				"role":         "assistant",
				"content":      blocks,
				"api":          agyAPI,
				"provider":     agyProvider,
				"model":        modelLabel,
				"usage":        agyEmptyUsage(),
				"stopReason":   "error",
				"errorMessage": errMsg,
				"timestamp":    ts,
			}
			pushContext(agyConvertedEntry{
				kind:      agyKindMessage,
				timestamp: ts,
				message:   msg,
			})
			continue

		case "CHECKPOINT":
			closeBatch()
			summary := content
			if summary == "" {
				summary = "Context compacted by Antigravity."
			}
			converted = append(converted, agyConvertedEntry{
				kind:      agyKindCompaction,
				timestamp: ts,
				summary:   summary,
			})
			continue
		}

		if source == "MODEL" {
			ordinal := resultOrdinal
			if hasStepIndex && plannerIndex != nil {
				ordinal = stepIndex - *plannerIndex - 1
			}
			resultOrdinal++
			if ordinal >= 0 && ordinal < len(calls) && calls[ordinal] != nil {
				tc := calls[ordinal]
				calls[ordinal] = nil
				pending--

				output := agyToolOutputHeaderRe.ReplaceAllString(content, "")
				if output == "" {
					output = errText
				}
				if output == "" && status == "CLEARED" {
					output = "(output cleared by Antigravity)"
				}
				parts := agyTextParts(output, notes, images)
				msg := translateAgyToolResult(tc, output, parts, images, failed, ts)
				converted = append(converted, agyConvertedEntry{
					kind:      agyKindMessage,
					timestamp: ts,
					message:   msg,
				})
				if pending == 0 {
					closeBatch()
				}
				continue
			}
		}

		body := content
		if body == "" {
			body = errText
		}
		parts := agyTextParts(body, notes, images)
		if len(parts) == 0 {
			continue
		}
		details := map[string]any{
			"stepType": stepType,
		}
		if source != "" {
			details["source"] = source
		}
		if status != "" {
			details["status"] = status
		}
		pushContext(agyConvertedEntry{
			kind:      agyKindContext,
			timestamp: ts,
			context: &agyContextEntry{
				content:            parts,
				details:            details,
				excludeFromContext: stepType == "EPHEMERAL_MESSAGE",
			},
		})
	}
	closeBatch()
	return converted
}

func writeAgyPigSession(
	dst, sessionID, headerTS, cwd, title, sourceID, sourcePath string,
	converted []agyConvertedEntry,
) (AgyImportResult, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return AgyImportResult{}, err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return AgyImportResult{}, err
	}
	w := &countingWriter{w: bufio.NewWriterSize(out, 256*1024)}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)

	writeRecord := func(rec map[string]any) error {
		return enc.Encode(rec)
	}

	writeErr := writeRecord(map[string]any{
		"type":      "session",
		"version":   3,
		"id":        sessionID,
		"timestamp": headerTS,
		"cwd":       cwd,
	})

	var parentID any
	entryCount := 0
	for ordinal, item := range converted {
		if writeErr != nil {
			break
		}
		id := "agy-" + strconv.FormatInt(int64(ordinal+1), 36)
		ts := time.UnixMilli(item.timestamp).UTC().Format(time.RFC3339Nano)
		var rec map[string]any
		switch item.kind {
		case agyKindMessage:
			rec = map[string]any{
				"type":      "message",
				"id":        id,
				"parentId":  parentID,
				"timestamp": ts,
				"message":   item.message,
			}
		case agyKindContext:
			rec = map[string]any{
				"type":       "custom_message",
				"id":         id,
				"parentId":   parentID,
				"timestamp":  ts,
				"customType": "agy-system",
				"content":    item.context.content,
				"details":    item.context.details,
				"display":    true,
			}
			if item.context.excludeFromContext {
				rec["excludeFromContext"] = true
			}
		case agyKindCompaction:
			rec = map[string]any{
				"type":             "compaction",
				"id":               id,
				"parentId":         parentID,
				"timestamp":        ts,
				"summary":          item.summary,
				"shortSummary":     "Imported Antigravity compaction",
				"firstKeptEntryId": id,
				"tokensBefore":     0,
			}
		}
		if writeErr = writeRecord(rec); writeErr == nil {
			parentID = id
			entryCount++
		}
	}

	if writeErr == nil && title != "" {
		id := "agy-title"
		if writeErr = writeRecord(map[string]any{
			"type":      "session_info",
			"id":        id,
			"parentId":  parentID,
			"timestamp": headerTS,
			"name":      title,
		}); writeErr == nil {
			parentID = id
			entryCount++
		}
	}

	if writeErr == nil {
		provData := map[string]any{
			"source":     "agy",
			"sourcePath": sourcePath,
			"sourceCwd":  cwd,
		}
		if sourceID != "" {
			provData["sourceId"] = sourceID
		}
		if writeErr = writeRecord(map[string]any{
			"type":       "custom",
			"id":         "agy-import",
			"parentId":   parentID,
			"timestamp":  headerTS,
			"customType": "foreign_session_import",
			"data":       provData,
		}); writeErr == nil {
			entryCount++
		}
	}

	if flushErr := w.w.Flush(); writeErr == nil {
		writeErr = flushErr
	}
	if closeErr := out.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		return AgyImportResult{}, writeErr
	}

	return AgyImportResult{
		SessionID: sessionID,
		SourceID:  sourceID,
		Title:     title,
		Cwd:       cwd,
		Entries:   entryCount,
		Bytes:     w.n,
	}, nil
}

// ── Transcript discovery & JSONL reading ─────────────────────────────────────

func agyLogsDir(root, id string) string {
	return filepath.Join(root, "brain", id, ".system_generated", "logs")
}

func agyTranscriptCandidates(root, id string) []string {
	logs := agyLogsDir(root, id)
	return []string{
		filepath.Join(logs, agyFullTranscript),
		filepath.Join(logs, "chunks", "transcript_full"),
		filepath.Join(logs, agyCompactTranscript),
	}
}

func findAgyTranscript(root, id string) (string, time.Time, bool) {
	for _, cand := range agyTranscriptCandidates(root, id) {
		info, err := os.Stat(cand)
		if err != nil {
			continue
		}
		if info.IsDir() {
			files, ferr := agyTranscriptFiles(cand)
			if ferr != nil || len(files) == 0 {
				continue
			}
		}
		return cand, info.ModTime(), true
	}
	return "", time.Time{}, false
}

func agyTranscriptFiles(transcript string) ([]string, error) {
	info, err := os.Stat(transcript)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return []string{transcript}, nil
	}
	entries, err := os.ReadDir(transcript)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = filepath.Join(transcript, n)
	}
	return out, nil
}

func readAgySteps(transcript string) ([]map[string]any, error) {
	files, err := agyTranscriptFiles(transcript)
	if err != nil {
		return nil, err
	}
	var steps []map[string]any
	for _, f := range files {
		recs, rerr := readAgyJSONLRecords(f)
		if rerr != nil {
			return nil, rerr
		}
		steps = append(steps, recs...)
	}
	return steps, nil
}

func readAgyJSONLRecords(filePath string) ([]map[string]any, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	var records []map[string]any
	lr := &lineReader{r: bufio.NewReaderSize(f, 256*1024)}
	for {
		line, _, err := lr.next()
		if len(bytes.TrimSpace(line)) > 0 {
			var obj map[string]any
			dec := json.NewDecoder(bytes.NewReader(line))
			dec.UseNumber()
			if dec.Decode(&obj) == nil && obj != nil {
				records = append(records, obj)
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
	}
	return records, nil
}

func firstAgyStepTimeMs(transcript string) (int64, bool) {
	files, err := agyTranscriptFiles(transcript)
	if err != nil || len(files) == 0 {
		return 0, false
	}
	f, err := os.Open(files[0])
	if err != nil {
		return 0, false
	}
	defer func() { _ = f.Close() }()
	lr := &lineReader{r: bufio.NewReaderSize(f, 64*1024)}
	for {
		line, _, err := lr.next()
		if len(bytes.TrimSpace(line)) > 0 {
			var obj map[string]any
			dec := json.NewDecoder(bytes.NewReader(line))
			dec.UseNumber()
			if dec.Decode(&obj) == nil && obj != nil {
				ts := agyTimestampMs(obj["created_at"], 0)
				if ts > 0 {
					return ts, true
				}
				return 0, false
			}
		}
		if err != nil {
			return 0, false
		}
	}
}

func firstAgyStepTimeFromSlice(steps []map[string]any) (int64, bool) {
	for _, s := range steps {
		if ts := agyTimestampMs(s["created_at"], 0); ts > 0 {
			return ts, true
		}
	}
	return 0, false
}

// orderAgySteps orders steps by step_index when every step has a numeric step_index
// (re-logged indices keep their last line), else preserves file order.
func orderAgySteps(steps []map[string]any) []map[string]any {
	byIndex := make(map[int]map[string]any, len(steps))
	indices := make([]int, 0, len(steps))
	for _, s := range steps {
		idx, ok := agyIntField(s, "step_index")
		if !ok {
			return steps
		}
		if _, seen := byIndex[idx]; !seen {
			indices = append(indices, idx)
		}
		byIndex[idx] = s
	}
	sort.Ints(indices)
	ordered := make([]map[string]any, len(indices))
	for i, idx := range indices {
		ordered[i] = byIndex[idx]
	}
	return ordered
}

func readAgyHistoryIndex(root string, index map[string]*agyIndexEntry) {
	records, err := readAgyJSONLRecords(filepath.Join(root, "history.jsonl"))
	if err != nil {
		return
	}
	for _, rec := range records {
		id := agyStringField(rec, "conversationId", "")
		if id == "" || agyStringField(rec, "type", "") == "slash_command" {
			continue
		}
		ts := agyTimestampMs(rec["timestamp"], 0)
		entry, ok := index[id]
		if !ok {
			entry = &agyIndexEntry{}
			index[id] = entry
		}
		if entry.firstMessage == "" {
			entry.firstMessage = agyCleanPreview(agyStringField(rec, "display", ""))
		}
		if entry.cwd == "" {
			entry.cwd = agyStringField(rec, "workspace", "")
		}
		if ts > entry.modifiedMs {
			entry.modifiedMs = ts
		}
	}
}

func readAgyAnnotationTitle(root, id string) string {
	data, err := os.ReadFile(filepath.Join(root, "annotations", id+".pbtxt"))
	if err != nil {
		return ""
	}
	m := agyAnnotationTitleRe.FindSubmatch(data)
	if len(m) < 2 {
		return ""
	}
	quoted := string(m[1])
	var unescaped string
	if json.Unmarshal([]byte(`"`+quoted+`"`), &unescaped) == nil {
		return agyCleanPreview(unescaped)
	}
	return agyCleanPreview(quoted)
}

func inferAgyRootAndID(src string) (root, id string) {
	clean := filepath.Clean(src)
	parts := strings.Split(clean, string(filepath.Separator))
	for i := len(parts) - 1; i >= 2; i-- {
		if parts[i] == ".system_generated" && parts[i-2] == "brain" {
			id = parts[i-1]
			root = strings.Join(parts[:i-2], string(filepath.Separator))
			if root == "" && strings.HasPrefix(clean, string(filepath.Separator)) {
				root = string(filepath.Separator)
			}
			return root, id
		}
	}
	return "", ""
}

func resolveAgyLogsDir(source, root, id string) string {
	if root != "" && id != "" {
		return agyLogsDir(root, id)
	}
	clean := filepath.Clean(source)
	if filepath.Base(filepath.Dir(clean)) == "chunks" {
		return filepath.Dir(filepath.Dir(clean))
	}
	if filepath.Base(clean) == "transcript_full" && filepath.Base(filepath.Dir(clean)) == "chunks" {
		return filepath.Dir(filepath.Dir(clean))
	}
	dir := filepath.Dir(clean)
	if filepath.Base(dir) == "logs" {
		return dir
	}
	return ""
}

// ── Media & text extraction ──────────────────────────────────────────────────

func agyMediaParts(val any, mediaDir string) (images []map[string]any, notes []map[string]any) {
	items, ok := val.([]any)
	if !ok {
		return nil, nil
	}
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		mimeType := agyStringField(item, "mime_type", "application/octet-stream")
		uri := agyStringField(item, "uri", "")
		filePath := agyFileURIPath(uri)
		if filePath == "" {
			notes = append(notes, map[string]any{"type": "text", "text": fmt.Sprintf("[attachment unavailable: %s]", mimeType)})
			continue
		}
		if strings.HasPrefix(mimeType, "image/") {
			img, missing := agyReadMediaImage(filePath, mediaDir)
			if missing {
				notes = append(notes, map[string]any{"type": "text", "text": fmt.Sprintf("[attachment unavailable: %s]", mimeType)})
				continue
			}
			if img != nil {
				images = append(images, img)
				continue
			}
		}
		notes = append(notes, map[string]any{"type": "text", "text": fmt.Sprintf("[attachment: %s %s]", mimeType, filePath)})
	}
	return images, notes
}

func agyReadMediaImage(filePath, mediaDir string) (img map[string]any, missing bool) {
	if mediaDir == "" {
		return nil, false
	}
	info, err := os.Lstat(filePath)
	if err != nil {
		return nil, errors.Is(err, os.ErrNotExist)
	}
	if !info.Mode().IsRegular() || info.Size() > agyMaxImageBytes {
		return nil, false
	}
	realFile, err := filepath.EvalSymlinks(filePath)
	if err != nil {
		return nil, errors.Is(err, os.ErrNotExist)
	}
	if filepath.Dir(realFile) != mediaDir {
		return nil, false
	}
	raw, err := os.ReadFile(realFile)
	if err != nil || int64(len(raw)) > agyMaxImageBytes {
		return nil, false
	}
	detected := agySniffImageMIME(raw)
	if detected == "" {
		return nil, false
	}
	return map[string]any{
		"type":     "image",
		"mimeType": detected,
		"data":     base64.StdEncoding.EncodeToString(raw),
	}, false
}

func agySniffImageMIME(b []byte) string {
	switch {
	case len(b) >= 8 && bytes.Equal(b[:8], []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}):
		return "image/png"
	case len(b) >= 3 && b[0] == 0xff && b[1] == 0xd8 && b[2] == 0xff:
		return "image/jpeg"
	case len(b) >= 6 && (string(b[:6]) == "GIF87a" || string(b[:6]) == "GIF89a"):
		return "image/gif"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	default:
		return ""
	}
}

func agyFileURIPath(uri string) string {
	if !strings.HasPrefix(strings.ToLower(uri), "file:") {
		return ""
	}
	u, err := url.Parse(uri)
	if err != nil {
		return ""
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return ""
	}
	p := u.Path
	if len(p) >= 3 && p[0] == '/' && ((p[1] >= 'A' && p[1] <= 'Z') || (p[1] >= 'a' && p[1] <= 'z')) && p[2] == ':' {
		p = p[1:]
	}
	if p == "" {
		return ""
	}
	return filepath.FromSlash(p)
}

func agyUserRequestText(content string) string {
	matches := agyUserRequestRe.FindAllStringSubmatch(content, -1)
	if len(matches) == 0 {
		return content
	}
	parts := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) > 1 {
			parts = append(parts, m[1])
		}
	}
	return strings.Join(parts, "\n\n")
}

func agyTextParts(text string, notes, images []map[string]any) []map[string]any {
	var parts []map[string]any
	if text != "" {
		parts = append(parts, map[string]any{"type": "text", "text": text})
	}
	parts = append(parts, notes...)
	parts = append(parts, images...)
	return parts
}

func agyAssistantMediaNotes(notes []map[string]any, imageCount int) []map[string]any {
	if imageCount == 0 {
		return notes
	}
	out := make([]map[string]any, 0, len(notes)+1)
	out = append(out, notes...)
	out = append(out, map[string]any{
		"type": "text",
		"text": fmt.Sprintf("[%d image attachment(s) omitted]", imageCount),
	})
	return out
}

// ── Tool call & result translation (agy -> OMP) ──────────────────────────────

func agyToolArguments(val any, compact bool) map[string]any {
	raw, ok := val.(map[string]any)
	if !ok {
		return map[string]any{}
	}
	if !compact {
		return maps.Clone(raw)
	}
	out := make(map[string]any, len(raw))
	for k, v := range raw {
		s, isStr := v.(string)
		if !isStr {
			out[k] = v
			continue
		}
		var parsed any
		dec := json.NewDecoder(strings.NewReader(s))
		dec.UseNumber()
		if dec.Decode(&parsed) == nil {
			out[k] = parsed
		} else {
			out[k] = s
		}
	}
	return out
}

func translateAgyToolCall(id, name string, args map[string]any) *agyToolCall {
	tc := &agyToolCall{
		id:       id,
		name:     name,
		args:     args,
		origName: name,
		rawArgs:  args,
	}
	switch name {
	case "run_command":
		cmd := agyStringField(args, "CommandLine", "")
		if cmd == "" {
			return tc
		}
		native := map[string]any{"command": cmd}
		if cwd := agyStringField(args, "Cwd", ""); cwd != "" {
			native["cwd"] = cwd
		}
		intent := agyStringField(args, "toolSummary", "")
		if intent != "" {
			native["i"] = intent
		}
		tc.name = "bash"
		tc.args = native
		tc.intent = intent
		tc.hasNative = true

	case "read_file":
		file := agyStringField(args, "Path", "")
		if file == "" {
			return tc
		}
		start, _ := agyPositiveInt(args, "StartLine")
		end, _ := agyPositiveInt(args, "EndLine")
		tc.name = "read"
		tc.args = map[string]any{"path": agyReadTarget(file, start, end)}
		tc.hasNative = true

	case "edit_file":
		file := agyStringField(args, "Path", "")
		if file == "" {
			return tc
		}
		oldText, hasOld := args["Target"].(string)
		newText, hasNew := args["Replacement"].(string)
		if hasOld && hasNew {
			tc.name = "edit"
			tc.args = map[string]any{
				"path":       file,
				"old_string": oldText,
				"new_string": newText,
			}
			tc.hasNative = true
			return tc
		}
		if rawEdits, ok := args["Edits"].([]any); ok && len(rawEdits) > 0 {
			var edits []map[string]any
			valid := true
			for _, item := range rawEdits {
				m, ok := item.(map[string]any)
				if !ok {
					valid = false
					break
				}
				o, ok1 := m["Target"].(string)
				n, ok2 := m["Replacement"].(string)
				if !ok1 || !ok2 {
					valid = false
					break
				}
				edits = append(edits, map[string]any{"old_string": o, "new_string": n})
			}
			if valid && len(edits) > 0 {
				tc.name = "edit"
				if len(edits) == 1 {
					tc.args = map[string]any{
						"path":       file,
						"old_string": edits[0]["old_string"],
						"new_string": edits[0]["new_string"],
					}
				} else {
					tc.args = map[string]any{"path": file, "edits": edits}
				}
				tc.hasNative = true
			}
		}

	case "write_file":
		file := agyStringField(args, "Path", "")
		content, hasContent := args["Content"].(string)
		if file != "" && hasContent {
			tc.name = "write"
			tc.args = map[string]any{"path": file, "content": content}
			tc.hasNative = true
		}

	case "search_web":
		query := agyStringField(args, "query", "")
		if query == "" {
			return tc
		}
		if domain := agyStringField(args, "domain", ""); domain != "" {
			query = query + " site:" + domain
		}
		tc.name = "web_search"
		tc.args = map[string]any{"query": query}
		tc.hasNative = true

	case "update_steps":
		rawSteps, ok := args["steps"].([]any)
		if !ok {
			return tc
		}
		var items []string
		for _, item := range rawSteps {
			m, ok := item.(map[string]any)
			if !ok {
				return tc
			}
			title := agyStringField(m, "title", "")
			if title == "" {
				return tc
			}
			items = append(items, title)
		}
		var list []map[string]any
		if len(items) > 0 {
			list = []map[string]any{{"phase": "Tasks", "items": items}}
		} else {
			list = []map[string]any{}
		}
		tc.name = "todo"
		tc.args = map[string]any{"op": "init", "list": list}
		tc.hasNative = true

	case "invoke_subagent":
		task := agyStringField(args, "Prompt", "")
		if task == "" {
			return tc
		}
		intent := agyStringField(args, "Role", "")
		native := map[string]any{"agent": "task", "task": task}
		if intent != "" {
			native["i"] = intent
		}
		tc.name = "task"
		tc.args = native
		tc.intent = intent
		tc.hasNative = true
	}
	return tc
}

func translateAgyToolResult(
	tc *agyToolCall,
	text string,
	parts []map[string]any,
	images []map[string]any,
	isError bool,
	ts int64,
) map[string]any {
	if parts == nil {
		parts = []map[string]any{}
	}
	msg := map[string]any{
		"role":       "toolResult",
		"toolCallId": tc.id,
		"toolName":   tc.name,
		"content":    parts,
		"isError":    isError,
		"timestamp":  ts,
	}
	if !tc.hasNative {
		return msg
	}

	switch tc.origName {
	case "run_command":
		notice := agyTruncatedRe.FindString(text)
		rest := text[len(notice):]
		loc := agyExitRe.FindStringSubmatchIndex(rest)
		if loc == nil {
			return msg
		}
		exitCode, err := strconv.Atoi(rest[loc[2]:loc[3]])
		if err != nil {
			return msg
		}
		output := notice + rest[loc[1]:]
		output = strings.ReplaceAll(output, "\r\n", "\n")
		if output == "" {
			if exitCode == 0 {
				output = "(no output, exit code 0)"
			} else {
				output = "(no output)"
			}
		}
		failed := exitCode != 0
		if failed {
			output = output + fmt.Sprintf("\n\n[exit code %d]", exitCode)
		}
		newParts := make([]map[string]any, 0, 1+len(images))
		newParts = append(newParts, map[string]any{"type": "text", "text": output})
		newParts = append(newParts, images...)
		msg["content"] = newParts
		msg["isError"] = isError || failed
		if failed {
			msg["details"] = map[string]any{"exitCode": exitCode}
		} else {
			msg["details"] = map[string]any{}
		}

	case "read_file":
		if isError || len(images) > 0 {
			return msg
		}
		header := agyReadHeaderRe.FindString(text)
		if header == "" {
			return msg
		}
		body := text[len(header):]
		rows := strings.Split(body, "\n")
		if len(rows) > 0 && rows[len(rows)-1] == "" {
			rows = rows[:len(rows)-1]
		}
		if len(rows) == 0 {
			return msg
		}
		var plain []string
		var numbered []string
		startLine := 0
		for _, row := range rows {
			m := agyReadRowRe.FindStringSubmatch(row)
			if len(m) < 3 {
				return msg
			}
			num, err := strconv.Atoi(m[1])
			if err != nil {
				return msg
			}
			if len(plain) == 0 {
				startLine = num
			} else if num != startLine+len(plain) {
				return msg
			}
			plain = append(plain, m[2])
			numbered = append(numbered, fmt.Sprintf("%d:%s", num, m[2]))
		}
		msg["content"] = []map[string]any{{"type": "text", "text": strings.Join(numbered, "\n")}}
		msg["details"] = map[string]any{
			"kind": "file",
			"displayContent": map[string]any{
				"text":      strings.Join(plain, "\n"),
				"startLine": startLine,
			},
		}

	case "edit_file":
		if isError {
			return msg
		}
		oldText, hasOld := tc.rawArgs["Target"].(string)
		newText, hasNew := tc.rawArgs["Replacement"].(string)
		file := agyStringField(tc.rawArgs, "Path", "")
		if !hasOld || !hasNew || file == "" {
			return msg
		}
		m := agyReplacedAtRe.FindStringSubmatch(text)
		if len(m) < 2 {
			return msg
		}
		startLine, err := strconv.Atoi(m[1])
		if err != nil || startLine <= 0 {
			return msg
		}
		msg["details"] = agyReplacementDetails(file, oldText, newText, startLine)
	}
	return msg
}

func agyReplacementDetails(file, oldText, newText string, startLine int) map[string]any {
	oldNorm := strings.ReplaceAll(strings.ReplaceAll(oldText, "\r\n", "\n"), "\r", "\n")
	newNorm := strings.ReplaceAll(strings.ReplaceAll(newText, "\r\n", "\n"), "\r", "\n")
	oldLines := strings.Split(oldNorm, "\n")
	newLines := strings.Split(newNorm, "\n")

	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix &&
		oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}

	var diffRows []string
	firstChanged := 0
	for i := prefix; i < len(oldLines)-suffix; i++ {
		lineNum := startLine + i
		if firstChanged == 0 {
			firstChanged = lineNum
		}
		diffRows = append(diffRows, fmt.Sprintf("-%d|%s", lineNum, oldLines[i]))
	}
	for i := prefix; i < len(newLines)-suffix; i++ {
		lineNum := startLine + i
		if firstChanged == 0 {
			firstChanged = lineNum
		}
		diffRows = append(diffRows, fmt.Sprintf("+%d|%s", lineNum, newLines[i]))
	}
	details := map[string]any{
		"path": file,
		"diff": strings.Join(diffRows, "\n"),
	}
	if firstChanged > 0 {
		details["firstChangedLine"] = firstChanged
	}
	return details
}

func agyReadTarget(file string, start, end int) string {
	if end > 0 {
		if start <= 0 {
			start = 1
		}
		return fmt.Sprintf("%s:%d-%d", file, start, end)
	}
	if start <= 1 {
		return file
	}
	return fmt.Sprintf("%s:%d-", file, start)
}

// ── Small helpers ────────────────────────────────────────────────────────────

func agyEmptyUsage() map[string]any {
	return map[string]any{
		"input":       0,
		"output":      0,
		"cacheRead":   0,
		"cacheWrite":  0,
		"totalTokens": 0,
		"cost": map[string]any{
			"input":      0,
			"output":     0,
			"cacheRead":  0,
			"cacheWrite": 0,
			"total":      0,
		},
	}
}

func agyUsage(step map[string]any) map[string]any {
	in := agyNumberField(step, "input_tokens")
	out := agyNumberField(step, "output_tokens")
	cache := agyNumberField(step, "cache_read_tokens")
	if in+out+cache == 0 {
		return agyEmptyUsage()
	}
	return map[string]any{
		"input":       in,
		"output":      out,
		"cacheRead":   cache,
		"cacheWrite":  0,
		"totalTokens": in + out + cache,
		"cost": map[string]any{
			"input":      0,
			"output":     0,
			"cacheRead":  0,
			"cacheWrite": 0,
			"total":      0,
		},
	}
}

func agyStringField(rec map[string]any, key, def string) string {
	v, ok := rec[key].(string)
	if !ok || v == "" {
		return def
	}
	return v
}

func agyIntField(rec map[string]any, key string) (int, bool) {
	switch v := rec[key].(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return int(n), true
		}
		if f, err := v.Float64(); err == nil {
			return int(f), true
		}
	case float64:
		return int(v), true
	case int:
		return v, true
	case int64:
		return int(v), true
	}
	return 0, false
}

func agyPositiveInt(rec map[string]any, key string) (int, bool) {
	n, ok := agyIntField(rec, key)
	if !ok || n <= 0 {
		return 0, false
	}
	return n, true
}

func agyNumberField(rec map[string]any, key string) float64 {
	switch v := rec[key].(type) {
	case json.Number:
		if f, err := v.Float64(); err == nil {
			return f
		}
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	}
	return 0
}

func agyTimestampMs(val any, fallback int64) int64 {
	switch v := val.(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
		if f, err := v.Float64(); err == nil {
			return int64(f)
		}
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	case string:
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05.999999999-07:00"} {
			if t, err := time.Parse(layout, v); err == nil {
				return t.UnixMilli()
			}
		}
	}
	return fallback
}

func agyCleanPreview(s string) string {
	return strings.TrimSpace(agyWhitespaceRe.ReplaceAllString(s, " "))
}

func newRandomHexID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("agy-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf[:])
}
