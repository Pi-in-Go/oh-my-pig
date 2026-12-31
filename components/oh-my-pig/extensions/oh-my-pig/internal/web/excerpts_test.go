package web

import (
	"strings"
	"testing"
)

func TestLinkFullExcerptsSpillsOnlyShortenedSources(t *testing.T) {
	long := strings.Repeat("alpha\nbeta\n", 60)
	short := "tiny"
	details := SearchResultDetails{Response: SearchResponse{Sources: []SearchSource{
		{Title: "Long One", URL: "https://example.com/long", Snippet: long},
		{Title: "Short", URL: "https://example.com/short", Snippet: short},
	}}}
	var spilled string
	out := linkFullExcerpts("base text", details, func(data []byte) (string, error) {
		spilled = string(data)
		return "local://0.log", nil
	})
	if out == "base text" {
		t.Fatal("expected a full-excerpts pointer for the shortened source")
	}
	if !strings.Contains(out, "Full excerpts, no fetch needed:") || !strings.Contains(out, "[1] local://0.log:2-121:raw") {
		t.Fatalf("missing pointer in:\n%s", out)
	}
	if !strings.Contains(spilled, "[1] Long One https://example.com/long\n"+long) {
		t.Fatalf("spill missing header/excerpt:\n%s", spilled)
	}
	if strings.Contains(spilled, "tiny") {
		t.Fatalf("short source must not be spilled:\n%s", spilled)
	}
}

func TestLinkFullExcerptsNoopsWithoutLongSnippetOrSaver(t *testing.T) {
	details := SearchResultDetails{Response: SearchResponse{Sources: []SearchSource{
		{Title: "Short", URL: "https://example.com/short", Snippet: "small"},
	}}}
	called := false
	save := func([]byte) (string, error) { called = true; return "local://0.log", nil }
	if got := linkFullExcerpts("base", details, save); got != "base" || called {
		t.Fatalf("no shortened source should not spill: got %q called=%v", got, called)
	}
	long := strings.Repeat("x", 300)
	details.Response.Sources[0].Snippet = long
	if got := linkFullExcerpts("base", details, nil); got != "base" {
		t.Fatalf("nil saver must leave text unchanged, got %q", got)
	}
}
