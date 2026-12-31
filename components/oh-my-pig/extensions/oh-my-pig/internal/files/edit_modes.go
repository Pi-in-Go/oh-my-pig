package files

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/dirs"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/gate"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/hashline"
)

// upstream: packages/coding-agent/src/edit/index.ts:299-330

// DefaultEditMode is the edit mode used when `edit.mode` is unset or not a
// known mode, and the mode whose description and schema Register gives the
// `edit` tool before a session's own setting is known (see SyncSessionTools).
// It is omp's default.
// upstream: packages/coding-agent/src/edit/settings.ts (cfgEditMode default)
var DefaultEditMode = "sloppy"

// EditMode returns the active `edit.mode` setting ("hashline", "replace",
// "patch", "apply_patch", "sloppy", "magic"). Defaults to DefaultEditMode.
func EditMode(ctx sdk.Context) string {
	if Setting == nil {
		return DefaultEditMode
	}
	if s, ok := Setting(ctx, "edit.mode").(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "replace", "patch", "apply_patch", "sloppy", "magic", "hashline":
			return strings.ToLower(strings.TrimSpace(s))
		}
	}
	return DefaultEditMode
}

// EditDescriptionForMode returns the model-facing `edit` tool description for
// an edit mode: the crate's prompt for that mode, verbatim. The port's "magic"
// mode takes sloppy payloads (and SEARCH/REPLACE blocks), so it is described
// as sloppy; omp's own magic mode (changes in words, patched by an auxiliary
// model) is not ported.
// upstream: crates/edit/src/lib.rs (description), packages/coding-agent/src/edit/index.ts (resolveEditToolDescription)
func EditDescriptionForMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "replace":
		return strings.TrimSpace(editReplaceDescription)
	case "patch":
		return strings.TrimSpace(editPatchDescription)
	case "apply_patch":
		return strings.TrimSpace(editApplyPatchDescription)
	case "sloppy", "magic":
		return strings.TrimSpace(editSloppyDescription)
	default:
		return strings.TrimSpace(editDescription)
	}
}

// sloppyInputDescription is the `input` parameter text of the sloppy schema.
// upstream: packages/coding-agent/src/edit/schemas.ts (sloppyEditSchema)
const sloppyInputDescription = "Under `@@:open path`, put literal old lines under `@@:find`, then literal new lines under `@@:rep` (one match) or `@@:repn` (all matches; whole words for a bare identifier). No diff prefixes. No new rows deletes; one blank row replaces with a blank line. To insert beside the Find text, use `@@:before` or `@@:after` instead."

// EditSchemaForMode returns omp's exact JSON schema for the given edit.mode.
// upstream: packages/coding-agent/src/edit/index.ts:299-314
func EditSchemaForMode(mode string) sdk.Schema {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "replace":
		return sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"path":        map[string]any{"type": "string", "description": "File path to edit"},
				"old_string":  map[string]any{"type": "string", "description": "Exact text to find and replace"},
				"new_string":  map[string]any{"type": "string", "description": "Replacement text"},
				"replace_all": map[string]any{"type": "boolean", "description": "Replace all occurrences"},
			},
			"required":             []string{"path", "old_string", "new_string"},
			"additionalProperties": false,
		}
	case "patch":
		return sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{"type": "string", "description": "Target file path"},
				"edits": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"op":     map[string]any{"type": "string", "enum": []string{"create", "update", "delete"}},
							"diff":   map[string]any{"type": "string"},
							"rename": map[string]any{"type": "string"},
						},
						"required":             []string{"op"},
						"additionalProperties": false,
					},
				},
			},
			"required":             []string{"path", "edits"},
			"additionalProperties": false,
		}
	case "sloppy", "magic":
		return sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"input": map[string]any{"type": "string", "description": sloppyInputDescription},
			},
			"required":             []string{"input"},
			"additionalProperties": false,
		}
	default: // hashline, apply_patch
		return sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"input": map[string]any{"type": "string"},
			},
			"required":             []string{"input"},
			"additionalProperties": false,
		}
	}
}

// executeEditDispatch routes an edit tool call to the active mode or infers
// the mode from the parameter shape when called in replace/patch/apply_patch/sloppy/magic mode.
func executeEditDispatch(ctx sdk.Context, store *hashline.Store, cwd string, params map[string]any) (sdk.ToolResult, error) {
	mode := EditMode(ctx)
	// Support explicit replace params if provided (when mode == "replace" or caller passed old_string/new_string).
	if _, hasOld := params["old_string"]; hasOld || mode == "replace" {
		if path, ok := params["path"].(string); ok {
			oldStr, okOld := params["old_string"].(string)
			newStr, okNew := params["new_string"].(string)
			if !okOld || !okNew {
				return sdk.ToolResult{}, fmt.Errorf("invalid edit arguments: replace mode requires path, old_string, and new_string")
			}
			replaceAll, _ := params["replace_all"].(bool)
			return executeEditReplace(ctx, store, cwd, path, oldStr, newStr, replaceAll)
		}
	}
	// Support explicit patch params if provided (when mode == "patch" or caller passed edits[]).
	if rawEdits, hasEdits := params["edits"]; hasEdits || mode == "patch" {
		if path, ok := params["path"].(string); ok {
			return executeEditPatchMode(ctx, store, cwd, path, rawEdits)
		}
	}
	input, ok := params["input"].(string)
	if !ok {
		return sdk.ToolResult{}, fmt.Errorf("invalid edit arguments: input must be a string")
	}
	if mode == "apply_patch" || strings.HasPrefix(strings.TrimSpace(input), "*** Begin Patch") {
		return executeEditApplyPatch(ctx, store, cwd, input)
	}
	if mode == "magic" {
		// Port-only: `magic` (a fast model writing the patch) is not ported;
		// it accepts SEARCH/REPLACE blocks and otherwise reads sloppy.
		if res, handled, err := tryExecuteSloppyOrMagic(ctx, store, cwd, input); handled {
			return res, err
		}
	}
	if mode == "sloppy" || mode == "magic" {
		return executeSloppy(ctx, store, cwd, input)
	}
	return executeEdit(ctx, store, cwd, input)
}

// editURLTargetRE matches a target written as a URL (`ssh://host/x`,
// `local://x`). The replace, patch and apply_patch modes write local paths
// only; resolved as one, a URL would become a file under `<cwd>/<scheme>:/`.
var editURLTargetRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)

// refuseURLEditTarget returns the refusal for a URL target, or "" for a path.
// omp refuses a create, delete or move of a remote URL and updates it in
// place through a mirror; the port has no mirror in these modes, so every
// operation on a URL is refused.
// upstream: packages/coding-agent/src/edit/index.ts (updateOnlyRefusal, #remoteOperation)
func refuseURLEditTarget(rawPath, operation string) string {
	target := strings.TrimSpace(rawPath)
	// A URL inside a `[path#TAG]` header is refused too: taken as a path it
	// would become a file under a directory named `[<scheme>:`.
	if !editURLTargetRE.MatchString(target) && !editURLTargetRE.MatchString(strings.TrimSpace(hashline.UnwrapHeaderPath(target))) {
		return ""
	}
	return fmt.Sprintf("edit cannot %s %s: this edit mode takes local file paths, not URLs.", operation, target)
}

// applyPatchHeaderRE matches an apply_patch entry header, indented or not.
// upstream: packages/coding-agent/src/edit/index.ts (PATCH_FILE_HEADER)
var applyPatchHeaderRE = regexp.MustCompile(`^(\s*)\*\*\* (Add|Update|Delete) File: (.*)$`)

func resolveEditPath(cwd, rawPath string) string {
	p := strings.TrimSpace(rawPath)
	if !filepath.IsAbs(p) && cwd != "" {
		p = filepath.Join(cwd, p)
	}
	return filepath.Clean(p)
}

// executeEditReplace implements `edit.mode = "replace"`.
func executeEditReplace(ctx sdk.Context, store *hashline.Store, cwd, rawPath, oldStr, newStr string, replaceAll bool) (sdk.ToolResult, error) {
	if refusal := refuseURLEditTarget(rawPath, "update"); refusal != "" {
		return editErrorResult("policy", refusal), nil
	}
	absPath := resolveEditPath(cwd, rawPath)
	if err := gate.Check(ctx, gate.Request{Tool: "edit", Path: absPath}); err != nil {
		return editErrorResult("policy", err.Error()), nil
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return editErrorResult("io", fmt.Sprintf("Failed to read %s: %v", rawPath, err)), nil
	}
	orig := string(data)
	if oldStr == "" {
		return editErrorResult("invalid", "old_string must be non-empty"), nil
	}
	if oldStr == newStr {
		return editErrorResult("noop", "old_string and new_string are identical"), nil
	}
	count := strings.Count(orig, oldStr)
	if count == 0 {
		return editErrorResult("not_found", fmt.Sprintf("Could not find exact match for old_string in %s", rawPath)), nil
	}
	if count > 1 && !replaceAll {
		return editErrorResult("ambiguous", fmt.Sprintf("Found %d occurrences of old_string in %s; pass replace_all: true or provide more context", count, rawPath)), nil
	}
	var updated string
	if replaceAll {
		updated = strings.ReplaceAll(orig, oldStr, newStr)
	} else {
		updated = strings.Replace(orig, oldStr, newStr, 1)
	}
	if err := os.WriteFile(absPath, []byte(updated), 0o644); err != nil {
		return editErrorResult("io", fmt.Sprintf("Failed to write %s: %v", rawPath, err)), nil
	}
	displayPath := formatPathRelativeToCwd(absPath, cwd)
	diff := generateUnifiedPatch(ctx, displayPath, orig, updated)
	return sdk.ToolResult{
		Content: fmt.Sprintf("Successfully replaced text in %s.\n\n%s", displayPath, diff),
		Details: map[string]any{
			"path":         displayPath,
			"resolvedPath": dirs.StandardizeMacOSPath(absPath),
			"diff":         diff,
			"mode":         "replace",
		},
	}, nil
}

// executeEditPatchMode implements `edit.mode = "patch"` ({path, edits: [{op, diff?, rename?}]}).
func executeEditPatchMode(ctx sdk.Context, store *hashline.Store, cwd, rawPath string, rawEdits any) (sdk.ToolResult, error) {
	list, ok := rawEdits.([]any)
	if !ok || len(list) == 0 {
		return editErrorResult("invalid", "patch mode requires a non-empty edits array"), nil
	}
	if refusal := refuseURLEditTarget(rawPath, "edit"); refusal != "" {
		return editErrorResult("policy", refusal), nil
	}
	// Refuse a URL rename target before any entry is written.
	for _, raw := range list {
		if entry, ok := raw.(map[string]any); ok {
			if renameTo, _ := entry["rename"].(string); renameTo != "" {
				if refusal := refuseURLEditTarget(renameTo, "move a file to"); refusal != "" {
					return editErrorResult("policy", refusal), nil
				}
			}
		}
	}
	absPath := resolveEditPath(cwd, rawPath)
	if err := gate.Check(ctx, gate.Request{Tool: "edit", Path: absPath}); err != nil {
		return editErrorResult("policy", err.Error()), nil
	}
	curPath := absPath
	var diffs []string
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			return editErrorResult("invalid", "each patch edit must be an object"), nil
		}
		op, _ := m["op"].(string)
		diffText, _ := m["diff"].(string)
		renameTo, _ := m["rename"].(string)
		switch op {
		case "create":
			if err := os.MkdirAll(filepath.Dir(curPath), 0o755); err != nil {
				return editErrorResult("io", err.Error()), nil
			}
			content := stripLeadingPlusLines(diffText)
			if err := os.WriteFile(curPath, []byte(content), 0o644); err != nil {
				return editErrorResult("io", err.Error()), nil
			}
			diffs = append(diffs, generateUnifiedPatch(ctx, formatPathRelativeToCwd(curPath, cwd), "", content))
		case "delete":
			orig, _ := os.ReadFile(curPath)
			if err := os.Remove(curPath); err != nil {
				return editErrorResult("io", err.Error()), nil
			}
			diffs = append(diffs, generateUnifiedPatch(ctx, formatPathRelativeToCwd(curPath, cwd), string(orig), ""))
		case "update":
			origBytes, err := os.ReadFile(curPath)
			if err != nil {
				return editErrorResult("io", err.Error()), nil
			}
			orig := string(origBytes)
			updated := orig
			if strings.TrimSpace(diffText) != "" {
				var applyErr error
				updated, applyErr = applyUnifiedDiffHunks(orig, diffText)
				if applyErr != nil {
					return editErrorResult("patch_failed", applyErr.Error()), nil
				}
			}
			targetPath := curPath
			if strings.TrimSpace(renameTo) != "" {
				targetPath = resolveEditPath(cwd, renameTo)
				if err := gate.Check(ctx, gate.Request{Tool: "edit", Path: targetPath}); err != nil {
					return editErrorResult("policy", err.Error()), nil
				}
				if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
					return editErrorResult("io", err.Error()), nil
				}
			}
			if err := os.WriteFile(targetPath, []byte(updated), 0o644); err != nil {
				return editErrorResult("io", err.Error()), nil
			}
			if targetPath != curPath {
				_ = os.Remove(curPath)
				curPath = targetPath
			}
			diffs = append(diffs, generateUnifiedPatch(ctx, formatPathRelativeToCwd(curPath, cwd), orig, updated))
		default:
			return editErrorResult("invalid", fmt.Sprintf("unknown patch op %q", op)), nil
		}
	}
	combined := strings.Join(diffs, "\n")
	displayPath := formatPathRelativeToCwd(curPath, cwd)
	return sdk.ToolResult{
		Content: fmt.Sprintf("Successfully applied patch to %s.\n\n%s", displayPath, combined),
		Details: map[string]any{
			"path":         displayPath,
			"resolvedPath": dirs.StandardizeMacOSPath(curPath),
			"diff":         combined,
			"mode":         "patch",
		},
	}, nil
}

// applyPatchOp is one file entry of an apply_patch payload.
type applyPatchOp struct {
	kind   string // "add", "update", "delete"
	path   string
	moveTo string
	body   []string
}

// parseApplyPatchOps reads the file entries of an apply_patch payload. It is
// the one reader for both execution and approval (InspectEditCall), so the
// files a prompt names are the files the call writes. A retired directive
// stops the parse and is returned as its trimmed row.
func parseApplyPatchOps(input string) (ops []applyPatchOp, retired string) {
	lines := strings.Split(strings.ReplaceAll(input, "\r\n", "\n"), "\n")
	var cur *applyPatchOp
	inPatch := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "*** Begin Patch" {
			inPatch = true
			continue
		}
		if trimmed == "*** End Patch" {
			break
		}
		// An entry header is read as omp's parser reads it: trimmed at the top
		// level, but an indented header-shaped row inside an update is a
		// context line. Without this an indented `*** Add File:` row was
		// skipped and its target never checked.
		// upstream: packages/coding-agent/src/edit/index.ts (entryHeaders)
		header := applyPatchHeaderRE.FindStringSubmatch(line)
		if header != nil && header[1] != "" && cur != nil && cur.kind == "update" {
			header = nil
		}
		if !inPatch && header == nil && !strings.HasPrefix(line, "*** ") {
			continue
		}
		switch {
		case header != nil:
			inPatch = true
			ops = append(ops, applyPatchOp{kind: strings.ToLower(header[2]), path: strings.TrimSpace(header[3])})
			cur = &ops[len(ops)-1]
		case strings.HasPrefix(line, "*** Move to: ") && cur != nil:
			cur.moveTo = strings.TrimSpace(strings.TrimPrefix(line, "*** Move to: "))
		default:
			if isRetiredSloppyDirective(line) {
				return ops, strings.TrimSpace(line)
			}
			if cur != nil {
				cur.body = append(cur.body, line)
			}
		}
	}
	return ops, ""
}

// executeEditApplyPatch implements `edit.mode = "apply_patch"` (OpenAI Codex
// `*** Begin Patch` / `*** Add File:` / `*** Update File:` / `*** Move to:` / `*** Delete File:` / `*** End Patch`).
func executeEditApplyPatch(ctx sdk.Context, store *hashline.Store, cwd, input string) (sdk.ToolResult, error) {
	ops, retired := parseApplyPatchOps(input)
	if retired != "" {
		return editErrorResult("invalid", fmt.Sprintf("retired patch directive %q is not supported", retired)), nil
	}
	if len(ops) == 0 {
		return editErrorResult("invalid", "apply_patch input contained no file operations"), nil
	}
	// Check every target before the first write: the loop below is not atomic.
	for _, op := range ops {
		operation := map[string]string{"add": "create", "delete": "delete", "update": "update"}[op.kind]
		if refusal := refuseURLEditTarget(op.path, operation); refusal != "" {
			return editErrorResult("policy", refusal), nil
		}
		if refusal := refuseURLEditTarget(op.moveTo, "move a file to"); refusal != "" {
			return editErrorResult("policy", refusal), nil
		}
	}
	var diffs []string
	var touched []string
	for _, op := range ops {
		absPath := resolveEditPath(cwd, op.path)
		if err := gate.Check(ctx, gate.Request{Tool: "edit", Path: absPath}); err != nil {
			return editErrorResult("policy", err.Error()), nil
		}
		body := strings.Join(op.body, "\n")
		switch op.kind {
		case "add":
			if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
				return editErrorResult("io", err.Error()), nil
			}
			content := stripLeadingPlusLines(body)
			if err := os.WriteFile(absPath, []byte(content), 0o644); err != nil {
				return editErrorResult("io", err.Error()), nil
			}
			disp := formatPathRelativeToCwd(absPath, cwd)
			touched = append(touched, disp)
			diffs = append(diffs, generateUnifiedPatch(ctx, disp, "", content))
		case "delete":
			orig, _ := os.ReadFile(absPath)
			if err := os.Remove(absPath); err != nil {
				return editErrorResult("io", err.Error()), nil
			}
			disp := formatPathRelativeToCwd(absPath, cwd)
			touched = append(touched, disp)
			diffs = append(diffs, generateUnifiedPatch(ctx, disp, string(orig), ""))
		case "update":
			origBytes, err := os.ReadFile(absPath)
			if err != nil {
				return editErrorResult("io", err.Error()), nil
			}
			orig := string(origBytes)
			updated := orig
			if strings.TrimSpace(body) != "" {
				var applyErr error
				updated, applyErr = applyUnifiedDiffHunks(orig, body)
				if applyErr != nil {
					return editErrorResult("patch_failed", fmt.Sprintf("%s: %v", op.path, applyErr)), nil
				}
			}
			target := absPath
			if op.moveTo != "" {
				target = resolveEditPath(cwd, op.moveTo)
				if err := gate.Check(ctx, gate.Request{Tool: "edit", Path: target}); err != nil {
					return editErrorResult("policy", err.Error()), nil
				}
				if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
					return editErrorResult("io", err.Error()), nil
				}
			}
			if err := os.WriteFile(target, []byte(updated), 0o644); err != nil {
				return editErrorResult("io", err.Error()), nil
			}
			if target != absPath {
				_ = os.Remove(absPath)
			}
			disp := formatPathRelativeToCwd(target, cwd)
			touched = append(touched, disp)
			diffs = append(diffs, generateUnifiedPatch(ctx, disp, orig, updated))
		}
	}
	combined := strings.Join(diffs, "\n")
	return sdk.ToolResult{
		Content: fmt.Sprintf("Applied patch to %s.\n\n%s", strings.Join(touched, ", "), combined),
		Details: map[string]any{
			"diff":  combined,
			"files": touched,
			"mode":  "apply_patch",
		},
	}, nil
}

// tryExecuteSloppyOrMagic handles `sloppy` / `magic` search-replace blocks
// (`<<<<<<< SEARCH` / `=======` / `>>>>>>> REPLACE` preceded by a file path line).
func tryExecuteSloppyOrMagic(ctx sdk.Context, store *hashline.Store, cwd, input string) (sdk.ToolResult, bool, error) {
	if !strings.Contains(input, "<<<<<<<") || !strings.Contains(input, "=======") || !strings.Contains(input, ">>>>>>>") {
		return sdk.ToolResult{}, false, nil
	}
	if targets, has := magicBlockTargets(input); has {
		if err := requireOnePlace(targets, cwd, "path line", "put it in a code fence"); err != nil {
			return editErrorResult("policy", err.Error()), true, nil
		}
	}
	lines := strings.Split(strings.ReplaceAll(input, "\r\n", "\n"), "\n")
	var currentFile string
	var diffs []string
	var touched []string
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, "<<<<<<<") {
			if currentFile == "" {
				return editErrorResult("invalid", "sloppy/magic edit block missing preceding file path"), true, nil
			}
			var searchLines, replaceLines []string
			inReplace := false
			closed := false
			for i++; i < len(lines); i++ {
				t := strings.TrimSpace(lines[i])
				if t == "=======" && !inReplace {
					inReplace = true
					continue
				}
				if strings.HasPrefix(t, ">>>>>>>") {
					closed = true
					break
				}
				if inReplace {
					replaceLines = append(replaceLines, lines[i])
				} else {
					searchLines = append(searchLines, lines[i])
				}
			}
			if !closed {
				return editErrorResult("invalid", "unclosed SEARCH/REPLACE block"), true, nil
			}
			res, err := executeEditReplace(ctx, store, cwd, currentFile, strings.Join(searchLines, "\n"), strings.Join(replaceLines, "\n"), false)
			if err != nil || res.IsError {
				return res, true, err
			}
			if d, ok := res.Details.(map[string]any); ok {
				if diffStr, ok := d["diff"].(string); ok {
					diffs = append(diffs, diffStr)
				}
				if p, ok := d["path"].(string); ok {
					touched = append(touched, p)
				}
			}
			continue
		}
		if name, ok := magicFileRow(trimmed); ok {
			currentFile = name
		}
	}
	if len(touched) == 0 {
		return sdk.ToolResult{}, false, nil
	}
	combined := strings.Join(diffs, "\n")
	return sdk.ToolResult{
		Content: fmt.Sprintf("Applied edits to %s.\n\n%s", strings.Join(touched, ", "), combined),
		Details: map[string]any{
			"diff":  combined,
			"files": touched,
			"mode":  EditMode(ctx),
		},
	}, true, nil
}

func editErrorResult(kind, msg string) sdk.ToolResult {
	return sdk.ToolResult{
		Content: msg,
		Details: map[string]any{
			"diff":      "",
			"errorKind": kind,
		},
		IsError: true,
	}
}

func stripLeadingPlusLines(diffText string) string {
	lines := strings.Split(strings.ReplaceAll(diffText, "\r\n", "\n"), "\n")
	var out []string
	for _, l := range lines {
		if strings.HasPrefix(l, "+") {
			out = append(out, l[1:])
		} else {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// applyUnifiedDiffHunks applies one or more `@@` hunks (context `' '`, remove `'-'`,
// add `'+'`) to orig, matching each hunk's old-lines block in orig.
func applyUnifiedDiffHunks(orig, diffText string) (string, error) {
	rawLines := strings.Split(strings.ReplaceAll(diffText, "\r\n", "\n"), "\n")
	type hunk struct {
		oldLines []string
		newLines []string
	}
	var hunks []hunk
	var cur *hunk
	for _, line := range rawLines {
		if strings.HasPrefix(line, "@@") {
			hunks = append(hunks, hunk{})
			cur = &hunks[len(hunks)-1]
			continue
		}
		if strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") {
			continue
		}
		if cur == nil {
			if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "-") || strings.HasPrefix(line, "+") {
				hunks = append(hunks, hunk{})
				cur = &hunks[len(hunks)-1]
			} else {
				continue
			}
		}
		if line == "" {
			continue
		}
		switch line[0] {
		case ' ':
			cur.oldLines = append(cur.oldLines, line[1:])
			cur.newLines = append(cur.newLines, line[1:])
		case '-':
			cur.oldLines = append(cur.oldLines, line[1:])
		case '+':
			cur.newLines = append(cur.newLines, line[1:])
		case '\\':
			// "\ No newline at end of file"
		}
	}
	if len(hunks) == 0 {
		return orig, nil
	}
	content := strings.ReplaceAll(orig, "\r\n", "\n")
	for idx, h := range hunks {
		oldBlock := strings.Join(h.oldLines, "\n")
		newBlock := strings.Join(h.newLines, "\n")
		if oldBlock == "" {
			if content != "" && !strings.HasSuffix(content, "\n") {
				content += "\n"
			}
			content += newBlock
			continue
		}
		pos := strings.Index(content, oldBlock)
		if pos < 0 {
			return "", fmt.Errorf("hunk %d context not found in file", idx+1)
		}
		content = content[:pos] + newBlock + content[pos+len(oldBlock):]
	}
	return content, nil
}

// isRetiredSloppyDirective detects retired v19.4.x directives such as
// `*** Insert Before Block:`, `*** Edit File:`, `*** Find`, which apply_patch
// input must not carry.
func isRetiredSloppyDirective(line string) bool {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, "***") {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(t, "***")))
	for _, prefix := range []string{
		"edit file:", "find", "replace", "replace block:", "delete block:", "cut", "cut block:",
		"paste before", "paste after", "insert before", "insert after",
	} {
		if lower == prefix || strings.HasPrefix(lower, prefix+" ") || strings.HasPrefix(lower, prefix+"\t") || strings.HasPrefix(lower, prefix+":") {
			return true
		}
	}
	return false
}
