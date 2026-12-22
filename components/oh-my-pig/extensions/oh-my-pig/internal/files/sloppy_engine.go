package files

import (
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/hashline"
)

// `sloppy` mode: tolerant-match edits inside `@@:open` sections. Raw Find
// anchors paired with literal replacements or insertions.
// upstream: crates/edit/src/modes/sloppy/mod.rs (v19.8.8)

const sloppyMissingTarget = "Missing file target: start the payload with @@:open relative/path.ts."

func sloppyStagedFile(read *hashline.FileRead, op hashline.EngineFileOp) hashline.StagedFile {
	return hashline.StagedFile{
		Display:      read.Resolved.Display,
		Absolute:     read.Resolved.Absolute,
		Canonical:    read.Canonical,
		Op:           op,
		Existed:      true,
		BeforeRaw:    read.Raw,
		HasBeforeRaw: true,
		Before:       read.Text,
		PathHeader:   true,
	}
}

func sloppyStageUpdate(read *hashline.FileRead, text string) (hashline.StagedFile, *hashline.EditError) {
	file := sloppyStagedFile(read, hashline.EngineFileOpUpdate)
	persisted, err := read.Persist(text)
	if err != nil {
		return hashline.StagedFile{}, err
	}
	output := hashline.GenerateDiffStringForPath(read.Text, text, 0, false, read.Resolved.Display)
	file.Persisted = persisted
	file.HasPersisted = true
	file.After = text
	file.Diff = output.Diff
	file.FirstChangedLine = output.FirstChangedLine
	return file, nil
}

// sloppyReadTarget reads a target that must exist.
func sloppyReadTarget(files hashline.FileSource, authored string) (*hashline.FileRead, *hashline.EditError) {
	resolved, err := files.Resolve(authored)
	if err != nil {
		return nil, err
	}
	read, err := files.TryRead(resolved)
	if err != nil {
		return nil, err
	}
	if read == nil {
		return nil, hashline.RejectedError(hashline.RejectionFileNotFound, "File not found: "+resolved.Display)
	}
	return read, nil
}

// stageSloppy parses a sloppy payload and stages every file in memory. Any
// returned error means nothing may be written.
func stageSloppy(input string, files hashline.FileSource, store *hashline.Store) ([]hashline.StagedFile, *hashline.EditError) {
	if updates, err, handled := parseSloppyUpdatePatch(input); handled {
		if err != nil {
			return nil, err
		}
		var staged []hashline.StagedFile
		if err := mapSloppyPatchFiles(updates, files, func(read *hashline.FileRead, after string) *hashline.EditError {
			file, stageErr := sloppyStageUpdate(read, after)
			if stageErr != nil {
				return stageErr
			}
			staged = append(staged, file)
			return nil
		}); err != nil {
			return nil, err
		}
		return staged, nil
	}
	sections, err := splitSloppySections(input)
	if err != nil {
		return nil, err
	}
	if len(sections) == 0 {
		return nil, hashline.ParseError(sloppyMissingTarget)
	}
	multiFile := len(sections) > 1
	staged := make([]hashline.StagedFile, 0, len(sections))
	var unchanged []*hashline.EditError
	for _, section := range sections {
		read, readErr := sloppyReadTarget(files, section.path)
		if readErr != nil {
			if multiFile {
				return nil, hashline.InFileError(section.path, readErr)
			}
			return nil, readErr
		}
		var notes []string
		context := sloppyApplyContext{
			path:      read.Resolved.Display,
			notes:     &notes,
			store:     store,
			canonical: read.Canonical,
			pass:      sloppyApplyStage,
		}
		// A section that does not parse fails a single-file payload; in a
		// multi-file one it is that file's rejection.
		var applied sloppyApplied
		if multiFile {
			applied = applySloppySection(read.Text, section.body, context)
		} else {
			var applyErr *hashline.EditError
			if applied, applyErr = applySloppy(read.Text, section.body, context); applyErr != nil {
				return nil, applyErr
			}
		}
		if applied.changed {
			file, stageErr := sloppyStageUpdate(read, applied.text)
			if stageErr != nil {
				return nil, stageErr
			}
			file.AfterPreview = notes
			if applied.rejected != nil {
				message := applied.rejected.Error()
				file.AfterPreview = append(file.AfterPreview, sloppyPartialNotice+"\n"+message)
				file.Rejection = message
			}
			staged = append(staged, file)
			continue
		}
		file := sloppyStagedFile(read, hashline.EngineFileOpNoop)
		file.After = read.Text
		message := applied.rejected.Error()
		file.AfterPreview = append(file.AfterPreview, sloppyPartialNotice+"\n"+message)
		file.Rejection = message
		if multiFile {
			display := read.Resolved.Display
			unchanged = append(unchanged, sloppyRemessage(applied.rejected, func(message string) string {
				return "[" + display + "]: " + message
			}))
		} else {
			unchanged = append(unchanged, applied.rejected)
		}
		staged = append(staged, file)
	}
	changed := false
	for i := range staged {
		if staged[i].Op != hashline.EngineFileOpNoop {
			changed = true
			break
		}
	}
	// No file changed: the call fails with every file's rejections.
	if failure := sloppyJoinFailures(unchanged); failure != nil && !changed {
		return nil, failure
	}
	return staged, nil
}

// SloppyPreviewFile is one file's diff preview; Error and Diff are mutually
// exclusive.
// upstream: crates/edit/src/engine.rs (PreviewFile)
type SloppyPreviewFile struct {
	Display          string
	Diff             string
	HasDiff          bool
	FirstChangedLine uint32
	Error            string
	Op               hashline.EngineFileOp
}

func sloppyPreviewUpdate(read *hashline.FileRead, after string, streaming bool) SloppyPreviewFile {
	output := hashline.GenerateDiffStringForPath(read.Text, after, 0, streaming, read.Resolved.Display)
	return SloppyPreviewFile{
		Display:          read.Resolved.Display,
		Diff:             output.Diff,
		HasDiff:          true,
		FirstChangedLine: output.FirstChangedLine,
		Op:               hashline.EngineFileOpUpdate,
	}
}

// previewSloppy computes the diff a payload would produce without writing
// files or session state. With streaming, input may be incomplete: an
// unfinished last row and operation are ignored and failures stay silent.
func previewSloppy(input string, streaming bool, files hashline.FileSource, store *hashline.Store) []SloppyPreviewFile {
	if updates, err, handled := parseSloppyUpdatePatch(input); handled {
		var previews []SloppyPreviewFile
		if err == nil {
			err = mapSloppyPatchFiles(updates, files, func(read *hashline.FileRead, after string) *hashline.EditError {
				previews = append(previews, sloppyPreviewUpdate(read, after, streaming))
				return nil
			})
		}
		if err == nil {
			return previews
		}
		if streaming {
			return nil
		}
		return []SloppyPreviewFile{{Error: err.Error()}}
	}
	body := input
	if streaming {
		if end := strings.LastIndexByte(input, '\n'); end >= 0 {
			body = input[:end+1]
		} else {
			body = ""
		}
	}
	sections, err := splitSloppySectionsForPreview(body, streaming)
	if err != nil {
		return []SloppyPreviewFile{{Error: err.Error()}}
	}
	if len(sections) == 0 {
		if !streaming && strings.TrimSpace(input) != "" {
			if all, allErr := splitSloppySections(input); allErr == nil && len(all) == 0 {
				return []SloppyPreviewFile{{Error: sloppyMissingTarget}}
			}
		}
		return nil
	}
	var previews []SloppyPreviewFile
	last := len(sections) - 1
	for index, section := range sections {
		// Only the last section can still be streaming; the next `@@:open`
		// header closes every earlier one.
		streaming := streaming && index == last
		read, readErr := sloppyReadTarget(files, section.path)
		if readErr != nil {
			if !streaming {
				previews = append(previews, SloppyPreviewFile{Display: section.path, Error: readErr.Error()})
			}
			continue
		}
		pass := sloppyApplyPreview
		if streaming {
			pass = sloppyApplyStreaming
		}
		var notes []string
		applied, applyErr := applySloppy(read.Text, section.body, sloppyApplyContext{
			path: read.Resolved.Display, notes: &notes, store: store, canonical: read.Canonical, pass: pass,
		})
		switch {
		case applyErr == nil && applied.changed:
			previews = append(previews, sloppyPreviewUpdate(read, applied.text, streaming))
		case streaming:
		default:
			failure := applyErr
			if failure == nil {
				failure = applied.rejected
			}
			previews = append(previews, SloppyPreviewFile{
				Display: read.Resolved.Display, Error: failure.Error(), Op: hashline.EngineFileOpUpdate,
			})
		}
	}
	return previews
}

// SloppyEditTargets lists the files a sloppy payload (or its
// `*** Update File:` patch form) names, without touching the filesystem. It is
// what approval tiers and approval cache keys are computed from.
// upstream: crates/edit/src/modes/sloppy/mod.rs (inspect)
func SloppyEditTargets(input string) []string {
	input = stripTrailingEndPatch(input)
	if updates, err, handled := parseSloppyUpdatePatch(input); handled {
		return sloppyUpdatePatchPaths(input, updates, err)
	}
	sections, err := allSloppySections(input, false)
	if err != nil {
		return sloppyDeclaredPaths(input)
	}
	paths := make([]string, 0, len(sections))
	for _, section := range sections {
		paths = append(paths, section.path)
	}
	return paths
}

// executeSloppy parses and applies a sloppy payload. Staging covers every
// file before the first write; a file whose operations were partly rejected
// still lands its applied ones and the result is marked as an error.
func executeSloppy(ctx sdk.Context, store *hashline.Store, cwd, input string) (sdk.ToolResult, error) {
	if store == nil {
		store = hashline.ForSession(ctx)
	} else if s := hashline.ForSession(ctx); hashline.HasSessionID(ctx) {
		store = s
	}
	input = stripTrailingEndPatch(input)
	fileSrc, urlMap := newEditFileSource(ctx, cwd)
	fail := func(err *hashline.EditError) (sdk.ToolResult, error) {
		return sdk.ToolResult{
			Content: err.Error(),
			Details: map[string]any{"diff": "", "errorKind": err.Kind()},
			IsError: true,
		}, nil
	}
	if strings.TrimSpace(input) == "" {
		return fail(hashline.ParseError(sloppyMissingTarget))
	}
	staged, stageErr := stageSloppy(input, fileSrc, store)
	if stageErr != nil {
		return fail(stageErr)
	}
	if gateErr := hashline.CheckStagedGate(ctx, staged, urlMap); gateErr != nil {
		return fail(gateErr)
	}
	return commitStagedEdits(ctx, store, staged)
}
