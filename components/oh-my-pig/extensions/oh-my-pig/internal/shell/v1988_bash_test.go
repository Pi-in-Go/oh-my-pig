package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// upstream: tools/bash.ts v19.8.8 (a tool command cannot run in a service)
func TestV1988_NamedServiceRefusesAToolCommand(t *testing.T) {
	prevInvoked, prevDirect := InvokedCommand, DirectCommand
	t.Cleanup(func() { InvokedCommand, DirectCommand = prevInvoked, prevDirect })
	InvokedCommand = func(_ sdk.Context, command string) (string, bool) {
		if strings.Contains(command, "ast_edit") {
			return "ast_edit", true
		}
		return "", false
	}
	ran := false
	DirectCommand = func(_ sdk.Context, _, _ string, _ time.Duration) (string, int, bool, bool, bool) {
		ran = true
		return "", 0, false, false, true
	}
	tool, dir := newTestTool(t, nil)
	_, err := runTool(t, tool, map[string]any{"command": "ast_edit --file a.go", "cwd": dir, "name": "svc"})
	want := "`ast_edit` runs only in the embedded shell and cannot run in a service; run it in a bash call without `name`."
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
	if ran {
		t.Fatalf("the tool command ran")
	}
	if len(tool.runtime.Jobs.List()) != 0 {
		t.Fatalf("a service was started")
	}
}

// `notify` reports matching lines only once a call is backgrounded: it does
// not background the call, and a foreground result says nothing about it.
func TestV1988_NotifyDoesNotBackgroundACall(t *testing.T) {
	tool, dir := newTestTool(t, func(cfg *Config) {
		cfg.AutoBackgroundEnabled = true
		cfg.AutoBackgroundThreshold = 30 * time.Second
	})
	res, err := runTool(t, tool, map[string]any{"command": "echo ERROR here; echo done", "cwd": dir, "notify": "ERROR"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Content, "backgrounded") || strings.Contains(res.Content, "matches arrive") {
		t.Fatalf("notify changed a foreground call: %q", res.Content)
	}
	if !strings.Contains(res.Content, "ERROR here\ndone") {
		t.Fatalf("foreground output missing: %q", res.Content)
	}
}

// `timeout: 0` removes the deadline only when tools.maxTimeout does not cap it.
func TestV1988_TimeoutZeroIsCappedByMaxTimeout(t *testing.T) {
	prev := Setting
	t.Cleanup(func() { Setting = prev })
	settings := map[string]any{}
	Setting = func(_ sdk.Context, key string) any { return settings[key] }
	tool, dir := newTestTool(t, nil)

	res, err := runTool(t, tool, map[string]any{"command": "echo free", "cwd": dir, "timeout": 0})
	if err != nil {
		t.Fatal(err)
	}
	if det, _ := res.Details.(map[string]any); det["timeoutDisabled"] != true {
		t.Fatalf("timeout: 0 without a cap did not disable the deadline: %+v", res.Details)
	}

	settings["tools.maxTimeout"] = 1
	start := time.Now()
	res, err = runTool(t, tool, map[string]any{"command": "sleep 20", "cwd": dir, "timeout": 0})
	if time.Since(start) > 10*time.Second {
		t.Fatalf("tools.maxTimeout did not cap timeout: 0")
	}
	text := res.Content
	if err != nil {
		text = err.Error()
	}
	if !strings.Contains(text, "[timed out after 1s]") {
		t.Fatalf("expected the capped deadline to end the command: %q", text)
	}
	if det, _ := res.Details.(map[string]any); det != nil && det["timeoutDisabled"] == true {
		t.Fatalf("a capped timeout: 0 is reported as disabled")
	}
}

// upstream: tools/bash.ts v19.8.8 schema (no `async`) and async/auto-background.ts
func TestV1988_SchemaHasNoAsyncAndTheForegroundWindowIs60s(t *testing.T) {
	for _, pty := range []bool{true, false} {
		props := bashParametersSchema(pty)["properties"].(map[string]any)
		if _, ok := props["async"]; ok {
			t.Fatalf("bash schema (pty=%v) still offers async", pty)
		}
	}
	if DefaultAutoBackgroundThreshold != 60*time.Second {
		t.Fatalf("foreground window = %s, want 60s", DefaultAutoBackgroundThreshold)
	}
	if strings.Contains(bashDescription, "async") {
		t.Fatalf("bash description still mentions async")
	}
}

// upstream: tools/output-meta.ts resolveOutputSinkWindows, streaming-output.ts
// (tools.artifactTailBytes and tools.artifactTailLines bound the inline windows
// once output exceeds the spill threshold; output within it stays whole).
func TestV1988_TailWindowsApplyOnlyPastTheSpillThreshold(t *testing.T) {
	lines := func(n int) string {
		var b strings.Builder
		for i := 1; i <= n; i++ {
			b.WriteString("line-")
			b.WriteString(strings.Repeat("x", 10))
			b.WriteString("-")
			b.WriteString(time.Duration(i).String())
			b.WriteByte('\n')
		}
		return b.String()
	}
	whole := NewOutputSink(OutputSinkOptions{SpillThreshold: 1 << 20, HeadBytes: 256, TailBytes: 64, TailLines: 3})
	body := lines(200)
	whole.Push(body)
	if sum := whole.Dump(""); sum.Truncated || sum.Output != body {
		t.Fatalf("output within the threshold was cut (truncated=%v, %d of %d bytes)", sum.Truncated, len(sum.Output), len(body))
	}

	cut := NewOutputSink(OutputSinkOptions{SpillThreshold: 2048, HeadBytes: 1024, TailBytes: 1024, TailLines: 3})
	cut.Push(lines(2000))
	sum := cut.Dump("")
	if !sum.Truncated {
		t.Fatalf("output past the threshold was not cut")
	}
	// The tail count includes the line a trailing newline opens, as omp's does.
	if sum.HeadLines != 3 || sum.TailLines > 4 || strings.Count(sum.Output, "line-") != 6 {
		t.Fatalf("windows = %d head / %d tail lines (%d shown), want 3 lines each", sum.HeadLines, sum.TailLines, strings.Count(sum.Output, "line-"))
	}

	bytesOnly := NewOutputSink(OutputSinkOptions{SpillThreshold: 4096, HeadBytes: 1024, TailBytes: 100})
	bytesOnly.Push(lines(2000))
	sum = bytesOnly.Dump("")
	tailStart := strings.LastIndex(sum.Output, "elided")
	if tailStart < 0 {
		t.Fatalf("no elision marker: %q", sum.Output[:min(200, len(sum.Output))])
	}
	if tail := sum.Output[tailStart:]; len(tail) > 100+64 {
		t.Fatalf("tail window is %d bytes, want at most about 100", len(tail))
	}
}

// upstream: tools/streaming-output.ts (7739966d35): a multi-byte char that
// does not fit the head window closes it, so later bytes never land ahead of
// bytes already in the tail.
func TestV1988_HeadWindowStaysClosedAfterAMultiByteCharOverflowsIt(t *testing.T) {
	sink := NewOutputSink(OutputSinkOptions{SpillThreshold: 64, HeadBytes: 4})
	for _, chunk := range []string{"abc", "é", "Z", "tail"} {
		sink.Push(chunk)
	}
	if out := sink.Dump("").Output; out != "abcéZtail" {
		t.Fatalf("output order changed around the head window: %q", out)
	}
}

// v19.8.8 dropped the nohup/`&` interceptor rule and bash's `async`, so the
// model is free to write `cmd &`. Whatever the path the call takes, it must
// return once the foreground part is done (not hang on the pipe the child
// inherited), and the child, `nohup` included, must be stopped when the
// session ends.
func TestV1988_AmpersandChildDoesNotHoldTheCallAndIsStoppedAtSessionEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX process-group test")
	}
	for _, tc := range []struct {
		name    string
		window  bool
		command string
	}{
		{"direct, plain", false, `sleep 45 & echo $! > %s; echo started`},
		{"direct, nohup", false, `nohup sleep 45 & echo $! > %s; echo started`},
		{"foreground window, plain", true, `sleep 45 & echo $! > %s; echo started`},
		{"foreground window, nohup", true, `nohup sleep 45 & echo $! > %s; echo started`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool, dir := newTestTool(t, func(cfg *Config) {
				cfg.AutoBackgroundEnabled = tc.window
				cfg.AutoBackgroundThreshold = 20 * time.Second
			})
			pidFile := filepath.Join(dir, "amp.pid")
			start := time.Now()
			res, err := runTool(t, tool, map[string]any{"command": fmt.Sprintf(tc.command, singleQuotePosix(pidFile)), "cwd": dir})
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := os.ReadFile(pidFile)
			pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
			if pid <= 0 {
				t.Fatalf("no child pid; result %q", res.Content)
			}
			t.Cleanup(func() { forceKillPID(pid) })
			if took := time.Since(start); took > 10*time.Second {
				t.Fatalf("the call was held %s by its background child: %q", took, res.Content)
			}
			if !strings.Contains(res.Content, "started") || strings.Contains(res.Content, "backgrounded as") {
				t.Fatalf("unexpected result: %q", res.Content)
			}
			if !isProcessAlive(pid) {
				t.Fatalf("the background child was killed when the call returned")
			}
			tool.runtime.DisposeSession("default")
			deadline := time.Now().Add(15 * time.Second)
			for time.Now().Before(deadline) && isProcessAlive(pid) {
				time.Sleep(25 * time.Millisecond)
			}
			if isProcessAlive(pid) {
				t.Fatalf("background child %d survived the end of the session", pid)
			}
		})
	}
}
