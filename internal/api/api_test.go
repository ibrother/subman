package api

import (
	"bufio"
	"bytes"
	"context"
	json "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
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
	srv, st := setupTestAPI(t)
	h := srv.Handler()
	ctx := context.Background()

	// Seed two persisted enabled inbounds on default local server: vless-up & vless-down.
	servers, err := st.ListServers(ctx)
	if err != nil || len(servers) != 1 {
		t.Fatalf("list servers: %+v err=%v", servers, err)
	}
	persisted, err := st.SyncDiscoveredInbounds(ctx, servers[0].ID, []db.DiscoveredInboundInput{
		{Tag: "vless-up", Protocol: "vless"},
		{Tag: "vless-down", Protocol: "vless"},
	})
	if err != nil || len(persisted) != 2 {
		t.Fatalf("seed inbounds: %+v err=%v", persisted, err)
	}
	ibByTag := map[string]db.ServerInbound{}
	for _, ib := range persisted {
		ibByTag[ib.InboundTag] = ib
	}
	upIB, err := st.UpdateServerInbound(ctx, ibByTag["vless-up"].ID, "xtls-rprx-vision", true, nil)
	if err != nil {
		t.Fatalf("enable vless-up: %v", err)
	}
	downIB, err := st.UpdateServerInbound(ctx, ibByTag["vless-down"].ID, "", true, nil)
	if err != nil {
		t.Fatalf("enable vless-down: %v", err)
	}

	// 1. Seed admin JIT login & test node creation validation + single/split inbound dependencies.
	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/me admin: %d %s", rec.Code, rec.Body.String())
	}

	// Reject node template with empty inbound_ids.
	badNodeBody := `{
		"name": "Missing-Deps",
		"mihomo_yaml_template": "name: Missing-Deps\ntype: vless\nserver: jp.example.com\nport: 443\nuuid: {{UUID}}",
		"sort_order": 1,
		"enabled": true,
		"auto_bind_new_users": false,
		"inbound_ids": []
	}`
	req = httptest.NewRequest(http.MethodPost, "/api/admin/nodes", strings.NewReader(badNodeBody))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when inbound_ids empty, got %d %s", rec.Code, rec.Body.String())
	}

	// Create single-inbound template (auto_bind=true, JP-Reality -> vless-up) and split template (auto_bind=false, JP-Split -> vless-up + vless-down).
	singleBody := fmt.Sprintf(`{
		"name": "JP-Reality",
		"mihomo_yaml_template": "name: JP-Reality\ntype: vless\nserver: jp.example.com\nport: 443\nuuid: {{UUID}}",
		"sort_order": 1,
		"enabled": true,
		"auto_bind_new_users": true,
		"inbound_ids": [%d]
	}`, upIB.ID)
	req = httptest.NewRequest(http.MethodPost, "/api/admin/nodes", strings.NewReader(singleBody))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/admin/nodes single: %d %s", rec.Code, rec.Body.String())
	}
	var singleNode db.Node
	_ = json.Unmarshal(rec.Body.Bytes(), &singleNode)

	splitBody := fmt.Sprintf(`{
		"name": "JP-Split",
		"mihomo_yaml_template": "name: JP-Split\ntype: vless\nserver: jp.example.com\nport: 8443\nuuid: {{UUID}}",
		"sort_order": 2,
		"enabled": true,
		"auto_bind_new_users": false,
		"inbound_ids": [%d, %d]
	}`, upIB.ID, downIB.ID)
	req = httptest.NewRequest(http.MethodPost, "/api/admin/nodes", strings.NewReader(splitBody))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/admin/nodes split: %d %s", rec.Code, rec.Body.String())
	}
	var splitNode db.Node
	_ = json.Unmarshal(rec.Body.Bytes(), &splitNode)

	// 2. Normal user JIT login via X-Dev-User-Email header.
	// Auto-bind AND gate binds Alice ONLY to vless-up -> enabled_nodes contains ONLY JP-Reality (NOT JP-Split).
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
		EnabledNodes             []struct {
			Name string `json:"name"`
		} `json:"enabled_nodes"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &meResp)
	if meResp.User.Role != "user" || meResp.SubURL == "" || !meResp.SubCFServiceTokenEnabled {
		t.Fatalf("unexpected alice /api/me: %+v", meResp)
	}
	if len(meResp.EnabledNodes) != 1 || meResp.EnabledNodes[0].Name != "JP-Reality" {
		t.Fatalf("expected only JP-Reality auto-accessible on JIT, got %+v", meResp.EnabledNodes)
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
	//nolint:staticcheck // intentionally generates legacy X25519 key to verify PQ-only rejection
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
		text := string(plain)
		if !strings.Contains(text, meResp.User.XrayUUID) || !strings.Contains(text, "JP-Reality") || strings.Contains(text, "JP-Split") {
			t.Fatalf("unexpected decrypted YAML for %s (should have JP-Reality only): %s", name, text)
		}
	}

	// 5.5. Admin binds Alice to BOTH JP-Reality + JP-Split -> JP-Split now renders in encrypted subscription.
	bindBody := fmt.Sprintf(`{"node_ids":[%d,%d]}`, singleNode.ID, splitNode.ID)
	req = httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/admin/users/%d/nodes", meResp.User.ID), strings.NewReader(bindBody))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/admin/users/%d/nodes: %d %s", meResp.User.ID, rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, subPath, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET sub after binding splitNode: %d", rec.Code)
	}
	decReader, err := age.Decrypt(armor.NewReader(bytes.NewReader(rec.Body.Bytes())), pq1)
	if err != nil {
		t.Fatalf("decrypt sub after binding splitNode: %v", err)
	}
	plainBoth, _ := io.ReadAll(decReader)
	if !strings.Contains(string(plainBoth), "JP-Reality") || !strings.Contains(string(plainBoth), "JP-Split") {
		t.Fatalf("expected both JP-Reality and JP-Split after binding both templates, got:\n%s", string(plainBoth))
	}

	// 5.55. Delayed unbind of JP-Split: subscription drops JP-Split immediately, downIB enters 30m grace, shared upIB is kept!
	delayedUnbindBody := fmt.Sprintf(`{"node_ids":[%d],"revoke_mode":"delayed","delay_minutes":30}`, singleNode.ID)
	req = httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/admin/users/%d/nodes", meResp.User.ID), strings.NewReader(delayedUnbindBody))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT delayed unbind: %d %s", rec.Code, rec.Body.String())
	}
	var unbindResp struct {
		DelayedInboundIDs    []int64               `json:"delayed_inbound_ids"`
		KeptSharedInboundIDs []int64               `json:"kept_shared_inbound_ids"`
		PendingGraceInbounds []db.UserInboundGrace `json:"pending_grace_inbounds"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &unbindResp)
	if len(unbindResp.DelayedInboundIDs) != 1 || unbindResp.DelayedInboundIDs[0] != downIB.ID ||
		len(unbindResp.KeptSharedInboundIDs) != 1 || unbindResp.KeptSharedInboundIDs[0] != upIB.ID ||
		len(unbindResp.PendingGraceInbounds) != 1 {
		t.Fatalf("unexpected delayed unbind response: %+v", unbindResp)
	}
	// Clear grace immediately via DELETE /api/admin/users/{id}/grace-inbounds.
	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/admin/users/%d/grace-inbounds?inbound_id=%d", meResp.User.ID, downIB.ID), nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cleared":1`) {
		t.Fatalf("DELETE grace-inbounds: %d %s", rec.Code, rec.Body.String())
	}

	// 5.6. Bind all users to splitNode, verify batch unbind, then disable vless-down -> JP-Split disappears immediately.
	req = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/admin/nodes/%d/bind-all-users", splitNode.ID), nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST node bind-all-users: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/admin/inbounds/%d", downIB.ID), strings.NewReader(`{"flow":"","enabled":false}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/admin/inbounds/%d: %d %s", downIB.ID, rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, subPath, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	decReader, err = age.Decrypt(armor.NewReader(bytes.NewReader(rec.Body.Bytes())), pq1)
	if err != nil {
		t.Fatalf("decrypt sub after disabling downIB: %v", err)
	}
	plainAfterDisable, _ := io.ReadAll(decReader)
	if !strings.Contains(string(plainAfterDisable), "JP-Reality") || strings.Contains(string(plainAfterDisable), "JP-Split") {
		t.Fatalf("expected JP-Split hidden after disabling downIB, got:\n%s", string(plainAfterDisable))
	}

	// 5.7. Delete live inbound on enabled server is rejected (400); batch unbind node succeeds; create+delete server succeeds.
	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/admin/inbounds/%d", downIB.ID), nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 deleting live inbound on enabled server, got %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/admin/nodes/%d/unbind-users", splitNode.ID), strings.NewReader(`{"all":true,"revoke_mode":"immediate"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST node unbind-users: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, "/api/admin/servers", strings.NewReader(`{"name":"temp-jp","grpc_addr":"127.0.0.1:19998","enabled":false}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/admin/servers: %d %s", rec.Code, rec.Body.String())
	}
	var createdSv db.Server
	_ = json.Unmarshal(rec.Body.Bytes(), &createdSv)
	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/admin/servers/%d", createdSv.ID), nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/admin/servers/%d: %d %s", createdSv.ID, rec.Code, rec.Body.String())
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
		if after, ok := strings.CutPrefix(line, "event: "); ok {
			gotEvent = after
		} else if after, ok := strings.CutPrefix(line, "data: "); ok {
			gotData = after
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
		if srv.onlineHub.subscriberCount() == 0 && srv.events.adminSubscriberCount() == 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("expected subscriber counts to return to 0 after disconnect, got online=%d events=%d",
		srv.onlineHub.subscriberCount(), srv.events.adminSubscriberCount())
}

func TestMultiplexedAdminAndUserSSEStreams(t *testing.T) {
	srv, st := setupTestAPI(t)
	defer srv.Close()

	// Fast deterministic online hub so admin stream never dials fake gRPC.
	srv.onlineHub = newOnlineHub(func(ctx context.Context) xray.OnlineSnapshot {
		return xray.OnlineSnapshot{Timestamp: time.Now().UTC(), Users: []xray.OnlineUser{}}
	}, time.Hour)

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Provision Alice and Bob via /api/me first.
	for _, email := range []string{"alice@example.com", "bob@example.com"} {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/me", nil)
		req.Header.Set("X-Dev-User-Email", email)
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("provision %s: err=%v resp=%v", email, err, resp)
		}
		_ = resp.Body.Close()
	}
	alice, err := st.GetUserByEmail(context.Background(), "alice@example.com")
	if err != nil {
		t.Fatalf("get alice: %v", err)
	}
	bob, err := st.GetUserByEmail(context.Background(), "bob@example.com")
	if err != nil {
		t.Fatalf("get bob: %v", err)
	}

	readEvent := func(ctx context.Context, scanner *bufio.Scanner) (string, string) {
		type res struct {
			ev, data string
		}
		ch := make(chan res, 1)
		go func() {
			var ev, data string
			for scanner.Scan() {
				line := scanner.Text()
				if after, ok := strings.CutPrefix(line, "event: "); ok {
					ev = after
				} else if after, ok := strings.CutPrefix(line, "data: "); ok {
					data = after
					ch <- res{ev: ev, data: data}
					return
				}
			}
			ch <- res{}
		}()
		select {
		case r := <-ch:
			return r.ev, r.data
		case <-ctx.Done():
			return "", ""
		}
	}

	// 1. Connect Admin multiplexed SSE stream and Alice's /api/me/stream.
	streamCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	adminReq, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, ts.URL+"/api/admin/online/stream", nil)
	adminResp, err := http.DefaultClient.Do(adminReq)
	if err != nil || adminResp.StatusCode != http.StatusOK {
		t.Fatalf("connect admin stream: err=%v resp=%v", err, adminResp)
	}
	defer adminResp.Body.Close()
	adminScanner := bufio.NewScanner(adminResp.Body)
	if ev, _ := readEvent(streamCtx, adminScanner); ev != "online" {
		t.Fatalf("expected initial admin 'online' event, got %q", ev)
	}

	aliceReq, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, ts.URL+"/api/me/stream", nil)
	aliceReq.Header.Set("X-Dev-User-Email", "alice@example.com")
	aliceResp, err := http.DefaultClient.Do(aliceReq)
	if err != nil || aliceResp.StatusCode != http.StatusOK {
		t.Fatalf("connect alice stream: err=%v resp=%v", err, aliceResp)
	}
	defer aliceResp.Body.Close()
	aliceScanner := bufio.NewScanner(aliceResp.Body)
	if ev, data := readEvent(streamCtx, aliceScanner); ev != "ready" || !strings.Contains(data, fmt.Sprintf(`"user_id":%d`, alice.ID)) {
		t.Fatalf("expected initial alice 'ready' event, got ev=%q data=%q", ev, data)
	}

	// 2. Admin updates Alice's nodes -> BOTH Admin SSE and Alice's /api/me/stream receive 'refresh'.
	putReq, _ := http.NewRequest(http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d/nodes", ts.URL, alice.ID), strings.NewReader(`{"node_ids":[]}`))
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil || putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT alice nodes: err=%v resp=%v", err, putResp)
	}
	_ = putResp.Body.Close()

	if ev, data := readEvent(streamCtx, adminScanner); ev != "refresh" || !strings.Contains(data, `"reason":"user_nodes"`) {
		t.Fatalf("expected admin multiplexed 'refresh' event for user_nodes, got ev=%q data=%q", ev, data)
	}
	if ev, data := readEvent(streamCtx, aliceScanner); ev != "refresh" || !strings.Contains(data, `"reason":"user_nodes"`) {
		t.Fatalf("expected alice 'refresh' event for user_nodes, got ev=%q data=%q", ev, data)
	}

	// 3. Global broadcast reaches all connected users (e.g. stats_collected).
	bobReq, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, ts.URL+"/api/me/stream", nil)
	bobReq.Header.Set("X-Dev-User-Email", "bob@example.com")
	bobResp, err := http.DefaultClient.Do(bobReq)
	if err != nil || bobResp.StatusCode != http.StatusOK {
		t.Fatalf("connect bob stream: err=%v resp=%v", err, bobResp)
	}
	defer bobResp.Body.Close()
	bobScanner := bufio.NewScanner(bobResp.Body)
	if ev, _ := readEvent(streamCtx, bobScanner); ev != "ready" {
		t.Fatalf("expected bob 'ready' event, got %q", ev)
	}

	srv.events.publishAdminAndAllUsers("stats_collected", "")
	if ev, data := readEvent(streamCtx, bobScanner); ev != "refresh" || !strings.Contains(data, `"reason":"stats_collected"`) {
		t.Fatalf("expected bob 'refresh' event for stats_collected, got ev=%q data=%q", ev, data)
	}

	// 4. Disconnect all streams and verify zero subscriber leaks.
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if srv.events.adminSubscriberCount() == 0 &&
			srv.events.userSubscriberCount(alice.ID) == 0 &&
			srv.events.userSubscriberCount(bob.ID) == 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("expected all SSE subscribers cleaned up, got admin=%d alice=%d bob=%d",
		srv.events.adminSubscriberCount(), srv.events.userSubscriberCount(alice.ID), srv.events.userSubscriberCount(bob.ID))
}

func TestSecurityHeadersCSRFAndSPACache(t *testing.T) {
	st, err := db.Open(filepath.Join(t.TempDir(), "sec.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfg := config.Default()
	cfg.AdminEmails = []string{"boss@example.com"}
	cfg.DevAuthEmail = "boss@example.com"

	webFS := fstest.MapFS{
		"index.html":           &fstest.MapFile{Data: []byte("<!doctype html><html></html>")},
		"theme-init.js":        &fstest.MapFile{Data: []byte("console.log('ok')")},
		"assets/app-abc123.js": &fstest.MapFile{Data: []byte("export default 1")},
	}
	srv := NewServer(cfg, st, nil, webFS, BuildInfo{Version: "0.2.9", Commit: "deadbee"}, nil)
	t.Cleanup(srv.Close)
	h := srv.Handler()

	// 1. Strict CSP + SPA cache headers
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/app-abc123.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for hashed asset, got %d", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("expected immutable Cache-Control for /assets/*, got %q", cc)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Fatalf("unexpected CSP header: %q", csp)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/users", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("expected 200 + no-cache for SPA fallback, got code=%d cc=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}

	// 2. Cross-site POST rejected by stdlib CrossOriginProtection (403)
	crossReq := httptest.NewRequest(http.MethodPost, "/api/me/sub-token/reset", nil)
	crossReq.Header.Set("Sec-Fetch-Site", "cross-site")
	crossRec := httptest.NewRecorder()
	h.ServeHTTP(crossRec, crossReq)
	if crossRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site POST, got %d body=%s", crossRec.Code, crossRec.Body.String())
	}

	// 3. Same-origin POST succeeds
	sameReq := httptest.NewRequest(http.MethodPost, "/api/me/sub-token/reset", nil)
	sameReq.Header.Set("Sec-Fetch-Site", "same-origin")
	sameRec := httptest.NewRecorder()
	h.ServeHTTP(sameRec, sameReq)
	if sameRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for same-origin POST, got %d body=%s", sameRec.Code, sameRec.Body.String())
	}
}

func TestAdminDeleteUserAndProtection(t *testing.T) {
	srv, st := setupTestAPI(t)
	h := srv.Handler()

	// Provision seed admin (boss@example.com) and regular user (alice@example.com).
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/me", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("bootstrap admin: %d %s", rec.Code, rec.Body.String())
	}
	adminUser, err := st.GetUserByEmail(context.Background(), "boss@example.com")
	if err != nil {
		t.Fatalf("get admin: %v", err)
	}

	aliceReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	aliceReq.Header.Set("X-Dev-User-Email", "alice@example.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, aliceReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("bootstrap alice: %d %s", rec.Code, rec.Body.String())
	}
	alice, err := st.GetUserByEmail(context.Background(), "alice@example.com")
	if err != nil {
		t.Fatalf("get alice: %v", err)
	}

	// 1. Seed admin / self cannot be deleted (403).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/admin/users/%d", adminUser.ID), nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 deleting seed/self admin, got %d %s", rec.Code, rec.Body.String())
	}

	// 2. Deleting regular user succeeds (200) and cascades DB state.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/admin/users/%d", alice.ID), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting regular user, got %d %s", rec.Code, rec.Body.String())
	}
	if _, err := st.GetUserByID(context.Background(), alice.ID); err == nil {
		t.Fatalf("expected deleted user to be absent from db")
	}

	// 3. Deleting again returns 404.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/admin/users/%d", alice.ID), nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 deleting already-deleted user, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestSubscriptionETag304AndInvalidation(t *testing.T) {
	srv, st := setupTestAPI(t)
	h := srv.Handler()
	ctx := context.Background()

	// Provision user + bind PQ key + enable server/inbound/node.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/me", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/me: %d %s", rec.Code, rec.Body.String())
	}
	var meResp struct {
		User   db.User `json:"user"`
		SubURL string  `json:"sub_url"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &meResp)

	pq1, _ := age.GenerateHybridIdentity()
	keyReq := httptest.NewRequest(http.MethodPost, "/api/me/keys", strings.NewReader(`{"label":"dev1","public_key":"`+pq1.Recipient().String()+`"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add key: %d %s", rec.Code, rec.Body.String())
	}

	subPath := strings.TrimPrefix(meResp.SubURL, "https://panel.example.com")

	// 1. First fetch returns 200 with ETag & strict Cache-Control: no-store.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, subPath, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("first GET sub: %d %s", rec.Code, rec.Body.String())
	}
	etag1 := rec.Header().Get("ETag")
	if etag1 == "" {
		t.Fatalf("expected non-empty ETag header")
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control no-store, got %q", cc)
	}

	// 2. Conditional GET with matching If-None-Match returns 304 and empty body.
	condReq := httptest.NewRequest(http.MethodGet, subPath, nil)
	condReq.Header.Set("If-None-Match", etag1)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, condReq)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("expected empty body on 304, got %d bytes", rec.Body.Len())
	}
	if rec.Header().Get("ETag") != etag1 {
		t.Fatalf("expected matching ETag on 304, got %q", rec.Header().Get("ETag"))
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control no-store on 304, got %q", cc)
	}

	// 2.5. Re-creating Server on the same DB preserves the persisted HMAC key -> ETag still hits 304.
	srv2 := NewServer(srv.cfg, st, nil, nil, BuildInfo{Version: "test"}, nil)
	t.Cleanup(srv2.Close)
	condReqRestart := httptest.NewRequest(http.MethodGet, subPath, nil)
	condReqRestart.Header.Set("If-None-Match", etag1)
	rec = httptest.NewRecorder()
	srv2.Handler().ServeHTTP(rec, condReqRestart)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("expected 304 across server restart with persisted HMAC key, got %d", rec.Code)
	}

	// 3. Updating user UUID invalidates the old ETag -> returns 200 with a new ETag.
	if _, err := st.UpdateUserUUID(ctx, meResp.User.ID, "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee", false); err != nil {
		t.Fatalf("update uuid: %v", err)
	}
	condReq2 := httptest.NewRequest(http.MethodGet, subPath, nil)
	condReq2.Header.Set("If-None-Match", etag1)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, condReq2)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 after UUID change, got %d", rec.Code)
	}
	etag2 := rec.Header().Get("ETag")
	if etag2 == "" || etag2 == etag1 {
		t.Fatalf("expected new ETag after UUID change, old=%s new=%s", etag1, etag2)
	}
}

func TestSecurityHardeningSuite(t *testing.T) {
	srv, st := setupTestAPI(t)
	h := srv.Handler()
	ctx := context.Background()

	// Bootstrap seed admin (boss@example.com) and co-admin (co@example.com).
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/me", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("bootstrap boss: %d", rec.Code)
	}
	if pp := rec.Header().Get("Permissions-Policy"); pp == "" {
		t.Fatalf("expected Permissions-Policy header")
	}
	boss, err := st.GetUserByEmail(ctx, "boss@example.com")
	if err != nil {
		t.Fatalf("get boss: %v", err)
	}

	coReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	coReq.Header.Set("X-Dev-User-Email", "co@example.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, coReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("bootstrap co: %d", rec.Code)
	}
	co, err := st.GetUserByEmail(ctx, "co@example.com")
	if err != nil {
		t.Fatalf("get co: %v", err)
	}

	// 1. Promote co@example.com -> role response must NEVER leak sub_token.
	roleReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/admin/users/%d/role", co.ID), strings.NewReader(`{"role":"admin"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, roleReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("promote co: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sub_token") || strings.Contains(rec.Body.String(), co.SubToken) {
		t.Fatalf("role response leaked sub_token: %s", rec.Body.String())
	}

	// 2. Toggle user response must NEVER leak sub_token.
	toggleReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/admin/users/%d/toggle", co.ID), strings.NewReader(`{"enabled":true}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, toggleReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("toggle co: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sub_token") || strings.Contains(rec.Body.String(), co.SubToken) {
		t.Fatalf("toggle response leaked sub_token: %s", rec.Body.String())
	}

	// Bootstrap a regular user and a second co-admin to verify co-admin RBAC boundaries.
	for _, em := range []string{"member@example.com", "co2@example.com"} {
		uReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
		uReq.Header.Set("X-Dev-User-Email", em)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, uReq)
		if rec.Code != http.StatusOK {
			t.Fatalf("bootstrap %s: %d", em, rec.Code)
		}
	}
	member, err := st.GetUserByEmail(ctx, "member@example.com")
	if err != nil {
		t.Fatalf("get member: %v", err)
	}
	co2, err := st.GetUserByEmail(ctx, "co2@example.com")
	if err != nil {
		t.Fatalf("get co2: %v", err)
	}
	// Seed admin promotes co2 to admin as well.
	roleReq2 := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/admin/users/%d/role", co2.ID), strings.NewReader(`{"role":"admin"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, roleReq2)
	if rec.Code != http.StatusOK {
		t.Fatalf("promote co2: %d %s", rec.Code, rec.Body.String())
	}

	// 3. Non-seed co-admin must get 403 when:
	//    - mutating seed admin's or peer co-admin's UUID, sub_token, or inbounds
	//    - promoting any regular user to admin (no privilege contagion) or changing any role (including unknown IDs -> fail-fast 403)
	//    - deleting any user account (regular user, peer co-admin, seed admin, or unknown IDs -> fail-fast 403)
	//    - disabling or re-enabling a peer co-admin
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, fmt.Sprintf("/api/admin/users/%d/reset-uuid", boss.ID), ""},
		{http.MethodPost, fmt.Sprintf("/api/admin/users/%d/reset-sub-token", boss.ID), ""},
		{http.MethodPut, fmt.Sprintf("/api/admin/users/%d/nodes", boss.ID), `{"node_ids":[]}`},
		{http.MethodDelete, fmt.Sprintf("/api/admin/users/%d/grace-inbounds", boss.ID), ""},
		{http.MethodPost, fmt.Sprintf("/api/admin/users/%d/reset-uuid", co2.ID), ""},
		{http.MethodPost, fmt.Sprintf("/api/admin/users/%d/reset-sub-token", co2.ID), ""},
		{http.MethodPut, fmt.Sprintf("/api/admin/users/%d/nodes", co2.ID), `{"node_ids":[]}`},
		{http.MethodDelete, fmt.Sprintf("/api/admin/users/%d/grace-inbounds", co2.ID), ""},
		{http.MethodPost, fmt.Sprintf("/api/admin/users/%d/role", member.ID), `{"role":"admin"}`},
		{http.MethodPost, fmt.Sprintf("/api/admin/users/%d/role", co2.ID), `{"role":"user"}`},
		{http.MethodPost, "/api/admin/users/999999/role", `{"role":"admin"}`},
		{http.MethodDelete, fmt.Sprintf("/api/admin/users/%d", member.ID), ""},
		{http.MethodDelete, fmt.Sprintf("/api/admin/users/%d", co2.ID), ""},
		{http.MethodDelete, fmt.Sprintf("/api/admin/users/%d", boss.ID), ""},
		{http.MethodDelete, "/api/admin/users/999999", ""},
		{http.MethodPost, fmt.Sprintf("/api/admin/users/%d/toggle", co2.ID), `{"enabled":false}`},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("X-Dev-User-Email", "co@example.com")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("co-admin %s %s expected 403, got %d %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 3a. Seed admin disables co2; co-admin must NOT be able to re-enable a disabled peer admin.
	disableCo2 := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/admin/users/%d/toggle", co2.ID), strings.NewReader(`{"enabled":false}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, disableCo2)
	if rec.Code != http.StatusOK {
		t.Fatalf("seed admin disable co2 expected 200, got %d %s", rec.Code, rec.Body.String())
	}
	reenableCo2 := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/admin/users/%d/toggle", co2.ID), strings.NewReader(`{"enabled":true}`))
	reenableCo2.Header.Set("X-Dev-User-Email", "co@example.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reenableCo2)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("co-admin re-enable disabled peer admin expected 403, got %d %s", rec.Code, rec.Body.String())
	}

	// 3b. Co-admin CAN still manage regular users' enabled state, UUID, and sub_token.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, fmt.Sprintf("/api/admin/users/%d/toggle", member.ID), `{"enabled":false}`},
		{http.MethodPost, fmt.Sprintf("/api/admin/users/%d/toggle", member.ID), `{"enabled":true}`},
		{http.MethodPost, fmt.Sprintf("/api/admin/users/%d/reset-uuid", member.ID), ""},
		{http.MethodPost, fmt.Sprintf("/api/admin/users/%d/reset-sub-token", member.ID), ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("X-Dev-User-Email", "co@example.com")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("co-admin regular user op %s %s expected 200, got %d %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 3c. Seed admin CAN delete a regular user account.
	delMemberReq := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/admin/users/%d", member.ID), nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, delMemberReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("seed admin delete member expected 200, got %d %s", rec.Code, rec.Body.String())
	}

	// 4. /healthz rejects non-loopback and proxied requests with opaque 404, allows direct loopback.
	extHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	extHealth.RemoteAddr = "203.0.113.5:54321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, extHealth)
	if rec.Code != http.StatusNotFound || rec.Body.Len() != 0 {
		t.Fatalf("external /healthz expected empty 404, got %d %q", rec.Code, rec.Body.String())
	}

	cfHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	cfHealth.RemoteAddr = "127.0.0.1:54321"
	cfHealth.Header.Set("Cf-Ray", "abc123")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, cfHealth)
	if rec.Code != http.StatusNotFound || rec.Body.Len() != 0 {
		t.Fatalf("proxied /healthz expected empty 404, got %d %q", rec.Code, rec.Body.String())
	}

	localHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	localHealth.RemoteAddr = "127.0.0.1:54321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, localHealth)
	if rec.Code != http.StatusOK {
		t.Fatalf("direct loopback /healthz expected 200, got %d", rec.Code)
	}

	// 5. Invalid grpc_addr rejected with 400.
	badSrv := httptest.NewRequest(http.MethodPost, "/api/admin/servers", strings.NewReader(`{"name":"bad","grpc_addr":"http://127.0.0.1/path","enabled":false}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, badSrv)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid grpc_addr expected 400, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestSSEConnectionCaps(t *testing.T) {
	bus := newEventBus()

	// Per-user cap: allow up to maxUserStreamsPerUser, reject the next one, then recover after release.
	userUnsubs := make([]func(), 0, maxUserStreamsPerUser)
	for i := range maxUserStreamsPerUser {
		_, unsub, ok := bus.subscribeUser(42)
		if !ok {
			t.Fatalf("expected user subscription %d to succeed", i+1)
		}
		userUnsubs = append(userUnsubs, unsub)
	}
	if _, _, ok := bus.subscribeUser(42); ok {
		t.Fatalf("expected subscription #%d for same user to be rejected", maxUserStreamsPerUser+1)
	}
	// Another user is unaffected.
	_, otherUnsub, ok := bus.subscribeUser(99)
	if !ok {
		t.Fatalf("expected another user to still subscribe within global cap")
	}
	otherUnsub()
	// Releasing one slot frees capacity for user 42 again.
	userUnsubs[0]()
	_, recoveredUnsub, ok := bus.subscribeUser(42)
	if !ok {
		t.Fatalf("expected user 42 to recover slot after unsubscribe")
	}
	recoveredUnsub()
	for _, unsub := range userUnsubs[1:] {
		unsub()
	}

	// Admin stream cap: allow up to maxAdminStreams, reject the next one, recover after release.
	adminUnsubs := make([]func(), 0, maxAdminStreams)
	for i := range maxAdminStreams {
		_, unsub, ok := bus.subscribeAdmin(1)
		if !ok {
			t.Fatalf("expected admin subscription %d to succeed", i+1)
		}
		adminUnsubs = append(adminUnsubs, unsub)
	}
	if _, _, ok := bus.subscribeAdmin(1); ok {
		t.Fatalf("expected admin subscription #%d to be rejected", maxAdminStreams+1)
	}
	adminUnsubs[0]()
	_, recoveredAdminUnsub, ok := bus.subscribeAdmin(1)
	if !ok {
		t.Fatalf("expected admin slot to recover after unsubscribe")
	}
	recoveredAdminUnsub()
	for _, unsub := range adminUnsubs[1:] {
		unsub()
	}
}

func TestSSERevocationAndTokenExpiry(t *testing.T) {
	srv, _ := setupTestAPI(t)
	t.Cleanup(srv.Close)
	h := srv.Handler()

	// Provision seed admin (id=1) and co-admin (id=2), then promote co-admin.
	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("provision admin: %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req.Header.Set("X-Dev-User-Email", "coadmin@example.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("provision coadmin: %d", rec.Code)
	}
	coAdmin, err := srv.store.GetUserByEmail(context.Background(), "coadmin@example.com")
	if err != nil {
		t.Fatalf("get coadmin: %v", err)
	}
	if _, err := srv.store.SetUserRole(context.Background(), coAdmin.ID, "admin"); err != nil {
		t.Fatalf("promote coadmin: %v", err)
	}

	// Open co-admin SSE stream in background goroutine.
	streamCtx := t.Context()
	streamReq := httptest.NewRequest(http.MethodGet, "/api/admin/online/stream", nil).WithContext(streamCtx)
	streamReq.Header.Set("X-Dev-User-Email", "coadmin@example.com")
	streamRec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(streamRec, streamReq)
	}()

	// Wait until co-admin is subscribed.
	deadline := time.Now().Add(2 * time.Second)
	for srv.events.adminSubscriberCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if srv.events.adminSubscriberCount() == 0 {
		t.Fatalf("co-admin stream never subscribed")
	}

	// Seed admin demotes co-admin -> must immediately terminate co-admin SSE with event: auth_expired.
	demoteReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/admin/users/%d/role", coAdmin.ID), strings.NewReader(`{"role":"user"}`))
	demoteReq.Header.Set("Content-Type", "application/json")
	demoteRec := httptest.NewRecorder()
	h.ServeHTTP(demoteRec, demoteReq)
	if demoteRec.Code != http.StatusOK {
		t.Fatalf("demote coadmin: %d %s", demoteRec.Code, demoteRec.Body.String())
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("expected co-admin SSE stream to terminate immediately after demotion")
	}
	if !strings.Contains(streamRec.Body.String(), "event: auth_expired") {
		t.Fatalf("expected auth_expired frame on revoked admin stream, got: %q", streamRec.Body.String())
	}

	// Token expiry deadline on user SSE stream emits auth_expired and exits promptly.
	expCtx := context.WithValue(context.Background(), ctxUserKey, coAdmin)
	expCtx = context.WithValue(expCtx, ctxTokenExpKey, time.Now().Add(40*time.Millisecond))
	expReq := httptest.NewRequest(http.MethodGet, "/api/me/stream", nil).WithContext(expCtx)
	expRec := httptest.NewRecorder()
	expDone := make(chan struct{})
	go func() {
		defer close(expDone)
		srv.handleUserStream(expRec, expReq)
	}()
	select {
	case <-expDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("expected user SSE stream to terminate at JWT exp deadline")
	}
	if !strings.Contains(expRec.Body.String(), "event: auth_expired") || !strings.Contains(expRec.Body.String(), "jwt_expired") {
		t.Fatalf("expected jwt_expired auth_expired frame, got: %q", expRec.Body.String())
	}

	// Revocation must drain buffered events before closing so revoked subscribers never see queued refreshes.
	bus := newEventBus()
	sub, unsub, ok := bus.subscribeAdmin(77)
	if !ok {
		t.Fatalf("subscribeAdmin failed")
	}
	defer unsub()
	bus.publishAdmin("buffered_1", "a")
	bus.publishAdmin("buffered_2", "b")
	bus.revokeAdmin(77)
	if !sub.revoked.Load() {
		t.Fatalf("expected revoked flag to be set")
	}
	if _, open := <-sub.ch; open {
		t.Fatalf("expected buffered frames to be drained before closing revoked admin channel")
	}
}

func TestRouterSecurityHardening(t *testing.T) {
	srv, _ := setupTestAPI(t)
	t.Cleanup(srv.Close)
	srv.webFS = fstest.MapFS{
		"index.html":        &fstest.MapFile{Data: []byte("<!doctype html><html></html>")},
		"assets/app-123.js": &fstest.MapFile{Data: []byte("console.log('ok')")},
	}
	h := srv.Handler()

	// Additional proxy headers must be treated as proxied on /healthz (opaque 404).
	for _, hdr := range [][2]string{
		{"Forwarded", "for=1.2.3.4;proto=https"},
		{"X-Real-IP", "1.2.3.4"},
		{"X-Forwarded-Proto", "https"},
		{"Via", "1.1 cloudflare"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		req.RemoteAddr = "127.0.0.1:54321"
		req.Header.Set(hdr[0], hdr[1])
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected /healthz with %s header to return 404, got %d", hdr[0], rec.Code)
		}
	}

	// External/proxied requests with wrong HTTP methods on loopback-only endpoints must
	// still receive opaque 404 (never 405 Method Not Allowed + Allow header).
	for _, tc := range []struct {
		method string
		path   string
		remote string
		proxy  bool
	}{
		{http.MethodPost, "/healthz", "203.0.113.10:1234", false},
		{http.MethodPost, "/healthz", "127.0.0.1:1234", true},
		{http.MethodGet, "/internal/resync", "203.0.113.10:1234", false},
		{http.MethodOptions, "/internal/resync", "127.0.0.1:1234", true},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.RemoteAddr = tc.remote
		if tc.proxy {
			req.Header.Set("CF-Connecting-IP", "1.2.3.4")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound || rec.Header().Get("Allow") != "" {
			t.Fatalf("expected opaque 404 without Allow for %s %s (remote=%s proxy=%v), got %d Allow=%q",
				tc.method, tc.path, tc.remote, tc.proxy, rec.Code, rec.Header().Get("Allow"))
		}
	}

	// Genuine loopback wrong method still gets 405 with Allow.
	req405 := httptest.NewRequest(http.MethodPost, "/healthz", nil)
	req405.RemoteAddr = "127.0.0.1:12345"
	rec405 := httptest.NewRecorder()
	h.ServeHTTP(rec405, req405)
	if rec405.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected loopback POST /healthz to return 405, got %d", rec405.Code)
	}

	// GET /assets/ and missing /assets/*.js must return 404 (no directory listing or SPA HTML).
	for _, p := range []string{"/assets/", "/assets/missing-chunk.js"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected %s to return 404, got %d body=%q", p, rec.Code, rec.Body.String())
		}
	}

	// Invalid X-Forwarded-Proto and spoofed localhost.* hosts must not downgrade to http://.
	srv.cfg.BaseURL = ""
	r := httptest.NewRequest(http.MethodGet, "https://panel.example.com/api/me", nil)
	r.Host = "panel.example.com"
	r.Header.Set("X-Forwarded-Proto", "javascript")
	if got := srv.publicBaseURL(r); got != "https://panel.example.com" {
		t.Fatalf("expected safe https fallback, got %q", got)
	}
	rEvil := httptest.NewRequest(http.MethodGet, "http://localhost.evil.com/api/me", nil)
	rEvil.Host = "localhost.evil.com"
	if got := srv.publicBaseURL(rEvil); got != "https://localhost.evil.com" {
		t.Fatalf("expected localhost.evil.com to stay https, got %q", got)
	}
	rIPv6 := httptest.NewRequest(http.MethodGet, "http://[::1]:8080/api/me", nil)
	rIPv6.Host = "[::1]:8080"
	if got := srv.publicBaseURL(rIPv6); got != "http://[::1]:8080" {
		t.Fatalf("expected IPv6 loopback [::1]:8080 to use http, got %q", got)
	}
}

func TestJSONV2StrictDecodeAndEmptyCollections(t *testing.T) {
	srv, _ := setupTestAPI(t)
	h := srv.Handler()

	// Bootstrap seed admin and inspect /api/me + /api/admin/overview empty JSON arrays/maps.
	meRec := httptest.NewRecorder()
	h.ServeHTTP(meRec, httptest.NewRequest(http.MethodGet, "/api/me", nil))
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /api/me: %d %s", meRec.Code, meRec.Body.String())
	}
	meBody := meRec.Body.String()
	for _, want := range []string{`"public_keys":[]`, `"traffic_daily":[]`, `"enabled_nodes":[]`} {
		if !strings.Contains(meBody, want) {
			t.Fatalf("expected %s in /api/me response, got: %s", want, meBody)
		}
	}

	ovRec := httptest.NewRecorder()
	h.ServeHTTP(ovRec, httptest.NewRequest(http.MethodGet, "/api/admin/overview", nil))
	if ovRec.Code != http.StatusOK {
		t.Fatalf("GET /api/admin/overview: %d %s", ovRec.Code, ovRec.Body.String())
	}
	ovBody := ovRec.Body.String()
	for _, want := range []string{`"nodes":[]`, `"server_inbounds":[]`, `"global_traffic_daily":[]`, `"inbound_traffic":[]`} {
		if !strings.Contains(ovBody, want) {
			t.Fatalf("expected %s in /api/admin/overview response, got: %s", want, ovBody)
		}
	}
	// Verify nil map serializes to {} when xrayMgr is nil.
	srvNoXray := NewServer(srv.cfg, srv.store, nil, nil, srv.build, nil)
	t.Cleanup(srvNoXray.Close)
	ovRec2 := httptest.NewRecorder()
	srvNoXray.Handler().ServeHTTP(ovRec2, httptest.NewRequest(http.MethodGet, "/api/admin/overview", nil))
	if !strings.Contains(ovRec2.Body.String(), `"server_runtime":{}`) {
		t.Fatalf("expected server_runtime:{} for nil map under json/v2, got: %s", ovRec2.Body.String())
	}

	// decodeJSON must reject duplicate keys, case-folded field names, unknown fields, and trailing JSON.
	for _, tc := range []struct {
		name string
		body string
	}{
		{"duplicate_key", `{"label":"a","label":"b","public_key":"age1pq1x"}`},
		{"case_folded_field", `{"LABEL":"a","public_key":"age1pq1x"}`},
		{"unknown_field", `{"label":"a","public_key":"age1pq1x","extra":1}`},
		{"trailing_garbage", `{"label":"a","public_key":"age1pq1x"}{"extra":true}`},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/me/keys", strings.NewReader(tc.body))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: expected 400 from json/v2 strict decode, got %d %s", tc.name, rec.Code, rec.Body.String())
		}
	}
}

func TestSSESubscribePostAuthTOCTOU(t *testing.T) {
	srv, st := setupTestAPI(t)
	ctx := t.Context()

	// Provision a co-admin user, then disable/demote them in DB AFTER constructing a stale context
	// (simulating the race between requireUser/requireAdmin middleware and subscribeUser/subscribeAdmin).
	u, _, err := st.GetOrProvisionUser(ctx, "race@example.com", false, "11111111-2222-4333-8444-555555555555", "racetoken1234567890abcdef")
	if err != nil {
		t.Fatalf("provision user: %v", err)
	}
	u, err = st.SetUserRole(ctx, u.ID, "admin")
	if err != nil {
		t.Fatalf("promote user: %v", err)
	}

	// Demote in DB while request still carries stale role="admin" in context -> handleAdminOnlineStream must return 403 and leak 0 subs.
	if _, err := st.SetUserRole(ctx, u.ID, "user"); err != nil {
		t.Fatalf("demote user: %v", err)
	}
	adminCtx := context.WithValue(ctx, ctxUserKey, u)
	adminRec := httptest.NewRecorder()
	srv.handleAdminOnlineStream(adminRec, httptest.NewRequest(http.MethodGet, "/api/admin/online/stream", nil).WithContext(adminCtx))
	if adminRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when demoted before subscribeAdmin, got %d %s", adminRec.Code, adminRec.Body.String())
	}
	if srv.events.adminSubscriberCount() != 0 {
		t.Fatalf("expected 0 leaked admin subscribers, got %d", srv.events.adminSubscriberCount())
	}

	// Disable in DB while request still carries stale enabled=true -> handleUserStream must return 403 and leak 0 subs.
	if _, err := st.SetUserEnabled(ctx, u.ID, false); err != nil {
		t.Fatalf("disable user: %v", err)
	}
	userCtx := context.WithValue(ctx, ctxUserKey, u)
	userRec := httptest.NewRecorder()
	srv.handleUserStream(userRec, httptest.NewRequest(http.MethodGet, "/api/me/stream", nil).WithContext(userCtx))
	if userRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when disabled before subscribeUser, got %d %s", userRec.Code, userRec.Body.String())
	}
}

func TestOverviewOmitsRemovedPresetsAndResetUUIDCooldownPayload(t *testing.T) {
	srv, _ := setupTestAPI(t)
	h := srv.Handler()

	// node_presets has been completely removed from /api/admin/overview.
	ovRec := httptest.NewRecorder()
	h.ServeHTTP(ovRec, httptest.NewRequest(http.MethodGet, "/api/admin/overview?refresh_xray=0", nil))
	if ovRec.Code != http.StatusOK || strings.Contains(ovRec.Body.String(), `"node_presets"`) {
		t.Fatalf("expected node_presets absent from overview, code=%d body=%s", ovRec.Code, ovRec.Body.String())
	}

	// POST /api/me/uuid/reset returns uuid_reset_cooldown_remaining_sec for 0-RTT client-side patching.
	resetRec := httptest.NewRecorder()
	h.ServeHTTP(resetRec, httptest.NewRequest(http.MethodPost, "/api/me/uuid/reset", nil))
	if resetRec.Code != http.StatusOK {
		t.Fatalf("POST /api/me/uuid/reset failed: %d %s", resetRec.Code, resetRec.Body.String())
	}
	var resetResp struct {
		XrayUUID                      string `json:"xray_uuid"`
		UUIDResetCooldownRemainingSec int    `json:"uuid_reset_cooldown_remaining_sec"`
	}
	if err := json.Unmarshal(resetRec.Body.Bytes(), &resetResp); err != nil {
		t.Fatalf("unmarshal reset response: %v", err)
	}
	if resetResp.XrayUUID == "" || resetResp.UUIDResetCooldownRemainingSec <= 0 {
		t.Fatalf("expected non-empty xray_uuid and positive cooldown remaining, got %+v", resetResp)
	}
}

func TestOnlineHubDeduplicatesLastSeenOnlyChanges(t *testing.T) {
	var mu sync.Mutex
	current := xray.OnlineSnapshot{
		Timestamp:        time.Unix(1765550000, 0).UTC(),
		OnlineUsersCount: 1,
		OnlineIPsCount:   2,
		Users: []xray.OnlineUser{
			{
				UserID:      2,
				Email:       "alice@example.com",
				OnlineCount: 2,
				IPs: []xray.OnlineIP{
					{IP: "198.51.100.5", ServerID: 1, ServerName: "edge-a", LastSeenAt: 1765550000},
					{IP: "203.0.113.20", ServerID: 1, ServerName: "edge-a", LastSeenAt: 1765549990},
				},
			},
		},
	}

	hub := newOnlineHub(func(ctx context.Context) xray.OnlineSnapshot {
		mu.Lock()
		defer mu.Unlock()
		return current
	}, time.Hour)
	defer hub.close()

	ch, _, unsub := hub.subscribe()
	defer unsub()

	// Wait for initial forced sample on subscribe.
	select {
	case first := <-ch:
		if !strings.Contains(string(first), `"last_seen_unix":1765550000`) {
			t.Fatalf("unexpected initial payload: %s", string(first))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial online snapshot")
	}

	// Advance only Timestamp and LastSeenAt -> must NOT push another SSE frame.
	mu.Lock()
	current.Timestamp = time.Unix(1765550006, 0).UTC()
	current.Users = []xray.OnlineUser{
		{
			UserID:      2,
			Email:       "alice@example.com",
			OnlineCount: 2,
			IPs: []xray.OnlineIP{
				{IP: "198.51.100.5", ServerID: 1, ServerName: "edge-a", LastSeenAt: 1765550006},
				{IP: "203.0.113.20", ServerID: 1, ServerName: "edge-a", LastSeenAt: 1765550005},
			},
		},
	}
	mu.Unlock()

	hub.sampleAndBroadcast(context.Background(), false)
	select {
	case unexpected := <-ch:
		t.Fatalf("expected no SSE frame when only last_seen_unix/timestamp changed, got: %s", string(unexpected))
	default:
	}

	// New subscriber should still receive the refreshed cached payload with latest last_seen_unix.
	_, initial2, unsub2 := hub.subscribe()
	defer unsub2()
	if !strings.Contains(string(initial2), `"last_seen_unix":1765550006`) {
		t.Fatalf("expected new subscriber to receive updated cached last_seen_unix, got: %s", string(initial2))
	}

	// Actual IP set change -> MUST broadcast immediately.
	mu.Lock()
	current.Timestamp = time.Unix(1765550012, 0).UTC()
	current.OnlineIPsCount = 1
	current.Users = []xray.OnlineUser{
		{
			UserID:      2,
			Email:       "alice@example.com",
			OnlineCount: 1,
			IPs: []xray.OnlineIP{
				{IP: "198.51.100.5", ServerID: 1, ServerName: "edge-a", LastSeenAt: 1765550012},
			},
		},
	}
	mu.Unlock()

	hub.sampleAndBroadcast(context.Background(), false)
	select {
	case updated := <-ch:
		if strings.Contains(string(updated), "203.0.113.20") || !strings.Contains(string(updated), "198.51.100.5") {
			t.Fatalf("unexpected updated payload after IP disconnect: %s", string(updated))
		}
	case <-time.After(time.Second):
		t.Fatal("expected SSE broadcast when IP set changed")
	}

	// Error state change -> MUST broadcast immediately.
	mu.Lock()
	current.Errors = []string{"edge-a: dial timeout"}
	mu.Unlock()

	hub.sampleAndBroadcast(context.Background(), false)
	select {
	case withErr := <-ch:
		if !strings.Contains(string(withErr), "edge-a: dial timeout") {
			t.Fatalf("expected error change in broadcast, got: %s", string(withErr))
		}
	case <-time.After(time.Second):
		t.Fatal("expected SSE broadcast when errors changed")
	}
}

func TestAdminMutationsSkipUnnecessaryUserSSEBroadcasts(t *testing.T) {
	srv, st := setupTestAPI(t)
	defer srv.Close()
	h := srv.Handler()

	// Provision Alice and subscribe her to user SSE + subscribe admin to admin SSE.
	aliceReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	aliceReq.Header.Set("X-Dev-User-Email", "alice@example.com")
	aliceRec := httptest.NewRecorder()
	h.ServeHTTP(aliceRec, aliceReq)
	if aliceRec.Code != http.StatusOK {
		t.Fatalf("provision alice: %d %s", aliceRec.Code, aliceRec.Body.String())
	}
	alice, err := st.GetUserByEmail(context.Background(), "alice@example.com")
	if err != nil {
		t.Fatalf("get alice: %v", err)
	}

	adminSub, unsubAdmin, ok := srv.events.subscribeAdmin(1)
	if !ok {
		t.Fatal("subscribeAdmin failed")
	}
	defer unsubAdmin()
	aliceSub, unsubAlice, ok := srv.events.subscribeUser(alice.ID)
	if !ok {
		t.Fatal("subscribeUser failed")
	}
	defer unsubAlice()

	expectAdminOnly := func(name string) {
		t.Helper()
		select {
		case <-adminSub.ch:
		default:
			t.Fatalf("%s: expected admin SSE refresh frame", name)
		}
		select {
		case raw := <-aliceSub.ch:
			t.Fatalf("%s: expected NO user SSE frame for regular user, got %s", name, string(raw))
		default:
		}
	}

	expectAdminAndAlice := func(name string) {
		t.Helper()
		select {
		case <-adminSub.ch:
		default:
			t.Fatalf("%s: expected admin SSE refresh frame", name)
		}
		select {
		case <-aliceSub.ch:
		default:
			t.Fatalf("%s: expected user SSE refresh frame for alice", name)
		}
	}

	// 1. Create disabled server -> admin only.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/admin/servers",
		strings.NewReader(`{"name":"edge-quiet","grpc_addr":"127.0.0.1:10085","enabled":false}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create server: %d %s", rec.Code, rec.Body.String())
	}
	var createdSv struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createdSv); err != nil {
		t.Fatalf("decode server: %v", err)
	}
	expectAdminOnly("server_create")

	// 2. Rename server without changing enabled -> admin only.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/admin/servers/%d", createdSv.ID),
		strings.NewReader(`{"name":"edge-quiet-2","grpc_addr":"127.0.0.1:10085","enabled":false}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("update server metadata: %d %s", rec.Code, rec.Body.String())
	}
	expectAdminOnly("server_update_metadata")

	// 3. Toggle server enabled false -> true -> both admin and users.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/admin/servers/%d", createdSv.ID),
		strings.NewReader(`{"name":"edge-quiet-2","grpc_addr":"127.0.0.1:10085","enabled":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("enable server: %d %s", rec.Code, rec.Body.String())
	}
	expectAdminAndAlice("server_update_enabled")

	// 4. Seed an inbound; updating only flow -> admin only.
	ibs, err := st.SyncDiscoveredInbounds(context.Background(), createdSv.ID, []db.DiscoveredInboundInput{
		{Tag: "vless-in", Protocol: "vless"},
	})
	if err != nil || len(ibs) != 1 {
		t.Fatalf("seed inbound: err=%v len=%d", err, len(ibs))
	}
	ibID := ibs[0].ID

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/admin/inbounds/%d", ibID),
		strings.NewReader(`{"flow":"xtls-rprx-vision","enabled":false}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("update inbound flow: %d %s", rec.Code, rec.Body.String())
	}
	expectAdminOnly("inbound_update_flow")

	// 5. Create disabled node -> admin only; update staying disabled -> admin only; bind alice & enable -> both.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/admin/nodes",
		strings.NewReader(fmt.Sprintf(`{"name":"n1","mihomo_yaml_template":"name: n1\ntype: vless\nserver: example.com\nport: 443\nuuid: {{UUID}}\n","sort_order":1,"enabled":false,"auto_bind_new_users":false,"inbound_ids":[%d]}`, ibID))))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create disabled node: %d %s", rec.Code, rec.Body.String())
	}
	var createdNode struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createdNode); err != nil {
		t.Fatalf("decode node: %v", err)
	}
	expectAdminOnly("node_create_disabled")

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/admin/nodes/%d", createdNode.ID),
		strings.NewReader(fmt.Sprintf(`{"name":"n1-renamed","mihomo_yaml_template":"name: n1-renamed\ntype: vless\nserver: example.com\nport: 443\nuuid: {{UUID}}\n","sort_order":2,"enabled":false,"auto_bind_new_users":false,"inbound_ids":[%d]}`, ibID))))
	if rec.Code != http.StatusOK {
		t.Fatalf("update disabled node: %d %s", rec.Code, rec.Body.String())
	}
	expectAdminOnly("node_update_disabled")

	// Bind Alice to node, then enable node -> notifies admin and bound Alice!
	if _, err := st.SetUserNodes(context.Background(), alice.ID, []int64{createdNode.ID}, db.RevokeModeImmediate, 0, time.Now(), nil); err != nil {
		t.Fatalf("bind alice to node: %v", err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/admin/nodes/%d", createdNode.ID),
		strings.NewReader(fmt.Sprintf(`{"name":"n1-renamed","mihomo_yaml_template":"name: n1-renamed\ntype: vless\nserver: example.com\nport: 443\nuuid: {{UUID}}\n","sort_order":2,"enabled":true,"auto_bind_new_users":false,"inbound_ids":[%d]}`, ibID))))
	if rec.Code != http.StatusOK {
		t.Fatalf("enable node: %d %s", rec.Code, rec.Body.String())
	}
	expectAdminAndAlice("node_update_enabled")
}

func TestServerQuotaRBACCalibrationAndMeAggregation(t *testing.T) {
	srv, st := setupTestAPI(t)
	defer srv.Close()
	h := srv.Handler()
	ctx := context.Background()

	// Provision co-admin and regular user.
	for _, email := range []string{"coadmin@example.com", "alice@example.com"} {
		req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
		req.Header.Set("X-Dev-User-Email", email)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("provision %s: %d %s", email, rec.Code, rec.Body.String())
		}
	}
	coAdmin, _ := st.GetUserByEmail(ctx, "coadmin@example.com")
	alice, _ := st.GetUserByEmail(ctx, "alice@example.com")
	if _, err := st.SetUserRole(ctx, coAdmin.ID, "admin"); err != nil {
		t.Fatalf("promote coadmin: %v", err)
	}

	// Create server + enabled inbound + enabled node bound to Alice.
	sv, err := st.CreateServer(ctx, "dmit-lax", "127.0.0.1:10085", true)
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	ibs, err := st.SyncDiscoveredInbounds(ctx, sv.ID, []db.DiscoveredInboundInput{{Tag: "vless-1", Protocol: "vless"}})
	if err != nil || len(ibs) != 1 {
		t.Fatalf("sync inbound: %v", err)
	}
	if _, err := st.UpdateServerInbound(ctx, ibs[0].ID, "", true, nil); err != nil {
		t.Fatalf("enable inbound: %v", err)
	}
	laxNode, err := st.CreateNode(ctx, db.Node{
		Name:               "LAX",
		Protocol:           "vless",
		MihomoYAMLTemplate: "name: LAX\ntype: vless\nserver: example.com\nport: 443\nuuid: {{UUID}}\n",
		Enabled:            true,
		InboundIDs:         []int64{ibs[0].ID},
	})
	if err != nil {
		t.Fatalf("create node: %v", err)
	}
	if _, err := st.SetUserNodes(ctx, alice.ID, []int64{laxNode.ID}, db.RevokeModeImmediate, 0, time.Now(), nil); err != nil {
		t.Fatalf("bind alice: %v", err)
	}

	// 1. Co-admin MUST be rejected (403) on quota config & calibration endpoints.
	coQuotaReq := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/admin/servers/%d/quota", sv.ID),
		strings.NewReader(`{"monthly_quota_bytes":1000000000000,"traffic_multiplier":2,"reset_cycle_type":"monthly_day","reset_day":15,"reset_timezone":"UTC"}`))
	coQuotaReq.Header.Set("X-Dev-User-Email", "coadmin@example.com")
	coQuotaRec := httptest.NewRecorder()
	h.ServeHTTP(coQuotaRec, coQuotaReq)
	if coQuotaRec.Code != http.StatusForbidden {
		t.Fatalf("expected co-admin 403 on PUT quota, got %d %s", coQuotaRec.Code, coQuotaRec.Body.String())
	}

	coCalReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/admin/servers/%d/quota/calibrate", sv.ID),
		strings.NewReader(`{"mode":"remaining","value_bytes":500000000000}`))
	coCalReq.Header.Set("X-Dev-User-Email", "coadmin@example.com")
	coCalRec := httptest.NewRecorder()
	h.ServeHTTP(coCalRec, coCalReq)
	if coCalRec.Code != http.StatusForbidden {
		t.Fatalf("expected co-admin 403 on POST calibrate, got %d %s", coCalRec.Code, coCalRec.Body.String())
	}

	// 2. Oversized quota (> 1 PB) MUST be rejected with 400 to prevent int64 / JS precision overflow.
	hugeQuotaReq := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/admin/servers/%d/quota", sv.ID),
		strings.NewReader(`{"monthly_quota_bytes":2000000000000000,"traffic_multiplier":2,"reset_cycle_type":"monthly_day","reset_day":15,"reset_timezone":"UTC"}`))
	hugeQuotaRec := httptest.NewRecorder()
	h.ServeHTTP(hugeQuotaRec, hugeQuotaReq)
	if hugeQuotaRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >1PB quota, got %d %s", hugeQuotaRec.Code, hugeQuotaRec.Body.String())
	}

	// 2.5. Seed admin configures 1000 GB bidirectional (2x) quota -> 500 GB client usable.
	seedQuotaReq := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/admin/servers/%d/quota", sv.ID),
		strings.NewReader(`{"monthly_quota_bytes":1000000000000,"traffic_multiplier":2,"reset_cycle_type":"monthly_day","reset_day":15,"reset_timezone":"UTC"}`))
	seedQuotaRec := httptest.NewRecorder()
	h.ServeHTTP(seedQuotaRec, seedQuotaReq)
	if seedQuotaRec.Code != http.StatusOK {
		t.Fatalf("seed admin PUT quota failed: %d %s", seedQuotaRec.Code, seedQuotaRec.Body.String())
	}

	// 3. Seed admin calibrates DMIT remaining to 620 GB -> client usable remaining = 310 GB.
	seedCalReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/admin/servers/%d/quota/calibrate", sv.ID),
		strings.NewReader(`{"mode":"remaining","value_bytes":620000000000}`))
	seedCalRec := httptest.NewRecorder()
	h.ServeHTTP(seedCalRec, seedCalReq)
	if seedCalRec.Code != http.StatusOK {
		t.Fatalf("seed admin POST calibrate failed: %d %s", seedCalRec.Code, seedCalRec.Body.String())
	}

	// 4. Co-admin CAN still read quota_status via /api/admin/overview.
	coOvReq := httptest.NewRequest(http.MethodGet, "/api/admin/overview?refresh_xray=0&include_presets=0", nil)
	coOvReq.Header.Set("X-Dev-User-Email", "coadmin@example.com")
	coOvRec := httptest.NewRecorder()
	h.ServeHTTP(coOvRec, coOvReq)
	if coOvRec.Code != http.StatusOK || !strings.Contains(coOvRec.Body.String(), `"raw_remaining_bytes":620000000000`) {
		t.Fatalf("expected co-admin to view read-only quota_status, code=%d body=%s", coOvRec.Code, coOvRec.Body.String())
	}

	// 5. Alice /api/me receives strictly aggregated stealth available_traffic (310 GB remaining, no server name leak).
	aliceMeReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	aliceMeReq.Header.Set("X-Dev-User-Email", "alice@example.com")
	aliceMeRec := httptest.NewRecorder()
	h.ServeHTTP(aliceMeRec, aliceMeReq)
	if aliceMeRec.Code != http.StatusOK {
		t.Fatalf("alice /api/me failed: %d %s", aliceMeRec.Code, aliceMeRec.Body.String())
	}
	if strings.Contains(aliceMeRec.Body.String(), "dmit-lax") {
		t.Fatalf("stealth violation: server name leaked into /api/me: %s", aliceMeRec.Body.String())
	}
	var meResp struct {
		AvailableTraffic *struct {
			RemainingBytes int64  `json:"remaining_bytes"`
			TotalBytes     int64  `json:"total_bytes"`
			NextResetAt    string `json:"next_reset_at"`
		} `json:"available_traffic"`
	}
	if err := json.Unmarshal(aliceMeRec.Body.Bytes(), &meResp); err != nil {
		t.Fatalf("decode alice /api/me: %v", err)
	}
	if meResp.AvailableTraffic == nil || meResp.AvailableTraffic.RemainingBytes != 310_000_000_000 || meResp.AvailableTraffic.TotalBytes != 500_000_000_000 || meResp.AvailableTraffic.NextResetAt == "" {
		t.Fatalf("unexpected alice available_traffic: %+v", meResp.AvailableTraffic)
	}

	// 6. Co-admin MUST be rejected (403) when creating/deleting servers or changing grpc_addr,
	// while still allowed to toggle enabled on existing servers.
	coCreateReq := httptest.NewRequest(http.MethodPost, "/api/admin/servers",
		strings.NewReader(`{"name":"rogue","grpc_addr":"127.0.0.1:9999","enabled":false}`))
	coCreateReq.Header.Set("X-Dev-User-Email", "coadmin@example.com")
	coCreateRec := httptest.NewRecorder()
	h.ServeHTTP(coCreateRec, coCreateReq)
	if coCreateRec.Code != http.StatusForbidden {
		t.Fatalf("expected co-admin 403 on POST /api/admin/servers, got %d %s", coCreateRec.Code, coCreateRec.Body.String())
	}

	coChangeAddrReq := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/admin/servers/%d", sv.ID),
		strings.NewReader(`{"name":"dmit-lax","grpc_addr":"10.0.0.1:9999","enabled":true}`))
	coChangeAddrReq.Header.Set("X-Dev-User-Email", "coadmin@example.com")
	coChangeAddrRec := httptest.NewRecorder()
	h.ServeHTTP(coChangeAddrRec, coChangeAddrReq)
	if coChangeAddrRec.Code != http.StatusForbidden {
		t.Fatalf("expected co-admin 403 when mutating grpc_addr, got %d %s", coChangeAddrRec.Code, coChangeAddrRec.Body.String())
	}

	coDelReq := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/admin/servers/%d", sv.ID), nil)
	coDelReq.Header.Set("X-Dev-User-Email", "coadmin@example.com")
	coDelRec := httptest.NewRecorder()
	h.ServeHTTP(coDelRec, coDelReq)
	if coDelRec.Code != http.StatusForbidden {
		t.Fatalf("expected co-admin 403 on DELETE /api/admin/servers, got %d %s", coDelRec.Code, coDelRec.Body.String())
	}

	coToggleReq := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/admin/servers/%d", sv.ID),
		strings.NewReader(`{"name":"dmit-lax","grpc_addr":"127.0.0.1:10085","enabled":false}`))
	coToggleReq.Header.Set("X-Dev-User-Email", "coadmin@example.com")
	coToggleRec := httptest.NewRecorder()
	h.ServeHTTP(coToggleRec, coToggleReq)
	if coToggleRec.Code != http.StatusOK {
		t.Fatalf("expected co-admin 200 when toggling enabled with unchanged grpc_addr, got %d %s", coToggleRec.Code, coToggleRec.Body.String())
	}
}

func TestStealthSubAndOperationalOpaque404(t *testing.T) {
	srv, _ := setupTestAPI(t)
	defer srv.Close()
	h := srv.Handler()

	// Non-GET/HEAD probes & cross-origin POST to /sub/{token} must return opaque empty 404 (never 405+Allow or 403 JSON).
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodOptions} {
		req := httptest.NewRequest(method, "/sub/probe-token-1234567890", nil)
		req.Header.Set("Origin", "https://evil.example")
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound || rec.Body.Len() != 0 || rec.Header().Get("Allow") != "" {
			t.Fatalf("%s /sub/probe: expected opaque empty 404 without Allow, got %d allow=%q body=%q",
				method, rec.Code, rec.Header().Get("Allow"), rec.Body.String())
		}
	}

	// Cross-origin proxied POST to /healthz and /internal/resync (including empty-first multi-line X-Forwarded-For) must return opaque empty 404.
	for _, target := range []string{"/healthz", "/internal/resync"} {
		req := httptest.NewRequest(http.MethodPost, target, nil)
		req.RemoteAddr = "127.0.0.1:54321"
		req.Header.Set("Origin", "https://evil.example")
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		req.Header.Add("X-Forwarded-For", "")
		req.Header.Add("X-Forwarded-For", "203.0.113.5")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound || rec.Body.Len() != 0 {
			t.Fatalf("proxied cross-origin POST %s: expected opaque empty 404, got %d body=%q",
				target, rec.Code, rec.Body.String())
		}
	}
}

func TestSharedQuotaServerStatsSSETargeting(t *testing.T) {
	srv, st := setupTestAPI(t)
	defer srv.Close()
	h := srv.Handler()
	ctx := context.Background()

	// Provision Alice, Bob, and Carol.
	for _, email := range []string{"alice@example.com", "bob@example.com", "carol@example.com"} {
		req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
		req.Header.Set("X-Dev-User-Email", email)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("provision %s: %d %s", email, rec.Code, rec.Body.String())
		}
	}
	alice, _ := st.GetUserByEmail(ctx, "alice@example.com")
	bob, _ := st.GetUserByEmail(ctx, "bob@example.com")
	carol, _ := st.GetUserByEmail(ctx, "carol@example.com")

	// Server A has monthly quota (1000 GB); Server B is unmetered (quota = 0).
	svA, _ := st.CreateServer(ctx, "quota-a", "127.0.0.1:10085", true)
	svB, _ := st.CreateServer(ctx, "unmetered-b", "127.0.0.1:10086", true)
	if _, err := st.UpdateServerQuota(ctx, svA.ID, db.ServerQuotaConfig{
		MonthlyQuotaBytes: 1_000_000_000_000,
		TrafficMultiplier: 2,
		ResetCycleType:    db.ResetCycleMonthlyDay,
		ResetDay:          15,
		ResetTimezone:     "UTC",
	}, time.Now()); err != nil {
		t.Fatalf("set quota on svA: %v", err)
	}

	ibsA, _ := st.SyncDiscoveredInbounds(ctx, svA.ID, []db.DiscoveredInboundInput{{Tag: "in-a", Protocol: "vless"}})
	ibsB, _ := st.SyncDiscoveredInbounds(ctx, svB.ID, []db.DiscoveredInboundInput{{Tag: "in-b", Protocol: "vless"}})
	_, _ = st.UpdateServerInbound(ctx, ibsA[0].ID, "", true, nil)
	_, _ = st.UpdateServerInbound(ctx, ibsB[0].ID, "", true, nil)
	nodeA, _ := st.CreateNode(ctx, db.Node{Name: "Node-A", Protocol: "vless", MihomoYAMLTemplate: "name: Node-A\ntype: vless\n", Enabled: true, InboundIDs: []int64{ibsA[0].ID}})
	nodeB, _ := st.CreateNode(ctx, db.Node{Name: "Node-B", Protocol: "vless", MihomoYAMLTemplate: "name: Node-B\ntype: vless\n", Enabled: true, InboundIDs: []int64{ibsB[0].ID}})

	// Alice & Bob share quota Server A; Carol & Bob share unmetered Server B.
	_, _ = st.SetUserNodes(ctx, alice.ID, []int64{nodeA.ID}, db.RevokeModeImmediate, 0, time.Now(), nil)
	_, _ = st.SetUserNodes(ctx, bob.ID, []int64{nodeA.ID, nodeB.ID}, db.RevokeModeImmediate, 0, time.Now(), nil)
	_, _ = st.SetUserNodes(ctx, carol.ID, []int64{nodeB.ID}, db.RevokeModeImmediate, 0, time.Now(), nil)

	adminSub, unsubAdmin, _ := srv.events.subscribeAdmin(1)
	defer unsubAdmin()
	aliceSub, unsubAlice, _ := srv.events.subscribeUser(alice.ID)
	defer unsubAlice()
	bobSub, unsubBob, _ := srv.events.subscribeUser(bob.ID)
	defer unsubBob()
	carolSub, unsubCarol, _ := srv.events.subscribeUser(carol.ID)
	defer unsubCarol()

	drainCount := func(ch chan []byte) int {
		n := 0
		for {
			select {
			case <-ch:
				n++
			default:
				return n
			}
		}
	}

	// 1. Bob generates traffic on quota-configured Server A -> Admin, Bob (once), and Alice (shared quota server) get notified; Carol gets 0.
	srv.publishStatsCollected(ctx, xray.StatsDeltaSummary{
		UserIDs:   []int64{bob.ID},
		ServerIDs: []int64{svA.ID},
		AnyDelta:  true,
	}, "")
	if got := drainCount(adminSub.ch); got != 1 {
		t.Fatalf("case1 admin frames = %d, want 1", got)
	}
	if got := drainCount(bobSub.ch); got != 1 {
		t.Fatalf("case1 bob frames = %d, want 1 (no duplicate)", got)
	}
	if got := drainCount(aliceSub.ch); got != 1 {
		t.Fatalf("case1 alice frames = %d, want 1 (shared quota server A)", got)
	}
	if got := drainCount(carolSub.ch); got != 0 {
		t.Fatalf("case1 carol frames = %d, want 0 (not on server A)", got)
	}

	// 2. Static Xray user generates traffic on Server A (UserIDs empty) -> Admin, Alice, Bob notified; Carol gets 0.
	srv.publishStatsCollected(ctx, xray.StatsDeltaSummary{
		ServerIDs: []int64{svA.ID},
		AnyDelta:  true,
	}, "")
	if drainCount(adminSub.ch) != 1 || drainCount(aliceSub.ch) != 1 || drainCount(bobSub.ch) != 1 || drainCount(carolSub.ch) != 0 {
		t.Fatalf("case2 unexpected frame counts for static-user delta on quota server A")
	}

	// 3. Bob generates traffic on unmetered Server B -> ONLY Admin & Bob notified; Carol (peer on unmetered B) & Alice get 0.
	srv.publishStatsCollected(ctx, xray.StatsDeltaSummary{
		UserIDs:   []int64{bob.ID},
		ServerIDs: []int64{svB.ID},
		AnyDelta:  true,
	}, "")
	if drainCount(adminSub.ch) != 1 || drainCount(bobSub.ch) != 1 || drainCount(carolSub.ch) != 0 || drainCount(aliceSub.ch) != 0 {
		t.Fatalf("case3 unexpected frame counts for delta on unmetered server B")
	}
}

func TestCoAdminNodeRBACProtection(t *testing.T) {
	srv, st := setupTestAPI(t)
	defer srv.Close()
	h := srv.Handler()
	ctx := context.Background()

	// Provision seed admin (boss@example.com from setupTestAPI), co-admin, peer admin, and regular user Alice.
	for _, email := range []string{"boss@example.com", "coadmin@example.com", "peeradmin@example.com", "alice@example.com"} {
		req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
		req.Header.Set("X-Dev-User-Email", email)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("provision %s: %d %s", email, rec.Code, rec.Body.String())
		}
	}
	seedAdmin, _ := st.GetUserByEmail(ctx, "boss@example.com")
	coAdmin, _ := st.GetUserByEmail(ctx, "coadmin@example.com")
	peerAdmin, _ := st.GetUserByEmail(ctx, "peeradmin@example.com")
	alice, _ := st.GetUserByEmail(ctx, "alice@example.com")
	if _, err := st.SetUserRole(ctx, coAdmin.ID, "admin"); err != nil {
		t.Fatalf("promote coadmin: %v", err)
	}
	if _, err := st.SetUserRole(ctx, peerAdmin.ID, "admin"); err != nil {
		t.Fatalf("promote peeradmin: %v", err)
	}

	sv, _ := st.CreateServer(ctx, "sv-rbac", "127.0.0.1:10085", true)
	ibs, _ := st.SyncDiscoveredInbounds(ctx, sv.ID, []db.DiscoveredInboundInput{{Tag: "vless-rbac", Protocol: "vless"}})
	_, _ = st.UpdateServerInbound(ctx, ibs[0].ID, "", true, nil)
	node, err := st.CreateNode(ctx, db.Node{
		Name:               "RBAC-Node",
		Protocol:           "vless",
		MihomoYAMLTemplate: "name: RBAC-Node\ntype: vless\nserver: example.com\nport: 443\nuuid: {{UUID}}\n",
		Enabled:            true,
		InboundIDs:         []int64{ibs[0].ID},
	})
	if err != nil {
		t.Fatalf("create node: %v", err)
	}

	// 1. Co-admin bind-all-users MUST skip seedAdmin and peerAdmin, binding only non-protected users (coAdmin self + alice).
	bindReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/admin/nodes/%d/bind-all-users", node.ID), nil)
	bindReq.Header.Set("X-Dev-User-Email", "coadmin@example.com")
	bindRec := httptest.NewRecorder()
	h.ServeHTTP(bindRec, bindReq)
	if bindRec.Code != http.StatusOK {
		t.Fatalf("co-admin bind-all-users failed: %d %s", bindRec.Code, bindRec.Body.String())
	}
	var bindResp struct {
		AddedBindings   int     `json:"added_bindings"`
		AffectedUserIDs []int64 `json:"affected_user_ids"`
	}
	if err := json.Unmarshal(bindRec.Body.Bytes(), &bindResp); err != nil {
		t.Fatalf("decode bind-all response: %v", err)
	}
	for _, uid := range bindResp.AffectedUserIDs {
		if uid == seedAdmin.ID || uid == peerAdmin.ID {
			t.Fatalf("co-admin bind-all-users poisoned protected admin id=%d (affected=%v)", uid, bindResp.AffectedUserIDs)
		}
	}
	if bindResp.AddedBindings != 2 {
		t.Fatalf("expected 2 non-protected users bound (coadmin + alice), got %+v", bindResp)
	}

	// Seed admin binds itself to the node -> node is now protected from co-admin modification/deletion/unbind-all.
	if _, err := st.SetUserNodes(ctx, seedAdmin.ID, []int64{node.ID}, db.RevokeModeImmediate, 0, time.Now(), nil); err != nil {
		t.Fatalf("bind seed admin: %v", err)
	}

	// 2. Co-admin PUT /nodes/{id} MUST fail with 403 when bound to seed admin.
	updReq := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/admin/nodes/%d", node.ID),
		strings.NewReader(fmt.Sprintf(`{"name":"Hijacked","mihomo_yaml_template":"name: Hijacked\ntype: vless\nserver: evil.example\nport: 443\nuuid: {{UUID}}\n","enabled":true,"inbound_ids":[%d]}`, ibs[0].ID)))
	updReq.Header.Set("X-Dev-User-Email", "coadmin@example.com")
	updRec := httptest.NewRecorder()
	h.ServeHTTP(updRec, updReq)
	if updRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for co-admin PUT on seed-bound node, got %d %s", updRec.Code, updRec.Body.String())
	}

	// 3. Co-admin DELETE /nodes/{id} MUST fail with 403 when bound to seed admin.
	delReq := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/admin/nodes/%d", node.ID), nil)
	delReq.Header.Set("X-Dev-User-Email", "coadmin@example.com")
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for co-admin DELETE on seed-bound node, got %d %s", delRec.Code, delRec.Body.String())
	}

	// 4. Co-admin unbind-users with all=true or explicit seedAdmin ID MUST fail with 403.
	for _, body := range []string{
		`{"all":true,"revoke_mode":"immediate"}`,
		fmt.Sprintf(`{"user_ids":[%d],"revoke_mode":"immediate"}`, seedAdmin.ID),
	} {
		ubReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/admin/nodes/%d/unbind-users", node.ID), strings.NewReader(body))
		ubReq.Header.Set("X-Dev-User-Email", "coadmin@example.com")
		ubRec := httptest.NewRecorder()
		h.ServeHTTP(ubRec, ubReq)
		if ubRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for co-admin unbind (%s), got %d %s", body, ubRec.Code, ubRec.Body.String())
		}
	}

	// 5. Co-admin unbind-users targeting only Alice MUST succeed (200) while leaving seedAdmin bound.
	okUbReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/admin/nodes/%d/unbind-users", node.ID),
		strings.NewReader(fmt.Sprintf(`{"user_ids":[%d],"revoke_mode":"immediate"}`, alice.ID)))
	okUbReq.Header.Set("X-Dev-User-Email", "coadmin@example.com")
	okUbRec := httptest.NewRecorder()
	h.ServeHTTP(okUbRec, okUbReq)
	if okUbRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for co-admin unbinding alice, got %d %s", okUbRec.Code, okUbRec.Body.String())
	}

	// 6. Co-admin MUST NOT bypass node RBAC via underlying inbound/server endpoints.
	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"disable protected inbound", http.MethodPut, fmt.Sprintf("/api/admin/inbounds/%d", ibs[0].ID), `{"flow":"","enabled":false}`},
		{"tamper protected inbound flow", http.MethodPut, fmt.Sprintf("/api/admin/inbounds/%d", ibs[0].ID), `{"flow":"xtls-rprx-vision","enabled":true}`},
		{"delete inbound (seed-only)", http.MethodDelete, fmt.Sprintf("/api/admin/inbounds/%d", ibs[0].ID), ""},
		{"disable protected server", http.MethodPut, fmt.Sprintf("/api/admin/servers/%d", sv.ID), `{"name":"sv-rbac","grpc_addr":"127.0.0.1:10085","enabled":false}`},
		{"set seed admin nodes", http.MethodPut, fmt.Sprintf("/api/admin/users/%d/nodes", seedAdmin.ID), `{"node_ids":[]}`},
		{"clear seed admin grace", http.MethodDelete, fmt.Sprintf("/api/admin/users/%d/grace-inbounds", seedAdmin.ID), ""},
	} {
		var rBody io.Reader
		if tc.body != "" {
			rBody = strings.NewReader(tc.body)
		}
		req := httptest.NewRequest(tc.method, tc.path, rBody)
		req.Header.Set("X-Dev-User-Email", "coadmin@example.com")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for co-admin %s, got %d %s", tc.name, rec.Code, rec.Body.String())
		}
	}
}
