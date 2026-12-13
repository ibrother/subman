package xray

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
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

	rel1 := vt.GetLatestRelease(context.Background())
	rel2 := vt.GetLatestRelease(context.Background())
	if rel1.Version != "v26.3.1" || rel2.Version != "v26.3.1" || hits != 1 {
		t.Fatalf("expected cached v26.3.1 with 1 hit, got rel1=%+v hits=%d", rel1, hits)
	}
}
