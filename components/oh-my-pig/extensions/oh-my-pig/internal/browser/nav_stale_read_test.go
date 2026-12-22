package browser

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

// Chrome acknowledges a click before the Page.frameRequestedNavigation of the
// navigation that click started arrives, so a read sent right after the click
// finds nothing pending and is answered by the document being left. The event
// does arrive before that answer. Here the fake Chrome delivers the event while
// the read is in flight and then answers from the old document: the read must
// wait for the new document and report what it says.
//
// This is the stale marker of TestRealPass4_F1_NavigatingClickLoop2000Iterations
// ("expected marker A, got B"), which a real Chrome shows once in one to two
// thousand navigating clicks on a loaded machine.
func TestReadSentBeforeNavigationRequestIsRepeatedOnNewDocument(t *testing.T) {
	const session = "fake-session-1"
	const frame = "MAINFRAME"
	var (
		mu          sync.Mutex
		tab         *cdpTab
		markerReads int
		navigated   bool
		worlds      int
	)
	deliver := func(method string, params map[string]any) {
		raw, _ := json.Marshal(params)
		tab.onCDPEvent(CDPEvent{SessionID: session, Method: method, Params: raw})
	}
	srv := startFakeCDPServer(t, func(method string, params json.RawMessage) (any, error) {
		str := func(v string) map[string]any {
			return map[string]any{"result": map[string]any{"type": "string", "value": v}}
		}
		switch method {
		case "Target.createTarget":
			return map[string]any{"targetId": "fake-target-1"}, nil
		case "Target.attachToTarget":
			return map[string]any{"sessionId": session}, nil
		case "Page.getFrameTree":
			return map[string]any{"frameTree": map[string]any{"frame": map[string]any{"id": frame, "url": "https://fake.test/b"}}}, nil
		case "Page.createIsolatedWorld":
			mu.Lock()
			worlds++
			id := 100 + worlds
			mu.Unlock()
			return map[string]any{"executionContextId": id}, nil
		case "Runtime.evaluate":
			var p struct {
				Expression string `json:"expression"`
			}
			_ = json.Unmarshal(params, &p)
			switch {
			case strings.Contains(p.Expression, "location.href"):
				return map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{
					"url": "https://fake.test/b", "title": "Fake", "width": 1280, "height": 720, "dpr": 1,
				}}}, nil
			case strings.Contains(p.Expression, "document.readyState"):
				return str("complete"), nil
			case strings.Contains(p.Expression, "#marker"):
				mu.Lock()
				markerReads++
				first := markerReads == 1
				done := navigated
				current := tab
				mu.Unlock()
				if first && current != nil {
					// The click's navigation request reaches the client before this answer.
					deliver("Page.frameRequestedNavigation", map[string]any{"frameId": frame, "reason": "anchorClick", "url": "https://fake.test/a", "disposition": "currentTab"})
					go func() {
						time.Sleep(60 * time.Millisecond)
						mu.Lock()
						navigated = true
						mu.Unlock()
						deliver("Page.frameNavigated", map[string]any{"frame": map[string]any{"id": frame, "url": "https://fake.test/a"}})
					}()
					return str("B"), nil // the document being left
				}
				if done {
					return str("A"), nil
				}
				return str("B"), nil
			}
			return map[string]any{"result": map[string]any{"type": "number", "value": 1}}, nil
		default:
			return map[string]any{}, nil
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	opened, err := NewChromiumBackend().Open(ctx, OpenOptions{Name: "stale", Endpoint: srv.URL})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = opened.Close(ctx, false) }()
	ct, ok := opened.(*cdpTab)
	if !ok {
		t.Fatalf("tab is %T, want *cdpTab", opened)
	}
	mu.Lock()
	tab = ct
	mu.Unlock()

	arg, _ := json.Marshal("#marker")
	started := time.Now()
	res, err := ct.Call(ctx, CallContext{}, []CallStep{{Method: "text", Args: []json.RawMessage{arg}}})
	if err != nil {
		t.Fatalf("text: %v", err)
	}
	if res.Value != "A" {
		t.Errorf("text(#marker) = %#v, want %q: the read was answered by the document being left", res.Value, "A")
	}
	mu.Lock()
	reads := markerReads
	mu.Unlock()
	if reads != 2 {
		t.Errorf("marker read %d times, want 2 (once on each document)", reads)
	}
	if waited := time.Since(started); waited < 50*time.Millisecond {
		t.Errorf("answered after %v, before the new document committed", waited)
	}

	// With no navigation requested, a read is sent once.
	mu.Lock()
	markerReads = 5
	mu.Unlock()
	if res, err = ct.Call(ctx, CallContext{}, []CallStep{{Method: "text", Args: []json.RawMessage{arg}}}); err != nil || res.Value != "A" {
		t.Fatalf("second text = (%#v, %v)", res, err)
	}
	mu.Lock()
	reads = markerReads
	mu.Unlock()
	if reads != 6 {
		t.Errorf("a read with no navigation pending was sent %d times, want 1", reads-5)
	}
}
