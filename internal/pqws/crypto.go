package pqws

import (
	"container/list"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha3"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"sync"
	"time"
)

const (
	// ProtoVersion is the wire protocol version for the PQ-encrypted WebSocket channel.
	// v2 removes wall-clock coupling, adds pre-KEM HelloMAC authentication (anti-DoS / anti-enumeration),
	// and upgrades enrollment to a 2-phase commit handshake.
	ProtoVersion uint8 = 2

	// MaxHandshakeBytes caps any single plaintext handshake WebSocket frame (64 KiB).
	MaxHandshakeBytes = 64 << 10
	// MaxFramePayload caps any single decrypted application RPC frame (4 MiB).
	MaxFramePayload = 4 << 20

	// RekeyMaxAge forces a fresh ephemeral X25519 + ML-KEM-1024 handshake after 24 hours.
	RekeyMaxAge = 24 * time.Hour
	// RekeyMaxFrames forces a fresh ephemeral handshake after ~1M frames in either direction.
	RekeyMaxFrames uint64 = 1 << 20

	serverIdentityVersion byte = 1
	x25519KeySize              = 32
	mlkem1024SeedSize          = mlkem.SeedSize // 64 bytes
	mlkem1024EKSize            = mlkem.EncapsulationKeySize1024
	mlkem1024CTSize            = mlkem.CiphertextSize1024
	serverIdentityLen          = 1 + x25519KeySize + mlkem1024SeedSize
	aes256KeySize              = 32
	gcmNonceSize               = 12
	pskSize                    = 32
	nonceSize                  = 32
	macSize                    = 32

	dirClientToServer byte = 0x01
	dirServerToClient byte = 0x02

	domainServerPubPin = "subman-server-pub-v1"
	domainEnrollToken  = "subman-enroll-token-v1"
	domainEnrollTrans  = "subman-enroll-v2"
	domainAuthHello    = "subman-auth-hello-v2"
	domainSessionTrans = "subman-ws-v2"
)

var (
	ErrHandshakeFailed = errors.New("pqws handshake failed")
	ErrServerPinFailed = errors.New("server public key pin mismatch")
	ErrRekeyRequired   = errors.New("pqws session rekey required")
	ErrFrameTampered   = errors.New("pqws frame authentication or sequence check failed")
	ErrPayloadTooLarge = errors.New("pqws payload exceeds maximum size")
)

// ServerIdentity holds the Server's long-term hybrid post-quantum keypair
// (X25519 + ML-KEM-1024) used during one-time Agent enrollment to prevent MITM.
type ServerIdentity struct {
	X25519 *ecdh.PrivateKey
	MLKEM  *mlkem.DecapsulationKey1024
}

// GenerateServerIdentity generates a fresh hybrid X25519 + ML-KEM-1024 server identity.
func GenerateServerIdentity() (*ServerIdentity, error) {
	xPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate server x25519 key: %w", err)
	}
	mlPriv, err := mlkem.GenerateKey1024()
	if err != nil {
		return nil, fmt.Errorf("generate server mlkem1024 key: %w", err)
	}
	return &ServerIdentity{X25519: xPriv, MLKEM: mlPriv}, nil
}

// Serialize encodes the server identity into a compact 97-byte binary blob
// (version || x25519_priv_32 || mlkem1024_seed_64).
func (id *ServerIdentity) Serialize() []byte {
	xBytes := id.X25519.Bytes()
	defer ZeroBytes(xBytes)
	mlBytes := id.MLKEM.Bytes()
	defer ZeroBytes(mlBytes)
	out := make([]byte, 0, serverIdentityLen)
	out = append(out, serverIdentityVersion)
	out = append(out, xBytes...)
	out = append(out, mlBytes...)
	return out
}

// ParseServerIdentity decodes a serialized ServerIdentity blob.
func ParseServerIdentity(raw []byte) (*ServerIdentity, error) {
	if len(raw) != serverIdentityLen || raw[0] != serverIdentityVersion {
		return nil, errors.New("invalid serialized server identity")
	}
	xPriv, err := ecdh.X25519().NewPrivateKey(raw[1 : 1+x25519KeySize])
	if err != nil {
		return nil, fmt.Errorf("parse server x25519 key: %w", err)
	}
	mlPriv, err := mlkem.NewDecapsulationKey1024(raw[1+x25519KeySize:])
	if err != nil {
		return nil, fmt.Errorf("parse server mlkem1024 seed: %w", err)
	}
	return &ServerIdentity{X25519: xPriv, MLKEM: mlPriv}, nil
}

// PublicKeys returns the raw X25519 (32B) and ML-KEM-1024 (1568B) public keys.
func (id *ServerIdentity) PublicKeys() (x25519Pub, mlkemEK []byte) {
	return id.X25519.PublicKey().Bytes(), id.MLKEM.EncapsulationKey().Bytes()
}

// Pin returns the base64url-encoded SHA3-256 fingerprint of the Server's hybrid public keys.
func (id *ServerIdentity) Pin() string {
	xPub, mlEK := id.PublicKeys()
	return ComputeServerPubPin(xPub, mlEK)
}

// ComputeServerPubPin returns the canonical SHA3-256 fingerprint for (x25519Pub, mlkemEK).
func ComputeServerPubPin(x25519Pub, mlkemEK []byte) string {
	sum := transcriptHash(domainServerPubPin, x25519Pub, mlkemEK)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// VerifyServerPubPin checks (x25519Pub, mlkemEK) against expectedPin in constant time.
func VerifyServerPubPin(x25519Pub, mlkemEK []byte, expectedPin string) bool {
	if len(x25519Pub) != x25519KeySize || len(mlkemEK) != mlkem1024EKSize || expectedPin == "" {
		return false
	}
	actual := ComputeServerPubPin(x25519Pub, mlkemEK)
	return subtle.ConstantTimeCompare([]byte(actual), []byte(expectedPin)) == 1
}

// RandomBytes returns n cryptographically secure random bytes.
func RandomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

// HashEnrollToken returns the domain-separated hex SHA3-256 hash of a one-time enroll token.
func HashEnrollToken(token []byte) string {
	sum := transcriptHash(domainEnrollToken, token)
	return hex.EncodeToString(sum[:])
}

// EncryptAtRest encrypts plaintext using AES-256-GCM with a random 96-bit nonce and domain AAD.
func EncryptAtRest(masterKey, aad, plaintext []byte) ([]byte, error) {
	if len(masterKey) != aes256KeySize {
		return nil, errors.New("master key must be 32 bytes")
	}
	blk, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	nonce, err := RandomBytes(gcmNonceSize)
	if err != nil {
		return nil, err
	}
	out := make([]byte, gcmNonceSize, gcmNonceSize+len(plaintext)+aead.Overhead())
	copy(out, nonce)
	return aead.Seal(out, nonce, plaintext, aad), nil
}

// DecryptAtRest decrypts a ciphertext produced by EncryptAtRest.
func DecryptAtRest(masterKey, aad, ciphertext []byte) ([]byte, error) {
	if len(masterKey) != aes256KeySize {
		return nil, errors.New("master key must be 32 bytes")
	}
	blk, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	if len(ciphertext) < gcmNonceSize+aead.Overhead() {
		return nil, errors.New("ciphertext too short")
	}
	return aead.Open(nil, ciphertext[:gcmNonceSize], ciphertext[gcmNonceSize:], aad)
}

// ZeroBytes overwrites sensitive byte slices in memory.
func ZeroBytes(b []byte) {
	clear(b)
}

func transcriptHash(domain string, parts ...[]byte) [32]byte {
	h := sha3.New256()
	var lenBuf [4]byte
	writeChunk := func(p []byte) {
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(p))) //nolint:gosec // handshake chunks are bounded well below 4 GiB
		_, _ = h.Write(lenBuf[:])
		_, _ = h.Write(p)
	}
	writeChunk([]byte(domain))
	for _, p := range parts {
		writeChunk(p)
	}
	var out [32]byte
	h.Sum(out[:0])
	return out
}

func deriveKey(ikm, salt []byte, info string, n int) ([]byte, error) {
	return hkdf.Key(sha3.New256, ikm, salt, info, n)
}

func computeFinishedMAC(authKey []byte, label string, transcript [32]byte) []byte {
	mac := hmac.New(func() hash.Hash { return sha3.New256() }, authKey)
	_, _ = mac.Write([]byte(label))
	_, _ = mac.Write(transcript[:])
	return mac.Sum(nil)
}

func newAES256GCM(key []byte) (cipher.AEAD, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

func makeFrameNonce(dir byte, seq uint64) [gcmNonceSize]byte {
	var nonce [gcmNonceSize]byte
	nonce[0] = dir
	binary.BigEndian.PutUint64(nonce[4:], seq)
	return nonce
}

func makeFrameAAD(agentID string, dir byte, seq uint64) []byte {
	aad := make([]byte, 2+8+len(agentID))
	aad[0] = ProtoVersion
	aad[1] = dir
	binary.BigEndian.PutUint64(aad[2:10], seq)
	copy(aad[10:], agentID)
	return aad
}

func concatBytes(slices ...[]byte) []byte {
	total := 0
	for _, s := range slices {
		total += len(s)
	}
	out := make([]byte, 0, total)
	for _, s := range slices {
		out = append(out, s...)
	}
	return out
}

type nonceEntry struct {
	key [nonceSize]byte
	exp time.Time
}

// NonceCache is a bounded, concurrency-safe replay cache for authenticated client handshake nonces.
// Only nonces that have already passed HelloMAC verification are inserted so unauthenticated traffic
// can never pollute or evict legitimate entries.
type NonceCache struct {
	mu      sync.Mutex
	maxSize int
	ttl     time.Duration
	entries map[[nonceSize]byte]*list.Element
	order   *list.List
}

// NewNonceCache creates a bounded NonceCache (defaults: 4096 entries, 10m TTL).
func NewNonceCache(maxSize int, ttl time.Duration) *NonceCache {
	if maxSize <= 0 {
		maxSize = 4096
	}
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	return &NonceCache{
		maxSize: maxSize,
		ttl:     ttl,
		entries: make(map[[nonceSize]byte]*list.Element, min(maxSize, 256)),
		order:   list.New(),
	}
}

// CheckAndRecord returns true if nonce is fresh and records it; returns false if nonce was already seen
// within TTL or has an invalid length.
func (c *NonceCache) CheckAndRecord(nonce []byte, now time.Time) bool {
	if len(nonce) != nonceSize {
		return false
	}
	var key [nonceSize]byte
	copy(key[:], nonce)

	c.mu.Lock()
	defer c.mu.Unlock()

	if elem, ok := c.entries[key]; ok {
		ent, valid := elem.Value.(*nonceEntry)
		if valid && now.Before(ent.exp) {
			return false
		}
		if valid {
			// Expired entry is refreshed and moved to the tail so it is not prematurely evicted.
			ent.exp = now.Add(c.ttl)
			c.order.MoveToBack(elem)
			return true
		}
		c.order.Remove(elem)
		delete(c.entries, key)
	}

	if c.order.Len() >= c.maxSize {
		if oldest := c.order.Front(); oldest != nil {
			if ent, ok := oldest.Value.(*nonceEntry); ok {
				delete(c.entries, ent.key)
			}
			c.order.Remove(oldest)
		}
	}
	c.entries[key] = c.order.PushBack(&nonceEntry{
		key: key,
		exp: now.Add(c.ttl),
	})
	return true
}
