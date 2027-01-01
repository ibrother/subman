package xray

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/coder/websocket"

	"subman/internal/agentrpc"
	"subman/internal/pqws"
)

const (
	agentPingInterval = 25 * time.Second
	agentPingTimeout  = 10 * time.Second
)

var ErrAgentOffline = errors.New("远程 Agent 未在线")

// AgentStatus describes the live connection state of an agent server.
type AgentStatus struct {
	Online       bool
	RTTMs        int64
	AgentVersion string
}

// AgentHub tracks active post-quantum encrypted WebSocket sessions from remote agents,
// runs keepalive pings, and routes inbound Agent events (e.g. Xray restarts) to xray.Manager.
type AgentHub struct {
	logger *slog.Logger

	mu            sync.RWMutex
	closed        bool
	sessions      map[int64]*pqws.Session
	disconnectGen map[int64]uint64
	wg            sync.WaitGroup

	cbMu        sync.RWMutex
	onEvent     func(serverID int64, method string, payload jsontext.Value)
	onConnState func(serverID int64, online bool)
}

func NewAgentHub(logger *slog.Logger) *AgentHub {
	if logger == nil {
		logger = slog.Default()
	}
	return &AgentHub{
		logger:        logger,
		sessions:      make(map[int64]*pqws.Session),
		disconnectGen: make(map[int64]uint64),
	}
}

func (h *AgentHub) SetCallbacks(
	onEvent func(serverID int64, method string, payload jsontext.Value),
	onConnState func(serverID int64, online bool),
) {
	h.cbMu.Lock()
	h.onEvent = onEvent
	h.onConnState = onConnState
	h.cbMu.Unlock()
}

// DisconnectGen returns the current disconnect generation counter for serverID.
// Callers read this BEFORE verifying DB active/enabled state and pass it to RegisterIfUnchanged
// so a concurrent revoke/disable/delete cannot race with session registration.
func (h *AgentHub) DisconnectGen(serverID int64) uint64 {
	h.mu.RLock()
	gen := h.disconnectGen[serverID]
	h.mu.RUnlock()
	return gen
}

// Register attaches an authenticated Session unconditionally (unless the hub is closed).
func (h *AgentHub) Register(serverID int64, sess *pqws.Session) (replaced bool) {
	_, replaced = h.RegisterIfUnchanged(serverID, h.DisconnectGen(serverID), sess)
	return replaced
}

// RegisterIfUnchanged atomically attaches sess only if the hub is open and no Disconnect
// occurred for serverID since expectedGen was sampled.
func (h *AgentHub) RegisterIfUnchanged(serverID int64, expectedGen uint64, sess *pqws.Session) (registered, replaced bool) {
	sess.OnEvent(func(_ context.Context, method string, payload jsontext.Value) {
		h.cbMu.RLock()
		cb := h.onEvent
		h.cbMu.RUnlock()
		if cb != nil {
			cb(serverID, method, payload)
		}
	})

	h.mu.Lock()
	if h.closed || h.disconnectGen[serverID] != expectedGen {
		h.mu.Unlock()
		_ = sess.Close(websocket.StatusGoingAway, "stale or shutting down")
		return false, false
	}
	old := h.sessions[serverID]
	h.sessions[serverID] = sess
	// Start the new session's reader BEFORE launching pingLoop or closing any stale half-open
	// session so reconnects never stall 5-10s waiting on old.Close().
	sess.Start()
	h.wg.Go(func() { h.pingLoop(serverID, sess) })
	if old != nil && old != sess {
		replaced = true
		h.wg.Go(func() { _ = old.Close(websocket.StatusGoingAway, "replaced by new session") })
	}
	h.mu.Unlock()

	h.cbMu.RLock()
	connCB := h.onConnState
	h.cbMu.RUnlock()
	if connCB != nil {
		connCB(serverID, true)
	}
	return true, replaced
}

// Unregister removes sess if it is still the active session for serverID.
func (h *AgentHub) Unregister(serverID int64, sess *pqws.Session) {
	h.mu.Lock()
	removed := false
	if h.sessions[serverID] == sess {
		delete(h.sessions, serverID)
		removed = true
	}
	closed := h.closed
	h.mu.Unlock()

	if removed && !closed {
		h.cbMu.RLock()
		connCB := h.onConnState
		h.cbMu.RUnlock()
		if connCB != nil {
			connCB(serverID, false)
		}
	}
}

// Disconnect forcefully terminates the live session for serverID and advances disconnectGen
// to block any concurrent in-flight handshake from registering a stale session.
func (h *AgentHub) Disconnect(serverID int64, reason string) {
	h.mu.Lock()
	h.disconnectGen[serverID]++
	sess := h.sessions[serverID]
	delete(h.sessions, serverID)
	closed := h.closed
	h.mu.Unlock()

	if sess != nil {
		_ = sess.Close(websocket.StatusNormalClosure, reason)
		if !closed {
			h.cbMu.RLock()
			connCB := h.onConnState
			h.cbMu.RUnlock()
			if connCB != nil {
				connCB(serverID, false)
			}
		}
	}
}

// Get returns the active Session for serverID, if online.
func (h *AgentHub) Get(serverID int64) (*pqws.Session, bool) {
	h.mu.RLock()
	sess, ok := h.sessions[serverID]
	h.mu.RUnlock()
	return sess, ok
}

// Status returns the live online status, RTT, and version for serverID.
func (h *AgentHub) Status(serverID int64) AgentStatus {
	h.mu.RLock()
	sess, ok := h.sessions[serverID]
	h.mu.RUnlock()
	if !ok || sess == nil {
		return AgentStatus{}
	}
	return AgentStatus{
		Online:       true,
		RTTMs:        sess.RTTMs(),
		AgentVersion: sess.AgentVersion(),
	}
}

// CloseAll terminates all active agent sessions cleanly during server shutdown
// and waits for all keepalive ping loops to exit.
func (h *AgentHub) CloseAll() {
	h.mu.Lock()
	h.closed = true
	all := make([]*pqws.Session, 0, len(h.sessions))
	for id, sess := range h.sessions {
		h.disconnectGen[id]++
		all = append(all, sess)
		delete(h.sessions, id)
	}
	h.mu.Unlock()
	for _, sess := range all {
		_ = sess.Close(websocket.StatusGoingAway, "server shutting down")
	}
	h.wg.Wait()
}

func (h *AgentHub) pingLoop(serverID int64, sess *pqws.Session) {
	// Immediate initial ping to populate RTT quickly.
	initCtx, initCancel := context.WithTimeout(context.Background(), agentPingTimeout)
	_, _ = sess.Ping(initCtx)
	initCancel()

	ticker := time.NewTicker(agentPingInterval)
	defer ticker.Stop()

	for {
		select {
		case <-sess.Done():
			return
		case <-ticker.C:
			pCtx, pCancel := context.WithTimeout(context.Background(), agentPingTimeout)
			_, err := sess.Ping(pCtx)
			pCancel()
			if err != nil {
				h.logger.Warn("agent keepalive ping failed, closing session", "server_id", serverID, "err", err)
				_ = sess.Close(websocket.StatusGoingAway, "ping timeout")
				return
			}
		}
	}
}

// AgentRPC helpers on AgentHub:

func (h *AgentHub) call(ctx context.Context, serverID int64, method string, req, resp any) error {
	sess, ok := h.Get(serverID)
	if !ok {
		return ErrAgentOffline
	}
	callCtx := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}
	return sess.Call(callCtx, method, req, resp)
}

// Executor returns an agentrpc.Executor that dispatches semantic Xray operations
// over the active PQ-encrypted WebSocket session for serverID.
func (h *AgentHub) Executor(serverID int64) agentrpc.Executor {
	return agentServerExecutor{hub: h, serverID: serverID}
}

type agentServerExecutor struct {
	hub      *AgentHub
	serverID int64
}

var _ agentrpc.Executor = agentServerExecutor{}

func (e agentServerExecutor) ListInbounds(ctx context.Context) ([]InboundInfo, error) {
	var resp agentrpc.ListInboundsResp
	if err := e.hub.call(ctx, e.serverID, agentrpc.MethodListInbounds, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Inbounds, nil
}

func (e agentServerExecutor) SyncServer(ctx context.Context, req agentrpc.SyncServerReq) (agentrpc.SyncServerResp, error) {
	var resp agentrpc.SyncServerResp
	err := e.hub.call(ctx, e.serverID, agentrpc.MethodSyncServer, req, &resp)
	return resp, err
}

func (e agentServerExecutor) SyncUser(ctx context.Context, req agentrpc.SyncUserReq) (agentrpc.SyncUserResp, error) {
	var resp agentrpc.SyncUserResp
	err := e.hub.call(ctx, e.serverID, agentrpc.MethodSyncUser, req, &resp)
	return resp, err
}

func (e agentServerExecutor) CollectStats(ctx context.Context, reset bool) ([]StatEntry, error) {
	var resp agentrpc.CollectStatsResp
	if err := e.hub.call(ctx, e.serverID, agentrpc.MethodCollectStats, agentrpc.CollectStatsReq{Reset: reset}, &resp); err != nil {
		return nil, err
	}
	return resp.Entries, nil
}

func (e agentServerExecutor) GetOnline(ctx context.Context, userEmails []string) ([]agentrpc.OnlineUserEntry, error) {
	var resp agentrpc.GetOnlineResp
	if err := e.hub.call(ctx, e.serverID, agentrpc.MethodGetOnline, agentrpc.GetOnlineReq{UserEmails: userEmails}, &resp); err != nil {
		return nil, err
	}
	return resp.Users, nil
}

func (e agentServerExecutor) GetRuntime(ctx context.Context) (agentrpc.GetRuntimeResp, error) {
	var resp agentrpc.GetRuntimeResp
	err := e.hub.call(ctx, e.serverID, agentrpc.MethodGetRuntime, nil, &resp)
	return resp, err
}
