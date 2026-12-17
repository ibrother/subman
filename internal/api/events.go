package api

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

const (
	userKeepaliveInterval = 25 * time.Second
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

// eventBus fans out lightweight push notifications to connected Admin SSE streams
// and per-user /api/me/stream SSE subscribers. Zero polling, non-blocking delivery.
type eventBus struct {
	mu        sync.Mutex
	closed    bool
	adminSubs map[chan []byte]struct{}
	userSubs  map[int64]map[chan []byte]struct{}
}

func newEventBus() *eventBus {
	return &eventBus{
		adminSubs: make(map[chan []byte]struct{}),
		userSubs:  make(map[int64]map[chan []byte]struct{}),
	}
}

func (b *eventBus) subscribeAdmin() (chan []byte, func(), bool) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		ch := make(chan []byte)
		close(ch)
		return ch, func() {}, true
	}
	if len(b.adminSubs) >= maxAdminStreams {
		b.mu.Unlock()
		return nil, nil, false
	}
	ch := make(chan []byte, 4)
	b.adminSubs[ch] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.mu.Lock()
			if _, ok := b.adminSubs[ch]; ok {
				delete(b.adminSubs, ch)
				close(ch)
			}
			b.mu.Unlock()
		})
	}, true
}

func (b *eventBus) subscribeUser(userID int64) (chan []byte, func(), bool) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		ch := make(chan []byte)
		close(ch)
		return ch, func() {}, true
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
	ch := make(chan []byte, 4)
	if bucket == nil {
		bucket = make(map[chan []byte]struct{})
		b.userSubs[userID] = bucket
	}
	bucket[ch] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.mu.Lock()
			if bucket, ok := b.userSubs[userID]; ok {
				if _, exists := bucket[ch]; exists {
					delete(bucket, ch)
					close(ch)
				}
				if len(bucket) == 0 {
					delete(b.userSubs, userID)
				}
			}
			b.mu.Unlock()
		})
	}, true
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
	payload, err := json.Marshal(liveEvent{
		Type:      "refresh",
		Reason:    reason,
		Target:    target,
		Timestamp: time.Now().UTC(),
	})
	if err != nil {
		return
	}
	b.mu.Lock()
	if !b.closed {
		for ch := range b.adminSubs {
			enqueueLatest(ch, payload)
		}
	}
	b.mu.Unlock()
}

func (b *eventBus) publishUser(userID int64, reason string) {
	if b == nil || userID <= 0 {
		return
	}
	payload, err := json.Marshal(liveEvent{
		Type:      "refresh",
		Reason:    reason,
		Timestamp: time.Now().UTC(),
	})
	if err != nil {
		return
	}
	b.mu.Lock()
	if !b.closed {
		for ch := range b.userSubs[userID] {
			enqueueLatest(ch, payload)
		}
	}
	b.mu.Unlock()
}

func (b *eventBus) publishAllUsers(reason string) {
	if b == nil {
		return
	}
	payload, err := json.Marshal(liveEvent{
		Type:      "refresh",
		Reason:    reason,
		Timestamp: time.Now().UTC(),
	})
	if err != nil {
		return
	}
	b.mu.Lock()
	if !b.closed {
		for _, bucket := range b.userSubs {
			for ch := range bucket {
				enqueueLatest(ch, payload)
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

func (b *eventBus) adminSubscriberCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.adminSubs)
}

func (b *eventBus) close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.closed = true
	for ch := range b.adminSubs {
		delete(b.adminSubs, ch)
		close(ch)
	}
	for uid, bucket := range b.userSubs {
		for ch := range bucket {
			delete(bucket, ch)
			close(ch)
		}
		delete(b.userSubs, uid)
	}
	b.mu.Unlock()
}

func writeSSEFrame(w http.ResponseWriter, rc *http.ResponseController, eventName string, data []byte) bool {
	if _, err := w.Write([]byte("event: " + eventName + "\ndata: ")); err != nil {
		return false
	}
	if _, err := w.Write(data); err != nil {
		return false
	}
	if _, err := w.Write([]byte("\n\n")); err != nil {
		return false
	}
	_ = rc.Flush()
	return true
}

func (s *Server) handleUserStream(w http.ResponseWriter, r *http.Request) {
	user := userFromContext(r.Context())

	// Subscribe BEFORE writing 200 headers so connection caps can cleanly return 429
	// and no event published after the client receives `ready` can ever be missed.
	ch, unsubscribe, ok := s.events.subscribeUser(user.ID)
	if !ok {
		writeError(w, http.StatusTooManyRequests, "实时连接数已达上限，请关闭多余标签页后重试")
		return
	}
	defer unsubscribe()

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

	keepalive := time.NewTicker(userKeepaliveInterval)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case data, ok := <-ch:
			if !ok {
				return
			}
			if !writeSSEFrame(w, rc, "refresh", data) {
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
