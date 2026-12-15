package xray

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"subman/internal/db"
)

type OnlineIP struct {
	IP         string `json:"ip"`
	ServerID   int64  `json:"server_id"`
	ServerName string `json:"server_name"`
	LastSeenAt int64  `json:"last_seen_unix"`
}

type OnlineUser struct {
	UserID      int64      `json:"user_id"`
	Email       string     `json:"email"`
	OnlineCount int        `json:"online_count"`
	IPs         []OnlineIP `json:"ips"`
}

type OnlineSnapshot struct {
	Timestamp        time.Time    `json:"timestamp"`
	OnlineUsersCount int          `json:"online_users_count"`
	OnlineIPsCount   int          `json:"online_ips_count"`
	Users            []OnlineUser `json:"users"`
	Errors           []string     `json:"errors,omitempty"`
}

type ServerSyncResult struct {
	ServerID   int64  `json:"server_id"`
	ServerName string `json:"server_name"`
	Added      int    `json:"added"`
	Removed    int    `json:"removed"`
	Updated    int    `json:"updated"`
	Error      string `json:"error,omitempty"`
}

type SyncReport struct {
	Timestamp time.Time          `json:"timestamp"`
	Results   []ServerSyncResult `json:"results"`
}

type Manager struct {
	store         *db.Store
	dial          func(addr string) (Client, error)
	syncInterval  time.Duration
	statsInterval time.Duration
	versions      *VersionTracker
	logger        *slog.Logger

	mu      sync.Mutex
	clients map[string]Client

	cbMu    sync.RWMutex
	onSync  func(SyncReport)
	onStats func()
}

func NewManager(store *db.Store, syncInterval, statsInterval time.Duration, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	return &Manager{
		store:         store,
		dial:          DialGRPC,
		syncInterval:  syncInterval,
		statsInterval: statsInterval,
		versions:      NewVersionTracker(""),
		logger:        logger,
		clients:       make(map[string]Client),
	}
}

func (m *Manager) SetXrayBinPath(binPath string) {
	m.versions = NewVersionTracker(binPath)
}

// SetEventCallbacks registers optional hooks invoked when periodic sync detects
// drift/health changes or when periodic stats collection persists new counters.
func (m *Manager) SetEventCallbacks(onSync func(SyncReport), onStats func()) {
	m.cbMu.Lock()
	m.onSync = onSync
	m.onStats = onStats
	m.cbMu.Unlock()
}

func (m *Manager) GetLatestXrayRelease(ctx context.Context) LatestReleaseInfo {
	return m.versions.GetLatestRelease(ctx)
}

// ListServerRuntimeInfo collects local xray-core version (for loopback servers) and gRPC GetSysStats.
func (m *Manager) ListServerRuntimeInfo(ctx context.Context, servers []db.Server) map[int64]ServerRuntimeInfo {
	out := make(map[int64]ServerRuntimeInfo, len(servers))

	for _, sv := range servers {
		info := ServerRuntimeInfo{ServerID: sv.ID}
		if IsLoopbackAddr(sv.GRPCAddr) {
			ver, note := m.versions.DetectLocalVersion(ctx)
			info.XrayVersion = ver
			info.VersionNote = note
		} else {
			info.VersionNote = "远程节点（Xray gRPC 未暴露版本号）"
		}

		if sv.Enabled {
			m.mu.Lock()
			client, err := m.getClientLocked(sv.GRPCAddr)
			m.mu.Unlock()
			if err == nil {
				if sys, err := client.GetSysStats(ctx); err == nil {
					info.UptimeSec = sys.UptimeSec
					info.AllocBytes = sys.AllocBytes
					info.NumGoroutine = sys.NumGoroutine
				}
			}
		}
		out[sv.ID] = info
	}
	return out
}

func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for addr, c := range m.clients {
		_ = c.Close()
		delete(m.clients, addr)
	}
}

func (m *Manager) CloseClient(grpcAddr string) {
	addr := strings.TrimSpace(grpcAddr)
	if addr == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.clients[addr]; ok {
		_ = c.Close()
		delete(m.clients, addr)
	}
}

func (m *Manager) getClientLocked(addr string) (Client, error) {
	if c, ok := m.clients[addr]; ok {
		return c, nil
	}
	c, err := m.dial(addr)
	if err != nil {
		return nil, err
	}
	m.clients[addr] = c
	return c, nil
}

func (m *Manager) Start(ctx context.Context) {
	// Initial startup replay & stats poll.
	report := m.SyncAll(ctx)
	lastErrByServer := make(map[int64]string, len(report.Results))
	for _, r := range report.Results {
		lastErrByServer[r.ServerID] = r.Error
		if r.Error != "" {
			m.logger.Warn("initial xray sync failed", "server", r.ServerName, "err", r.Error)
		} else {
			m.logger.Info("initial xray sync completed", "server", r.ServerName, "added", r.Added, "updated", r.Updated, "removed", r.Removed)
		}
	}

	go func() {
		syncTicker := time.NewTicker(m.syncInterval)
		statsTicker := time.NewTicker(m.statsInterval)
		defer syncTicker.Stop()
		defer statsTicker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-syncTicker.C:
				rep := m.SyncAll(ctx)
				changed := len(rep.Results) != len(lastErrByServer)
				nextErrs := make(map[int64]string, len(rep.Results))
				for _, r := range rep.Results {
					nextErrs[r.ServerID] = r.Error
					if prev, ok := lastErrByServer[r.ServerID]; !ok || prev != r.Error {
						changed = true
					}
					if r.Error != "" {
						m.logger.Warn("periodic xray sync error", "server", r.ServerName, "err", r.Error)
					} else if r.Added > 0 || r.Updated > 0 || r.Removed > 0 {
						changed = true
						m.logger.Info("xray reconciled drift", "server", r.ServerName, "added", r.Added, "updated", r.Updated, "removed", r.Removed)
					}
				}
				lastErrByServer = nextErrs
				if changed {
					m.cbMu.RLock()
					cb := m.onSync
					m.cbMu.RUnlock()
					if cb != nil {
						cb(rep)
					}
				}
			case <-statsTicker.C:
				if err := m.CollectStatsAll(ctx); err != nil {
					m.logger.Warn("periodic xray stats collection error", "err", err)
				} else {
					m.cbMu.RLock()
					cb := m.onStats
					m.cbMu.RUnlock()
					if cb != nil {
						cb()
					}
				}
			}
		}
	}()
}

// SyncAll idempotently reconciles all enabled Xray servers' inbounds against DB state.
// Only users with panel-managed emails (`u_<id>`) are added/updated/removed; static
// users defined manually in Xray config.json are never touched.
// Disabled servers are skipped completely (no gRPC calls).
// Disabled inbounds on enabled servers actively have all panel-managed `u_*` users removed.
func (m *Manager) SyncAll(ctx context.Context) SyncReport {
	m.mu.Lock()
	defer m.mu.Unlock()

	report := SyncReport{Timestamp: time.Now().UTC()}
	servers, err := m.store.ListServers(ctx)
	if err != nil {
		m.logger.Error("list servers for sync", "err", err)
		return report
	}
	usersByInbound, err := m.store.ListEnabledUsersByInbound(ctx)
	if err != nil {
		m.logger.Error("list bound users for sync", "err", err)
		return report
	}

	for _, sv := range servers {
		if !sv.Enabled {
			continue
		}
		res := m.syncServerLocked(ctx, sv, usersByInbound)
		report.Results = append(report.Results, res)
	}
	return report
}

// SyncServer discovers and reconciles a single enabled Xray server immediately.
// If the server is disabled, it performs no gRPC calls and returns an empty result.
func (m *Manager) SyncServer(ctx context.Context, serverID int64) ServerSyncResult {
	m.mu.Lock()
	defer m.mu.Unlock()

	sv, err := m.store.GetServer(ctx, serverID)
	if err != nil {
		return ServerSyncResult{ServerID: serverID, Error: err.Error()}
	}
	if !sv.Enabled {
		return ServerSyncResult{ServerID: sv.ID, ServerName: sv.Name}
	}
	usersByInbound, err := m.store.ListEnabledUsersByInbound(ctx)
	if err != nil {
		return ServerSyncResult{ServerID: sv.ID, ServerName: sv.Name, Error: err.Error()}
	}
	return m.syncServerLocked(ctx, sv, usersByInbound)
}

func effectiveFlow(ib db.ServerInbound) string {
	if ib.Protocol == "vless" {
		return strings.TrimSpace(ib.Flow)
	}
	return ""
}

func (m *Manager) discoverAndPersistInboundsLocked(ctx context.Context, sv db.Server, client Client) ([]db.ServerInbound, error) {
	allInbounds, err := client.ListInbounds(ctx)
	if err != nil {
		return nil, err
	}

	liveInputs := make([]db.DiscoveredInboundInput, 0, len(allInbounds))
	seenTag := make(map[string]struct{}, len(allInbounds))
	for _, ib := range allInbounds {
		if ib.Protocol != "vless" && ib.Protocol != "vmess" {
			continue
		}
		if _, dup := seenTag[ib.Tag]; dup {
			continue
		}
		seenTag[ib.Tag] = struct{}{}
		liveInputs = append(liveInputs, db.DiscoveredInboundInput{
			Tag:      ib.Tag,
			Protocol: ib.Protocol,
		})
	}

	persisted, err := m.store.SyncDiscoveredInbounds(ctx, sv.ID, sv.AutoBindNewUsers, liveInputs)
	if err != nil {
		return nil, err
	}

	live := make([]db.ServerInbound, 0, len(liveInputs))
	for _, ib := range persisted {
		if ib.PresentInXray {
			live = append(live, ib)
		}
	}
	return live, nil
}

// RefreshDiscoveredInbounds queries all enabled Xray servers via ListInbounds and persists
// discovered supported inbounds (vless/vmess) into server_inbounds.
// Disabled servers are untouched.
func (m *Manager) RefreshDiscoveredInbounds(ctx context.Context) []string {
	m.mu.Lock()
	defer m.mu.Unlock()

	servers, err := m.store.ListServers(ctx)
	if err != nil {
		return []string{err.Error()}
	}

	var errs []string
	for _, sv := range servers {
		if !sv.Enabled {
			continue
		}
		client, err := m.getClientLocked(sv.GRPCAddr)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", sv.Name, err))
			_ = m.store.UpdateServerHealth(ctx, sv.ID, false, err.Error())
			continue
		}
		if _, err := m.discoverAndPersistInboundsLocked(ctx, sv, client); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", sv.Name, err))
			_ = m.store.UpdateServerHealth(ctx, sv.ID, false, err.Error())
			continue
		}
		_ = m.store.UpdateServerHealth(ctx, sv.ID, true, "")
	}
	return errs
}

func (m *Manager) syncServerLocked(ctx context.Context, sv db.Server, usersByInbound map[int64]map[string]db.User) ServerSyncResult {
	res := ServerSyncResult{ServerID: sv.ID, ServerName: sv.Name}

	client, err := m.getClientLocked(sv.GRPCAddr)
	if err != nil {
		res.Error = err.Error()
		_ = m.store.UpdateServerHealth(ctx, sv.ID, false, res.Error)
		return res
	}

	inbounds, err := m.discoverAndPersistInboundsLocked(ctx, sv, client)
	if err != nil {
		res.Error = err.Error()
		_ = m.store.UpdateServerHealth(ctx, sv.ID, false, res.Error)
		return res
	}

	if len(inbounds) == 0 {
		_ = m.store.UpdateServerHealth(ctx, sv.ID, true, "")
		return res
	}

	var errs []string
	anyReachable := true

	for _, ib := range inbounds {
		currentUsers, err := client.GetInboundUsers(ctx, ib.InboundTag)
		if err != nil {
			errs = append(errs, fmt.Sprintf("inbound %s: %v", ib.InboundTag, err))
			continue
		}

		present := make(map[string]InboundUser, len(currentUsers))
		for _, cu := range currentUsers {
			if strings.HasPrefix(cu.Email, "u_") {
				present[cu.Email] = cu
			}
		}

		// Disabled inbounds actively purge all panel-managed `u_*` users while preserving static Xray users.
		var desired map[string]db.User
		if ib.Enabled {
			desired = usersByInbound[ib.ID]
		}

		// 1. Remove panel-managed users that are disabled, unbound, or on a disabled inbound.
		for email := range present {
			if _, ok := desired[email]; !ok {
				if err := client.RemoveUser(ctx, ib.InboundTag, email); err != nil {
					errs = append(errs, fmt.Sprintf("remove %s from %s: %v", email, ib.InboundTag, err))
				} else {
					res.Removed++
				}
			}
		}

		// 2. Add missing bound users or replace users whose UUID/flow drifted.
		wantFlow := effectiveFlow(ib)
		for email, want := range desired {
			cur, exists := present[email]
			if !exists {
				if err := client.AddUser(ctx, ib.InboundTag, email, ib.Protocol, want.XrayUUID, wantFlow); err != nil {
					errs = append(errs, fmt.Sprintf("add %s to %s: %v", email, ib.InboundTag, err))
				} else {
					res.Added++
				}
				continue
			}
			flowMismatch := ib.Protocol == "vless" && cur.Flow != wantFlow
			if cur.UUID != want.XrayUUID || flowMismatch {
				if err := client.RemoveUser(ctx, ib.InboundTag, email); err != nil {
					errs = append(errs, fmt.Sprintf("replace-remove %s on %s: %v", email, ib.InboundTag, err))
					continue
				}
				if err := client.AddUser(ctx, ib.InboundTag, email, ib.Protocol, want.XrayUUID, wantFlow); err != nil {
					errs = append(errs, fmt.Sprintf("replace-add %s on %s: %v", email, ib.InboundTag, err))
					continue
				}
				res.Updated++
			}
		}
	}

	res.Error = strings.Join(errs, "; ")
	_ = m.store.UpdateServerHealth(ctx, sv.ID, anyReachable, res.Error)
	return res
}

// SyncUser immediately pushes a single user's bound state (add/replace/remove) across all enabled Xray servers.
func (m *Manager) SyncUser(ctx context.Context, user db.User, removeFirst bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	servers, err := m.store.ListServers(ctx)
	if err != nil {
		return err
	}
	boundIDs, err := m.store.ListUserInboundIDs(ctx, user.ID)
	if err != nil {
		return err
	}
	boundSet := make(map[int64]bool, len(boundIDs))
	for _, id := range boundIDs {
		boundSet[id] = true
	}

	email := user.XrayEmail()
	var errs []string

	for _, sv := range servers {
		if !sv.Enabled {
			continue
		}
		client, err := m.getClientLocked(sv.GRPCAddr)
		if err != nil {
			errs = append(errs, fmt.Sprintf("dial %s: %v", sv.Name, err))
			_ = m.store.UpdateServerHealth(ctx, sv.ID, false, err.Error())
			continue
		}

		inbounds, err := m.discoverAndPersistInboundsLocked(ctx, sv, client)
		if err != nil {
			errs = append(errs, fmt.Sprintf("list inbounds %s: %v", sv.Name, err))
			_ = m.store.UpdateServerHealth(ctx, sv.ID, false, err.Error())
			continue
		}

		serverOK := true
		for _, ib := range inbounds {
			shouldHave := user.Enabled && ib.Enabled && boundSet[ib.ID]
			if !shouldHave || removeFirst {
				if err := client.RemoveUser(ctx, ib.InboundTag, email); err != nil {
					errs = append(errs, fmt.Sprintf("%s/%s remove: %v", sv.Name, ib.InboundTag, err))
					serverOK = false
				}
			}
			if shouldHave {
				if err := client.AddUser(ctx, ib.InboundTag, email, ib.Protocol, user.XrayUUID, effectiveFlow(ib)); err != nil {
					errs = append(errs, fmt.Sprintf("%s/%s add: %v", sv.Name, ib.InboundTag, err))
					serverOK = false
				}
			}
		}
		if serverOK {
			_ = m.store.UpdateServerHealth(ctx, sv.ID, true, "")
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

// CollectStatsAll atomically reads & resets Xray StatsService counters and accumulates them into SQLite.
func (m *Manager) CollectStatsAll(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	servers, err := m.store.ListServers(ctx)
	if err != nil {
		return err
	}
	hourBucket := db.CurrentHourUTC()
	var errs []string

	for _, sv := range servers {
		if !sv.Enabled {
			continue
		}
		client, err := m.getClientLocked(sv.GRPCAddr)
		if err != nil {
			errs = append(errs, fmt.Sprintf("dial %s: %v", sv.Name, err))
			continue
		}
		stats, err := client.QueryStats(ctx, "", true)
		if err != nil {
			errs = append(errs, fmt.Sprintf("query stats %s: %v", sv.Name, err))
			_ = m.store.UpdateServerHealth(ctx, sv.ID, false, err.Error())
			continue
		}
		_ = m.store.UpdateServerHealth(ctx, sv.ID, true, "")

		userDeltas := make(map[int64][2]int64)
		inboundDeltas := make(map[string][2]int64)

		for _, st := range stats {
			if st.Value <= 0 {
				continue
			}
			parts := strings.Split(st.Name, ">>>")
			if len(parts) != 4 || parts[2] != "traffic" {
				continue
			}
			kind, ident, dir := parts[0], parts[1], parts[3]
			dirIdx := -1
			if dir == "uplink" {
				dirIdx = 0
			} else if dir == "downlink" {
				dirIdx = 1
			} else {
				continue
			}

			switch kind {
			case "user":
				if !strings.HasPrefix(ident, "u_") {
					continue
				}
				uid, err := strconv.ParseInt(strings.TrimPrefix(ident, "u_"), 10, 64)
				if err != nil || uid <= 0 {
					continue
				}
				pair := userDeltas[uid]
				pair[dirIdx] += st.Value
				userDeltas[uid] = pair
			case "inbound":
				pair := inboundDeltas[ident]
				pair[dirIdx] += st.Value
				inboundDeltas[ident] = pair
			}
		}

		if err := m.store.AddTrafficDeltas(ctx, sv.ID, hourBucket, userDeltas, inboundDeltas); err != nil {
			errs = append(errs, fmt.Sprintf("persist stats %s: %v", sv.Name, err))
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

func extractOnlineUserEmail(entry string) string {
	if strings.Contains(entry, ">>>") {
		_, rest, _ := strings.Cut(entry, ">>>")
		email, _, _ := strings.Cut(rest, ">>>")
		return email
	}
	return entry
}

// GetOnlineSnapshot queries Xray StatsService across all enabled servers and returns currently
// active panel users and IPs. It prefers the single-RPC GetUsersStats (Xray-core >= 2026-04),
// then falls back to GetAllOnlineUsers pre-filtering + GetStatsOnlineIpList / GetStatsOnline
// on older Xray-core versions.
func (m *Manager) GetOnlineSnapshot(ctx context.Context) OnlineSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()

	snap := OnlineSnapshot{
		Timestamp: time.Now().UTC(),
		Users:     []OnlineUser{},
	}

	servers, err := m.store.ListServers(ctx)
	if err != nil {
		snap.Errors = append(snap.Errors, err.Error())
		return snap
	}
	users, err := m.store.ListUsers(ctx, true)
	if err != nil {
		snap.Errors = append(snap.Errors, err.Error())
		return snap
	}
	if len(users) == 0 {
		return snap
	}

	userByXrayEmail := make(map[string]db.User, len(users))
	for _, u := range users {
		userByXrayEmail[u.XrayEmail()] = u
	}

	byUser := make(map[int64]*OnlineUser, len(users))

	for _, sv := range servers {
		if !sv.Enabled {
			continue
		}
		client, err := m.getClientLocked(sv.GRPCAddr)
		if err != nil {
			snap.Errors = append(snap.Errors, fmt.Sprintf("%s: %v", sv.Name, err))
			continue
		}

		// Fast path: 1 RPC per server via GetUsersStats (include_traffic=false, reset=false).
		statsUsers, err := client.GetUsersStats(ctx, false, false)
		if err == nil {
			for _, us := range statsUsers {
				u, ok := userByXrayEmail[us.Email]
				if !ok || len(us.IPs) == 0 {
					continue
				}
				var entry *OnlineUser
				for _, ip := range us.IPs {
					if ip.IP == "" {
						continue
					}
					if entry == nil {
						entry = byUser[u.ID]
						if entry == nil {
							entry = &OnlineUser{UserID: u.ID, Email: u.Email}
							byUser[u.ID] = entry
						}
					}
					entry.IPs = append(entry.IPs, OnlineIP{
						IP:         ip.IP,
						ServerID:   sv.ID,
						ServerName: sv.Name,
						LastSeenAt: ip.LastSeen,
					})
					entry.OnlineCount++
				}
			}
			continue
		}
		if !isUnimplementedErr(err) {
			snap.Errors = append(snap.Errors, fmt.Sprintf("%s: %v", sv.Name, err))
			continue
		}

		// Fallback for older Xray-core versions without GetUsersStats:
		// try GetAllOnlineUsers first (Xray-core >= 2025-12) to skip offline users before per-user IP queries.
		targetUsers := users
		onlineEntries, err := client.GetAllOnlineUsers(ctx)
		if err == nil {
			filtered := make([]db.User, 0, len(onlineEntries))
			seen := make(map[int64]struct{}, len(onlineEntries))
			for _, raw := range onlineEntries {
				email := extractOnlineUserEmail(raw)
				u, ok := userByXrayEmail[email]
				if !ok {
					continue
				}
				if _, dup := seen[u.ID]; dup {
					continue
				}
				seen[u.ID] = struct{}{}
				filtered = append(filtered, u)
			}
			if len(filtered) == 0 {
				continue
			}
			targetUsers = filtered
		} else if !isUnimplementedErr(err) {
			snap.Errors = append(snap.Errors, fmt.Sprintf("%s: %v", sv.Name, err))
			continue
		}

		ipListUnsupported := false
		for _, u := range targetUsers {
			statName := fmt.Sprintf("user>>>%s>>>online", u.XrayEmail())

			if !ipListUnsupported {
				ipMap, err := client.GetStatsOnlineIPList(ctx, statName)
				if err == nil {
					if len(ipMap) > 0 {
						entry := byUser[u.ID]
						if entry == nil {
							entry = &OnlineUser{UserID: u.ID, Email: u.Email}
							byUser[u.ID] = entry
						}
						for ip, ts := range ipMap {
							entry.IPs = append(entry.IPs, OnlineIP{
								IP:         ip,
								ServerID:   sv.ID,
								ServerName: sv.Name,
								LastSeenAt: ts,
							})
						}
						entry.OnlineCount += len(ipMap)
					}
					continue
				}
				if isUnimplementedErr(err) {
					ipListUnsupported = true
				} else {
					// Fail fast for this server if gRPC transport is down.
					snap.Errors = append(snap.Errors, fmt.Sprintf("%s: %v", sv.Name, err))
					break
				}
			}

			// Final fallback for legacy Xray-core versions without GetStatsOnlineIpList.
			cnt, err := client.GetStatsOnline(ctx, statName)
			if err != nil {
				snap.Errors = append(snap.Errors, fmt.Sprintf("%s: %v", sv.Name, err))
				break
			}
			if cnt > 0 {
				entry := byUser[u.ID]
				if entry == nil {
					entry = &OnlineUser{UserID: u.ID, Email: u.Email}
					byUser[u.ID] = entry
				}
				entry.OnlineCount += int(cnt)
			}
		}
	}

	for _, entry := range byUser {
		if entry.IPs == nil {
			entry.IPs = []OnlineIP{}
		}
		sort.Slice(entry.IPs, func(i, j int) bool {
			if entry.IPs[i].LastSeenAt != entry.IPs[j].LastSeenAt {
				return entry.IPs[i].LastSeenAt > entry.IPs[j].LastSeenAt
			}
			return entry.IPs[i].IP < entry.IPs[j].IP
		})
		snap.Users = append(snap.Users, *entry)
		snap.OnlineIPsCount += entry.OnlineCount
	}

	sort.Slice(snap.Users, func(i, j int) bool {
		if snap.Users[i].OnlineCount != snap.Users[j].OnlineCount {
			return snap.Users[i].OnlineCount > snap.Users[j].OnlineCount
		}
		return snap.Users[i].UserID < snap.Users[j].UserID
	})
	snap.OnlineUsersCount = len(snap.Users)
	return snap
}
