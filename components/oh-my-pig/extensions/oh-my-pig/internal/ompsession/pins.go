package ompsession

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

const sessionPinsFileName = "session-pins.json"

var pinsMu sync.Mutex

// LoadPins reads the set of pinned session IDs from `<agentDir>/session-pins.json`.
// upstream: packages/coding-agent/src/session/session-pins.ts:9-21 (`fT`)
func LoadPins(agentDir string) map[string]bool {
	out := make(map[string]bool)
	b, err := os.ReadFile(filepath.Join(agentDir, sessionPinsFileName))
	if err != nil {
		return out
	}
	var raw []any
	if err := json.Unmarshal(b, &raw); err != nil {
		return out
	}
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out[s] = true
		}
	}
	return out
}

func mutatePins(agentDir, sessionID string, decide func(currentlyPinned bool) bool) (wasPinned bool, err error) {
	pinsMu.Lock()
	defer pinsMu.Unlock()
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		return false, err
	}
	pins := LoadPins(agentDir)
	wasPinned = pins[sessionID]
	if decide(wasPinned) {
		pins[sessionID] = true
	} else {
		delete(pins, sessionID)
	}
	list := make([]string, 0, len(pins))
	for id := range pins {
		list = append(list, id)
	}
	data, err := json.MarshalIndent(list, "", "\t")
	if err != nil {
		return wasPinned, err
	}
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	target := filepath.Join(agentDir, sessionPinsFileName)
	tmp := fmt.Sprintf("%s.%d.%s.tmp", target, os.Getpid(), hex.EncodeToString(rnd[:]))
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return wasPinned, err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return wasPinned, err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return wasPinned, err
	}
	return wasPinned, nil
}

// TogglePin flips the pin state of sessionID and returns the new pinned state.
// upstream: packages/coding-agent/src/session/session-pins.ts:43-45 (`_Lt`)
func TogglePin(agentDir, sessionID string) (bool, error) {
	was, err := mutatePins(agentDir, sessionID, func(cur bool) bool { return !cur })
	return !was, err
}

// SetPin explicitly pins or unpins sessionID.
// upstream: packages/coding-agent/src/session/session-pins.ts:46-48 (`ELt`)
func SetPin(agentDir, sessionID string, pinned bool) error {
	_, err := mutatePins(agentDir, sessionID, func(bool) bool { return pinned })
	return err
}

// RemovePin removes sessionID from the pins store and returns whether it had been pinned.
// upstream: packages/coding-agent/src/session/session-pins.ts:49-51 (`RLt`)
func RemovePin(agentDir, sessionID string) (bool, error) {
	return mutatePins(agentDir, sessionID, func(bool) bool { return false })
}

// SortPinnedFirst stably partitions items so pinned IDs appear first.
// upstream: packages/coding-agent/src/session/session-pins.ts:52-60 (`HJe`)
func SortPinnedFirst[T any](items []T, idFn func(T) string, pins map[string]bool) []T {
	if len(pins) == 0 || len(items) == 0 {
		return items
	}
	var pinned, rest []T
	for _, it := range items {
		if pins[idFn(it)] {
			pinned = append(pinned, it)
		} else {
			rest = append(rest, it)
		}
	}
	if len(pinned) == 0 {
		return items
	}
	return append(pinned, rest...)
}
