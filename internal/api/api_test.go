package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"filippo.io/age/armor"

	"subman/internal/config"
	"subman/internal/db"
	"subman/internal/xray"
)

func setupTestAPI(t *testing.T) (*Server, *db.Store) {
	t.Helper()
	st, err := db.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	_ = st.EnsureDefaultServer(context.Background(), "127.0.0.1:19999")

	cfg := config.Default()
	cfg.AdminEmails = []string{"boss@example.com"}
	cfg.DevAuthEmail = "boss@example.com"
	cfg.BaseURL = "https://panel.example.com"
	cfg.SubCFClientID = "testclient.access"
	cfg.SubCFClientSecret = "testsecretvalue"
	cfg.UUIDResetCooldown = 10 * time.Second
	cfg.InternalResyncSecret = "hook-secret"

	mgr := xray.NewManager(st, time.Minute, time.Minute, nil)
	t.Cleanup(mgr.Close)

	srv := NewServer(cfg, st, mgr, nil, BuildInfo{Version: "0.1.3-test", Commit: "abc1234"}, nil)
	return srv, st
}

func TestUserAdminAndEncryptedSubFlow(t *testing.T) {
	srv, _ := setupTestAPI(t)
	h := srv.Handler()

	// 1. Seed admin JIT login & create node.
	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/me admin: %d %s", rec.Code, rec.Body.String())
	}

	nodeBody := `{
		"name": "JP-Reality",
		"mihomo_yaml_template": "name: JP-Reality\ntype: vless\nserver: jp.example.com\nport: 443\nuuid: {{UUID}}",
		"sort_order": 1,
		"enabled": true
	}`
	req = httptest.NewRequest(http.MethodPost, "/api/admin/nodes", strings.NewReader(nodeBody))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/admin/nodes: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Normal user JIT login via X-Dev-User-Email header.
	req = httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req.Header.Set("X-Dev-User-Email", "alice@example.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/me alice: %d %s", rec.Code, rec.Body.String())
	}
	var meResp struct {
		User struct {
			ID       int64  `json:"id"`
			Role     string `json:"role"`
			XrayUUID string `json:"xray_uuid"`
		} `json:"user"`
		SubURL                   string `json:"sub_url"`
		SubCFServiceTokenEnabled bool   `json:"sub_cf_service_token_enabled"`
		ProviderSnippet          string `json:"provider_snippet"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &meResp)
	if meResp.User.Role != "user" || meResp.SubURL == "" || !meResp.SubCFServiceTokenEnabled {
		t.Fatalf("unexpected alice /api/me: %+v", meResp)
	}
	if !strings.Contains(meResp.ProviderSnippet, "CF-Access-Client-Id") || !strings.Contains(meResp.ProviderSnippet, "testclient.access") {
		t.Fatalf("expected CF Service Token auto-filled in provider_snippet, got:\n%s", meResp.ProviderSnippet)
	}

	// Normal user forbidden on admin API.
	req = httptest.NewRequest(http.MethodGet, "/api/admin/overview", nil)
	req.Header.Set("X-Dev-User-Email", "alice@example.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin, got %d", rec.Code)
	}

	// 3. Before adding PQ key, subscription MUST return opaque 404 (never plaintext).
	subPath := strings.TrimPrefix(meResp.SubURL, "https://panel.example.com")
	req = httptest.NewRequest(http.MethodGet, subPath, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound || rec.Body.Len() != 0 {
		t.Fatalf("expected empty 404 before key bound, got %d %q", rec.Code, rec.Body.String())
	}

	// 4. Reject secret key & classical key; accept two PQ device keys.
	pq1, _ := age.GenerateHybridIdentity()
	pq2, _ := age.GenerateHybridIdentity()
	xKey, _ := age.GenerateX25519Identity()

	badPayloads := []string{
		`{"label":"oops","public_key":"` + pq1.String() + `"}`,
		`{"label":"old","public_key":"` + xKey.Recipient().String() + `"}`,
	}
	for _, bp := range badPayloads {
		req = httptest.NewRequest(http.MethodPost, "/api/me/keys", strings.NewReader(bp))
		req.Header.Set("X-Dev-User-Email", "alice@example.com")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid/secret key, got %d %s", rec.Code, rec.Body.String())
		}
	}

	for label, pub := range map[string]string{"MacBook": pq1.Recipient().String(), "iPhone": pq2.Recipient().String()} {
		body := `{"label":"` + label + `","public_key":"` + pub + `"}`
		req = httptest.NewRequest(http.MethodPost, "/api/me/keys", strings.NewReader(body))
		req.Header.Set("X-Dev-User-Email", "alice@example.com")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("add PQ key %s: %d %s", label, rec.Code, rec.Body.String())
		}
	}

	// 5. Fetch encrypted subscription: NO Subscription-Userinfo header, decrypts with BOTH bound PQ device keys.
	req = httptest.NewRequest(http.MethodGet, subPath, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET sub: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Subscription-Userinfo") != "" {
		t.Fatalf("unexpected Subscription-Userinfo header!")
	}
	for name, id := range map[string]*age.HybridIdentity{"MacBook": pq1, "iPhone": pq2} {
		r, err := age.Decrypt(armor.NewReader(bytes.NewReader(rec.Body.Bytes())), id)
		if err != nil {
			t.Fatalf("decrypt sub with %s: %v", name, err)
		}
		plain, _ := io.ReadAll(r)
		if !strings.Contains(string(plain), meResp.User.XrayUUID) || !strings.Contains(string(plain), "proxies:") {
			t.Fatalf("unexpected decrypted YAML for %s: %s", name, string(plain))
		}
	}

	// Admin online users endpoint returns 200 for admin and 403 for normal user.
	req = httptest.NewRequest(http.MethodGet, "/api/admin/online", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/admin/online admin: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/admin/online", nil)
	req.Header.Set("X-Dev-User-Email", "alice@example.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("GET /api/admin/online non-admin expected 403, got %d", rec.Code)
	}

	// 6. Seed admin cannot be disabled or demoted.
	req = httptest.NewRequest(http.MethodPost, "/api/admin/users/1/toggle", strings.NewReader(`{"enabled":false}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 protecting seed admin disable, got %d", rec.Code)
	}

	// 7. Internal resync rejects non-loopback, proxied/CF Tunnel requests, and wrong secret; allows direct loopback + right secret.
	req = httptest.NewRequest(http.MethodPost, "/internal/resync", nil)
	req.RemoteAddr = "203.0.113.5:12345"
	req.Header.Set("X-Internal-Secret", "hook-secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for non-loopback internal hook, got %d", rec.Code)
	}

	for _, hdr := range [][2]string{
		{"Cf-Ray", "89abcdef01234567-LAX"},
		{"CF-Connecting-IP", "203.0.113.9"},
		{"X-Forwarded-For", "203.0.113.9"},
	} {
		req = httptest.NewRequest(http.MethodPost, "/internal/resync", nil)
		req.RemoteAddr = "127.0.0.1:43210"
		req.Header.Set("X-Internal-Secret", "hook-secret")
		req.Header.Set(hdr[0], hdr[1])
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for proxied internal hook (%s), got %d", hdr[0], rec.Code)
		}
	}

	req = httptest.NewRequest(http.MethodPost, "/internal/resync", nil)
	req.RemoteAddr = "127.0.0.1:43210"
	req.Header.Set("X-Internal-Secret", "hook-secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for loopback internal hook, got %d", rec.Code)
	}
}

func TestAdminOnlineSSEStream(t *testing.T) {
	srv, _ := setupTestAPI(t)
	defer srv.Close()

	// Replace hub fetch with a fast deterministic mock so test doesn't wait on fake gRPC dial.
	srv.onlineHub = newOnlineHub(func(ctx context.Context) xray.OnlineSnapshot {
		return xray.OnlineSnapshot{
			Timestamp: time.Now().UTC(),
			Users: []xray.OnlineUser{
				{
					UserID:      2,
					Email:       "alice@example.com",
					OnlineCount: 1,
					IPs: []xray.OnlineIP{
						{IP: "203.0.113.10", ServerID: 1, ServerName: "local", LastSeenAt: time.Now().Unix()},
					},
				},
			},
		}
	}, 50*time.Millisecond)

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Non-admin MUST receive 403 Forbidden.
	reqNonAdmin, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/admin/online/stream", nil)
	reqNonAdmin.Header.Set("X-Dev-User-Email", "alice@example.com")
	respNonAdmin, err := http.DefaultClient.Do(reqNonAdmin)
	if err != nil {
		t.Fatalf("non-admin stream request: %v", err)
	}
	_ = respNonAdmin.Body.Close()
	if respNonAdmin.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin SSE stream, got %d", respNonAdmin.StatusCode)
	}

	// 2. Admin receives live SSE stream with initial online snapshot event.
	streamCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	reqAdmin, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, ts.URL+"/api/admin/online/stream", nil)
	resp, err := http.DefaultClient.Do(reqAdmin)
	if err != nil {
		t.Fatalf("admin stream request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for admin SSE stream, got %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("expected text/event-stream content-type, got %q", ct)
	}

	scanner := bufio.NewScanner(resp.Body)
	var gotEvent, gotData string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event: ") {
			gotEvent = strings.TrimPrefix(line, "event: ")
		} else if strings.HasPrefix(line, "data: ") {
			gotData = strings.TrimPrefix(line, "data: ")
			break
		}
	}
	if gotEvent != "online" || !strings.Contains(gotData, "203.0.113.10") || !strings.Contains(gotData, "alice@example.com") {
		t.Fatalf("unexpected SSE event=%q data=%q", gotEvent, gotData)
	}

	// 3. Cancel client stream and confirm hub drops subscriber count back to 0 (no goroutine leak).
	cancel()
	_ = resp.Body.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if srv.onlineHub.subscriberCount() == 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("expected subscriberCount to return to 0 after disconnect, got %d", srv.onlineHub.subscriberCount())
}
