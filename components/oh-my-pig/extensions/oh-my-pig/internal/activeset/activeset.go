// Package activeset is the one door to a session's active tool list.
//
// PiG keeps tools that stay active in their current order and appends new
// ones (coding/session_loadout.go planToolLoadout), so the only way to put the
// list in omp's order (packages/coding-agent/src/tools/index.ts:622-652,
// 862-875) is to empty it and set it again. Between those two host calls the
// host's list is empty. A handler that read the list then and wrote back what
// it derived from it left the session with almost no tools for good: the
// mcp_servers_change handler did exactly that whenever an omp MCP file
// (<cwd>/.mcp.json, <cwd>/.omp/mcp.json, ~/.omp/agent/mcp.json) was bridged at
// session start.
//
// Every area reads and writes the list through Get and Set; only
// internal/toolcmd replaces it, through Replace. Get and Set wait while a
// Replace is between its two host calls, so no handler of this extension can
// read the empty list or write into it.
package activeset

import (
	"sync"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// gate is held for writing by Replace and for reading by Get and Set. One gate
// serves every session of the process: a Replace is two host calls long.
var gate sync.RWMutex

// maxWait bounds how long Get and Set wait for a Replace. A Replace is two
// host calls; a caller that waited this long is not behind a Replace but
// behind a host that stopped answering, and going on is better than a session
// that never answers again.
var maxWait = 10 * time.Second

func rlock() (unlock func()) {
	if gate.TryRLock() {
		return gate.RUnlock
	}
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		time.Sleep(200 * time.Microsecond)
		if gate.TryRLock() {
			return gate.RUnlock
		}
	}
	return func() {}
}

// Get returns the session's active tool names. It never returns the empty
// list a Replace leaves between its two host calls.
func Get(ctx sdk.Context) ([]string, error) {
	defer rlock()()
	return ctx.GetActiveTools()
}

// Set sets the session's active tool names. It does not write between the two
// host calls of a Replace.
func Set(ctx sdk.Context, names []string) {
	defer rlock()()
	ctx.SetActiveTools(names)
}

// Replace sets the session's active tool names in the order of names: it
// empties the host's list and sets it again, with Get and Set held off in
// between. Only internal/toolcmd calls it, at session start. An empty names
// does nothing: Replace never leaves a session without tools.
func Replace(ctx sdk.Context, names []string) {
	if len(names) == 0 {
		return
	}
	gate.Lock()
	defer gate.Unlock()
	ctx.SetActiveTools([]string{})
	ctx.SetActiveTools(names)
}
