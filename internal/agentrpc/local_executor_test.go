package agentrpc

import (
	"context"
	"errors"
	"testing"
	"time"

	"subman/internal/xrayapi"
)

type fakeClient struct {
	inbounds    []xrayapi.InboundInfo
	users       map[string]map[string]xrayapi.InboundUser
	stats       []xrayapi.StatEntry
	online      []xrayapi.UserOnlineStat
	onlineErr   error
	sys         xrayapi.SysStats
	sysErr      error
	onlineCalls int
}

func newFakeClient() *fakeClient {
	return &fakeClient{
		inbounds: []xrayapi.InboundInfo{
			{Tag: "vless-in", Protocol: "vless"},
			{Tag: "vmess-in", Protocol: "vmess"},
		},
		users: map[string]map[string]xrayapi.InboundUser{
			"vless-in": {
				"static@local": {Email: "static@local", UUID: "static-id", Flow: "xtls-rprx-vision"},
				"u_1":          {Email: "u_1", UUID: "old-uuid", Flow: ""},
				"u_stale":      {Email: "u_stale", UUID: "stale-uuid", Flow: "xtls-rprx-vision"},
			},
			"vmess-in": {
				"u_1": {Email: "u_1", UUID: "keep-uuid"},
			},
		},
		sys: xrayapi.SysStats{UptimeSec: 99, AllocBytes: 1024, NumGoroutine: 12},
	}
}

func (f *fakeClient) AddUser(_ context.Context, tag, email, _, uuid, flow string) error {
	if f.users[tag] == nil {
		f.users[tag] = map[string]xrayapi.InboundUser{}
	}
	f.users[tag][email] = xrayapi.InboundUser{Email: email, UUID: uuid, Flow: flow}
	return nil
}

func (f *fakeClient) RemoveUser(_ context.Context, tag, email string) error {
	delete(f.users[tag], email)
	return nil
}

func (f *fakeClient) GetInboundUsers(_ context.Context, tag string) ([]xrayapi.InboundUser, error) {
	out := make([]xrayapi.InboundUser, 0, len(f.users[tag]))
	for _, u := range f.users[tag] {
		out = append(out, u)
	}
	return out, nil
}

func (f *fakeClient) ListInbounds(_ context.Context) ([]xrayapi.InboundInfo, error) {
	return append([]xrayapi.InboundInfo(nil), f.inbounds...), nil
}

func (f *fakeClient) QueryStats(_ context.Context, _ string, _ bool) ([]xrayapi.StatEntry, error) {
	return append([]xrayapi.StatEntry(nil), f.stats...), nil
}

func (f *fakeClient) GetSysStats(_ context.Context) (xrayapi.SysStats, error) {
	if f.sysErr != nil {
		return xrayapi.SysStats{}, f.sysErr
	}
	return f.sys, nil
}

func (f *fakeClient) GetUsersStats(_ context.Context, _, _ bool) ([]xrayapi.UserOnlineStat, error) {
	f.onlineCalls++
	if f.onlineErr != nil {
		return nil, f.onlineErr
	}
	return append([]xrayapi.UserOnlineStat(nil), f.online...), nil
}

func (f *fakeClient) ResetConnectBackoff(_ context.Context) {}
func (f *fakeClient) Close() error                          { return nil }

func TestLocalExecutorSyncServerAndSyncUser(t *testing.T) {
	ctx := context.Background()
	fc := newFakeClient()
	exec := NewLocalExecutor(fc, nil, "remote note")

	// SyncServer: vless-in updates u_1 (UUID+flow), adds u_2, removes u_stale, preserves static@local;
	// vmess-in is disabled -> removes u_1.
	res, err := exec.SyncServer(ctx, SyncServerReq{
		Inbounds: []InboundSyncSpec{
			{
				Tag:      "vless-in",
				Protocol: "vless",
				Flow:     " xtls-rprx-vision ",
				Enabled:  true,
				Users: []DesiredUser{
					{Email: "u_1", UUID: "new-uuid"},
					{Email: "u_2", UUID: "u2-uuid"},
				},
			},
			{
				Tag:      "vmess-in",
				Protocol: "vmess",
				Enabled:  false,
				Users:    []DesiredUser{{Email: "u_1", UUID: "keep-uuid"}},
			},
		},
	})
	if err != nil || len(res.Errors) != 0 {
		t.Fatalf("SyncServer unexpected err=%v resp=%+v", err, res)
	}
	if res.Added != 1 || res.Updated != 1 || res.Removed != 2 {
		t.Fatalf("SyncServer counts = %+v, want added=1 updated=1 removed=2", res)
	}
	if _, ok := fc.users["vless-in"]["static@local"]; !ok {
		t.Fatalf("static user must never be removed")
	}
	if got := fc.users["vless-in"]["u_1"]; got.UUID != "new-uuid" || got.Flow != "xtls-rprx-vision" {
		t.Fatalf("u_1 not updated cleanly: %+v", got)
	}
	if len(fc.users["vmess-in"]) != 0 {
		t.Fatalf("disabled inbound must purge panel users, got %+v", fc.users["vmess-in"])
	}

	// SyncUser: non-vless flow is stripped; ShouldHave=false removes u_2.
	uRes, err := exec.SyncUser(ctx, SyncUserReq{
		Email:       "u_2",
		UUID:        "u2-new",
		RemoveFirst: true,
		Targets: []UserInboundTarget{
			{Tag: "vless-in", Protocol: "vless", Flow: "xtls-rprx-vision", ShouldHave: false},
			{Tag: "vmess-in", Protocol: "vmess", Flow: "ignored-flow", ShouldHave: true},
		},
	})
	if err != nil || len(uRes.Errors) != 0 {
		t.Fatalf("SyncUser unexpected err=%v resp=%+v", err, uRes)
	}
	if _, ok := fc.users["vless-in"]["u_2"]; ok {
		t.Fatalf("u_2 should be removed from vless-in")
	}
	if got := fc.users["vmess-in"]["u_2"]; got.UUID != "u2-new" || got.Flow != "" {
		t.Fatalf("u_2 on vmess-in = %+v, want uuid=u2-new flow=''", got)
	}
}

func TestLocalExecutorGetOnlineAndRuntime(t *testing.T) {
	ctx := context.Background()
	fc := newFakeClient()
	fc.online = []xrayapi.UserOnlineStat{
		{Email: "u_1", IPs: []xrayapi.UserOnlineIPEntry{{IP: "198.51.100.1", LastSeen: 10}, {IP: "", LastSeen: 11}}},
		{Email: "u_1", IPs: []xrayapi.UserOnlineIPEntry{{IP: "198.51.100.1", LastSeen: 25}, {IP: "198.51.100.2", LastSeen: 15}}},
		{Email: "static@local", IPs: []xrayapi.UserOnlineIPEntry{{IP: "203.0.113.2", LastSeen: 20}}},
	}

	vt := xrayapi.NewVersionTracker("")
	vt.SetCachedLocalVersionForTest("v26.12.1", time.Now())
	exec := NewLocalExecutor(fc, vt, "ignored")

	// Empty allow-list skips RPC.
	empty, err := exec.GetOnline(ctx, nil)
	if err != nil || len(empty) != 0 || fc.onlineCalls != 0 {
		t.Fatalf("expected 0 calls for empty userEmails, got len=%d calls=%d err=%v", len(empty), fc.onlineCalls, err)
	}

	entries, err := exec.GetOnline(ctx, []string{"u_1", "u_2"})
	if err != nil || fc.onlineCalls != 1 || len(entries) != 1 || entries[0].Email != "u_1" || entries[0].Count != 2 || len(entries[0].IPs) != 2 {
		t.Fatalf("unexpected GetOnline entries=%+v calls=%d err=%v", entries, fc.onlineCalls, err)
	}
	if entries[0].IPs[0].IP != "198.51.100.1" || entries[0].IPs[0].LastSeen != 25 || entries[0].IPs[1].IP != "198.51.100.2" {
		t.Fatalf("expected deduplicated IPs with max LastSeen, got %+v", entries[0].IPs)
	}

	fc.onlineErr = errors.New("unimplemented")
	if _, err := exec.GetOnline(ctx, []string{"u_1"}); err == nil {
		t.Fatalf("expected GetOnline error to propagate without legacy fallback")
	}

	rt, err := exec.GetRuntime(ctx)
	if err != nil || rt.XrayVersion != "v26.12.1" || rt.UptimeSec != 99 || rt.AllocBytes != 1024 {
		t.Fatalf("unexpected local runtime: %+v err=%v", rt, err)
	}

	remoteExec := NewLocalExecutor(fc, nil, "远程节点")
	fc.sysErr = errors.New("down")
	rt2, err := remoteExec.GetRuntime(ctx)
	if err != nil || rt2.VersionNote != "远程节点" || rt2.UptimeSec != 0 {
		t.Fatalf("unexpected remote runtime when sys stats unavailable: %+v err=%v", rt2, err)
	}
}
