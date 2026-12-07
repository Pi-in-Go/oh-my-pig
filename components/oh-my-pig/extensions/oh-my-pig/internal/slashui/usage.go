package slashui

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// Upstream omp 19.4.7 stores slash-command usage frecency in SQLite at
// `~/.omp/agent/agent.db` (table `command_usage`: name, count, last_used_at,
// frecency, frecency_at, frecency_count), decayed with a 7-day half-life:
//
//	decay(val, at, now) = val * 2^((at - now) / (7 * 86400))  if now > at else val
//	score = decay(frecency, frecency_at, now) + decay(count - frecency_count, last_used_at, now)
//
// In `buildSlashCommandCompletions`, items are sorted by:
//
//	score DESC, usage DESC, registryOrder ASC
//
// On a bare `/`, every non-skill command gets score = 1, so `usage` (frecency)
// breaks ties first, followed by `BUILTIN_SLASH_COMMAND_REGISTRY` order.
//
// The piglet reads `~/.omp/agent/agent.db` read-only for drop-in parity and
// records its own command usage in `<pigletAgentDir>/command-usage.json`
// (never writing into `~/.omp`), merging both frecency scores with the exact
// same 7-day half-life decay formula.
//
// upstream:
//   - packages/coding-agent/src/session/agent-storage.ts (command_usage + frecency decay)
//   - packages/coding-agent/src/autocomplete/autocomplete.ts:313-404

const (
	frecencyHalfLifeSec = 7 * 24 * 60 * 60
	pigletUsageFileName = "command-usage.json"
)

// PigletUsageAgentDir resolves the piglet's own agent directory for recording
// slash-command usage. Tests may override it.
var PigletUsageAgentDir = defaultPigletUsageAgentDir

func defaultPigletUsageAgentDir() string {
	if v := strings.TrimSpace(os.Getenv("PIG_CODING_AGENT_DIR")); v != "" {
		return v
	}
	if d, err := sdk.AgentDir(); err == nil && strings.TrimSpace(d) != "" {
		return strings.TrimSpace(d)
	}
	if v := strings.TrimSpace(os.Getenv("PIG_HOME")); v != "" {
		return filepath.Join(v, "agent")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".pig", "agent")
}

type pigletUsageRecord struct {
	Count         int64   `json:"count"`
	LastUsedAt    int64   `json:"last_used_at"`
	Frecency      float64 `json:"frecency"`
	FrecencyAt    int64   `json:"frecency_at"`
	FrecencyCount int64   `json:"frecency_count"`
}

var (
	usageCacheMu   sync.Mutex
	usageCacheAt   time.Time
	usageCachePath string
	usageCacheMap  map[string]float64
	usageCacheTTL  = 5 * time.Second

	pigletUsageMu sync.Mutex
)

// RecordCommandUsage increments the piglet's own frecency record for command
// `name` under `<pigletAgentDir>/command-usage.json`, never touching `~/.omp`.
func RecordCommandUsage(name string, nowSec int64) {
	name = strings.TrimSpace(strings.TrimPrefix(name, "/"))
	if name == "" {
		return
	}
	agentDir := ""
	if PigletUsageAgentDir != nil {
		agentDir = strings.TrimSpace(PigletUsageAgentDir())
	}
	if agentDir == "" {
		return
	}
	if nowSec <= 0 {
		nowSec = time.Now().Unix()
	}

	pigletUsageMu.Lock()
	defer pigletUsageMu.Unlock()

	path := filepath.Join(agentDir, pigletUsageFileName)
	records := loadPigletUsageRecordsLocked(path)
	rec := records[name]
	// Decay existing frecency up to nowSec, then add 1.0 (upstream recordCommandUsage).
	decayed := computeCommandFrecency(rec.Count, rec.LastUsedAt, rec.Frecency, rec.FrecencyAt, rec.FrecencyCount, nowSec)
	rec.Count++
	rec.LastUsedAt = nowSec
	rec.Frecency = decayed + 1.0
	rec.FrecencyAt = nowSec
	rec.FrecencyCount = rec.Count
	records[name] = rec

	_ = os.MkdirAll(agentDir, 0o700)
	if data, err := json.MarshalIndent(records, "", "  "); err == nil {
		tmp := path + ".tmp"
		if os.WriteFile(tmp, data, 0o600) == nil {
			_ = os.Rename(tmp, path)
		}
	}

	// Invalidate cache so next popup reflects the new usage immediately.
	usageCacheMu.Lock()
	usageCacheAt = time.Time{}
	usageCacheMu.Unlock()
}

func loadPigletUsageRecordsLocked(path string) map[string]pigletUsageRecord {
	out := make(map[string]pigletUsageRecord)
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return out
	}
	_ = json.Unmarshal(b, &out)
	return out
}

func loadPigletUsageScores(agentDir string, nowSec int64) map[string]float64 {
	if agentDir == "" {
		return nil
	}
	if nowSec <= 0 {
		nowSec = time.Now().Unix()
	}
	pigletUsageMu.Lock()
	records := loadPigletUsageRecordsLocked(filepath.Join(agentDir, pigletUsageFileName))
	pigletUsageMu.Unlock()
	if len(records) == 0 {
		return nil
	}
	out := make(map[string]float64, len(records))
	for name, r := range records {
		score := computeCommandFrecency(r.Count, r.LastUsedAt, r.Frecency, r.FrecencyAt, r.FrecencyCount, nowSec)
		if score > 0 {
			out[name] = score
		}
	}
	return out
}

// loadCommandUsageScores reads command frecency scores from `~/.omp/agent/agent.db`
// (read-only) and merges them with the piglet's own recorded usage in
// `<pigletAgentDir>/command-usage.json`.
func loadCommandUsageScores(dbPath string, nowSec int64) map[string]float64 {
	ompScores := loadOmpCommandUsageScores(dbPath, nowSec)
	pigDir := ""
	if PigletUsageAgentDir != nil {
		pigDir = strings.TrimSpace(PigletUsageAgentDir())
	}
	pigScores := loadPigletUsageScores(pigDir, nowSec)
	if len(ompScores) == 0 {
		return pigScores
	}
	if len(pigScores) == 0 {
		return ompScores
	}
	merged := make(map[string]float64, len(ompScores)+len(pigScores))
	for k, v := range ompScores {
		merged[k] = v
	}
	for k, v := range pigScores {
		merged[k] += v
	}
	return merged
}

func loadOmpCommandUsageScores(dbPath string, nowSec int64) map[string]float64 {
	if dbPath == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return nil
		}
		dbPath = filepath.Join(home, ".omp", "agent", "agent.db")
	}
	if _, err := os.Stat(dbPath); err != nil {
		return nil
	}

	usageCacheMu.Lock()
	if usageCachePath == dbPath && usageCacheMap != nil && time.Since(usageCacheAt) < usageCacheTTL {
		cached := usageCacheMap
		usageCacheMu.Unlock()
		return cached
	}
	usageCacheMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sqlite3", "-readonly", "-separator", "\t", dbPath,
		"SELECT name, count, last_used_at, frecency, frecency_at, frecency_count FROM command_usage;")
	raw, err := cmd.Output()
	if err != nil {
		return nil
	}
	scores := parseCommandUsageTSV(string(raw), nowSec)

	usageCacheMu.Lock()
	usageCachePath = dbPath
	usageCacheAt = time.Now()
	usageCacheMap = scores
	usageCacheMu.Unlock()
	return scores
}

func decayFrecency(val float64, at, now int64) float64 {
	if now > at && val > 0 {
		return val * math.Pow(2, float64(at-now)/float64(frecencyHalfLifeSec))
	}
	return val
}

func computeCommandFrecency(count int64, lastUsedAt int64, frecency float64, frecencyAt int64, frecencyCount int64, now int64) float64 {
	rem := count - frecencyCount
	var extra float64
	if rem > 0 {
		extra = decayFrecency(float64(rem), lastUsedAt, now)
	}
	return decayFrecency(frecency, frecencyAt, now) + extra
}

func parseCommandUsageTSV(tsv string, nowSec int64) map[string]float64 {
	if nowSec <= 0 {
		nowSec = time.Now().Unix()
	}
	out := make(map[string]float64)
	for _, line := range strings.Split(strings.TrimSpace(tsv), "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 6 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		if name == "" {
			continue
		}
		count, _ := strconv.ParseInt(parts[1], 10, 64)
		lastUsedAt, _ := strconv.ParseInt(parts[2], 10, 64)
		frecency, _ := strconv.ParseFloat(parts[3], 64)
		frecencyAt, _ := strconv.ParseInt(parts[4], 10, 64)
		frecencyCount, _ := strconv.ParseInt(parts[5], 10, 64)
		score := computeCommandFrecency(count, lastUsedAt, frecency, frecencyAt, frecencyCount, nowSec)
		if score > 0 {
			out[name] = score
		}
	}
	return out
}
