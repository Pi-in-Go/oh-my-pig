package ompsession

import (
	"fmt"
	"math"
	"strings"
	"sync"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// upstream: packages/coding-agent/src/session/transcript/served-model-marker.ts
// upstream: packages/coding-agent/src/session/transcript/cache-invalidation-marker.ts
// upstream: packages/coding-agent/src/session/cost-gate.ts

type runtimeGuardState struct {
	mu               sync.Mutex
	totalCost        float64
	costPaused       bool
	prevCacheRead    int64
	seenServedModels map[string]bool
}

var (
	guardMu     sync.Mutex
	guardStates = map[string]*runtimeGuardState{}
)

func guardStateFor(sid string) *runtimeGuardState {
	guardMu.Lock()
	defer guardMu.Unlock()
	st, ok := guardStates[sid]
	if !ok {
		st = &runtimeGuardState{seenServedModels: make(map[string]bool)}
		guardStates[sid] = st
	}
	return st
}

func releaseGuardState(sid string) {
	guardMu.Lock()
	delete(guardStates, sid)
	guardMu.Unlock()
}

func settingFloat(ctx sdk.Context, key string) float64 {
	if Setting == nil {
		return 0
	}
	switch v := Setting(ctx, key).(type) {
	case float64:
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			return v
		}
	case int:
		return float64(v)
	case int64:
		return float64(v)
	}
	return 0
}

func settingBool(ctx sdk.Context, key string, def bool) bool {
	if Setting == nil {
		return def
	}
	if b, ok := Setting(ctx, key).(bool); ok {
		return b
	}
	return def
}

// CheckCacheInvalidation checks upstream's prompt-cache invalidation rule:
// fires when previous cacheRead >= 2048, current cacheRead*2 < prevCacheRead,
// cacheWrite > 0, and cacheWrite+input >= 2048.
// upstream: packages/coding-agent/src/session/transcript/cache-invalidation-marker.ts:2
func CheckCacheInvalidation(prevCacheRead, curCacheRead, curCacheWrite, curInput int64) (reprocessed int64, invalidated bool) {
	if prevCacheRead >= 2048 && curCacheRead*2 < prevCacheRead && curCacheWrite > 0 && curCacheWrite+curInput >= 2048 {
		return curCacheWrite + curInput, true
	}
	return 0, false
}

// CheckServedModelMismatch compares requested vs served upstream model IDs
// by normalized lowercase family/id.
// upstream: packages/coding-agent/src/session/transcript/served-model-marker.ts:2
func CheckServedModelMismatch(requested, served string) bool {
	r := strings.ToLower(strings.TrimSpace(requested))
	s := strings.ToLower(strings.TrimSpace(served))
	if r == "" || s == "" || r == s {
		return false
	}
	if idx := strings.LastIndexByte(r, '/'); idx >= 0 {
		r = r[idx+1:]
	}
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		s = s[idx+1:]
	}
	return r != s && !strings.HasPrefix(s, r+"-") && !strings.HasPrefix(r, s+"-")
}

// RecordTurnUsageAndMarkers updates per-session cost gate tracking and emits
// `omp.marker.cache-miss` / `omp.marker.served-model` transcript entries when detected.
func RecordTurnUsageAndMarkers(ctx sdk.Context, sid string, data map[string]any) {
	if sid == "" || data == nil {
		return
	}
	msg, _ := data["message"].(map[string]any)
	if msg == nil {
		return
	}
	usage, _ := msg["usage"].(map[string]any)
	st := guardStateFor(sid)

	var cacheRead, cacheWrite, inputTok int64
	var turnCost float64
	if usage != nil {
		cacheRead = int64Field(usage, "cacheRead")
		cacheWrite = int64Field(usage, "cacheWrite")
		inputTok = int64Field(usage, "input")
		if costMap, ok := usage["cost"].(map[string]any); ok {
			turnCost = floatField(costMap, "total")
		} else {
			turnCost = floatField(usage, "cost")
		}
	}

	st.mu.Lock()
	prevCR := st.prevCacheRead
	if cacheRead > 0 {
		st.prevCacheRead = cacheRead
	}
	st.totalCost += turnCost
	totalCost := st.totalCost
	alreadyPaused := st.costPaused

	reqModel, _ := msg["model"].(string)
	servedModel, _ := msg["upstreamModel"].(string)
	provider, _ := msg["provider"].(string)
	emitServedMismatch := false
	if CheckServedModelMismatch(reqModel, servedModel) {
		key := provider + "|" + reqModel + "|" + servedModel
		if !st.seenServedModels[key] {
			st.seenServedModels[key] = true
			emitServedMismatch = true
		}
	}
	st.mu.Unlock()

	if reprocessed, hit := CheckCacheInvalidation(prevCR, cacheRead, cacheWrite, inputTok); hit {
		_ = ctx.SendMessage("omp.marker.cache-miss",
			fmt.Sprintf("Prompt cache invalidated (~%d tokens reprocessed)", reprocessed),
			true,
			sdk.SendMessageOptions{
				Details: map[string]any{
					"reprocessedTokens": reprocessed,
					"previousCacheRead": prevCR,
					"cacheRead":         cacheRead,
					"cacheWrite":        cacheWrite,
				},
			},
		)
	}
	if emitServedMismatch {
		_ = ctx.SendMessage("omp.marker.served-model",
			fmt.Sprintf("Served model %s differs from requested %s", servedModel, reqModel),
			true,
			sdk.SendMessageOptions{
				Details: map[string]any{
					"provider":  provider,
					"requested": reqModel,
					"served":    servedModel,
				},
			},
		)
	}

	// Cost gate check (`session.maxCost` / `costGate.maxUsd` if configured > 0).
	maxCost := settingFloat(ctx, "costGate.maxUsd")
	if maxCost <= 0 {
		maxCost = settingFloat(ctx, "session.maxCost")
	}
	if maxCost > 0 && totalCost >= maxCost && !alreadyPaused {
		st.mu.Lock()
		st.costPaused = true
		st.mu.Unlock()
		ctx.Notify(fmt.Sprintf("Session cost gate reached ($%.4f >= $%.2f); pausing further turns.", totalCost, maxCost), "warning")
		ctx.Abort()
	}
}

func int64Field(m map[string]any, key string) int64 {
	switch v := m[key].(type) {
	case int:
		return int64(v)
	case int64:
		return v
	case float64:
		return int64(v)
	}
	return 0
}

func floatField(m map[string]any, key string) float64 {
	switch v := m[key].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	}
	return 0
}
