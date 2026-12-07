package ompsession

import "testing"

func TestCacheInvalidationAndServedModelMarkers(t *testing.T) {
	if rep, hit := CheckCacheInvalidation(4096, 1024, 2048, 512); !hit || rep != 2560 {
		t.Fatalf("expected cache invalidation (2560), got hit=%v rep=%d", hit, rep)
	}
	if _, hit := CheckCacheInvalidation(1000, 100, 3000, 500); hit {
		t.Fatalf("expected no invalidation when prevCacheRead < 2048")
	}
	if _, hit := CheckCacheInvalidation(4096, 3000, 2048, 512); hit {
		t.Fatalf("expected no invalidation when curCacheRead*2 >= prevCacheRead")
	}

	if !CheckServedModelMismatch("anthropic/claude-sonnet-4-5", "claude-haiku-4-5") {
		t.Fatalf("expected mismatch between sonnet and haiku")
	}
	if CheckServedModelMismatch("anthropic/claude-sonnet-4-5", "claude-sonnet-4-5-20250929") {
		t.Fatalf("expected dated snapshot of same model not to be flagged as mismatch")
	}
	if CheckServedModelMismatch("gpt-5", "gpt-5") {
		t.Fatalf("expected identical model not to mismatch")
	}
}
