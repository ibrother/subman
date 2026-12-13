package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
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
		SubURL string `json:"sub_url"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &meResp)
	if meResp.User.Role != "user" || meResp.SubURL == "" {
		t.Fatalf("unexpected alice /api/me: %+v", meResp)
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

	type keyResp struct {
		Key struct {
			ID               int64  `json:"id"`
			Label            string `json:"label"`
			FetchTokenPrefix string `json:"fetch_token_prefix"`
			HasFetchToken    bool   `json:"has_fetch_token"`
		} `json:"key"`
		DeviceToken     string `json:"device_token"`
		ProviderSnippet string `json:"provider_snippet"`
	}
	deviceCreds := map[string]keyResp{}
	for label, pub := range map[string]string{"MacBook": pq1.Recipient().String(), "iPhone": pq2.Recipient().String()} {
		body := `{"label":"` + label + `","public_key":"` + pub + `"}`
		req = httptest.NewRequest(http.MethodPost, "/api/me/keys", strings.NewReader(body))
		req.Header.Set("X-Dev-User-Email", "alice@example.com")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("add PQ key %s: %d %s", label, rec.Code, rec.Body.String())
		}
		var kr keyResp
		if err := json.Unmarshal(rec.Body.Bytes(), &kr); err != nil {
			t.Fatalf("decode add key response: %v", err)
		}
		if !strings.HasPrefix(kr.DeviceToken, "smk_") || !kr.Key.HasFetchToken || !strings.Contains(kr.ProviderSnippet, kr.DeviceToken) {
			t.Fatalf("unexpected key credential response for %s: %+v", label, kr)
		}
		deviceCreds[label] = kr
	}

	// 5. Security hardening: leaked URL alone, wrong UA, or wrong Bearer token MUST return opaque empty 404.
	rejectCases := []struct {
		name string
		ua   string
		auth string
	}{
		{"no headers (plain curl/browser)", "", ""},
		{"browser UA without auth", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", ""},
		{"allowed UA without auth", "mihomo/subman", ""},
		{"valid auth with browser UA", "Mozilla/5.0 (Windows NT 10.0; Win64; x64)", "Bearer " + deviceCreds["iPhone"].DeviceToken},
		{"allowed UA with wrong auth", "mihomo/subman", "Bearer smk_wrongtoken0000000000000000000000000"},
	}
	for _, tc := range rejectCases {
		req = httptest.NewRequest(http.MethodGet, subPath, nil)
		if tc.ua != "" {
			req.Header.Set("User-Agent", tc.ua)
		}
		if tc.auth != "" {
			req.Header.Set("Authorization", tc.auth)
		}
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound || rec.Body.Len() != 0 {
			t.Fatalf("reject case %q: expected empty 404, got %d %q", tc.name, rec.Code, rec.Body.String())
		}
	}

	// 5b. Valid UA + iPhone device token -> 200 OK, NO Subscription-Userinfo, decrypts ONLY with iPhone key (pq2).
	req = httptest.NewRequest(http.MethodGet, subPath, nil)
	req.Header.Set("User-Agent", "mihomo/subman")
	req.Header.Set("Authorization", "Bearer "+deviceCreds["iPhone"].DeviceToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET sub with valid device token: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Subscription-Userinfo") != "" {
		t.Fatalf("unexpected Subscription-Userinfo header!")
	}
	// Must NOT decrypt with MacBook key (pq1): proves strict single-device encryption.
	if _, err := age.Decrypt(armor.NewReader(bytes.NewReader(rec.Body.Bytes())), pq1); err == nil {
		t.Fatalf("expected single-device ciphertext to fail decryption with MacBook key pq1")
	}
	r, err := age.Decrypt(armor.NewReader(bytes.NewReader(rec.Body.Bytes())), pq2)
	if err != nil {
		t.Fatalf("decrypt sub with iPhone key pq2: %v", err)
	}
	plain, _ := io.ReadAll(r)
	if !strings.Contains(string(plain), meResp.User.XrayUUID) || !strings.Contains(string(plain), "proxies:") {
		t.Fatalf("unexpected decrypted YAML: %s", string(plain))
	}

	// 5c. Rotate iPhone device token -> old token immediately returns empty 404, new token returns 200.
	rotatePath := "/api/me/keys/" + strings.TrimSpace(jsonInt(deviceCreds["iPhone"].Key.ID)) + "/rotate-token"
	req = httptest.NewRequest(http.MethodPost, rotatePath, nil)
	req.Header.Set("X-Dev-User-Email", "alice@example.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate device token: %d %s", rec.Code, rec.Body.String())
	}
	var rotated keyResp
	if err := json.Unmarshal(rec.Body.Bytes(), &rotated); err != nil || rotated.DeviceToken == "" || rotated.DeviceToken == deviceCreds["iPhone"].DeviceToken {
		t.Fatalf("unexpected rotated token: %+v err=%v", rotated, err)
	}

	req = httptest.NewRequest(http.MethodGet, subPath, nil)
	req.Header.Set("User-Agent", "mihomo/subman")
	req.Header.Set("Authorization", "Bearer "+deviceCreds["iPhone"].DeviceToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound || rec.Body.Len() != 0 {
		t.Fatalf("expected old rotated device token to return empty 404, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, subPath, nil)
	req.Header.Set("User-Agent", "clash.meta/1.19")
	req.Header.Set("Authorization", "Bearer "+rotated.DeviceToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected new rotated device token to succeed, got %d", rec.Code)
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

	// 7. Internal resync rejects non-loopback and wrong secret, allows loopback + right secret.
	req = httptest.NewRequest(http.MethodPost, "/internal/resync", nil)
	req.RemoteAddr = "203.0.113.5:12345"
	req.Header.Set("X-Internal-Secret", "hook-secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for non-loopback internal hook, got %d", rec.Code)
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

func jsonInt(v int64) string {
	return strconv.FormatInt(v, 10)
}
