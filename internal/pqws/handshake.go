package pqws

import (
	"context"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	json "encoding/json/v2"
	"fmt"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// SecureConn is a mutually authenticated, post-quantum hybrid encrypted WebSocket frame channel.
// Each direction uses an independent AES-256-GCM key and strictly monotonic sequence counter.
type SecureConn struct {
	ws            *websocket.Conn
	agentID       string
	agentVersion  string
	establishedAt time.Time
	rekeyMaxAge   time.Duration
	rekeyMaxFrame uint64

	sendSem  chan struct{}
	sendAEAD cipher.AEAD
	sendDir  byte
	sendSeq  uint64

	recvMu   sync.Mutex
	recvAEAD cipher.AEAD
	recvDir  byte
	recvSeq  uint64
}

func newSecureConn(ws *websocket.Conn, agentID, agentVersion string, sendKey, recvKey []byte, sendDir, recvDir byte) (*SecureConn, error) {
	sAEAD, err := newAES256GCM(sendKey)
	if err != nil {
		return nil, err
	}
	rAEAD, err := newAES256GCM(recvKey)
	if err != nil {
		return nil, err
	}
	// Limit raw WebSocket reads to MaxFramePayload + 64B framing overhead.
	ws.SetReadLimit(int64(MaxFramePayload) + 64)
	return &SecureConn{
		ws:            ws,
		agentID:       agentID,
		agentVersion:  agentVersion,
		establishedAt: time.Now(),
		rekeyMaxAge:   RekeyMaxAge,
		rekeyMaxFrame: RekeyMaxFrames,
		sendSem:       make(chan struct{}, 1),
		sendAEAD:      sAEAD,
		sendDir:       sendDir,
		recvAEAD:      rAEAD,
		recvDir:       recvDir,
	}, nil
}

func (c *SecureConn) AgentID() string      { return c.agentID }
func (c *SecureConn) AgentVersion() string { return c.agentVersion }

// WriteFrame encrypts plaintext with AES-256-GCM and writes a binary WebSocket frame.
func (c *SecureConn) WriteFrame(ctx context.Context, plaintext []byte) error {
	if len(plaintext) > MaxFramePayload {
		return ErrPayloadTooLarge
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case c.sendSem <- struct{}{}:
		defer func() { <-c.sendSem }()
	case <-ctx.Done():
		return ctx.Err()
	}

	if c.sendSeq >= c.rekeyMaxFrame || time.Since(c.establishedAt) >= c.rekeyMaxAge {
		return ErrRekeyRequired
	}
	seq := c.sendSeq
	c.sendSeq++

	nonce := makeFrameNonce(c.sendDir, seq)
	aad := makeFrameAAD(c.agentID, c.sendDir, seq)
	buf := make([]byte, 8, 8+len(plaintext)+c.sendAEAD.Overhead())
	binary.BigEndian.PutUint64(buf[:8], seq)
	buf = c.sendAEAD.Seal(buf, nonce[:], plaintext, aad)
	if err := c.ws.Write(ctx, websocket.MessageBinary, buf); err != nil {
		// Once sendSeq has been consumed, close immediately so a skipped sequence number
		// can never be sent on a subsequent write.
		_ = c.ws.CloseNow()
		return err
	}
	return nil
}

// ReadFrame reads the next encrypted binary frame, verifying strict sequence order and GCM tag.
func (c *SecureConn) ReadFrame(ctx context.Context) ([]byte, error) {
	c.recvMu.Lock()
	defer c.recvMu.Unlock()

	if c.recvSeq >= c.rekeyMaxFrame || time.Since(c.establishedAt) >= c.rekeyMaxAge {
		return nil, ErrRekeyRequired
	}
	msgType, raw, err := c.ws.Read(ctx)
	if err != nil {
		return nil, err
	}
	if msgType != websocket.MessageBinary || len(raw) < 8+c.recvAEAD.Overhead() {
		return nil, ErrFrameTampered
	}
	seq := binary.BigEndian.Uint64(raw[:8])
	if seq != c.recvSeq {
		return nil, ErrFrameTampered
	}
	nonce := makeFrameNonce(c.recvDir, seq)
	aad := makeFrameAAD(c.agentID, c.recvDir, seq)
	plain, err := c.recvAEAD.Open(nil, nonce[:], raw[8:], aad)
	if err != nil {
		return nil, ErrFrameTampered
	}
	c.recvSeq++
	return plain, nil
}

// Close closes the underlying WebSocket connection.
func (c *SecureConn) Close(code websocket.StatusCode, reason string) error {
	return c.ws.Close(code, reason)
}

// --- Handshake wire messages (strict JSON v2 inside binary WS frames) ---

type handshakePeek struct {
	Type string `json:"type"`
}

type enrollHelloMsg struct {
	Type         string `json:"type"`
	V            uint8  `json:"v"`
	AgentID      string `json:"agent_id"`
	AgentVersion string `json:"agent_version,omitempty"`
	ClientNonce  []byte `json:"client_nonce"`
	EphX25519Pub []byte `json:"eph_x25519_pub"`
	EphMLKEMEK   []byte `json:"eph_mlkem_ek"`
}

type enrollChallengeMsg struct {
	Type            string `json:"type"`
	ServerNonce     []byte `json:"server_nonce"`
	StaticX25519Pub []byte `json:"static_x25519_pub"`
	StaticMLKEMEK   []byte `json:"static_mlkem_ek"`
	CtEphX25519     []byte `json:"ct_eph_x25519"`
	CtEphMLKEM      []byte `json:"ct_eph_mlkem"`
}

type enrollConfirmMsg struct {
	Type           string `json:"type"`
	CtStaticX25519 []byte `json:"ct_static_x25519"`
	CtStaticMLKEM  []byte `json:"ct_static_mlkem"`
	SealedPayload  []byte `json:"sealed_payload"` // AES-256-GCM(enroll_token_32 || client_entropy_32)
}

type enrollAckMsg struct {
	Type          string `json:"type"`
	SealedEntropy []byte `json:"sealed_entropy"` // AES-256-GCM(server_entropy_32)
	ServerMAC     []byte `json:"server_mac"`
}

type enrollDoneMsg struct {
	Type      string `json:"type"`
	ClientMAC []byte `json:"client_mac"`
}

type enrollCommittedMsg struct {
	Type      string `json:"type"`
	CommitMAC []byte `json:"commit_mac"`
}

type authHelloMsg struct {
	Type         string `json:"type"`
	V            uint8  `json:"v"`
	AgentID      string `json:"agent_id"`
	AgentVersion string `json:"agent_version,omitempty"`
	ClientNonce  []byte `json:"client_nonce"`
	EphX25519Pub []byte `json:"eph_x25519_pub"`
	EphMLKEMEK   []byte `json:"eph_mlkem_ek"`
	HelloMAC     []byte `json:"hello_mac"`
}

type authChallengeMsg struct {
	Type        string `json:"type"`
	ServerNonce []byte `json:"server_nonce"`
	CtEphX25519 []byte `json:"ct_eph_x25519"`
	CtEphMLKEM  []byte `json:"ct_eph_mlkem"`
	ServerMAC   []byte `json:"server_mac"`
}

type authFinishMsg struct {
	Type      string `json:"type"`
	ClientMAC []byte `json:"client_mac"`
}

func writeHandshakeJSON(ctx context.Context, ws *websocket.Conn, msg any) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return ws.Write(ctx, websocket.MessageBinary, raw)
}

func readHandshakeRaw(ctx context.Context, ws *websocket.Conn) ([]byte, error) {
	msgType, raw, err := ws.Read(ctx)
	if err != nil {
		return nil, err
	}
	if msgType != websocket.MessageBinary || len(raw) == 0 || len(raw) > MaxHandshakeBytes {
		return nil, ErrHandshakeFailed
	}
	return raw, nil
}

func unmarshalStrict(raw []byte, dst any) error {
	return json.Unmarshal(raw, dst, json.RejectUnknownMembers(true))
}

// --- Server-side callbacks ---

// PendingEnrollment holds the server's stored verification material for a pending agent.
type PendingEnrollment struct {
	ServerID        int64
	EnrollTokenHash string
	ExpiresAt       time.Time
}

// ActiveAgent holds the server's active agent credentials.
type ActiveAgent struct {
	ServerID int64
	AgentID  string
	PSK      []byte
}

// ServerHandshakeHooks supplies DB-backed lookup and atomic commit callbacks for ServerAcceptOrEnroll.
type ServerHandshakeHooks struct {
	Identity         *ServerIdentity
	Now              func() time.Time
	LookupPending    func(ctx context.Context, agentID string) (PendingEnrollment, error)
	CommitEnrollment func(ctx context.Context, agentID, expectedTokenHash string, psk []byte, agentVersion string) (int64, error)
	LookupActive     func(ctx context.Context, agentID string) (ActiveAgent, error)
	// CheckNonce optionally rejects replayed authenticated client nonces in auth_hello.
	CheckNonce func(nonce []byte, now time.Time) bool
}

// ServerAcceptResult describes the outcome of ServerAcceptOrEnroll.
type ServerAcceptResult struct {
	Enrolled bool        // true if one-time enrollment committed in DB (even if writing the final ack failed)
	ServerID int64       // database server ID
	Conn     *SecureConn // non-nil when Enrolled == false (authenticated steady-state tunnel)
}

// ServerAcceptOrEnroll executes either one-time Enrollment or steady-state PQ Auth handshake
// on an accepted WebSocket connection.
func ServerAcceptOrEnroll(ctx context.Context, ws *websocket.Conn, hooks ServerHandshakeHooks) (ServerAcceptResult, error) {
	ws.SetReadLimit(MaxHandshakeBytes)
	raw, err := readHandshakeRaw(ctx, ws)
	if err != nil {
		return ServerAcceptResult{}, fmt.Errorf("%w: read hello: %w", ErrHandshakeFailed, err)
	}
	var peek handshakePeek
	if err := json.Unmarshal(raw, &peek); err != nil {
		return ServerAcceptResult{}, ErrHandshakeFailed
	}
	switch peek.Type {
	case "enroll_hello":
		svID, err := serverHandleEnroll(ctx, ws, raw, hooks)
		if err != nil {
			if svID > 0 {
				return ServerAcceptResult{Enrolled: true, ServerID: svID}, err
			}
			return ServerAcceptResult{}, err
		}
		return ServerAcceptResult{Enrolled: true, ServerID: svID}, nil
	case "auth_hello":
		svID, conn, err := serverHandleAuth(ctx, ws, raw, hooks)
		if err != nil {
			return ServerAcceptResult{}, err
		}
		return ServerAcceptResult{Enrolled: false, ServerID: svID, Conn: conn}, nil
	default:
		return ServerAcceptResult{}, ErrHandshakeFailed
	}
}

func serverHandleEnroll(ctx context.Context, ws *websocket.Conn, helloRaw []byte, hooks ServerHandshakeHooks) (int64, error) {
	if hooks.Identity == nil || hooks.LookupPending == nil || hooks.CommitEnrollment == nil {
		return 0, ErrHandshakeFailed
	}
	var hello enrollHelloMsg
	if err := unmarshalStrict(helloRaw, &hello); err != nil {
		return 0, ErrHandshakeFailed
	}
	if hello.V != ProtoVersion || hello.AgentID == "" || len(hello.AgentVersion) > 128 ||
		len(hello.ClientNonce) != nonceSize ||
		len(hello.EphX25519Pub) != x25519KeySize || len(hello.EphMLKEMEK) != mlkem1024EKSize {
		return 0, ErrHandshakeFailed
	}

	nowFn := hooks.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	pending, err := hooks.LookupPending(ctx, hello.AgentID)
	if err != nil || pending.EnrollTokenHash == "" || !nowFn().Before(pending.ExpiresAt) {
		return 0, ErrHandshakeFailed
	}

	// Ephemeral hybrid KEM encapsulation to client's ephemeral keys.
	clientEphXPub, err := ecdh.X25519().NewPublicKey(hello.EphX25519Pub)
	if err != nil {
		return 0, ErrHandshakeFailed
	}
	clientEphMLKEM, err := mlkem.NewEncapsulationKey1024(hello.EphMLKEMEK)
	if err != nil {
		return 0, ErrHandshakeFailed
	}
	srvEphXPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return 0, err
	}
	ssEphX, err := srvEphXPriv.ECDH(clientEphXPub)
	if err != nil {
		return 0, ErrHandshakeFailed
	}
	defer ZeroBytes(ssEphX)
	ssEphML, ctEphML := clientEphMLKEM.Encapsulate()
	defer ZeroBytes(ssEphML)

	serverNonce, err := RandomBytes(nonceSize)
	if err != nil {
		return 0, err
	}
	staticXPub, staticMLEK := hooks.Identity.PublicKeys()
	ctEphX := srvEphXPriv.PublicKey().Bytes()

	if err := writeHandshakeJSON(ctx, ws, enrollChallengeMsg{
		Type:            "enroll_challenge",
		ServerNonce:     serverNonce,
		StaticX25519Pub: staticXPub,
		StaticMLKEMEK:   staticMLEK,
		CtEphX25519:     ctEphX,
		CtEphMLKEM:      ctEphML,
	}); err != nil {
		return 0, err
	}

	confirmRaw, err := readHandshakeRaw(ctx, ws)
	if err != nil {
		return 0, ErrHandshakeFailed
	}
	var confirm enrollConfirmMsg
	if err := unmarshalStrict(confirmRaw, &confirm); err != nil {
		return 0, ErrHandshakeFailed
	}
	if confirm.Type != "enroll_confirm" || len(confirm.CtStaticX25519) != x25519KeySize || len(confirm.CtStaticMLKEM) != mlkem1024CTSize {
		return 0, ErrHandshakeFailed
	}

	// Decapsulate client's static hybrid KEM ciphertexts using Server's long-term identity.
	cliStaticXPub, err := ecdh.X25519().NewPublicKey(confirm.CtStaticX25519)
	if err != nil {
		return 0, ErrHandshakeFailed
	}
	ssStaticX, err := hooks.Identity.X25519.ECDH(cliStaticXPub)
	if err != nil {
		return 0, ErrHandshakeFailed
	}
	defer ZeroBytes(ssStaticX)
	ssStaticML, err := hooks.Identity.MLKEM.Decapsulate(confirm.CtStaticMLKEM)
	if err != nil {
		return 0, ErrHandshakeFailed
	}
	defer ZeroBytes(ssStaticML)

	t1 := transcriptHash(domainEnrollTrans,
		[]byte{ProtoVersion}, []byte(hello.AgentID), []byte(hello.AgentVersion),
		hello.ClientNonce, hello.EphX25519Pub, hello.EphMLKEMEK,
		serverNonce, staticXPub, staticMLEK, ctEphX, ctEphML,
		confirm.CtStaticX25519, confirm.CtStaticMLKEM,
	)
	enrollIKM := concatBytes(ssEphX, ssEphML, ssStaticX, ssStaticML)
	defer ZeroBytes(enrollIKM)

	c2sKey, err := deriveKey(enrollIKM, t1[:], "enroll-c2s-v1", aes256KeySize)
	if err != nil {
		return 0, err
	}
	defer ZeroBytes(c2sKey)
	s2cKey, err := deriveKey(enrollIKM, t1[:], "enroll-s2c-v1", aes256KeySize)
	if err != nil {
		return 0, err
	}
	defer ZeroBytes(s2cKey)

	c2sAEAD, err := newAES256GCM(c2sKey)
	if err != nil {
		return 0, err
	}
	c2sNonce := makeFrameNonce(dirClientToServer, 0)
	payload, err := c2sAEAD.Open(nil, c2sNonce[:], confirm.SealedPayload, t1[:])
	if err != nil || len(payload) != 64 {
		return 0, ErrHandshakeFailed
	}
	defer ZeroBytes(payload)

	enrollToken := payload[:32]
	clientEntropy := payload[32:64]
	computedHash := HashEnrollToken(enrollToken)
	if subtle.ConstantTimeCompare([]byte(computedHash), []byte(pending.EnrollTokenHash)) != 1 {
		return 0, ErrHandshakeFailed
	}

	serverEntropy, err := RandomBytes(32)
	if err != nil {
		return 0, err
	}
	defer ZeroBytes(serverEntropy)

	pskInput := concatBytes(enrollIKM, enrollToken, clientEntropy, serverEntropy)
	defer ZeroBytes(pskInput)
	agentPSK, err := deriveKey(pskInput, t1[:], "agent-psk-v1", pskSize)
	if err != nil {
		return 0, err
	}
	defer ZeroBytes(agentPSK)

	ackAuthKey, err := deriveKey(pskInput, t1[:], "enroll-ack-auth-v1", aes256KeySize)
	if err != nil {
		return 0, err
	}
	defer ZeroBytes(ackAuthKey)

	// 2-Phase Commit enrollment: send enroll_ack BEFORE burning the one-time token so
	// packet loss on enroll_ack or client disk errors leave the token reusable until the
	// client verifies ServerMAC, stages its 0600 identity file, and returns enroll_done.
	s2cAEAD, err := newAES256GCM(s2cKey)
	if err != nil {
		return 0, err
	}
	s2cNonce := makeFrameNonce(dirServerToClient, 0)
	sealedEntropy := s2cAEAD.Seal(nil, s2cNonce[:], serverEntropy, t1[:])
	serverMAC := computeFinishedMAC(ackAuthKey, "enroll-server-finished", t1)

	if err := writeHandshakeJSON(ctx, ws, enrollAckMsg{
		Type:          "enroll_ack",
		SealedEntropy: sealedEntropy,
		ServerMAC:     serverMAC,
	}); err != nil {
		return 0, err
	}

	doneRaw, err := readHandshakeRaw(ctx, ws)
	if err != nil {
		return 0, ErrHandshakeFailed
	}
	var done enrollDoneMsg
	if err := unmarshalStrict(doneRaw, &done); err != nil {
		return 0, ErrHandshakeFailed
	}
	if done.Type != "enroll_done" || len(done.ClientMAC) != macSize {
		return 0, ErrHandshakeFailed
	}
	wantClientDoneMAC := computeFinishedMAC(ackAuthKey, "enroll-client-done", t1)
	if !hmac.Equal(done.ClientMAC, wantClientDoneMAC) {
		return 0, ErrHandshakeFailed
	}
	if !nowFn().Before(pending.ExpiresAt) {
		return 0, ErrHandshakeFailed
	}

	// Atomically burn enroll_token_hash and commit encrypted agent_psk once client confirms ready.
	svID, err := hooks.CommitEnrollment(ctx, hello.AgentID, pending.EnrollTokenHash, agentPSK, hello.AgentVersion)
	if err != nil {
		return 0, ErrHandshakeFailed
	}

	commitMAC := computeFinishedMAC(ackAuthKey, "enroll-server-committed", t1)
	if err := writeHandshakeJSON(ctx, ws, enrollCommittedMsg{
		Type:      "enroll_committed",
		CommitMAC: commitMAC,
	}); err != nil {
		// Return svID alongside the write error so the caller knows CommitEnrollment already committed.
		return svID, err
	}
	return svID, nil
}

// ClientEnroll performs one-time post-quantum enrollment against the server, verifying
// serverPubPin before sending the encrypted enrollToken, and returns the derived 256-bit agent PSK.
func ClientEnroll(ctx context.Context, ws *websocket.Conn, agentID, agentVersion, serverPubPin string, enrollToken []byte) ([]byte, error) {
	return ClientEnrollWithPrepare(ctx, ws, agentID, agentVersion, serverPubPin, enrollToken, nil)
}

// ClientEnrollWithPrepare executes 2-phase commit post-quantum enrollment.
// When onPrepare is non-nil, it is invoked with the freshly derived 256-bit PSK AFTER
// ServerMAC verification and BEFORE sending enroll_done so the caller can stage and fsync
// its 0600 identity file before the server burns the one-time enroll token.
func ClientEnrollWithPrepare(
	ctx context.Context,
	ws *websocket.Conn,
	agentID, agentVersion, serverPubPin string,
	enrollToken []byte,
	onPrepare func(psk []byte) error,
) ([]byte, error) {
	if agentID == "" || serverPubPin == "" || len(enrollToken) != 32 {
		return nil, ErrHandshakeFailed
	}
	ws.SetReadLimit(MaxHandshakeBytes)

	cliEphXPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	cliEphMLPriv, err := mlkem.GenerateKey1024()
	if err != nil {
		return nil, err
	}
	clientNonce, err := RandomBytes(nonceSize)
	if err != nil {
		return nil, err
	}
	ephXPub := cliEphXPriv.PublicKey().Bytes()
	ephMLEK := cliEphMLPriv.EncapsulationKey().Bytes()

	if err := writeHandshakeJSON(ctx, ws, enrollHelloMsg{
		Type:         "enroll_hello",
		V:            ProtoVersion,
		AgentID:      agentID,
		AgentVersion: agentVersion,
		ClientNonce:  clientNonce,
		EphX25519Pub: ephXPub,
		EphMLKEMEK:   ephMLEK,
	}); err != nil {
		return nil, err
	}

	chalRaw, err := readHandshakeRaw(ctx, ws)
	if err != nil {
		return nil, fmt.Errorf("%w: read challenge: %w", ErrHandshakeFailed, err)
	}
	var chal enrollChallengeMsg
	if err := unmarshalStrict(chalRaw, &chal); err != nil {
		return nil, ErrHandshakeFailed
	}
	if chal.Type != "enroll_challenge" || len(chal.ServerNonce) != nonceSize ||
		len(chal.CtEphX25519) != x25519KeySize || len(chal.CtEphMLKEM) != mlkem1024CTSize {
		return nil, ErrHandshakeFailed
	}

	// Pin verification prevents any active MITM (including edge proxy tampering).
	if !VerifyServerPubPin(chal.StaticX25519Pub, chal.StaticMLKEMEK, serverPubPin) {
		return nil, ErrServerPinFailed
	}

	// Decapsulate ephemeral hybrid secrets.
	srvEphXPub, err := ecdh.X25519().NewPublicKey(chal.CtEphX25519)
	if err != nil {
		return nil, ErrHandshakeFailed
	}
	ssEphX, err := cliEphXPriv.ECDH(srvEphXPub)
	if err != nil {
		return nil, ErrHandshakeFailed
	}
	defer ZeroBytes(ssEphX)
	ssEphML, err := cliEphMLPriv.Decapsulate(chal.CtEphMLKEM)
	if err != nil {
		return nil, ErrHandshakeFailed
	}
	defer ZeroBytes(ssEphML)

	// Encapsulate to server's pinned static hybrid public keys.
	srvStaticXPub, err := ecdh.X25519().NewPublicKey(chal.StaticX25519Pub)
	if err != nil {
		return nil, ErrHandshakeFailed
	}
	srvStaticMLKEM, err := mlkem.NewEncapsulationKey1024(chal.StaticMLKEMEK)
	if err != nil {
		return nil, ErrHandshakeFailed
	}
	cliStaticXPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	ssStaticX, err := cliStaticXPriv.ECDH(srvStaticXPub)
	if err != nil {
		return nil, ErrHandshakeFailed
	}
	defer ZeroBytes(ssStaticX)
	ssStaticML, ctStaticML := srvStaticMLKEM.Encapsulate()
	defer ZeroBytes(ssStaticML)
	ctStaticX := cliStaticXPriv.PublicKey().Bytes()

	t1 := transcriptHash(domainEnrollTrans,
		[]byte{ProtoVersion}, []byte(agentID), []byte(agentVersion),
		clientNonce, ephXPub, ephMLEK,
		chal.ServerNonce, chal.StaticX25519Pub, chal.StaticMLKEMEK, chal.CtEphX25519, chal.CtEphMLKEM,
		ctStaticX, ctStaticML,
	)
	enrollIKM := concatBytes(ssEphX, ssEphML, ssStaticX, ssStaticML)
	defer ZeroBytes(enrollIKM)

	c2sKey, err := deriveKey(enrollIKM, t1[:], "enroll-c2s-v1", aes256KeySize)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(c2sKey)
	s2cKey, err := deriveKey(enrollIKM, t1[:], "enroll-s2c-v1", aes256KeySize)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(s2cKey)

	clientEntropy, err := RandomBytes(32)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(clientEntropy)

	plainPayload := make([]byte, 64)
	copy(plainPayload[:32], enrollToken)
	copy(plainPayload[32:], clientEntropy)
	defer ZeroBytes(plainPayload)

	c2sAEAD, err := newAES256GCM(c2sKey)
	if err != nil {
		return nil, err
	}
	c2sNonce := makeFrameNonce(dirClientToServer, 0)
	sealedPayload := c2sAEAD.Seal(nil, c2sNonce[:], plainPayload, t1[:])

	if err := writeHandshakeJSON(ctx, ws, enrollConfirmMsg{
		Type:           "enroll_confirm",
		CtStaticX25519: ctStaticX,
		CtStaticMLKEM:  ctStaticML,
		SealedPayload:  sealedPayload,
	}); err != nil {
		return nil, err
	}

	ackRaw, err := readHandshakeRaw(ctx, ws)
	if err != nil {
		return nil, fmt.Errorf("%w: read enroll ack: %w", ErrHandshakeFailed, err)
	}
	var ack enrollAckMsg
	if err := unmarshalStrict(ackRaw, &ack); err != nil {
		return nil, ErrHandshakeFailed
	}
	if ack.Type != "enroll_ack" || len(ack.ServerMAC) != macSize {
		return nil, ErrHandshakeFailed
	}

	s2cAEAD, err := newAES256GCM(s2cKey)
	if err != nil {
		return nil, err
	}
	s2cNonce := makeFrameNonce(dirServerToClient, 0)
	serverEntropy, err := s2cAEAD.Open(nil, s2cNonce[:], ack.SealedEntropy, t1[:])
	if err != nil || len(serverEntropy) != 32 {
		return nil, ErrHandshakeFailed
	}
	defer ZeroBytes(serverEntropy)

	pskInput := concatBytes(enrollIKM, enrollToken, clientEntropy, serverEntropy)
	defer ZeroBytes(pskInput)

	ackAuthKey, err := deriveKey(pskInput, t1[:], "enroll-ack-auth-v1", aes256KeySize)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(ackAuthKey)

	wantServerMAC := computeFinishedMAC(ackAuthKey, "enroll-server-finished", t1)
	if !hmac.Equal(ack.ServerMAC, wantServerMAC) {
		return nil, ErrHandshakeFailed
	}

	agentPSK, err := deriveKey(pskInput, t1[:], "agent-psk-v1", pskSize)
	if err != nil {
		return nil, err
	}

	if onPrepare != nil {
		if err := onPrepare(agentPSK); err != nil {
			ZeroBytes(agentPSK)
			return nil, err
		}
	}

	clientDoneMAC := computeFinishedMAC(ackAuthKey, "enroll-client-done", t1)
	if err := writeHandshakeJSON(ctx, ws, enrollDoneMsg{
		Type:      "enroll_done",
		ClientMAC: clientDoneMAC,
	}); err != nil {
		ZeroBytes(agentPSK)
		return nil, err
	}

	committedRaw, err := readHandshakeRaw(ctx, ws)
	if err != nil {
		ZeroBytes(agentPSK)
		return nil, fmt.Errorf("%w: read enroll committed: %w", ErrHandshakeFailed, err)
	}
	var committed enrollCommittedMsg
	if err := unmarshalStrict(committedRaw, &committed); err != nil {
		ZeroBytes(agentPSK)
		return nil, ErrHandshakeFailed
	}
	if committed.Type != "enroll_committed" || len(committed.CommitMAC) != macSize {
		ZeroBytes(agentPSK)
		return nil, ErrHandshakeFailed
	}
	wantCommitMAC := computeFinishedMAC(ackAuthKey, "enroll-server-committed", t1)
	if !hmac.Equal(committed.CommitMAC, wantCommitMAC) {
		ZeroBytes(agentPSK)
		return nil, ErrHandshakeFailed
	}

	return agentPSK, nil
}

var dummyAuthPSK [pskSize]byte

func computeAuthHelloMAC(psk []byte, v uint8, agentID, agentVersion string, clientNonce, ephX25519Pub, ephMLKEMEK []byte) []byte {
	th := transcriptHash(domainAuthHello,
		[]byte{v}, []byte(agentID), []byte(agentVersion),
		clientNonce, ephX25519Pub, ephMLKEMEK,
	)
	return computeFinishedMAC(psk, "auth-hello-mac-v2", th)
}

func serverHandleAuth(ctx context.Context, ws *websocket.Conn, helloRaw []byte, hooks ServerHandshakeHooks) (int64, *SecureConn, error) {
	if hooks.LookupActive == nil {
		return 0, nil, ErrHandshakeFailed
	}
	var hello authHelloMsg
	if err := unmarshalStrict(helloRaw, &hello); err != nil {
		return 0, nil, ErrHandshakeFailed
	}
	if hello.V != ProtoVersion || hello.AgentID == "" || len(hello.AgentVersion) > 128 ||
		len(hello.ClientNonce) != nonceSize ||
		len(hello.EphX25519Pub) != x25519KeySize || len(hello.EphMLKEMEK) != mlkem1024EKSize ||
		len(hello.HelloMAC) != macSize {
		return 0, nil, ErrHandshakeFailed
	}

	active, err := hooks.LookupActive(ctx, hello.AgentID)
	if err != nil || len(active.PSK) != pskSize {
		// Equalize MAC computation work so missing/revoked agent_id does not skip SHA3-HMAC.
		_ = computeAuthHelloMAC(dummyAuthPSK[:], hello.V, hello.AgentID, hello.AgentVersion, hello.ClientNonce, hello.EphX25519Pub, hello.EphMLKEMEK)
		return 0, nil, ErrHandshakeFailed
	}
	defer ZeroBytes(active.PSK)

	// Verify HelloMAC BEFORE executing any asymmetric X25519/ML-KEM computation or sending a challenge.
	// This prevents unauthenticated PQ CPU amplification and eliminates agent_id enumeration oracles.
	wantHelloMAC := computeAuthHelloMAC(active.PSK, hello.V, hello.AgentID, hello.AgentVersion, hello.ClientNonce, hello.EphX25519Pub, hello.EphMLKEMEK)
	if !hmac.Equal(hello.HelloMAC, wantHelloMAC) {
		return 0, nil, ErrHandshakeFailed
	}

	nowFn := hooks.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	if hooks.CheckNonce != nil && !hooks.CheckNonce(hello.ClientNonce, nowFn()) {
		return 0, nil, ErrHandshakeFailed
	}

	cliEphXPub, err := ecdh.X25519().NewPublicKey(hello.EphX25519Pub)
	if err != nil {
		return 0, nil, ErrHandshakeFailed
	}
	cliEphMLKEM, err := mlkem.NewEncapsulationKey1024(hello.EphMLKEMEK)
	if err != nil {
		return 0, nil, ErrHandshakeFailed
	}
	srvEphXPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return 0, nil, err
	}
	ssEphX, err := srvEphXPriv.ECDH(cliEphXPub)
	if err != nil {
		return 0, nil, ErrHandshakeFailed
	}
	defer ZeroBytes(ssEphX)
	ssEphML, ctEphML := cliEphMLKEM.Encapsulate()
	defer ZeroBytes(ssEphML)

	serverNonce, err := RandomBytes(nonceSize)
	if err != nil {
		return 0, nil, err
	}
	ctEphX := srvEphXPriv.PublicKey().Bytes()

	t := transcriptHash(domainSessionTrans,
		[]byte{ProtoVersion}, []byte(hello.AgentID), []byte(hello.AgentVersion),
		hello.ClientNonce, hello.EphX25519Pub, hello.EphMLKEMEK, hello.HelloMAC,
		serverNonce, ctEphX, ctEphML,
	)
	ikm := concatBytes(ssEphX, ssEphML, active.PSK)
	defer ZeroBytes(ikm)

	authKey, err := deriveKey(ikm, t[:], "ws-auth-v2", aes256KeySize)
	if err != nil {
		return 0, nil, err
	}
	defer ZeroBytes(authKey)
	c2sKey, err := deriveKey(ikm, t[:], "ws-c2s-v2", aes256KeySize)
	if err != nil {
		return 0, nil, err
	}
	defer ZeroBytes(c2sKey)
	s2cKey, err := deriveKey(ikm, t[:], "ws-s2c-v2", aes256KeySize)
	if err != nil {
		return 0, nil, err
	}
	defer ZeroBytes(s2cKey)

	serverMAC := computeFinishedMAC(authKey, "server-finished", t)
	if err := writeHandshakeJSON(ctx, ws, authChallengeMsg{
		Type:        "auth_challenge",
		ServerNonce: serverNonce,
		CtEphX25519: ctEphX,
		CtEphMLKEM:  ctEphML,
		ServerMAC:   serverMAC,
	}); err != nil {
		return 0, nil, err
	}

	finRaw, err := readHandshakeRaw(ctx, ws)
	if err != nil {
		return 0, nil, ErrHandshakeFailed
	}
	var fin authFinishMsg
	if err := unmarshalStrict(finRaw, &fin); err != nil {
		return 0, nil, ErrHandshakeFailed
	}
	if fin.Type != "auth_finish" || len(fin.ClientMAC) != macSize {
		return 0, nil, ErrHandshakeFailed
	}
	wantClientMAC := computeFinishedMAC(authKey, "client-finished", t)
	if !hmac.Equal(fin.ClientMAC, wantClientMAC) {
		return 0, nil, ErrHandshakeFailed
	}

	// Server sends with s2cKey/dirServerToClient and receives with c2sKey/dirClientToServer.
	sc, err := newSecureConn(ws, hello.AgentID, hello.AgentVersion, s2cKey, c2sKey, dirServerToClient, dirClientToServer)
	if err != nil {
		return 0, nil, err
	}
	return active.ServerID, sc, nil
}

// ClientAuth executes the 1.5-RTT post-quantum hybrid authenticated session handshake
// with pre-KEM HelloMAC authentication and zero wall-clock dependency.
func ClientAuth(ctx context.Context, ws *websocket.Conn, agentID, agentVersion string, psk []byte) (*SecureConn, error) {
	if agentID == "" || len(psk) != pskSize {
		return nil, ErrHandshakeFailed
	}
	ws.SetReadLimit(MaxHandshakeBytes)

	cliEphXPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	cliEphMLPriv, err := mlkem.GenerateKey1024()
	if err != nil {
		return nil, err
	}
	clientNonce, err := RandomBytes(nonceSize)
	if err != nil {
		return nil, err
	}
	ephXPub := cliEphXPriv.PublicKey().Bytes()
	ephMLEK := cliEphMLPriv.EncapsulationKey().Bytes()
	helloMAC := computeAuthHelloMAC(psk, ProtoVersion, agentID, agentVersion, clientNonce, ephXPub, ephMLEK)

	if err := writeHandshakeJSON(ctx, ws, authHelloMsg{
		Type:         "auth_hello",
		V:            ProtoVersion,
		AgentID:      agentID,
		AgentVersion: agentVersion,
		ClientNonce:  clientNonce,
		EphX25519Pub: ephXPub,
		EphMLKEMEK:   ephMLEK,
		HelloMAC:     helloMAC,
	}); err != nil {
		return nil, err
	}

	chalRaw, err := readHandshakeRaw(ctx, ws)
	if err != nil {
		return nil, fmt.Errorf("%w: read auth challenge: %w", ErrHandshakeFailed, err)
	}
	var chal authChallengeMsg
	if err := unmarshalStrict(chalRaw, &chal); err != nil {
		return nil, ErrHandshakeFailed
	}
	if chal.Type != "auth_challenge" || len(chal.ServerNonce) != nonceSize ||
		len(chal.CtEphX25519) != x25519KeySize || len(chal.CtEphMLKEM) != mlkem1024CTSize || len(chal.ServerMAC) != macSize {
		return nil, ErrHandshakeFailed
	}

	srvEphXPub, err := ecdh.X25519().NewPublicKey(chal.CtEphX25519)
	if err != nil {
		return nil, ErrHandshakeFailed
	}
	ssEphX, err := cliEphXPriv.ECDH(srvEphXPub)
	if err != nil {
		return nil, ErrHandshakeFailed
	}
	defer ZeroBytes(ssEphX)
	ssEphML, err := cliEphMLPriv.Decapsulate(chal.CtEphMLKEM)
	if err != nil {
		return nil, ErrHandshakeFailed
	}
	defer ZeroBytes(ssEphML)

	t := transcriptHash(domainSessionTrans,
		[]byte{ProtoVersion}, []byte(agentID), []byte(agentVersion),
		clientNonce, ephXPub, ephMLEK, helloMAC,
		chal.ServerNonce, chal.CtEphX25519, chal.CtEphMLKEM,
	)
	ikm := concatBytes(ssEphX, ssEphML, psk)
	defer ZeroBytes(ikm)

	authKey, err := deriveKey(ikm, t[:], "ws-auth-v2", aes256KeySize)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(authKey)
	c2sKey, err := deriveKey(ikm, t[:], "ws-c2s-v2", aes256KeySize)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(c2sKey)
	s2cKey, err := deriveKey(ikm, t[:], "ws-s2c-v2", aes256KeySize)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(s2cKey)

	wantServerMAC := computeFinishedMAC(authKey, "server-finished", t)
	if !hmac.Equal(chal.ServerMAC, wantServerMAC) {
		return nil, ErrHandshakeFailed
	}

	clientMAC := computeFinishedMAC(authKey, "client-finished", t)
	if err := writeHandshakeJSON(ctx, ws, authFinishMsg{
		Type:      "auth_finish",
		ClientMAC: clientMAC,
	}); err != nil {
		return nil, err
	}

	// Client sends with c2sKey/dirClientToServer and receives with s2cKey/dirServerToClient.
	return newSecureConn(ws, agentID, agentVersion, c2sKey, s2cKey, dirClientToServer, dirServerToClient)
}
