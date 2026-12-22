package toolcmd

import (
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/activeset"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/lifecycle"
)

// The session-start sync puts the active tools in omp's order
// (packages/coding-agent/src/tools/index.ts:622-652, 862-875) by emptying the
// host's list and setting it again. These tests hold the extension between
// those two host calls and run a second handler there, which is what
// mcp_servers_change does at every session start that bridges an omp MCP file.

// raceHostOrder is PiG's default active list, in PiG's order.
var raceHostOrder = []string{"read", "bash", "edit", "write", "grep", "glob", "ask", "todo", "web_search", "eval", "task", "wait"}

// raceWantActive is the list the session-start sync leaves for raceHostOrder.
var raceWantActive = []string{"read", "bash", "edit", "ast_edit", "ask", "debug", "eval", "glob", "grep", "lsp", "task", "wait", "todo", "web_search", "write"}

type raceSetup struct {
	registry    []string // names the host has registered; nil means every tool of the default set
	active      []string // the host's active list at start; nil means raceHostOrder
	planOn      *atomic.Bool
	sessionID   string
	busy        bool
	onSetActive func(phase string, names []string)
}

// startRaceHost registers the tool-command hooks with omp's default mountable
// and special tools and starts a fake host. `propose` applies only while
// planOn is set, as in plan mode.
func startRaceHost(t *testing.T, setup raceSetup) *fakeHost {
	t.Helper()
	ResetForTests()
	lifecycle.ResetForTests()
	prevExplicit := ExplicitToolOrder
	t.Cleanup(func() {
		ExplicitToolOrder = prevExplicit
		ResetForTests()
		lifecycle.ResetForTests()
	})
	for _, name := range []string{"ast_edit", "debug", "lsp"} {
		Mountable(name, func(sdk.Context) bool { return true })
	}
	RegisterSpecialCommand("report_issue", func(sdk.Context) bool { return true })
	RegisterSpecialCommand("resolve", func(sdk.Context) bool { return false })
	RegisterSpecialCommand("reject", func(sdk.Context) bool { return false })
	RegisterSpecialCommand("propose", func(sdk.Context) bool { return setup.planOn != nil && setup.planOn.Load() })

	exposure := map[string]sdk.ToolExposure{
		"ast_edit": sdk.ToolExposureCodemode, "debug": sdk.ToolExposureCodemode, "lsp": sdk.ToolExposureCodemode,
		"report_issue": sdk.ToolExposureCodemode, "resolve": sdk.ToolExposureCodemode, "reject": sdk.ToolExposureCodemode, "propose": sdk.ToolExposureCodemode,
	}
	names := setup.registry
	if names == nil {
		names = append(append([]string(nil), raceHostOrder...), "goal", "ast_edit", "debug", "lsp", "report_issue", "resolve", "reject", "propose")
	}
	allTools := make([]sdk.ToolInfo, 0, len(names))
	for _, name := range names {
		exp, ok := exposure[name]
		if !ok {
			exp = sdk.ToolExposureDirect
		}
		allTools = append(allTools, sdk.ToolInfo{Name: name, Exposure: exp, Parameters: json.RawMessage(`{"type":"object"}`)})
	}
	active := setup.active
	if active == nil {
		active = raceHostOrder
	}

	ext := sdk.New("test-sync-race")
	Register(ext)
	ext.RegisterTool(sdk.ToolDefinition{
		Name:           "bash",
		Label:          "bash",
		Description:    "Run shell.",
		Exposure:       sdk.ToolExposureDirect,
		Parameters:     sdk.Schema{"type": "object"},
		PrepareLoadout: PrepareLoadout,
		Execute:        func(sdk.Context, map[string]any) (any, error) { return "ok", nil },
	})
	// What another area does to the list: read it, change it, write it back.
	ext.OnEvent("probe_add_goal", func(ctx sdk.Context, _ map[string]any) (any, error) {
		list, err := activeset.Get(ctx)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(list, "goal") {
			activeset.Set(ctx, append(list, "goal"))
		}
		return nil, nil
	})
	sessionID := setup.sessionID
	if sessionID == "" {
		sessionID = "race-" + t.Name()
	}
	return startFakeHost(t, ext, fakeHostOptions{
		sessionID:        sessionID,
		allTools:         allTools,
		activeTools:      active,
		busy:             setup.busy,
		onSetActiveTools: setup.onSetActive,
	})
}

// emitAsync emits an event from its own goroutine, as the host does for an
// event that is not part of session_start, and reports when its handlers returned.
func emitAsync(host *fakeHost, event string) <-chan string {
	done := make(chan string, 1)
	go func() {
		var data map[string]any
		if event == sdk.EventBeforeAgentStart {
			data = runStartData()
		}
		_, errMsg := host.emitEvent(event, data)
		done <- errMsg
	}()
	return done
}

// runStartData is the payload PiG sends with before_agent_start.
func runStartData() map[string]any {
	return map[string]any{"prompt": "go", "systemPrompt": "base", "systemPromptOptions": map[string]any{}}
}

func waitFor(t *testing.T, what string, done <-chan string) {
	t.Helper()
	select {
	case errMsg := <-done:
		if errMsg != "" {
			t.Fatalf("%s: %s", what, errMsg)
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("%s did not return", what)
	}
}

// setCalls returns the tool lists of every setActiveTools call so far.
func setCalls(host *fakeHost) [][]string {
	var out [][]string
	for _, call := range host.callsTo("setActiveTools") {
		var names []string
		raw, _ := call.Args["tools"].([]any)
		for _, item := range raw {
			if s, ok := item.(string); ok {
				names = append(names, s)
			}
		}
		out = append(out, names)
	}
	return out
}

// TestSecondSyncNeverReadsTheSessionStartClear forces the order seen in the
// built binary: session_start empties the list, mcp_servers_change reads the
// active tools, session_start sets its list, mcp_servers_change writes what it
// computed. Before the fix the second sync read an empty list, found no bash,
// and left the session with `report_issue` as its only tool.
func TestSecondSyncNeverReadsTheSessionStartClear(t *testing.T) {
	var host *fakeHost
	var second <-chan string
	var cleared, fullWritten sync.Once
	fullSet := make(chan struct{})
	setup := raceSetup{}
	setup.onSetActive = func(phase string, names []string) {
		switch {
		case phase == "after" && len(names) == 0:
			// The host's list is empty now. Start the second sync and give it
			// time to read: with the fix it waits for the first one instead.
			cleared.Do(func() {
				reads := len(host.getActiveReads())
				second = emitAsync(host, sdk.EventMcpServersChange)
				deadline := time.Now().Add(300 * time.Millisecond)
				for time.Now().Before(deadline) && len(host.getActiveReads()) == reads {
					time.Sleep(time.Millisecond)
				}
			})
		case phase == "before" && len(names) > 0 && !slices.Contains(names, "bash"):
			// A list without bash: hold it until the session-start list is in, so it lands last.
			select {
			case <-fullSet:
			case <-time.After(2 * time.Second):
			}
		case phase == "after" && slices.Contains(names, "bash"):
			fullWritten.Do(func() { close(fullSet) })
		}
	}
	host = startRaceHost(t, setup)

	if _, errMsg := host.emitEvent(sdk.EventSessionStart, nil); errMsg != "" {
		t.Fatalf("session_start: %s", errMsg)
	}
	if second == nil {
		t.Fatal("session_start did not empty the list: the test no longer reaches the window it is about")
	}
	waitFor(t, "mcp_servers_change", second)

	if got := host.getActiveTools(); !slices.Equal(got, raceWantActive) {
		t.Fatalf("active tools after a sync ran inside the session-start clear:\n got  %v\n want %v", got, raceWantActive)
	}
	for i, read := range host.getActiveReads() {
		if len(read) == 0 {
			t.Fatalf("getActiveTools call %d was answered with the empty list of the session-start clear", i)
		}
	}
	empties := 0
	for _, names := range setCalls(host) {
		if len(names) == 0 {
			empties++
		} else if !slices.Contains(names, "bash") {
			t.Fatalf("a sync wrote a list without bash: %v", names)
		}
	}
	if empties != 1 {
		t.Fatalf("setActiveTools([]) calls = %d, want the one of the session-start reorder", empties)
	}
	// The next turn must not change anything either.
	if _, errMsg := host.emitEvent(sdk.EventBeforeAgentStart, runStartData()); errMsg != "" {
		t.Fatalf("before_agent_start: %s", errMsg)
	}
	if got := host.getActiveTools(); !slices.Equal(got, raceWantActive) {
		t.Fatalf("active tools after the next turn's sync: %v", got)
	}
}

// TestFirstRunWaitsForTheSessionStartSync: PiG awaits before_agent_start before
// it sends a run's first request. A run that starts while the session-start
// sync is between its two host calls must not get past that event until the
// whole list is in place.
func TestFirstRunWaitsForTheSessionStartSync(t *testing.T) {
	var host *fakeHost
	var run <-chan string
	var activeWhenRunWentOn []string
	var returnedInsideClear atomic.Bool
	var cleared sync.Once
	setup := raceSetup{}
	setup.onSetActive = func(phase string, names []string) {
		if phase != "after" || len(names) != 0 {
			return
		}
		cleared.Do(func() {
			done := make(chan string, 1)
			run = done
			go func() {
				_, errMsg := host.emitEvent(sdk.EventBeforeAgentStart, runStartData())
				activeWhenRunWentOn = host.getActiveTools()
				done <- errMsg
			}()
			select {
			case errMsg := <-done:
				returnedInsideClear.Store(true)
				done <- errMsg
			case <-time.After(150 * time.Millisecond):
			}
		})
	}
	host = startRaceHost(t, setup)

	if _, errMsg := host.emitEvent(sdk.EventSessionStart, nil); errMsg != "" {
		t.Fatalf("session_start: %s", errMsg)
	}
	if run == nil {
		t.Fatal("session_start did not empty the list")
	}
	waitFor(t, "before_agent_start", run)
	if returnedInsideClear.Load() {
		t.Fatal("before_agent_start returned while the host's active list was empty: the run's first request would carry no tools")
	}
	if !slices.Equal(activeWhenRunWentOn, raceWantActive) {
		t.Fatalf("active tools when the run went on:\n got  %v\n want %v", activeWhenRunWentOn, raceWantActive)
	}
}

// TestOtherAreasNeverReadTheSessionStartClear: an area that reads the list,
// changes it and writes it back (goal, plan mode, find, ask, vibe) goes through
// internal/activeset, which holds it off while the list is empty.
func TestOtherAreasNeverReadTheSessionStartClear(t *testing.T) {
	var host *fakeHost
	var other <-chan string
	var cleared sync.Once
	setup := raceSetup{}
	setup.onSetActive = func(phase string, names []string) {
		if phase != "after" || len(names) != 0 {
			return
		}
		cleared.Do(func() {
			reads := len(host.getActiveReads())
			other = emitAsync(host, "probe_add_goal")
			deadline := time.Now().Add(300 * time.Millisecond)
			for time.Now().Before(deadline) && len(host.getActiveReads()) == reads {
				time.Sleep(time.Millisecond)
			}
		})
	}
	host = startRaceHost(t, setup)

	if _, errMsg := host.emitEvent(sdk.EventSessionStart, nil); errMsg != "" {
		t.Fatalf("session_start: %s", errMsg)
	}
	if other == nil {
		t.Fatal("session_start did not empty the list")
	}
	waitFor(t, "probe_add_goal", other)
	want := append(append([]string(nil), raceWantActive...), "goal")
	if got := host.getActiveTools(); !slices.Equal(got, want) {
		t.Fatalf("active tools after another area changed the list inside the session-start clear:\n got  %v\n want %v", got, want)
	}
	for i, read := range host.getActiveReads() {
		if len(read) == 0 {
			t.Fatalf("getActiveTools call %d was answered with the empty list", i)
		}
	}
}

// TestSessionStartDoesNotClearUnderARun: a session_start that arrives while a
// run is under way must not empty the list the run's next request is built
// from. The tools are all there, in the host's order.
func TestSessionStartDoesNotClearUnderARun(t *testing.T) {
	host := startRaceHost(t, raceSetup{busy: true})
	if _, errMsg := host.emitEvent(sdk.EventSessionStart, nil); errMsg != "" {
		t.Fatalf("session_start: %s", errMsg)
	}
	for _, names := range setCalls(host) {
		if len(names) == 0 {
			t.Fatal("session_start emptied the active list while a run was under way")
		}
	}
	got := host.getActiveTools()
	want := append(append([]string(nil), raceHostOrder...), "ast_edit", "debug", "lsp")
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("active tools = %v, want %v", got, want)
	}
}

// TestConcurrentSyncsLeaveTheWholeList runs session_start against the other
// events that sync, with nothing held: whatever order the scheduler picks, the
// session ends with every tool. Run it with -race.
func TestConcurrentSyncsLeaveTheWholeList(t *testing.T) {
	for i := 0; i < 40; i++ {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			host := startRaceHost(t, raceSetup{sessionID: fmt.Sprintf("race-all-%d", i)})
			a := emitAsync(host, sdk.EventMcpServersChange)
			b := emitAsync(host, sdk.EventSessionStart)
			c := emitAsync(host, sdk.EventMcpServersChange)
			d := emitAsync(host, sdk.EventBeforeAgentStart)
			e := emitAsync(host, "probe_add_goal")
			for name, ch := range map[string]<-chan string{"mcp_servers_change": a, "session_start": b, "mcp_servers_change 2": c, "before_agent_start": d, "probe_add_goal": e} {
				waitFor(t, name, ch)
			}
			if _, errMsg := host.emitEvent(sdk.EventBeforeAgentStart, runStartData()); errMsg != "" {
				t.Fatalf("before_agent_start: %s", errMsg)
			}
			got := host.getActiveTools()
			for _, name := range raceWantActive {
				if !slices.Contains(got, name) {
					t.Fatalf("active tools lack %q: %v", name, got)
				}
			}
			for _, name := range got {
				if name != "goal" && !slices.Contains(raceWantActive, name) {
					t.Fatalf("active tools hold %q, which nothing asked for: %v", name, got)
				}
			}
		})
	}
}

// TestRacingSyncsNeverActivateAnExcludedTool: holding the syncs apart must not
// make them activate more than before. A tool the user's settings or the
// Piglet's tool scope removed is not in the host's registry and is never asked
// for; a session with an explicit tool list gets that list and nothing else;
// `propose` stays out while plan mode is off; a tool the user switched off
// stays off. Each case runs mcp_servers_change inside the session-start clear
// when there is one, and beside session_start otherwise.
func TestRacingSyncsNeverActivateAnExcludedTool(t *testing.T) {
	without := func(list []string, drop ...string) []string {
		return slices.DeleteFunc(append([]string(nil), list...), func(n string) bool { return slices.Contains(drop, n) })
	}
	everything := append(append([]string(nil), raceHostOrder...), "goal", "ast_edit", "debug", "lsp", "report_issue", "resolve", "reject", "propose")
	cases := []struct {
		name      string
		registry  []string
		active    []string
		explicit  []string
		planOn    bool
		forbidden []string // never in a setActiveTools call nor in the final list
		want      []string // the final list, when the case fixes it
	}{
		{
			// --exclude-tools edit,write,lsp,debug: the registry does not hold them.
			name:      "tools the user excluded",
			registry:  without(everything, "edit", "write", "lsp", "debug"),
			active:    without(raceHostOrder, "edit", "write"),
			forbidden: []string{"edit", "write", "lsp", "debug", "propose", "resolve", "reject"},
			want:      []string{"read", "bash", "ast_edit", "ask", "eval", "glob", "grep", "task", "wait", "todo", "web_search"},
		},
		{
			// --tools read,grep: bash is not registered, so the transport is off and the special commands are top-level tools (omp tools/tool-commands.ts:237-254); propose is not, with plan mode off.
			name:      "an allowlist without bash",
			registry:  []string{"read", "grep", "report_issue", "resolve", "reject", "propose"},
			active:    []string{"read", "grep"},
			forbidden: []string{"bash", "edit", "write", "ast_edit", "debug", "lsp", "propose", "resolve", "reject", "goal"},
		},
		{
			// --no-tools: nothing registered, nothing active, nothing to set.
			name:      "no tools at all",
			registry:  []string{},
			active:    []string{},
			forbidden: everything,
			want:      []string{},
		},
		{
			// A session with an explicit tool list (a subagent's `tools:`, omp sdk.ts:4747-4754, 4835-4838) gets that list, in that order.
			name:      "an explicit tool list",
			active:    []string{"read", "grep", "bash"},
			explicit:  []string{"grep", "read", "bash"},
			forbidden: []string{"edit", "write", "ast_edit", "debug", "lsp", "report_issue", "resolve", "reject", "propose", "goal"},
			want:      []string{"grep", "read", "bash"},
		},
		{
			// Plan mode off: `propose` is never a tool, whatever the syncs see.
			name:      "plan mode off",
			forbidden: []string{"propose", "resolve", "reject", "report_issue"},
			want:      raceWantActive,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var host *fakeHost
			var inside <-chan string
			var cleared sync.Once
			var planOn atomic.Bool
			planOn.Store(tc.planOn)
			setup := raceSetup{registry: tc.registry, active: tc.active, planOn: &planOn}
			setup.onSetActive = func(phase string, names []string) {
				if phase != "after" || len(names) != 0 {
					return
				}
				cleared.Do(func() {
					inside = emitAsync(host, sdk.EventMcpServersChange)
					time.Sleep(50 * time.Millisecond)
				})
			}
			host = startRaceHost(t, setup)
			if tc.explicit != nil {
				ExplicitToolOrder = func(sdk.Context) []string { return tc.explicit }
			}
			beside := emitAsync(host, sdk.EventMcpServersChange)
			start := emitAsync(host, sdk.EventSessionStart)
			waitFor(t, "session_start", start)
			waitFor(t, "mcp_servers_change", beside)
			if inside != nil {
				waitFor(t, "mcp_servers_change inside the clear", inside)
			}
			if _, errMsg := host.emitEvent(sdk.EventBeforeAgentStart, runStartData()); errMsg != "" {
				t.Fatalf("before_agent_start: %s", errMsg)
			}
			for _, names := range setCalls(host) {
				for _, name := range names {
					if slices.Contains(tc.forbidden, name) {
						t.Fatalf("a sync asked the host to activate %q: %v", name, names)
					}
				}
			}
			got := host.getActiveTools()
			for _, name := range got {
				if slices.Contains(tc.forbidden, name) {
					t.Fatalf("%q is active: %v", name, got)
				}
			}
			if tc.want != nil && !slices.Equal(got, tc.want) {
				t.Fatalf("active tools:\n got  %v\n want %v", got, tc.want)
			}
			if tc.explicit != nil {
				for _, name := range got {
					if !slices.Contains(tc.explicit, name) {
						t.Fatalf("%q is active outside the explicit list %v: %v", name, tc.explicit, got)
					}
				}
			}
		})
	}
}

// TestRacingSyncsKeepAToolTheUserSwitchedOff: a mounted tool that was removed
// from the list after session start (the tool picker, another extension) stays
// off through later syncs that run at the same time.
func TestRacingSyncsKeepAToolTheUserSwitchedOff(t *testing.T) {
	host := startRaceHost(t, raceSetup{})
	if _, errMsg := host.emitEvent(sdk.EventSessionStart, nil); errMsg != "" {
		t.Fatalf("session_start: %s", errMsg)
	}
	withoutLsp := slices.DeleteFunc(host.getActiveTools(), func(n string) bool { return n == "lsp" })
	host.setTools(host.allTools, withoutLsp)
	var pending []<-chan string
	for i := 0; i < 6; i++ {
		pending = append(pending, emitAsync(host, sdk.EventMcpServersChange), emitAsync(host, sdk.EventBeforeAgentStart))
	}
	for _, ch := range pending {
		waitFor(t, "sync", ch)
	}
	if got := host.getActiveTools(); !slices.Equal(got, withoutLsp) {
		t.Fatalf("active tools after the user switched lsp off:\n got  %v\n want %v", got, withoutLsp)
	}
}
