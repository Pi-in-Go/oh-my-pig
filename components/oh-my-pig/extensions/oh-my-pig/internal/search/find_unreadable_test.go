package search

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/urls"
)

func TestFindErrorsOnUnreadableExplicitFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod 000 is POSIX-only")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can read chmod 000 files")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.go")
	writeFile(t, path, "package main\nfunc retryBudget() int { return 1 }\n")
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })

	judge := funcFindJudge{fn: func(_ context.Context, req judgeRequest) (judgeResponse, error) {
		ans := map[string]float64{}
		for _, k := range req.QuestionKeys {
			ans[k] = 0.9
		}
		return judgeResponse{Answers: ans}, nil
	}}
	_, err := runFindWithJudge(context.Background(), dir, urls.Context{Cwd: dir}, judge, findDefaultThreshold, findTimeout, nil, map[string]any{
		"query": "retry budget",
		"path":  "secret.go",
	})
	if err == nil || !strings.Contains(err.Error(), "find cannot judge the whole explicit file:") {
		t.Fatalf("find on unreadable explicit file err = %v, want explicit-file error", err)
	}
}
