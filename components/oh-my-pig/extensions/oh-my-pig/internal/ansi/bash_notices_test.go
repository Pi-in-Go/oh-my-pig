package ansi

import "testing"

// The bash card hides the notices meant for the model. omp v19.8.8 changed
// their wording; a session written before it still holds the old one.
func TestBashNoticesOldAndNewAreStripped(t *testing.T) {
	bg := map[string]any{"async": map[string]any{"state": "running", "jobId": "bash-3"}}
	for name, tc := range map[string]struct {
		raw      string
		details  map[string]any
		artifact string
	}{
		"new exit and took": {
			raw:     "boom\n\n[took 1.45s]\n\n[exit code 2]",
			details: map[string]any{"exitCode": 2, "wallTimeMs": 1450.0, "wallTimeNoticeEmitted": true},
		},
		"old exit and wall time": {
			raw:     "boom\n\nWall time: 1.45 seconds\n\nCommand exited with code 2",
			details: map[string]any{"exitCode": 2, "wallTimeMs": 1450.0, "wallTimeNoticeEmitted": true},
		},
		"new artifact, took, exit": {
			raw:      "boom\n\n[raw output: local://7.log]\n\n[took 1.45s]\n\n[exit code 2]",
			details:  map[string]any{"exitCode": 2, "wallTimeMs": 1450.0},
			artifact: "7",
		},
		"new timeout": {
			raw:     "boom\n\n[timed out after 5s]",
			details: map[string]any{"timedOut": true},
		},
		"new timeout without a deadline": {
			raw:     "boom\n\n[timed out]",
			details: map[string]any{"timedOut": true},
		},
		"old timeout": {
			raw:     "boom\n\n[Command timed out after 5 seconds]",
			details: map[string]any{"timedOut": true},
		},
		"new background": {
			raw:     "boom\n\n[backgrounded as bash-3, no deadline; result arrives as follow-up; never poll]",
			details: bg,
		},
		"new background with a reason": {
			raw:     "boom\n\n[backgrounded as bash-3 (still running after 60s), deadline 300s total; result arrives as follow-up; never poll]",
			details: bg,
		},
		"old background": {
			raw:     "boom\n\nBackgrounded as job bash-3; result arrives as a follow-up",
			details: bg,
		},
	} {
		if got, _ := stripBashNotices(tc.raw, tc.details); got != "boom" {
			t.Errorf("%s: terminal card keeps %q", name, got)
		}
		got, artifact := nvStripBashNotices(tc.raw, tc.details)
		if got != "boom" {
			t.Errorf("%s: native card keeps %q", name, got)
		}
		if tc.artifact != "" && artifact != tc.artifact {
			t.Errorf("%s: native artifact = %q, want %q", name, artifact, tc.artifact)
		}
	}

	// Another job's notice and plain output that only looks like a notice stay.
	other := "boom\n\n[backgrounded as bash-9, no deadline; result arrives as follow-up; never poll]"
	if got, _ := stripBashNotices(other, bg); got != other {
		t.Errorf("another job's notice was stripped: %q", got)
	}
	if got, _ := stripBashNotices("the [exit code 2] line\nboom", map[string]any{"exitCode": 2}); got != "the [exit code 2] line\nboom" {
		t.Errorf("output was eaten: %q", got)
	}
}
