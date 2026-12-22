package api

import (
	"context"
	json "encoding/json/v2"
	"net/http"
	"sync"
	"time"

	"subman/internal/xray"
)

const (
	onlinePollInterval      = 3 * time.Second
	onlineKeepaliveInterval = 25 * time.Second
)

// onlineHub shares a single on-demand Xray online poller across all active admin SSE subscribers.
// When subscriber count drops to 0, polling stops completely (0 CPU / 0 gRPC calls).
type onlineHub struct {
	fetch    func(context.Context) xray.OnlineSnapshot
	interval time.Duration

	mu       sync.Mutex
	subs     map[chan []byte]struct{}
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	closed   bool
	lastJSON []byte
	lastSig  string
	lastAt   time.Time
}

func newOnlineHub(fetch func(context.Context) xray.OnlineSnapshot, interval time.Duration) *onlineHub {
	if interval <= 0 {
		interval = onlinePollInterval
	}
	return &onlineHub{
		fetch:    fetch,
		interval: interval,
		subs:     make(map[chan []byte]struct{}),
	}
}

func (h *onlineHub) subscribe() (ch chan []byte, initial []byte, unsubscribe func()) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		closedCh := make(chan []byte)
		close(closedCh)
		return closedCh, nil, func() {}
	}

	ch = make(chan []byte, 2)
	h.subs[ch] = struct{}{}

	// Send latest cached snapshot immediately only if it is fresh so reconnecting tabs
	// do not receive hours-old online data after polling was idle.
	if len(h.lastJSON) > 0 && !h.lastAt.IsZero() && time.Since(h.lastAt) <= 2*h.interval {
		initial = append([]byte(nil), h.lastJSON...)
	}

	if h.cancel == nil {
		ctx, cancel := context.WithCancel(context.Background())
		h.cancel = cancel
		h.wg.Go(func() {
			h.run(ctx)
		})
	}
	h.mu.Unlock()

	var once sync.Once
	unsubscribe = func() {
		once.Do(func() {
			h.mu.Lock()
			if _, ok := h.subs[ch]; ok {
				delete(h.subs, ch)
				close(ch)
			}
			if len(h.subs) == 0 {
				if h.cancel != nil {
					h.cancel()
					h.cancel = nil
				}
				h.lastJSON = nil
				h.lastSig = ""
				h.lastAt = time.Time{}
			}
			h.mu.Unlock()
		})
	}
	return ch, initial, unsubscribe
}

func (h *onlineHub) subscriberCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

func (h *onlineHub) close() {
	h.mu.Lock()
	h.closed = true
	if h.cancel != nil {
		h.cancel()
		h.cancel = nil
	}
	for ch := range h.subs {
		delete(h.subs, ch)
		close(ch)
	}
	h.lastJSON = nil
	h.lastSig = ""
	h.lastAt = time.Time{}
	h.mu.Unlock()
	h.wg.Wait()
}

func (h *onlineHub) run(ctx context.Context) {
	// Immediate sample on first subscriber so connecting feels instantaneous.
	h.sampleAndBroadcast(ctx, true)

	ticker := time.NewTicker(h.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.sampleAndBroadcast(ctx, false)
		}
	}
}

func (h *onlineHub) sampleAndBroadcast(ctx context.Context, force bool) {
	if h.fetch == nil {
		return
	}
	sampleCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	snap := h.fetch(sampleCtx)
	cancel()

	if ctx.Err() != nil {
		return
	}

	payload, err := json.Marshal(snap)
	if err != nil {
		return
	}

	// Signature ignores Timestamp and per-IP LastSeenAt so active traffic on unchanged
	// online IPs doesn't spam identical SSE frames every poll interval.
	sig := onlineSnapshotSignature(snap)

	h.mu.Lock()
	if h.closed || ctx.Err() != nil || len(h.subs) == 0 {
		h.mu.Unlock()
		return
	}
	changed := force || sig != h.lastSig || len(h.lastJSON) == 0
	h.lastJSON = payload
	h.lastSig = sig
	h.lastAt = time.Now()

	if changed {
		for ch := range h.subs {
			select {
			case ch <- payload:
			default:
				// Drop oldest unread frame for a slow client and enqueue the latest snapshot.
				select {
				case <-ch:
				default:
				}
				select {
				case ch <- payload:
				default:
				}
			}
		}
	}
	h.mu.Unlock()
}

func onlineSnapshotSignature(snap xray.OnlineSnapshot) string {
	type ipSig struct {
		ServerID   int64  `json:"s"`
		ServerName string `json:"n"`
		IP         string `json:"i"`
	}
	type userSig struct {
		UserID      int64   `json:"u"`
		Email       string  `json:"e"`
		OnlineCount int     `json:"c"`
		IPs         []ipSig `json:"p,omitempty"`
	}
	users := make([]userSig, len(snap.Users))
	for i, u := range snap.Users {
		var ips []ipSig
		if len(u.IPs) > 0 {
			ips = make([]ipSig, len(u.IPs))
			for j, ip := range u.IPs {
				ips[j] = ipSig{
					ServerID:   ip.ServerID,
					ServerName: ip.ServerName,
					IP:         ip.IP,
				}
			}
		}
		users[i] = userSig{
			UserID:      u.UserID,
			Email:       u.Email,
			OnlineCount: u.OnlineCount,
			IPs:         ips,
		}
	}
	sigPayload, _ := json.Marshal(struct {
		Users  []userSig `json:"u"`
		Errors []string  `json:"e,omitempty"`
	}{Users: users, Errors: snap.Errors})
	return string(sigPayload)
}

func (s *Server) handleAdminOnlineStream(w http.ResponseWriter, r *http.Request) {
	user := userFromContext(r.Context())
	tokenExp := tokenExpFromContext(r.Context())

	// Subscribe BEFORE writing 200 headers so connection caps can cleanly return 429
	// and no event published after EventSource.onopen fires can ever be missed.
	var evSub *sseSub
	var evCh <-chan []byte
	if s.events != nil {
		var unsubEvents func()
		var ok bool
		evSub, unsubEvents, ok = s.events.subscribeAdmin(user.ID)
		if !ok {
			writeError(w, http.StatusTooManyRequests, "管理员实时连接数已达上限，请关闭多余标签页后重试")
			return
		}
		defer unsubEvents()
		evCh = evSub.ch
	}

	// Re-check admin status AFTER registering the subscription to close the TOCTOU window
	// where another admin disables/demotes/deletes this account before subscribeAdmin completes.
	if current, err := s.store.GetUserByID(r.Context(), user.ID); err != nil || !current.Enabled || current.Role != "admin" {
		writeError(w, http.StatusForbidden, "管理员权限已变更或账号已被禁用")
		return
	}

	rc := http.NewResponseController(w)
	// Disable http.Server.WriteTimeout for this long-lived SSE stream only;
	// each individual frame write enforces sseWriteTimeout.
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	ch, initial, unsubscribe := s.onlineHub.subscribe()
	defer unsubscribe()

	// Flush an initial SSE comment immediately so EventSource.onopen fires right away.
	if !writeSSERaw(w, rc, []byte(": connected\n\n")) {
		return
	}

	if evSub != nil && evSub.revoked.Load() {
		writeSSEAuthExpired(w, rc, "revoked")
		return
	}
	if len(initial) > 0 {
		if !writeSSEFrame(w, rc, "online", initial) {
			return
		}
	}

	expTimer, expC := newTokenExpiryTimer(tokenExp)
	if expTimer != nil {
		defer expTimer.Stop()
	}

	keepalive := time.NewTicker(onlineKeepaliveInterval)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-expC:
			writeSSEAuthExpired(w, rc, "jwt_expired")
			return
		case data, ok := <-ch:
			if evSub != nil && evSub.revoked.Load() {
				writeSSEAuthExpired(w, rc, "revoked")
				return
			}
			if !ok {
				return
			}
			if !writeSSEFrame(w, rc, "online", data) {
				return
			}
		case evData, ok := <-evCh:
			if !ok || (evSub != nil && evSub.revoked.Load()) {
				if evSub != nil && evSub.revoked.Load() {
					writeSSEAuthExpired(w, rc, "revoked")
				}
				return
			}
			if !writeSSEFrame(w, rc, "refresh", evData) {
				return
			}
		case <-keepalive.C:
			if !writeSSERaw(w, rc, []byte(": keepalive\n\n")) {
				return
			}
		}
	}
}
