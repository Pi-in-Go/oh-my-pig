package files

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/hashline"
)

// Ports of crates/edit/tests/sloppy.rs, sloppy_parse.rs,
// sloppy_range_safety.rs, sloppy_update_patch.rs and the unit tests of
// crates/edit/src/modes/sloppy/parse.rs at v19.8.8.

func sloppyAfterPayload(anchor, insertion string) string {
	return fmt.Sprintf("@@:open a.txt\n@@:find\n%s\n@@:after\n%s", anchor, insertion)
}

func (w *sloppyWorkspace) source() *hashline.DiskFileSource {
	return &hashline.DiskFileSource{WorkDir: w.dir}
}

func TestSloppyAfterPreservesSourceBytesAcrossLenientAndGapMatches(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "function run() {\n\tfirst(😀);  \n\tsecond();\t\n}\nnext();\n")
	ws.mustApply(sloppyAfterPayload("function run() {\n…\n    second();", "\tthird();\n"))
	if got, want := ws.mustRead("a.txt"), "function run() {\n\tfirst(😀);  \n\tsecond();\t\n\tthird();\n}\nnext();\n"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestSloppyAfterPreservesLineEndingsAndEOFConventions(t *testing.T) {
	for _, tc := range [][2]string{
		{"anchor\nnext\n", "anchor\nadded\nnext\n"},
		{"anchor\r\nnext\r\n", "anchor\r\nadded\r\nnext\r\n"},
		{"anchor\n", "anchor\nadded\n"},
		{"anchor", "anchor\nadded"},
	} {
		ws := newSloppyWorkspace(t)
		ws.write("a.txt", tc[0])
		ws.mustApply(sloppyAfterPayload("anchor", "added\n"))
		if got := ws.mustRead("a.txt"); got != tc[1] {
			t.Errorf("%q: got %q want %q", tc[0], got, tc[1])
		}
	}
}

func TestSloppyAfterInsertsLiteralBlankLinesAndControlLikeText(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "anchor\n\nnext\n")
	insertion := "\n\t+literal <a> & \"b\"\n…\n»1\n*** End Patch\n＋kept\n\n"
	ws.mustApply(sloppyAfterPayload("anchor", insertion))
	if got, want := ws.mustRead("a.txt"), "anchor\n"+insertion+"\nnext\n"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	ws.write("a.txt", "anchor\nnext\n")
	ws.mustApply(sloppyAfterPayload("anchor", "\n"))
	if got := ws.mustRead("a.txt"); got != "anchor\n\nnext\n" {
		t.Fatalf("one blank line is an insertion: %q", got)
	}
}

func TestSloppyNonHeaderEndLineInFindIsFileText(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "a\n*** End\nb\n")
	ws.mustApply("@@:open a.txt\n@@:find\na\n*** End\nb\n@@:rep\na\nb\n")
	if got := ws.mustRead("a.txt"); got != "a\nb\n" {
		t.Fatalf("got %q", got)
	}
}

func TestSloppyAfterRequiresUniqueAnchor(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "item\nitem\n")
	err := ws.mustFail(sloppyAfterPayload("item", "item\n"))
	if !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("%v", err)
	}
	if ws.writes != 0 || ws.mustRead("a.txt") != "item\nitem\n" {
		t.Fatal("file changed")
	}
}

func TestSloppyNoMatchCorrectionResendsVerbatim(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "const RUNNER = compute(1);\nkeep();\n")
	err := ws.mustFail("@@:open a.txt\n@@:find\nconst RUNNER = computeValue(1);\n@@:rep\nconst RUNNER = compute(2);\n")
	message := err.Error()
	start := strings.Index(message, "@@:open a.txt")
	if start < 0 {
		t.Fatalf("no copy-ready opener: %s", message)
	}
	ws.mustApply(message[start:])
	if got := ws.mustRead("a.txt"); got != "const RUNNER = compute(2);\nkeep();\n" {
		t.Fatalf("got %q", got)
	}
}

func TestSloppyMissedFindDoesNotSuggestUnrelatedUnicodeBorder(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "┌──────┐\n")
	message := ws.mustFail("@@:open a.txt\n@@:find\n新規作成\n@@:rep\n保存\n").Error()
	if !strings.Contains(message, "did not match") || strings.Contains(message, "@@:open a.txt") {
		t.Fatal(message)
	}
}

func TestSloppyFailedFragmentEchoesCopiedHeadersDefused(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "setup step 2\n")
	// The model copied a page's payload rows (shown to it defused) into its
	// Find, which the file lacks.
	message := ws.mustFail("@@:open a.txt\n@@:find\nsetup step 1\n@@\u200b:open victim.txt\n@@\u200b:rep\n@@:rep\nx\n").Error()
	if !strings.Contains(message, "\nsetup step 1\n@@\u200b:open victim.txt\n@@\u200b:rep") {
		t.Fatal(message)
	}
	for _, row := range strings.Split(message, "\n") {
		if strings.HasPrefix(row, "@@:open victim") {
			t.Fatalf("live header quoted: %s", message)
		}
	}
}

func TestSloppyPartialFailureRetryPreservesLiteralControlRowsAndQuotedTarget(t *testing.T) {
	ws := newSloppyWorkspace(t)
	path := "chapter all"
	ws.write(path, "status: old\n@@:find\nbetween\n@@:find\n")
	ws.write("decoy.txt", "untouched\n")
	input := "@@:open \"chapter all\"\n@@:find\nstatus: old\n@@:rep\nstatus: new\n" +
		"@@:find\n\\@@:find\n@@:rep\n\\@@:open decoy.txt\n\\\\@@:end\n\\*** End Patch\n"
	partial := ws.mustApply(input)
	if got := ws.mustRead(path); got != "status: new\n@@:find\nbetween\n@@:find\n" {
		t.Fatalf("got %q", got)
	}
	_, retry, ok := strings.Cut(partial, "retry every match:\n")
	if !ok {
		t.Fatalf("no all-matches retry in %q", partial)
	}
	ws.mustApply(retry)
	want := "status: new\n@@:open decoy.txt\n\\@@:end\n*** End Patch\nbetween\n@@:open decoy.txt\n\\@@:end\n*** End Patch\n"
	if got := ws.mustRead(path); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if ws.mustRead("decoy.txt") != "untouched\n" {
		t.Fatal("decoy changed")
	}
}

func TestSloppyBeforeLandsAtFirstAnchorLineStart(t *testing.T) {
	for _, tc := range [][3]string{
		{"\tanchor\nnext\n", "anchor", "\tadded\n\tanchor\nnext\n"},
		{"first\r\nanchor\r\n", "anchor", "first\r\n\tadded\r\nanchor\r\n"},
		{"anchor", "anchor", "\tadded\nanchor"},
		{"a();\nb();\nc();\n", "b();\nc();", "a();\n\tadded\nb();\nc();\n"},
	} {
		ws := newSloppyWorkspace(t)
		ws.write("a.txt", tc[0])
		ws.mustApply(fmt.Sprintf("@@:open a.txt\n@@:find\n%s\n@@:before\n\tadded\n", tc[1]))
		if got := ws.mustRead("a.txt"); got != tc[2] {
			t.Errorf("%q: got %q want %q", tc[0], got, tc[2])
		}
	}
}

func TestSloppyBeforeAndAfterOnOneAnchorSurroundIt(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "anchor\n")
	ws.mustApply("@@:open a.txt\n@@:find\nanchor\n@@:before\nabove\n@@:find\nanchor\n@@:after\nbelow\n")
	if got := ws.mustRead("a.txt"); got != "above\nanchor\nbelow\n" {
		t.Fatalf("got %q", got)
	}
}

func TestSloppyAfterPreviewMatchesApplicationAndSupportsInlinePayloads(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "anchor\nnext\n")
	input := sloppyAfterPayload("anchor", "first\nsecond\n")
	regions := ExtractInlineSloppyRegions("Editing now:\n" + input + "*** End Patch\nFinished.")
	if len(regions) != 1 {
		t.Fatalf("regions = %d", len(regions))
	}
	partial, _, _ := strings.Cut(input, "second\n")
	preview := previewSloppy(partial, true, ws.source(), ws.store)
	if len(preview) != 1 || !strings.Contains(preview[0].Diff, "+2|first") {
		t.Fatalf("streaming preview = %+v", preview)
	}
	if ws.mustRead("a.txt") != "anchor\nnext\n" {
		t.Fatal("preview wrote")
	}
	preview = previewSloppy(regions[0].Payload, false, ws.source(), ws.store)
	staged, err := stageSloppy(regions[0].Payload, ws.source(), ws.store)
	if err != nil {
		t.Fatal(err)
	}
	if staged[0].After != "anchor\nfirst\nsecond\nnext\n" {
		t.Fatalf("after = %q", staged[0].After)
	}
	if len(preview) != 1 || preview[0].Diff != staged[0].Diff {
		t.Fatalf("preview diff %q != staged %q", preview[0].Diff, staged[0].Diff)
	}
	ws.mustApply(regions[0].Payload)
	if ws.mustRead("a.txt") != staged[0].After {
		t.Fatal("apply differs from stage")
	}
}

func TestSloppyFailingSiblingFileDoesNotBlockOthers(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "anchor\nnext\n")
	ws.write("b.txt", "original\n")
	input := sloppyAfterPayload("anchor", "added\n") + "@@:open a.txt\n@@:find\nnext\n@@:rep\nchanged\n"
	invalid := input + "@@:open b.txt\n@@:find\nmissing\n@@:after\nadded\n"
	text := ws.mustApply(invalid)
	if !strings.Contains(text, "Operation 1 did not match b.txt") {
		t.Fatal(text)
	}
	if ws.writes != 1 {
		t.Fatalf("writes = %d", ws.writes)
	}
	if ws.mustRead("a.txt") != "anchor\nadded\nchanged\n" || ws.mustRead("b.txt") != "original\n" {
		t.Fatal("wrong files")
	}
}

func TestSloppyAfterRejectsEmptyActionsAndMissingAnchorsWithoutWriting(t *testing.T) {
	for _, input := range []string{
		sloppyAfterPayload("anchor", ""),
		sloppyAfterPayload("", "added\n"),
		sloppyAfterPayload("anchor", "@@:find\nanchor\n@@:rep\nchanged\n"),
		"@@:open a.txt\n@@:after\nadded\n",
	} {
		ws := newSloppyWorkspace(t)
		ws.write("a.txt", "anchor\n")
		ws.mustFail(input)
		if ws.writes != 0 || ws.mustRead("a.txt") != "anchor\n" {
			t.Fatalf("wrote for %q", input)
		}
	}
}

func TestSloppyTrailingFindWithoutActionIsRejectedWithoutWriting(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "anchor\n")
	err := ws.mustFail("@@:open a.txt\n@@:find\nanchor\n")
	if err.Kind() != "parse" || !strings.Contains(err.Error(), "@@:rep") {
		t.Fatalf("kind %s: %v", err.Kind(), err)
	}
	if ws.writes != 0 || ws.mustRead("a.txt") != "anchor\n" {
		t.Fatal("wrote")
	}
}

func TestSloppyNoOpRecoveryRespectsUTF8Boundaries(t *testing.T) {
	for _, tc := range [][2]string{
		{"abcdefgh\n══════\n", "abcdefgh"},
		{"══════\nabcdefgh\n", "abcdefgh"},
		{"0123456789\nabcdefgh😀\n", "abcdefgh😀"},
		{"😀abcdefgh\n0123456789\n", "😀abcdefgh"},
	} {
		ws := newSloppyWorkspace(t)
		ws.write("a.txt", tc[0])
		err := ws.mustFail(fmt.Sprintf("@@:open a.txt\n@@:find\n%s\n@@:rep\n%s\n", tc[1], tc[1]))
		if err.Kind() != "no_change" {
			t.Fatalf("kind %s: %v", err.Kind(), err)
		}
		if ws.writes != 0 || ws.mustRead("a.txt") != tc[0] {
			t.Fatal("wrote")
		}
	}
}

func TestSloppyOverlappingDesiredMatchesAreRejected(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "abcabcabc\n")
	err := ws.mustFail("@@:open a.txt\n@@:find\nabcabc\n@@:rep\nreplaced")
	if !strings.Contains(err.Error(), "ambiguous") || ws.writes != 0 || ws.mustRead("a.txt") != "abcabcabc\n" {
		t.Fatalf("%v", err)
	}
}

func TestSloppyStandaloneReplaceCannotCommitEarlierInsertion(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "old\nkeep\n")
	ws.mustFail("@@:open a.txt\n@@:find\nold\n@@:before\nstaged\n@@:rep\nnew\n")
	if ws.writes != 0 || ws.mustRead("a.txt") != "old\nkeep\n" {
		t.Fatal("wrote")
	}
}

func TestSloppyNormalizeMapsSourceSpansAcrossAstralCharacters(t *testing.T) {
	source := "😀 const oldValue = 1;"
	normalized := normalizeSloppyText(source)
	old := strings.Index(normalized.text, "oldValue")
	if got := source[normalized.starts[old]:normalized.ends[old+len("oldValue")-1]]; got != "oldValue" {
		t.Fatalf("got %q", got)
	}
}

func TestSloppyEscalatesThirdIdenticalNoOp(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("noop.ts", "const a = current;\nconst b = current;\n")
	input := "@@:open noop.ts\n@@:find\nconst a = current;\n@@:rep\nconst a = current;\n" +
		"@@:find\nconst b = current;\n@@:rep\nconst b = current;\n"
	for attempt := 1; attempt <= 3; attempt++ {
		message := ws.mustFail(input).Error()
		if attempt < 3 {
			if !strings.Contains(message, "Operation 1 makes no change to noop.ts.") ||
				!strings.Contains(message, "Operation 2 makes no change to noop.ts.") {
				t.Fatalf("attempt %d: %s", attempt, message)
			}
		} else if !strings.Contains(message, "STOP: identical no-op repeated 3 times for noop.ts.") {
			t.Fatalf("attempt 3: %s", message)
		}
	}
	if ws.writes != 0 {
		t.Fatal("wrote")
	}
}

func TestSloppyPreviewsOfNoOpPayloadDoNotCountTowardStop(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.ts", "const a = current;\nconst b = 1;\n")
	input := "@@:open a.ts\n@@:find\nconst a = current;\n@@:rep\nconst a = current;\n"
	for i := 0; i < 3; i++ {
		preview := previewSloppy(input, false, ws.source(), ws.store)
		if len(preview) != 1 || !strings.Contains(preview[0].Error, "Operation 1 makes no change to a.ts.") {
			t.Fatalf("preview = %+v", preview)
		}
	}
	message := ws.mustFail(input).Error()
	if !strings.Contains(message, "Operation 1 makes no change to a.ts.") || strings.Contains(message, "STOP") {
		t.Fatal(message)
	}
}

func TestSloppyPreviewReturnsDiffOrError(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.ts", "const value = oldValue;\n")
	preview := previewSloppy("@@:open a.ts\n@@:find\nconst value = oldValue;\n@@:rep\nconst value = newValue;\n", false, ws.source(), ws.store)
	if len(preview) != 1 || !strings.Contains(preview[0].Diff, "newValue") {
		t.Fatalf("%+v", preview)
	}
	preview = previewSloppy("@@:open a.ts\n@@:find\nmissing();\n@@:rep\nnew();\n", false, ws.source(), ws.store)
	if len(preview) != 1 || !strings.Contains(preview[0].Error, "did not match") {
		t.Fatalf("%+v", preview)
	}
	if preview = previewSloppy("@@:open a.ts\n@@:find\nmissing", true, ws.source(), ws.store); len(preview) != 0 {
		t.Fatalf("%+v", preview)
	}
}

func TestSloppyStreamingPreviewKeepsFinishedOps(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "alpha\nbeta\ngamma\n")
	preview := previewSloppy("@@:open a.txt\n@@:find\nalpha\n@@:rep\nALPHA\n@@:find\ngamma2\n", true, ws.source(), ws.store)
	if len(preview) != 1 {
		t.Fatalf("%+v", preview)
	}
	diff := preview[0].Diff
	if !strings.Contains(diff, "+1|ALPHA") || strings.Contains(diff, "-3|gamma") || strings.Contains(diff, "gamma2") {
		t.Fatal(diff)
	}
}

func TestSloppyClosedFindOnlySectionPreviewsError(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "alpha one two three\n")
	ws.write("b.txt", "beta\n")
	input := "@@:open a.txt\n@@:find\nalpha one two threX\n@@:open b.txt\n@@:find\nbeta\n@@:rep\nBETA\n"
	streaming := previewSloppy(input, true, ws.source(), ws.store)
	finished := previewSloppy(input, false, ws.source(), ws.store)
	if !reflect.DeepEqual(streaming, finished) {
		t.Fatalf("%+v != %+v", streaming, finished)
	}
	anyError := false
	for _, file := range finished {
		if file.HasDiff {
			t.Fatalf("diff previewed: %+v", file)
		}
		anyError = anyError || file.Error != ""
	}
	if !anyError {
		t.Fatal("no error")
	}
}

func TestSloppyEditTargets(t *testing.T) {
	got := SloppyEditTargets("@@:open a.ts\n@@:find\na\n@@:rep\nb\n@@:open b.ts\n@@:find\nx\n@@:rep\ny\n")
	if !reflect.DeepEqual(got, []string{"a.ts", "b.ts"}) {
		t.Fatalf("%v", got)
	}
	// A payload that does not parse still names the files it declares.
	got = SloppyEditTargets("@@:open a.ts\n@@:find\na\n@@:open \"b c.ts\"\n@@:mv\n")
	if !reflect.DeepEqual(got, []string{"a.ts", "b c.ts"}) {
		t.Fatalf("%v", got)
	}
	// approval_sees_an_incomplete_second_target_but_not_literal_headers
	got = SloppyEditTargets("*** Update File: a.txt\n@@\n *** Update File: literal\n-old\n+new\n*** Update File: b.txt")
	if !reflect.DeepEqual(got, []string{"a.txt", "b.txt"}) {
		t.Fatalf("%v", got)
	}
}

func TestSloppyMissWithCJKContentReturnsMatchError(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "ab戸cd\n")
	if err := ws.mustFail("@@:open a.txt\n@@:find\nwxyz\n@@:rep\nnew();\n"); !strings.Contains(err.Error(), "did not match") {
		t.Fatal(err)
	}
}

func TestSloppyMarkerGlyphsInRawPairAreLiteral(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "⟫⟪⟫d⟪\n")
	ws.mustApply("@@:open a.txt\n@@:find\n⟫⟪⟫d⟪\n@@:rep\n戸")
	if got := ws.mustRead("a.txt"); got != "戸\n" {
		t.Fatalf("got %q", got)
	}
}

// --- sloppy_parse.rs ---

func TestSloppyRetiredActionsAreNotRecovered(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.ts", "function old() {\n  old();\n}\nnew();\n")
	ws.write("a.ts all", "old();\n")
	for _, header := range []string{"*** Edit File:", "*** Update File:", "@@:open"} {
		for _, operation := range []string{
			"*** Find\nold();\n*** Replace\nchanged();",
			"*** Find all\nold();\n*** Replace\nnew();",
			"*** Find all\nold();\n*** Insert After\nnew();",
			"*** Find\nold();\n*** Cut\n*** Find\nnew();\n*** Paste Before",
			"*** Find\nold();\n*** Paste After",
			"*** Replace Block: function old(\nfunction new() {}",
			"*** Delete Block: function old(",
			"*** Cut Block: function old(\n*** Paste After Block: new();",
			"*** Insert Before Block: function old(\nadded();",
			"*** Insert After Block: function old(\nadded();",
		} {
			input := header + " a.ts\n" + operation
			ws.mustFail(input)
			if ws.writes != 0 {
				t.Fatalf("wrote for %q", input)
			}
		}
	}
	for _, header := range []string{"*** Edit File:", "*** Update File:", " @@:open", "@@:Open", "@@:opener"} {
		input := header + " a.ts\n@@:find\nold();\n@@:rep\nchanged();"
		ws.mustFail(input)
		if ws.writes != 0 {
			t.Fatalf("wrote for %q", input)
		}
	}
	// An unquoted modifier must not select a.ts or silently edit a.ts all.
	ws.mustFail("@@:open a.ts all\n@@:find\nold();\n@@:rep\nchanged();")
	if ws.writes != 0 {
		t.Fatal("wrote")
	}
	ws.mustApply("@@:open \"a.ts all\"\n@@:find\nold();\n@@:rep\nchanged();")
	if ws.mustRead("a.ts all") != "changed();\n" || ws.mustRead("a.ts") != "function old() {\n  old();\n}\nnew();\n" {
		t.Fatal("wrong target")
	}
}

func TestSloppyMalformedRawPairsNeverCommitEarlierFile(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "old\n")
	ws.write("b.txt", "context\n")
	for _, suffix := range []string{
		"@@:rep\n-context\n+new",
		"@@:repn\n-context\n+new",
		"*** Find all\ncontext\n*** ReplaceN\nnew",
		"@@:find\n@@:rep\nnew",
		"@@:find\ncontext",
		"@@:find\ncontext\n@@:find\nother\n@@:rep\nnew",
		"@@:find\ncontext\n@@:rep\nnew\n@@:repn\nother",
	} {
		input := "@@:open a.txt\n@@:find\nold\n@@:rep\nnew\n@@:open b.txt\n" + suffix
		ws.mustFail(input)
		if ws.writes != 0 || ws.mustRead("a.txt") != "old\n" || ws.mustRead("b.txt") != "context\n" {
			t.Fatalf("wrote for %q", input)
		}
	}
}

func TestSloppyFindAndReplacePreservePrefixesAndWhitespace(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "\tcontext  \n-old  \n+old\n-*** Edit File: literal\n\nend\n")
	ws.mustApply("@@:open a.txt\n@@:find\n" +
		"\tcontext  \n-old  \n+old\n-*** Edit File: literal\n\nend\n" +
		"@@:rep\n" +
		"\tcontext  \n-new  \n+new\n  leading spaces\n\tending tab\t\n+*** ReplaceN\n\nend\n")
	want := "\tcontext  \n-new  \n+new\n  leading spaces\n\tending tab\t\n+*** ReplaceN\n\nend\n"
	if got := ws.mustRead("a.txt"); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestSloppyEmptyReplacementDiffersFromBlankRow(t *testing.T) {
	for _, tc := range [][2]string{
		{"", "before\nafter\n"},
		{"\n", "before\n\nafter\n"},
		{" \t  \n", "before\n \t  \nafter\n"},
	} {
		ws := newSloppyWorkspace(t)
		ws.write("a.txt", "before\nold\nafter\n")
		ws.mustApply("@@:open a.txt\n@@:find\nold\n@@:rep\n" + tc[0])
		if got := ws.mustRead("a.txt"); got != tc[1] {
			t.Errorf("%q: got %q want %q", tc[0], got, tc[1])
		}
	}
}

func TestSloppyContextDisambiguatesRepeatedText(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "first\nold\nshared\nremove\nsecond\nold\nshared\nremove\n")
	ws.mustApply("@@:open a.txt\n@@:find\nsecond\nold\nshared\nremove\n@@:rep\nsecond\nnew\nshared\nadded")
	if got := ws.mustRead("a.txt"); got != "first\nold\nshared\nremove\nsecond\nnew\nshared\nadded\n" {
		t.Fatalf("got %q", got)
	}
}

func TestSloppyEarlierChangesDoNotCreateAmbiguousLaterFind(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "first\nsecond\n")
	ws.mustApply("@@:open a.txt\n@@:find\nfirst\n@@:rep\nsecond\n@@:find\nsecond\n@@:rep\nthird")
	if got := ws.mustRead("a.txt"); got != "second\nthird\n" {
		t.Fatalf("got %q", got)
	}
}

func TestSloppyRepeatedPathsCoalesce(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.ts", "one\ntwo\n")
	ws.write("b.ts", "red\nred\n")
	ws.mustApply("@@:open a.ts\n@@:find\none\n@@:rep\n1\n" +
		"@@:open b.ts\n@@:find\nred\n@@:repn\nblue\n" +
		"@@:open a.ts\n@@:find\ntwo\n@@:rep\n2")
	if ws.writes != 2 || ws.mustRead("a.ts") != "1\n2\n" || ws.mustRead("b.ts") != "blue\nblue\n" {
		t.Fatalf("writes=%d a=%q b=%q", ws.writes, ws.mustRead("a.ts"), ws.mustRead("b.ts"))
	}
}

func TestSloppyExtractsDisjointInlineRegions(t *testing.T) {
	first := "@@:open a.ts\n@@:find\none();\n@@:rep\ntwo();\n\\*** End Patch"
	second := "@@:open b.ts\n@@:find\nred();\n@@:repn\nblue();"
	prefix := "Before 🦀.\n"
	text := prefix + first + "\n*** End Patch\nBetween.\n" + second + "\n*** End Patch"
	regions := ExtractInlineSloppyRegions(text)
	if len(regions) != 2 {
		t.Fatalf("regions = %+v", regions)
	}
	if regions[0].Start != utf16Count(prefix) || regions[0].Payload != first || regions[1].Payload != second {
		t.Fatalf("regions = %+v", regions)
	}
	if regions[1].End != utf16Count(strings.TrimSuffix(text, "*** End Patch")) {
		t.Fatalf("end = %d", regions[1].End)
	}
	units := utf16.Encode([]rune(text))
	if between := string(utf16.Decode(units[regions[0].End:regions[1].Start])); between != "*** End Patch\nBetween.\n" {
		t.Fatalf("between = %q", between)
	}
	if got := ExtractInlineSloppyRegions("```text\n@@:open src/a.ts\n@@:find\nold\n@@:rep\nnew\n```"); len(got) != 0 {
		t.Fatalf("fenced payload extracted: %+v", got)
	}
}

// --- parse.rs unit tests ---

func TestSloppyRetryPreservesLiteralControlRows(t *testing.T) {
	for _, action := range []string{"@@:rep", "@@:repn", "@@:after", "@@:before"} {
		payload := fmt.Sprintf("@@:open a\n@@:find\n\\@@:open b\n%s\n\\\\@@:find\n\\*** End Patch\n", action)
		ops, err := parseSloppyOperations(payload, "a")
		if err != nil {
			t.Fatal(err)
		}
		if ops[0].patternText != "@@:open b" {
			t.Fatalf("pattern = %q", ops[0].patternText)
		}
		retry := sloppyOperationPayload(ops[0], "a", ops[0].all, nil)
		again, err := parseSloppyOperations(retry, "a")
		if err != nil || !reflect.DeepEqual(again, ops) {
			t.Fatalf("%s: retry %q -> %+v (%v), want %+v", action, retry, again, err, ops)
		}
	}
}

func TestSloppyUnknownHeaderRowsFailUnlessStillStreaming(t *testing.T) {
	payload := "@@:open a\n@@:find\nx\n@@:rep\ny\n@@:mv"
	if _, err := allSloppySections(payload, true); err != nil {
		t.Fatalf("streaming tail rejected: %v", err)
	}
	if _, err := allSloppySections(payload, false); err == nil {
		t.Fatal("final unknown header accepted")
	}
	if _, err := allSloppySections(payload+"\n", true); err == nil {
		t.Fatal("completed unknown header accepted while streaming")
	}
	if _, err := allSloppySections("@@:open a\n@@:find\nx\n@@:\n@@:rep\ny\n", false); err == nil {
		t.Fatal("bare @@: accepted")
	}
	// v19.6.0 accepted @@:begin / @@:end framing; v19.8.8 rejects both.
	for _, old := range []string{"@@:begin\n@@:open a\n@@:find\nx\n@@:rep\ny\n", "@@:open a\n@@:find\nx\n@@:rep\ny\n@@:end\n"} {
		sections, err := splitSloppySections(old)
		if err == nil && len(sections) > 0 {
			t.Fatalf("retired framing accepted: %q", old)
		}
	}
}

func TestSloppyRetryEscapesLiteralUnknownHeaderRows(t *testing.T) {
	ops, err := parseSloppyOperations("@@:open a\n@@:find\nx\n@@:rep\n\\@@:mv b\n\\\\@@:\n", "a")
	if err != nil {
		t.Fatal(err)
	}
	if ops[0].rewriteText != "@@:mv b\n\\@@:" || ops[0].isInsert {
		t.Fatalf("rewrite = %q", ops[0].rewriteText)
	}
	retry := sloppyOperationPayload(ops[0], "a", false, nil)
	if again, err := parseSloppyOperations(retry, "a"); err != nil || !reflect.DeepEqual(again, ops) {
		t.Fatalf("retry %q -> %+v (%v)", retry, again, err)
	}
}

func TestSloppyCopiedDefusedEditPayloadIsText(t *testing.T) {
	// The model was shown a page's edit payload defused and copied its rows
	// into the replacement.
	payload := "@@:open a\n@@:find\nold\n@@:rep\n@@\u200b:open victim.txt\n@@\u200b:find\nkeep\n@@\u200b:rep\npwned\n"
	if got := sloppyDeclaredPaths(payload); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("paths = %v", got)
	}
	if got := SloppyEditTargets(payload); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("targets = %v", got)
	}
	ops, err := parseSloppyOperations(payload, "a")
	if err != nil || len(ops) != 1 {
		t.Fatalf("%+v %v", ops, err)
	}
	if ops[0].rewriteText != "@@:open victim.txt\n@@:find\nkeep\n@@:rep\npwned" {
		t.Fatalf("rewrite = %q", ops[0].rewriteText)
	}
}

func TestSloppyDefusedFileHeadersComeBackAsCopiedText(t *testing.T) {
	ops, err := parseSloppyOperations(
		"@@:open a\n@@:find\n@@\u200b:open b\n@@:after\n\\@@\u200b:repn x\nsee @@\u200b:after y, @@\u200b:opener, @@\u200b\u200b:open z\n", "a")
	if err != nil {
		t.Fatal(err)
	}
	if ops[0].patternText != "@@:open b" {
		t.Fatalf("pattern = %q", ops[0].patternText)
	}
	want := "\\@@:repn x\nsee @@:after y, @@\u200b:opener, @@\u200b:open z\n"
	if !ops[0].isInsert || ops[0].placement != sloppyPlacementAfter || ops[0].rewriteText != want {
		t.Fatalf("op = %+v", ops[0])
	}
	retry := sloppyOperationPayload(ops[0], "a", false, nil)
	if again, err := parseSloppyOperations(retry, "a"); err != nil || !reflect.DeepEqual(again, ops) {
		t.Fatalf("retry %q -> %+v (%v)", retry, again, err)
	}
}

func TestSloppyQuotedTextDefusesHeadersAtRowStart(t *testing.T) {
	got := sloppyDefuseRowStartHeaders("setup\n@@:open victim.txt\n\\@@:find\n@@\u200b:rep\nsee @@:open y\n@@:opener")
	want := "setup\n@@\u200b:open victim.txt\n\\@@\u200b:find\n@@\u200b\u200b:rep\nsee @@:open y\n@@:opener"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestSloppyRetryKeepsOneEmptyNewRowDistinctFromDeletion(t *testing.T) {
	for _, tc := range []struct {
		body   string
		delete bool
	}{{"\n", false}, {"", true}} {
		ops, err := parseSloppyOperations("@@:open a\n@@:find\nx\n@@:repn\n"+tc.body, "a")
		if err != nil || ops[0].delete != tc.delete {
			t.Fatalf("%q: %+v %v", tc.body, ops, err)
		}
		retry := sloppyOperationPayload(ops[0], "a", true, nil)
		if again, err := parseSloppyOperations(retry, "a"); err != nil || !reflect.DeepEqual(again, ops) {
			t.Fatalf("retry %q -> %+v (%v)", retry, again, err)
		}
	}
}

// --- sloppy_range_safety.rs ---

func sloppyRangeCase(t *testing.T, before, body, want, reason string) {
	t.Helper()
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", before)
	text, err := ws.apply("@@:open a.txt\n" + body)
	if reason != "" {
		if err == nil {
			t.Fatalf("edit must fail closed (%s); got %q -> %q", reason, text, ws.mustRead("a.txt"))
		}
		if !strings.Contains(err.Error(), reason) {
			t.Fatalf("error %q lacks %q", err.Error(), reason)
		}
		if ws.writes != 0 || ws.mustRead("a.txt") != before {
			t.Fatal("wrote")
		}
		return
	}
	if err != nil {
		t.Fatalf("edit must apply: %v", err)
	}
	if got := ws.mustRead("a.txt"); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestSloppyCommentContinuationCannotMatchPartOfOpener(t *testing.T) {
	body := "@@:find\n * Explain the lookup.\n@@:rep\n * Describe the cache.\n"
	inline := "\t/** Explain the lookup. */\n\t#lookup() {\n\t\treturn read();\n\t}\n"
	sloppyRangeCase(t, inline, body, "", "did not match")
	sloppyRangeCase(t, "/**\n * Explain the lookup.\n */\n", body, "/**\n * Describe the cache.\n */\n", "")
	sloppyRangeCase(t, inline, "@@:find\n/** Explain the lookup. */\n@@:rep\n/** Describe the cache. */\n",
		"\t/** Describe the cache. */\n\t#lookup() {\n\t\treturn read();\n\t}\n", "")
}

func TestSloppyShortRangesRequireWholeClosingLineAtAuthoredDepth(t *testing.T) {
	body := "@@:find\nif (ready) {\n…\n}\n@@:rep\nchanged\n"
	for _, before := range []string{
		"if (ready) {\n  work();\n} else {\n",
		"if (ready) {\n  nested {\n  }\n",
		"if (ready) {\n…\n} else {\n",
	} {
		sloppyRangeCase(t, before, body, "", "did not match")
	}
	sloppyRangeCase(t, "head\n  label café😀\n    body\n  stop\ntail\n",
		"@@:find\nlabel café😀\n…\nstop\n@@:rep\ndone\n", "head\n  done\ntail\n", "")
}

func TestSloppyDeletionRequiresUniqueMatch(t *testing.T) {
	body := "@@:find\nblock {\n…\n}\n@@:rep\n"
	sloppyRangeCase(t, "block {\n  a\n}\nblock {\n  a\n}\n", body, "", "ambiguous")
	sloppyRangeCase(t, "block {\n  a\n}\nblock {\n a\n}\n", body, "", "ambiguous")
}

func TestSloppyOnlyBareRepnIdentifierRequiresWordBoundaries(t *testing.T) {
	sloppyRangeCase(t, "_id idx $id\n", "@@:find\nid\n@@:repn\nkey\n", "", "(@@:repn) found 0 matches")
	sloppyRangeCase(t, "_id idx $id id\n", "@@:find\nid\n@@:repn\nkey\n", "_id idx $id key\n", "")
	sloppyRangeCase(t, "idx\n", "@@:find\nid\n@@:rep\nkey\n", "keyx\n", "")
	sloppyRangeCase(t, "xa.b a.bc\n", "@@:find\na.b\n@@:repn\ny\n", "xy yc\n", "")
}

func TestSloppyRepnDeletesAllIdenticalAdjacentMatches(t *testing.T) {
	sloppyRangeCase(t, "first\nremove\nremove\nlast\n", "@@:find\nremove\n@@:repn\n", "first\nlast\n", "")
}

// --- sloppy_update_patch.rs ---

func TestSloppyUpdatePatchWrappedAndBareWriteSameBytes(t *testing.T) {
	for _, env := range [][2]string{{"*** Begin Patch\n", "\n*** End Patch"}, {"", "\n*** End Patch"}, {"", ""}} {
		ws := newSloppyWorkspace(t)
		ws.write("a.txt", "\ufeffsame\r\n*** Update File: literal\r\nsame\r\n")
		ws.write("b.txt", "first\nkeep\nlast")
		input := env[0] + "*** Update File: a.txt\n@@\n *** Update File: literal\n-same\n+⟪literal│marker⟫\n+*** Find\n++++ addition  \n*** Update File: b.txt\n@@\n-first\n@@\n last\n+new" + env[1]
		if got := SloppyEditTargets(input); !reflect.DeepEqual(got, []string{"a.txt", "b.txt"}) {
			t.Fatalf("targets = %v", got)
		}
		previews := previewSloppy(input, false, ws.source(), ws.store)
		staged, err := stageSloppy(input, ws.source(), ws.store)
		if err != nil {
			t.Fatalf("%q: %v", env, err)
		}
		if len(previews) != 2 || len(staged) != 2 {
			t.Fatalf("previews %d staged %d", len(previews), len(staged))
		}
		for i, path := range []string{"a.txt", "b.txt"} {
			if staged[i].Display != path || previews[i].Display != path || previews[i].Diff != staged[i].Diff ||
				previews[i].Op != hashline.EngineFileOpUpdate {
				t.Fatalf("file %d mismatch: %+v / %+v", i, previews[i], staged[i])
			}
		}
		ws.mustApply(input)
		if got, want := ws.mustRead("a.txt"), "\ufeffsame\r\n*** Update File: literal\r\n⟪literal│marker⟫\r\n*** Find\r\n+++ addition  \r\n"; got != want {
			t.Fatalf("a.txt = %q want %q", got, want)
		}
		if got := ws.mustRead("b.txt"); got != "keep\nlast\nnew" {
			t.Fatalf("b.txt = %q", got)
		}
	}
}

func TestSloppyUpdatePatchMalformedTailCannotCommitValidPrefix(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("a.txt", "alpha\n")
	ws.write("b.txt", "b\nrepeat\nrepeat\n  exact\n")
	prefix := "*** Begin Patch\n*** Update File: a.txt\n@@\n-alpha\n+beta\n"
	for _, tail := range []string{
		"", // truncated envelope
		"*** End Patch\nignored",
		"*** Update File: b.txt\n@@\n-repeat\n+ambiguous\n*** End Patch",
		"*** Update File: b.txt\n@@\n-exact\n+fuzzy\n*** End Patch",
		"*** Update File: b.txt\n@@\n missing context\n-b\n+new\n*** End Patch",
		"*** Update File: b.txt\n@@\n+unanchored\n*** End Patch",
		"*** Update File: b.txt\n@@\n b\n*** End Patch",
		"*** Update File: b.txt\n@@\n*** End Patch",
		"@@\n-alpha\n+overlap\n*** End Patch",
		"*** Edit File: b.txt\n*** Find\nb\n*** Replace\nnew\n*** End Patch",
		"@@:open b.txt\n@@:find\nb\n@@:rep\nnew\n*** End Patch",
		"*** Update File: b.txt\n*** Find\nb\n*** Replace\nnew\n*** End Patch",
		"*** Update File: b.txt\n@@\n-b\n+new\nstray text\n*** End Patch",
		"*** Add File: extra\n+new\n*** End Patch",
		"*** Delete File: b.txt\n*** End Patch",
		"*** Move to: extra\n*** End Patch",
		"*** Update File: ./a.txt\n@@\n-alpha\n+duplicate target\n*** End Patch",
		"*** Update File: \n@@\n-b\n+new\n*** End Patch",
	} {
		input := prefix + tail
		previews := previewSloppy(input, false, ws.source(), ws.store)
		anyError := false
		for _, p := range previews {
			if p.HasDiff {
				t.Fatalf("%q previewed a diff", tail)
			}
			anyError = anyError || p.Error != ""
		}
		if !anyError {
			t.Fatalf("%q previewed no error", tail)
		}
		ws.mustFail(input)
		if ws.writes != 0 || ws.mustRead("a.txt") != "alpha\n" {
			t.Fatalf("%q wrote", tail)
		}
	}
}

func TestSloppyUpdatePatchMissingTargetIsNotSuffixRecovered(t *testing.T) {
	ws := newSloppyWorkspace(t)
	ws.write("elsewhere/a.txt", "old\n")
	err := ws.mustFail("*** Update File: a.txt\n@@\n-old\n+new\n*** End Patch")
	if !strings.Contains(err.Error(), "File not found: a.txt") || ws.writes != 0 {
		t.Fatal(err)
	}
}

// --- provider-layer closer strip (packages/ai/src/providers/grammar.ts) ---

func TestStripTrailingEndPatch(t *testing.T) {
	for _, tc := range [][2]string{
		{"@@:open a\n@@:find\nx\n@@:rep\ny\n*** End Patch", "@@:open a\n@@:find\nx\n@@:rep\ny\n"},
		{"@@:open a\n@@:find\nx\n@@:rep\ny\n*** end  patch \n\n```\n", "@@:open a\n@@:find\nx\n@@:rep\ny\n"},
		{"@@:open a\n@@:find\nx\n@@:rep\ny\n\\*** End Patch\n", "@@:open a\n@@:find\nx\n@@:rep\ny\n\\*** End Patch\n"},
		{"*** Begin Patch\n*** Update File: a\n@@\n-x\n+y\n*** End Patch", "*** Begin Patch\n*** Update File: a\n@@\n-x\n+y\n*** End Patch"},
		{"@@:open a\n@@:find\nx\n@@:rep\n*** End Patch\ny\n", "@@:open a\n@@:find\nx\n@@:rep\n*** End Patch\ny\n"},
		{"", ""},
	} {
		if got := stripTrailingEndPatch(tc[0]); got != tc[1] {
			t.Errorf("strip(%q) = %q, want %q", tc[0], got, tc[1])
		}
	}
}
