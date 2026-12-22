package jobs

import (
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/lifecycle"
)

type waveJob struct {
	*fakeJob
	group string
}

func (w *waveJob) DeliveryGroup() string { return w.group }

func newWaveJob(id, group string) *waveJob {
	return &waveJob{fakeJob: newFakeJob(id, KindAgent, id, ""), group: group}
}

type waveSink struct {
	mu   sync.Mutex
	msgs []string
	ch   chan string
}

func installWaveSink(t *testing.T, hold time.Duration) *waveSink {
	t.Helper()
	ResetForTests()
	ResetDeliveryForTests()
	lifecycle.ResetForTests()
	t.Cleanup(func() {
		ResetForTests()
		ResetDeliveryForTests()
		lifecycle.ResetForTests()
	})
	s := &waveSink{ch: make(chan string, 16)}
	SetDeliverySink(func(_, _, content string, _ bool, _ sdk.SendMessageOptions) error {
		s.mu.Lock()
		s.msgs = append(s.msgs, content)
		s.mu.Unlock()
		s.ch <- content
		return nil
	})
	SetWaveHoldForTests(func(time.Duration) time.Duration { return hold })
	EnsureDeliveryListener()
	return s
}

func (s *waveSink) next(t *testing.T, within time.Duration) string {
	t.Helper()
	select {
	case m := <-s.ch:
		return m
	case <-time.After(within):
		t.Fatalf("no delivery within %s", within)
		return ""
	}
}

func (s *waveSink) none(t *testing.T, within time.Duration) {
	t.Helper()
	select {
	case m := <-s.ch:
		t.Fatalf("unexpected delivery: %q", m)
	case <-time.After(within):
	}
}

// upstream: async/job-manager.ts defaultWaveHoldMs
func TestDefaultWaveHoldIsAQuarterOfTheRunBetween5sAnd60s(t *testing.T) {
	for _, tc := range []struct{ run, want time.Duration }{
		{0, 5 * time.Second},
		{10 * time.Second, 5 * time.Second},
		{40 * time.Second, 10 * time.Second},
		{10 * time.Minute, 60 * time.Second},
	} {
		if got := DefaultWaveHold(tc.run); got != tc.want {
			t.Errorf("DefaultWaveHold(%s) = %s, want %s", tc.run, got, tc.want)
		}
	}
}

// The last member settling releases every held push as one follow-up, in
// start order.
func TestWaveDeliversOneBatchWhenTheLastMemberSettles(t *testing.T) {
	s := installWaveSink(t, time.Minute)
	a, b := newWaveJob("A", "w1"), newWaveJob("B", "w1")
	b.started = a.started.Add(time.Millisecond)
	Add("s", a)
	Add("s", b)

	b.finish("result-b")
	s.none(t, 150*time.Millisecond)
	if !WaveHolds("s", b) {
		t.Fatalf("B's push is not held while A runs")
	}

	a.finish("result-a")
	msg := s.next(t, 3*time.Second)
	if !strings.Contains(msg, "2 background jobs have completed") {
		t.Fatalf("not one batch: %q", msg)
	}
	ia, ib := strings.Index(msg, "result-a"), strings.Index(msg, "result-b")
	if ia < 0 || ib < 0 || ia > ib {
		t.Fatalf("batch is not in start order: %q", msg)
	}
	s.none(t, 150*time.Millisecond)
	if !IsConsumed("s", "A") || !IsConsumed("s", "B") {
		t.Fatalf("batch members were not consumed")
	}
	if WaveHolds("s", a) || WaveHolds("s", b) {
		t.Fatalf("a released wave still holds a member")
	}
}

// A slow member never holds the rest for long: the window's end releases what
// the wave holds, and the slow member then delivers alone.
func TestWaveWindowReleasesHeldMembersWhileASiblingStillRuns(t *testing.T) {
	s := installWaveSink(t, 200*time.Millisecond)
	a, b, c := newWaveJob("A", "w1"), newWaveJob("B", "w1"), newWaveJob("C", "w1")
	b.started = a.started.Add(time.Millisecond)
	c.started = a.started.Add(2 * time.Millisecond)
	Add("s", a)
	Add("s", b)
	Add("s", c)

	a.finish("result-a")
	time.Sleep(120 * time.Millisecond)
	// A later settle restarts the window for every held member.
	b.finish("result-b")
	s.none(t, 140*time.Millisecond)

	msg := s.next(t, 3*time.Second)
	if !strings.Contains(msg, "result-a") || !strings.Contains(msg, "result-b") {
		t.Fatalf("window did not release both held members together: %q", msg)
	}
	c.finish("result-c")
	last := s.next(t, 3*time.Second)
	if !strings.Contains(last, "result-c") || strings.Contains(last, "result-a") {
		t.Fatalf("the slow member did not deliver alone: %q", last)
	}
}

// A cancelled member delivers nothing and closes its wave.
func TestWaveReleasesWhenTheLastRunningMemberIsCancelled(t *testing.T) {
	s := installWaveSink(t, time.Minute)
	a, b := newWaveJob("A", "w1"), newWaveJob("B", "w1")
	Add("s", a)
	Add("s", b)
	a.finish("result-a")
	s.none(t, 150*time.Millisecond)
	b.Cancel()
	msg := s.next(t, 3*time.Second)
	if !strings.Contains(msg, "result-a") || strings.Contains(msg, "2 background jobs") {
		t.Fatalf("unexpected delivery after cancel: %q", msg)
	}
}

// Waves are per call: a job outside the wave, or in another wave, is neither
// held nor holding.
func TestWaveDoesNotHoldJobsOutsideIt(t *testing.T) {
	s := installWaveSink(t, time.Minute)
	a, b := newWaveJob("A", "w1"), newWaveJob("B", "w2")
	plain := newFakeJob("P", KindBash, "p", "p")
	Add("s", a)
	Add("s", b)
	Add("s", plain)
	plain.finish("result-p")
	if msg := s.next(t, 3*time.Second); !strings.Contains(msg, "result-p") {
		t.Fatalf("plain job was held: %q", msg)
	}
	a.finish("result-a")
	if msg := s.next(t, 3*time.Second); !strings.Contains(msg, "result-a") {
		t.Fatalf("a one-member wave was held by another wave: %q", msg)
	}
}

// A watching `wait` owns the results: releasing the wave pushes nothing for
// watched members, and a held member is not pushed when the watch ends early.
func TestWaveReleaseSkipsMembersAWaitWatches(t *testing.T) {
	s := installWaveSink(t, time.Minute)
	a, b := newWaveJob("A", "w1"), newWaveJob("B", "w1")
	Add("s", a)
	Add("s", b)
	unwatch := Watch(nil, "s", []string{"A", "B"})
	a.finish("result-a")
	time.Sleep(100 * time.Millisecond)
	unwatch()
	s.none(t, 150*time.Millisecond)

	unwatch = Watch(nil, "s", []string{"A", "B"})
	b.finish("result-b")
	s.none(t, 200*time.Millisecond)
	if WaveHolds("s", a) || WaveHolds("s", b) {
		t.Fatalf("the closed wave still holds members")
	}
	unwatch()
	// Left unconsumed by the wait, both still reach the owner.
	got := s.next(t, 3*time.Second)
	if len(s.ch) == 0 && !(strings.Contains(got, "result-a") && strings.Contains(got, "result-b")) {
		got += s.next(t, 3*time.Second)
	}
	if !strings.Contains(got, "result-a") || !strings.Contains(got, "result-b") {
		t.Fatalf("results lost after the watch ended: %q", got)
	}
}
