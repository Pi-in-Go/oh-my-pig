package files

import (
	"strings"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/hashline"
)

// EditMove is one move or rename an edit call asks for.
type EditMove struct {
	From string
	To   string
}

// EditCallInspection lists what an `edit` call would write.
type EditCallInspection struct {
	// Paths are the files the call names, in payload order.
	Paths []string
	// Moves are the move and rename destinations with their sources.
	Moves []EditMove
	// Certain is true only when the payload parsed in full and the lists are
	// exactly the files execution touches. When false, a caller that decides
	// how much to ask must not go below what it asks for a plain file write.
	Certain bool
	// LocalOnly is true for the replace, patch and apply_patch readings, which
	// write local files only and refuse a URL target. A URL named there is
	// never a reason to ask less than for a file write.
	LocalOnly bool
}

// Targets returns every path the call writes: the named files, then the move
// destinations.
func (i EditCallInspection) Targets() []string {
	out := append([]string(nil), i.Paths...)
	for _, mv := range i.Moves {
		out = append(out, mv.To)
	}
	return out
}

// InspectEditCall lists the files an `edit` call would write under the given
// edit.mode, without touching the filesystem. It follows executeEditDispatch
// branch for branch (the argument shape can select a mode other than the
// configured one), and reads each payload with the parser execution uses, so
// an approval prompt names the files the call really writes.
// upstream: packages/coding-agent/src/edit/index.ts (#inspect, #writtenTargets)
func InspectEditCall(mode string, params map[string]any) EditCallInspection {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if params == nil {
		return EditCallInspection{}
	}
	if _, hasOld := params["old_string"]; hasOld || mode == "replace" {
		if path, ok := params["path"].(string); ok {
			return EditCallInspection{Paths: nonBlank(path), Certain: strings.TrimSpace(path) != "", LocalOnly: true}
		}
	}
	if rawEdits, hasEdits := params["edits"]; hasEdits || mode == "patch" {
		if path, ok := params["path"].(string); ok {
			out := EditCallInspection{Paths: nonBlank(path), Certain: strings.TrimSpace(path) != "", LocalOnly: true}
			list, isList := rawEdits.([]any)
			if !isList {
				out.Certain = false
			}
			cur := path
			for _, raw := range list {
				entry, isMap := raw.(map[string]any)
				if !isMap {
					out.Certain = false
					continue
				}
				// Execution takes a rename only on an update, but a rename
				// written on another op is still named: it costs a prompt
				// row, never a missed target.
				if renameTo, _ := entry["rename"].(string); strings.TrimSpace(renameTo) != "" {
					out.Moves = append(out.Moves, EditMove{From: cur, To: renameTo})
					cur = renameTo
				}
			}
			return out
		}
	}
	input, ok := params["input"].(string)
	if !ok || strings.TrimSpace(input) == "" {
		return EditCallInspection{}
	}
	if mode == "apply_patch" || strings.HasPrefix(strings.TrimSpace(input), "*** Begin Patch") {
		ops, retired := parseApplyPatchOps(input)
		out := EditCallInspection{Certain: retired == "" && len(ops) > 0, LocalOnly: true}
		for _, op := range ops {
			if op.path != "" {
				out.Paths = append(out.Paths, op.path)
			} else {
				out.Certain = false
			}
			if op.moveTo != "" {
				out.Moves = append(out.Moves, EditMove{From: op.path, To: op.moveTo})
			}
		}
		return out
	}
	switch mode {
	case "magic":
		// SEARCH/REPLACE blocks name their file on any earlier text row, and a
		// payload whose blocks write nothing is read as sloppy afterwards. Both
		// readings are listed and the result is never Certain.
		if blocks, has := magicBlockTargets(input); has {
			out := EditCallInspection{Paths: blocks}
			paths, _ := sloppyEditTargets(input)
			out.Paths = appendUnique(out.Paths, paths...)
			return out
		}
		paths, parsed := sloppyEditTargets(input)
		return EditCallInspection{Paths: paths, Certain: parsed && len(paths) > 0}
	case "sloppy":
		paths, parsed := sloppyEditTargets(input)
		return EditCallInspection{Paths: paths, Certain: parsed && len(paths) > 0}
	}
	return inspectHashlineInput(input)
}

// inspectHashlineInput lists the section targets and MV destinations of a
// hashline payload; a payload that does not parse gives its first header path.
func inspectHashlineInput(input string) EditCallInspection {
	var out EditCallInspection
	patch, err := hashline.ParsePatchInput(input, hashline.SplitOptions{})
	if err == nil && patch != nil && len(patch.Sections) > 0 {
		for _, sec := range patch.Sections {
			if sec.Path != "" {
				out.Paths = append(out.Paths, sec.Path)
			}
			if op, opErr := sec.FileOp(); opErr == nil && op != nil && op.Kind == hashline.FileOpMove && op.Dest != "" {
				out.Moves = append(out.Moves, EditMove{From: sec.Path, To: op.Dest})
			}
		}
		if len(out.Paths) > 0 || len(out.Moves) > 0 {
			out.Certain = true
			return out
		}
	}
	if first, ok := hashline.FirstHeaderPath(input, hashline.SplitOptions{}); ok && first != "" {
		return EditCallInspection{Paths: []string{first}}
	}
	return EditCallInspection{}
}

// sloppyEditTargets is SloppyEditTargets plus whether the payload parsed.
func sloppyEditTargets(input string) (paths []string, parsed bool) {
	input = stripTrailingEndPatch(input)
	if updates, err, handled := parseSloppyUpdatePatch(input); handled {
		return sloppyUpdatePatchPaths(input, updates, err), err == nil
	}
	sections, err := allSloppySections(input, false)
	if err != nil {
		return sloppyDeclaredPaths(input), false
	}
	for _, section := range sections {
		paths = append(paths, section.path)
	}
	return paths, true
}

// magicBlockTargets lists the file each SEARCH/REPLACE block of a magic
// payload would be applied to, as tryExecuteSloppyOrMagic picks it. has is
// false when the payload is not read as blocks at all.
func magicBlockTargets(input string) (targets []string, has bool) {
	if !strings.Contains(input, "<<<<<<<") || !strings.Contains(input, "=======") || !strings.Contains(input, ">>>>>>>") {
		return nil, false
	}
	lines := strings.Split(strings.ReplaceAll(input, "\r\n", "\n"), "\n")
	current := ""
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, "<<<<<<<") {
			if current != "" {
				targets = appendUnique(targets, current)
			}
			inReplace := false
			for i++; i < len(lines); i++ {
				t := strings.TrimSpace(lines[i])
				if t == "=======" && !inReplace {
					inReplace = true
					continue
				}
				if strings.HasPrefix(t, ">>>>>>>") {
					break
				}
			}
			continue
		}
		if name, ok := magicFileRow(trimmed); ok {
			current = name
		}
	}
	return targets, true
}

// magicFileRow reads a row outside a SEARCH/REPLACE block as the file the
// next block applies to. ok is false for a blank row and a code fence.
func magicFileRow(trimmed string) (string, bool) {
	if trimmed == "" || strings.HasPrefix(trimmed, "```") {
		return "", false
	}
	// Strip optional `[path]` brackets.
	cand := strings.TrimPrefix(strings.TrimSuffix(trimmed, "]"), "[")
	if hashIdx := strings.IndexByte(cand, '#'); hashIdx > 0 {
		cand = cand[:hashIdx]
	}
	return strings.TrimSpace(cand), true
}

func nonBlank(path string) []string {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	return []string{path}
}

func appendUnique(list []string, items ...string) []string {
	for _, item := range items {
		seen := false
		for _, have := range list {
			if have == item {
				seen = true
				break
			}
		}
		if !seen {
			list = append(list, item)
		}
	}
	return list
}
