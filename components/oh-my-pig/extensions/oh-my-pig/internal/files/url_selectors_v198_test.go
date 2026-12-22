package files

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/hashline"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/web"
)

// upstream: packages/coding-agent/test/tools/fetch-url-selectors.test.ts (omp 93d11cca87)
func TestURLSelectorsApplyToTheFetchedPage(t *testing.T) {
	var requested []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = append(requested, r.URL.Path)
		switch r.URL.Path {
		case "/doc.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("l1\nl2\nl3\nl4\nl5\nl6\nl7\nl8\nl9\nl10\n"))
		default:
			http.Error(w, "gone", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	prev := urlFetcher
	urlFetcher = func(ctx context.Context, rawURL string, raw bool) (string, error) { return web.Fetch(ctx, rawURL, raw) }
	defer func() { urlFetcher = prev }()
	read := func(path string) string {
		t.Helper()
		requested = nil
		res, err := executeRead(hashline.NewStore(), t.TempDir(), path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return res.Content
	}

	// A comma list that repeats the colon is one range list, not part of the URL.
	got := read(srv.URL + "/doc.txt:raw:2-3,:8-9")
	if len(requested) != 1 || requested[0] != "/doc.txt" {
		t.Fatalf("requested %v, want only /doc.txt", requested)
	}
	for _, want := range []string{"l2", "l3", "l8", "l9"} {
		if !strings.Contains(got, want) {
			t.Fatalf("folded list lacks %s: %q", want, got)
		}
	}
	if strings.Contains(got, "l5") {
		t.Fatalf("folded list shows unselected lines: %q", got)
	}

	// A failed ranged read shows the URL, method and HTTP status, never the
	// selector-suffixed URL and never a range error against an empty body.
	got = read(srv.URL + "/missing.txt:5-10")
	if len(requested) != 1 || requested[0] != "/missing.txt" {
		t.Fatalf("requested %v, want only /missing.txt", requested)
	}
	for _, want := range []string{"URL: " + srv.URL + "/missing.txt", "Method: failed", "HTTP 404"} {
		if !strings.Contains(got, want) {
			t.Fatalf("failed ranged read lacks %q: %q", want, got)
		}
	}
	if strings.Contains(got, "beyond end") {
		t.Fatalf("failed ranged read reports a range error: %q", got)
	}
}
