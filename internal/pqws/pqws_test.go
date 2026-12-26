package pqws

import (
	"bytes"
	"context"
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
