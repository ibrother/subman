package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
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
	"subman/internal/xray"
)

type BuildInfo struct {
	Version   string
	Commit    string
	GoVersion string
	GitHubURL string
}

type Server struct {
	cfg         config.Config
	store       *db.Store
	xrayMgr     *xray.Manager
	verifier    *auth.Verifier
	subVerifier *auth.Verifier
	onlineHub   *onlineHub
	events      *eventBus
	subETagKey  []byte
	webFS       fs.FS
	build       BuildInfo
	logger      *slog.Logger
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
	var verifier *auth.Verifier
	var subVerifier *auth.Verifier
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
	}
	fetchOnline := func(ctx context.Context) xray.OnlineSnapshot {
		if xrayMgr == nil {
			return xray.OnlineSnapshot{Timestamp: time.Now().UTC(), Users: []xray.OnlineUser{}}
		}
		return xrayMgr.GetOnlineSnapshot(ctx)
	}
	events := newEventBus()
	if xrayMgr != nil {
		xrayMgr.SetEventCallbacks(
			func(_ xray.SyncReport) {
				events.publishAdminAndAllUsers("xray_sync", "")
			},
			func(changedUserIDs []int64) {
				events.publishAdmin("stats_collected", "")
				for _, uid := range changedUserIDs {
					events.publishUser(uid, "stats_collected")
				}
			},
		)
	}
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
	return &Server{
		cfg:         cfg,
		store:       store,
		xrayMgr:     xrayMgr,
		verifier:    verifier,
		subVerifier: subVerifier,
		onlineHub:   newOnlineHub(fetchOnline, onlinePollInterval),
		events:      events,
		subETagKey:  subETagKey,
		webFS:       webFS,
		build:       build,
		logger:      logger,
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

	// Loopback-only healthcheck for local systemd / Docker probes (opaque 404 for proxied/non-loopback traffic).
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackRemote(r.RemoteAddr) || isProxiedRequest(r) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	// Subscription endpoint (CF Access Service Token or Bypass + high-entropy token + multi-device PQ ciphertext).
	mux.HandleFunc("GET /sub/{token}", s.handleSubscription)

	// Loopback-only internal hook for systemd ExecStartPost zero-delay replay.
	mux.HandleFunc("POST /internal/resync", s.handleInternalResync)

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
	mux.Handle("PUT /api/admin/users/{id}/inbounds", s.requireAdmin(s.handleAdminSetUserInbounds))
	mux.Handle("POST /api/admin/nodes", s.requireAdmin(s.handleAdminCreateNode))
	mux.Handle("PUT /api/admin/nodes/{id}", s.requireAdmin(s.handleAdminUpdateNode))
	mux.Handle("DELETE /api/admin/nodes/{id}", s.requireAdmin(s.handleAdminDeleteNode))
	mux.Handle("POST /api/admin/servers", s.requireAdmin(s.handleAdminCreateServer))
	mux.Handle("PUT /api/admin/servers/{id}", s.requireAdmin(s.handleAdminUpdateServer))
	mux.Handle("DELETE /api/admin/servers/{id}", s.requireAdmin(s.handleAdminDeleteServer))
	mux.Handle("PUT /api/admin/inbounds/{id}", s.requireAdmin(s.handleAdminUpdateInbound))
	mux.Handle("DELETE /api/admin/inbounds/{id}", s.requireAdmin(s.handleAdminDeleteInbound))
	mux.Handle("POST /api/admin/inbounds/{id}/bind-all-users", s.requireAdmin(s.handleAdminBindAllUsersToInbound))
	mux.Handle("POST /api/admin/xray/sync", s.requireAdmin(s.handleAdminXraySync))

	// Frontend SPA (embedded web/dist).
	mux.Handle("/", s.spaHandler())

	csrf := http.NewCrossOriginProtection()
	csrf.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusForbidden, "跨站请求被拒绝")
	}))

	return s.securityHeadersMiddleware(s.loggingMiddleware(csrf.Handler(mux)))
}

type ctxKey string

const ctxUserKey ctxKey = "user"

func userFromContext(ctx context.Context) db.User {
	u, _ := ctx.Value(ctxUserKey).(db.User)
	return u
}

func (s *Server) authenticateEmail(r *http.Request) (string, error) {
	if s.cfg.DevAuthEnabled() {
		if override := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Dev-User-Email"))); override != "" {
			return override, nil
		}
		return s.cfg.DevAuthEmail, nil
	}
	rawToken := auth.ExtractTokenFromRequest(r)
	if rawToken == "" {
		return "", auth.ErrMissingToken
	}
	return s.verifier.VerifyToken(r.Context(), rawToken)
}

func (s *Server) requireUser(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		email, err := s.authenticateEmail(r)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "未通过身份认证（需要有效的 Cloudflare Access JWT）")
			return
		}

		isSeedAdmin := s.cfg.IsSeedAdmin(email)
		newUUID := crypto.GenerateUUID()
		newTok, err := crypto.GenerateSubToken()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "无法生成订阅凭据")
			return
		}

		user, created, err := s.store.GetOrProvisionUser(r.Context(), email, isSeedAdmin, newUUID, newTok)
		if err != nil {
			s.logger.Error("provision user failed", "email", email, "err", err)
			writeError(w, http.StatusInternalServerError, "加载用户账号失败")
			return
		}

		if created {
			boundIDs, bindErr := s.store.AutoBindNewUserInbounds(r.Context(), user.ID)
			if bindErr != nil {
				s.logger.Warn("auto-bind new user inbounds failed", "user_id", user.ID, "err", bindErr)
			}
			s.logger.Info("jit provisioned user", "user_id", user.ID, "email", user.Email, "role", user.Role, "auto_inbounds", len(boundIDs))
			_ = s.store.AddAuditLog(r.Context(), &user.ID, "jit_register", user.Email, "role="+user.Role+" auto_inbounds="+strconv.Itoa(len(boundIDs)))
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
	if s.cfg.InternalResyncSecret != "" {
		provided := r.Header.Get("X-Internal-Secret")
		if subtle.ConstantTimeCompare([]byte(provided), []byte(s.cfg.InternalResyncSecret)) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
	}
	rep := s.xrayMgr.SyncAll(r.Context())
	_ = s.store.AddAuditLog(r.Context(), nil, "xray_resync", "internal_hook", "triggered via loopback hook")
	s.events.publishAdminAndAllUsers("xray_resync", "internal_hook")
	writeJSON(w, http.StatusOK, rep)
}

func isProxiedRequest(r *http.Request) bool {
	return strings.TrimSpace(r.Header.Get("CF-Connecting-IP")) != "" ||
		strings.TrimSpace(r.Header.Get("Cf-Ray")) != "" ||
		strings.TrimSpace(r.Header.Get("Cf-Access-Jwt-Assertion")) != "" ||
		strings.TrimSpace(r.Header.Get("X-Forwarded-For")) != ""
}

func (s *Server) spaHandler() http.Handler {
	if s.webFS == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		})
	}
	fileServer := http.FileServer(http.FS(s.webFS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/sub/") || strings.HasPrefix(r.URL.Path, "/internal/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		clean := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if clean == "" || clean == "." {
			clean = "index.html"
		}
		if f, err := s.webFS.Open(clean); err == nil {
			_ = f.Close()
			if strings.HasPrefix(clean, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			fileServer.ServeHTTP(w, r)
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
	if proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); proto != "" {
		scheme = proto
	} else if r.TLS == nil && (strings.HasPrefix(r.Host, "127.0.0.1") || strings.HasPrefix(r.Host, "localhost")) {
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

		logPath := r.URL.Path
		if strings.HasPrefix(logPath, "/sub/") {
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
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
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
