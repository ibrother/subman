package agent

import (
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"subman/internal/agentrpc"
	"subman/internal/pqws"
	"subman/internal/xrayapi"
)

const (
	dialTimeout            = 15 * time.Second
	agentPingInterval      = 30 * time.Second
	agentPingTimeout       = 10 * time.Second
	uptimePollInterval     = 10 * time.Second
	minReconnectBackoff    = 1 * time.Second
	maxReconnectBackoff    = 30 * time.Second
	stableSessionThreshold = 15 * time.Second
)

// Enroll performs one-time post-quantum enrollment using a PairingBundle and returns
// a ready-to-save IdentityFile containing the freshly derived 256-bit agent PSK.
func Enroll(ctx context.Context, bundle pqws.PairingBundle, cfClientID, cfClientSecret, xrayGRPCAddr, xrayBinPath, agentVersion string) (IdentityFile, error) {
	if err := bundle.Validate(); err != nil {
		return IdentityFile{}, err
	}
	if cfClientID == "" {
		cfClientID = bundle.CFClientID
		cfClientSecret = bundle.CFClientSecret
	}
	if (cfClientID != "") != (cfClientSecret != "") {
		return IdentityFile{}, errors.New("cf_client_id and cf_client_secret must both be provided")
	}
	if strings.TrimSpace(xrayGRPCAddr) == "" {
		xrayGRPCAddr = DefaultXrayGRPCAddr
	}
	rawToken, err := bundle.RawEnrollToken()
	if err != nil {
		return IdentityFile{}, err
	}
	defer pqws.ZeroBytes(rawToken)

	headers := make(http.Header)
	if cfClientID != "" && cfClientSecret != "" {
		headers.Set("CF-Access-Client-Id", cfClientID)
		headers.Set("CF-Access-Client-Secret", cfClientSecret)
	}

	dialCtx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	ws, resp, err := websocket.Dial(dialCtx, bundle.URL, &websocket.DialOptions{
		HTTPHeader: headers,
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return IdentityFile{}, fmt.Errorf("connect to subman server %s: %w", bundle.URL, err)
	}
	defer func() { _ = ws.CloseNow() }()

	psk, err := pqws.ClientEnroll(dialCtx, ws, bundle.AgentID, agentVersion, bundle.ServerPubPin, rawToken)
	if err != nil {
		return IdentityFile{}, fmt.Errorf("post-quantum enrollment failed: %w", err)
	}
	defer pqws.ZeroBytes(psk)

	_ = ws.Close(websocket.StatusNormalClosure, "enrolled")
	return IdentityFile{
		URL:            bundle.URL,
		AgentID:        bundle.AgentID,
		ServerPubPin:   bundle.ServerPubPin,
		AgentPSK:       base64.RawURLEncoding.EncodeToString(psk),
		CFClientID:     cfClientID,
		CFClientSecret: cfClientSecret,
		XrayGRPCAddr:   strings.TrimSpace(xrayGRPCAddr),
		XrayBinPath:    strings.TrimSpace(xrayBinPath),
	}, nil
}

// Runner maintains a persistent post-quantum encrypted WebSocket tunnel to subman Server
// and executes semantic Xray operations against the co-located Xray-core instance.
type Runner struct {
	id         IdentityFile
	version    string
	logger     *slog.Logger
	xrayClient xrayapi.Client
	versions   *xrayapi.VersionTracker

	xrayMu         sync.Mutex
	sessMu         sync.Mutex
	activeSession  *pqws.Session
	pendingRestart atomic.Bool
	restartCh      chan string
}

// NewRunner creates an Agent Runner backed by a local Xray gRPC client.
func NewRunner(id IdentityFile, agentVersion string, logger *slog.Logger) (*Runner, error) {
	if err := id.Validate(); err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	client, err := xrayapi.DialGRPC(id.XrayGRPCAddr)
	if err != nil {
		return nil, err
	}
	return NewRunnerWithClient(id, agentVersion, client, logger), nil
}

// NewRunnerWithClient constructs a Runner with an injected xrayapi.Client (useful for testing).
func NewRunnerWithClient(id IdentityFile, agentVersion string, client xrayapi.Client, logger *slog.Logger) *Runner {
	if logger == nil {
		logger = slog.Default()
	}
	return &Runner{
		id:         id,
		version:    agentVersion,
		logger:     logger,
		xrayClient: client,
		versions:   xrayapi.NewVersionTracker(id.XrayBinPath),
		restartCh:  make(chan string, 1),
	}
}

// NotifyXrayRestart wakes up the local Xray gRPC channel, invalidates the cached Xray binary version,
// and triggers an immediate EventXrayRestarted push to subman Server (called on SIGUSR1).
func (r *Runner) NotifyXrayRestart(reason string) {
	if reason == "" {
		reason = "sigusr1"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	r.xrayClient.ResetConnectBackoff(ctx)
	cancel()
	r.versions.InvalidateLocalVersion()
	r.pendingRestart.Store(true)
	select {
	case r.restartCh <- reason:
	default:
	}
}

// Close releases the local Xray gRPC client.
func (r *Runner) Close() error {
	if r.xrayClient != nil {
		return r.xrayClient.Close()
	}
	return nil
}

// Run blocks until ctx is canceled, maintaining the PQ-encrypted WebSocket session with backoff.
func (r *Runner) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	wg.Go(func() { r.monitorXrayUptime(ctx) })
	wg.Go(func() { r.restartDispatcher(ctx) })
	defer wg.Wait()

	backoff := minReconnectBackoff
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		start := time.Now()
		err := r.runOnce(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Since(start) >= stableSessionThreshold {
			backoff = minReconnectBackoff
		}
		r.logger.Warn("agent tunnel disconnected, reconnecting", "err", err, "backoff", backoff.String())

		// Add up to 20% jitter to avoid thundering herds across fleets.
		jitter := time.Duration(rand.Int64N(int64(backoff/5 + 1))) //nolint:gosec // non-cryptographic reconnect jitter
		timer := time.NewTimer(backoff + jitter)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		backoff = min(backoff*2, maxReconnectBackoff)
	}
}

func (r *Runner) runOnce(ctx context.Context) error {
	psk, err := r.id.RawPSK()
	if err != nil {
		return err
	}
	defer pqws.ZeroBytes(psk)

	dialCtx, dialCancel := context.WithTimeout(ctx, dialTimeout)
	ws, resp, err := websocket.Dial(dialCtx, r.id.URL, &websocket.DialOptions{
		HTTPHeader: r.id.DialHeaders(),
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		dialCancel()
		return fmt.Errorf("dial ws: %w", err)
	}

	sc, err := pqws.ClientAuth(dialCtx, ws, r.id.AgentID, r.version, psk)
	dialCancel()
	if err != nil {
		_ = ws.CloseNow()
		return fmt.Errorf("pq auth: %w", err)
	}

	sess := pqws.NewSession(ctx, sc)
	r.registerHandlers(sess)
	sess.Start()

	var pingWG sync.WaitGroup
	pingWG.Go(func() { r.keepaliveLoop(sess) })

	r.sessMu.Lock()
	r.activeSession = sess
	r.sessMu.Unlock()
	defer func() {
		r.sessMu.Lock()
		if r.activeSession == sess {
			r.activeSession = nil
		}
		r.sessMu.Unlock()
		_ = sess.Close(websocket.StatusNormalClosure, "shutdown")
		// Wait for readLoop, in-flight local Xray RPC handlers, and keepalive loop to exit
		// before runOnce returns (preventing races with Runner.Close()).
		<-sess.Done()
		pingWG.Wait()
	}()

	r.logger.Info("connected to subman server via PQ E2EE WS", "agent_id", r.id.AgentID, "url", r.id.URL)

	// Flush any Xray restart observed while disconnected.
	if r.pendingRestart.Swap(false) {
		pCtx, pCancel := context.WithTimeout(ctx, 5*time.Second)
		if err := sess.SendEvent(pCtx, agentrpc.EventXrayRestarted, agentrpc.XrayRestartedEvent{Reason: "reconnected"}); err != nil {
			r.pendingRestart.Store(true)
		}
		pCancel()
	}

	select {
	case <-sess.Done():
		return errors.New("session closed")
	case <-ctx.Done():
		_ = sess.Close(websocket.StatusGoingAway, "agent stopping")
		return ctx.Err()
	}
}

func (r *Runner) keepaliveLoop(sess *pqws.Session) {
	ticker := time.NewTicker(agentPingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-sess.Done():
			return
		case <-ticker.C:
			pCtx, cancel := context.WithTimeout(context.Background(), agentPingTimeout)
			_, err := sess.Ping(pCtx)
			cancel()
			if err != nil {
				r.logger.Warn("agent-side keepalive ping failed, closing session to reconnect", "err", err)
				_ = sess.Close(websocket.StatusGoingAway, "ping timeout")
				return
			}
		}
	}
}

func (r *Runner) restartDispatcher(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case reason := <-r.restartCh:
			r.sessMu.Lock()
			sess := r.activeSession
			r.sessMu.Unlock()
			if sess == nil {
				continue
			}
			sCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := sess.SendEvent(sCtx, agentrpc.EventXrayRestarted, agentrpc.XrayRestartedEvent{Reason: reason})
			cancel()
			if err == nil {
				r.pendingRestart.Store(false)
			}
		}
	}
}

func (r *Runner) monitorXrayUptime(ctx context.Context) {
	ticker := time.NewTicker(uptimePollInterval)
	defer ticker.Stop()

	var (
		hasPrev    bool
		prevUptime uint32
	)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			qCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			sys, err := r.xrayClient.GetSysStats(qCtx)
			cancel()
			if err != nil {
				continue
			}
			if hasPrev && sys.UptimeSec < prevUptime {
				r.logger.Info("detected local xray uptime regression, pushing restart event",
					"prev_uptime", prevUptime, "cur_uptime", sys.UptimeSec)
				r.versions.InvalidateLocalVersion()
				r.pendingRestart.Store(true)
				select {
				case r.restartCh <- "uptime_drop":
				default:
				}
			}
			prevUptime = sys.UptimeSec
			hasPrev = true
		}
	}
}

func (r *Runner) registerHandlers(sess *pqws.Session) {
	sess.Handle(agentrpc.MethodListInbounds, r.handleListInbounds)
	sess.Handle(agentrpc.MethodSyncServer, r.handleSyncServer)
	sess.Handle(agentrpc.MethodSyncUser, r.handleSyncUser)
	sess.Handle(agentrpc.MethodCollectStats, r.handleCollectStats)
	sess.Handle(agentrpc.MethodGetOnline, r.handleGetOnline)
	sess.Handle(agentrpc.MethodGetRuntime, r.handleGetRuntime)
}

func (r *Runner) handleListInbounds(ctx context.Context, _ jsontext.Value) (any, error) {
	inbounds, err := r.xrayClient.ListInbounds(ctx)
	if err != nil {
		return nil, err
	}
	return agentrpc.ListInboundsResp{Inbounds: inbounds}, nil
}

func (r *Runner) handleSyncServer(ctx context.Context, payload jsontext.Value) (any, error) {
	var req agentrpc.SyncServerReq
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, err
	}
	r.xrayMu.Lock()
	defer r.xrayMu.Unlock()

	var resp agentrpc.SyncServerResp
	for _, ib := range req.Inbounds {
		currentUsers, err := r.xrayClient.GetInboundUsers(ctx, ib.Tag)
		if err != nil {
			resp.Errors = append(resp.Errors, fmt.Sprintf("inbound %s: %v", ib.Tag, err))
			continue
		}
		present := make(map[string]xrayapi.InboundUser, len(currentUsers))
		for _, cu := range currentUsers {
			if strings.HasPrefix(cu.Email, "u_") {
				present[cu.Email] = cu
			}
		}

		desired := make(map[string]string, len(ib.Users))
		if ib.Enabled {
			for _, u := range ib.Users {
				desired[u.Email] = u.UUID
			}
		}

		for email := range present {
			if _, ok := desired[email]; !ok {
				if err := r.xrayClient.RemoveUser(ctx, ib.Tag, email); err != nil {
					resp.Errors = append(resp.Errors, fmt.Sprintf("remove %s from %s: %v", email, ib.Tag, err))
				} else {
					resp.Removed++
				}
			}
		}

		wantFlow := ""
		if ib.Protocol == "vless" {
			wantFlow = strings.TrimSpace(ib.Flow)
		}
		for email, wantUUID := range desired {
			cur, exists := present[email]
			if !exists {
				if err := r.xrayClient.AddUser(ctx, ib.Tag, email, ib.Protocol, wantUUID, wantFlow); err != nil {
					resp.Errors = append(resp.Errors, fmt.Sprintf("add %s to %s: %v", email, ib.Tag, err))
				} else {
					resp.Added++
				}
				continue
			}
			flowMismatch := ib.Protocol == "vless" && cur.Flow != wantFlow
			if cur.UUID != wantUUID || flowMismatch {
				if err := r.xrayClient.RemoveUser(ctx, ib.Tag, email); err != nil {
					resp.Errors = append(resp.Errors, fmt.Sprintf("replace-remove %s on %s: %v", email, ib.Tag, err))
					continue
				}
				if err := r.xrayClient.AddUser(ctx, ib.Tag, email, ib.Protocol, wantUUID, wantFlow); err != nil {
					resp.Errors = append(resp.Errors, fmt.Sprintf("replace-add %s on %s: %v", email, ib.Tag, err))
					continue
				}
				resp.Updated++
			}
		}
	}
	return resp, nil
}

func (r *Runner) handleSyncUser(ctx context.Context, payload jsontext.Value) (any, error) {
	var req agentrpc.SyncUserReq
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, err
	}
	r.xrayMu.Lock()
	defer r.xrayMu.Unlock()

	var resp agentrpc.SyncUserResp
	for _, t := range req.Targets {
		if !t.ShouldHave || req.RemoveFirst {
			if err := r.xrayClient.RemoveUser(ctx, t.Tag, req.Email); err != nil {
				resp.Errors = append(resp.Errors, fmt.Sprintf("%s remove: %v", t.Tag, err))
			}
		}
		if t.ShouldHave {
			flow := ""
			if t.Protocol == "vless" {
				flow = strings.TrimSpace(t.Flow)
			}
			if err := r.xrayClient.AddUser(ctx, t.Tag, req.Email, t.Protocol, req.UUID, flow); err != nil {
				resp.Errors = append(resp.Errors, fmt.Sprintf("%s add: %v", t.Tag, err))
			}
		}
	}
	return resp, nil
}

func (r *Runner) handleCollectStats(ctx context.Context, payload jsontext.Value) (any, error) {
	var req agentrpc.CollectStatsReq
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
	}
	entries, err := r.xrayClient.QueryStats(ctx, "", req.Reset)
	if err != nil {
		return nil, err
	}
	return agentrpc.CollectStatsResp{Entries: entries}, nil
}

func (r *Runner) handleGetOnline(ctx context.Context, payload jsontext.Value) (any, error) {
	var req agentrpc.GetOnlineReq
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
	}
	allowed := make(map[string]struct{}, len(req.UserEmails))
	for _, e := range req.UserEmails {
		allowed[e] = struct{}{}
	}
	if len(allowed) == 0 {
		return agentrpc.GetOnlineResp{Users: []agentrpc.OnlineUserEntry{}}, nil
	}

	// Fast path: 1 local RPC via GetUsersStats.
	statsUsers, err := r.xrayClient.GetUsersStats(ctx, false, false)
	if err == nil {
		out := make([]agentrpc.OnlineUserEntry, 0, len(statsUsers))
		for _, us := range statsUsers {
			if _, ok := allowed[us.Email]; !ok || len(us.IPs) == 0 {
				continue
			}
			entry := agentrpc.OnlineUserEntry{Email: us.Email}
			for _, ip := range us.IPs {
				if ip.IP != "" {
					entry.IPs = append(entry.IPs, agentrpc.OnlineUserIP{IP: ip.IP, LastSeen: ip.LastSeen})
				}
			}
			entry.Count = len(entry.IPs)
			if entry.Count > 0 {
				out = append(out, entry)
			}
		}
		return agentrpc.GetOnlineResp{Users: out}, nil
	}
	if !xrayapi.IsUnimplementedErr(err) {
		return nil, err
	}

	// Fallback: GetAllOnlineUsers pre-filter + GetStatsOnlineIPList / GetStatsOnline.
	targetEmails := req.UserEmails
	onlineEntries, err := r.xrayClient.GetAllOnlineUsers(ctx)
	if err == nil {
		filtered := make([]string, 0, len(onlineEntries))
		seen := make(map[string]struct{}, len(onlineEntries))
		for _, raw := range onlineEntries {
			email := raw
			if strings.Contains(raw, ">>>") {
				_, rest, _ := strings.Cut(raw, ">>>")
				email, _, _ = strings.Cut(rest, ">>>")
			}
			if _, ok := allowed[email]; !ok {
				continue
			}
			if _, dup := seen[email]; dup {
				continue
			}
			seen[email] = struct{}{}
			filtered = append(filtered, email)
		}
		if len(filtered) == 0 {
			return agentrpc.GetOnlineResp{Users: []agentrpc.OnlineUserEntry{}}, nil
		}
		targetEmails = filtered
	} else if !xrayapi.IsUnimplementedErr(err) {
		return nil, err
	}

	out := make([]agentrpc.OnlineUserEntry, 0, len(targetEmails))
	ipListUnsupported := false
	for _, email := range targetEmails {
		statName := fmt.Sprintf("user>>>%s>>>online", email)
		if !ipListUnsupported {
			ipMap, err := r.xrayClient.GetStatsOnlineIPList(ctx, statName)
			if err == nil {
				if len(ipMap) > 0 {
					entry := agentrpc.OnlineUserEntry{Email: email, Count: len(ipMap)}
					for ip, ts := range ipMap {
						entry.IPs = append(entry.IPs, agentrpc.OnlineUserIP{IP: ip, LastSeen: ts})
					}
					out = append(out, entry)
				}
				continue
			}
			if xrayapi.IsUnimplementedErr(err) {
				ipListUnsupported = true
			} else {
				return nil, err
			}
		}
		cnt, err := r.xrayClient.GetStatsOnline(ctx, statName)
		if err != nil {
			return nil, err
		}
		if cnt > 0 {
			out = append(out, agentrpc.OnlineUserEntry{Email: email, Count: int(cnt)})
		}
	}
	return agentrpc.GetOnlineResp{Users: out}, nil
}

func (r *Runner) handleGetRuntime(ctx context.Context, _ jsontext.Value) (any, error) {
	ver, note := r.versions.DetectLocalVersion(ctx)
	resp := agentrpc.GetRuntimeResp{
		XrayVersion: ver,
		VersionNote: note,
	}
	if sys, err := r.xrayClient.GetSysStats(ctx); err == nil {
		resp.UptimeSec = sys.UptimeSec
		resp.AllocBytes = sys.AllocBytes
		resp.NumGoroutine = sys.NumGoroutine
	}
	return resp, nil
}
