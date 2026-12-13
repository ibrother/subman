package xray

import (
	"context"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"

	"subman/internal/db"
)

// fakeXrayServer speaks real Xray-core gRPC wire protocol over loopback TCP for end-to-end tests.
type fakeXrayServer struct {
	mu        sync.Mutex
	users     map[string]map[string]InboundUser // tag -> email -> user
	stats     map[string]int64
	onlineIPs map[string]map[string]int64 // stat name -> ip -> unix ts
	grpcSrv   *grpc.Server
	addr      string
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
		return f.handleAlterInbound(stream, req.data)
	case MethodGetInboundUsers:
		return f.handleGetInboundUsers(stream, req.data)
	case MethodListInbounds:
		return f.handleListInbounds(stream)
	case MethodQueryStats:
		return f.handleQueryStats(stream, req.data)
	case MethodGetStatsOnline:
		return f.handleGetStatsOnline(stream, req.data)
	case MethodGetStatsOnlineIPList:
		return f.handleGetStatsOnlineIPList(stream, req.data)
	default:
		return status.Errorf(codes.Unimplemented, "unknown method %s", method)
	}
}

func parseGetStatsName(data []byte) string {
	var name string
	for len(data) > 0 {
		num, typ, n := protowire.ConsumeTag(data)
		data = data[n:]
		if num == 1 && typ == protowire.BytesType {
			s, m := protowire.ConsumeString(data)
			name = s
			data = data[m:]
		} else {
			m := protowire.ConsumeFieldValue(num, typ, data)
			data = data[m:]
		}
	}
	return name
}

func (f *fakeXrayServer) handleGetStatsOnline(stream grpc.ServerStream, data []byte) error {
	name := parseGetStatsName(data)
	f.mu.Lock()
	defer f.mu.Unlock()
	ips, ok := f.onlineIPs[name]
	if !ok {
		return status.Errorf(codes.NotFound, "%s not found.", name)
	}
	var st []byte
	st = appendStringField(st, 1, name)
	st = appendVarintField(st, 2, uint64(len(ips)))
	var resp []byte
	resp = appendBytesField(resp, 1, st)
	return stream.SendMsg(&rawMessage{data: resp})
}

func (f *fakeXrayServer) handleGetStatsOnlineIPList(stream grpc.ServerStream, data []byte) error {
	name := parseGetStatsName(data)
	f.mu.Lock()
	defer f.mu.Unlock()
	ips, ok := f.onlineIPs[name]
	if !ok {
		return status.Errorf(codes.NotFound, "%s not found.", name)
	}
	var resp []byte
	resp = appendStringField(resp, 1, name)
	for ip, ts := range ips {
		var entry []byte
		entry = appendStringField(entry, 1, ip)
		entry = appendVarintField(entry, 2, uint64(ts))
		resp = appendBytesField(resp, 2, entry)
	}
	return stream.SendMsg(&rawMessage{data: resp})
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
	return stream.SendMsg(&rawMessage{data: resp})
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
	return stream.SendMsg(&rawMessage{data: resp})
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
	return stream.SendMsg(&rawMessage{data: resp})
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
	// Explicit flow setting (never auto-guessed).
	if err := store.UpsertInboundFlow(ctx, servers[0].ID, "vless-reality", "xtls-rprx-vision"); err != nil {
		t.Fatalf("set inbound flow: %v", err)
	}

	alice, _, err := store.GetOrProvisionUser(ctx, "alice@example.com", false, "11111111-1111-4111-8111-111111111111", "tok1")
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}

	mgr := NewManager(store, 15*time.Second, 60*time.Second, nil)
	defer mgr.Close()

	// 0. Discover supported inbounds (api dokodemo skipped, 2 vless inbounds found).
	discovered, errs := mgr.ListDiscoveredInbounds(ctx)
	if len(errs) != 0 || len(discovered) != 2 {
		t.Fatalf("expected 2 discovered inbounds, got %+v errs=%v", discovered, errs)
	}

	// 1. Initial sync adds Alice to BOTH supported inbounds even with 0 node templates in DB.
	rep := mgr.SyncAll(ctx)
	if len(rep.Results) != 1 || rep.Results[0].Error != "" || rep.Results[0].Added != 2 {
		t.Fatalf("unexpected initial sync report: %+v", rep)
	}
	if _, ok := fake.users["vless-reality"]["static-admin@local"]; !ok {
		t.Fatalf("static user was unexpectedly removed")
	}
	if fake.users["vless-reality"][alice.XrayEmail()].Flow != "xtls-rprx-vision" {
		t.Fatalf("expected explicit flow on vless-reality")
	}
	if fake.users["vless-xhttp"][alice.XrayEmail()].Flow != "" {
		t.Fatalf("expected empty flow on vless-xhttp without override")
	}

	// 2. Simulate UUID reset in DB + SyncUser(removeFirst=true) updates BOTH inbounds.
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

	// 3. Simulate Xray restart -> SyncAll replays Alice to BOTH inbounds automatically.
	fake.simulateRestart()
	rep = mgr.SyncAll(ctx)
	if rep.Results[0].Added != 2 || rep.Results[0].Error != "" {
		t.Fatalf("expected replay to 2 inbounds after restart, got %+v", rep)
	}

	// 4. Stats collection + atomic reset accumulation.
	fake.mu.Lock()
	fake.stats["user>>>"+alice.XrayEmail()+">>>traffic>>>uplink"] = 1234
	fake.stats["user>>>"+alice.XrayEmail()+">>>traffic>>>downlink"] = 5678
	fake.stats["inbound>>>vless-reality>>>traffic>>>downlink"] = 5678
	fake.mu.Unlock()

	if err := mgr.CollectStatsAll(ctx); err != nil {
		t.Fatalf("collect stats: %v", err)
	}
	totals, err := store.GetUserTrafficTotals(ctx, alice.ID, db.TodayDateUTC(), db.MonthPrefixUTC(), 0)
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
	if snap.Users[0].IPs[0].IP != "2001:db8::42" {
		t.Fatalf("expected newest IP sorted first, got %+v", snap.Users[0].IPs)
	}

	// 5. Disable Alice -> SyncUser removes Alice from Xray.
	alice, _ = store.SetUserEnabled(ctx, alice.ID, false)
	if err := mgr.SyncUser(ctx, alice, false); err != nil {
		t.Fatalf("sync disabled user: %v", err)
	}
	if _, exists := fake.users["vless-reality"][alice.XrayEmail()]; exists {
		t.Fatalf("disabled user still present in xray")
	}
}
