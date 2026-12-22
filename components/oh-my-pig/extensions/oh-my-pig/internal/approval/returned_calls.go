package approval

import (
	"strings"
	"sync"
)

// JobApprovalUnavailable is why a tool command run by a background job cannot
// ask for approval: the call that started the job has returned, so nobody is
// waiting on it.
// upstream: packages/coding-agent/src/exec/tool-command-host.ts (JOB_APPROVAL_UNAVAILABLE)
const JobApprovalUnavailable = "a background job cannot ask once the call that started it has returned; run it in a call that waits for it, or allow the tool (`tools.approval`)"

const returnedCallsLimit = 8192

var returnedCalls = struct {
	mu    sync.Mutex
	set   map[string]struct{}
	order []string
}{set: map[string]struct{}{}}

// MarkCallReturned records that the tool call with this id has returned its
// result. `bash` and `eval` call it when they return; a job or service such a
// call left running may still run tool commands under the call's id.
func MarkCallReturned(toolCallID string) {
	if toolCallID == "" {
		return
	}
	returnedCalls.mu.Lock()
	defer returnedCalls.mu.Unlock()
	if _, ok := returnedCalls.set[toolCallID]; ok {
		return
	}
	returnedCalls.set[toolCallID] = struct{}{}
	returnedCalls.order = append(returnedCalls.order, toolCallID)
	if len(returnedCalls.order) > returnedCallsLimit {
		drop := returnedCalls.order[0]
		returnedCalls.order = returnedCalls.order[1:]
		delete(returnedCalls.set, drop)
	}
}

func callHasReturned(toolCallID string) bool {
	if toolCallID == "" {
		return false
	}
	returnedCalls.mu.Lock()
	defer returnedCalls.mu.Unlock()
	_, ok := returnedCalls.set[toolCallID]
	return ok
}

// startedByReturnedCall reports whether the call of this tool_call event was
// made by a tool call that has already returned, at any depth. The host names
// a nested call `<caller id>/<n>` and may also send `parentToolCallId`.
func startedByReturnedCall(event map[string]any) bool {
	if parent, _ := event["parentToolCallId"].(string); callHasReturned(parent) {
		return true
	}
	id, _ := event["toolCallId"].(string)
	for {
		cut := strings.LastIndexByte(id, '/')
		if cut <= 0 {
			return false
		}
		id = id[:cut]
		if callHasReturned(id) {
			return true
		}
	}
}

func resetReturnedCallsForTests() {
	returnedCalls.mu.Lock()
	returnedCalls.set = map[string]struct{}{}
	returnedCalls.order = nil
	returnedCalls.mu.Unlock()
}
