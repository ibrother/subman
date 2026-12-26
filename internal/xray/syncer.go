package xray

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"subman/internal/agentrpc"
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
	Timestamp        time.Time          `json:"timestamp"`
	Results          []ServerSyncResult `json:"results"`
	PrunedGraceCount int                `json:"pruned_grace_count,omitempty"`
}

const (
	dbHeartbeatInterval = 5 * time.Minute
	runtimeCacheTTL     = 15 * time.Second
	runtimeErrCacheTTL  = 3 * time.Second
)

type serverHealthCache struct {
	seen        bool
	lastErr     string
	persistedAt time.Time
}

type serverInboundCache struct {
	sig         string
	persistedAt time.Time
}

type serverRuntimeCache struct {
	info      ServerRuntimeInfo
	expiresAt time.Time
}

type StatsDeltaSummary struct {
	UserIDs   []int64
	ServerIDs []int64
	AnyDelta  bool
}

type Manager struct {
	store         *db.Store
	dial          func(addr string) (Client, error)
	agents        *AgentHub
	syncInterval  time.Duration
	statsInterval time.Duration
	versions      *VersionTracker
	logger        *slog.Logger

	mu      sync.Mutex
	clients map[string]Client

	stateMu      sync.Mutex
	healthState  map[int64]serverHealthCache
	inboundState map[int64]serverInboundCache
	runtimeState map[int64]serverRuntimeCache

	syncMuMap     sync.Mutex
	serverSyncMus map[int64]*sync.Mutex

	cbMu    sync.RWMutex
	onSync  func(SyncReport)
	onStats func(StatsDeltaSummary)

	lifeCtx    context.Context
	lifeCancel context.CancelFunc

	asyncSyncMu      sync.Mutex
	asyncSyncClosed  bool
	asyncSyncRunning map[int64]bool
	asyncSyncPending map[int64]bool

	bgMu     sync.Mutex
	bgCancel context.CancelFunc
	bgWG     sync.WaitGroup
}

func NewManager(store *db.Store, syncInterval, statsInterval time.Duration, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	m := &Manager{
		store:            store,
		dial:             DialGRPC,
		agents:           NewAgentHub(logger),
		syncInterval:     syncInterval,
		statsInterval:    statsInterval,
		versions:         NewVersionTracker(""),
		logger:           logger,
		clients:          make(map[string]Client),
		healthState:      make(map[int64]serverHealthCache),
		inboundState:     make(map[int64]serverInboundCache),
		runtimeState:     make(map[int64]serverRuntimeCache),
		serverSyncMus:    make(map[int64]*sync.Mutex),
		lifeCtx:          lifeCtx,
		lifeCancel:       lifeCancel,
		asyncSyncRunning: make(map[int64]bool),
		asyncSyncPending: make(map[int64]bool),
	}
	m.agents.SetCallbacks(m.handleAgentEvent, m.handleAgentConnState)
	return m
}

// AgentHub returns the live remote-agent WebSocket session registry.
func (m *Manager) AgentHub() *AgentHub {
	return m.agents
}

// PopulateAgentStatuses enriches agent-mode servers with live online status and RTT from AgentHub.
func (m *Manager) PopulateAgentStatuses(servers []db.Server) {
	for i := range servers {
		if servers[i].Mode != db.ServerModeAgent {
			continue
		}
		st := m.agents.Status(servers[i].ID)
		servers[i].AgentOnline = st.Online
		servers[i].AgentRTTMs = st.RTTMs
		if st.AgentVersion != "" {
			servers[i].AgentVersion = st.AgentVersion
		}
	}
}

func (m *Manager) handleAgentEvent(serverID int64, method string, _ jsontext.Value) {
	if method != agentrpc.EventXrayRestarted {
		return
	}
	m.logger.Info("remote agent reported xray restart, triggering immediate replay", "server_id", serverID)
	m.stateMu.Lock()
	delete(m.runtimeState, serverID)
	m.stateMu.Unlock()
	m.triggerAsyncServerSync(serverID)
}

func (m *Manager) handleAgentConnState(serverID int64, online bool) {
	m.stateMu.Lock()
	delete(m.runtimeState, serverID)
	m.stateMu.Unlock()
	if online {
		m.triggerAsyncServerSync(serverID)
	} else {
		m.cbMu.RLock()
		onSync := m.onSync
		m.cbMu.RUnlock()
		if onSync != nil {
			onSync(SyncReport{Timestamp: time.Now().UTC()})
		}
	}
}

func (m *Manager) triggerAsyncServerSync(serverID int64) {
	m.asyncSyncMu.Lock()
	if m.asyncSyncClosed {
		m.asyncSyncMu.Unlock()
		return
	}
	if m.asyncSyncRunning[serverID] {
		// Coalesce bursty restart events into at most 1 pending follow-up run per server.
		m.asyncSyncPending[serverID] = true
		m.asyncSyncMu.Unlock()
		return
	}
	m.asyncSyncRunning[serverID] = true
	m.bgWG.Go(func() {
		defer func() {
			m.asyncSyncMu.Lock()
			delete(m.asyncSyncRunning, serverID)
			delete(m.asyncSyncPending, serverID)
			m.asyncSyncMu.Unlock()
		}()
		for {
			if m.lifeCtx.Err() != nil {
				return
			}
			ctx, cancel := context.WithTimeout(m.lifeCtx, 20*time.Second)
			res := m.SyncServer(ctx, serverID)
			cancel()
			if m.lifeCtx.Err() != nil {
				return
			}
			m.cbMu.RLock()
			onSync := m.onSync
			m.cbMu.RUnlock()
			if onSync != nil {
				onSync(SyncReport{Timestamp: time.Now().UTC(), Results: []ServerSyncResult{res}})
			}
			m.asyncSyncMu.Lock()
			again := !m.asyncSyncClosed && m.asyncSyncPending[serverID]
			delete(m.asyncSyncPending, serverID)
			if !again {
				m.asyncSyncMu.Unlock()
				return
			}
			m.asyncSyncMu.Unlock()
		}
	})
	m.asyncSyncMu.Unlock()
}

func (m *Manager) SetXrayBinPath(binPath string) {
	m.versions = NewVersionTracker(binPath)
}

// SetEventCallbacks registers optional hooks invoked when periodic sync detects
// drift/health changes or when periodic stats collection persists new traffic deltas.
func (m *Manager) SetEventCallbacks(onSync func(SyncReport), onStats func(StatsDeltaSummary)) {
	m.cbMu.Lock()
	m.onSync = onSync
	m.onStats = onStats
	m.cbMu.Unlock()
}

func (m *Manager) GetLatestXrayReleaseAsync() LatestReleaseInfo {
	return m.versions.GetLatestReleaseAsync()
}

// ListServerRuntimeInfo collects local xray-core version (for loopback servers) and gRPC GetSysStats
// concurrently across all configured servers. When forceRefresh is false, recent cached results
// (< 15s) are reused so SSE-triggered overview reloads avoid redundant gRPC calls.
func (m *Manager) ListServerRuntimeInfo(ctx context.Context, servers []db.Server, forceRefresh bool) map[int64]ServerRuntimeInfo {
	out := make(map[int64]ServerRuntimeInfo, len(servers))
	results := make([]ServerRuntimeInfo, len(servers))

	var wg sync.WaitGroup
	for i, sv := range servers {
		if !forceRefresh {
			m.stateMu.Lock()
			cached, ok := m.runtimeState[sv.ID]
			m.stateMu.Unlock()
			if ok && time.Now().Before(cached.expiresAt) {
				results[i] = cached.info
				continue
			}
		}

		wg.Go(func() {
			info := ServerRuntimeInfo{ServerID: sv.ID}
			ttl := runtimeCacheTTL
			if sv.Mode == db.ServerModeAgent {
				if !sv.Enabled {
					info.VersionNote = "节点已停用"
				} else if rt, err := m.agents.GetRuntime(ctx, sv.ID); err == nil {
					info.XrayVersion = rt.XrayVersion
					info.VersionNote = rt.VersionNote
					info.UptimeSec = rt.UptimeSec
					info.AllocBytes = rt.AllocBytes
					info.NumGoroutine = rt.NumGoroutine
				} else {
					ttl = runtimeErrCacheTTL
					if errors.Is(err, ErrAgentOffline) {
						info.VersionNote = "远程 Agent 未在线"
					} else {
						info.VersionNote = "获取远程 Agent 运行状态失败"
					}
				}
			} else {
				if IsLoopbackAddr(sv.GRPCAddr) {
					ver, note := m.versions.DetectLocalVersion(ctx)
					info.XrayVersion = ver
					info.VersionNote = note
				} else {
					info.VersionNote = "远程节点（Xray gRPC 未暴露版本号）"
				}

				if sv.Enabled {
					ttl = runtimeErrCacheTTL
					if client, err := m.getClient(sv.GRPCAddr); err == nil {
						if sys, err := client.GetSysStats(ctx); err == nil {
							info.UptimeSec = sys.UptimeSec
							info.AllocBytes = sys.AllocBytes
							info.NumGoroutine = sys.NumGoroutine
							ttl = runtimeCacheTTL
						}
					}
				}
			}
			if ctx.Err() == nil {
				m.stateMu.Lock()
				m.runtimeState[sv.ID] = serverRuntimeCache{info: info, expiresAt: time.Now().Add(ttl)}
				m.stateMu.Unlock()
			}
			results[i] = info
		})
	}
	wg.Wait()

	for _, info := range results {
		out[info.ServerID] = info
	}
	return out
}

func (m *Manager) Close() {
	// 1. Prevent new async sync triggers and stop all remote agent sessions first
	// so no arriving events can spawn work while shutting down.
	m.asyncSyncMu.Lock()
	m.asyncSyncClosed = true
	m.asyncSyncMu.Unlock()
	m.agents.CloseAll()

	// 2. Cancel manager lifecycle & periodic sync contexts and wait for all workers.
	m.lifeCancel()
	m.bgMu.Lock()
	cancel := m.bgCancel
	m.bgCancel = nil
	m.bgMu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.bgWG.Wait()

	m.mu.Lock()
	defer m.mu.Unlock()
	for addr, c := range m.clients {
		_ = c.Close()
		delete(m.clients, addr)
	}
}

func (m *Manager) serverSyncMu(serverID int64) *sync.Mutex {
	m.syncMuMap.Lock()
	defer m.syncMuMap.Unlock()
	if m.serverSyncMus == nil {
		m.serverSyncMus = make(map[int64]*sync.Mutex)
	}
	mu := m.serverSyncMus[serverID]
	if mu == nil {
		mu = &sync.Mutex{}
		m.serverSyncMus[serverID] = mu
	}
	return mu
}

// ForgetServer closes the gRPC client (or active remote agent session) and evicts
// all in-memory health/inbound/runtime caches associated with serverID.
func (m *Manager) ForgetServer(serverID int64, grpcAddr string) {
	m.closeClient(grpcAddr)
	m.agents.Disconnect(serverID, "server updated or disabled")
	m.stateMu.Lock()
	delete(m.healthState, serverID)
	delete(m.inboundState, serverID)
	delete(m.runtimeState, serverID)
	m.stateMu.Unlock()
}

func (m *Manager) closeClient(grpcAddr string) {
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

func (m *Manager) getClient(addr string) (Client, error) {
	addr = strings.TrimSpace(addr)
	m.mu.Lock()
	defer m.mu.Unlock()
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

// ResetConnections wakes up all cached gRPC clients that may be sleeping in
// TRANSIENT_FAILURE backoff and invalidates cached runtime/version snapshots so
// explicit recovery triggers (/internal/resync, manual admin sync) reconnect
// and surface fresh server status/version immediately.
func (m *Manager) ResetConnections(ctx context.Context) {
	m.mu.Lock()
	clients := make([]Client, 0, len(m.clients))
	for _, c := range m.clients {
		clients = append(clients, c)
	}
	m.mu.Unlock()

	m.stateMu.Lock()
	clear(m.runtimeState)
	m.stateMu.Unlock()
	if m.versions != nil {
		m.versions.InvalidateLocalVersion()
	}

	var wg sync.WaitGroup
	for _, c := range clients {
		wg.Go(func() {
			c.ResetConnectBackoff(ctx)
		})
	}
	wg.Wait()
}

func (m *Manager) Start(ctx context.Context) {
	// Warm up latest Xray release cache asynchronously on startup.
	_ = m.versions.GetLatestReleaseAsync()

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

	bgCtx, cancel := context.WithCancel(ctx)
	m.bgMu.Lock()
	if m.bgCancel != nil {
		m.bgCancel()
	}
	m.bgCancel = cancel
	m.bgMu.Unlock()

	m.bgWG.Go(func() {
		syncTicker := time.NewTicker(m.syncInterval)
		statsTicker := time.NewTicker(m.statsInterval)
		defer syncTicker.Stop()
		defer statsTicker.Stop()

		for {
			select {
			case <-bgCtx.Done():
				return
			case <-syncTicker.C:
				rep := m.SyncAll(bgCtx)
				changed := rep.PrunedGraceCount > 0 || len(rep.Results) != len(lastErrByServer)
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
				delta, err := m.collectStatsAll(bgCtx)
				if err != nil {
					m.logger.Warn("periodic xray stats collection error", "err", err)
				}
				if delta.AnyDelta {
					m.cbMu.RLock()
					cb := m.onStats
					m.cbMu.RUnlock()
					if cb != nil {
						cb(delta)
					}
				}
			}
		}
	})
}

// SyncAll idempotently reconciles all enabled Xray servers' inbounds against DB state concurrently.
// Only users with panel-managed emails (`u_<id>`) are added/updated/removed; static
// users defined manually in Xray config.json are never touched.
// Disabled servers are skipped completely (no gRPC calls).
// Disabled inbounds on enabled servers actively have all panel-managed `u_*` users removed.
func (m *Manager) SyncAll(ctx context.Context) SyncReport {
	now := time.Now().UTC()
	report := SyncReport{Timestamp: now}
	if pruned, err := m.store.PruneExpiredUserInboundGrace(ctx, now); err != nil {
		m.logger.Warn("prune expired user inbound grace failed", "err", err)
	} else if pruned > 0 {
		report.PrunedGraceCount = pruned
		m.logger.Info("pruned expired delayed-revocation grace entries", "count", pruned)
	}

	servers, err := m.store.ListServers(ctx)
	if err != nil {
		m.logger.Error("list servers for sync", "err", err)
		return report
	}

	var enabled []db.Server
	for _, sv := range servers {
		if sv.Enabled {
			enabled = append(enabled, sv)
		}
	}
	if len(enabled) == 0 {
		return report
	}

	results := make([]ServerSyncResult, len(enabled))
	var wg sync.WaitGroup
	for i, sv := range enabled {
		wg.Go(func() {
			results[i] = m.syncServer(ctx, sv)
		})
	}
	wg.Wait()
	report.Results = results
	return report
}

// SyncServer discovers and reconciles a single enabled Xray server immediately.
// If the server is disabled, it performs no gRPC calls and returns an empty result.
func (m *Manager) SyncServer(ctx context.Context, serverID int64) ServerSyncResult {
	sv, err := m.store.GetServer(ctx, serverID)
	if err != nil {
		m.logger.Error("get server for sync failed", "server_id", serverID, "err", err)
		return ServerSyncResult{ServerID: serverID, Error: "读取服务器配置失败"}
	}
	if !sv.Enabled {
		return ServerSyncResult{ServerID: sv.ID, ServerName: sv.Name}
	}
	return m.syncServer(ctx, sv)
}

func effectiveFlow(ib db.ServerInbound) string {
	if ib.Protocol == "vless" {
		return strings.TrimSpace(ib.Flow)
	}
	return ""
}

func (m *Manager) recordServerHealth(ctx context.Context, serverID int64, seen bool, lastErr string, force bool) {
	now := time.Now()
	m.stateMu.Lock()
	prev, ok := m.healthState[serverID]
	changed := !ok || prev.seen != seen || prev.lastErr != lastErr || now.Sub(prev.persistedAt) >= dbHeartbeatInterval
	if seen && lastErr == "" && ok && prev.lastErr != "" {
		delete(m.runtimeState, serverID)
	}
	if !force && !changed {
		m.stateMu.Unlock()
		return
	}
	m.healthState[serverID] = serverHealthCache{seen: seen, lastErr: lastErr, persistedAt: now}
	m.stateMu.Unlock()

	_ = m.store.UpdateServerHealth(ctx, serverID, seen, lastErr)
}

func inboundSignature(inputs []db.DiscoveredInboundInput) string {
	if len(inputs) == 0 {
		return ""
	}
	parts := make([]string, len(inputs))
	for i, item := range inputs {
		parts[i] = item.Tag + "=" + item.Protocol
	}
	slices.Sort(parts)
	return strings.Join(parts, ";")
}

func (m *Manager) discoverAndPersistInbounds(ctx context.Context, sv db.Server, client Client, forcePersist bool) ([]db.ServerInbound, error) {
	allInbounds, err := client.ListInbounds(ctx)
	if err != nil {
		return nil, err
	}
	return m.persistDiscoveredInbounds(ctx, sv, allInbounds, forcePersist)
}

func (m *Manager) persistDiscoveredInbounds(ctx context.Context, sv db.Server, allInbounds []InboundInfo, forcePersist bool) ([]db.ServerInbound, error) {

	liveInputs := make([]db.DiscoveredInboundInput, 0, len(allInbounds))
	seenTag := make(map[string]string, len(allInbounds))
	for _, ib := range allInbounds {
		if ib.Protocol != "vless" && ib.Protocol != "vmess" {
			continue
		}
		if _, dup := seenTag[ib.Tag]; dup {
			continue
		}
		seenTag[ib.Tag] = ib.Protocol
		liveInputs = append(liveInputs, db.DiscoveredInboundInput{
			Tag:      ib.Tag,
			Protocol: ib.Protocol,
		})
	}

	sig := inboundSignature(liveInputs)
	if !forcePersist {
		m.stateMu.Lock()
		prev, ok := m.inboundState[sv.ID]
		m.stateMu.Unlock()
		if ok && prev.sig == sig && time.Since(prev.persistedAt) < dbHeartbeatInterval {
			persisted, err := m.store.ListServerInboundsByServer(ctx, sv.ID)
			if err == nil {
				live := make([]db.ServerInbound, 0, len(liveInputs))
				matched := 0
				consistent := true
				for _, ib := range persisted {
					wantProto, isLive := seenTag[ib.InboundTag]
					if isLive {
						if !ib.PresentInXray || ib.Protocol != wantProto {
							consistent = false
							break
						}
						matched++
						live = append(live, ib)
					} else if ib.PresentInXray {
						consistent = false
						break
					}
				}
				if consistent && matched == len(seenTag) {
					return live, nil
				}
			}
		}
	}

	persisted, err := m.store.SyncDiscoveredInbounds(ctx, sv.ID, liveInputs)
	if err != nil {
		m.logger.Error("persist discovered inbounds failed", "server", sv.Name, "err", err)
		return nil, errors.New("保存 Inbound 发现结果失败")
	}
	m.stateMu.Lock()
	m.inboundState[sv.ID] = serverInboundCache{sig: sig, persistedAt: time.Now()}
	m.stateMu.Unlock()

	live := make([]db.ServerInbound, 0, len(liveInputs))
	for _, ib := range persisted {
		if ib.PresentInXray {
			live = append(live, ib)
		}
	}
	return live, nil
}

// RefreshDiscoveredInbounds queries all enabled Xray servers via ListInbounds concurrently
// and persists discovered supported inbounds (vless/vmess) into server_inbounds.
// Disabled servers are untouched.
func (m *Manager) RefreshDiscoveredInbounds(ctx context.Context) []string {
	servers, err := m.store.ListServers(ctx)
	if err != nil {
		m.logger.Error("list servers for inbound discovery failed", "err", err)
		return []string{"读取服务器列表失败"}
	}

	var enabled []db.Server
	for _, sv := range servers {
		if sv.Enabled {
			enabled = append(enabled, sv)
		}
	}
	if len(enabled) == 0 {
		return nil
	}

	errsByIdx := make([]string, len(enabled))
	var wg sync.WaitGroup
	for i, sv := range enabled {
		wg.Go(func() {
			if sv.Mode == db.ServerModeAgent {
				allInbounds, err := m.agents.ListInbounds(ctx, sv.ID)
				if err != nil {
					errsByIdx[i] = fmt.Sprintf("%s: %v", sv.Name, err)
					m.recordServerHealth(ctx, sv.ID, false, err.Error(), true)
					return
				}
				if _, err := m.persistDiscoveredInbounds(ctx, sv, allInbounds, true); err != nil {
					errsByIdx[i] = fmt.Sprintf("%s: %v", sv.Name, err)
					m.recordServerHealth(ctx, sv.ID, false, err.Error(), true)
					return
				}
				m.recordServerHealth(ctx, sv.ID, true, "", true)
				return
			}
			client, err := m.getClient(sv.GRPCAddr)
			if err != nil {
				errsByIdx[i] = fmt.Sprintf("%s: %v", sv.Name, err)
				m.recordServerHealth(ctx, sv.ID, false, err.Error(), true)
				return
			}
			if _, err := m.discoverAndPersistInbounds(ctx, sv, client, true); err != nil {
				errsByIdx[i] = fmt.Sprintf("%s: %v", sv.Name, err)
				m.recordServerHealth(ctx, sv.ID, false, err.Error(), true)
				return
			}
			m.recordServerHealth(ctx, sv.ID, true, "", true)
		})
	}
	wg.Wait()

	var errs []string
	for _, e := range errsByIdx {
		if e != "" {
			errs = append(errs, e)
		}
	}
	return errs
}

func (m *Manager) syncServer(ctx context.Context, sv db.Server) ServerSyncResult {
	sMu := m.serverSyncMu(sv.ID)
	sMu.Lock()
	defer sMu.Unlock()

	res := ServerSyncResult{ServerID: sv.ID, ServerName: sv.Name}

	usersByInbound, err := m.store.ListEnabledUsersByInbound(ctx, time.Now())
	if err != nil {
		m.logger.Error("list bound users for server sync failed", "server_id", sv.ID, "err", err)
		res.Error = "读取用户绑定关系失败"
		return res
	}

	if sv.Mode == db.ServerModeAgent {
		allInbounds, err := m.agents.ListInbounds(ctx, sv.ID)
		if err != nil {
			res.Error = err.Error()
			m.recordServerHealth(ctx, sv.ID, false, res.Error, false)
			return res
		}
		inbounds, err := m.persistDiscoveredInbounds(ctx, sv, allInbounds, false)
		if err != nil {
			res.Error = err.Error()
			m.recordServerHealth(ctx, sv.ID, false, res.Error, false)
			return res
		}
		if len(inbounds) == 0 {
			m.recordServerHealth(ctx, sv.ID, true, "", false)
			return res
		}
		specs := make([]agentrpc.InboundSyncSpec, 0, len(inbounds))
		for _, ib := range inbounds {
			spec := agentrpc.InboundSyncSpec{
				Tag:      ib.InboundTag,
				Protocol: ib.Protocol,
				Flow:     effectiveFlow(ib),
				Enabled:  ib.Enabled,
			}
			if ib.Enabled {
				desired := usersByInbound[ib.ID]
				spec.Users = make([]agentrpc.DesiredUser, 0, len(desired))
				for email, u := range desired {
					spec.Users = append(spec.Users, agentrpc.DesiredUser{
						Email: email,
						UUID:  u.XrayUUID,
					})
				}
			}
			specs = append(specs, spec)
		}
		rpcRes, err := m.agents.SyncServer(ctx, sv.ID, agentrpc.SyncServerReq{Inbounds: specs})
		if err != nil {
			res.Error = err.Error()
			m.recordServerHealth(ctx, sv.ID, false, res.Error, false)
			return res
		}
		res.Added = rpcRes.Added
		res.Removed = rpcRes.Removed
		res.Updated = rpcRes.Updated
		res.Error = strings.Join(rpcRes.Errors, "; ")
		m.recordServerHealth(ctx, sv.ID, true, res.Error, false)
		return res
	}

	client, err := m.getClient(sv.GRPCAddr)
	if err != nil {
		res.Error = err.Error()
		m.recordServerHealth(ctx, sv.ID, false, res.Error, false)
		return res
	}

	inbounds, err := m.discoverAndPersistInbounds(ctx, sv, client, false)
	if err != nil {
		res.Error = err.Error()
		m.recordServerHealth(ctx, sv.ID, false, res.Error, false)
		return res
	}

	if len(inbounds) == 0 {
		m.recordServerHealth(ctx, sv.ID, true, "", false)
		return res
	}

	var errs []string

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
	m.recordServerHealth(ctx, sv.ID, true, res.Error, false)
	return res
}

// SyncUser immediately pushes a single user's bound state (add/replace/remove) across all enabled Xray servers concurrently.
func (m *Manager) SyncUser(ctx context.Context, user db.User, removeFirst bool) error {
	servers, err := m.store.ListServers(ctx)
	if err != nil {
		return err
	}

	var enabled []db.Server
	for _, sv := range servers {
		if sv.Enabled {
			enabled = append(enabled, sv)
		}
	}
	if len(enabled) == 0 {
		return nil
	}

	email := user.XrayEmail()
	errsByIdx := make([][]string, len(enabled))
	var wg sync.WaitGroup
	for i, sv := range enabled {
		wg.Go(func() {
			sMu := m.serverSyncMu(sv.ID)
			sMu.Lock()
			defer sMu.Unlock()

			// Re-read authoritative user & inbound bindings inside the per-server lock so
			// concurrent disable/delete/UUID-reset calls never apply out-of-order state.
			latestUser := user
			if u, err := m.store.GetUserByID(ctx, user.ID); err == nil {
				latestUser = u
			} else if errors.Is(err, db.ErrNotFound) {
				latestUser.Enabled = false
			}
			ids, err := m.store.ListEffectiveInboundIDsForUser(ctx, user.ID, time.Now())
			if err != nil {
				m.logger.Error("list user inbound ids inside sync failed", "user_id", user.ID, "server_id", sv.ID, "err", err)
				errsByIdx[i] = []string{fmt.Sprintf("%s: 读取用户绑定失败", sv.Name)}
				return
			}
			latestBoundSet := make(map[int64]bool, len(ids))
			for _, id := range ids {
				latestBoundSet[id] = true
			}

			if sv.Mode == db.ServerModeAgent {
				allInbounds, err := m.agents.ListInbounds(ctx, sv.ID)
				if err != nil {
					errsByIdx[i] = []string{fmt.Sprintf("list inbounds %s: %v", sv.Name, err)}
					m.recordServerHealth(ctx, sv.ID, false, err.Error(), false)
					return
				}
				inbounds, err := m.persistDiscoveredInbounds(ctx, sv, allInbounds, false)
				if err != nil {
					errsByIdx[i] = []string{fmt.Sprintf("list inbounds %s: %v", sv.Name, err)}
					m.recordServerHealth(ctx, sv.ID, false, err.Error(), false)
					return
				}
				targets := make([]agentrpc.UserInboundTarget, 0, len(inbounds))
				for _, ib := range inbounds {
					targets = append(targets, agentrpc.UserInboundTarget{
						Tag:        ib.InboundTag,
						Protocol:   ib.Protocol,
						Flow:       effectiveFlow(ib),
						ShouldHave: latestUser.Enabled && ib.Enabled && latestBoundSet[ib.ID],
					})
				}
				rpcRes, err := m.agents.SyncUser(ctx, sv.ID, agentrpc.SyncUserReq{
					Email:       email,
					UUID:        latestUser.XrayUUID,
					RemoveFirst: removeFirst,
					Targets:     targets,
				})
				if err != nil {
					errsByIdx[i] = []string{fmt.Sprintf("sync user %s: %v", sv.Name, err)}
					m.recordServerHealth(ctx, sv.ID, false, err.Error(), false)
					return
				}
				if len(rpcRes.Errors) == 0 {
					m.recordServerHealth(ctx, sv.ID, true, "", false)
				} else {
					prefixed := make([]string, 0, len(rpcRes.Errors))
					for _, e := range rpcRes.Errors {
						prefixed = append(prefixed, sv.Name+"/"+e)
					}
					errsByIdx[i] = prefixed
				}
				return
			}

			client, err := m.getClient(sv.GRPCAddr)
			if err != nil {
				errsByIdx[i] = []string{fmt.Sprintf("dial %s: %v", sv.Name, err)}
				m.recordServerHealth(ctx, sv.ID, false, err.Error(), false)
				return
			}

			inbounds, err := m.discoverAndPersistInbounds(ctx, sv, client, false)
			if err != nil {
				errsByIdx[i] = []string{fmt.Sprintf("list inbounds %s: %v", sv.Name, err)}
				m.recordServerHealth(ctx, sv.ID, false, err.Error(), false)
				return
			}

			var localErrs []string
			for _, ib := range inbounds {
				shouldHave := latestUser.Enabled && ib.Enabled && latestBoundSet[ib.ID]
				if !shouldHave || removeFirst {
					if err := client.RemoveUser(ctx, ib.InboundTag, email); err != nil {
						localErrs = append(localErrs, fmt.Sprintf("%s/%s remove: %v", sv.Name, ib.InboundTag, err))
					}
				}
				if shouldHave {
					if err := client.AddUser(ctx, ib.InboundTag, email, ib.Protocol, latestUser.XrayUUID, effectiveFlow(ib)); err != nil {
						localErrs = append(localErrs, fmt.Sprintf("%s/%s add: %v", sv.Name, ib.InboundTag, err))
					}
				}
			}
			if len(localErrs) == 0 {
				m.recordServerHealth(ctx, sv.ID, true, "", false)
			}
			errsByIdx[i] = localErrs
		})
	}
	wg.Wait()

	var errs []string
	for _, list := range errsByIdx {
		errs = append(errs, list...)
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

// CollectStatsAll atomically reads & resets Xray StatsService counters concurrently across enabled servers,
// accumulates them into SQLite, and returns the affected user IDs, server IDs with inbound deltas, and whether any delta was persisted.
func (m *Manager) CollectStatsAll(ctx context.Context) (StatsDeltaSummary, error) {
	return m.collectStatsAll(ctx)
}

func (m *Manager) collectStatsAll(ctx context.Context) (StatsDeltaSummary, error) {
	servers, err := m.store.ListServers(ctx)
	if err != nil {
		return StatsDeltaSummary{}, err
	}
	var enabled []db.Server
	for _, sv := range servers {
		if sv.Enabled {
			enabled = append(enabled, sv)
		}
	}
	if len(enabled) == 0 {
		return StatsDeltaSummary{}, nil
	}

	hourBucket := db.CurrentHourUTC()
	type serverStatsOutcome struct {
		serverID     int64
		userIDs      []int64
		anyDelta     bool
		inboundDelta bool
		err          string
	}
	outcomes := make([]serverStatsOutcome, len(enabled))
	var wg sync.WaitGroup
	for i, sv := range enabled {
		wg.Go(func() {
			var (
				stats []StatEntry
				err   error
			)
			if sv.Mode == db.ServerModeAgent {
				stats, err = m.agents.CollectStats(ctx, sv.ID, true)
				if err != nil {
					outcomes[i].err = fmt.Sprintf("query stats %s: %v", sv.Name, err)
					m.recordServerHealth(ctx, sv.ID, false, err.Error(), false)
					return
				}
			} else {
				client, dialErr := m.getClient(sv.GRPCAddr)
				if dialErr != nil {
					outcomes[i].err = fmt.Sprintf("dial %s: %v", sv.Name, dialErr)
					return
				}
				stats, err = client.QueryStats(ctx, "", true)
				if err != nil {
					outcomes[i].err = fmt.Sprintf("query stats %s: %v", sv.Name, err)
					m.recordServerHealth(ctx, sv.ID, false, err.Error(), false)
					return
				}
			}
			// QueryStats(reset=true) already zeroed Xray counters; detach from caller
			// cancellation so graceful shutdown/timeouts never drop collected traffic.
			persistCtx, persistCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer persistCancel()
			m.recordServerHealth(persistCtx, sv.ID, true, "", false)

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
				var dirIdx int
				switch dir {
				case "uplink":
					dirIdx = 0
				case "downlink":
					dirIdx = 1
				default:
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

			if len(userDeltas) == 0 && len(inboundDeltas) == 0 {
				return
			}
			if err := m.store.AddTrafficDeltas(persistCtx, sv.ID, hourBucket, userDeltas, inboundDeltas); err != nil {
				outcomes[i].err = fmt.Sprintf("persist stats %s: %v", sv.Name, err)
				return
			}
			outcomes[i].serverID = sv.ID
			outcomes[i].anyDelta = true
			outcomes[i].inboundDelta = len(inboundDeltas) > 0
			if len(userDeltas) > 0 {
				uids := make([]int64, 0, len(userDeltas))
				for uid := range userDeltas {
					uids = append(uids, uid)
				}
				outcomes[i].userIDs = uids
			}
		})
	}
	wg.Wait()

	var errs []string
	changedUsers := make(map[int64]struct{})
	changedServers := make([]int64, 0, len(outcomes))
	anyDelta := false
	for _, out := range outcomes {
		if out.err != "" {
			errs = append(errs, out.err)
		}
		if out.anyDelta {
			anyDelta = true
		}
		if out.inboundDelta && out.serverID > 0 {
			changedServers = append(changedServers, out.serverID)
		}
		for _, uid := range out.userIDs {
			changedUsers[uid] = struct{}{}
		}
	}
	changedUIDs := make([]int64, 0, len(changedUsers))
	for uid := range changedUsers {
		changedUIDs = append(changedUIDs, uid)
	}
	summary := StatsDeltaSummary{
		UserIDs:   changedUIDs,
		ServerIDs: changedServers,
		AnyDelta:  anyDelta,
	}
	if len(errs) > 0 {
		return summary, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return summary, nil
}

func extractOnlineUserEmail(entry string) string {
	if strings.Contains(entry, ">>>") {
		_, rest, _ := strings.Cut(entry, ">>>")
		email, _, _ := strings.Cut(rest, ">>>")
		return email
	}
	return entry
}

// GetOnlineSnapshot queries Xray StatsService concurrently across all enabled servers and returns
// currently active panel users and IPs. It prefers the single-RPC GetUsersStats (Xray-core >= 2026-04),
// then falls back to GetAllOnlineUsers pre-filtering + GetStatsOnlineIpList / GetStatsOnline
// on older Xray-core versions.
func (m *Manager) GetOnlineSnapshot(ctx context.Context) OnlineSnapshot {
	snap := OnlineSnapshot{
		Timestamp: time.Now().UTC(),
		Users:     []OnlineUser{},
	}

	servers, err := m.store.ListServers(ctx)
	if err != nil {
		m.logger.Error("list servers for online snapshot failed", "err", err)
		snap.Errors = append(snap.Errors, "读取服务器列表失败")
		return snap
	}
	users, err := m.store.ListUsers(ctx, true)
	if err != nil {
		m.logger.Error("list users for online snapshot failed", "err", err)
		snap.Errors = append(snap.Errors, "读取用户列表失败")
		return snap
	}
	if len(users) == 0 {
		return snap
	}

	var enabled []db.Server
	for _, sv := range servers {
		if sv.Enabled {
			enabled = append(enabled, sv)
		}
	}
	if len(enabled) == 0 {
		return snap
	}

	userByXrayEmail := make(map[string]db.User, len(users))
	for _, u := range users {
		userByXrayEmail[u.XrayEmail()] = u
	}

	type serverOnlineResult struct {
		users map[int64]*OnlineUser
		err   string
	}
	perServer := make([]serverOnlineResult, len(enabled))
	var wg sync.WaitGroup
	for i, sv := range enabled {
		wg.Go(func() {
			localUsers, errMsg := m.collectServerOnline(ctx, sv, users, userByXrayEmail)
			perServer[i] = serverOnlineResult{users: localUsers, err: errMsg}
		})
	}
	wg.Wait()

	byUser := make(map[int64]*OnlineUser, len(users))
	for _, res := range perServer {
		if res.err != "" {
			snap.Errors = append(snap.Errors, res.err)
		}
		for uid, local := range res.users {
			entry := byUser[uid]
			if entry == nil {
				entry = &OnlineUser{UserID: local.UserID, Email: local.Email}
				byUser[uid] = entry
			}
			entry.IPs = append(entry.IPs, local.IPs...)
			entry.OnlineCount += local.OnlineCount
		}
	}

	for _, entry := range byUser {
		if entry.IPs == nil {
			entry.IPs = []OnlineIP{}
		}
		slices.SortFunc(entry.IPs, func(a, b OnlineIP) int {
			if c := cmp.Compare(a.ServerID, b.ServerID); c != 0 {
				return c
			}
			return cmp.Compare(a.IP, b.IP)
		})
		snap.Users = append(snap.Users, *entry)
		snap.OnlineIPsCount += entry.OnlineCount
	}

	slices.SortFunc(snap.Users, func(a, b OnlineUser) int {
		if c := cmp.Compare(b.OnlineCount, a.OnlineCount); c != 0 {
			return c
		}
		return cmp.Compare(a.UserID, b.UserID)
	})
	snap.OnlineUsersCount = len(snap.Users)
	return snap
}

func (m *Manager) collectServerOnline(
	ctx context.Context,
	sv db.Server,
	users []db.User,
	userByXrayEmail map[string]db.User,
) (map[int64]*OnlineUser, string) {
	if sv.Mode == db.ServerModeAgent {
		emails := make([]string, 0, len(users))
		for _, u := range users {
			emails = append(emails, u.XrayEmail())
		}
		entries, err := m.agents.GetOnline(ctx, sv.ID, emails)
		if err != nil {
			return nil, fmt.Sprintf("%s: %v", sv.Name, err)
		}
		local := make(map[int64]*OnlineUser)
		for _, item := range entries {
			u, ok := userByXrayEmail[item.Email]
			if !ok {
				continue
			}
			entry := &OnlineUser{UserID: u.ID, Email: u.Email}
			for _, ip := range item.IPs {
				if ip.IP == "" {
					continue
				}
				entry.IPs = append(entry.IPs, OnlineIP{
					IP:         ip.IP,
					ServerID:   sv.ID,
					ServerName: sv.Name,
					LastSeenAt: ip.LastSeen,
				})
			}
			if len(entry.IPs) > 0 {
				entry.OnlineCount = len(entry.IPs)
			} else if item.Count > 0 {
				entry.OnlineCount = item.Count
			}
			if entry.OnlineCount > 0 {
				local[u.ID] = entry
			}
		}
		return local, ""
	}

	client, err := m.getClient(sv.GRPCAddr)
	if err != nil {
		return nil, fmt.Sprintf("%s: %v", sv.Name, err)
	}

	local := make(map[int64]*OnlineUser)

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
					entry = local[u.ID]
					if entry == nil {
						entry = &OnlineUser{UserID: u.ID, Email: u.Email}
						local[u.ID] = entry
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
		return local, ""
	}
	if !isUnimplementedErr(err) {
		return nil, fmt.Sprintf("%s: %v", sv.Name, err)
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
			return local, ""
		}
		targetUsers = filtered
	} else if !isUnimplementedErr(err) {
		return nil, fmt.Sprintf("%s: %v", sv.Name, err)
	}

	ipListUnsupported := false
	for _, u := range targetUsers {
		statName := fmt.Sprintf("user>>>%s>>>online", u.XrayEmail())

		if !ipListUnsupported {
			ipMap, err := client.GetStatsOnlineIPList(ctx, statName)
			if err == nil {
				if len(ipMap) > 0 {
					entry := local[u.ID]
					if entry == nil {
						entry = &OnlineUser{UserID: u.ID, Email: u.Email}
						local[u.ID] = entry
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
				return local, fmt.Sprintf("%s: %v", sv.Name, err)
			}
		}

		// Final fallback for legacy Xray-core versions without GetStatsOnlineIpList.
		cnt, err := client.GetStatsOnline(ctx, statName)
		if err != nil {
			return local, fmt.Sprintf("%s: %v", sv.Name, err)
		}
		if cnt > 0 {
			entry := local[u.ID]
			if entry == nil {
				entry = &OnlineUser{UserID: u.ID, Email: u.Email}
				local[u.ID] = entry
			}
			entry.OnlineCount += int(cnt)
		}
	}
	return local, ""
}
