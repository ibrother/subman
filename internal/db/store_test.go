package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestStoreLifecycle(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	if err := st.EnsureDefaultServer(ctx, "127.0.0.1:10085"); err != nil {
		t.Fatalf("ensure default server: %v", err)
	}
	servers, err := st.ListServers(ctx)
	if err != nil || len(servers) != 1 {
		t.Fatalf("expected 1 server, got %d (err=%v)", len(servers), err)
	}

	// JIT provision seed admin & regular user.
	admin, created, err := st.GetOrProvisionUser(ctx, "Admin@Example.com", true, "11111111-1111-4111-8111-111111111111", "tok-admin")
	if err != nil || !created || admin.Role != "admin" || admin.Email != "admin@example.com" {
		t.Fatalf("unexpected admin provision: %+v created=%v err=%v", admin, created, err)
	}

	user, created, err := st.GetOrProvisionUser(ctx, "alice@example.com", false, "22222222-2222-4222-8222-222222222222", "tok-alice")
	if err != nil || !created || user.Role != "user" {
		t.Fatalf("unexpected user provision: %+v created=%v err=%v", user, created, err)
	}

	// Public keys & limit enforcement.
	k1, err := st.AddUserPublicKey(ctx, user.ID, "MacBook", "age1pq1examplekey1", 2)
	if err != nil {
		t.Fatalf("add pubkey 1: %v", err)
	}
	if _, err := st.AddUserPublicKey(ctx, user.ID, "Dup", "age1pq1examplekey1", 2); err != ErrDuplicate {
		t.Fatalf("expected ErrDuplicate, got %v", err)
	}
	if _, err := st.AddUserPublicKey(ctx, user.ID, "Phone", "age1pq1examplekey2", 2); err != nil {
		t.Fatalf("add pubkey 2: %v", err)
	}
	if _, err := st.AddUserPublicKey(ctx, user.ID, "Third", "age1pq1examplekey3", 2); err == nil {
		t.Fatalf("expected key limit error")
	}
	if err := st.DeleteUserPublicKey(ctx, user.ID, k1.ID); err != nil {
		t.Fatalf("delete pubkey: %v", err)
	}

	// Nodes CRUD.
	node, err := st.CreateNode(ctx, Node{
		ServerID:           servers[0].ID,
		Name:               "JP-Reality",
		InboundTag:         "vless-reality",
		Protocol:           "vless",
		Flow:               "xtls-rprx-vision",
		MihomoYAMLTemplate: "name: JP-Reality\ntype: vless\nuuid: {{UUID}}\n",
		SortOrder:          1,
		Enabled:            true,
	})
	if err != nil || node.ID == 0 {
		t.Fatalf("create node: %+v err=%v", node, err)
	}

	// Traffic deltas accumulation.
	err = st.AddTrafficDeltas(ctx, servers[0].ID, "2026-12-12",
		map[int64][2]int64{user.ID: {1000, 5000}},
		map[string][2]int64{"vless-reality": {1000, 5000}},
	)
	if err != nil {
		t.Fatalf("add traffic 1: %v", err)
	}
	err = st.AddTrafficDeltas(ctx, servers[0].ID, "2026-12-12",
		map[int64][2]int64{user.ID: {500, 2500}},
		map[string][2]int64{"vless-reality": {500, 2500}},
	)
	if err != nil {
		t.Fatalf("add traffic 2: %v", err)
	}

	totals, err := st.GetUserTrafficTotals(ctx, user.ID, "2026-12-12", "2026-12")
	if err != nil {
		t.Fatalf("get user totals: %v", err)
	}
	if totals.TodayUplink != 1500 || totals.TodayDownlink != 7500 || totals.TotalDownlink != 7500 {
		t.Fatalf("unexpected totals: %+v", totals)
	}

	inbounds, err := st.ListInboundTrafficSummary(ctx, "2026-12-12", "2026-12")
	if err != nil || len(inbounds) != 1 || inbounds[0].TotalDownlink != 7500 {
		t.Fatalf("unexpected inbound summary: %+v err=%v", inbounds, err)
	}

	// Audit log.
	if err := st.AddAuditLog(ctx, &admin.ID, "node_create", "JP-Reality", "created"); err != nil {
		t.Fatalf("add audit log: %v", err)
	}
	logs, err := st.ListAuditLogs(ctx, 10)
	if err != nil || len(logs) != 1 || logs[0].ActorEmail != "admin@example.com" {
		t.Fatalf("unexpected audit logs: %+v err=%v", logs, err)
	}
}
