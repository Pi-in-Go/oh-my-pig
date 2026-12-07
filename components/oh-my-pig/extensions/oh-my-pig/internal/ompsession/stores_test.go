package ompsession

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPinsStoreAndSort(t *testing.T) {
	dir := t.TempDir()
	pinned, err := TogglePin(dir, "s2")
	if err != nil || !pinned {
		t.Fatalf("TogglePin(s2) = (%v, %v), want (true, nil)", pinned, err)
	}
	if err := SetPin(dir, "s4", true); err != nil {
		t.Fatalf("SetPin(s4): %v", err)
	}
	pins := LoadPins(dir)
	if !pins["s2"] || !pins["s4"] || len(pins) != 2 {
		t.Fatalf("unexpected pins: %+v", pins)
	}
	items := []string{"s1", "s2", "s3", "s4"}
	sorted := SortPinnedFirst(items, func(s string) string { return s }, pins)
	if strings.Join(sorted, ",") != "s2,s4,s1,s3" {
		t.Fatalf("SortPinnedFirst = %v, want [s2 s4 s1 s3]", sorted)
	}
	was, err := RemovePin(dir, "s2")
	if err != nil || !was {
		t.Fatalf("RemovePin(s2) = (%v, %v), want (true, nil)", was, err)
	}
	if LoadPins(dir)["s2"] {
		t.Fatal("s2 still pinned after RemovePin")
	}
}

func TestTitleSlotFixedWidthAndInPlaceOverwrite(t *testing.T) {
	longTitle := strings.Repeat("こんにちは世界", 40)
	slot, err := FormatTitleSlot(longTitle, TitleSourceAuto, "2026-12-06T00:00:00Z")
	if err != nil {
		t.Fatalf("FormatTitleSlot: %v", err)
	}
	if len(slot) != TitleSlotSize {
		t.Fatalf("slot byte len = %d, want %d", len(slot), TitleSlotSize)
	}
	rec, ok := ParseTitleSlot(string(slot))
	if !ok || rec.Source != TitleSourceAuto || rec.V != 1 {
		t.Fatalf("ParseTitleSlot failed: %+v, ok=%v", rec, ok)
	}

	p := filepath.Join(t.TempDir(), "sess.jsonl")
	body := `{"type":"session","id":"abc"}` + "\n"
	if err := os.WriteFile(p, append(slot, []byte(body)...), 0o600); err != nil {
		t.Fatal(err)
	}
	ok, err = OverwriteTitleSlotInPlace(p, "User Renamed Title", TitleSourceUser, "2026-12-06T01:00:00Z")
	if err != nil || !ok {
		t.Fatalf("OverwriteTitleSlotInPlace = (%v, %v)", ok, err)
	}
	after, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(after), body) {
		t.Fatalf("in-place overwrite corrupted trailing JSONL body: %q", string(after))
	}
	rec2, ok := ParseTitleSlot(string(after[:TitleSlotSize]))
	if !ok || rec2.Title != "User Renamed Title" || rec2.Source != TitleSourceUser {
		t.Fatalf("re-parsed slot mismatch: %+v", rec2)
	}
	if ShouldRegenerateTitle(TitleSourceUser, 0.1) {
		t.Fatal("user-renamed title must be locked against auto-drift")
	}
	if !ShouldRegenerateTitle(TitleSourceAuto, 0.3) || ShouldRegenerateTitle(TitleSourceAuto, 0.7) {
		t.Fatal("auto title drift threshold mismatch")
	}
}

func TestDraftOwnershipLeaseAndHistoryStore(t *testing.T) {
	dir := t.TempDir()
	sessPath := filepath.Join(dir, "s1.jsonl")

	// Draft persistence
	if err := SaveDraft(sessPath, "unfinished prompt"); err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}
	if text, ok := ConsumeDraft(sessPath); !ok || text != "unfinished prompt" {
		t.Fatalf("ConsumeDraft = (%q, %v)", text, ok)
	}
	if _, ok := ConsumeDraft(sessPath); ok {
		t.Fatal("second ConsumeDraft should return false")
	}

	// Ownership lease
	ownersDir := filepath.Join(dir, "owners")
	lease, err := AcquireOwnershipLease(ownersDir, "sess-123")
	if err != nil {
		t.Fatalf("AcquireOwnershipLease: %v", err)
	}
	if held, _ := IsSessionOwnedElsewhere(ownersDir, "sess-123"); held {
		t.Fatal("same-process lease must not report owned elsewhere")
	}
	lease.Release()

	// History store deduplication, use_count, search, and session purge
	hs, err := OpenHistoryStore(dir)
	if err != nil {
		t.Fatalf("OpenHistoryStore: %v", err)
	}
	_ = hs.Add("fix auth bug\r\n", "/repo/a", "sess-1")
	_ = hs.Add("fix auth bug  ", "/repo/a", "sess-1")
	_ = hs.Add("add unit tests", "/repo/b", "sess-2")

	res := hs.Search(HistoryQuery{Query: "auth", Cwd: "/repo/a"})
	if len(res) != 1 || res[0].UseCount != 2 || res[0].Prompt != "fix auth bug" {
		t.Fatalf("unexpected history search result: %+v", res)
	}
	removed, err := hs.PurgeSession("sess-1")
	if err != nil || removed != 1 {
		t.Fatalf("PurgeSession = (%d, %v), want (1, nil)", removed, err)
	}
	if got := hs.Search(HistoryQuery{}); len(got) != 1 || got[0].SessionID != "sess-2" {
		t.Fatalf("unexpected remaining history after purge: %+v", got)
	}
}
