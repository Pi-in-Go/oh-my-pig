package ompsession

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ── Draft persistence (.draft.json) ───────────────────────────────────────────

// Draft represents a persisted composer draft beside a session file.
// upstream: packages/coding-agent/src/session/session-manager.ts:2456
type Draft struct {
	Text      string `json:"text"`
	UpdatedAt int64  `json:"updatedAt"`
}

// DraftPath returns the `.draft.json` sidecar path for sessionPath.
func DraftPath(sessionPath string) string {
	return sessionPath + ".draft.json"
}

// SaveDraft atomically writes a composer draft beside sessionPath (removing it if text is empty).
func SaveDraft(sessionPath, text string) error {
	p := DraftPath(sessionPath)
	if strings.TrimSpace(text) == "" {
		err := os.Remove(p)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	b, err := json.Marshal(Draft{Text: text, UpdatedAt: time.Now().UnixMilli()})
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// ConsumeDraft reads and removes the persisted draft for sessionPath.
func ConsumeDraft(sessionPath string) (string, bool) {
	p := DraftPath(sessionPath)
	b, err := os.ReadFile(p)
	if err != nil {
		return "", false
	}
	_ = os.Remove(p)
	var d Draft
	if err := json.Unmarshal(b, &d); err != nil || d.Text == "" {
		return "", false
	}
	return d.Text, true
}

// ── Cross-process session ownership leases ────────────────────────────────────

var safeOwnerIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func ownerLeasePath(ownersDir, sessionID string) string {
	name := sessionID
	if !safeOwnerIDRe.MatchString(name) {
		sum := sha256.Sum256([]byte(sessionID))
		name = "h-" + hex.EncodeToString(sum[:8])
	}
	return filepath.Join(ownersDir, name)
}

// OwnershipLease is an active cross-process lease on a session ID.
// upstream: packages/coding-agent/src/session/session-storage.ts:235-291
type OwnershipLease struct {
	path string
	pid  int
}

// AcquireOwnershipLease claims an ownership lease for sessionID under ownersDir (0700).
// Returns an error if another live process currently holds the lease.
func AcquireOwnershipLease(ownersDir, sessionID string) (*OwnershipLease, error) {
	if err := os.MkdirAll(ownersDir, 0o700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(ownersDir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || (info.Mode().Perm()&0o077) != 0 {
		return nil, fmt.Errorf("Session ownership lease directory %s is not a private directory owned by this user", ownersDir)
	}
	p := ownerLeasePath(ownersDir, sessionID)
	if held, ownerPID := IsSessionOwnedElsewhere(ownersDir, sessionID); held {
		return nil, fmt.Errorf("session %s is already owned by live process %d", sessionID, ownerPID)
	}
	pid := os.Getpid()
	content := fmt.Sprintf("%d:%d\n", pid, time.Now().UnixMilli())
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		return nil, err
	}
	return &OwnershipLease{path: p, pid: pid}, nil
}

// Release removes the ownership lease file if still owned by this process.
func (l *OwnershipLease) Release() {
	if l == nil || l.path == "" {
		return
	}
	if b, err := os.ReadFile(l.path); err == nil {
		if pid, ok := parseOwnerPID(string(b)); ok && pid == l.pid {
			_ = os.Remove(l.path)
		}
	}
}

// IsSessionOwnedElsewhere checks whether another live process holds the lease for sessionID.
func IsSessionOwnedElsewhere(ownersDir, sessionID string) (bool, int) {
	p := ownerLeasePath(ownersDir, sessionID)
	b, err := os.ReadFile(p)
	if err != nil {
		return false, 0
	}
	pid, ok := parseOwnerPID(string(b))
	if !ok || pid == os.Getpid() {
		return false, 0
	}
	if processAlive(pid) {
		return true, pid
	}
	return false, 0
}

func parseOwnerPID(raw string) (int, bool) {
	raw = strings.TrimSpace(raw)
	colon := strings.IndexByte(raw, ':')
	if colon <= 0 {
		return 0, false
	}
	pid, err := strconv.Atoi(raw[:colon])
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// ── Prompt history store ──────────────────────────────────────────────────────

// HistoryEntry is one deduplicated prompt history record.
// upstream: packages/coding-agent/src/session/history-storage.ts:38-120
type HistoryEntry struct {
	ID        int64  `json:"id"`
	Prompt    string `json:"prompt"`
	CreatedAt int64  `json:"created_at"`
	Cwd       string `json:"cwd,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	UseCount  int    `json:"use_count"`
}

// HistoryQuery filters prompt history lookups.
type HistoryQuery struct {
	Query     string
	Cwd       string
	SessionID string
	SinceSec  int64
	UntilSec  int64
	Limit     int
}

// HistoryStore persists deduplicated prompt history with use_count, CWD/session tagging,
// and substring/token search.
type HistoryStore struct {
	mu      sync.RWMutex
	path    string
	nextID  int64
	entries map[string]*HistoryEntry // keyed by normalized prompt
}

// OpenHistoryStore loads or initializes the prompt history store at `<agentDir>/history.json`.
func OpenHistoryStore(agentDir string) (*HistoryStore, error) {
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		return nil, err
	}
	s := &HistoryStore{
		path:    filepath.Join(agentDir, "history.json"),
		entries: make(map[string]*HistoryEntry),
	}
	if b, err := os.ReadFile(s.path); err == nil && len(b) > 0 {
		var list []HistoryEntry
		if err := json.Unmarshal(b, &list); err == nil {
			for i := range list {
				e := list[i]
				if e.ID > s.nextID {
					s.nextID = e.ID
				}
				cp := e
				s.entries[e.Prompt] = &cp
			}
		}
	}
	return s, nil
}

func normalizeHistoryPrompt(p string) string {
	p = strings.ReplaceAll(p, "\r\n", "\n")
	p = strings.ReplaceAll(p, "\r", "\n")
	lines := strings.Split(p, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// Add inserts or updates a prompt (deduplicating on normalized prompt text and incrementing use_count).
func (s *HistoryStore) Add(prompt, cwd, sessionID string) error {
	norm := normalizeHistoryPrompt(prompt)
	if norm == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().Unix()
	if cur, ok := s.entries[norm]; ok {
		cur.CreatedAt = now
		cur.Cwd = cwd
		cur.SessionID = sessionID
		cur.UseCount++
	} else {
		s.nextID++
		s.entries[norm] = &HistoryEntry{
			ID:        s.nextID,
			Prompt:    norm,
			CreatedAt: now,
			Cwd:       cwd,
			SessionID: sessionID,
			UseCount:  1,
		}
	}
	return s.persistLocked()
}

// Search returns matching history entries ordered by created_at DESC, id DESC.
func (s *HistoryStore) Search(q HistoryQuery) []HistoryEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	tokens := strings.Fields(strings.ToLower(q.Query))
	var out []HistoryEntry
	for _, e := range s.entries {
		if q.Cwd != "" && e.Cwd != q.Cwd {
			continue
		}
		if q.SessionID != "" && e.SessionID != q.SessionID {
			continue
		}
		if q.SinceSec > 0 && e.CreatedAt < q.SinceSec {
			continue
		}
		if q.UntilSec > 0 && e.CreatedAt >= q.UntilSec {
			continue
		}
		if len(tokens) > 0 {
			lower := strings.ToLower(e.Prompt)
			matched := true
			for _, tok := range tokens {
				if !strings.Contains(lower, tok) {
					matched = false
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID > out[j].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// PurgeSession removes history rows tagged with sessionID.
func (s *HistoryStore) PurgeSession(sessionID string) (int, error) {
	if sessionID == "" {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	for k, e := range s.entries {
		if e.SessionID == sessionID {
			delete(s.entries, k)
			removed++
		}
	}
	if removed > 0 {
		if err := s.persistLocked(); err != nil {
			return removed, err
		}
	}
	return removed, nil
}

func (s *HistoryStore) persistLocked() error {
	list := make([]HistoryEntry, 0, len(s.entries))
	for _, e := range s.entries {
		list = append(list, *e)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].CreatedAt != list[j].CreatedAt {
			return list[i].CreatedAt > list[j].CreatedAt
		}
		return list[i].ID > list[j].ID
	})
	b, err := json.Marshal(list)
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
