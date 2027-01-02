package pqws

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/mlkem"
	"crypto/rand"
	"encoding/base64"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestServerIdentitySerializePinAndAtRestCrypto(t *testing.T) {
	id, err := GenerateServerIdentity()
	if err != nil {
		t.Fatalf("generate identity: %v", err)
	}
	raw := id.Serialize()
	parsed, err := ParseServerIdentity(raw)
	if err != nil {
		t.Fatalf("parse identity: %v", err)
	}
	if id.Pin() != parsed.Pin() {
		t.Fatalf("pin mismatch after roundtrip: %s vs %s", id.Pin(), parsed.Pin())
	}
	xPub, mlEK := parsed.PublicKeys()
	if !VerifyServerPubPin(xPub, mlEK, id.Pin()) {
		t.Fatalf("expected valid server pub pin")
	}
	if VerifyServerPubPin(xPub, mlEK, "wrong-pin") {
		t.Fatalf("wrong pin must not verify")
	}

	masterKey, _ := RandomBytes(32)
	plaintext := []byte("top-secret-agent-psk-32-bytes!!!")
	ct, err := EncryptAtRest(masterKey, []byte("agent-1"), plaintext)
	if err != nil {
		t.Fatalf("encrypt at rest: %v", err)
	}
	got, err := DecryptAtRest(masterKey, []byte("agent-1"), ct)
	if err != nil || !bytes.Equal(got, plaintext) {
		t.Fatalf("decrypt at rest mismatch: got=%q err=%v", got, err)
	}
	if _, err := DecryptAtRest(masterKey, []byte("agent-2"), ct); err == nil {
		t.Fatalf("wrong AAD must fail decryption")
	}
}

func TestPairingBundleRoundtrip(t *testing.T) {
	tok, _ := RandomBytes(32)
	b := PairingBundle{
		V:              ProtoVersion,
		URL:            "wss://agent.example.com/agent/ws",
		ServerPubPin:   "abc123pin",
		AgentID:        "ag_123456",
		EnrollToken:    base64.RawURLEncoding.EncodeToString(tok),
		CFClientID:     "cf-id.access",
		CFClientSecret: "cf-secret",
	}
	enc, err := EncodePairingBundle(b)
	if err != nil {
		t.Fatalf("encode bundle: %v", err)
	}
	dec, err := DecodePairingBundle("  " + enc[:20] + "\n" + enc[20:] + " \n")
	if err != nil {
		t.Fatalf("decode wrapped bundle: %v", err)
	}
	if dec != b {
		t.Fatalf("bundle mismatch: got=%+v want=%+v", dec, b)
	}

	// CFClientID without CFClientSecret MUST be allowed (for interactive hidden secret entry on VPS).
	noSecret := b
	noSecret.CFClientSecret = ""
	if enc2, err := EncodePairingBundle(noSecret); err != nil {
		t.Fatalf("expected bundle with cf_client_id and empty cf_client_secret to validate: %v", err)
	} else if dec2, err := DecodePairingBundle(enc2); err != nil || dec2 != noSecret {
		t.Fatalf("roundtrip without cf_client_secret failed: got=%+v err=%v", dec2, err)
	}

	// CFClientSecret without CFClientID MUST be rejected.
	badSecretOnly := b
	badSecretOnly.CFClientID = ""
	if _, err := EncodePairingBundle(badSecretOnly); err == nil {
		t.Fatalf("expected bundle with cf_client_secret but no cf_client_id to fail")
	}
}

func TestFullPQEnrollmentAuthAndEncryptedRPC(t *testing.T) {
	srvID, err := GenerateServerIdentity()
	if err != nil {
		t.Fatalf("generate server identity: %v", err)
	}
	enrollToken, _ := RandomBytes(32)
	enrollHash := HashEnrollToken(enrollToken)

	var (
		mu          sync.Mutex
		pendingHash = enrollHash
		storedPSK   []byte
		srvSessions []*Session
		eventCh     = make(chan string, 1)
	)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		res, err := ServerAcceptOrEnroll(r.Context(), ws, ServerHandshakeHooks{
			Identity: srvID,
			LookupPending: func(_ context.Context, agentID string) (PendingEnrollment, error) {
				mu.Lock()
				defer mu.Unlock()
				if agentID != "ag_test_1" || pendingHash == "" {
					return PendingEnrollment{}, errors.New("not pending")
				}
				return PendingEnrollment{
					ServerID:        7,
					EnrollTokenHash: pendingHash,
					ExpiresAt:       time.Now().Add(10 * time.Minute),
				}, nil
			},
			CommitEnrollment: func(_ context.Context, agentID, expectedHash string, psk []byte, _ string) (int64, error) {
				mu.Lock()
				defer mu.Unlock()
				if agentID != "ag_test_1" || pendingHash == "" || pendingHash != expectedHash {
					return 0, errors.New("already consumed")
				}
				pendingHash = "" // atomic single-use burn
				storedPSK = append([]byte(nil), psk...)
				return 7, nil
			},
			LookupActive: func(_ context.Context, agentID string) (ActiveAgent, error) {
				mu.Lock()
				defer mu.Unlock()
				if agentID != "ag_test_1" || len(storedPSK) != 32 {
					return ActiveAgent{}, errors.New("not active")
				}
				return ActiveAgent{ServerID: 7, AgentID: agentID, PSK: append([]byte(nil), storedPSK...)}, nil
			},
		})
		if err != nil {
			_ = ws.Close(websocket.StatusPolicyViolation, "auth failed")
			return
		}
		if res.Enrolled {
			_ = ws.Close(websocket.StatusNormalClosure, "enrolled")
			return
		}
		sess := NewSession(context.Background(), res.Conn)
		sess.OnEvent(func(_ context.Context, method string, _ jsontext.Value) {
			select {
			case eventCh <- method:
			default:
			}
		})
		sess.Start()
		mu.Lock()
		srvSessions = append(srvSessions, sess)
		mu.Unlock()
		<-sess.Done()
	}))
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. MITM protection: wrong server pin MUST abort enrollment before sending enroll token.
	badWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial mitm test: %v", err)
	}
	if _, err := ClientEnroll(ctx, badWS, "ag_test_1", "v0.5.1", "tampered-pin", enrollToken); !errors.Is(err, ErrServerPinFailed) {
		t.Fatalf("expected ErrServerPinFailed on tampered pin, got %v", err)
	}
	_ = badWS.CloseNow()

	// 2. Real one-time enrollment succeeds and derives identical 256-bit agent PSK.
	enWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial enroll: %v", err)
	}
	clientPSK, err := ClientEnroll(ctx, enWS, "ag_test_1", "v0.5.1", srvID.Pin(), enrollToken)
	if err != nil {
		t.Fatalf("client enroll failed: %v", err)
	}
	_ = enWS.Close(websocket.StatusNormalClosure, "done")

	mu.Lock()
	if len(storedPSK) != 32 || !bytes.Equal(clientPSK, storedPSK) {
		mu.Unlock()
		t.Fatalf("derived PSK mismatch between server and agent")
	}
	mu.Unlock()

	// 3. Replaying the burned one-time enroll token MUST fail.
	replayWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial replay: %v", err)
	}
	if _, err := ClientEnroll(ctx, replayWS, "ag_test_1", "v0.5.1", srvID.Pin(), enrollToken); err == nil {
		t.Fatalf("replayed one-time enroll token MUST fail")
	}
	_ = replayWS.CloseNow()

	// 4. Steady-state Auth with wrong PSK MUST fail.
	wrongPSK, _ := RandomBytes(32)
	wrongWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial wrong psk: %v", err)
	}
	if _, err := ClientAuth(ctx, wrongWS, "ag_test_1", "v0.5.1", wrongPSK); err == nil {
		t.Fatalf("wrong PSK must fail authentication")
	}
	_ = wrongWS.CloseNow()

	// 5. Steady-state PQ Auth + multiplexed encrypted RPC + event push + RTT ping.
	authWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial auth: %v", err)
	}
	sc, err := ClientAuth(ctx, authWS, "ag_test_1", "v0.5.1", clientPSK)
	if err != nil {
		t.Fatalf("client auth failed: %v", err)
	}
	cliSess := NewSession(ctx, sc)
	cliSess.Handle("echo", func(_ context.Context, payload jsontext.Value) (any, error) {
		var in map[string]string
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return map[string]string{"got": in["msg"]}, nil
	})
	cliSess.Start()
	defer func() { _ = cliSess.Close(websocket.StatusNormalClosure, "test end") }()

	// Wait briefly for server session to register.
	var srvSess *Session
	for range 50 {
		mu.Lock()
		if len(srvSessions) > 0 {
			srvSess = srvSessions[0]
		}
		mu.Unlock()
		if srvSess != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if srvSess == nil {
		t.Fatalf("server session did not register")
	}

	// Server calls Agent RPC over E2EE channel.
	var echoResp map[string]string
	if err := srvSess.Call(ctx, "echo", map[string]string{"msg": "quantum-safe"}, &echoResp); err != nil {
		t.Fatalf("rpc echo failed: %v", err)
	}
	if echoResp["got"] != "quantum-safe" {
		t.Fatalf("unexpected echo response: %+v", echoResp)
	}

	// Server pings Agent and measures RTT.
	if _, err := srvSess.Ping(ctx); err != nil || srvSess.RTTMs() < 1 {
		t.Fatalf("ping failed: rtt=%d err=%v", srvSess.RTTMs(), err)
	}

	// Agent pushes event_xray_restarted to Server.
	if err := cliSess.SendEvent(ctx, "event_xray_restarted", map[string]string{"reason": "sigusr1"}); err != nil {
		t.Fatalf("send event failed: %v", err)
	}
	select {
	case ev := <-eventCh:
		if ev != "event_xray_restarted" {
			t.Fatalf("unexpected event: %s", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for event_xray_restarted")
	}
}

func TestEnrollmentTwoPhaseCommitPreservesTokenOnPrepareFailure(t *testing.T) {
	srvID, err := GenerateServerIdentity()
	if err != nil {
		t.Fatalf("generate server identity: %v", err)
	}
	enrollToken, _ := RandomBytes(32)
	enrollHash := HashEnrollToken(enrollToken)

	var (
		mu          sync.Mutex
		pendingHash = enrollHash
		commits     int
		storedPSK   []byte
	)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		res, err := ServerAcceptOrEnroll(r.Context(), ws, ServerHandshakeHooks{
			Identity: srvID,
			LookupPending: func(_ context.Context, agentID string) (PendingEnrollment, error) {
				mu.Lock()
				defer mu.Unlock()
				if agentID != "ag_2pc" || pendingHash == "" {
					return PendingEnrollment{}, errors.New("not pending")
				}
				return PendingEnrollment{
					ServerID:        9,
					EnrollTokenHash: pendingHash,
					ExpiresAt:       time.Now().Add(10 * time.Minute),
				}, nil
			},
			CommitEnrollment: func(_ context.Context, agentID, expectedHash string, psk []byte, _ string) (int64, error) {
				mu.Lock()
				defer mu.Unlock()
				if agentID != "ag_2pc" || pendingHash == "" || pendingHash != expectedHash {
					return 0, errors.New("already consumed")
				}
				pendingHash = ""
				commits++
				storedPSK = append([]byte(nil), psk...)
				return 9, nil
			},
		})
		if err != nil {
			_ = ws.Close(websocket.StatusPolicyViolation, "")
			return
		}
		if res.Enrolled {
			_ = ws.Close(websocket.StatusNormalClosure, "enrolled")
		}
	}))
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. Simulate local disk write failure in onPrepare BEFORE enroll_done.
	ws1, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial 1: %v", err)
	}
	diskErr := errors.New("read-only filesystem")
	if _, err := ClientEnrollWithPrepare(ctx, ws1, "ag_2pc", "v0.7.0", srvID.Pin(), enrollToken, func(_ []byte) error {
		return diskErr
	}); !errors.Is(err, diskErr) {
		t.Fatalf("expected diskErr, got %v", err)
	}
	_ = ws1.CloseNow()

	// Server MUST NOT have burned the one-time token or committed DB.
	mu.Lock()
	if commits != 0 || pendingHash == "" {
		mu.Unlock()
		t.Fatalf("server burned enroll token despite client prepare failure: commits=%d pending=%q", commits, pendingHash)
	}
	mu.Unlock()

	// 2. Retrying with the exact same enrollToken now succeeds cleanly.
	ws2, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial 2: %v", err)
	}
	psk, err := ClientEnrollWithPrepare(ctx, ws2, "ag_2pc", "v0.7.0", srvID.Pin(), enrollToken, func(p []byte) error {
		if len(p) != pskSize {
			return errors.New("bad psk length")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("retry enroll failed: %v", err)
	}
	_ = ws2.Close(websocket.StatusNormalClosure, "done")

	mu.Lock()
	defer mu.Unlock()
	if commits != 1 || !bytes.Equal(psk, storedPSK) {
		t.Fatalf("expected 1 commit with matching PSK, commits=%d", commits)
	}
}

func TestAuthHelloMACZeroClockSkewNonceReplayAndStrictRPC(t *testing.T) {
	psk, _ := RandomBytes(pskSize)
	nonces := NewNonceCache(64, 10*time.Minute)

	// Shift server clock by +365 days to verify zero wall-clock dependency.
	skewedNow := func() time.Time { return time.Now().Add(365 * 24 * time.Hour) }

	sessionErrCh := make(chan error, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		res, err := ServerAcceptOrEnroll(r.Context(), ws, ServerHandshakeHooks{
			Now:        skewedNow,
			CheckNonce: nonces.CheckAndRecord,
			LookupActive: func(_ context.Context, agentID string) (ActiveAgent, error) {
				if agentID != "ag_strict" {
					return ActiveAgent{}, errors.New("not found")
				}
				return ActiveAgent{ServerID: 11, AgentID: agentID, PSK: append([]byte(nil), psk...)}, nil
			},
		})
		if err != nil {
			_ = ws.Close(websocket.StatusPolicyViolation, "")
			return
		}
		sess := NewSession(context.Background(), res.Conn)
		sess.Start()
		<-sess.Done()
		sessionErrCh <- sess.closeErr
	}))
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. Forged HelloMAC on an EXISTING agent_id MUST NOT receive an auth_challenge (no enumeration/DoS).
	xPriv, _ := ecdh.X25519().GenerateKey(rand.Reader)
	mlPriv, _ := mlkem.GenerateKey1024()
	nonce1, _ := RandomBytes(nonceSize)
	badMAC, _ := RandomBytes(macSize)
	forgedHello := authHelloMsg{
		Type:         "auth_hello",
		V:            ProtoVersion,
		AgentID:      "ag_strict",
		AgentVersion: "v0.7.0",
		ClientNonce:  nonce1,
		EphX25519Pub: xPriv.PublicKey().Bytes(),
		EphMLKEMEK:   mlPriv.EncapsulationKey().Bytes(),
		HelloMAC:     badMAC,
	}
	wsBad, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial forged: %v", err)
	}
	if err := writeHandshakeJSON(ctx, wsBad, forgedHello); err != nil {
		t.Fatalf("write forged hello: %v", err)
	}
	if _, _, err := wsBad.Read(ctx); err == nil {
		t.Fatalf("forged HelloMAC MUST close immediately without sending auth_challenge")
	}
	_ = wsBad.CloseNow()

	// 2. Downgraded v1 auth_hello MUST be rejected immediately.
	v1Hello := forgedHello
	v1Hello.V = 1
	wsV1, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial v1: %v", err)
	}
	if err := writeHandshakeJSON(ctx, wsV1, v1Hello); err != nil {
		t.Fatalf("write v1 hello: %v", err)
	}
	if _, _, err := wsV1.Read(ctx); err == nil {
		t.Fatalf("downgraded v1 handshake MUST be rejected")
	}
	_ = wsV1.CloseNow()

	// 3. Replaying an authenticated auth_hello nonce MUST be rejected by NonceCache.
	replayNonce, _ := RandomBytes(nonceSize)
	validHello := authHelloMsg{
		Type:         "auth_hello",
		V:            ProtoVersion,
		AgentID:      "ag_strict",
		AgentVersion: "v0.7.0",
		ClientNonce:  replayNonce,
		EphX25519Pub: xPriv.PublicKey().Bytes(),
		EphMLKEMEK:   mlPriv.EncapsulationKey().Bytes(),
		HelloMAC:     computeAuthHelloMAC(psk, ProtoVersion, "ag_strict", "v0.7.0", replayNonce, xPriv.PublicKey().Bytes(), mlPriv.EncapsulationKey().Bytes()),
	}
	wsFirst, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial first valid hello: %v", err)
	}
	if err := writeHandshakeJSON(ctx, wsFirst, validHello); err != nil {
		t.Fatalf("write first valid hello: %v", err)
	}
	// First attempt receives auth_challenge.
	if _, raw, err := wsFirst.Read(ctx); err != nil || len(raw) == 0 {
		t.Fatalf("expected auth_challenge on fresh authenticated hello, err=%v", err)
	}
	_ = wsFirst.CloseNow()

	// Second attempt replaying the exact same auth_hello MUST be rejected before auth_challenge.
	wsReplay, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial replay hello: %v", err)
	}
	if err := writeHandshakeJSON(ctx, wsReplay, validHello); err != nil {
		t.Fatalf("write replay hello: %v", err)
	}
	if _, _, err := wsReplay.Read(ctx); err == nil {
		t.Fatalf("replayed auth_hello nonce MUST be rejected without sending auth_challenge")
	}
	_ = wsReplay.CloseNow()

	// 4. Valid ClientAuth succeeds even under +365d server clock skew, and unknown RPC frame kind fails closed.
	wsOK, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial ok: %v", err)
	}
	sc, err := ClientAuth(ctx, wsOK, "ag_strict", "v0.7.0", psk)
	if err != nil {
		t.Fatalf("ClientAuth under skewed clock failed: %v", err)
	}
	// Send an unknown RPC frame kind over the encrypted channel -> server Session MUST fail closed.
	if err := sc.WriteFrame(ctx, []byte(`{"kind":"evil_unknown"}`)); err != nil {
		t.Fatalf("write unknown frame: %v", err)
	}
	_, readErr := sc.ReadFrame(ctx)
	if readErr == nil {
		t.Fatalf("expected server to close session on unknown RPC frame kind")
	}
	if errors.Is(readErr, context.DeadlineExceeded) {
		t.Fatalf("ReadFrame timed out instead of receiving immediate fail-closed close")
	}
	if gotStatus := websocket.CloseStatus(readErr); gotStatus != websocket.StatusPolicyViolation {
		t.Fatalf("expected StatusPolicyViolation close on unknown RPC kind, got status=%v err=%v", gotStatus, readErr)
	}
	select {
	case srvErr := <-sessionErrCh:
		if !errors.Is(srvErr, ErrFrameTampered) {
			t.Fatalf("expected server session closeErr ErrFrameTampered, got %v", srvErr)
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for server session close error")
	}
	_ = sc.Close(websocket.StatusNormalClosure, "")
}

func TestNonceCacheExpiredRefreshNotEvictedEarly(t *testing.T) {
	c := NewNonceCache(2, 10*time.Minute)
	n1, _ := RandomBytes(nonceSize)
	n2, _ := RandomBytes(nonceSize)
	n3, _ := RandomBytes(nonceSize)

	t0 := time.Unix(1_700_000_000, 0)
	if !c.CheckAndRecord(n1, t0) {
		t.Fatalf("n1 must be accepted initially")
	}
	if !c.CheckAndRecord(n2, t0.Add(5*time.Minute)) {
		t.Fatalf("n2 must be accepted initially")
	}
	// At t0+11m, n1 is expired while n2 is still active; refreshing n1 MUST move it to the tail.
	t1 := t0.Add(11 * time.Minute)
	if !c.CheckAndRecord(n1, t1) {
		t.Fatalf("expired n1 must be accepted on refresh")
	}
	// Inserting n3 at full capacity (2) MUST evict n2 (oldest), NOT freshly refreshed n1.
	if !c.CheckAndRecord(n3, t1.Add(time.Second)) {
		t.Fatalf("n3 must be accepted")
	}
	if c.CheckAndRecord(n1, t1.Add(2*time.Second)) {
		t.Fatalf("freshly refreshed n1 was prematurely evicted and allowed immediate replay")
	}
}
