package api

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"subman/internal/agent"
	"subman/internal/config"
	"subman/internal/db"
	"subman/internal/pqws"
	"subman/internal/xray"
	"subman/internal/xrayapi"

	"github.com/coder/websocket"
)

type stubXrayClient struct {
	mu       sync.Mutex
	inbounds []xrayapi.InboundInfo
	users    map[string]map[string]xrayapi.InboundUser // tag -> email -> user
	stats    []xrayapi.StatEntry
	online   []xrayapi.UserOnlineStat
	uptime   uint32
}

func newStubXrayClient() *stubXrayClient {
	return &stubXrayClient{
		inbounds: []xrayapi.InboundInfo{{Tag: "vless-edge", Protocol: "vless"}},
		users:    map[string]map[string]xrayapi.InboundUser{"vless-edge": {}},
		uptime:   1234,
	}
}

func (c *stubXrayClient) AddUser(_ context.Context, tag, email, _, uuid, flow string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.users[tag] == nil {
		c.users[tag] = map[string]xrayapi.InboundUser{}
	}
	c.users[tag][email] = xrayapi.InboundUser{Email: email, UUID: uuid, Flow: flow}
	return nil
}

func (c *stubXrayClient) RemoveUser(_ context.Context, tag, email string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.users[tag], email)
	return nil
}

func (c *stubXrayClient) GetInboundUsers(_ context.Context, tag string) ([]xrayapi.InboundUser, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]xrayapi.InboundUser, 0, len(c.users[tag]))
	for _, u := range c.users[tag] {
		out = append(out, u)
	}
	return out, nil
}

func (c *stubXrayClient) ListInbounds(_ context.Context) ([]xrayapi.InboundInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]xrayapi.InboundInfo(nil), c.inbounds...), nil
}

func (c *stubXrayClient) QueryStats(_ context.Context, _ string, reset bool) ([]xrayapi.StatEntry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := append([]xrayapi.StatEntry(nil), c.stats...)
	if reset {
		c.stats = nil
	}
	return out, nil
}

func (c *stubXrayClient) GetSysStats(_ context.Context) (xrayapi.SysStats, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return xrayapi.SysStats{UptimeSec: c.uptime, AllocBytes: 12 << 20, NumGoroutine: 42}, nil
}

func (c *stubXrayClient) GetUsersStats(_ context.Context, _, _ bool) ([]xrayapi.UserOnlineStat, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]xrayapi.UserOnlineStat(nil), c.online...), nil
}
func (c *stubXrayClient) ResetConnectBackoff(_ context.Context) {}
func (c *stubXrayClient) Close() error                          { return nil }

func TestAgentEndToEndEnrollSyncStatsOnlineRestartAndRevoke(t *testing.T) {
	srv, st := setupTestAPI(t)
	defer srv.Close()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	ctx := context.Background()

	// 1. Stealth: non-WS probe to /agent/ws MUST return opaque empty 404 (no 405/Allow).
	probeResp, err := http.Post(ts.URL+"/agent/ws", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("probe /agent/ws: %v", err)
	}
	_ = probeResp.Body.Close()
	if probeResp.StatusCode != http.StatusNotFound || probeResp.Header.Get("Allow") != "" {
		t.Fatalf("expected opaque 404 on /agent/ws probe, got %d Allow=%q", probeResp.StatusCode, probeResp.Header.Get("Allow"))
	}

	// Provision seed admin, co-admin, and regular user Alice.
	for _, email := range []string{"boss@example.com", "coadmin@example.com", "alice@example.com"} {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/me", nil)
		req.Header.Set("X-Dev-User-Email", email)
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("provision %s failed: err=%v", email, err)
		}
		_ = resp.Body.Close()
	}
	coAdmin, _ := st.GetUserByEmail(ctx, "coadmin@example.com")
	alice, _ := st.GetUserByEmail(ctx, "alice@example.com")
	_, _ = st.SetUserRole(ctx, coAdmin.ID, "admin")

	// 2. Co-admin CANNOT create an agent server (403).
	coReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/api/admin/servers",
		strings.NewReader(`{"name":"edge-jp","mode":"agent","enabled":true}`))
	coReq.Header.Set("X-Dev-User-Email", "coadmin@example.com")
	coResp, err := http.DefaultClient.Do(coReq)
	if err != nil {
		t.Fatalf("co-admin create agent: %v", err)
	}
	_ = coResp.Body.Close()
	if coResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for co-admin creating agent server, got %d", coResp.StatusCode)
	}

	// 3. Seed admin creates an agent server and receives a one-time Pairing Bundle.
	crReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/api/admin/servers",
		strings.NewReader(`{"name":"edge-jp","mode":"agent","enabled":true}`))
	crReq.Header.Set("X-Dev-User-Email", "boss@example.com")
	crResp, err := http.DefaultClient.Do(crReq)
	if err != nil {
		t.Fatalf("seed admin create agent: %v", err)
	}
	defer crResp.Body.Close()
	if crResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for agent server create, got %d", crResp.StatusCode)
	}
	var pairResp struct {
		Server        db.Server `json:"server"`
		PairingBundle string    `json:"pairing_bundle"`
		ServerPubPin  string    `json:"server_pub_pin"`
	}
	if err := json.UnmarshalRead(crResp.Body, &pairResp); err != nil {
		t.Fatalf("decode pairing response: %v", err)
	}
	if pairResp.Server.Mode != db.ServerModeAgent || pairResp.Server.AgentState != db.AgentStatePending || pairResp.PairingBundle == "" {
		t.Fatalf("unexpected pairing response: %+v", pairResp)
	}

	// Co-admin CANNOT reset pairing or revoke agent (403).
	for _, action := range []string{"reset-pairing", "revoke"} {
		r, _ := http.NewRequestWithContext(ctx, http.MethodPost,
			fmt.Sprintf("%s/api/admin/servers/%d/agent/%s", ts.URL, pairResp.Server.ID, action), nil)
		r.Header.Set("X-Dev-User-Email", "coadmin@example.com")
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatalf("co-admin %s: %v", action, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for co-admin %s, got %d", action, resp.StatusCode)
		}
	}

	// 4. Enroll agent using the Pairing Bundle (rewriting URL host to httptest server).
	bundle, err := pqws.DecodePairingBundle(pairResp.PairingBundle)
	if err != nil {
		t.Fatalf("decode pairing bundle: %v", err)
	}
	bundle.URL = "ws" + strings.TrimPrefix(ts.URL, "http") + "/agent/ws"

	idFile, err := agent.Enroll(ctx, bundle, "", "", "127.0.0.1:10085", "", "v0.5.1-test")
	if err != nil {
		t.Fatalf("agent enroll failed: %v", err)
	}

	// Replaying the same one-time bundle MUST fail!
	if _, err := agent.Enroll(ctx, bundle, "", "", "127.0.0.1:10085", "", "v0.5.1-test"); err == nil {
		t.Fatalf("expected replayed one-time pairing bundle to fail")
	}

	// 5. Start agent.Runner connected to real Server AgentHub over PQ E2EE WS.
	stub := newStubXrayClient()
	runner := agent.NewRunnerWithClient(idFile, "v0.5.1-test", stub, nil)
	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()
	go func() { _ = runner.Run(runCtx) }()

	// Wait for agent to come online in AgentHub.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if st := srv.xrayMgr.AgentHub().Status(pairResp.Server.ID); st.Online {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !srv.xrayMgr.AgentHub().Status(pairResp.Server.ID).Online {
		t.Fatalf("agent did not come online in AgentHub")
	}

	// Wait for automatic inbound discovery on connect, enable inbound, create node bound to Alice.
	var edgeIB db.ServerInbound
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ibs, _ := st.ListServerInboundsByServer(ctx, pairResp.Server.ID)
		if len(ibs) == 1 {
			edgeIB = ibs[0]
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if edgeIB.ID == 0 {
		t.Fatalf("expected vless-edge inbound auto-discovered via agent")
	}
	if _, err := st.UpdateServerInbound(ctx, edgeIB.ID, "xtls-rprx-vision", true, nil); err != nil {
		t.Fatalf("enable edgeIB: %v", err)
	}
	node, err := st.CreateNode(ctx, db.Node{
		Name: "Edge-JP", Protocol: "vless",
		MihomoYAMLTemplate: "name: Edge-JP\ntype: vless\nserver: jp.example\nport: 443\nuuid: {{UUID}}\n",
		Enabled:            true, InboundIDs: []int64{edgeIB.ID},
	})
	if err != nil {
		t.Fatalf("create Edge-JP node: %v", err)
	}
	if _, err := st.SetUserNodes(ctx, alice.ID, []int64{node.ID}, db.RevokeModeImmediate, 0, time.Now(), nil); err != nil {
		t.Fatalf("bind alice to Edge-JP: %v", err)
	}

	// 6. SyncServer pushes Alice over PQ WS in 1 RTT.
	syncRes := srv.xrayMgr.SyncServer(ctx, pairResp.Server.ID)
	if syncRes.Error != "" || syncRes.Added != 1 {
		t.Fatalf("expected SyncServer Added=1 via agent, got %+v", syncRes)
	}
	stub.mu.Lock()
	pushed := stub.users["vless-edge"][alice.XrayEmail()]
	stub.mu.Unlock()
	if pushed.UUID != alice.XrayUUID || pushed.Flow != "xtls-rprx-vision" {
		t.Fatalf("unexpected user pushed to remote agent xray: %+v", pushed)
	}

	// 7. CollectStatsAll pulls stats over PQ WS and persists to SQLite.
	stub.mu.Lock()
	stub.stats = []xrayapi.StatEntry{
		{Name: "user>>>" + alice.XrayEmail() + ">>>traffic>>>downlink", Value: 4096},
		{Name: "inbound>>>vless-edge>>>traffic>>>downlink", Value: 4096},
	}
	stub.online = []xrayapi.UserOnlineStat{
		{Email: alice.XrayEmail(), IPs: []xrayapi.UserOnlineIPEntry{{IP: "203.0.113.5", LastSeen: time.Now().Unix()}}},
	}
	stub.mu.Unlock()

	delta, err := srv.xrayMgr.CollectStatsAll(ctx)
	if err != nil && !strings.Contains(err.Error(), "19999") {
		t.Fatalf("unexpected CollectStatsAll error: %v", err)
	}
	if !delta.AnyDelta || len(delta.UserIDs) != 1 || delta.UserIDs[0] != alice.ID {
		t.Fatalf("expected Alice traffic delta via agent, got %+v", delta)
	}

	// 8. GetOnlineSnapshot pulls online IP via agent in 1 RTT.
	snap := srv.xrayMgr.GetOnlineSnapshot(ctx)
	if snap.OnlineUsersCount != 1 || snap.Users[0].Email != "alice@example.com" || snap.Users[0].IPs[0].IP != "203.0.113.5" {
		t.Fatalf("unexpected online snapshot via agent: %+v", snap)
	}

	// 9. ListServerRuntimeInfo pulls remote uptime & alloc via agent.
	rtMap := srv.xrayMgr.ListServerRuntimeInfo(ctx, []db.Server{pairResp.Server}, true)
	if rtMap[pairResp.Server.ID].UptimeSec != 1234 {
		t.Fatalf("expected remote uptime=1234 via agent, got %+v", rtMap[pairResp.Server.ID])
	}

	// 10. Simulate Xray restart on remote VPS (clear in-memory users + SIGUSR1 NotifyXrayRestart) -> Server replays Alice!
	stub.mu.Lock()
	stub.users["vless-edge"] = map[string]xrayapi.InboundUser{}
	stub.mu.Unlock()
	runner.NotifyXrayRestart("sigusr1")

	deadline = time.Now().Add(5 * time.Second)
	replayed := false
	for time.Now().Before(deadline) {
		stub.mu.Lock()
		_, replayed = stub.users["vless-edge"][alice.XrayEmail()]
		stub.mu.Unlock()
		if replayed {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !replayed {
		t.Fatalf("expected remote xray restart event to trigger immediate user replay")
	}

	// 11. Seed admin revokes agent -> live WS disconnects immediately!
	revReq, _ := http.NewRequestWithContext(ctx, http.MethodPost,
		fmt.Sprintf("%s/api/admin/servers/%d/agent/revoke", ts.URL, pairResp.Server.ID), nil)
	revReq.Header.Set("X-Dev-User-Email", "boss@example.com")
	revResp, err := http.DefaultClient.Do(revReq)
	if err != nil || revResp.StatusCode != http.StatusOK {
		t.Fatalf("revoke agent failed: err=%v", err)
	}
	_ = revResp.Body.Close()

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !srv.xrayMgr.AgentHub().Status(pairResp.Server.ID).Online {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if srv.xrayMgr.AgentHub().Status(pairResp.Server.ID).Online {
		t.Fatalf("revoked agent session should be disconnected immediately")
	}
}

func TestAgentWSProductionFailClosedWithoutCFServiceToken(t *testing.T) {
	st, err := db.Open(t.TempDir() + "/prod.db")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	// Production CF Access mode WITHOUT agent_cf_access_audience configured -> ALL /agent/ws
	// requests (external, proxied, and direct loopback alike) MUST fail closed with opaque 404.
	cfg := config.Default()
	cfg.CFAccessTeamDomain = "demo.cloudflareaccess.com"
	cfg.CFAccessAudience = "panel-aud-123"
	cfg.AdminEmails = []string{"boss@example.com"}
	mgr := xray.NewManager(st, time.Minute, time.Minute, nil)
	defer mgr.Close()
	srv := NewServer(cfg, st, mgr, nil, BuildInfo{Version: "test"}, nil)
	defer srv.Close()

	for _, tc := range []struct {
		name       string
		remoteAddr string
		proxyHdr   string
	}{
		{"non-loopback", "198.51.100.20:54321", ""},
		{"proxied loopback", "127.0.0.1:54321", "CF-Connecting-IP"},
		{"direct loopback", "127.0.0.1:54321", ""},
	} {
		req := httptest.NewRequest(http.MethodGet, "/agent/ws", nil)
		req.RemoteAddr = tc.remoteAddr
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Sec-WebSocket-Version", "13")
		req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		if tc.proxyHdr != "" {
			req.Header.Set(tc.proxyHdr, "203.0.113.9")
		}
		req.AddCookie(&http.Cookie{Name: "CF_Authorization", Value: "fake-human-cookie"})
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected opaque 404 for %s /agent/ws, got %d", tc.name, rec.Code)
		}
	}
}

func TestAgentSecurityHardeningRegressions(t *testing.T) {
	// 1. Config.Validate MUST isolate agent_cf_* from sub_cf_*.
	baseCfg := config.Default()
	baseCfg.CFAccessTeamDomain = "demo.cloudflareaccess.com"
	baseCfg.CFAccessAudience = "panel-aud"
	baseCfg.SubCFAccessAudience = "sub-aud"
	baseCfg.SubCFClientID = "sub-id.access"
	baseCfg.SubCFClientSecret = "sub-secret"
	baseCfg.AgentCFAccessAudience = "sub-aud" // collides with sub AUD
	baseCfg.AgentCFClientID = "agent-id.access"
	if err := baseCfg.Validate(); err == nil {
		t.Fatalf("expected Config.Validate to reject agent_cf_access_audience == sub_cf_access_audience")
	}
	baseCfg.AgentCFAccessAudience = "agent-aud"
	baseCfg.AgentCFClientID = "SUB-ID.access" // collides with sub ClientID (case-insensitive)
	if err := baseCfg.Validate(); err == nil {
		t.Fatalf("expected Config.Validate to reject agent_cf_client_id == sub_cf_client_id")
	}
	baseCfg.AgentCFClientID = "agent-id.access"
	if err := baseCfg.Validate(); err != nil {
		t.Fatalf("expected distinct agent/sub/panel CF config to pass, got %v", err)
	}
	// Untrimmed whitespace MUST NOT bypass CF AUD isolation.
	wsCfg := baseCfg
	wsCfg.AgentCFAccessAudience = " panel-aud "
	if err := wsCfg.Validate(); err == nil {
		t.Fatalf("expected Config.Validate to reject whitespace-padded panel AUD collision")
	}

	// 2. SPA handler MUST return opaque 404 for /agent/ws/ (never 200 index.html),
	//    and /agent/ws MUST reject browser Origin headers with opaque 404 even in dev mode,
	//    and /healthz MUST reject True-Client-IP / X-Forwarded-Host proxy headers.
	st, err := db.Open(filepath.Join(t.TempDir(), "spa.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	cfg := config.Default()
	cfg.DevAuthEmail = "boss@example.com"
	cfg.AdminEmails = []string{"boss@example.com"}
	mgr := xray.NewManager(st, time.Minute, time.Minute, nil)
	defer mgr.Close()
	fakeWeb := fstest.MapFS{"index.html": {Data: []byte("<html>spa</html>")}}
	srv := NewServer(cfg, st, mgr, fakeWeb, BuildInfo{Version: "test"}, nil)
	defer srv.Close()

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/agent/ws/", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected opaque 404 for POST /agent/ws/ with SPA fallback, got %d body=%q", rec.Code, rec.Body.String())
	}

	originReq := httptest.NewRequest(http.MethodGet, "/agent/ws", nil)
	originReq.Header.Set("Upgrade", "websocket")
	originReq.Header.Set("Connection", "Upgrade")
	originReq.Header.Set("Sec-WebSocket-Version", "13")
	originReq.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	originReq.Header.Set("Origin", "https://evil.example")
	originRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(originRec, originReq)
	if originRec.Code != http.StatusNotFound {
		t.Fatalf("expected opaque 404 for browser Origin /agent/ws upgrade, got %d", originRec.Code)
	}

	for _, hdr := range []string{"True-Client-IP", "X-Forwarded-Host", "CF-Visitor"} {
		hzReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		hzReq.RemoteAddr = "127.0.0.1:54321"
		hzReq.Header.Set(hdr, "proxy-val")
		hzRec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(hzRec, hzReq)
		if hzRec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for proxied /healthz with %s, got %d", hdr, hzRec.Code)
		}
	}

	// 3. AgentHub DisconnectGen blocks stale RegisterIfUnchanged after Disconnect (TOCTOU closed).
	gen := mgr.AgentHub().DisconnectGen(99)
	mgr.AgentHub().Disconnect(99, "revoked")
	if mgr.AgentHub().DisconnectGen(99) == gen {
		t.Fatalf("expected Disconnect to increment DisconnectGen")
	}

	// 4. agent.LoadIdentity MUST reject overly permissive permissions (0644) and symlinks.
	tmpDir := t.TempDir()
	idPath := filepath.Join(tmpDir, "identity.json")
	if err := os.WriteFile(idPath, []byte(`{}`), 0o644); err != nil {
		t.Fatalf("write loose identity: %v", err)
	}
	if _, err := agent.LoadIdentity(idPath); err == nil || !strings.Contains(err.Error(), "insecure permissions") {
		t.Fatalf("expected LoadIdentity to reject 0644 file, got err=%v", err)
	}
	symPath := filepath.Join(tmpDir, "identity-link.json")
	if err := os.Symlink(idPath, symPath); err == nil {
		if _, err := agent.LoadIdentity(symPath); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("expected LoadIdentity to reject symlink, got err=%v", err)
		}
	}
}

func TestAgentWSRateLimiterAndTwoPhaseEnrollSave(t *testing.T) {
	srv, st := setupTestAPI(t)
	defer srv.Close()
	// Configure tightened per-IP limiter BEFORE starting httptest.Server (race-free under -race).
	srv.agentLimiter = newAgentHandshakeLimiter(time.Minute, 2, 2, 8)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	ctx := context.Background()

	// 1. Provision seed admin & create agent server.
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/me", nil)
	req.Header.Set("X-Dev-User-Email", "boss@example.com")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("provision admin: err=%v", err)
	}
	_ = resp.Body.Close()

	crReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/api/admin/servers",
		strings.NewReader(`{"name":"edge-2pc","mode":"agent","enabled":true}`))
	crReq.Header.Set("X-Dev-User-Email", "boss@example.com")
	crResp, err := http.DefaultClient.Do(crReq)
	if err != nil || crResp.StatusCode != http.StatusCreated {
		t.Fatalf("create agent server: err=%v", err)
	}
	var pairResp struct {
		Server        db.Server `json:"server"`
		PairingBundle string    `json:"pairing_bundle"`
	}
	if err := json.UnmarshalRead(crResp.Body, &pairResp); err != nil {
		t.Fatalf("decode pair response: %v", err)
	}
	_ = crResp.Body.Close()

	bundle, err := pqws.DecodePairingBundle(pairResp.PairingBundle)
	if err != nil {
		t.Fatalf("decode bundle: %v", err)
	}
	bundle.URL = "ws" + strings.TrimPrefix(ts.URL, "http") + "/agent/ws"

	// 2. EnrollAndSave against a symlink target MUST fail in prepare stage BEFORE burning server token.
	tmpDir := t.TempDir()
	realTarget := filepath.Join(tmpDir, "real.json")
	_ = os.WriteFile(realTarget, []byte(`{}`), 0o600)
	badSym := filepath.Join(tmpDir, "bad-link.json")
	if err := os.Symlink(realTarget, badSym); err == nil {
		if _, err := agent.EnrollAndSave(ctx, badSym, bundle, "", "", "127.0.0.1:10085", "", "v0.7.0"); err == nil {
			t.Fatalf("expected EnrollAndSave to reject symlink identity target")
		}
		// Server must STILL be in pending state (token NOT burned).
		sv, err := st.GetServer(ctx, pairResp.Server.ID)
		if err != nil || sv.AgentState != db.AgentStatePending {
			t.Fatalf("expected server to remain pending after local prepare failure, got state=%s err=%v", sv.AgentState, err)
		}
	}

	// 3. Retry EnrollAndSave to a real path succeeds and writes 0600 file cleanly.
	goodPath := filepath.Join(tmpDir, "identity.json")
	id, err := agent.EnrollAndSave(ctx, goodPath, bundle, "", "", "127.0.0.1:10085", "", "v0.7.0")
	if err != nil {
		t.Fatalf("EnrollAndSave retry failed: %v", err)
	}
	loaded, err := agent.LoadIdentity(goodPath)
	if err != nil || loaded.AgentPSK != id.AgentPSK {
		t.Fatalf("LoadIdentity mismatch after EnrollAndSave: err=%v", err)
	}

	// 4. Exceeding per-IP failed handshake limit (2) MUST trigger stealth opaque 404 (never 429),
	//    while a clean peer IP MUST remain unaffected (zero cross-IP DoS).
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/agent/ws"
	wrongPSK, _ := pqws.RandomBytes(32)
	for i := range 2 {
		c, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
			HTTPHeader: http.Header{"CF-Connecting-IP": {"198.51.100.10"}},
		})
		if err != nil {
			t.Fatalf("failed handshake attempt %d dial error: %v", i+1, err)
		}
		if _, err := pqws.ClientAuth(ctx, c, id.AgentID, "v0.7.0", wrongPSK); err == nil {
			t.Fatalf("wrong PSK must fail")
		}
		_ = c.CloseNow()
	}

	// Wait briefly for server handler goroutine to record the 2nd failure for 198.51.100.10.
	var blockedStatus int
	for range 30 {
		c, httpResp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
			HTTPHeader: http.Header{"CF-Connecting-IP": {"198.51.100.10"}},
		})
		if httpResp != nil && httpResp.Body != nil {
			_ = httpResp.Body.Close()
		}
		if err == nil {
			_ = c.CloseNow()
		} else if httpResp != nil {
			blockedStatus = httpResp.StatusCode
			if blockedStatus == http.StatusNotFound {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if blockedStatus != http.StatusNotFound {
		t.Fatalf("expected opaque 404 after exceeding failed handshake budget, got status=%d", blockedStatus)
	}

	// Clean peer IP 203.0.113.55 MUST still authenticate cleanly.
	cleanWS, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"CF-Connecting-IP": {"203.0.113.55"}},
	})
	if err != nil {
		t.Fatalf("clean peer IP was wrongly blocked by another IP's failures: %v", err)
	}
	pskBytes, _ := id.RawPSK()
	defer pqws.ZeroBytes(pskBytes)
	cleanSC, err := pqws.ClientAuth(ctx, cleanWS, id.AgentID, "v0.7.0", pskBytes)
	if err != nil {
		t.Fatalf("clean peer IP auth failed: %v", err)
	}
	_ = cleanSC.Close(websocket.StatusNormalClosure, "done")

	// 5. Per-IP concurrent handshake cap isolates slow-loris floods to the offending IP.
	lim := newAgentHandshakeLimiter(time.Minute, 10, 2, 8)
	if !lim.AcquireHandshake("198.51.100.1") {
		t.Fatalf("expected 1st slot for IP1 to succeed")
	}
	if !lim.AcquireHandshake("198.51.100.1") {
		t.Fatalf("expected 2nd slot for IP1 to succeed")
	}
	if lim.AcquireHandshake("198.51.100.1") {
		t.Fatalf("3rd concurrent handshake for IP1 MUST be rejected by per-IP cap")
	}
	if !lim.AcquireHandshake("203.0.113.2") {
		t.Fatalf("healthy IP2 MUST still acquire handshake slot when IP1 is capped")
	}
	lim.ReleaseHandshake("198.51.100.1")
	lim.ReleaseHandshake("198.51.100.1")
	lim.ReleaseHandshake("203.0.113.2")

	// 6. Malformed RFC 6455 Upgrade probes (missing headers, duplicate Sec-WebSocket-Key, HTTP/1.0)
	//    MUST all return opaque empty 404 (never 400/426).
	malReq := httptest.NewRequest(http.MethodGet, "/agent/ws", nil)
	malReq.Header.Set("Upgrade", "websocket")
	malRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(malRec, malReq)
	if malRec.Code != http.StatusNotFound || malRec.Body.Len() != 0 {
		t.Fatalf("expected opaque empty 404 for malformed WS upgrade, got %d body=%q", malRec.Code, malRec.Body.String())
	}

	dupKeyReq := httptest.NewRequest(http.MethodGet, "/agent/ws", nil)
	dupKeyReq.Header.Set("Upgrade", "websocket")
	dupKeyReq.Header.Set("Connection", "Upgrade")
	dupKeyReq.Header.Set("Sec-WebSocket-Version", "13")
	dupKeyReq.Header.Add("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	dupKeyReq.Header.Add("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	dupKeyRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(dupKeyRec, dupKeyReq)
	if dupKeyRec.Code != http.StatusNotFound || dupKeyRec.Body.Len() != 0 {
		t.Fatalf("expected opaque empty 404 for duplicate Sec-WebSocket-Key, got %d body=%q", dupKeyRec.Code, dupKeyRec.Body.String())
	}

	http10Req := httptest.NewRequest(http.MethodGet, "/agent/ws", nil)
	http10Req.ProtoMajor, http10Req.ProtoMinor = 1, 0
	http10Req.Header.Set("Upgrade", "websocket")
	http10Req.Header.Set("Connection", "Upgrade")
	http10Req.Header.Set("Sec-WebSocket-Version", "13")
	http10Req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	http10Rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(http10Rec, http10Req)
	if http10Rec.Code != http.StatusNotFound || http10Rec.Body.Len() != 0 {
		t.Fatalf("expected opaque empty 404 for HTTP/1.0 WS upgrade, got %d body=%q", http10Rec.Code, http10Rec.Body.String())
	}

	nbspVerReq := httptest.NewRequest(http.MethodGet, "/agent/ws", nil)
	nbspVerReq.Header.Set("Upgrade", "websocket")
	nbspVerReq.Header.Set("Connection", "Upgrade")
	nbspVerReq.Header.Set("Sec-WebSocket-Version", "13\u00a0")
	nbspVerReq.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	nbspVerRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(nbspVerRec, nbspVerReq)
	if nbspVerRec.Code != http.StatusNotFound || nbspVerRec.Body.Len() != 0 {
		t.Fatalf("expected opaque empty 404 for obs-text NBSP Sec-WebSocket-Version, got %d body=%q", nbspVerRec.Code, nbspVerRec.Body.String())
	}
}
