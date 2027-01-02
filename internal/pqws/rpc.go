package pqws

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const (
	FrameKindRequest  = "req"
	FrameKindResponse = "resp"
	FrameKindEvent    = "event"

	MethodPing = "ping"

	maxConcurrentRPC        = 16
	rpcResponseWriteTimeout = 15 * time.Second
)

// RPCFrame is the encrypted application-layer envelope sent over SecureConn.
type RPCFrame struct {
	Kind    string         `json:"kind"`
	ID      uint64         `json:"id,omitempty"`
	Method  string         `json:"method,omitempty"`
	Payload jsontext.Value `json:"payload,omitempty"`
	Error   string         `json:"error,omitempty"`
}

// RequestHandler processes an inbound semantic RPC request and returns an optional response value.
type RequestHandler func(ctx context.Context, payload jsontext.Value) (any, error)

// EventHandler processes a one-way inbound notification event.
type EventHandler func(ctx context.Context, method string, payload jsontext.Value)

// Session multiplexes bidirectional RPC requests and events over a single SecureConn.
type Session struct {
	conn *SecureConn

	nextID atomic.Uint64
	rttMs  atomic.Int64

	mu       sync.Mutex
	pending  map[uint64]chan RPCFrame
	handlers map[string]RequestHandler
	onEvent  EventHandler

	sem    chan struct{}
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	wg     sync.WaitGroup

	closeOnce sync.Once
	closeErr  error
}

// NewSession wraps an authenticated SecureConn into a multiplexed RPC session.
// Call Start() after registering handlers.
func NewSession(parent context.Context, conn *SecureConn) *Session {
	ctx, cancel := context.WithCancel(parent)
	s := &Session{
		conn:     conn,
		pending:  make(map[uint64]chan RPCFrame),
		handlers: make(map[string]RequestHandler),
		sem:      make(chan struct{}, maxConcurrentRPC),
		ctx:      ctx,
		cancel:   cancel,
		done:     make(chan struct{}),
	}
	// Built-in lightweight ping handler for keepalive & RTT measurement.
	s.handlers[MethodPing] = func(context.Context, jsontext.Value) (any, error) {
		return map[string]int64{"ts": time.Now().UnixMilli()}, nil
	}
	return s
}

// Handle registers an RPC method handler. Must be called before Start().
func (s *Session) Handle(method string, h RequestHandler) {
	s.mu.Lock()
	s.handlers[method] = h
	s.mu.Unlock()
}

// OnEvent registers a callback for inbound one-way event frames. Must be called before Start().
func (s *Session) OnEvent(h EventHandler) {
	s.mu.Lock()
	s.onEvent = h
	s.mu.Unlock()
}

func (s *Session) AgentID() string       { return s.conn.AgentID() }
func (s *Session) AgentVersion() string  { return s.conn.AgentVersion() }
func (s *Session) RTTMs() int64          { return s.rttMs.Load() }
func (s *Session) Done() <-chan struct{} { return s.done }

// Start launches the encrypted frame reader loop.
func (s *Session) Start() {
	go s.readLoop()
}

func (s *Session) readLoop() {
	defer func() {
		closeCode := websocket.StatusNormalClosure
		closeReason := ""
		if errors.Is(s.closeErr, ErrFrameTampered) {
			closeCode = websocket.StatusPolicyViolation
			closeReason = "frame error"
		} else if errors.Is(s.closeErr, ErrRekeyRequired) {
			closeReason = "rekey"
		}
		_ = s.Close(closeCode, closeReason)
		s.wg.Wait()
		s.failAllPending()
		close(s.done)
	}()

	for {
		plain, err := s.conn.ReadFrame(s.ctx)
		if err != nil {
			s.closeErr = err
			return
		}
		var frame RPCFrame
		if err := json.Unmarshal(plain, &frame, json.RejectUnknownMembers(true)); err != nil {
			s.closeErr = ErrFrameTampered
			return
		}
		switch frame.Kind {
		case FrameKindResponse:
			if frame.ID == 0 {
				s.closeErr = ErrFrameTampered
				return
			}
			s.mu.Lock()
			ch, ok := s.pending[frame.ID]
			if ok {
				delete(s.pending, frame.ID)
			}
			s.mu.Unlock()
			if ok {
				select {
				case ch <- frame:
				default:
				}
			}
		case FrameKindRequest:
			if frame.ID == 0 || frame.Method == "" {
				s.closeErr = ErrFrameTampered
				return
			}
			s.dispatchRequest(frame)
		case FrameKindEvent:
			if frame.Method == "" {
				s.closeErr = ErrFrameTampered
				return
			}
			s.dispatchEvent(frame)
		default:
			// Strict fail-closed: unknown frame kinds terminate the session immediately.
			s.closeErr = ErrFrameTampered
			return
		}
	}
}

func (s *Session) dispatchRequest(frame RPCFrame) {
	s.mu.Lock()
	handler := s.handlers[frame.Method]
	s.mu.Unlock()

	select {
	case s.sem <- struct{}{}:
	case <-s.ctx.Done():
		return
	}
	s.wg.Go(func() {
		defer func() { <-s.sem }()
		resp := RPCFrame{Kind: FrameKindResponse, ID: frame.ID}
		if handler == nil {
			resp.Error = "unknown rpc method: " + frame.Method
		} else {
			res, err := handler(s.ctx, frame.Payload)
			if err != nil {
				resp.Error = err.Error()
			} else if res != nil {
				raw, mErr := json.Marshal(res)
				if mErr != nil {
					resp.Error = "marshal response: " + mErr.Error()
				} else {
					resp.Payload = raw
				}
			}
		}
		wCtx, cancel := context.WithTimeout(s.ctx, rpcResponseWriteTimeout)
		wErr := s.writeFrame(wCtx, resp)
		cancel()
		if wErr != nil {
			code := websocket.StatusGoingAway
			reason := "write failed"
			if errors.Is(wErr, ErrRekeyRequired) {
				code = websocket.StatusNormalClosure
				reason = "rekey"
			}
			_ = s.Close(code, reason)
		}
	})
}

func (s *Session) dispatchEvent(frame RPCFrame) {
	s.mu.Lock()
	cb := s.onEvent
	s.mu.Unlock()
	if cb == nil {
		return
	}
	select {
	case s.sem <- struct{}{}:
	case <-s.ctx.Done():
		return
	}
	s.wg.Go(func() {
		defer func() { <-s.sem }()
		cb(s.ctx, frame.Method, frame.Payload)
	})
}

// Call invokes a remote semantic RPC method and unmarshals the response into out (if non-nil).
func (s *Session) Call(ctx context.Context, method string, req any, out any) error {
	var rawPayload jsontext.Value
	if req != nil {
		b, err := json.Marshal(req)
		if err != nil {
			return fmt.Errorf("marshal rpc request %s: %w", method, err)
		}
		rawPayload = b
	}
	id := s.nextID.Add(1)
	ch := make(chan RPCFrame, 1)

	s.mu.Lock()
	select {
	case <-s.done:
		s.mu.Unlock()
		return errors.New("agent session closed")
	default:
	}
	s.pending[id] = ch
	s.mu.Unlock()

	cleanup := func() {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
	}

	if err := s.writeFrame(ctx, RPCFrame{
		Kind:    FrameKindRequest,
		ID:      id,
		Method:  method,
		Payload: rawPayload,
	}); err != nil {
		cleanup()
		if errors.Is(err, ErrRekeyRequired) {
			_ = s.Close(websocket.StatusNormalClosure, "rekey")
		}
		return err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return errors.New("agent session closed")
		}
		if resp.Error != "" {
			return errors.New(resp.Error)
		}
		if out != nil && len(resp.Payload) > 0 {
			if err := json.Unmarshal(resp.Payload, out); err != nil {
				return fmt.Errorf("decode rpc response %s: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		cleanup()
		return ctx.Err()
	case <-s.done:
		cleanup()
		return errors.New("agent session closed")
	}
}

// SendEvent sends a one-way notification event over the encrypted session.
func (s *Session) SendEvent(ctx context.Context, method string, payload any) error {
	var rawPayload jsontext.Value
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		rawPayload = b
	}
	err := s.writeFrame(ctx, RPCFrame{
		Kind:    FrameKindEvent,
		Method:  method,
		Payload: rawPayload,
	})
	if errors.Is(err, ErrRekeyRequired) {
		_ = s.Close(websocket.StatusNormalClosure, "rekey")
	}
	return err
}

// Ping measures round-trip latency and updates RTTMs().
func (s *Session) Ping(ctx context.Context) (time.Duration, error) {
	start := time.Now()
	if err := s.Call(ctx, MethodPing, nil, nil); err != nil {
		return 0, err
	}
	dur := time.Since(start)
	ms := max(dur.Milliseconds(), 1)
	s.rttMs.Store(ms)
	return dur, nil
}

// Close terminates the session cleanly and wakes all pending callers.
func (s *Session) Close(code websocket.StatusCode, reason string) error {
	var err error
	s.closeOnce.Do(func() {
		s.cancel()
		err = s.conn.Close(code, reason)
	})
	return err
}

func (s *Session) writeFrame(ctx context.Context, frame RPCFrame) error {
	raw, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	return s.conn.WriteFrame(ctx, raw)
}

func (s *Session) failAllPending() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, ch := range s.pending {
		close(ch)
		delete(s.pending, id)
	}
}
