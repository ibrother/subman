package xrayapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseXrayVersionOutput(t *testing.T) {
	sample := "Xray 26.2.6 (Xray, Penetrates Everything.) a1b2c3d (go1.27.5 linux/amd64)\nA unified platform for anti-censorship.\n"
	if got := ParseXrayVersionOutput(sample); got != "v26.2.6" {
		t.Fatalf("expected v26.2.6, got %q", got)
	}
	if got := ParseXrayVersionOutput("unrelated text"); got != "" {
		t.Fatalf("expected empty version, got %q", got)
	}
}

func TestVersionTrackerLatestReleaseCache(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v26.3.1","html_url":"https://github.com/XTLS/Xray-core/releases/tag/v26.3.1","published_at":"2026-12-01T00:00:00Z"}`))
	}))
	defer srv.Close()

	vt := NewVersionTracker("")
	vt.releaseURL = srv.URL

	rel1 := vt.getLatestRelease(context.Background())
	rel2 := vt.getLatestRelease(context.Background())
	if rel1.Version != "v26.3.1" || rel2.Version != "v26.3.1" || hits != 1 {
		t.Fatalf("expected cached v26.3.1 with 1 hit, got rel1=%+v hits=%d", rel1, hits)
	}
}

func TestVersionTrackerAsyncSWRAndNegativeLocalCache(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(40 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v26.11.9","html_url":"https://github.com/XTLS/Xray-core/releases/tag/v26.11.9"}`))
	}))
	defer srv.Close()

	vt := NewVersionTracker("/nonexistent/path/to/xray-bin")
	vt.releaseURL = srv.URL

	// Async SWR call must return immediately without blocking on HTTP.
	start := time.Now()
	_ = vt.GetLatestReleaseAsync()
	if time.Since(start) > 25*time.Millisecond {
		t.Fatalf("expected non-blocking GetLatestReleaseAsync, took %v", time.Since(start))
	}

	// Wait for background refresh to populate cache.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := vt.GetLatestReleaseAsync(); got.Version == "v26.11.9" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := vt.GetLatestReleaseAsync(); got.Version != "v26.11.9" || hits.Load() != 1 {
		t.Fatalf("expected warmed SWR cache v26.11.9 with 1 hit, got %+v hits=%d", got, hits.Load())
	}

	// Negative local binary detection should be cached without failing or hanging.
	v1, n1 := vt.DetectLocalVersion(context.Background())
	v2, n2 := vt.DetectLocalVersion(context.Background())
	if v1 != "" || v2 != "" || n1 == "" || n1 != n2 {
		t.Fatalf("expected cached negative local xray result, got (%q,%q) (%q,%q)", v1, n1, v2, n2)
	}
}
