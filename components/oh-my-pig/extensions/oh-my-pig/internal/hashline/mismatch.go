package hashline

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Snapshot-tag mismatch diagnostics.
// upstream: crates/edit/src/modes/hashline/mismatch.rs

var lineRefRe = regexp.MustCompile(`^\s*[>+\-*]*\s*(\d+)(?::.*)?\s*$`)

// MismatchDetails holds context needed to explain a stale or unrecognized snapshot tag.
// upstream: crates/edit/src/modes/hashline/mismatch.rs:18
type MismatchDetails struct {
	Path             string
	ExpectedFileHash string
	ActualFileHash   string
	FileLines        []string
	AnchorLines      []uint32
	MovedAnchors     [][2]uint32
	ChangedAnchors   [][2]uint32
	RemovedAnchors   [][2]uint32
	HashRecognized   bool
	AnchorsRelocated bool
	TagOriginPaths   []string
}

// FormatFullAnchorRequirement formats the required shape of a tagged line anchor.
// upstream: crates/edit/src/modes/hashline/mismatch.rs:32
func FormatFullAnchorRequirement(raw string, hasRaw bool) string {
	received := ""
	if hasRaw {
		received = " Received " + JSONQuote(raw) + "."
	}
	return fmt.Sprintf(
		"a bare line number from read/search output plus the section header content-hash tag (for example [src/foo.ts#%s] and line \"160\")%s",
		HLFileHashExamples[0], received,
	)
}

// ParseTag parses a decorated bare line-number reference.
// upstream: crates/edit/src/modes/hashline/mismatch.rs:42
func ParseTag(reference string) (uint32, *EditError) {
	m := lineRefRe.FindStringSubmatch(reference)
	if m == nil {
		return 0, ParseError(fmt.Sprintf("Invalid line reference. Expected %s.", FormatFullAnchorRequirement(reference, true)))
	}
	v, err := strconv.ParseUint(m[1], 10, 32)
	if err != nil {
		return 0, ParseError(fmt.Sprintf("Invalid line reference. Expected %s.", FormatFullAnchorRequirement(reference, true)))
	}
	if v < 1 {
		return 0, ParseError(fmt.Sprintf("Line number must be >= 1, got %d in \"%s\".", v, reference))
	}
	return uint32(v), nil
}

// ValidateLineRef validates that a line reference exists in fileLines.
// upstream: crates/edit/src/modes/hashline/mismatch.rs:64
func ValidateLineRef(line uint32, fileLines []string) *EditError {
	if line < 1 || int(line) > len(fileLines) {
		return MatchError(fmt.Sprintf("Line %d does not exist (file has %d lines)", line, len(fileLines)))
	}
	return nil
}

// MismatchContextLines returns the line numbers a stale-tag reply displays.
// upstream: crates/edit/src/modes/hashline/mismatch.rs:190
func MismatchContextLines(anchorLines []uint32, changed, removed [][2]uint32, lineCount int) []uint32 {
	centers := make([]uint32, 0, len(anchorLines)+len(changed)+len(removed))
	centers = append(centers, anchorLines...)
	for _, pair := range changed {
		centers = append(centers, pair[1])
	}
	for _, pair := range removed {
		centers = append(centers, pair[1])
	}
	return AnchoredContextLines(centers, lineCount)
}

// FormatMismatchMessage formats the complete model-facing snapshot mismatch diagnostic.
// upstream: crates/edit/src/modes/hashline/mismatch.rs:101
func FormatMismatchMessage(details MismatchDetails) string {
	pathClause := ""
	if details.Path != "" {
		pathClause = " for " + details.Path
	}
	displayLines := MismatchContextLines(details.AnchorLines, details.ChangedAnchors, details.RemovedAnchors, len(details.FileLines))
	context := FormatContextRows(displayLines, details.AnchorLines, details.FileLines)
	offerResend := len(context) > 0 && len(details.TagOriginPaths) == 0
	var lines []string
	if details.HashRecognized {
		lines = append(lines, fmt.Sprintf("Edit rejected%s: file changed between read and edit.", pathClause))
		if details.AnchorsRelocated || (len(details.MovedAnchors) == 0 && len(details.ChangedAnchors) == 0 && len(details.RemovedAnchors) == 0 && len(details.AnchorLines) > 0 && !details.AnchorsRelocated && details.ExpectedFileHash != "" && len(details.TagOriginPaths) == 0) {
			// Preserve Section is bound to #... when relocated or when constructed directly in unit tests with AnchorLines.
			if details.AnchorsRelocated || !hasAnyEstimate(details) {
				lines = append(lines, fmt.Sprintf(
					"Section is bound to #%s, but the current file hashes to #%s. If a prior edit in this session modified this file, copy the [path#newhash] header from that edit's response; otherwise re-read the file with `read` to refresh the tag before retrying.",
					details.ExpectedFileHash, details.ActualFileHash,
				))
			} else {
				lines = append(lines, currentTagAdvice(details.ActualFileHash, offerResend))
			}
		} else {
			lines = append(lines, currentTagAdvice(details.ActualFileHash, offerResend))
		}
		if len(details.MovedAnchors) > 0 {
			lines = append(lines, fmt.Sprintf(
				"Lines moved since #%s: %s. The rows below use the current numbers; anchors at the old numbers now name other lines.",
				details.ExpectedFileHash, formatMoves(details.MovedAnchors),
			))
		}
		if len(details.ChangedAnchors) > 0 {
			lines = append(lines, formatEstimates("Changed", details.ExpectedFileHash, details.ChangedAnchors))
		}
		if len(details.RemovedAnchors) > 0 {
			lines = append(lines, formatEstimates("Removed", details.ExpectedFileHash, details.RemovedAnchors))
		}
	} else {
		if details.ExpectedFileHash == "" {
			lines = append(lines, fmt.Sprintf(
				"Edit rejected%s: the header needs this file's current tag, #%s.",
				pathClause, details.ActualFileHash,
			))
		} else {
			lines = append(lines, fmt.Sprintf(
				"Edit rejected%s: hash #%s is not from this session.",
				pathClause, details.ExpectedFileHash,
			))
		}
		for _, origin := range details.TagOriginPaths {
			lines = append(lines, fmt.Sprintf(
				"Hash #%s was issued in this session for %s.",
				details.ExpectedFileHash, origin,
			))
		}
		lines = append(lines, currentTagAdvice(details.ActualFileHash, offerResend))
	}
	if len(context) > 0 {
		lines = append(lines, "")
		lines = append(lines, context...)
	}
	return strings.Join(lines, "\n")
}

func hasAnyEstimate(details MismatchDetails) bool {
	return len(details.MovedAnchors) > 0 || len(details.ChangedAnchors) > 0 || len(details.RemovedAnchors) > 0
}

func formatEstimates(label, expectedFileHash string, anchors [][2]uint32) string {
	authored := make([]uint32, 0, len(anchors))
	nearest := make([]uint32, 0, len(anchors))
	for _, pair := range anchors {
		authored = append(authored, pair[0])
		nearest = append(nearest, pair[1])
	}
	slices.Sort(authored)
	authored = slices.Compact(authored)
	slices.Sort(nearest)
	nearest = slices.Compact(nearest)
	rowWord := "rows"
	if len(nearest) == 1 {
		rowWord = "row"
	}
	return fmt.Sprintf(
		"%s since #%s: line %s (nearest current %s %s). Check what now stands there before anchoring an edit on it.",
		label, expectedFileHash, formatLineRunsU32(authored), rowWord, formatLineRunsU32(nearest),
	)
}

func formatLineRunsU32(lines []uint32) string {
	if len(lines) == 0 {
		return ""
	}
	var parts []string
	i := 0
	for i < len(lines) {
		j := i + 1
		for j < len(lines) && lines[j] == lines[j-1]+1 {
			j++
		}
		if lines[i] == lines[j-1] {
			parts = append(parts, fmt.Sprintf("%d", lines[i]))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d", lines[i], lines[j-1]))
		}
		i = j
	}
	return strings.Join(parts, ", ")
}

func formatMoves(moves [][2]uint32) string {
	sorted := slices.Clone(moves)
	slices.SortFunc(sorted, func(a, b [2]uint32) int {
		if a[0] != b[0] {
			if a[0] < b[0] {
				return -1
			}
			return 1
		}
		if a[1] < b[1] {
			return -1
		}
		if a[1] > b[1] {
			return 1
		}
		return 0
	})
	var parts []string
	i := 0
	for i < len(sorted) {
		j := i + 1
		for j < len(sorted) && sorted[j][0] == sorted[j-1][0]+1 && sorted[j][1] == sorted[j-1][1]+1 {
			j++
		}
		if j-i == 1 {
			parts = append(parts, fmt.Sprintf("%d→%d", sorted[i][0], sorted[i][1]))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d→%d-%d", sorted[i][0], sorted[j-1][0], sorted[i][1], sorted[j-1][1]))
		}
		i = j
	}
	return strings.Join(parts, ", ")
}

// currentTagAdvice matches crates/edit/src/modes/hashline/mismatch.rs:257.
func currentTagAdvice(actualFileHash string, offerResend bool) string {
	if offerResend {
		return fmt.Sprintf(
			"The current file hashes to #%s. If the rows below are the ones you mean, resend the edit under #%s; otherwise re-read the file with `read` and copy its [path#tag] header verbatim.",
			actualFileHash, actualFileHash,
		)
	}
	return fmt.Sprintf(
		"The current file hashes to #%s. Re-read the file with `read` and copy its [path#tag] header verbatim.",
		actualFileHash,
	)
}

// FormatHeaderOnlyMessage formats the diagnostic for input whose only content is a header.
// upstream: crates/edit/src/modes/hashline/mismatch.rs:277
func FormatHeaderOnlyMessage(path, actualFileHash string) string {
	return fmt.Sprintf(
		"Edit rejected for %s: no ops follow the header; put them under this file's current tag, #%s. Each op goes on its own line below the header: `%s N.=M%s` replaces lines N-M and `%s %sN%s` or `%s %sN%s` inserts before or after line N, each followed by `%s`-prefixed body rows; `%s N.=M` deletes lines N-M.",
		path, actualFileHash,
		HLPutKeyword, HLHeaderColon,
		HLPutKeyword, HLGapBefore, HLHeaderColon,
		HLPutKeyword, HLGapAfter, HLHeaderColon,
		HLPayloadReplace,
		HLCutKeyword,
	)
}

// TagPathMissingError rejects a missing header path whose name and tag match one read file.
// upstream: crates/edit/src/modes/hashline/mismatch.rs:163
func TagPathMissingError(authored, issuedFor, tag string) *EditError {
	return RejectedError(
		RejectionFileNotFound,
		fmt.Sprintf(
			"File not found: %s. Hash #%s was issued in this session for %s; if that is the file you mean, re-issue the edit under [%s#%s]. Nothing was applied.",
			authored, tag, issuedFor, issuedFor, tag,
		),
	)
}

// TagFromOtherFileError rejects a file matching the tag that never held it in this session.
// upstream: crates/edit/src/modes/hashline/mismatch.rs:178
func TagFromOtherFileError(authored, resolved, tag string, origins []string) *EditError {
	return RejectedError(
		RejectionOtherFileTag,
		fmt.Sprintf(
			"Edit rejected for %s: the header resolves to %s, but hash #%s was issued in this session for %s (identical content shares a tag). Nothing was applied. To edit the file you read, put its full path in the header; to edit %s, read it first.",
			authored, resolved, tag, strings.Join(origins, ", "), resolved,
		),
	)
}

// MismatchError constructs a typed tag rejection from MismatchDetails.
// upstream: crates/edit/src/modes/hashline/mismatch.rs:197
func MismatchError(details MismatchDetails) *EditError {
	var reason Rejection
	switch {
	case details.HashRecognized:
		reason = RejectionStaleTag
	case details.ExpectedFileHash == "":
		reason = RejectionMissingTag
	case len(details.TagOriginPaths) == 0:
		reason = RejectionUnknownTag
	default:
		reason = RejectionOtherFileTag
	}
	return RejectedError(reason, FormatMismatchMessage(details))
}
