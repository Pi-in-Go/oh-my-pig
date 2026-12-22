package jobs

import (
	"math"
	"time"
)

// WaveMember is the optional interface of a job one `task` call started with
// `wake: "all"`: the jobs of one call share a wave key. A member that settles
// while another of the same session and key still runs holds its push for a
// window (DefaultWaveHold); each later settle restarts the window for every
// member the wave holds. The window's end, or the last member settling or
// being cancelled, releases the held pushes as one follow-up, so the owner
// wakes once per batch and is never blocked for long on one slow member.
// upstream: packages/coding-agent/src/async/job-manager.ts AsyncJob.deliveryGroup
type WaveMember interface {
	DeliveryGroup() string
}

// DeliveryGroupOf returns j's wave key, or "" when j is not a wave member.
func DeliveryGroupOf(j Job) string {
	if m, ok := j.(WaveMember); ok {
		return m.DeliveryGroup()
	}
	return ""
}

// DefaultWaveHold is how long a settled `wake: "all"` member's push waits for
// its siblings: a quarter of its own run, between 5s and 60s.
// upstream: packages/coding-agent/src/async/job-manager.ts defaultWaveHoldMs
func DefaultWaveHold(run time.Duration) time.Duration {
	ms := math.Round(float64(run.Milliseconds()) / 4)
	return time.Duration(math.Min(60_000, math.Max(5_000, ms))) * time.Millisecond
}

// waveHoldFn computes the hold window; tests replace it.
var waveHoldFn = DefaultWaveHold

// SetWaveHoldForTests replaces the hold window and returns a restore func.
func SetWaveHoldForTests(fn func(run time.Duration) time.Duration) (restore func()) {
	deliveryMu.Lock()
	prev := waveHoldFn
	waveHoldFn = fn
	deliveryMu.Unlock()
	return func() {
		deliveryMu.Lock()
		waveHoldFn = prev
		deliveryMu.Unlock()
	}
}

// waveState is one session's wave bookkeeping, guarded by deliveryMu.
type waveState struct {
	held     map[string]time.Time   // jobID -> when its held push is released
	released map[string]bool        // jobID -> its wave let go of it
	timers   map[string]*time.Timer // wave key -> release timer
}

func (st *sessionDeliveryState) waveLocked() *waveState {
	if st.wave == nil {
		st.wave = &waveState{
			held:     map[string]time.Time{},
			released: map[string]bool{},
			timers:   map[string]*time.Timer{},
		}
	}
	return st.wave
}

func (st *sessionDeliveryState) stopWaveTimersLocked() {
	if st.wave == nil {
		return
	}
	for _, t := range st.wave.timers {
		t.Stop()
	}
	st.wave = nil
}

// waveMembers returns the jobs of sessionID sharing group, in start order.
func waveMembers(sessionID, group string) []Job {
	if group == "" {
		return nil
	}
	var out []Job
	for _, j := range List(sessionID) {
		if DeliveryGroupOf(j) == group {
			out = append(out, j)
		}
	}
	return out
}

func anyRunning(members []Job) bool {
	for _, m := range members {
		if m.Status() == "running" {
			return true
		}
	}
	return false
}

func waveDeliverable(j Job) bool {
	st := j.Status()
	return st == "completed" || st == "failed"
}

// handleWaveSettle runs when a wave member's run ends: hold its push with the
// rest its wave holds, restarting the window for all of them, or release them
// at once when no member of the wave still runs. A cancelled member delivers
// nothing and only closes its wave.
func handleWaveSettle(sessionID string, j Job) {
	group := DeliveryGroupOf(j)
	members := waveMembers(sessionID, group)
	open := anyRunning(members)

	deliveryMu.Lock()
	st := sessionStateLocked(sessionID, true)
	ws := st.waveLocked()
	if ws.released[j.ID()] {
		// A sibling's release already took this result with its batch.
		deliveryMu.Unlock()
		return
	}
	if !waveDeliverable(j) {
		ws.released[j.ID()] = true
		delete(ws.held, j.ID())
		deliveryMu.Unlock()
		if !open {
			releaseWave(sessionID, group)
		}
		return
	}
	run := time.Since(j.Started())
	if d, ok := j.(JobDetailer); ok {
		if end := d.Ended(); !end.IsZero() {
			run = end.Sub(j.Started())
		}
	}
	if run < 0 {
		run = 0
	}
	hold := waveHoldFn(run)
	until := time.Now().Add(hold)
	ws.held[j.ID()] = until
	if !open {
		deliveryMu.Unlock()
		releaseWave(sessionID, group)
		return
	}
	for _, m := range members {
		if _, ok := ws.held[m.ID()]; ok {
			ws.held[m.ID()] = until
		}
	}
	if t := ws.timers[group]; t != nil {
		t.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(hold, func() {
		deliveryMu.Lock()
		cur := sessionStateLocked(sessionID, false)
		mine := cur != nil && cur.wave != nil && cur.wave.timers[group] == timer
		deliveryMu.Unlock()
		if mine {
			releaseWave(sessionID, group)
		}
	})
	ws.timers[group] = timer
	deliveryMu.Unlock()
	broadcastChange()
}

// releaseWave delivers every push group's wave holds as one follow-up, in
// start order. A settled member whose own settle has not been handled yet goes
// out with the batch too, so members finishing together are never split.
func releaseWave(sessionID, group string) {
	members := waveMembers(sessionID, group)
	deliveryMu.Lock()
	st := sessionStateLocked(sessionID, false)
	if st == nil || st.wave == nil {
		deliveryMu.Unlock()
		return
	}
	ws := st.wave
	if t := ws.timers[group]; t != nil {
		t.Stop()
		delete(ws.timers, group)
	}
	var batch []Job
	for _, m := range members {
		id := m.ID()
		if ws.released[id] {
			continue
		}
		_, held := ws.held[id]
		if !held && !waveDeliverable(m) {
			continue
		}
		delete(ws.held, id)
		ws.released[id] = true
		if waveDeliverable(m) {
			batch = append(batch, m)
		}
	}
	deliveryMu.Unlock()
	broadcastChange()
	deliverBatchWithRetry(sessionID, batch)
}

// WaveHolds reports whether j is a settled wave member whose push its wave
// still holds: its window has not ended, or its settle is about to be handled
// while a sibling still runs. A `wait` treats such a member as not reportable
// yet and keeps blocking, as the automatic delivery does.
// upstream: packages/coding-agent/src/async/job-control.ts waveHeld
func WaveHolds(sessionID string, j Job) bool {
	if j == nil || sessionID == "" {
		return false
	}
	group := DeliveryGroupOf(j)
	if group == "" || !waveDeliverable(j) {
		return false
	}
	deliveryMu.Lock()
	st := sessionStateLocked(sessionID, false)
	var (
		until    time.Time
		held     bool
		released bool
	)
	if st != nil && st.wave != nil {
		until, held = st.wave.held[j.ID()]
		released = st.wave.released[j.ID()]
	}
	deliveryMu.Unlock()
	if released {
		return false
	}
	// A wave no member of which still runs is closing: its release is on its
	// way even if this member's window has not been cleared yet.
	if held && !until.After(time.Now()) {
		return false
	}
	return anyRunning(waveMembers(sessionID, group))
}

// NextWaveRelease returns the earliest time a push held for one of ids is
// released, and false when none is held.
func NextWaveRelease(sessionID string, ids []string) (time.Time, bool) {
	deliveryMu.Lock()
	defer deliveryMu.Unlock()
	st := sessionStateLocked(sessionID, false)
	if st == nil || st.wave == nil {
		return time.Time{}, false
	}
	var (
		min   time.Time
		found bool
	)
	for _, id := range ids {
		if until, ok := st.wave.held[id]; ok && (!found || until.Before(min)) {
			min, found = until, true
		}
	}
	return min, found
}

// ChangeSignal returns a channel closed at the next job or wave state change.
func ChangeSignal() <-chan struct{} {
	deliveryMu.Lock()
	defer deliveryMu.Unlock()
	return waitNotifyCh
}

// deliverBatchWithRetry sends the settled jobs of one released wave as one
// async-result follow-up, with the claim and retry rules of deliverWithRetry.
func deliverBatchWithRetry(sessionID string, batch []Job) {
	var eligible []Job
	for _, j := range batch {
		if j == nil || j.Kind() == KindService || !waveDeliverable(j) {
			continue
		}
		if d, ok := j.(JobDetailer); ok && d.SkipDelivery() {
			continue
		}
		eligible = append(eligible, j)
	}
	if len(eligible) == 0 {
		return
	}
	deliveryMu.Lock()
	var startEpoch uint64
	if st := sessionStateLocked(sessionID, false); st != nil {
		startEpoch = st.epoch
	}
	deliveryMu.Unlock()

	backoff := deliveryRetryBase
	for range deliveryMaxTries {
		var (
			claimed  []Job
			releases []func()
		)
		for _, j := range eligible {
			if release, ok := claimForAutoDelivery(sessionID, j.ID()); ok {
				claimed = append(claimed, j)
				releases = append(releases, release)
			}
		}
		if len(claimed) == 0 {
			return
		}
		entries := make([]ResultEntry, 0, len(claimed))
		for _, j := range claimed {
			entry := entryFromJob(j)
			entry.Result = capAsyncResultForFollowUp(sessionID, entry.Result, entry.Meta)
			entries = append(entries, entry)
		}
		err := DeliverResults(sessionID, entries)
		if err == nil {
			for _, j := range claimed {
				MarkConsumed(sessionID, j.ID())
			}
		}
		for _, release := range releases {
			release()
		}
		if err == nil {
			return
		}
		deliveryMu.Lock()
		st := sessionStateLocked(sessionID, false)
		bound := st != nil && st.hasBinding
		var curEpoch uint64
		if st != nil {
			curEpoch = st.epoch
		}
		wake := retryWakeCh
		sink := deliverySink
		deliveryMu.Unlock()
		if !bound && sink == nil && curEpoch != startEpoch {
			return
		}
		timer := time.NewTimer(backoff)
		select {
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
		if backoff < deliveryRetryMax {
			backoff *= 2
			if backoff > deliveryRetryMax {
				backoff = deliveryRetryMax
			}
		}
	}
}
