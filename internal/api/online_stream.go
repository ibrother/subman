package api

import (
	"context"
	"encoding/json"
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

	// Send latest cached snapshot immediately if available so additional/reconnecting tabs render right away.
	if len(h.lastJSON) > 0 {
		initial = append([]byte(nil), h.lastJSON...)
	}

	if h.cancel == nil {
		ctx, cancel := context.WithCancel(context.Background())
		h.cancel = cancel
		go h.run(ctx)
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
			if len(h.subs) == 0 && h.cancel != nil {
				h.cancel()
				h.cancel = nil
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
	h.mu.Unlock()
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
	if snap.Users == nil {
		snap.Users = []xray.OnlineUser{}
	}

	payload, err := json.Marshal(snap)
	if err != nil {
		return
	}

	// Signature ignores Timestamp so unchanged snapshots don't spam identical frames.
	sigPayload, _ := json.Marshal(struct {
		Users  []xray.OnlineUser `json:"users"`
		Errors []string          `json:"errors,omitempty"`
	}{Users: snap.Users, Errors: snap.Errors})
	sig := string(sigPayload)

	h.mu.Lock()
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

func (s *Server) handleAdminOnlineStream(w http.ResponseWriter, r *http.Request) {
	// Subscribe BEFORE writing 200 headers so connection caps can cleanly return 429
	// and no event published after EventSource.onopen fires can ever be missed.
	var evCh chan []byte
	if s.events != nil {
		var unsubEvents func()
		var ok bool
		evCh, unsubEvents, ok = s.events.subscribeAdmin()
		if !ok {
			writeError(w, http.StatusTooManyRequests, "管理员实时连接数已达上限，请关闭多余标签页后重试")
			return
		}
		defer unsubEvents()
	}

	rc := http.NewResponseController(w)
	// Disable http.Server.WriteTimeout for this long-lived SSE stream only.
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	ch, initial, unsubscribe := s.onlineHub.subscribe()
	defer unsubscribe()

	// Flush an initial SSE comment immediately so EventSource.onopen fires right away.
	_, _ = w.Write([]byte(": connected\n\n"))
	_ = rc.Flush()

	if len(initial) > 0 {
		if !writeSSEFrame(w, rc, "online", initial) {
			return
		}
	}

	keepalive := time.NewTicker(onlineKeepaliveInterval)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case data, ok := <-ch:
			if !ok {
				return
			}
			if !writeSSEFrame(w, rc, "online", data) {
				return
			}
		case evData, ok := <-evCh:
			if !ok {
				return
			}
			if !writeSSEFrame(w, rc, "refresh", evData) {
				return
			}
		case <-keepalive.C:
			if _, err := w.Write([]byte(": keepalive\n\n")); err != nil {
				return
			}
			_ = rc.Flush()
		}
	}
}
