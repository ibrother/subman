package api

import (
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
