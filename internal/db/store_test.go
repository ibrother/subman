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

	// Nodes CRUD (pure Mihomo templates).
	node, err := st.CreateNode(ctx, Node{
		Name:               "JP-Reality",
		Protocol:           "vless",
		MihomoYAMLTemplate: "name: JP-Reality\ntype: vless\nserver: jp.example.com\nport: 443\nuuid: {{UUID}}\n",
		SortOrder:          1,
		Enabled:            true,
	})
	if err != nil || node.ID == 0 {
		t.Fatalf("create node: %+v err=%v", node, err)
	}
	if err := st.UpsertInboundFlow(ctx, servers[0].ID, "vless-reality", "xtls-rprx-vision"); err != nil {
		t.Fatalf("upsert inbound flow: %v", err)
	}
	flows, err := st.ListInboundSettingsByServer(ctx, servers[0].ID)
	if err != nil || flows["vless-reality"] != "xtls-rprx-vision" {
		t.Fatalf("unexpected inbound settings: %+v err=%v", flows, err)
	}

	// Traffic deltas accumulation (hourly UTC buckets + timezone-aware rollups).
	// 2026-12-12T10 UTC -> 2026-12-12 in both UTC and UTC+8.
	err = st.AddTrafficDeltas(ctx, servers[0].ID, "2026-12-12T10",
		map[int64][2]int64{user.ID: {1000, 5000}},
		map[string][2]int64{"vless-reality": {1000, 5000}},
	)
	if err != nil {
		t.Fatalf("add traffic 1: %v", err)
	}
	// 2026-12-12T17 UTC -> 2026-12-12 in UTC, but 2026-12-13 (01:00) in UTC+8 (+480 min)!
	err = st.AddTrafficDeltas(ctx, servers[0].ID, "2026-12-12T17",
		map[int64][2]int64{user.ID: {500, 2500}},
		map[string][2]int64{"vless-reality": {500, 2500}},
	)
	if err != nil {
		t.Fatalf("add traffic 2: %v", err)
	}

	// UTC (offset 0): both buckets fall on 2026-12-12.
	totalsUTC, err := st.GetUserTrafficTotals(ctx, user.ID, "2026-12-12", "2026-12", 0)
	if err != nil {
		t.Fatalf("get user totals UTC: %v", err)
	}
	if totalsUTC.TodayUplink != 1500 || totalsUTC.TodayDownlink != 7500 || totalsUTC.TotalDownlink != 7500 {
		t.Fatalf("unexpected UTC totals: %+v", totalsUTC)
	}

	// UTC+8 (+480 min): 2026-12-12T17 UTC rolls into 2026-12-13!
	totalsCST, err := st.GetUserTrafficTotals(ctx, user.ID, "2026-12-13", "2026-12", 480)
	if err != nil {
		t.Fatalf("get user totals UTC+8: %v", err)
	}
	if totalsCST.TodayUplink != 500 || totalsCST.TodayDownlink != 2500 || totalsCST.TotalDownlink != 7500 {
		t.Fatalf("unexpected UTC+8 totals: %+v", totalsCST)
	}
	dailyCST, err := st.GetUserDailyTraffic(ctx, user.ID, "2026-12-12", 480)
	if err != nil || len(dailyCST) != 2 || dailyCST[0].Date != "2026-12-12" || dailyCST[1].Date != "2026-12-13" || dailyCST[1].DownlinkBytes != 2500 {
		t.Fatalf("unexpected UTC+8 daily series: %+v err=%v", dailyCST, err)
	}

	inbounds, err := st.ListInboundTrafficSummary(ctx, "2026-12-13", "2026-12", 480)
	if err != nil || len(inbounds) != 1 || inbounds[0].TodayDownlink != 2500 || inbounds[0].TotalDownlink != 7500 {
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

	// Verify migration 005 cleaned up unused 003 columns and index on user_public_keys.
	colRows, err := st.db.QueryContext(ctx, `PRAGMA table_info(user_public_keys)`)
	if err != nil {
		t.Fatalf("pragma table_info: %v", err)
	}
	defer colRows.Close()
	cols := map[string]bool{}
	for colRows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt any
		if err := colRows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			t.Fatalf("scan pragma table_info: %v", err)
		}
		cols[name] = true
	}
	for _, removed := range []string{"fetch_token_hash", "fetch_token_prefix", "last_fetch_at"} {
		if cols[removed] {
			t.Fatalf("expected column %q to be dropped by migration 005", removed)
		}
	}
	for _, expected := range []string{"id", "user_id", "label", "public_key", "created_at"} {
		if !cols[expected] {
			t.Fatalf("expected column %q to exist on user_public_keys", expected)
		}
	}

	idxRows, err := st.db.QueryContext(ctx, `PRAGMA index_list(user_public_keys)`)
	if err != nil {
		t.Fatalf("pragma index_list: %v", err)
	}
	defer idxRows.Close()
	for idxRows.Next() {
		var seq, unique, partial int
		var name, origin string
		if err := idxRows.Scan(&seq, &name, &unique, &origin, &partial); err != nil {
			t.Fatalf("scan pragma index_list: %v", err)
		}
		if name == "idx_user_public_keys_fetch_hash" {
			t.Fatalf("expected index idx_user_public_keys_fetch_hash to be dropped by migration 005")
		}
	}
}
