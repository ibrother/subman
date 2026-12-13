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
	logger        *slog.Logger

	mu      sync.Mutex
	clients map[string]Client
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
		logger:        logger,
		clients:       make(map[string]Client),
	}
}

func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for addr, c := range m.clients {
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
	for _, r := range report.Results {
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
				for _, r := range rep.Results {
					if r.Error != "" {
						m.logger.Warn("periodic xray sync error", "server", r.ServerName, "err", r.Error)
					} else if r.Added > 0 || r.Updated > 0 || r.Removed > 0 {
						m.logger.Info("xray reconciled drift", "server", r.ServerName, "added", r.Added, "updated", r.Updated, "removed", r.Removed)
					}
				}
			case <-statsTicker.C:
				if err := m.CollectStatsAll(ctx); err != nil {
					m.logger.Warn("periodic xray stats collection error", "err", err)
				}
			}
		}
	}()
}

// SyncAll idempotently reconciles all enabled Xray servers' inbounds against DB state.
// Only users with panel-managed emails (`u_<id>`) are added/updated/removed; static
// users defined manually in Xray config.json are never touched.
func (m *Manager) SyncAll(ctx context.Context) SyncReport {
	m.mu.Lock()
	defer m.mu.Unlock()

	report := SyncReport{Timestamp: time.Now().UTC()}
	servers, err := m.store.ListServers(ctx)
	if err != nil {
		m.logger.Error("list servers for sync", "err", err)
		return report
	}
	enabledUsers, err := m.store.ListUsers(ctx, true)
	if err != nil {
		m.logger.Error("list users for sync", "err", err)
		return report
	}

	desiredByEmail := make(map[string]db.User, len(enabledUsers))
	for _, u := range enabledUsers {
		desiredByEmail[u.XrayEmail()] = u
	}

	for _, sv := range servers {
		if !sv.Enabled {
			continue
		}
		res := m.syncServerLocked(ctx, sv, desiredByEmail)
		report.Results = append(report.Results, res)
	}
	return report
}

type inboundSpec struct {
	Tag      string
	Protocol string
	Flow     string
}

func (m *Manager) syncServerLocked(ctx context.Context, sv db.Server, desiredByEmail map[string]db.User) ServerSyncResult {
	res := ServerSyncResult{ServerID: sv.ID, ServerName: sv.Name}

	nodes, err := m.store.ListEnabledNodesByServer(ctx, sv.ID)
	if err != nil {
		res.Error = err.Error()
		_ = m.store.UpdateServerHealth(ctx, sv.ID, false, res.Error)
		return res
	}

	// Deduplicate inbounds on this server (multiple client node templates may share one inbound_tag).
	inbounds := make([]inboundSpec, 0, len(nodes))
	seenTag := make(map[string]struct{}, len(nodes))
	for _, n := range nodes {
		if _, ok := seenTag[n.InboundTag]; ok {
			continue
		}
		seenTag[n.InboundTag] = struct{}{}
		inbounds = append(inbounds, inboundSpec{
			Tag:      n.InboundTag,
			Protocol: n.Protocol,
			Flow:     n.Flow,
		})
	}

	client, err := m.getClientLocked(sv.GRPCAddr)
	if err != nil {
		res.Error = err.Error()
		_ = m.store.UpdateServerHealth(ctx, sv.ID, false, res.Error)
		return res
	}

	// Even when no nodes exist yet, ping StatsService to verify gRPC reachability.
	if len(inbounds) == 0 {
		if _, err := client.QueryStats(ctx, "__healthcheck__", false); err != nil {
			res.Error = err.Error()
			_ = m.store.UpdateServerHealth(ctx, sv.ID, false, res.Error)
			return res
		}
		_ = m.store.UpdateServerHealth(ctx, sv.ID, true, "")
		return res
	}

	var errs []string
	anyReachable := false

	for _, ib := range inbounds {
		currentUsers, err := client.GetInboundUsers(ctx, ib.Tag)
		if err != nil {
			errs = append(errs, fmt.Sprintf("inbound %s: %v", ib.Tag, err))
			continue
		}
		anyReachable = true

		present := make(map[string]InboundUser, len(currentUsers))
		for _, cu := range currentUsers {
			if strings.HasPrefix(cu.Email, "u_") {
				present[cu.Email] = cu
			}
		}

		// 1. Remove panel-managed users that are disabled or deleted.
		for email := range present {
			if _, ok := desiredByEmail[email]; !ok {
				if err := client.RemoveUser(ctx, ib.Tag, email); err != nil {
					errs = append(errs, fmt.Sprintf("remove %s from %s: %v", email, ib.Tag, err))
				} else {
					res.Removed++
				}
			}
		}

		// 2. Add missing users or replace users whose UUID/flow drifted.
		for email, want := range desiredByEmail {
			cur, exists := present[email]
			if !exists {
				if err := client.AddUser(ctx, ib.Tag, email, ib.Protocol, want.XrayUUID, ib.Flow); err != nil {
					errs = append(errs, fmt.Sprintf("add %s to %s: %v", email, ib.Tag, err))
				} else {
					res.Added++
				}
				continue
			}
			flowMismatch := ib.Protocol == "vless" && cur.Flow != ib.Flow
			if cur.UUID != want.XrayUUID || flowMismatch {
				if err := client.RemoveUser(ctx, ib.Tag, email); err != nil {
					errs = append(errs, fmt.Sprintf("replace-remove %s on %s: %v", email, ib.Tag, err))
					continue
				}
				if err := client.AddUser(ctx, ib.Tag, email, ib.Protocol, want.XrayUUID, ib.Flow); err != nil {
					errs = append(errs, fmt.Sprintf("replace-add %s on %s: %v", email, ib.Tag, err))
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

// SyncUser immediately pushes a single user's state (add/replace/remove) to all enabled Xray inbounds.
func (m *Manager) SyncUser(ctx context.Context, user db.User, removeFirst bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	servers, err := m.store.ListServers(ctx)
	if err != nil {
		return err
	}
	email := user.XrayEmail()
	var errs []string

	for _, sv := range servers {
		if !sv.Enabled {
			continue
		}
		nodes, err := m.store.ListEnabledNodesByServer(ctx, sv.ID)
		if err != nil {
			errs = append(errs, fmt.Sprintf("server %s: %v", sv.Name, err))
			continue
		}
		if len(nodes) == 0 {
			continue
		}

		client, err := m.getClientLocked(sv.GRPCAddr)
		if err != nil {
			errs = append(errs, fmt.Sprintf("dial %s: %v", sv.Name, err))
			_ = m.store.UpdateServerHealth(ctx, sv.ID, false, err.Error())
			continue
		}

		seenTag := make(map[string]struct{}, len(nodes))
		serverOK := true
		for _, n := range nodes {
			if _, dup := seenTag[n.InboundTag]; dup {
				continue
			}
			seenTag[n.InboundTag] = struct{}{}

			if !user.Enabled || removeFirst {
				if err := client.RemoveUser(ctx, n.InboundTag, email); err != nil {
					errs = append(errs, fmt.Sprintf("%s/%s remove: %v", sv.Name, n.InboundTag, err))
					serverOK = false
				}
			}
			if user.Enabled {
				if err := client.AddUser(ctx, n.InboundTag, email, n.Protocol, user.XrayUUID, n.Flow); err != nil {
					errs = append(errs, fmt.Sprintf("%s/%s add: %v", sv.Name, n.InboundTag, err))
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
	today := db.TodayDateUTC()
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

		if err := m.store.AddTrafficDeltas(ctx, sv.ID, today, userDeltas, inboundDeltas); err != nil {
			errs = append(errs, fmt.Sprintf("persist stats %s: %v", sv.Name, err))
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

// GetOnlineSnapshot queries Xray StatsService (GetStatsOnlineIpList, with fallback to GetStatsOnline)
// across all enabled servers for all enabled users and returns currently active users and IPs.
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

		ipListUnsupported := false
		for _, u := range users {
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

			// Fallback for older Xray-core versions without GetStatsOnlineIpList.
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
