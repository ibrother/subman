package db

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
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
	if _, err := st.AddUserPublicKey(ctx, user.ID, "Dup", "age1pq1examplekey1", 2); !errors.Is(err, ErrDuplicate) {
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

	// Discover & persist server inbounds, then create Mihomo node template bound to an inbound.
	inbounds, err := st.SyncDiscoveredInbounds(ctx, servers[0].ID, []DiscoveredInboundInput{
		{Tag: "vless-reality", Protocol: "vless"},
	})
	if err != nil || len(inbounds) != 1 || inbounds[0].Enabled {
		t.Fatalf("unexpected synced inbounds: %+v err=%v", inbounds, err)
	}
	ib, err := st.UpdateServerInbound(ctx, inbounds[0].ID, "xtls-rprx-vision", true, nil)
	if err != nil || ib.Flow != "xtls-rprx-vision" || !ib.Enabled {
		t.Fatalf("update server inbound: %+v err=%v", ib, err)
	}

	node, err := st.CreateNode(ctx, Node{
		Name:               "JP-Reality",
		Protocol:           "vless",
		MihomoYAMLTemplate: "name: JP-Reality\ntype: vless\nserver: jp.example.com\nport: 443\nuuid: {{UUID}}\n",
		SortOrder:          1,
		Enabled:            true,
		InboundIDs:         []int64{ib.ID},
	})
	if err != nil || node.ID == 0 || len(node.InboundIDs) != 1 || node.InboundIDs[0] != ib.ID {
		t.Fatalf("create node: %+v err=%v", node, err)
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

	inbTraffic, err := st.ListInboundTrafficSummary(ctx, "2026-12-13", "2026-12", 480)
	if err != nil || len(inbTraffic) != 1 || inbTraffic[0].TodayDownlink != 2500 || inbTraffic[0].TotalDownlink != 7500 {
		t.Fatalf("unexpected inbound summary: %+v err=%v", inbTraffic, err)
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
	if err := colRows.Err(); err != nil {
		t.Fatalf("iterate pragma table_info: %v", err)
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
	if err := idxRows.Err(); err != nil {
		t.Fatalf("iterate pragma index_list: %v", err)
	}
}

func TestNodeTemplateAccessModelAndDelayedGrace(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "acl.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	svA, err := st.CreateServer(ctx, "jp-a", "127.0.0.1:10085", true)
	if err != nil {
		t.Fatalf("create svA: %v", err)
	}
	svB, err := st.CreateServer(ctx, "sg-b", "127.0.0.1:10086", true)
	if err != nil {
		t.Fatalf("create svB: %v", err)
	}

	ibsA, err := st.SyncDiscoveredInbounds(ctx, svA.ID, []DiscoveredInboundInput{
		{Tag: "cdn-vless", Protocol: "vless"},
		{Tag: "reality-vless", Protocol: "vless"},
		{Tag: "disabled-ib", Protocol: "vmess"},
	})
	if err != nil || len(ibsA) != 3 {
		t.Fatalf("sync svA inbounds: %+v err=%v", ibsA, err)
	}
	for _, ib := range ibsA {
		if ib.Enabled || !ib.PresentInXray {
			t.Fatalf("unexpected initial inbound state on svA: %+v", ib)
		}
	}
	ibsB, err := st.SyncDiscoveredInbounds(ctx, svB.ID, []DiscoveredInboundInput{
		{Tag: "sg-vless", Protocol: "vless"},
	})
	if err != nil || len(ibsB) != 1 {
		t.Fatalf("unexpected initial inbound on svB: %+v err=%v", ibsB, err)
	}

	byTag := map[string]ServerInbound{}
	for _, ib := range ibsA {
		byTag[ib.InboundTag] = ib
	}
	cdnIB, err := st.UpdateServerInbound(ctx, byTag["cdn-vless"].ID, "", true, nil)
	if err != nil {
		t.Fatalf("enable cdn-vless: %v", err)
	}
	realityIB, err := st.UpdateServerInbound(ctx, byTag["reality-vless"].ID, "xtls-rprx-vision", true, nil)
	if err != nil {
		t.Fatalf("enable reality-vless: %v", err)
	}
	sgIB, err := st.UpdateServerInbound(ctx, ibsB[0].ID, "", true, nil)
	if err != nil {
		t.Fatalf("enable sg-vless: %v", err)
	}

	// Create 3 templates:
	// 1. Direct Reality (auto_bind=true, depends on realityIB)
	// 2. Split uplink/downlink (auto_bind=false, depends on cdnIB + realityIB)
	// 3. Legacy 0-dependency template (must never render)
	directNode, err := st.CreateNode(ctx, Node{
		Name: "JP-Reality", Protocol: "vless", MihomoYAMLTemplate: "name: JP-Reality\ntype: vless\nserver: a.example\nport: 443\nuuid: {{UUID}}",
		SortOrder: 1, Enabled: true, AutoBindNewUsers: true, InboundIDs: []int64{realityIB.ID},
	})
	if err != nil {
		t.Fatalf("create direct node: %v", err)
	}
	splitNode, err := st.CreateNode(ctx, Node{
		Name: "JP-Split-CDN-Reality", Protocol: "vless", MihomoYAMLTemplate: "name: JP-Split\ntype: vless\nserver: a.example\nport: 8443\nuuid: {{UUID}}",
		SortOrder: 2, Enabled: true, AutoBindNewUsers: false, InboundIDs: []int64{cdnIB.ID, realityIB.ID},
	})
	if err != nil {
		t.Fatalf("create split node: %v", err)
	}
	_, err = st.CreateNode(ctx, Node{
		Name: "Legacy-Unbound", Protocol: "vless", MihomoYAMLTemplate: "name: Legacy-Unbound\ntype: vless\nserver: a.example\nport: 443\nuuid: {{UUID}}",
		SortOrder: 3, Enabled: true, AutoBindNewUsers: true, InboundIDs: nil,
	})
	if err != nil {
		t.Fatalf("create legacy node: %v", err)
	}

	alice, _, err := st.GetOrProvisionUser(ctx, "alice@example.com", false, "11111111-1111-4111-8111-111111111111", "tok-a")
	if err != nil {
		t.Fatalf("provision alice: %v", err)
	}
	bob, _, err := st.GetOrProvisionUser(ctx, "bob@example.com", false, "22222222-2222-4222-8222-222222222222", "tok-b")
	if err != nil {
		t.Fatalf("provision bob: %v", err)
	}
	_, _ = st.SetUserEnabled(ctx, bob.ID, false)

	// Auto-bind binds enabled templates with auto_bind_new_users=1 (directNode + legacy, but legacy has 0 deps so not accessible).
	autoNodeIDs, err := st.AutoBindNewUserNodes(ctx, alice.ID)
	if err != nil || len(autoNodeIDs) != 2 {
		t.Fatalf("expected auto-bind to directNode + legacy, got %+v err=%v", autoNodeIDs, err)
	}

	// Only directNode is accessible; effective inbounds = [realityIB].
	acc, err := st.ListAccessibleNodesForUser(ctx, alice.ID)
	if err != nil || len(acc) != 1 || acc[0].ID != directNode.ID {
		t.Fatalf("expected only directNode accessible, got %+v err=%v", acc, err)
	}
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	eff, err := st.ListEffectiveInboundIDsForUser(ctx, alice.ID, now)
	if err != nil || len(eff) != 1 || eff[0] != realityIB.ID {
		t.Fatalf("expected effective inbounds=[%d], got %+v err=%v", realityIB.ID, eff, err)
	}

	// Bind all enabled users to splitNode (binds Alice, skips disabled Bob).
	added, affected, err := st.BindAllEnabledUsersToNode(ctx, splitNode.ID, nil)
	if err != nil || added != 1 || len(affected) != 1 || affected[0] != alice.ID {
		t.Fatalf("expected 1 added binding for splitNode, got added=%d affected=%v err=%v", added, affected, err)
	}
	// Effective inbounds automatically merged & deduplicated: [cdnIB, realityIB].
	eff, err = st.ListEffectiveInboundIDsForUser(ctx, alice.ID, now)
	if err != nil || len(eff) != 2 {
		t.Fatalf("expected deduplicated effective inbounds len=2, got %+v err=%v", eff, err)
	}

	// Delayed unbind of splitNode (1h):
	// - realityIB is SHARED with directNode -> MUST be kept (never delayed/revoked!)
	// - cdnIB is EXCLUSIVE to splitNode -> MUST enter user_inbound_grace for 1h!
	updRes, err := st.SetUserNodes(ctx, alice.ID, []int64{directNode.ID}, RevokeModeDelayed, time.Hour, now, nil)
	if err != nil {
		t.Fatalf("delayed unbind splitNode: %v", err)
	}
	if len(updRes.KeptSharedInboundIDs) != 1 || updRes.KeptSharedInboundIDs[0] != realityIB.ID {
		t.Fatalf("expected shared realityIB kept, got %+v", updRes)
	}
	if len(updRes.DelayedInboundIDs) != 1 || updRes.DelayedInboundIDs[0] != cdnIB.ID || len(updRes.RevokedInboundIDs) != 0 {
		t.Fatalf("expected exclusive cdnIB delayed, got %+v", updRes)
	}
	if len(updRes.PendingGraceInbounds) != 1 || updRes.PendingGraceInbounds[0].InboundID != cdnIB.ID {
		t.Fatalf("expected 1 pending grace inbound for cdnIB, got %+v", updRes.PendingGraceInbounds)
	}

	// Subscription immediately drops splitNode (only directNode accessible),
	// while Xray effective inbounds STILL include cdnIB during the 1h grace window!
	acc, err = st.ListAccessibleNodesForUser(ctx, alice.ID)
	if err != nil || len(acc) != 1 || acc[0].ID != directNode.ID {
		t.Fatalf("expected splitNode immediately hidden from subscription, got %+v err=%v", acc, err)
	}
	effBeforeExpiry, err := st.ListEffectiveInboundIDsForUser(ctx, alice.ID, now.Add(30*time.Minute))
	if err != nil || len(effBeforeExpiry) != 2 {
		t.Fatalf("expected cdnIB kept in Xray during grace window, got %+v err=%v", effBeforeExpiry, err)
	}
	// After 1h expiry -> effective inbounds drops cdnIB and Prune removes the row!
	effAfterExpiry, err := st.ListEffectiveInboundIDsForUser(ctx, alice.ID, now.Add(61*time.Minute))
	if err != nil || len(effAfterExpiry) != 1 || effAfterExpiry[0] != realityIB.ID {
		t.Fatalf("expected only realityIB after grace expiry, got %+v err=%v", effAfterExpiry, err)
	}
	pruned, err := st.PruneExpiredUserInboundGrace(ctx, now.Add(61*time.Minute))
	if err != nil || pruned != 1 {
		t.Fatalf("expected 1 pruned expired grace row, got %d err=%v", pruned, err)
	}

	// Re-bind splitNode and test batch unbind + re-bind cancellation + disable-user immediate clear.
	if _, err := st.SetUserNodes(ctx, alice.ID, []int64{directNode.ID, splitNode.ID}, RevokeModeImmediate, 0, now, nil); err != nil {
		t.Fatalf("rebind both: %v", err)
	}
	batchRes, err := st.UnbindUsersFromNode(ctx, splitNode.ID, nil, true, RevokeModeDelayed, time.Hour, now, nil)
	if err != nil || batchRes.RemovedBindings != 1 || batchRes.DelayedInboundCount != 1 || batchRes.KeptSharedCount != 1 {
		t.Fatalf("unexpected batch delayed unbind: %+v err=%v", batchRes, err)
	}
	// Re-binding splitNode automatically cancels pending grace for cdnIB.
	if _, _, err := st.BindAllEnabledUsersToNode(ctx, splitNode.ID, nil); err != nil {
		t.Fatalf("rebind all: %v", err)
	}
	if pending, err := st.ListPendingUserInboundGrace(ctx, alice.ID, now); err != nil || len(pending) != 0 {
		t.Fatalf("expected re-bind to cancel grace, got %+v err=%v", pending, err)
	}

	// Schedule grace again, then disable Alice -> grace MUST be cleared immediately.
	if _, err := st.SetUserNodes(ctx, alice.ID, []int64{directNode.ID}, RevokeModeDelayed, time.Hour, now, nil); err != nil {
		t.Fatalf("schedule grace before disable: %v", err)
	}
	if _, err := st.SetUserEnabled(ctx, alice.ID, false); err != nil {
		t.Fatalf("disable alice: %v", err)
	}
	if pending, err := st.ListPendingUserInboundGrace(ctx, alice.ID, now); err != nil || len(pending) != 0 {
		t.Fatalf("expected disable user to clear grace, got %+v err=%v", pending, err)
	}

	// Re-enable Alice & bind splitNode; disabling cdnIB hides splitNode AND drops realityIB if directNode is unbound (strict 1:1).
	if _, err := st.SetUserEnabled(ctx, alice.ID, true); err != nil {
		t.Fatalf("re-enable alice: %v", err)
	}
	if _, err := st.SetUserNodes(ctx, alice.ID, []int64{splitNode.ID}, RevokeModeImmediate, 0, now, nil); err != nil {
		t.Fatalf("bind only splitNode: %v", err)
	}
	if _, err := st.UpdateServerInbound(ctx, cdnIB.ID, "", false, nil); err != nil {
		t.Fatalf("disable cdnIB: %v", err)
	}
	if acc, err := st.ListAccessibleNodesForUser(ctx, alice.ID); err != nil || len(acc) != 0 {
		t.Fatalf("expected splitNode hidden when cdnIB disabled, got %+v err=%v", acc, err)
	}
	if eff, err := st.ListEffectiveInboundIDsForUser(ctx, alice.ID, now); err != nil || len(eff) != 0 {
		t.Fatalf("expected strict 1:1 Xray exclusion for broken splitNode, got %+v err=%v", eff, err)
	}

	// Soft-missing in Xray preserves node dependency; disabling server hides nodes; deleting svB cascades sgIB.
	if _, err := st.UpdateServer(ctx, svA.ID, svA.Name, svA.GRPCAddr, false, nil); err != nil {
		t.Fatalf("disable svA: %v", err)
	}
	if err := st.DeleteServer(ctx, svB.ID); err != nil {
		t.Fatalf("delete svB: %v", err)
	}
	if _, err := st.GetServerInbound(ctx, sgIB.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected sgIB cascaded on server delete, got err=%v", err)
	}
}

func TestMigration011BackfillsUserNodesAndAutoBind(t *testing.T) {
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "upgrade011.db")

	// Open a fresh store, roll back migration 011 to simulate an existing v0.4.7 DB at migration 010.
	st, err := Open(dbFile)
	if err != nil {
		t.Fatalf("open initial db: %v", err)
	}
	setupLegacySQL := `
		DELETE FROM schema_migrations WHERE version = '011_user_node_bindings.sql';
		DROP TABLE IF EXISTS user_inbound_grace;
		DROP TABLE IF EXISTS user_nodes;
		ALTER TABLE nodes DROP COLUMN auto_bind_new_users;
		ALTER TABLE servers ADD COLUMN auto_bind_new_users INTEGER NOT NULL DEFAULT 1;
		ALTER TABLE server_inbounds ADD COLUMN auto_bind_new_users INTEGER NOT NULL DEFAULT 0;
		CREATE TABLE user_inbounds (
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			inbound_id INTEGER NOT NULL REFERENCES server_inbounds(id) ON DELETE CASCADE,
			created_at TEXT NOT NULL,
			PRIMARY KEY (user_id, inbound_id)
		);
		INSERT INTO servers (id, name, grpc_addr, enabled, auto_bind_new_users, created_at, updated_at)
		VALUES (1, 'jp', '127.0.0.1:10085', 1, 1, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
		INSERT INTO server_inbounds (id, server_id, inbound_tag, protocol, flow, enabled, auto_bind_new_users, present_in_xray, created_at, updated_at)
		VALUES
			(10, 1, 'reality', 'vless', 'xtls-rprx-vision', 1, 1, 1, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'),
			(11, 1, 'cdn', 'vless', '', 1, 0, 1, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
		INSERT INTO nodes (id, name, protocol, mihomo_yaml_template, sort_order, enabled, created_at, updated_at)
		VALUES
			(100, 'Direct', 'vless', 'name: Direct', 1, 1, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'),
			(101, 'Split', 'vless', 'name: Split', 2, 1, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
		INSERT INTO node_inbounds (node_id, inbound_id) VALUES (100, 10), (101, 10), (101, 11);
		INSERT INTO users (id, email, role, enabled, xray_uuid, sub_token, created_at, updated_at)
		VALUES
			(1, 'alice@example.com', 'user', 1, '11111111-1111-4111-8111-111111111111', 'tok-a', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'),
			(2, 'bob@example.com', 'user', 1, '22222222-2222-4222-8222-222222222222', 'tok-b', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
		-- Alice had both 10 & 11 (qualifies for Direct + Split); Bob had only 10 (qualifies for Direct only).
		INSERT INTO user_inbounds (user_id, inbound_id, created_at)
		VALUES (1, 10, '2026-01-02T00:00:00Z'), (1, 11, '2026-01-02T00:00:00Z'), (2, 10, '2026-01-02T00:00:00Z');
	`
	if _, err := st.db.ExecContext(ctx, setupLegacySQL); err != nil {
		t.Fatalf("seed legacy v0.4.7 schema: %v", err)
	}
	_ = st.Close()

	// Re-open store -> migration 011 runs automatically!
	upgraded, err := Open(dbFile)
	if err != nil {
		t.Fatalf("re-open with migration 011: %v", err)
	}
	defer upgraded.Close()

	aliceNodes, err := upgraded.ListUserNodeIDs(ctx, 1)
	if err != nil || len(aliceNodes) != 2 || aliceNodes[0] != 100 || aliceNodes[1] != 101 {
		t.Fatalf("expected alice backfilled to [100, 101], got %+v err=%v", aliceNodes, err)
	}
	bobNodes, err := upgraded.ListUserNodeIDs(ctx, 2)
	if err != nil || len(bobNodes) != 1 || bobNodes[0] != 100 {
		t.Fatalf("expected bob backfilled to [100], got %+v err=%v", bobNodes, err)
	}
	direct, err := upgraded.GetNode(ctx, 100)
	if err != nil || !direct.AutoBindNewUsers || direct.BoundUserCount != 2 {
		t.Fatalf("expected Direct auto_bind=true bound=2, got %+v err=%v", direct, err)
	}
	split, err := upgraded.GetNode(ctx, 101)
	if err != nil || split.AutoBindNewUsers || split.BoundUserCount != 1 {
		t.Fatalf("expected Split auto_bind=false bound=1, got %+v err=%v", split, err)
	}
	// Verify user_inbounds table is gone.
	var tblCount int
	if err := upgraded.readDB.QueryRowContext(ctx, `SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name='user_inbounds'`).Scan(&tblCount); err != nil || tblCount != 0 {
		t.Fatalf("expected user_inbounds dropped, count=%d err=%v", tblCount, err)
	}
}

func TestCompactHistoryPreservesTotalsAndCapsAuditLogs(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "compact.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	sv, err := st.CreateServer(ctx, "edge-1", "127.0.0.1:10085", true)
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	alice, _, err := st.GetOrProvisionUser(ctx, "alice@example.com", false, "11111111-1111-4111-8111-111111111111", "tok-compact")
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}

	nowUTC := time.Now().UTC()
	old45 := nowUTC.AddDate(0, 0, -45).Format("2006-01-02T15")
	old40 := nowUTC.AddDate(0, 0, -40).Format("2006-01-02T15")
	recent10 := nowUTC.AddDate(0, 0, -10).Format("2006-01-02T15")
	todayHour := nowUTC.Format("2006-01-02T15")

	// Two expired hourly buckets (>35d) + two recent buckets (<=35d).
	// Also seed a legacy inbound ("vless-old") that only has expired traffic to verify UNION ALL.
	if err := st.AddTrafficDeltas(ctx, sv.ID, old45,
		map[int64][2]int64{alice.ID: {1000, 2000}},
		map[string][2]int64{"vless-active": {1000, 2000}, "vless-old": {500, 600}},
	); err != nil {
		t.Fatalf("seed old45: %v", err)
	}
	if err := st.AddTrafficDeltas(ctx, sv.ID, old40,
		map[int64][2]int64{alice.ID: {3000, 4000}},
		map[string][2]int64{"vless-active": {3000, 4000}},
	); err != nil {
		t.Fatalf("seed old40: %v", err)
	}
	if err := st.AddTrafficDeltas(ctx, sv.ID, recent10,
		map[int64][2]int64{alice.ID: {100, 200}},
		map[string][2]int64{"vless-active": {100, 200}},
	); err != nil {
		t.Fatalf("seed recent10: %v", err)
	}
	if err := st.AddTrafficDeltas(ctx, sv.ID, todayHour,
		map[int64][2]int64{alice.ID: {50, 60}},
		map[string][2]int64{"vless-active": {50, 60}},
	); err != nil {
		t.Fatalf("seed today: %v", err)
	}

	for i := 1; i <= 15; i++ {
		if err := st.AddAuditLog(ctx, &alice.ID, "test_action", fmt.Sprintf("target-%d", i), "detail"); err != nil {
			t.Fatalf("add audit log %d: %v", i, err)
		}
	}

	rep, err := st.CompactHistory(ctx, DefaultTrafficRetainDays, 5)
	if err != nil {
		t.Fatalf("compact history: %v", err)
	}
	if rep.CompactedUserHourlyRows != 2 || rep.CompactedInboundHourlyRows != 3 || rep.PrunedAuditLogs != 10 {
		t.Fatalf("unexpected compaction report: %+v", rep)
	}

	// Verify exact lifetime totals are preserved across all query paths.
	today, month, _ := DatesForTZOffset(0, 29)
	ut, err := st.GetUserTrafficTotals(ctx, alice.ID, today, month, 0)
	if err != nil {
		t.Fatalf("get user totals: %v", err)
	}
	if ut.TotalUplink != 4150 || ut.TotalDownlink != 6260 || ut.TodayUplink != 50 || ut.TodayDownlink != 60 {
		t.Fatalf("unexpected user totals after compaction: %+v", ut)
	}

	gt, err := st.GetGlobalTrafficTotals(ctx, today, month, 0)
	if err != nil {
		t.Fatalf("get global totals: %v", err)
	}
	if gt.TotalUplink != 4150 || gt.TotalDownlink != 6260 {
		t.Fatalf("unexpected global totals after compaction: %+v", gt)
	}

	adminUsers, err := st.ListUsersAdminView(ctx, month, 0)
	if err != nil || len(adminUsers) != 1 || adminUsers[0].TotalUplink != 4150 || adminUsers[0].TotalDownlink != 6260 {
		t.Fatalf("unexpected admin user totals after compaction: %+v err=%v", adminUsers, err)
	}

	ibs, err := st.ListInboundTrafficSummary(ctx, today, month, 0)
	if err != nil || len(ibs) != 2 {
		t.Fatalf("expected 2 inbound summaries (active + archive-only), got %+v err=%v", ibs, err)
	}
	ibByTag := map[string]InboundTrafficSummary{}
	for _, ib := range ibs {
		ibByTag[ib.InboundTag] = ib
	}
	if ibByTag["vless-active"].TotalUplink != 4150 || ibByTag["vless-active"].TotalDownlink != 6260 || ibByTag["vless-active"].TodayUplink != 50 {
		t.Fatalf("unexpected vless-active summary: %+v", ibByTag["vless-active"])
	}
	if ibByTag["vless-old"].TotalUplink != 500 || ibByTag["vless-old"].TotalDownlink != 600 || ibByTag["vless-old"].TodayUplink != 0 {
		t.Fatalf("unexpected archive-only vless-old summary: %+v", ibByTag["vless-old"])
	}

	// Verify audit logs capped at newest 5.
	logs, err := st.ListAuditLogs(ctx, 100)
	if err != nil || len(logs) != 5 || logs[0].Target != "target-15" || logs[4].Target != "target-11" {
		t.Fatalf("unexpected pruned audit logs: %+v err=%v", logs, err)
	}

	// Verify idempotency on second compaction.
	rep2, err := st.CompactHistory(ctx, DefaultTrafficRetainDays, 5)
	if err != nil {
		t.Fatalf("second compact history: %v", err)
	}
	if rep2.CompactedUserHourlyRows != 0 || rep2.CompactedInboundHourlyRows != 0 || rep2.PrunedAuditLogs != 0 {
		t.Fatalf("expected idempotent second compaction, got %+v", rep2)
	}
}

func TestGetOrProvisionUserThrottlesLoginWrite(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "throttle.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	u1, created, err := st.GetOrProvisionUser(ctx, "user@example.com", false, "11111111-1111-4111-8111-111111111111", "tok-1")
	if err != nil || !created || u1.LastLoginAt == nil {
		t.Fatalf("initial provision failed: u=%+v created=%v err=%v", u1, created, err)
	}

	// Immediate repeat auth within 5m should skip DB write (read-only path).
	u2, created2, err := st.GetOrProvisionUser(ctx, "user@example.com", false, "22222222-2222-4222-8222-222222222222", "tok-2")
	if err != nil || created2 {
		t.Fatalf("second auth failed: u=%+v created=%v err=%v", u2, created2, err)
	}
	if !u2.UpdatedAt.Equal(u1.UpdatedAt) || u2.Role != "user" {
		t.Fatalf("expected throttled login to preserve updated_at without DB write, got u1=%v u2=%v", u1.UpdatedAt, u2.UpdatedAt)
	}

	// Promoting to seed admin must write immediately even within 5m.
	u3, _, err := st.GetOrProvisionUser(ctx, "user@example.com", true, "33333333-3333-4333-8333-333333333333", "tok-3")
	if err != nil || u3.Role != "admin" {
		t.Fatalf("expected immediate seed admin promotion, got u3=%+v err=%v", u3, err)
	}
}

func TestOpenFileBackedSQLitePragmas(t *testing.T) {
	dbFile := filepath.Join(t.TempDir(), "tuned.db")
	st, err := Open(dbFile)
	if err != nil {
		t.Fatalf("open file-backed store: %v", err)
	}
	defer st.Close()

	if fi, err := os.Stat(dbFile); err != nil {
		t.Fatalf("stat db file: %v", err)
	} else if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected db file mode 0600, got %04o", perm)
	}

	var cacheSize int
	if err := st.db.QueryRow(`PRAGMA cache_size;`).Scan(&cacheSize); err != nil {
		t.Fatalf("read writer cache_size: %v", err)
	}
	if cacheSize != -32768 {
		t.Fatalf("expected writer cache_size=-32768, got %d", cacheSize)
	}

	var readerCacheSize int
	if err := st.readDB.QueryRow(`PRAGMA cache_size;`).Scan(&readerCacheSize); err != nil {
		t.Fatalf("read reader cache_size: %v", err)
	}
	if readerCacheSize != -8192 {
		t.Fatalf("expected reader cache_size=-8192, got %d", readerCacheSize)
	}

	var tempStore int
	if err := st.readDB.QueryRow(`PRAGMA temp_store;`).Scan(&tempStore); err != nil {
		t.Fatalf("read reader temp_store: %v", err)
	}
	if tempStore != 2 {
		t.Fatalf("expected reader temp_store=2 (MEMORY), got %d", tempStore)
	}

	var queryOnly int
	if err := st.readDB.QueryRow(`PRAGMA query_only;`).Scan(&queryOnly); err != nil {
		t.Fatalf("read reader query_only: %v", err)
	}
	if queryOnly != 1 {
		t.Fatalf("expected reader query_only=1, got %d", queryOnly)
	}
}

func TestGetOrCreateSecretPersistsAcrossReopen(t *testing.T) {
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "secrets.db")

	st1, err := Open(dbFile)
	if err != nil {
		t.Fatalf("open store 1: %v", err)
	}
	k1, err := st1.GetOrCreateSecret(ctx, "sub_etag_hmac_key", 32)
	if err != nil || len(k1) != 32 {
		t.Fatalf("create secret: len=%d err=%v", len(k1), err)
	}
	kOther, err := st1.GetOrCreateSecret(ctx, "other_key", 32)
	if err != nil || string(kOther) == string(k1) {
		t.Fatalf("expected distinct secret for distinct key name")
	}
	_ = st1.Close()

	st2, err := Open(dbFile)
	if err != nil {
		t.Fatalf("open store 2: %v", err)
	}
	defer st2.Close()

	k2, err := st2.GetOrCreateSecret(ctx, "sub_etag_hmac_key", 32)
	if err != nil || string(k2) != string(k1) {
		t.Fatalf("expected persisted secret to match across reopen")
	}
}

func TestAtomicUUIDCooldownKeyLimitAndLoginTouchSafety(t *testing.T) {
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "atomic.db")
	st, err := Open(dbFile)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	u, created, err := st.GetOrProvisionUser(ctx, "bob@example.com", false, "11111111-1111-4111-8111-111111111111", "tok-bob")
	if err != nil || !created {
		t.Fatalf("provision bob: created=%v err=%v", created, err)
	}

	// Atomic UUID cooldown: first reset succeeds, immediate second reset returns CooldownError.
	if _, err := st.UpdateUserUUIDWithCooldown(ctx, u.ID, "22222222-2222-4222-8222-222222222222", time.Minute); err != nil {
		t.Fatalf("first uuid reset failed: %v", err)
	}
	_, err = st.UpdateUserUUIDWithCooldown(ctx, u.ID, "33333333-3333-4333-8333-333333333333", time.Minute)
	if cdErr, ok := errors.AsType[*CooldownError](err); !ok || cdErr.Remaining <= 0 {
		t.Fatalf("expected CooldownError on immediate second reset, got: %v", err)
	}

	// Atomic public key limit returns ErrKeyLimitReached.
	if _, err := st.AddUserPublicKey(ctx, u.ID, "dev1", "age1pq1keyone", 1); err != nil {
		t.Fatalf("add first key: %v", err)
	}
	if _, err := st.AddUserPublicKey(ctx, u.ID, "dev2", "age1pq1keytwo", 1); !errors.Is(err, ErrKeyLimitReached) {
		t.Fatalf("expected ErrKeyLimitReached, got: %v", err)
	}

	// Login touch for non-seed user must NOT revert disabled status or role.
	if _, err := st.SetUserEnabled(ctx, u.ID, false); err != nil {
		t.Fatalf("disable bob: %v", err)
	}
	// Backdate last_login_at so GetOrProvisionUser triggers a touch write.
	old := time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339)
	if _, err := st.db.ExecContext(ctx, `UPDATE users SET last_login_at = ? WHERE id = ?`, old, u.ID); err != nil {
		t.Fatalf("backdate last_login_at: %v", err)
	}
	reloaded, _, err := st.GetOrProvisionUser(ctx, "bob@example.com", false, "unused", "unused")
	if err != nil {
		t.Fatalf("get or provision bob: %v", err)
	}
	if reloaded.Enabled {
		t.Fatalf("expected disabled user to stay disabled after login touch")
	}
	if reloaded.LastLoginAt == nil || reloaded.LastLoginAt.UTC().Format(time.RFC3339) != old {
		t.Fatalf("expected disabled user last_login_at to remain untouched (%s), got %v", old, reloaded.LastLoginAt)
	}

	// Migration 009 must drop the 5 redundant/unused indexes.
	for _, idx := range []string{
		"idx_users_email",
		"idx_users_sub_token",
		"idx_server_inbounds_server",
		"idx_user_traffic_hourly_hour",
		"idx_audit_logs_created",
	} {
		var cnt int
		if err := st.readDB.QueryRowContext(ctx, `SELECT COUNT(1) FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&cnt); err != nil {
			t.Fatalf("query index %s: %v", idx, err)
		}
		if cnt != 0 {
			t.Fatalf("expected redundant index %s to be dropped", idx)
		}
	}

	// SQLite files should be restricted to 0600.
	if info, err := os.Stat(dbFile); err == nil && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected db file mode 0600, got %o", info.Mode().Perm())
	}
}

func TestDeleteInboundOrServerDisablesDependentMultiInboundNodes(t *testing.T) {
	ctx := t.Context()
	st, err := Open(filepath.Join(t.TempDir(), "cascade-guard.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	svA, err := st.CreateServer(ctx, "sv-a", "127.0.0.1:10085", true)
	if err != nil {
		t.Fatalf("create svA: %v", err)
	}
	svB, err := st.CreateServer(ctx, "sv-b", "127.0.0.1:10086", true)
	if err != nil {
		t.Fatalf("create svB: %v", err)
	}

	ibsA, err := st.SyncDiscoveredInbounds(ctx, svA.ID, []DiscoveredInboundInput{{Tag: "up-a", Protocol: "vless"}})
	if err != nil || len(ibsA) != 1 {
		t.Fatalf("sync svA inbounds: %+v err=%v", ibsA, err)
	}
	ibsB, err := st.SyncDiscoveredInbounds(ctx, svB.ID, []DiscoveredInboundInput{{Tag: "down-b", Protocol: "vless"}})
	if err != nil || len(ibsB) != 1 {
		t.Fatalf("sync svB inbounds: %+v err=%v", ibsB, err)
	}
	if _, err := st.UpdateServerInbound(ctx, ibsA[0].ID, "", true, nil); err != nil {
		t.Fatalf("enable ibA: %v", err)
	}
	if _, err := st.UpdateServerInbound(ctx, ibsB[0].ID, "", true, nil); err != nil {
		t.Fatalf("enable ibB: %v", err)
	}

	alice, _, err := st.GetOrProvisionUser(ctx, "alice@example.com", false, "11111111-1111-4111-8111-111111111111", "tok-alice")
	if err != nil {
		t.Fatalf("provision alice: %v", err)
	}

	// Multi-inbound node requires BOTH ibA and ibB, bound to alice.
	splitNode, err := st.CreateNode(ctx, Node{
		Name:               "Split-AB",
		Protocol:           "vless",
		MihomoYAMLTemplate: "name: Split-AB\ntype: vless\nserver: a.example.com\nport: 443\nuuid: {{UUID}}",
		Enabled:            true,
		InboundIDs:         []int64{ibsA[0].ID, ibsB[0].ID},
	})
	if err != nil {
		t.Fatalf("create splitNode: %v", err)
	}
	if _, err := st.SetUserNodes(ctx, alice.ID, []int64{splitNode.ID}, RevokeModeImmediate, 0, time.Now(), nil); err != nil {
		t.Fatalf("bind alice to splitNode: %v", err)
	}
	if acc, err := st.ListAccessibleNodesForUser(ctx, alice.ID); err != nil || len(acc) != 1 {
		t.Fatalf("alice must see Split-AB before deletion, got %d err=%v", len(acc), err)
	}

	// Deleting ibB must disable Split-AB atomically so alice no longer sees broken split config.
	if err := st.DeleteServerInbound(ctx, ibsB[0].ID); err != nil {
		t.Fatalf("delete ibB: %v", err)
	}
	if acc, err := st.ListAccessibleNodesForUser(ctx, alice.ID); err != nil || len(acc) != 0 {
		t.Fatalf("alice must NOT see Split-AB after ibB deletion, got %d err=%v", len(acc), err)
	}
	nodes, err := st.ListNodes(ctx)
	if err != nil || len(nodes) != 1 || nodes[0].ID != splitNode.ID || nodes[0].Enabled {
		t.Fatalf("expected Split-AB to be disabled after DeleteServerInbound, got %+v err=%v", nodes, err)
	}

	// Re-create ibB on svB, re-enable Split-AB depending on both, then test DeleteServer(svB).
	ibsB2, err := st.SyncDiscoveredInbounds(ctx, svB.ID, []DiscoveredInboundInput{{Tag: "down-b2", Protocol: "vless"}})
	if err != nil || len(ibsB2) != 1 {
		t.Fatalf("sync svB2 inbounds: %+v err=%v", ibsB2, err)
	}
	if _, err := st.UpdateServerInbound(ctx, ibsB2[0].ID, "", true, nil); err != nil {
		t.Fatalf("enable ibB2: %v", err)
	}
	if _, err := st.UpdateNode(ctx, Node{
		ID:                 splitNode.ID,
		Name:               splitNode.Name,
		Protocol:           splitNode.Protocol,
		MihomoYAMLTemplate: splitNode.MihomoYAMLTemplate,
		Enabled:            true,
		InboundIDs:         []int64{ibsA[0].ID, ibsB2[0].ID},
	}, nil); err != nil {
		t.Fatalf("re-enable Split-AB: %v", err)
	}
	if err := st.DeleteServer(ctx, svB.ID); err != nil {
		t.Fatalf("delete svB: %v", err)
	}
	if acc, err := st.ListAccessibleNodesForUser(ctx, alice.ID); err != nil || len(acc) != 0 {
		t.Fatalf("alice must NOT gain access to Split-AB after DeleteServer(svB), got %d err=%v", len(acc), err)
	}
	nodes, err = st.ListNodes(ctx)
	if err != nil || len(nodes) != 1 || nodes[0].Enabled {
		t.Fatalf("expected Split-AB to be disabled after DeleteServer(svB), got %+v err=%v", nodes, err)
	}
}

func TestServerQuotaCycleWindows(t *testing.T) {
	mustTime := func(s string) time.Time {
		t.Helper()
		tm, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatalf("parse %s: %v", s, err)
		}
		return tm
	}

	cases := []struct {
		name      string
		sv        Server
		now       string
		wantStart string
		wantNext  string
	}{
		{
			name:      "monthly_day 31 clamped in non-leap Feb before 28th",
			sv:        Server{ResetCycleType: ResetCycleMonthlyDay, ResetDay: 31, ResetTimezone: "UTC"},
			now:       "2026-02-15T12:00:00Z",
			wantStart: "2026-01-31T00:00:00Z",
			wantNext:  "2026-02-28T00:00:00Z",
		},
		{
			name:      "monthly_day 31 clamped in non-leap Feb on 28th returns to Mar 31",
			sv:        Server{ResetCycleType: ResetCycleMonthlyDay, ResetDay: 31, ResetTimezone: "UTC"},
			now:       "2026-02-28T00:00:00Z",
			wantStart: "2026-02-28T00:00:00Z",
			wantNext:  "2026-03-31T00:00:00Z",
		},
		{
			name:      "monthly_day 31 clamped in leap Feb 2028 on 28th waits for 29th",
			sv:        Server{ResetCycleType: ResetCycleMonthlyDay, ResetDay: 31, ResetTimezone: "UTC"},
			now:       "2028-02-28T18:00:00Z",
			wantStart: "2028-01-31T00:00:00Z",
			wantNext:  "2028-02-29T00:00:00Z",
		},
		{
			name:      "monthly_day 31 clamped in leap Feb 2028 on 29th advances to Mar 31",
			sv:        Server{ResetCycleType: ResetCycleMonthlyDay, ResetDay: 31, ResetTimezone: "UTC"},
			now:       "2028-02-29T00:00:00Z",
			wantStart: "2028-02-29T00:00:00Z",
			wantNext:  "2028-03-31T00:00:00Z",
		},
		{
			name:      "monthly_day 31 clamped in April to 30th",
			sv:        Server{ResetCycleType: ResetCycleMonthlyDay, ResetDay: 31, ResetTimezone: "UTC"},
			now:       "2026-04-30T01:00:00Z",
			wantStart: "2026-04-30T00:00:00Z",
			wantNext:  "2026-05-31T00:00:00Z",
		},
		{
			name:      "monthly_day year boundary Dec->Jan",
			sv:        Server{ResetCycleType: ResetCycleMonthlyDay, ResetDay: 15, ResetTimezone: "UTC"},
			now:       "2026-01-10T00:00:00Z",
			wantStart: "2025-12-15T00:00:00Z",
			wantNext:  "2026-01-15T00:00:00Z",
		},
		{
			name:      "monthly_day IANA Asia/Shanghai UTC+8 boundary",
			sv:        Server{ResetCycleType: ResetCycleMonthlyDay, ResetDay: 15, ResetTimezone: "Asia/Shanghai"},
			now:       "2026-02-14T16:30:00Z", // 2026-02-15 00:30+08:00
			wantStart: "2026-02-14T16:00:00Z",
			wantNext:  "2026-03-14T16:00:00Z",
		},
		{
			name:      "rolling_30d second period",
			sv:        Server{ResetCycleType: ResetCycleRolling30d, ResetAnchorDate: "2026-01-01", ResetTimezone: "UTC"},
			now:       "2026-02-10T05:00:00Z", // day +40 -> period 1: Jan 31 .. Mar 2
			wantStart: "2026-01-31T00:00:00Z",
			wantNext:  "2026-03-02T00:00:00Z",
		},
		{
			name:      "rolling_30d >292 years apart does not saturate time.Duration",
			sv:        Server{ResetCycleType: ResetCycleRolling30d, ResetAnchorDate: "1600-01-01", ResetTimezone: "UTC"},
			now:       "2026-02-10T05:00:00Z", // 155,634 days (mod 30 = 24) -> Jan 17 .. Feb 16
			wantStart: "2026-01-17T00:00:00Z",
			wantNext:  "2026-02-16T00:00:00Z",
		},
	}

	if _, err := ValidateServerQuotaConfig(ServerQuotaConfig{
		MonthlyQuotaBytes: 1_000_000_000,
		TrafficMultiplier: 2,
		ResetCycleType:    ResetCycleRolling30d,
		ResetAnchorDate:   "1969-12-31",
		ResetTimezone:     "UTC",
	}); err == nil {
		t.Fatal("expected ValidateServerQuotaConfig to reject anchor year < 1970")
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotStart, gotNext := ComputeServerCycleWindow(tc.sv, mustTime(tc.now))
			if !gotStart.UTC().Equal(mustTime(tc.wantStart)) || !gotNext.UTC().Equal(mustTime(tc.wantNext)) {
				t.Fatalf("got [%s, %s), want [%s, %s)",
					gotStart.UTC().Format(time.RFC3339), gotNext.UTC().Format(time.RFC3339),
					tc.wantStart, tc.wantNext)
			}
		})
	}
}

func TestServerQuotaCalibrationAndUserAggregation(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "quota.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	const GB int64 = 1_000_000_000

	now := time.Date(2026, 2, 18, 10, 30, 0, 0, time.UTC)

	svA, err := st.CreateServer(ctx, "dmit-a", "127.0.0.1:10085", true)
	if err != nil {
		t.Fatalf("create svA: %v", err)
	}
	svB, err := st.CreateServer(ctx, "vps-b", "127.0.0.1:10086", true)
	if err != nil {
		t.Fatalf("create svB: %v", err)
	}
	svC, err := st.CreateServer(ctx, "unmetered-c", "127.0.0.1:10087", true)
	if err != nil {
		t.Fatalf("create svC: %v", err)
	}

	// Configure A: 1000 GB bidirectional (2x -> 500 GB client usable), monthly reset day 15 (next: Mar 15).
	svA, err = st.UpdateServerQuota(ctx, svA.ID, ServerQuotaConfig{
		MonthlyQuotaBytes: 1000 * GB,
		TrafficMultiplier: 2,
		ResetCycleType:    ResetCycleMonthlyDay,
		ResetDay:          15,
		ResetTimezone:     "UTC",
	}, now)
	if err != nil {
		t.Fatalf("update quota svA: %v", err)
	}
	// Configure B: 500 GB unidirectional (1x -> 500 GB client usable), monthly reset day 20 (next: Feb 20, earlier than A!).
	svB, err = st.UpdateServerQuota(ctx, svB.ID, ServerQuotaConfig{
		MonthlyQuotaBytes: 500 * GB,
		TrafficMultiplier: 1,
		ResetCycleType:    ResetCycleMonthlyDay,
		ResetDay:          20,
		ResetTimezone:     "UTC",
	}, now)
	if err != nil {
		t.Fatalf("update quota svB: %v", err)
	}
	_ = svC // monthly_quota_bytes = 0 (unmetered)

	// Record 100 GB Xray traffic on A in current cycle (2026-02-18T10) -> 200 GB raw DMIT used, 800 GB raw rem, 400 GB usable rem.
	if err := st.AddTrafficDeltas(ctx, svA.ID, "2026-02-18T10", nil, map[string][2]int64{
		"in-a1": {20 * GB, 80 * GB},
	}); err != nil {
		t.Fatalf("add traffic A: %v", err)
	}
	// Record 100 GB Xray traffic on B in current cycle -> 100 GB raw/usable used, 400 GB remaining.
	if err := st.AddTrafficDeltas(ctx, svB.ID, "2026-02-18T10", nil, map[string][2]int64{
		"in-b1": {10 * GB, 90 * GB},
	}); err != nil {
		t.Fatalf("add traffic B: %v", err)
	}

	// Calibrate A to DMIT remaining = 600 GB (implies 400 GB raw used, offset = +200 GB).
	svA, err = st.CalibrateServerQuota(ctx, svA.ID, "remaining", 600*GB, now)
	if err != nil {
		t.Fatalf("calibrate A: %v", err)
	}
	if svA.QuotaStatus == nil || !svA.QuotaStatus.Calibrated || svA.QuotaStatus.RawRemainingBytes != 600*GB || svA.QuotaStatus.UsableRemainingBytes != 300*GB {
		t.Fatalf("unexpected calibrated status on A: %+v", svA.QuotaStatus)
	}

	// Add 25 GB more Xray traffic in the SAME UTC hour bucket -> raw used must increase by +50 GB (zero double-counting).
	if err := st.AddTrafficDeltas(ctx, svA.ID, "2026-02-18T10", nil, map[string][2]int64{
		"in-a1": {5 * GB, 20 * GB},
	}); err != nil {
		t.Fatalf("add post-calibration traffic A: %v", err)
	}
	listA := []Server{svA}
	if err := st.PopulateServerQuotaStatuses(ctx, listA, now); err != nil {
		t.Fatalf("populate A: %v", err)
	}
	if listA[0].QuotaStatus.RawRemainingBytes != 550*GB || listA[0].QuotaStatus.UsableRemainingBytes != 275*GB {
		t.Fatalf("expected 550 GB raw / 275 GB usable remaining after +25 GB xray, got %+v", listA[0].QuotaStatus)
	}

	// Advance into next cycle (2026-03-16) -> calibration offset must auto-expire!
	nextCycleNow := time.Date(2026, 3, 16, 0, 0, 0, 0, time.UTC)
	if err := st.PopulateServerQuotaStatuses(ctx, listA, nextCycleNow); err != nil {
		t.Fatalf("populate A next cycle: %v", err)
	}
	if listA[0].QuotaStatus.Calibrated || listA[0].QuotaStatus.RawRemainingBytes != 1000*GB || listA[0].QuotaStatus.UsableRemainingBytes != 500*GB {
		t.Fatalf("expected calibration auto-reset in next cycle, got %+v", listA[0].QuotaStatus)
	}

	// Wire up inbounds, two templates on A (dedup test!), one template on B, one on unmetered C.
	ibsA, _ := st.SyncDiscoveredInbounds(ctx, svA.ID, []DiscoveredInboundInput{{Tag: "in-a1", Protocol: "vless"}, {Tag: "in-a2", Protocol: "vless"}})
	ibsB, _ := st.SyncDiscoveredInbounds(ctx, svB.ID, []DiscoveredInboundInput{{Tag: "in-b1", Protocol: "vless"}})
	ibsC, _ := st.SyncDiscoveredInbounds(ctx, svC.ID, []DiscoveredInboundInput{{Tag: "in-c1", Protocol: "vless"}})
	for _, id := range []int64{ibsA[0].ID, ibsA[1].ID, ibsB[0].ID, ibsC[0].ID} {
		if _, err := st.UpdateServerInbound(ctx, id, "", true, nil); err != nil {
			t.Fatalf("enable inbound %d: %v", id, err)
		}
	}
	nodeA1, err := st.CreateNode(ctx, Node{Name: "A-1", Protocol: "vless", MihomoYAMLTemplate: "name: A-1\ntype: vless\n", Enabled: true, InboundIDs: []int64{ibsA[0].ID}})
	if err != nil {
		t.Fatalf("create node A-1: %v", err)
	}
	nodeA2, err := st.CreateNode(ctx, Node{Name: "A-2", Protocol: "vless", MihomoYAMLTemplate: "name: A-2\ntype: vless\n", Enabled: true, InboundIDs: []int64{ibsA[1].ID}})
	if err != nil {
		t.Fatalf("create node A-2: %v", err)
	}
	nodeB1, err := st.CreateNode(ctx, Node{Name: "B-1", Protocol: "vless", MihomoYAMLTemplate: "name: B-1\ntype: vless\n", Enabled: true, InboundIDs: []int64{ibsB[0].ID}})
	if err != nil {
		t.Fatalf("create node B-1: %v", err)
	}
	nodeC1, err := st.CreateNode(ctx, Node{Name: "C-1", Protocol: "vless", MihomoYAMLTemplate: "name: C-1\ntype: vless\n", Enabled: true, InboundIDs: []int64{ibsC[0].ID}})
	if err != nil {
		t.Fatalf("create node C-1: %v", err)
	}

	alice, _, _ := st.GetOrProvisionUser(ctx, "alice@example.com", false, "11111111-1111-4111-8111-111111111111", "tok-a")
	bob, _, _ := st.GetOrProvisionUser(ctx, "bob@example.com", false, "22222222-2222-4222-8222-222222222222", "tok-b")
	if _, err := st.SetUserNodes(ctx, alice.ID, []int64{nodeA1.ID, nodeA2.ID, nodeB1.ID, nodeC1.ID}, RevokeModeImmediate, 0, now, nil); err != nil {
		t.Fatalf("bind alice: %v", err)
	}
	if _, err := st.SetUserNodes(ctx, bob.ID, []int64{nodeC1.ID}, RevokeModeImmediate, 0, now, nil); err != nil {
		t.Fatalf("bind bob: %v", err)
	}

	// Bob only has unmetered server C -> GetUserAvailableTraffic must return nil.
	bobAvail, err := st.GetUserAvailableTraffic(ctx, bob.ID, now)
	if err != nil || bobAvail != nil {
		t.Fatalf("expected nil available traffic for unmetered-only bob, got %+v err=%v", bobAvail, err)
	}

	// Alice has A (275 GB usable, next reset Mar 15) deduplicated + B (400 GB usable, next reset Feb 20).
	aliceAvail, err := st.GetUserAvailableTraffic(ctx, alice.ID, now)
	if err != nil || aliceAvail == nil {
		t.Fatalf("alice available traffic failed: %+v err=%v", aliceAvail, err)
	}
	if aliceAvail.RemainingBytes != 675*GB || aliceAvail.TotalBytes != 1000*GB {
		t.Fatalf("expected remaining=675GB total=1000GB (A deduplicated once + B), got %+v", aliceAvail)
	}
	wantSoonestReset := time.Date(2026, 2, 20, 0, 0, 0, 0, time.UTC)
	if !aliceAvail.NextResetAt.Equal(wantSoonestReset) {
		t.Fatalf("expected soonest reset %s, got %s", wantSoonestReset, aliceAvail.NextResetAt)
	}

	// Over-exhaust A (used = 1200 GB on 1000 GB quota) -> A clamps to 0 and MUST NOT subtract from B's 400 GB!
	if _, err := st.CalibrateServerQuota(ctx, svA.ID, "used", 1200*GB, now); err != nil {
		t.Fatalf("over-exhaust A: %v", err)
	}
	aliceAvail, err = st.GetUserAvailableTraffic(ctx, alice.ID, now)
	if err != nil || aliceAvail == nil || aliceAvail.RemainingBytes != 400*GB {
		t.Fatalf("expected exhausted A clamped to 0 leaving B's 400GB intact, got %+v err=%v", aliceAvail, err)
	}
}

func TestGracePrunedOnInboundOrServerReenableAndDisabledUserNoop(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	svA, _ := st.CreateServer(ctx, "sv-a", "127.0.0.1:10085", true)
	svB, _ := st.CreateServer(ctx, "sv-b", "127.0.0.1:10086", true)
	ibsA, _ := st.SyncDiscoveredInbounds(ctx, svA.ID, []DiscoveredInboundInput{{Tag: "ib-a", Protocol: "vless"}})
	ibsB, _ := st.SyncDiscoveredInbounds(ctx, svB.ID, []DiscoveredInboundInput{{Tag: "ib-b", Protocol: "vless"}})
	_, _ = st.UpdateServerInbound(ctx, ibsA[0].ID, "", true, nil)
	_, _ = st.UpdateServerInbound(ctx, ibsB[0].ID, "", false, nil) // ib-b initially disabled

	// soloA uses only ib-a; splitAB uses ib-a + ib-b (inactive while ib-b is disabled).
	soloA, _ := st.CreateNode(ctx, Node{Name: "Solo-A", Protocol: "vless", MihomoYAMLTemplate: "name: Solo-A\ntype: vless\n", Enabled: true, InboundIDs: []int64{ibsA[0].ID}})
	splitAB, _ := st.CreateNode(ctx, Node{Name: "Split-AB", Protocol: "vless", MihomoYAMLTemplate: "name: Split-AB\ntype: vless\n", Enabled: true, InboundIDs: []int64{ibsA[0].ID, ibsB[0].ID}})

	alice, _, _ := st.GetOrProvisionUser(ctx, "alice@example.com", false, "11111111-1111-4111-8111-111111111111", "tok-a")
	bob, _, _ := st.GetOrProvisionUser(ctx, "bob@example.com", false, "22222222-2222-4222-8222-222222222222", "tok-b")
	_, _ = st.SetUserEnabled(ctx, bob.ID, false)

	// Bind Alice to both soloA and splitAB; delayed-unbind soloA schedules grace on ib-a because splitAB is currently inactive.
	if _, err := st.SetUserNodes(ctx, alice.ID, []int64{soloA.ID, splitAB.ID}, RevokeModeImmediate, 0, now, nil); err != nil {
		t.Fatalf("bind alice: %v", err)
	}
	res, err := st.SetUserNodes(ctx, alice.ID, []int64{splitAB.ID}, RevokeModeDelayed, time.Hour, now, nil)
	if err != nil || len(res.DelayedInboundIDs) != 1 || res.DelayedInboundIDs[0] != ibsA[0].ID {
		t.Fatalf("expected ib-a delayed while splitAB inactive, got %+v err=%v", res, err)
	}

	// 1. Re-enabling ib-b activates splitAB -> overlapping grace row for ib-a MUST be pruned immediately.
	if _, err := st.UpdateServerInbound(ctx, ibsB[0].ID, "", true, nil); err != nil {
		t.Fatalf("enable ib-b: %v", err)
	}
	if pending, err := st.ListPendingUserInboundGrace(ctx, alice.ID, now); err != nil || len(pending) != 0 {
		t.Fatalf("expected ib-a grace pruned after enabling ib-b, got %+v err=%v", pending, err)
	}

	// 2. Same check when server svB is disabled then re-enabled via UpdateServer.
	if _, err := st.UpdateServer(ctx, svB.ID, svB.Name, svB.GRPCAddr, false, nil); err != nil {
		t.Fatalf("disable svB: %v", err)
	}
	if _, err := st.SetUserNodes(ctx, alice.ID, []int64{soloA.ID, splitAB.ID}, RevokeModeImmediate, 0, now, nil); err != nil {
		t.Fatalf("rebind soloA+splitAB: %v", err)
	}
	res, err = st.SetUserNodes(ctx, alice.ID, []int64{splitAB.ID}, RevokeModeDelayed, time.Hour, now, nil)
	if err != nil || len(res.DelayedInboundIDs) != 1 {
		t.Fatalf("expected ib-a delayed while svB disabled, got %+v err=%v", res, err)
	}
	if _, err := st.UpdateServer(ctx, svB.ID, svB.Name, svB.GRPCAddr, true, nil); err != nil {
		t.Fatalf("re-enable svB: %v", err)
	}
	if pending, err := st.ListPendingUserInboundGrace(ctx, alice.ID, now); err != nil || len(pending) != 0 {
		t.Fatalf("expected ib-a grace pruned after re-enabling svB, got %+v err=%v", pending, err)
	}

	// 2.5. Disabling an inbound or server MUST purge pending grace rows so re-enabling later NEVER resurrects them.
	if _, err := st.SetUserNodes(ctx, alice.ID, []int64{soloA.ID}, RevokeModeImmediate, 0, now, nil); err != nil {
		t.Fatalf("bind soloA: %v", err)
	}
	if _, err := st.SetUserNodes(ctx, alice.ID, []int64{}, RevokeModeDelayed, time.Hour, now, nil); err != nil {
		t.Fatalf("delayed unbind soloA: %v", err)
	}
	if _, err := st.UpdateServerInbound(ctx, ibsA[0].ID, "", false, nil); err != nil {
		t.Fatalf("disable ib-a: %v", err)
	}
	if _, err := st.UpdateServerInbound(ctx, ibsA[0].ID, "", true, nil); err != nil {
		t.Fatalf("re-enable ib-a: %v", err)
	}
	if pending, err := st.ListPendingUserInboundGrace(ctx, alice.ID, now); err != nil || len(pending) != 0 {
		t.Fatalf("expected ib-a grace purged on disable (no resurrection on re-enable), got %+v err=%v", pending, err)
	}
	if _, err := st.SetUserNodes(ctx, alice.ID, []int64{soloA.ID}, RevokeModeImmediate, 0, now, nil); err != nil {
		t.Fatalf("rebind soloA for server disable test: %v", err)
	}
	if _, err := st.SetUserNodes(ctx, alice.ID, []int64{}, RevokeModeDelayed, time.Hour, now, nil); err != nil {
		t.Fatalf("delayed unbind soloA for server disable test: %v", err)
	}
	if _, err := st.UpdateServer(ctx, svA.ID, svA.Name, svA.GRPCAddr, false, nil); err != nil {
		t.Fatalf("disable svA: %v", err)
	}
	if _, err := st.UpdateServer(ctx, svA.ID, svA.Name, svA.GRPCAddr, true, nil); err != nil {
		t.Fatalf("re-enable svA: %v", err)
	}
	if pending, err := st.ListPendingUserInboundGrace(ctx, alice.ID, now); err != nil || len(pending) != 0 {
		t.Fatalf("expected svA grace purged on server disable (no resurrection on re-enable), got %+v err=%v", pending, err)
	}

	// 3. Disabled user Bob: SetUserNodes and UnbindUsersFromNode MUST NOT report active inbound additions/revocations.
	bobRes, err := st.SetUserNodes(ctx, bob.ID, []int64{soloA.ID}, RevokeModeImmediate, 0, now, nil)
	if err != nil || len(bobRes.AddedInboundIDs) != 0 || len(bobRes.RevokedInboundIDs) != 0 || len(bobRes.DelayedInboundIDs) != 0 {
		t.Fatalf("expected disabled user bind to report zero inbound changes, got %+v err=%v", bobRes, err)
	}
	batchRes, err := st.UnbindUsersFromNode(ctx, soloA.ID, []int64{bob.ID}, false, RevokeModeDelayed, time.Hour, now, nil)
	if err != nil || batchRes.RemovedBindings != 1 || batchRes.RevokedInboundCount != 0 || batchRes.DelayedInboundCount != 0 || batchRes.KeptSharedCount != 0 {
		t.Fatalf("expected disabled user batch unbind to report 0 inbound changes, got %+v err=%v", batchRes, err)
	}

	// 4. UpdateServer atomically rejects grpc_addr changes inside tx when co-admin protection is active.
	if _, err := st.UpdateServer(ctx, svA.ID, svA.Name, "127.0.0.1:19999", true, func(User) bool { return false }); !errors.Is(err, ErrProtectedTarget) {
		t.Fatalf("expected ErrProtectedTarget when co-admin mutates grpc_addr, got %v", err)
	}
}
