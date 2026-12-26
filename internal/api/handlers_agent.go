package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"subman/internal/db"
	"subman/internal/pqws"
	"subman/internal/xray"
)

const agentHandshakeTimeout = 15 * time.Second

// handleAgentWS serves the post-quantum E2EE WebSocket endpoint for remote subman-agent nodes.
// Security & stealth guarantees:
//   - Non-GET / non-WebSocket probes return opaque empty 404 (never 405/Allow).
//   - In production (non-dev mode), unconditionally requires a dedicated CF Access Service Token JWT
//     in Cf-Access-Jwt-Assertion verified strictly against agent_cf_access_audience (never accepts
//     human panel cookies, panel AUD, or loopback bypasses). Any failure returns opaque empty 404.
//   - Inside the WebSocket, runs ML-KEM-1024 + X25519 + HKDF-SHA3-256 + AES-256-GCM mutual auth.
func (s *Server) handleAgentWS(w http.ResponseWriter, r *http.Request) {
	// Reject non-WS probes and browser cross-origin WebSocket upgrades (CLI agent sends no Origin).
	if r.Method != http.MethodGet ||
		!strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") ||
		len(r.Header.Values("Origin")) > 0 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if s.store == nil || s.xrayMgr == nil || s.agentIdentity == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	// Layer 1: Dedicated CF Access Service Token verification (strictly fail-closed in production).
	if !s.cfg.DevAuthEnabled() {
		if s.agentVerifier == nil || !s.cfg.AgentCFAuthEnabled() {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// Service Token JWTs are delivered exclusively via Cf-Access-Jwt-Assertion header
		// (never accept browser CF_Authorization cookies on the Agent endpoint).
		rawJWT := strings.TrimSpace(r.Header.Get("Cf-Access-Jwt-Assertion"))
		if rawJWT == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if _, err := s.agentVerifier.VerifyServiceToken(r.Context(), rawJWT, s.cfg.AgentCFClientID); err != nil {
			s.logger.Warn("agent ws cf service token rejected", "remote", r.RemoteAddr, "err", err)
			w.WriteHeader(http.StatusNotFound)
			return
		}
	}

	// Clear http.Server ReadTimeout/WriteTimeout before hijacking the WebSocket connection;
	// otherwise Go's net.Conn deadlines kill every live agent tunnel after 30s in production.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // CLI agent does not send browser Origin; auth is CF Service Token + PQ E2EE
	})
	if err != nil {
		return
	}

	hsCtx, hsCancel := context.WithTimeout(r.Context(), agentHandshakeTimeout)
	res, err := pqws.ServerAcceptOrEnroll(hsCtx, ws, pqws.ServerHandshakeHooks{
		Identity:         s.agentIdentity,
		LookupPending:    s.store.LookupPendingAgent,
		CommitEnrollment: s.store.CommitAgentEnrollment,
		LookupActive:     s.store.LookupActiveAgent,
	})
	hsCancel()
	if err != nil {
		s.logger.Warn("agent pq handshake failed", "remote", r.RemoteAddr, "err", err)
		_ = ws.Close(websocket.StatusPolicyViolation, "")
		return
	}

	if res.Enrolled {
		svName := fmt.Sprintf("server#%d", res.ServerID)
		if sv, err := s.store.GetServer(context.Background(), res.ServerID); err == nil {
			svName = sv.Name
		}
		_ = s.store.AddAuditLog(context.Background(), nil, "agent_enroll", svName, "pq enrollment completed")
		s.events.publishAdmin("agent_enroll", svName)
		_ = ws.Close(websocket.StatusNormalClosure, "enrolled")
		return
	}

	// Sample DisconnectGen BEFORE verifying DB active/enabled state so any concurrent
	// revoke/reset/disable/delete atomically blocks RegisterIfUnchanged.
	gen := s.xrayMgr.AgentHub().DisconnectGen(res.ServerID)
	sv, err := s.store.GetServer(r.Context(), res.ServerID)
	if err != nil || sv.Mode != db.ServerModeAgent || sv.AgentState != db.AgentStateActive {
		_ = res.Conn.Close(websocket.StatusPolicyViolation, "")
		return
	}
	if !sv.Enabled {
		_ = res.Conn.Close(websocket.StatusGoingAway, "server disabled")
		return
	}

	sess := pqws.NewSession(context.Background(), res.Conn)
	defer func() { _ = sess.Close(websocket.StatusNormalClosure, "") }()
	registered, replaced := s.xrayMgr.AgentHub().RegisterIfUnchanged(sv.ID, gen, sess)
	if !registered {
		return
	}
	_ = s.store.TouchAgentConnected(context.Background(), sv.ID, res.Conn.AgentVersion())
	if replaced {
		s.logger.Warn("replaced existing live agent session", "server_id", sv.ID, "server", sv.Name)
		_ = s.store.AddAuditLog(context.Background(), nil, "agent_reconnect", sv.Name, "replaced previous live session")
	} else {
		s.logger.Info("remote agent connected", "server_id", sv.ID, "server", sv.Name, "version", res.Conn.AgentVersion())
	}
	s.events.publishAdmin("agent_online", sv.Name)

	defer func() {
		s.xrayMgr.AgentHub().Unregister(sv.ID, sess)
		s.logger.Info("remote agent disconnected", "server_id", sv.ID, "server", sv.Name)
		s.events.publishAdmin("agent_offline", sv.Name)
	}()

	<-sess.Done()
}

func (s *Server) buildAgentPairingResponse(r *http.Request, sv db.Server, rawEnrollToken []byte) (map[string]any, error) {
	defer pqws.ZeroBytes(rawEnrollToken)
	if s.agentIdentity == nil {
		return nil, errors.New("agent server identity unavailable")
	}
	isHTTPS := true
	if rawProto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); rawProto != "" {
		first, _, _ := strings.Cut(rawProto, ",")
		if strings.EqualFold(strings.TrimSpace(first), "http") {
			isHTTPS = false
		}
	} else if r.TLS == nil && xray.IsLoopbackAddr(r.Host) {
		isHTTPS = false
	}
	wsURL := s.cfg.EffectiveAgentWSURL(r.Host, isHTTPS)

	bundle := pqws.PairingBundle{
		V:              pqws.ProtoVersion,
		URL:            wsURL,
		ServerPubPin:   s.agentIdentity.Pin(),
		AgentID:        sv.AgentID,
		EnrollToken:    base64.RawURLEncoding.EncodeToString(rawEnrollToken),
		CFClientID:     s.cfg.AgentCFClientID,
		CFClientSecret: s.cfg.AgentCFClientSecret,
	}
	encoded, err := pqws.EncodePairingBundle(bundle)
	if err != nil {
		return nil, err
	}

	svList := []db.Server{sv}
	_ = s.store.PopulateServerQuotaStatuses(r.Context(), svList, time.Now())
	if s.xrayMgr != nil {
		s.xrayMgr.PopulateAgentStatuses(svList)
	}
	return map[string]any{
		"server":            svList[0],
		"pairing_bundle":    encoded,
		"server_pub_pin":    bundle.ServerPubPin,
		"enroll_expires_at": sv.EnrollExpiresAt,
		"cf_token_included": bundle.CFClientID != "" && bundle.CFClientSecret != "",
	}, nil
}

func (s *Server) handleAdminResetAgentPairing(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	if !s.cfg.IsSeedAdmin(actor.Email) {
		writeError(w, http.StatusForbidden, "仅种子超管可重置 Agent 配对密钥")
		return
	}
	if s.agentIdentity == nil {
		writeError(w, http.StatusInternalServerError, "服务端 Agent 身份密钥未就绪")
		return
	}
	svID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的服务器 ID")
		return
	}
	// Commit DB revocation & fresh enroll token FIRST, then disconnect any live session
	// so a compromised agent cannot race-reconnect with the old PSK before SQLite commits.
	sv, rawToken, err := s.store.ResetAgentEnrollment(r.Context(), svID, db.DefaultAgentEnrollTTL)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "服务器不存在")
			return
		}
		writeError(w, http.StatusBadRequest, "重置 Agent 配对失败（仅支持 Agent 模式服务器）")
		return
	}
	if s.xrayMgr != nil {
		s.xrayMgr.AgentHub().Disconnect(svID, "pairing reset by seed admin")
	}
	resp, err := s.buildAgentPairingResponse(r, sv, rawToken)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "生成 Agent 配对信息失败")
		return
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "agent_reset_pairing", sv.Name, "agent_id="+sv.AgentID)
	s.events.publishAdmin("agent_reset_pairing", sv.Name)
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAdminRevokeAgent(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	if !s.cfg.IsSeedAdmin(actor.Email) {
		writeError(w, http.StatusForbidden, "仅种子超管可吊销 Agent 凭证")
		return
	}
	svID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的服务器 ID")
		return
	}
	// Commit revocation FIRST, then disconnect so old PSK cannot reconnect during DB write.
	sv, err := s.store.RevokeAgent(r.Context(), svID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "服务器不存在")
			return
		}
		writeError(w, http.StatusBadRequest, "吊销 Agent 失败（仅支持 Agent 模式服务器）")
		return
	}
	if s.xrayMgr != nil {
		s.xrayMgr.AgentHub().Disconnect(svID, "agent revoked by seed admin")
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "agent_revoke", sv.Name, "agent_id="+sv.AgentID)
	s.events.publishAdmin("agent_revoke", sv.Name)
	svList := []db.Server{sv}
	_ = s.store.PopulateServerQuotaStatuses(r.Context(), svList, time.Now())
	if s.xrayMgr != nil {
		s.xrayMgr.PopulateAgentStatuses(svList)
	}
	writeJSON(w, http.StatusOK, map[string]any{"server": svList[0]})
}
