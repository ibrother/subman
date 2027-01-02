package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	json "encoding/json/v2"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"path"
	"runtime"
	"strconv"
	"strings"
	"time"

	"subman/internal/auth"
	"subman/internal/config"
	"subman/internal/crypto"
	"subman/internal/db"
	"subman/internal/pqws"
	"subman/internal/xray"
)

type BuildInfo struct {
	Version   string
	Commit    string
	GoVersion string
	GitHubURL string
}

type Server struct {
	cfg           config.Config
	store         *db.Store
	xrayMgr       *xray.Manager
	verifier      *auth.Verifier
	subVerifier   *auth.Verifier
	agentVerifier *auth.Verifier
	agentIdentity *pqws.ServerIdentity
	agentLimiter  *agentHandshakeLimiter
	agentNonces   *pqws.NonceCache
	onlineHub     *onlineHub
	events        *eventBus
	subETagKey    []byte
	webFS         fs.FS
	build         BuildInfo
	logger        *slog.Logger
}

func NewServer(cfg config.Config, store *db.Store, xrayMgr *xray.Manager, webFS fs.FS, build BuildInfo, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	if strings.TrimSpace(build.Version) == "" {
		build.Version = "dev"
	}
	if strings.TrimSpace(build.GoVersion) == "" {
		build.GoVersion = runtime.Version()
	}
	if strings.TrimSpace(build.GitHubURL) == "" {
		build.GitHubURL = "https://github.com/ibrother/subman"
	}
	if !cfg.DevAuthEnabled() && strings.TrimSpace(cfg.BaseURL) == "" {
		logger.Warn("base_url is not configured; falling back to request Host header for subscription URLs")
	}
	var verifier *auth.Verifier
	var subVerifier *auth.Verifier
	var agentVerifier *auth.Verifier
	if !cfg.DevAuthEnabled() {
		verifier = auth.NewCFAccessVerifier(cfg.CFAccessTeamDomain, cfg.CFAccessAudience)
		if cfg.SubCFServiceTokenEnabled() {
			subAud := cfg.EffectiveSubCFAudience()
			if subAud == cfg.CFAccessAudience {
				subVerifier = verifier
			} else {
				subVerifier = auth.NewCFAccessVerifier(cfg.CFAccessTeamDomain, subAud)
			}
		}
		if cfg.AgentCFAuthEnabled() {
			// Dedicated verifier strictly bound to agent_cf_access_audience (never shared with panel AUD).
			agentVerifier = auth.NewCFAccessVerifier(cfg.CFAccessTeamDomain, cfg.AgentCFAccessAudience)
		}
	}
	var agentIdentity *pqws.ServerIdentity
	if store != nil {
		if id, err := store.GetOrCreateAgentServerIdentity(context.Background()); err == nil {
			agentIdentity = id
		} else {
			logger.Warn("load persisted agent PQ server identity failed, generating ephemeral identity", "err", err)
		}
	}
	if agentIdentity == nil {
		if id, err := pqws.GenerateServerIdentity(); err == nil {
			agentIdentity = id
		}
	}
	fetchOnline := func(ctx context.Context) xray.OnlineSnapshot {
		if xrayMgr == nil {
			return xray.OnlineSnapshot{Timestamp: time.Now().UTC(), Users: []xray.OnlineUser{}}
		}
		return xrayMgr.GetOnlineSnapshot(ctx)
	}
	events := newEventBus()
	var subETagKey []byte
	if store != nil {
		if k, err := store.GetOrCreateSecret(context.Background(), "sub_etag_hmac_key", 32); err == nil {
			subETagKey = k
		} else {
			logger.Warn("load persisted sub etag hmac key failed, using ephemeral key", "err", err)
		}
	}
	if len(subETagKey) == 0 {
		subETagKey = make([]byte, 32)
		_, _ = rand.Read(subETagKey)
	}
	srv := &Server{
		cfg:           cfg,
		store:         store,
		xrayMgr:       xrayMgr,
		verifier:      verifier,
		subVerifier:   subVerifier,
		agentVerifier: agentVerifier,
		agentIdentity: agentIdentity,
		agentLimiter:  newAgentHandshakeLimiter(agentLimiterWindow, agentLimiterMaxPerIP, agentMaxPerIPHandshake, agentMaxConcurrentHandshake),
		agentNonces:   pqws.NewNonceCache(4096, 10*time.Minute),
		onlineHub:     newOnlineHub(fetchOnline, onlinePollInterval),
		events:        events,
		subETagKey:    subETagKey,
		webFS:         webFS,
		build:         build,
		logger:        logger,
	}
	if xrayMgr != nil {
		xrayMgr.SetEventCallbacks(
			func(_ xray.SyncReport) {
				events.publishAdmin("xray_sync", "")
			},
			func(delta xray.StatsDeltaSummary) {
				srv.publishStatsCollected(context.Background(), delta, "")
			},
		)
	}
	return srv
}

// publishStatsCollected notifies admins, users with personal traffic deltas, and any other
// connected users sharing a quota-configured server whose inbound traffic changed (deduplicated).
func (s *Server) publishStatsCollected(ctx context.Context, delta xray.StatsDeltaSummary, adminTarget string) {
	if s.events == nil || !delta.AnyDelta {
		return
	}
	s.events.publishAdmin("stats_collected", adminTarget)

	notified := make(map[int64]struct{}, len(delta.UserIDs))
	for _, uid := range delta.UserIDs {
		if uid <= 0 {
			continue
		}
		if _, dup := notified[uid]; dup {
			continue
		}
		notified[uid] = struct{}{}
		s.events.publishUser(uid, "stats_collected")
	}

	if s.store == nil || len(delta.ServerIDs) == 0 {
		return
	}
	active := s.events.activeUserIDs()
	if len(active) == 0 {
		return
	}
	remaining := make([]int64, 0, len(active))
	for _, uid := range active {
		if _, done := notified[uid]; !done {
			remaining = append(remaining, uid)
		}
	}
	if len(remaining) == 0 {
		return
	}

	qCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	affected, err := s.store.ListUserIDsAccessingQuotaServers(qCtx, delta.ServerIDs, remaining)
	cancel()
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("resolve quota-server SSE subscribers failed", "err", err)
		}
		return
	}
	for _, uid := range affected {
		if _, done := notified[uid]; done {
			continue
		}
		notified[uid] = struct{}{}
		s.events.publishUser(uid, "stats_collected")
	}
}

// Close stops background stream hubs so graceful HTTP server shutdown finishes promptly.
func (s *Server) Close() {
	if s.onlineHub != nil {
		s.onlineHub.close()
	}
	if s.events != nil {
		s.events.close()
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Loopback-only healthcheck for local systemd / Docker probes.
	// Registered method-agnostically so wrong methods from external/proxied callers still get opaque 404 (never 405 + Allow).
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackRemote(r.RemoteAddr) || isProxiedRequest(r) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	// Subscription endpoint (CF Access Service Token or Bypass + high-entropy token + multi-device PQ ciphertext).
	// Registered method-agnostically so non-GET/HEAD probes receive opaque empty 404 (never 405 + Allow).
	mux.HandleFunc("/sub/{token}", s.handleSubscription)

	// Remote Agent post-quantum E2EE WebSocket endpoint (dedicated CF Access Service Token + ML-KEM-1024).
	// Registered method-agnostically so unauthorized probes always receive opaque empty 404.
	mux.HandleFunc("/agent/ws", s.handleAgentWS)

	// Loopback-only internal hook for systemd ExecStartPost zero-delay replay.
	// Registered method-agnostically so external/proxied probes never receive 405 + Allow.
	mux.HandleFunc("/internal/resync", s.handleInternalResync)

	// User self-service API.
	mux.Handle("GET /api/me", s.requireUser(s.handleGetMe))
	mux.Handle("GET /api/me/stream", s.requireUser(s.handleUserStream))
	mux.Handle("POST /api/me/uuid/reset", s.requireUser(s.handleResetMyUUID))
	mux.Handle("POST /api/me/sub-token/reset", s.requireUser(s.handleResetMySubToken))
	mux.Handle("POST /api/me/keys", s.requireUser(s.handleAddMyKey))
	mux.Handle("DELETE /api/me/keys/{id}", s.requireUser(s.handleDeleteMyKey))

	// Admin API.
	mux.Handle("GET /api/admin/overview", s.requireAdmin(s.handleAdminOverview))
	mux.Handle("GET /api/admin/online", s.requireAdmin(s.handleAdminOnline))
	mux.Handle("GET /api/admin/online/stream", s.requireAdmin(s.handleAdminOnlineStream))
	mux.Handle("POST /api/admin/users/{id}/toggle", s.requireAdmin(s.handleAdminToggleUser))
	mux.Handle("DELETE /api/admin/users/{id}", s.requireAdmin(s.handleAdminDeleteUser))
	mux.Handle("POST /api/admin/users/{id}/role", s.requireAdmin(s.handleAdminSetUserRole))
	mux.Handle("POST /api/admin/users/{id}/reset-uuid", s.requireAdmin(s.handleAdminResetUserUUID))
	mux.Handle("POST /api/admin/users/{id}/reset-sub-token", s.requireAdmin(s.handleAdminResetUserSubToken))
	mux.Handle("PUT /api/admin/users/{id}/nodes", s.requireAdmin(s.handleAdminSetUserNodes))
	mux.Handle("DELETE /api/admin/users/{id}/grace-inbounds", s.requireAdmin(s.handleAdminClearUserGraceInbounds))
	mux.Handle("POST /api/admin/nodes", s.requireAdmin(s.handleAdminCreateNode))
	mux.Handle("PUT /api/admin/nodes/{id}", s.requireAdmin(s.handleAdminUpdateNode))
	mux.Handle("DELETE /api/admin/nodes/{id}", s.requireAdmin(s.handleAdminDeleteNode))
	mux.Handle("POST /api/admin/nodes/{id}/bind-all-users", s.requireAdmin(s.handleAdminBindAllUsersToNode))
	mux.Handle("POST /api/admin/nodes/{id}/unbind-users", s.requireAdmin(s.handleAdminUnbindUsersFromNode))
	mux.Handle("POST /api/admin/servers", s.requireAdmin(s.handleAdminCreateServer))
	mux.Handle("PUT /api/admin/servers/{id}", s.requireAdmin(s.handleAdminUpdateServer))
	mux.Handle("PUT /api/admin/servers/{id}/quota", s.requireAdmin(s.handleAdminUpdateServerQuota))
	mux.Handle("POST /api/admin/servers/{id}/quota/calibrate", s.requireAdmin(s.handleAdminCalibrateServerQuota))
	mux.Handle("POST /api/admin/servers/{id}/agent/reset-pairing", s.requireAdmin(s.handleAdminResetAgentPairing))
	mux.Handle("POST /api/admin/servers/{id}/agent/revoke", s.requireAdmin(s.handleAdminRevokeAgent))
	mux.Handle("DELETE /api/admin/servers/{id}", s.requireAdmin(s.handleAdminDeleteServer))
	mux.Handle("PUT /api/admin/inbounds/{id}", s.requireAdmin(s.handleAdminUpdateInbound))
	mux.Handle("DELETE /api/admin/inbounds/{id}", s.requireAdmin(s.handleAdminDeleteInbound))
	mux.Handle("POST /api/admin/xray/sync", s.requireAdmin(s.handleAdminXraySync))

	// Frontend SPA (embedded web/dist).
	mux.Handle("/", s.spaHandler())

	csrf := http.NewCrossOriginProtection()
	csrf.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusForbidden, "跨站请求被拒绝")
	}))
	csrfProtected := csrf.Handler(mux)

	gated := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cleanPath := path.Clean("/" + r.URL.Path)
		// Non-cookie endpoints: bypass CSRF so external cross-origin probes
		// receive opaque empty 404 instead of revealing a 403 JSON CSRF error.
		if strings.HasPrefix(cleanPath, "/sub/") || cleanPath == "/sub" ||
			strings.HasPrefix(cleanPath, "/agent/") || cleanPath == "/agent" {
			mux.ServeHTTP(w, r)
			return
		}
		// Loopback-only operational endpoints: fail closed with opaque empty 404 before
		// CSRF checks so external/proxied probes never observe a 403 JSON response.
		if cleanPath == "/healthz" || cleanPath == "/internal/resync" {
			if !isLoopbackRemote(r.RemoteAddr) || isProxiedRequest(r) {
				w.WriteHeader(http.StatusNotFound)
				return
			}
		}
		csrfProtected.ServeHTTP(w, r)
	})

	return s.securityHeadersMiddleware(s.loggingMiddleware(gated))
}

type ctxKey string

const (
	ctxUserKey     ctxKey = "user"
	ctxTokenExpKey ctxKey = "token_exp"
)

func userFromContext(ctx context.Context) db.User {
	u, _ := ctx.Value(ctxUserKey).(db.User)
	return u
}

func tokenExpFromContext(ctx context.Context) time.Time {
	t, _ := ctx.Value(ctxTokenExpKey).(time.Time)
	return t
}

func (s *Server) authenticateEmail(r *http.Request) (string, time.Time, error) {
	if s.cfg.DevAuthEnabled() {
		if override := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Dev-User-Email"))); override != "" {
			return override, time.Time{}, nil
		}
		return s.cfg.DevAuthEmail, time.Time{}, nil
	}
	rawToken := auth.ExtractTokenFromRequest(r)
	if rawToken == "" {
		return "", time.Time{}, auth.ErrMissingToken
	}
	return s.verifier.VerifyTokenWithExpiry(r.Context(), rawToken)
}

func (s *Server) requireUser(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		email, tokenExp, err := s.authenticateEmail(r)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "未通过身份认证（需要有效的 Cloudflare Access JWT）")
			return
		}

		isSeedAdmin := s.cfg.IsSeedAdmin(email)
		user, created, err := s.store.GetOrProvisionUserWith(r.Context(), email, isSeedAdmin, func() (string, string, error) {
			tok, tokErr := crypto.GenerateSubToken()
			if tokErr != nil {
				return "", "", tokErr
			}
			return crypto.GenerateUUID(), tok, nil
		})
		if err != nil {
			s.logger.Error("provision user failed", "email", email, "err", err)
			writeError(w, http.StatusInternalServerError, "加载用户账号失败")
			return
		}

		if created {
			boundNodeIDs, bindErr := s.store.AutoBindNewUserNodes(r.Context(), user.ID)
			if bindErr != nil {
				s.logger.Warn("auto-bind new user nodes failed", "user_id", user.ID, "err", bindErr)
			}
			s.logger.Info("jit provisioned user", "user_id", user.ID, "email", user.Email, "role", user.Role, "auto_nodes", len(boundNodeIDs))
			_ = s.store.AddAuditLog(r.Context(), &user.ID, "jit_register", user.Email, "role="+user.Role+" auto_nodes="+strconv.Itoa(len(boundNodeIDs)))
			if s.xrayMgr != nil {
				if syncErr := s.xrayMgr.SyncUser(r.Context(), user, false); syncErr != nil {
					s.logger.Warn("jit user immediate xray sync failed (will reconcile)", "user_id", user.ID, "err", syncErr)
				}
			}
			s.events.publishAdmin("jit_register", user.Email)
		}

		if !user.Enabled {
			writeError(w, http.StatusForbidden, "账号已被管理员禁用，请联系管理员")
			return
		}

		ctx := context.WithValue(r.Context(), ctxUserKey, user)
		if !tokenExp.IsZero() {
			ctx = context.WithValue(ctx, ctxTokenExpKey, tokenExp)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.Handler {
	return s.requireUser(func(w http.ResponseWriter, r *http.Request) {
		user := userFromContext(r.Context())
		if user.Role != "admin" {
			writeError(w, http.StatusForbidden, "仅管理员可访问此接口")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleInternalResync(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRemote(r.RemoteAddr) || isProxiedRequest(r) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.cfg.InternalResyncSecret != "" {
		provided := r.Header.Get("X-Internal-Secret")
		if subtle.ConstantTimeCompare([]byte(provided), []byte(s.cfg.InternalResyncSecret)) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
	}
	if s.xrayMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "Xray 同步器未启用")
		return
	}
	s.xrayMgr.ResetConnections(r.Context())
	rep := s.xrayMgr.SyncAll(r.Context())
	_ = s.store.AddAuditLog(r.Context(), nil, "xray_resync", "internal_hook", "triggered via loopback hook")
	s.events.publishAdmin("xray_resync", "internal_hook")
	writeJSON(w, http.StatusOK, rep)
}

func isProxiedRequest(r *http.Request) bool {
	for _, h := range []string{
		"CF-Connecting-IP",
		"Cf-Ray",
		"Cf-Access-Jwt-Assertion",
		"CF-Visitor",
		"CF-IPCountry",
		"CDN-Loop",
		"True-Client-IP",
		"X-Forwarded-For",
		"X-Forwarded-Proto",
		"X-Forwarded-Host",
		"X-Forwarded-Port",
		"X-Real-IP",
		"Forwarded",
		"Via",
	} {
		if len(r.Header.Values(h)) > 0 {
			return true
		}
	}
	return false
}

func (s *Server) spaHandler() http.Handler {
	if s.webFS == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		})
	}
	fileServer := http.FileServer(http.FS(s.webFS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cleanPath := path.Clean("/" + r.URL.Path)
		if strings.HasPrefix(cleanPath, "/api/") || cleanPath == "/api" ||
			strings.HasPrefix(cleanPath, "/sub/") || cleanPath == "/sub" ||
			strings.HasPrefix(cleanPath, "/agent/") || cleanPath == "/agent" ||
			strings.HasPrefix(cleanPath, "/internal/") || cleanPath == "/internal" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		clean := strings.TrimPrefix(cleanPath, "/")
		if clean == "" || clean == "." {
			clean = "index.html"
		}
		if f, err := s.webFS.Open(clean); err == nil {
			info, statErr := f.Stat()
			_ = f.Close()
			if statErr == nil && !info.IsDir() {
				if strings.HasPrefix(clean, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					w.Header().Set("Cache-Control", "no-cache")
				}
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		// Never serve directory listings or SPA HTML fallback for missing /assets/* files.
		if strings.HasPrefix(clean, "assets/") || clean == "assets" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// Fallback to index.html for client-side routes.
		data, err := fs.ReadFile(s.webFS, "index.html")
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	})
}

func (s *Server) publicBaseURL(r *http.Request) string {
	if s.cfg.BaseURL != "" {
		return s.cfg.BaseURL
	}
	scheme := "https"
	if proto := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))); proto == "http" || proto == "https" {
		scheme = proto
	} else if r.TLS == nil && xray.IsLoopbackAddr(r.Host) {
		scheme = "http"
	}
	return scheme + "://" + r.Host
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Unwrap() http.ResponseWriter {
	return sr.ResponseWriter
}

func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)

		logPath := path.Clean("/" + r.URL.Path)
		if strings.HasPrefix(logPath, "/sub/") || logPath == "/sub" {
			logPath = "/sub/[redacted]"
		}
		s.logger.Info("http",
			"method", r.Method,
			"path", logPath,
			"status", rec.status,
			"dur_ms", time.Since(start).Milliseconds(),
		)
	})
}

func (s *Server) securityHeadersMiddleware(next http.Handler) http.Handler {
	const csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Content-Security-Policy", csp)
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.MarshalWrite(w, payload)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func decodeJSON(r *http.Request, dst any) error {
	return json.UnmarshalRead(http.MaxBytesReader(nil, r.Body, 1<<20), dst, json.RejectUnknownMembers(true))
}

func parsePathID(r *http.Request) (int64, error) {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("invalid id")
	}
	return id, nil
}

// parseTZOffsetMinutes parses ?tz_offset=<minutes east of UTC> (e.g. 480 for UTC+8, -300 for UTC-5).
// Missing or out-of-range values fall back to 0 (UTC).
func parseTZOffsetMinutes(r *http.Request) int {
	raw := strings.TrimSpace(r.URL.Query().Get("tz_offset"))
	if raw == "" {
		return 0
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0
	}
	return db.ClampTZOffsetMinutes(v)
}

func isLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}
