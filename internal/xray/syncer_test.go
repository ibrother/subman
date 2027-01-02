package xray

import (
	"context"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"

	"subman/internal/db"
)

// fakeXrayServer speaks real Xray-core gRPC wire protocol over loopback TCP for end-to-end tests.
type fakeXrayServer struct {
	mu                sync.Mutex
	users             map[string]map[string]InboundUser // tag -> email -> user
	stats             map[string]int64
	onlineIPs         map[string]map[string]int64 // stat name -> ip -> unix ts
	disableUsersStats bool
	usersStatsCalls   int
	grpcSrv           *grpc.Server
	addr              string
}

func startFakeXray(t *testing.T) *fakeXrayServer {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake xray: %v", err)
	}
	f := &fakeXrayServer{
		users: map[string]map[string]InboundUser{
			"vless-reality": {
				"static-admin@local": {Email: "static-admin@local", UUID: "static-uuid", Flow: "xtls-rprx-vision"},
			},
			"vless-xhttp": {},
		},
		stats:     map[string]int64{},
		onlineIPs: map[string]map[string]int64{},
	}

	srv := grpc.NewServer(
		grpc.ForceServerCodec(rawProtoCodec{}),
		grpc.UnknownServiceHandler(f.handleUnknown),
	)
	f.grpcSrv = srv
	f.addr = lis.Addr().String()
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() {
		srv.Stop()
		_ = lis.Close()
	})
	return f
}

func (f *fakeXrayServer) simulateRestart() {
	f.mu.Lock()
	defer f.mu.Unlock()
	// Wipe dynamic users on restart, keeping only static config.json user.
	f.users["vless-reality"] = map[string]InboundUser{
		"static-admin@local": {Email: "static-admin@local", UUID: "static-uuid", Flow: "xtls-rprx-vision"},
	}
	f.users["vless-xhttp"] = map[string]InboundUser{}
}

func (f *fakeXrayServer) handleUnknown(_ any, stream grpc.ServerStream) error {
	method, ok := grpc.MethodFromServerStream(stream)
	if !ok {
		return status.Error(codes.Internal, "missing method")
	}
	var req rawMessage
	if err := stream.RecvMsg(&req); err != nil {
		return err
	}

	switch method {
	case MethodAlterInbound:
		return f.handleAlterInbound(stream, req.Data)
	case MethodGetInboundUsers:
		return f.handleGetInboundUsers(stream, req.Data)
	case MethodListInbounds:
		return f.handleListInbounds(stream)
	case MethodQueryStats:
		return f.handleQueryStats(stream, req.Data)
	case MethodGetUsersStats:
		return f.handleGetUsersStats(stream, req.Data)
	default:
		return status.Errorf(codes.Unimplemented, "unknown method %s", method)
	}
}

func (f *fakeXrayServer) handleGetUsersStats(stream grpc.ServerStream, _ []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.usersStatsCalls++
	if f.disableUsersStats {
		return status.Error(codes.Unimplemented, "GetUsersStats not implemented")
	}
	var resp []byte
	for name, ips := range f.onlineIPs {
		if len(ips) == 0 {
			continue
		}
		_, rest, _ := strings.Cut(name, ">>>")
		email, _, _ := strings.Cut(rest, ">>>")

		var u []byte
		u = appendStringField(u, 1, email)
		for ip, ts := range ips {
			var entry []byte
			entry = appendStringField(entry, 1, ip)
			entry = appendVarintField(entry, 2, uint64(ts))
			u = appendBytesField(u, 2, entry)
		}
		resp = appendBytesField(resp, 1, u)
	}
	return stream.SendMsg(&rawMessage{Data: resp})
}

func (f *fakeXrayServer) handleAlterInbound(stream grpc.ServerStream, data []byte) error {
	var tag string
	var opType string
	var opVal []byte
	for len(data) > 0 {
		num, typ, n := protowire.ConsumeTag(data)
		if n < 0 {
			return status.Error(codes.InvalidArgument, "bad tag")
		}
		data = data[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			s, m := protowire.ConsumeString(data)
			tag = s
			data = data[m:]
		case num == 2 && typ == protowire.BytesType:
			b, m := protowire.ConsumeBytes(data)
			opType, opVal, _ = decodeTypedMessage(b)
			data = data[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, data)
			data = data[m:]
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	bucket, ok := f.users[tag]
	if !ok {
		return status.Errorf(codes.NotFound, "inbound %s not found", tag)
	}

	switch opType {
	case TypeAddUserOperation:
		_, _, n := protowire.ConsumeTag(opVal)
		rawU, _ := protowire.ConsumeBytes(opVal[n:])
		u, err := decodeUser(rawU)
		if err != nil {
			return status.Error(codes.InvalidArgument, err.Error())
		}
		if _, exists := bucket[u.Email]; exists {
			return status.Errorf(codes.AlreadyExists, "User %s already exists", u.Email)
		}
		bucket[u.Email] = u
	case TypeRemoveUserOperation:
		_, _, n := protowire.ConsumeTag(opVal)
		email, _ := protowire.ConsumeString(opVal[n:])
		if _, exists := bucket[email]; !exists {
			return status.Errorf(codes.NotFound, "User %s not found", email)
		}
		delete(bucket, email)
	default:
		return status.Errorf(codes.InvalidArgument, "unsupported op %s", opType)
	}
	return stream.SendMsg(&rawMessage{})
}

func (f *fakeXrayServer) handleGetInboundUsers(stream grpc.ServerStream, data []byte) error {
	var tag string
	for len(data) > 0 {
		num, typ, n := protowire.ConsumeTag(data)
		data = data[n:]
		if num == 1 && typ == protowire.BytesType {
			s, m := protowire.ConsumeString(data)
			tag = s
			data = data[m:]
		} else {
			m := protowire.ConsumeFieldValue(num, typ, data)
			data = data[m:]
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	bucket, ok := f.users[tag]
	if !ok {
		return status.Errorf(codes.NotFound, "inbound %s not found", tag)
	}
	var resp []byte
	for _, u := range bucket {
		ub, _ := encodeUser(u.Level, u.Email, "vless", u.UUID, u.Flow)
		resp = appendBytesField(resp, 1, ub)
	}
	return stream.SendMsg(&rawMessage{Data: resp})
}

func (f *fakeXrayServer) handleListInbounds(stream grpc.ServerStream) error {
	items := []struct {
		tag     string
		cfgType string
	}{
		{"api", "xray.proxy.dokodemo.Config"},
		{"vless-reality", TypeVLESSInboundConfig},
		{"vless-xhttp", TypeVLESSInboundConfig},
	}
	var resp []byte
	for _, item := range items {
		var cfg []byte
		cfg = appendStringField(cfg, 1, item.tag)
		cfg = appendBytesField(cfg, 3, encodeTypedMessage(item.cfgType, nil))
		resp = appendBytesField(resp, 1, cfg)
	}
	return stream.SendMsg(&rawMessage{Data: resp})
}

func (f *fakeXrayServer) handleQueryStats(stream grpc.ServerStream, data []byte) error {
	var reset bool
	for len(data) > 0 {
		num, typ, n := protowire.ConsumeTag(data)
		data = data[n:]
		if num == 2 && typ == protowire.VarintType {
			v, m := protowire.ConsumeVarint(data)
			reset = v != 0
			data = data[m:]
		} else {
			m := protowire.ConsumeFieldValue(num, typ, data)
			data = data[m:]
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	var resp []byte
	for name, val := range f.stats {
		var entry []byte
		entry = appendStringField(entry, 1, name)
		entry = appendVarintField(entry, 2, uint64(val))
		resp = appendBytesField(resp, 1, entry)
		if reset {
			f.stats[name] = 0
		}
	}
	return stream.SendMsg(&rawMessage{Data: resp})
}

func TestSyncerEndToEndGRPC(t *testing.T) {
	ctx := context.Background()
	fake := startFakeXray(t)

	store, err := db.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	if err := store.EnsureDefaultServer(ctx, fake.addr); err != nil {
		t.Fatalf("ensure server: %v", err)
	}
	servers, _ := store.ListServers(ctx)

	alice, _, err := store.GetOrProvisionUser(ctx, "alice@example.com", false, "11111111-1111-4111-8111-111111111111", "tok1")
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}

	// Pre-seed a stale panel-managed user on vless-xhttp to prove disabled inbounds purge u_* while keeping static users.
	fake.mu.Lock()
	fake.users["vless-xhttp"]["u_999"] = InboundUser{Email: "u_999", UUID: "99999999-9999-4999-8999-999999999999"}
	fake.mu.Unlock()

	mgr := NewManager(store, 15*time.Second, 60*time.Second, nil)
	defer mgr.Close()

	// 0. Discover supported inbounds (api dokodemo skipped, 2 vless inbounds persisted as disabled by default).
	errs := mgr.RefreshDiscoveredInbounds(ctx)
	if len(errs) != 0 {
		t.Fatalf("unexpected discovery errors: %v", errs)
	}
	persisted, err := store.ListServerInboundsByServer(ctx, servers[0].ID)
	if err != nil || len(persisted) != 2 {
		t.Fatalf("expected 2 persisted inbounds, got %+v err=%v", persisted, err)
	}
	ibByTag := map[string]db.ServerInbound{}
	for _, ib := range persisted {
		if ib.Enabled {
			t.Fatalf("expected newly discovered inbound %s to default to disabled", ib.InboundTag)
		}
		ibByTag[ib.InboundTag] = ib
	}

	// 1. SyncAll while both inbounds are disabled: adds 0, purges stale u_999, keeps static-admin@local.
	rep := mgr.SyncAll(ctx)
	if len(rep.Results) != 1 || rep.Results[0].Error != "" || rep.Results[0].Added != 0 || rep.Results[0].Removed != 1 {
		t.Fatalf("unexpected disabled-inbound sync report: %+v", rep)
	}
	if _, ok := fake.users["vless-reality"]["static-admin@local"]; !ok {
		t.Fatalf("static user was unexpectedly removed")
	}
	if _, ok := fake.users["vless-xhttp"]["u_999"]; ok {
		t.Fatalf("stale panel user on disabled inbound was not removed")
	}

	// 2. Enable both inbounds (explicit flow on vless-reality only), create node templates, bind Alice ONLY to directNode.
	ibReality, err := store.UpdateServerInbound(ctx, ibByTag["vless-reality"].ID, "xtls-rprx-vision", true, nil)
	if err != nil {
		t.Fatalf("enable vless-reality: %v", err)
	}
	ibXHTTP, err := store.UpdateServerInbound(ctx, ibByTag["vless-xhttp"].ID, "", true, nil)
	if err != nil {
		t.Fatalf("enable vless-xhttp: %v", err)
	}
	directNode, err := store.CreateNode(ctx, db.Node{
		Name: "Direct", Protocol: "vless", MihomoYAMLTemplate: "name: Direct\ntype: vless\n",
		Enabled: true, InboundIDs: []int64{ibReality.ID},
	})
	if err != nil {
		t.Fatalf("create directNode: %v", err)
	}
	splitNode, err := store.CreateNode(ctx, db.Node{
		Name: "Split", Protocol: "vless", MihomoYAMLTemplate: "name: Split\ntype: vless\n",
		Enabled: true, InboundIDs: []int64{ibReality.ID, ibXHTTP.ID},
	})
	if err != nil {
		t.Fatalf("create splitNode: %v", err)
	}
	if _, err := store.SetUserNodes(ctx, alice.ID, []int64{directNode.ID}, db.RevokeModeImmediate, 0, time.Now(), nil); err != nil {
		t.Fatalf("bind alice to directNode: %v", err)
	}

	rep = mgr.SyncAll(ctx)
	if len(rep.Results) != 1 || rep.Results[0].Error != "" || rep.Results[0].Added != 1 {
		t.Fatalf("expected Alice added ONLY to bound vless-reality, got %+v", rep)
	}
	if fake.users["vless-reality"][alice.XrayEmail()].Flow != "xtls-rprx-vision" {
		t.Fatalf("expected explicit flow on vless-reality")
	}
	if _, exists := fake.users["vless-xhttp"][alice.XrayEmail()]; exists {
		t.Fatalf("unbound inbound vless-xhttp should not contain Alice")
	}

	// Bind Alice to splitNode (shares vless-reality + adds vless-xhttp) -> SyncUser pushes deduplicated vless-xhttp immediately.
	if _, err := store.SetUserNodes(ctx, alice.ID, []int64{directNode.ID, splitNode.ID}, db.RevokeModeImmediate, 0, time.Now(), nil); err != nil {
		t.Fatalf("bind alice to both nodes: %v", err)
	}
	if err := mgr.SyncUser(ctx, alice, false); err != nil {
		t.Fatalf("sync user bind: %v", err)
	}
	if _, exists := fake.users["vless-xhttp"][alice.XrayEmail()]; !exists {
		t.Fatalf("expected Alice pushed to newly bound vless-xhttp")
	}
	if fake.users["vless-xhttp"][alice.XrayEmail()].Flow != "" {
		t.Fatalf("expected empty flow on vless-xhttp without override")
	}

	// 2.5. Delayed unbind of splitNode: vless-reality stays (shared with directNode), vless-xhttp stays during grace,
	// and once grace expires SyncAll prunes & removes Alice from vless-xhttp while preserving vless-reality!
	if _, err := store.SetUserNodes(ctx, alice.ID, []int64{directNode.ID}, db.RevokeModeDelayed, time.Hour, time.Now(), nil); err != nil {
		t.Fatalf("delayed unbind splitNode: %v", err)
	}
	rep = mgr.SyncAll(ctx)
	if rep.Results[0].Error != "" || rep.Results[0].Removed != 0 {
		t.Fatalf("expected 0 removals during grace window, got %+v", rep)
	}
	if _, exists := fake.users["vless-xhttp"][alice.XrayEmail()]; !exists {
		t.Fatalf("expected Alice still present on vless-xhttp during grace")
	}
	// Backdate grace expiry by scheduling with a past reference timestamp to verify automatic prune & Xray removal.
	if _, err := store.SetUserNodes(ctx, alice.ID, []int64{directNode.ID, splitNode.ID}, db.RevokeModeImmediate, 0, time.Now(), nil); err != nil {
		t.Fatalf("rebind splitNode: %v", err)
	}
	if _, err := store.SetUserNodes(ctx, alice.ID, []int64{directNode.ID}, db.RevokeModeDelayed, time.Minute, time.Now().Add(-2*time.Minute), nil); err != nil {
		t.Fatalf("schedule expired grace: %v", err)
	}
	rep = mgr.SyncAll(ctx)
	if rep.Results[0].Error != "" || rep.PrunedGraceCount != 1 || rep.Results[0].Removed != 1 {
		t.Fatalf("expected 1 pruned grace + 1 removal after expiry, got %+v", rep)
	}
	if _, exists := fake.users["vless-xhttp"][alice.XrayEmail()]; exists {
		t.Fatalf("expected expired grace user removed from vless-xhttp")
	}
	if _, exists := fake.users["vless-reality"][alice.XrayEmail()]; !exists {
		t.Fatalf("expected shared vless-reality preserved after splitNode unbind")
	}

	// Re-bind both nodes for the remaining reset/restart/disable tests.
	if _, err := store.SetUserNodes(ctx, alice.ID, []int64{directNode.ID, splitNode.ID}, db.RevokeModeImmediate, 0, time.Now(), nil); err != nil {
		t.Fatalf("rebind both nodes: %v", err)
	}
	if err := mgr.SyncUser(ctx, alice, false); err != nil {
		t.Fatalf("sync user rebind: %v", err)
	}

	// 3. Simulate UUID reset in DB + SyncUser(removeFirst=true) updates BOTH bound inbounds.
	alice, err = store.UpdateUserUUID(ctx, alice.ID, "22222222-2222-4222-8222-222222222222", true)
	if err != nil {
		t.Fatalf("update uuid: %v", err)
	}
	if err := mgr.SyncUser(ctx, alice, true); err != nil {
		t.Fatalf("sync user reset: %v", err)
	}
	if got := fake.users["vless-reality"][alice.XrayEmail()].UUID; got != alice.XrayUUID {
		t.Fatalf("expected updated uuid %s on vless-reality, got %s", alice.XrayUUID, got)
	}
	if got := fake.users["vless-xhttp"][alice.XrayEmail()].UUID; got != alice.XrayUUID {
		t.Fatalf("expected updated uuid %s on vless-xhttp, got %s", alice.XrayUUID, got)
	}

	// 4. Simulate Xray restart -> SyncAll replays Alice to BOTH bound inbounds automatically.
	fake.simulateRestart()
	rep = mgr.SyncAll(ctx)
	if rep.Results[0].Added != 2 || rep.Results[0].Error != "" {
		t.Fatalf("expected replay to 2 inbounds after restart, got %+v", rep)
	}

	// 4.2. Disable vless-xhttp -> SyncServer actively removes Alice from vless-xhttp while keeping vless-reality.
	if _, err := store.UpdateServerInbound(ctx, ibXHTTP.ID, "", false, nil); err != nil {
		t.Fatalf("disable vless-xhttp: %v", err)
	}
	svRes := mgr.SyncServer(ctx, servers[0].ID)
	if svRes.Error != "" || svRes.Removed != 1 {
		t.Fatalf("expected 1 removal when disabling vless-xhttp, got %+v", svRes)
	}
	if _, exists := fake.users["vless-xhttp"][alice.XrayEmail()]; exists {
		t.Fatalf("disabled inbound vless-xhttp still contains Alice")
	}
	if _, exists := fake.users["vless-reality"][alice.XrayEmail()]; !exists {
		t.Fatalf("enabled inbound vless-reality unexpectedly lost Alice")
	}

	// 4. Stats collection + atomic reset accumulation.
	fake.mu.Lock()
	fake.stats["user>>>"+alice.XrayEmail()+">>>traffic>>>uplink"] = 1234
	fake.stats["user>>>"+alice.XrayEmail()+">>>traffic>>>downlink"] = 5678
	fake.stats["inbound>>>vless-reality>>>traffic>>>downlink"] = 5678
	fake.mu.Unlock()

	delta, err := mgr.CollectStatsAll(ctx)
	if err != nil {
		t.Fatalf("collect stats: %v", err)
	}
	if !delta.AnyDelta || len(delta.UserIDs) != 1 || delta.UserIDs[0] != alice.ID || len(delta.ServerIDs) != 1 || delta.ServerIDs[0] != servers[0].ID {
		t.Fatalf("expected UserIDs=[%d] ServerIDs=[%d] AnyDelta=true, got %+v", alice.ID, servers[0].ID, delta)
	}
	today, month, _ := db.DatesForTZOffset(0, 0)
	totals, err := store.GetUserTrafficTotals(ctx, alice.ID, today, month, 0)
	if err != nil || totals.TotalUplink != 1234 || totals.TotalDownlink != 5678 {
		t.Fatalf("unexpected traffic totals: %+v err=%v", totals, err)
	}
	// Verify counters were reset in fake Xray.
	if fake.stats["user>>>"+alice.XrayEmail()+">>>traffic>>>downlink"] != 0 {
		t.Fatalf("expected stats counter reset to 0")
	}

	// 4.5. Online users & IP list query.
	fake.mu.Lock()
	fake.onlineIPs["user>>>"+alice.XrayEmail()+">>>online"] = map[string]int64{
		"198.51.100.10": 1765550000,
		"2001:db8::42":  1765550123,
	}
	fake.mu.Unlock()

	snap := mgr.GetOnlineSnapshot(ctx)
	if len(snap.Errors) != 0 || snap.OnlineUsersCount != 1 || snap.OnlineIPsCount != 2 {
		t.Fatalf("unexpected online snapshot: %+v", snap)
	}
	if len(snap.Users) != 1 || snap.Users[0].Email != "alice@example.com" || len(snap.Users[0].IPs) != 2 {
		t.Fatalf("unexpected online users detail: %+v", snap.Users)
	}
	if snap.Users[0].IPs[0].IP != "198.51.100.10" || snap.Users[0].IPs[1].IP != "2001:db8::42" {
		t.Fatalf("expected deterministic (ServerID, IP) order, got %+v", snap.Users[0].IPs)
	}

	// 5. Disable Alice -> SyncUser removes Alice from Xray.
	alice, _ = store.SetUserEnabled(ctx, alice.ID, false)
	if err := mgr.SyncUser(ctx, alice, false); err != nil {
		t.Fatalf("sync disabled user: %v", err)
	}
	if _, exists := fake.users["vless-reality"][alice.XrayEmail()]; exists {
		t.Fatalf("disabled user still present in xray")
	}

	// 6. Disable server -> SyncAll skips it completely (0 results).
	if _, err := store.UpdateServer(ctx, servers[0].ID, servers[0].Name, servers[0].GRPCAddr, false, nil); err != nil {
		t.Fatalf("disable server: %v", err)
	}
	rep = mgr.SyncAll(ctx)
	if len(rep.Results) != 0 {
		t.Fatalf("expected disabled server to be skipped during SyncAll, got %+v", rep)
	}
}

func TestGetOnlineSnapshotUsesGetUsersStats(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	fake := startFakeXray(t)
	if _, err := store.CreateServer(ctx, "edge-1", fake.addr, true); err != nil {
		t.Fatalf("create server: %v", err)
	}

	alice, _, err := store.GetOrProvisionUser(ctx, "alice@example.com", false, "11111111-1111-4111-8111-111111111111", "tok1")
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}
	if _, _, err := store.GetOrProvisionUser(ctx, "bob@example.com", false, "22222222-2222-4222-8222-222222222222", "tok2"); err != nil {
		t.Fatalf("create bob: %v", err)
	}

	fake.mu.Lock()
	fake.onlineIPs["user>>>"+alice.XrayEmail()+">>>online"] = map[string]int64{
		"198.51.100.10": 1765550000,
		"2001:db8::42":  1765550123,
	}
	// Non-panel static user in Xray must be ignored.
	fake.onlineIPs["user>>>static-admin@local>>>online"] = map[string]int64{
		"203.0.113.99": 1765550999,
	}
	fake.mu.Unlock()

	mgr := NewManager(store, time.Minute, time.Minute, nil)
	t.Cleanup(mgr.Close)

	// Single RPC via GetUsersStats regardless of user count.
	snap := mgr.GetOnlineSnapshot(ctx)
	if len(snap.Errors) != 0 || snap.OnlineUsersCount != 1 || snap.OnlineIPsCount != 2 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	if len(snap.Users) != 1 || snap.Users[0].Email != "alice@example.com" || len(snap.Users[0].IPs) != 2 || snap.Users[0].IPs[0].IP != "198.51.100.10" || snap.Users[0].IPs[1].IP != "2001:db8::42" {
		t.Fatalf("unexpected users: %+v", snap.Users)
	}
	fake.mu.Lock()
	if fake.usersStatsCalls != 1 {
		t.Fatalf("expected exactly 1 GetUsersStats RPC, got %d", fake.usersStatsCalls)
	}
	fake.disableUsersStats = true
	fake.usersStatsCalls = 0
	fake.mu.Unlock()

	// No legacy fallback: when GetUsersStats fails, error is surfaced directly.
	snap = mgr.GetOnlineSnapshot(ctx)
	if len(snap.Errors) != 1 || snap.OnlineUsersCount != 0 {
		t.Fatalf("expected error without fallback when GetUsersStats is unimplemented, got %+v", snap)
	}
	fake.mu.Lock()
	if fake.usersStatsCalls != 1 {
		t.Fatalf("expected 1 GetUsersStats attempt on error, got %d", fake.usersStatsCalls)
	}
	fake.mu.Unlock()
}

func TestGetOnlineSnapshotDeterministicIPOrder(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	fakeA := startFakeXray(t)
	fakeB := startFakeXray(t)
	svA, err := store.CreateServer(ctx, "edge-a", fakeA.addr, true)
	if err != nil {
		t.Fatalf("create server A: %v", err)
	}
	svB, err := store.CreateServer(ctx, "edge-b", fakeB.addr, true)
	if err != nil {
		t.Fatalf("create server B: %v", err)
	}

	alice, _, err := store.GetOrProvisionUser(ctx, "alice@example.com", false, "11111111-1111-4111-8111-111111111111", "tok1")
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}

	statKey := "user>>>" + alice.XrayEmail() + ">>>online"
	fakeA.mu.Lock()
	fakeA.onlineIPs[statKey] = map[string]int64{
		"203.0.113.20": 1765550100,
		"198.51.100.5": 1765550001,
	}
	fakeA.mu.Unlock()
	fakeB.mu.Lock()
	fakeB.onlineIPs[statKey] = map[string]int64{
		"198.51.100.5": 1765550999,
	}
	fakeB.mu.Unlock()

	mgr := NewManager(store, time.Minute, time.Minute, nil)
	t.Cleanup(mgr.Close)

	snap1 := mgr.GetOnlineSnapshot(ctx)
	if len(snap1.Users) != 1 || len(snap1.Users[0].IPs) != 3 {
		t.Fatalf("unexpected snap1: %+v", snap1)
	}
	want := []struct {
		serverID int64
		ip       string
	}{
		{svA.ID, "198.51.100.5"},
		{svA.ID, "203.0.113.20"},
		{svB.ID, "198.51.100.5"},
	}
	for i, w := range want {
		got := snap1.Users[0].IPs[i]
		if got.ServerID != w.serverID || got.IP != w.ip {
			t.Fatalf("snap1 IP[%d] = (%d, %s), want (%d, %s)", i, got.ServerID, got.IP, w.serverID, w.ip)
		}
	}

	// Flip LastSeenAt timestamps across devices and servers: order MUST remain identical.
	fakeA.mu.Lock()
	fakeA.onlineIPs[statKey] = map[string]int64{
		"203.0.113.20": 1765550105,
		"198.51.100.5": 1765559999,
	}
	fakeA.mu.Unlock()
	fakeB.mu.Lock()
	fakeB.onlineIPs[statKey] = map[string]int64{
		"198.51.100.5": 1765550001,
	}
	fakeB.mu.Unlock()

	snap2 := mgr.GetOnlineSnapshot(ctx)
	if len(snap2.Users) != 1 || len(snap2.Users[0].IPs) != 3 {
		t.Fatalf("unexpected snap2: %+v", snap2)
	}
	for i, w := range want {
		got := snap2.Users[0].IPs[i]
		if got.ServerID != w.serverID || got.IP != w.ip {
			t.Fatalf("snap2 IP[%d] = (%d, %s), want (%d, %s)", i, got.ServerID, got.IP, w.serverID, w.ip)
		}
	}
}

func TestResetConnectionsWakesTransientFailure(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// Start fake Xray on an ephemeral loopback port.
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := lis.Addr().String()
	newFake := func() (*fakeXrayServer, *grpc.Server) {
		f := &fakeXrayServer{
			users: map[string]map[string]InboundUser{
				"vless-reality": {
					"static-admin@local": {Email: "static-admin@local", UUID: "static-uuid", Flow: "xtls-rprx-vision"},
				},
				"vless-xhttp": {},
			},
			stats:     map[string]int64{},
			onlineIPs: map[string]map[string]int64{},
		}
		srv := grpc.NewServer(
			grpc.ForceServerCodec(rawProtoCodec{}),
			grpc.UnknownServiceHandler(f.handleUnknown),
		)
		return f, srv
	}

	_, srv1 := newFake()
	go func() { _ = srv1.Serve(lis) }()
	t.Cleanup(func() {
		srv1.Stop()
		_ = lis.Close()
	})

	sv, err := store.CreateServer(ctx, "Restartable Node", addr, true)
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	alice, _, err := store.GetOrProvisionUser(ctx, "alice@example.com", false, "11111111-1111-4111-8111-111111111111", "tok1")
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}

	mgr := NewManager(store, time.Minute, time.Minute, nil)
	t.Cleanup(mgr.Close)

	// 1. Discover inbound, enable vless-reality, create node template & bind alice, and verify initial sync succeeds.
	if errs := mgr.RefreshDiscoveredInbounds(ctx); len(errs) != 0 {
		t.Fatalf("initial discovery failed: %v", errs)
	}
	inbounds, err := store.ListServerInboundsByServer(ctx, sv.ID)
	if err != nil || len(inbounds) == 0 {
		t.Fatalf("list server inbounds: %v (len=%d)", err, len(inbounds))
	}
	var realityID int64
	for _, ib := range inbounds {
		if ib.InboundTag == "vless-reality" {
			updated, err := store.UpdateServerInbound(ctx, ib.ID, "xtls-rprx-vision", true, nil)
			if err != nil {
				t.Fatalf("enable vless-reality: %v", err)
			}
			realityID = updated.ID
		}
	}
	node, err := store.CreateNode(ctx, db.Node{
		Name: "Restartable-Reality", Protocol: "vless", MihomoYAMLTemplate: "name: R\ntype: vless\n",
		Enabled: true, InboundIDs: []int64{realityID},
	})
	if err != nil {
		t.Fatalf("create node: %v", err)
	}
	if _, err := store.SetUserNodes(ctx, alice.ID, []int64{node.ID}, db.RevokeModeImmediate, 0, time.Now(), nil); err != nil {
		t.Fatalf("bind alice: %v", err)
	}

	rep := mgr.SyncAll(ctx)
	if len(rep.Results) != 1 || rep.Results[0].Error != "" || rep.Results[0].Added != 1 {
		t.Fatalf("initial sync failed: %+v", rep.Results)
	}

	// 2. Stop Xray server and drive cached ClientConn into TRANSIENT_FAILURE backoff.
	srv1.Stop()
	_ = lis.Close()

	mgr.mu.Lock()
	gc, ok := mgr.clients[addr].(*GRPCClient)
	mgr.mu.Unlock()
	if !ok || gc == nil {
		t.Fatalf("expected cached *GRPCClient for %s", addr)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_ = mgr.SyncAll(ctx)
		if gc.ConnectivityState() == connectivity.TransientFailure {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if gc.ConnectivityState() != connectivity.TransientFailure {
		t.Fatalf("expected client to enter TransientFailure, got %v", gc.ConnectivityState())
	}

	// 3. Restart a clean fake Xray on the exact same address.
	lis2, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("re-listen %s: %v", addr, err)
	}
	fake2, srv2 := newFake()
	go func() { _ = srv2.Serve(lis2) }()
	t.Cleanup(func() {
		srv2.Stop()
		_ = lis2.Close()
	})

	// Seed stale runtime & local version caches to confirm ResetConnections invalidates both.
	mgr.stateMu.Lock()
	mgr.runtimeState[sv.ID] = serverRuntimeCache{
		info:      ServerRuntimeInfo{ServerID: sv.ID, XrayVersion: "v26.11.9"},
		expiresAt: time.Now().Add(time.Minute),
	}
	mgr.stateMu.Unlock()
	mgr.versions.SetCachedLocalVersionForTest("v26.11.9", time.Now())

	// 4. ResetConnections must wake the sleeping subchannel immediately and invalidate caches so SyncAll replays alice.
	start := time.Now()
	mgr.ResetConnections(ctx)
	mgr.stateMu.Lock()
	_, runtimeStillCached := mgr.runtimeState[sv.ID]
	mgr.stateMu.Unlock()
	if runtimeStillCached {
		t.Fatalf("expected ResetConnections to invalidate runtimeState cache")
	}
	if mgr.versions.HasCachedLocalVersion() {
		t.Fatalf("expected ResetConnections to invalidate local version cache")
	}
	rep2 := mgr.SyncAll(ctx)
	elapsed := time.Since(start)
	if len(rep2.Results) != 1 || rep2.Results[0].Error != "" {
		t.Fatalf("post-reset sync failed (elapsed %v): %+v", elapsed, rep2.Results)
	}
	if rep2.Results[0].Added != 1 {
		t.Fatalf("expected alice to be replayed after restart, got %+v", rep2.Results[0])
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("expected immediate reconnect after ResetConnections, took %v", elapsed)
	}
	fake2.mu.Lock()
	_, hasAlice := fake2.users["vless-reality"][alice.XrayEmail()]
	fake2.mu.Unlock()
	if !hasAlice {
		t.Fatalf("expected %s to exist on restarted server %d", alice.XrayEmail(), sv.ID)
	}
}

func TestListServerRuntimeInfoDoesNotCacheDisabledState(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	fake := startFakeXray(t)
	sv, err := store.CreateServer(ctx, "edge-toggle", fake.addr, false)
	if err != nil {
		t.Fatalf("create disabled server: %v", err)
	}

	mgr := NewManager(store, time.Minute, time.Minute, nil)
	t.Cleanup(mgr.Close)
	mgr.versions.SetCachedLocalVersionForTest("v26.12.1", time.Now())

	// Query runtime while server is disabled -> reports empty version info without caching it.
	rtDisabled := mgr.ListServerRuntimeInfo(ctx, []db.Server{sv}, false)
	if got := rtDisabled[sv.ID]; got.VersionNote != "" || got.XrayVersion != "" || got.RuntimeError {
		t.Fatalf("disabled runtime = %+v, want empty VersionNote and XrayVersion", got)
	}
	mgr.stateMu.Lock()
	_, cachedWhileDisabled := mgr.runtimeState[sv.ID]
	mgr.stateMu.Unlock()
	if cachedWhileDisabled {
		t.Fatalf("disabled server must not be cached in runtimeState")
	}

	// Re-enable server and query with forceRefresh=false -> must immediately probe fresh runtime.
	sv.Enabled = true
	rtEnabled := mgr.ListServerRuntimeInfo(ctx, []db.Server{sv}, false)
	if got := rtEnabled[sv.ID]; got.XrayVersion != "v26.12.1" || got.RuntimeError {
		t.Fatalf("re-enabled runtime must not serve stale disabled cache, got %+v", got)
	}

	// Disable again -> must immediately report empty runtime even though enabled runtime was cached.
	sv.Enabled = false
	rtDisabledAgain := mgr.ListServerRuntimeInfo(ctx, []db.Server{sv}, false)
	if got := rtDisabledAgain[sv.ID]; got.VersionNote != "" || got.XrayVersion != "" || got.RuntimeError {
		t.Fatalf("re-disabled runtime = %+v, want empty VersionNote and XrayVersion", got)
	}
}

func TestListServerRuntimeInfoPendingAndRevokedAgents(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	mgr := NewManager(store, time.Minute, time.Minute, nil)
	t.Cleanup(mgr.Close)

	pendingSv := db.Server{
		ID:         101,
		Name:       "agent-pending",
		Mode:       db.ServerModeAgent,
		AgentState: db.AgentStatePending,
		Enabled:    true,
	}
	revokedEnabledSv := db.Server{
		ID:         102,
		Name:       "agent-revoked-on",
		Mode:       db.ServerModeAgent,
		AgentState: db.AgentStateRevoked,
		Enabled:    true,
	}
	revokedDisabledSv := db.Server{
		ID:         103,
		Name:       "agent-revoked-off",
		Mode:       db.ServerModeAgent,
		AgentState: db.AgentStateRevoked,
		Enabled:    false,
	}
	offlineActiveSv := db.Server{
		ID:         104,
		Name:       "agent-active-offline",
		Mode:       db.ServerModeAgent,
		AgentState: db.AgentStateActive,
		Enabled:    true,
	}

	// Seed a stale online cache entry to verify offline active agents bypass stale runtimeState.
	mgr.stateMu.Lock()
	mgr.runtimeState[offlineActiveSv.ID] = serverRuntimeCache{
		info:      ServerRuntimeInfo{ServerID: offlineActiveSv.ID, XrayVersion: "v26.12.1", UptimeSec: 999},
		expiresAt: time.Now().Add(time.Minute),
	}
	mgr.stateMu.Unlock()

	rt := mgr.ListServerRuntimeInfo(ctx, []db.Server{pendingSv, revokedEnabledSv, revokedDisabledSv, offlineActiveSv}, false)
	if got := rt[pendingSv.ID]; got.VersionNote != "" || got.XrayVersion != "" || got.RuntimeError {
		t.Fatalf("pending agent runtime = %+v, want empty non-error runtime", got)
	}
	if got := rt[revokedEnabledSv.ID]; got.VersionNote != "凭证已吊销" || !got.RuntimeError {
		t.Fatalf("revoked enabled agent runtime = %+v, want VersionNote=凭证已吊销 RuntimeError=true", got)
	}
	if got := rt[revokedDisabledSv.ID]; got.VersionNote != "" || got.XrayVersion != "" || got.RuntimeError {
		t.Fatalf("revoked disabled agent runtime = %+v, want empty non-error runtime", got)
	}
	if got := rt[offlineActiveSv.ID]; got.VersionNote != "远程 Agent 未在线" || got.XrayVersion != "" || !got.RuntimeError {
		t.Fatalf("offline active agent runtime = %+v, want VersionNote=远程 Agent 未在线 RuntimeError=true (bypassing stale cache)", got)
	}

	mgr.stateMu.Lock()
	defer mgr.stateMu.Unlock()
	for _, id := range []int64{pendingSv.ID, revokedEnabledSv.ID, revokedDisabledSv.ID} {
		if _, cached := mgr.runtimeState[id]; cached {
			t.Fatalf("server %d must not be cached in runtimeState", id)
		}
	}
}

type dupOnlineClient struct {
	Client
	stats []UserOnlineStat
}

func (c dupOnlineClient) GetUsersStats(_ context.Context, _, _ bool) ([]UserOnlineStat, error) {
	return c.stats, nil
}
func (c dupOnlineClient) Close() error { return nil }

func TestGetOnlineSnapshotDeduplicatesOverlappingIPs(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if _, err := store.CreateServer(ctx, "edge-dup", "127.0.0.1:19999", true); err != nil {
		t.Fatalf("create server: %v", err)
	}
	alice, _, err := store.GetOrProvisionUser(ctx, "alice@example.com", false, "11111111-1111-4111-8111-111111111111", "tok1")
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}

	mgr := NewManager(store, time.Minute, time.Minute, nil)
	mgr.dial = func(_ string) (Client, error) {
		return dupOnlineClient{
			stats: []UserOnlineStat{
				{
					Email: alice.XrayEmail(),
					IPs: []UserOnlineIPEntry{
						{IP: "198.51.100.10", LastSeen: 100},
						{IP: "198.51.100.10", LastSeen: 150},
					},
				},
				{
					Email: alice.XrayEmail(),
					IPs: []UserOnlineIPEntry{
						{IP: "198.51.100.10", LastSeen: 250},
						{IP: "203.0.113.7", LastSeen: 200},
					},
				},
			},
		}, nil
	}
	t.Cleanup(mgr.Close)

	snap := mgr.GetOnlineSnapshot(ctx)
	if len(snap.Errors) != 0 || snap.OnlineUsersCount != 1 || snap.OnlineIPsCount != 2 {
		t.Fatalf("unexpected deduplicated snapshot: %+v", snap)
	}
	if len(snap.Users) != 1 || snap.Users[0].OnlineCount != 2 || len(snap.Users[0].IPs) != 2 {
		t.Fatalf("unexpected deduplicated user: %+v", snap.Users)
	}
	if snap.Users[0].IPs[0].IP != "198.51.100.10" || snap.Users[0].IPs[0].LastSeenAt != 250 || snap.Users[0].IPs[1].IP != "203.0.113.7" {
		t.Fatalf("expected deduplicated IPs with max LastSeenAt=250, got %+v", snap.Users[0].IPs)
	}
}
