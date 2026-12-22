package files

import (
	"fmt"
	"strings"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/hashline"
)

// A foreign update hunk must not pass through sloppy's marker recovery or
// Codex's first-match patch placement. Parse the entire tool argument first,
// then place each hunk exactly once against the original file.
// upstream: crates/edit/src/modes/sloppy/update_patch.rs (v19.8.8)

const (
	sloppyPatchBegin  = "*** Begin Patch"
	sloppyPatchEnd    = "*** End Patch"
	sloppyPatchUpdate = "*** Update File: "
)

type sloppyPatchUpdateFile struct {
	path string
	// rows are complete hunk rows, including their `@@` separators and diff
	// prefixes.
	rows []string
}

// parseSloppyUpdatePatch returns handled=false to delegate to sloppy. It
// dispatches only on the first section's shape: a later `@@` in a Find or
// Insert body is not a patch opener.
func parseSloppyUpdatePatch(input string) (updates []sloppyPatchUpdateFile, err *hashline.EditError, handled bool) {
	lines := rustLines(input)
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	wrapped := false
	if len(lines) > 0 && lines[0] == sloppyPatchBegin {
		wrapped = true
		lines = lines[1:]
	}
	if len(lines) == 0 {
		return nil, nil, false
	}
	first := lines[0]
	if strings.HasPrefix(first, "*** Add File:") || strings.HasPrefix(first, "*** Delete File:") {
		return nil, hashline.ParseError("Sloppy patches only support Update File hunks."), true
	}
	if !strings.HasPrefix(first, "*** Update File:") {
		return nil, nil, false
	}
	body, found := "", false
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) != "" {
			body, found = line, true
			break
		}
	}
	if !found {
		return nil, nil, false
	}
	if strings.HasPrefix(body, "*** Move to:") {
		return nil, hashline.ParseError("Sloppy patches cannot move files."), true
	}
	if !strings.HasPrefix(body, "@@") {
		return nil, nil, false
	}
	updates, err = parseSloppyPatchUpdates(lines, wrapped)
	return updates, err, true
}

// parseSloppyPatchUpdates: a `*** Begin Patch` payload must close with
// `*** End Patch`; a bare one may also end at EOF, since the trailing closer
// nothing opened is removed before parsing.
func parseSloppyPatchUpdates(lines []string, wrapped bool) ([]sloppyPatchUpdateFile, *hashline.EditError) {
	var updates []sloppyPatchUpdateFile
	for {
		header := ""
		if len(lines) > 0 {
			header, lines = lines[0], lines[1:]
		} else if !wrapped {
			return updates, nil
		}
		if header == sloppyPatchEnd {
			blank := true
			for _, line := range lines {
				if strings.TrimSpace(line) != "" {
					blank = false
					break
				}
			}
			// Rust's `all` consumes rows up to the first non-blank one.
			if blank {
				return updates, nil
			}
			for len(lines) > 0 {
				line := lines[0]
				lines = lines[1:]
				if strings.TrimSpace(line) != "" {
					break
				}
			}
		}
		path, ok := strings.CutPrefix(header, sloppyPatchUpdate)
		if !ok || path == "" || path != strings.TrimSpace(path) {
			return nil, hashline.ParseError("Expected an explicit *** Update File: path or a final *** End Patch.")
		}
		var rows []string
		for len(lines) > 0 && lines[0] == "@@" {
			lines = lines[1:]
			rows = append(rows, "@@")
			hasOld, hasChange := false, false
			for len(lines) > 0 && lines[0] != "" && strings.IndexByte(" -+", lines[0][0]) >= 0 {
				row := lines[0]
				lines = lines[1:]
				if row[0] != '+' {
					hasOld = true
				}
				if row[0] != ' ' {
					hasChange = true
				}
				rows = append(rows, row)
			}
			if !hasOld || !hasChange {
				return nil, hashline.ParseError(fmt.Sprintf("Each @@ hunk in %s needs old or context lines and a change.", path))
			}
		}
		if len(rows) == 0 {
			return nil, hashline.ParseError(fmt.Sprintf("Expected a complete @@ hunk in %s.", path))
		}
		updates = append(updates, sloppyPatchUpdateFile{path: path, rows: rows})
	}
}

// sloppyUpdatePatchPaths lists the files a patch-form payload names, for
// approval displays. Prefixes are significant: ` *** Update File: ...` is
// context.
func sloppyUpdatePatchPaths(input string, updates []sloppyPatchUpdateFile, err *hashline.EditError) []string {
	var paths []string
	if err != nil {
		for _, line := range rustLines(input) {
			if path, ok := strings.CutPrefix(line, sloppyPatchUpdate); ok && path != "" {
				paths = append(paths, path)
			}
		}
		return paths
	}
	for _, update := range updates {
		paths = append(paths, update.path)
	}
	return paths
}

func splitTerminator(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

func (u *sloppyPatchUpdateFile) apply(text string) (string, *hashline.EditError) {
	lines := splitTerminator(text)
	var after strings.Builder
	cursor := 0
	var hunks [][]string
	for _, row := range u.rows[1:] {
		if row == "@@" {
			hunks = append(hunks, nil)
			continue
		}
		if len(hunks) == 0 {
			hunks = append(hunks, nil)
		}
		hunks[len(hunks)-1] = append(hunks[len(hunks)-1], row)
	}
	if len(hunks) == 0 {
		hunks = [][]string{nil}
	}
	for _, hunk := range hunks {
		var old []string
		for _, row := range hunk {
			if row[0] != '+' {
				old = append(old, row[1:])
			}
		}
		start, matches := -1, 0
		for i := 0; i+len(old) <= len(lines); i++ {
			same := true
			for j := range old {
				if lines[i+j] != old[j] {
					same = false
					break
				}
			}
			if same {
				if matches == 0 {
					start = i
				}
				matches++
				if matches > 1 {
					break
				}
			}
		}
		if matches == 0 {
			return "", hashline.ApplyError(fmt.Sprintf("Failed to find exact hunk lines in %s.", u.path))
		}
		if matches > 1 {
			return "", hashline.ApplyError(fmt.Sprintf("Ambiguous hunk in %s: provide more context lines.", u.path))
		}
		if start < cursor {
			return "", hashline.ApplyError(fmt.Sprintf("Overlapping or out-of-order hunks in %s.", u.path))
		}
		for _, row := range lines[cursor:start] {
			after.WriteString(row)
			after.WriteByte('\n')
		}
		for _, row := range hunk {
			if row[0] != '-' {
				after.WriteString(row[1:])
				after.WriteByte('\n')
			}
		}
		cursor = start + len(old)
	}
	for _, row := range lines[cursor:] {
		after.WriteString(row)
		after.WriteByte('\n')
	}
	result := after.String()
	if !strings.HasSuffix(text, "\n") {
		result = strings.TrimSuffix(result, "\n")
	}
	if result == text {
		return "", hashline.ApplyError(fmt.Sprintf("Patch makes no change in %s.", u.path))
	}
	return result, nil
}

// mapSloppyPatchFiles applies each update to its file. It never asks for a
// suffix match for a missing target, and two authored paths resolving to one
// file cannot stage two writes.
func mapSloppyPatchFiles(updates []sloppyPatchUpdateFile, files hashline.FileSource, visit func(read *hashline.FileRead, after string) *hashline.EditError) *hashline.EditError {
	seen := map[string]bool{}
	for i := range updates {
		update := &updates[i]
		resolved, err := files.Resolve(update.path)
		if err != nil {
			return err
		}
		if resolved.Display != update.path {
			return hashline.ParseError(fmt.Sprintf("Expected a literal file path, not %s.", update.path))
		}
		read, err := files.TryRead(resolved)
		if err != nil {
			return err
		}
		if read == nil {
			return hashline.RejectedError(hashline.RejectionFileNotFound, fmt.Sprintf("File not found: %s", update.path))
		}
		if len(updates) > 1 {
			if seen[read.Canonical] {
				return hashline.ParseError(fmt.Sprintf("Repeated patch target: %s.", update.path))
			}
			seen[read.Canonical] = true
		}
		after, err := update.apply(read.Text)
		if err != nil {
			return err
		}
		if err := visit(read, after); err != nil {
			return err
		}
	}
	return nil
}
