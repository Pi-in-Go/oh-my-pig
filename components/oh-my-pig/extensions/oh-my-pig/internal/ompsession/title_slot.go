package ompsession

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// TitleSlotSize is the exact byte width of omp's line-1 fixed-width title slot (including '\n').
// upstream: packages/coding-agent/src/session/session-title-slot.ts (`Die = 256`)
const TitleSlotSize = 256

// TitleSource is "auto" or "user".
type TitleSource string

const (
	TitleSourceAuto TitleSource = "auto"
	TitleSourceUser TitleSource = "user"
)

// TitleSlotRecord is omp's line-1 fixed-width `type:"title"` JSONL record.
// upstream: packages/coding-agent/src/session/session-title-slot.ts:6-22
type TitleSlotRecord struct {
	Type      string      `json:"type"`
	V         int         `json:"v"`
	Title     string      `json:"title"`
	Source    TitleSource `json:"source,omitempty"`
	UpdatedAt string      `json:"updatedAt"`
	Pad       string      `json:"pad"`
}

func serializeSlot(title string, source TitleSource, updatedAt, pad string) ([]byte, error) {
	rec := TitleSlotRecord{
		Type:      "title",
		V:         1,
		Title:     title,
		Source:    source,
		UpdatedAt: updatedAt,
		Pad:       pad,
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// FormatTitleSlot formats a TitleSlotRecord padded with spaces to exact TitleSlotSize (256) bytes,
// binary-searching rune truncation of title if needed.
// upstream: packages/coding-agent/src/session/session-title-slot.ts:24-40,90-101 (`S`, `j7`)
func FormatTitleSlot(title string, source TitleSource, updatedAt string) ([]byte, error) {
	if updatedAt == "" {
		updatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if source != "" && source != TitleSourceAuto && source != TitleSourceUser {
		return nil, fmt.Errorf("invalid title source %q", source)
	}
	runes := []rune(title)
	lo, hi := 0, len(runes)
	best := ""
	for lo <= hi {
		mid := (lo + hi) >> 1
		cand := string(runes[:mid])
		b, err := serializeSlot(cand, source, updatedAt, "")
		if err != nil {
			return nil, err
		}
		if len(b) <= TitleSlotSize {
			best = cand
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	base, err := serializeSlot(best, source, updatedAt, "")
	if err != nil {
		return nil, err
	}
	padLen := TitleSlotSize - len(base)
	if padLen < 0 {
		return nil, errors.New("Session title slot metadata exceeds fixed slot size")
	}
	out, err := serializeSlot(best, source, updatedAt, strings.Repeat(" ", padLen))
	if err != nil {
		return nil, err
	}
	if len(out) != TitleSlotSize {
		return nil, fmt.Errorf("Session title slot serialization produced %d bytes, want %d", len(out), TitleSlotSize)
	}
	return out, nil
}

// ParseTitleSlot parses a line-1 title slot JSON object.
// upstream: packages/coding-agent/src/session/session-title-slot.ts:44-80 (`g`, `aie`, `kxe`)
func ParseTitleSlot(line string) (*TitleSlotRecord, bool) {
	if nl := strings.IndexByte(line, '\n'); nl >= 0 {
		line = line[:nl]
	}
	var rec TitleSlotRecord
	if err := json.Unmarshal([]byte(line), &rec); err != nil {
		return nil, false
	}
	if rec.Type != "title" || rec.V != 1 || rec.UpdatedAt == "" {
		return nil, false
	}
	if rec.Source != "" && rec.Source != TitleSourceAuto && rec.Source != TitleSourceUser {
		return nil, false
	}
	return &rec, true
}

// OverwriteTitleSlotInPlace overwrites the first 256 bytes of sessionPath if it already
// starts with a valid fixed-width title slot; otherwise returns false without modifying the file.
// upstream: packages/coding-agent/src/session/session-manager.ts:2585
func OverwriteTitleSlotInPlace(sessionPath, title string, source TitleSource, updatedAt string) (bool, error) {
	f, err := os.OpenFile(sessionPath, os.O_RDWR, 0)
	if err != nil {
		return false, err
	}
	defer f.Close()

	var head [TitleSlotSize]byte
	n, err := f.ReadAt(head[:], 0)
	if err != nil || n < TitleSlotSize {
		return false, nil
	}
	if head[TitleSlotSize-1] != '\n' || bytes.IndexByte(head[:TitleSlotSize-1], '\n') >= 0 {
		return false, nil
	}
	if _, ok := ParseTitleSlot(string(head[:TitleSlotSize-1])); !ok {
		return false, nil
	}
	slot, err := FormatTitleSlot(title, source, updatedAt)
	if err != nil {
		return false, err
	}
	if _, err := f.WriteAt(slot, 0); err != nil {
		return false, err
	}
	return true, nil
}

// TitleDriftThreshold is omp's judge noul threshold below which an auto title is regenerated.
// upstream: packages/coding-agent/src/session/title-drift-classifier.ts:2 (`g = 0.5`)
const TitleDriftThreshold = 0.5

// ShouldRegenerateTitle reports whether titleSource allows auto-regeneration and
// the judge fit score dropped below TitleDriftThreshold (0.5).
// User-renamed titles (`titleSource == "user"`) are locked against auto-drift overwrites.
// upstream: packages/coding-agent/src/session/title-drift-classifier.ts:4-15, agent-session.ts:8243
func ShouldRegenerateTitle(source TitleSource, fitScore float64) bool {
	if source == TitleSourceUser {
		return false
	}
	return fitScore < TitleDriftThreshold
}
