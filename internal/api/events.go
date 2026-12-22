package api

import (
	json "encoding/json/v2"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

const (
	userKeepaliveInterval = 25 * time.Second
	sseWriteTimeout       = 10 * time.Second
	maxUserStreamsPerUser = 16
	maxTotalUserStreams   = 512
	maxAdminStreams       = 16
)

type liveEvent struct {
	Type      string    `json:"type"`
	Reason    string    `json:"reason"`
	Target    string    `json:"target,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

type sseSub struct {
	ch      chan []byte
	revoked atomic.Bool
}

// eventBus fans out lightweight push notifications to connected Admin SSE streams
// and per-user /api/me/stream SSE subscribers. Zero polling, non-blocking delivery,
// with per-user revocation support when roles/enabled status change.
type eventBus struct {
	mu        sync.Mutex
	closed    bool
	adminSubs map[int64]map[*sseSub]struct{}
	userSubs  map[int64]map[*sseSub]struct{}
}

func newEventBus() *eventBus {
	return &eventBus{
		adminSubs: make(map[int64]map[*sseSub]struct{}),
		userSubs:  make(map[int64]map[*sseSub]struct{}),
	}
}

func (b *eventBus) subscribeAdmin(userID int64) (*sseSub, func(), bool) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		ch := make(chan []byte)
		close(ch)
		return &sseSub{ch: ch}, func() {}, true
	}
	totalAdmins := 0
	for _, m := range b.adminSubs {
		totalAdmins += len(m)
	}
	if totalAdmins >= maxAdminStreams {
		b.mu.Unlock()
		return nil, nil, false
	}
	sub := &sseSub{ch: make(chan []byte, 4)}
	bucket := b.adminSubs[userID]
	if bucket == nil {
		bucket = make(map[*sseSub]struct{})
		b.adminSubs[userID] = bucket
	}
	bucket[sub] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	return sub, func() {
		once.Do(func() {
			b.mu.Lock()
			if bucket, ok := b.adminSubs[userID]; ok {
				if _, exists := bucket[sub]; exists {
					delete(bucket, sub)
					close(sub.ch)
				}
				if len(bucket) == 0 {
					delete(b.adminSubs, userID)
				}
			}
			b.mu.Unlock()
		})
	}, true
}

func (b *eventBus) subscribeUser(userID int64) (*sseSub, func(), bool) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		ch := make(chan []byte)
		close(ch)
		return &sseSub{ch: ch}, func() {}, true
	}
	bucket := b.userSubs[userID]
	if len(bucket) >= maxUserStreamsPerUser {
		b.mu.Unlock()
		return nil, nil, false
	}
	totalUsers := 0
	for _, m := range b.userSubs {
		totalUsers += len(m)
	}
	if totalUsers >= maxTotalUserStreams {
		b.mu.Unlock()
		return nil, nil, false
	}
	sub := &sseSub{ch: make(chan []byte, 4)}
	if bucket == nil {
		bucket = make(map[*sseSub]struct{})
		b.userSubs[userID] = bucket
	}
	bucket[sub] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	return sub, func() {
		once.Do(func() {
			b.mu.Lock()
			if bucket, ok := b.userSubs[userID]; ok {
				if _, exists := bucket[sub]; exists {
					delete(bucket, sub)
					close(sub.ch)
				}
				if len(bucket) == 0 {
					delete(b.userSubs, userID)
				}
			}
			b.mu.Unlock()
		})
	}, true
}

func drainChannel(ch chan []byte) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

// revokeAdmin immediately terminates all active admin SSE streams belonging to userID.
func (b *eventBus) revokeAdmin(userID int64) {
	if b == nil || userID <= 0 {
		return
	}
	b.mu.Lock()
	if bucket, ok := b.adminSubs[userID]; ok {
		for sub := range bucket {
			sub.revoked.Store(true)
			drainChannel(sub.ch)
			delete(bucket, sub)
			close(sub.ch)
		}
		delete(b.adminSubs, userID)
	}
	b.mu.Unlock()
}

// revokeUser immediately terminates all active user SSE streams belonging to userID.
func (b *eventBus) revokeUser(userID int64) {
	if b == nil || userID <= 0 {
		return
	}
	b.mu.Lock()
	if bucket, ok := b.userSubs[userID]; ok {
		for sub := range bucket {
			sub.revoked.Store(true)
			drainChannel(sub.ch)
			delete(bucket, sub)
			close(sub.ch)
		}
		delete(b.userSubs, userID)
	}
	b.mu.Unlock()
}

func enqueueLatest(ch chan []byte, payload []byte) {
	select {
	case ch <- payload:
	default:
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

func (b *eventBus) publishAdmin(reason, target string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed || len(b.adminSubs) == 0 {
		b.mu.Unlock()
		return
	}
	payload, err := json.Marshal(liveEvent{
		Type:      "refresh",
		Reason:    reason,
		Target:    target,
		Timestamp: time.Now().UTC(),
	})
	if err == nil {
		for _, bucket := range b.adminSubs {
			for sub := range bucket {
				enqueueLatest(sub.ch, payload)
			}
		}
	}
	b.mu.Unlock()
}

func (b *eventBus) publishUser(userID int64, reason string) {
	if b == nil || userID <= 0 {
		return
	}
	b.mu.Lock()
	if b.closed || len(b.userSubs[userID]) == 0 {
		b.mu.Unlock()
		return
	}
	payload, err := json.Marshal(liveEvent{
		Type:      "refresh",
		Reason:    reason,
		Timestamp: time.Now().UTC(),
	})
	if err == nil {
		for sub := range b.userSubs[userID] {
			enqueueLatest(sub.ch, payload)
		}
	}
	b.mu.Unlock()
}

func (b *eventBus) publishAllUsers(reason string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed || len(b.userSubs) == 0 {
		b.mu.Unlock()
		return
	}
	payload, err := json.Marshal(liveEvent{
		Type:      "refresh",
		Reason:    reason,
		Timestamp: time.Now().UTC(),
	})
	if err == nil {
		for _, bucket := range b.userSubs {
			for sub := range bucket {
				enqueueLatest(sub.ch, payload)
			}
		}
	}
	b.mu.Unlock()
}

func (b *eventBus) publishAdminAndUser(userID int64, reason, target string) {
	b.publishAdmin(reason, target)
	b.publishUser(userID, reason)
}

func (b *eventBus) publishAdminAndAllUsers(reason, target string) {
	b.publishAdmin(reason, target)
	b.publishAllUsers(reason)
}

func (b *eventBus) userSubscriberCount(userID int64) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.userSubs[userID])
}

func (b *eventBus) activeUserIDs() []int64 {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || len(b.userSubs) == 0 {
		return nil
	}
	out := make([]int64, 0, len(b.userSubs))
	for uid, bucket := range b.userSubs {
		if len(bucket) > 0 {
			out = append(out, uid)
		}
	}
	return out
}

func (b *eventBus) adminSubscriberCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	total := 0
	for _, m := range b.adminSubs {
		total += len(m)
	}
	return total
}

func (b *eventBus) close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.closed = true
	for uid, bucket := range b.adminSubs {
		for sub := range bucket {
			delete(bucket, sub)
			close(sub.ch)
		}
		delete(b.adminSubs, uid)
	}
	for uid, bucket := range b.userSubs {
		for sub := range bucket {
			delete(bucket, sub)
			close(sub.ch)
		}
		delete(b.userSubs, uid)
	}
	b.mu.Unlock()
}

func flushSSE(rc *http.ResponseController) bool {
	if err := rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return false
	}
	return true
}

func writeSSERaw(w http.ResponseWriter, rc *http.ResponseController, raw []byte) bool {
	_ = rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
	defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	if _, err := w.Write(raw); err != nil {
		return false
	}
	return flushSSE(rc)
}

func writeSSEFrame(w http.ResponseWriter, rc *http.ResponseController, eventName string, data []byte) bool {
	_ = rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
	defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	if _, err := w.Write([]byte("event: " + eventName + "\ndata: ")); err != nil {
		return false
	}
	if _, err := w.Write(data); err != nil {
		return false
	}
	if _, err := w.Write([]byte("\n\n")); err != nil {
		return false
	}
	return flushSSE(rc)
}

func writeSSEAuthExpired(w http.ResponseWriter, rc *http.ResponseController, reason string) {
	payload, _ := json.Marshal(map[string]string{"reason": reason})
	_ = writeSSEFrame(w, rc, "auth_expired", payload)
}

func newTokenExpiryTimer(exp time.Time) (*time.Timer, <-chan time.Time) {
	if exp.IsZero() {
		return nil, nil
	}
	d := max(time.Until(exp), 0)
	t := time.NewTimer(d)
	return t, t.C
}

func (s *Server) handleUserStream(w http.ResponseWriter, r *http.Request) {
	user := userFromContext(r.Context())
	tokenExp := tokenExpFromContext(r.Context())

	// Subscribe BEFORE writing 200 headers so connection caps can cleanly return 429
	// and no event published after the client receives `ready` can ever be missed.
	sub, unsubscribe, ok := s.events.subscribeUser(user.ID)
	if !ok {
		writeError(w, http.StatusTooManyRequests, "实时连接数已达上限，请关闭多余标签页后重试")
		return
	}
	defer unsubscribe()

	// Re-check user status AFTER registering the subscription to close the TOCTOU window
	// where an admin disables/deletes the account between middleware auth and subscribeUser.
	if current, err := s.store.GetUserByID(r.Context(), user.ID); err != nil || !current.Enabled {
		writeError(w, http.StatusForbidden, "账号已被管理员禁用，请联系管理员")
		return
	}

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	readyData, _ := json.Marshal(map[string]any{
		"user_id":   user.ID,
		"timestamp": time.Now().UTC(),
	})
	if !writeSSEFrame(w, rc, "ready", readyData) {
		return
	}

	expTimer, expC := newTokenExpiryTimer(tokenExp)
	if expTimer != nil {
		defer expTimer.Stop()
	}

	keepalive := time.NewTicker(userKeepaliveInterval)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-expC:
			writeSSEAuthExpired(w, rc, "jwt_expired")
			return
		case data, ok := <-sub.ch:
			if !ok || sub.revoked.Load() {
				if sub.revoked.Load() {
					writeSSEAuthExpired(w, rc, "revoked")
				}
				return
			}
			if !writeSSEFrame(w, rc, "refresh", data) {
				return
			}
		case <-keepalive.C:
			if !writeSSERaw(w, rc, []byte(": keepalive\n\n")) {
				return
			}
		}
	}
}
