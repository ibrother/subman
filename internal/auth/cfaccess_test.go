package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	json "encoding/json/v2"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func signTestJWT(t *testing.T, priv *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	hdrBytes, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": kid, "typ": "JWT"})
	payBytes, _ := json.Marshal(claims)
	h := base64.RawURLEncoding.EncodeToString(hdrBytes)
	p := base64.RawURLEncoding.EncodeToString(payBytes)
	signingInput := h + "." + p
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestCFAccessVerifier(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("gen rsa key: %v", err)
	}
	const kid = "test-kid-1"
	jwksBody, _ := json.Marshal(map[string]any{
		"keys": []map[string]string{{
			"kid": kid,
			"kty": "RSA",
			"alg": "RS256",
			"n":   base64.RawURLEncoding.EncodeToString(priv.PublicKey.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.PublicKey.E)).Bytes()),
		}},
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwksBody)
	}))
	defer srv.Close()

	v := NewCFAccessVerifier("demo.cloudflareaccess.com", "aud-tag-123")
	v.certsURL = srv.URL

	// Valid token passes.
	tok := signTestJWT(t, priv, kid, map[string]any{
		"iss":   "https://demo.cloudflareaccess.com",
		"aud":   []string{"aud-tag-123"},
		"email": "Alice@Example.com",
		"exp":   time.Now().Add(10 * time.Minute).Unix(),
	})
	email, err := v.VerifyToken(context.Background(), tok)
	if err != nil || email != "alice@example.com" {
		t.Fatalf("expected alice@example.com, got %q err=%v", email, err)
	}

	// Wrong audience rejected.
	badAud := signTestJWT(t, priv, kid, map[string]any{
		"iss":   "https://demo.cloudflareaccess.com",
		"aud":   []string{"other-aud"},
		"email": "alice@example.com",
		"exp":   time.Now().Add(10 * time.Minute).Unix(),
	})
	if _, err := v.VerifyToken(context.Background(), badAud); err == nil {
		t.Fatalf("expected audience mismatch error")
	}

	// Expired token rejected.
	expired := signTestJWT(t, priv, kid, map[string]any{
		"iss":   "https://demo.cloudflareaccess.com",
		"aud":   []string{"aud-tag-123"},
		"email": "alice@example.com",
		"exp":   time.Now().Add(-5 * time.Minute).Unix(),
	})
	if _, err := v.VerifyToken(context.Background(), expired); err == nil {
		t.Fatalf("expected expired error")
	}

	// Service Token JWT: accepted by VerifyServiceToken, rejected by human VerifyToken (no email).
	svcTok := signTestJWT(t, priv, kid, map[string]any{
		"iss":         "https://demo.cloudflareaccess.com",
		"aud":         []string{"aud-tag-123"},
		"common_name": "abcd1234.access",
		"type":        "service",
		"exp":         time.Now().Add(10 * time.Minute).Unix(),
	})
	if _, err := v.VerifyToken(context.Background(), svcTok); err == nil {
		t.Fatalf("expected Service Token JWT to be rejected by human VerifyToken")
	}
	cn, err := v.VerifyServiceToken(context.Background(), svcTok, "abcd1234.access")
	if err != nil || cn != "abcd1234.access" {
		t.Fatalf("expected valid service token cn, got %q err=%v", cn, err)
	}
	if _, err := v.VerifyServiceToken(context.Background(), svcTok, "other.access"); err == nil {
		t.Fatalf("expected client id mismatch error")
	}
	// Human JWT without common_name must be rejected by VerifyServiceToken.
	if _, err := v.VerifyServiceToken(context.Background(), tok, "abcd1234.access"); err == nil {
		t.Fatalf("expected human JWT to be rejected by VerifyServiceToken")
	}

	// VerifyTokenWithExpiry returns the exact JWT exp timestamp.
	wantExp := time.Now().Add(10 * time.Minute).UTC().Truncate(time.Second)
	expTok := signTestJWT(t, priv, kid, map[string]any{
		"iss":   "https://demo.cloudflareaccess.com",
		"aud":   []string{"aud-tag-123"},
		"email": "alice@example.com",
		"exp":   wantExp.Unix(),
	})
	gotEmail, gotExp, err := v.VerifyTokenWithExpiry(context.Background(), expTok)
	if err != nil || gotEmail != "alice@example.com" || !gotExp.Equal(wantExp) {
		t.Fatalf("expected email=alice@example.com exp=%v, got %q %v err=%v", wantExp, gotEmail, gotExp, err)
	}
}

func TestCFAccessVerifierNoRedirectAndNonBlockingRefresh(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("gen rsa key: %v", err)
	}
	const kid = "cached-kid"

	// 1. Redirect from JWKS endpoint must be rejected (no SSRF redirect following).
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1/evil", http.StatusFound)
	}))
	defer redirSrv.Close()

	vRedir := NewCFAccessVerifier("demo.cloudflareaccess.com", "aud-tag-123")
	vRedir.certsURL = redirSrv.URL
	tok := signTestJWT(t, priv, kid, map[string]any{
		"iss":   "https://demo.cloudflareaccess.com",
		"aud":   []string{"aud-tag-123"},
		"email": "alice@example.com",
		"exp":   time.Now().Add(10 * time.Minute).Unix(),
	})
	if _, err := vRedir.VerifyToken(context.Background(), tok); err == nil {
		t.Fatalf("expected redirect from JWKS endpoint to be rejected")
	}

	// 2. While a slow refresh is in flight for an unknown kid, cached-key verifications must not block.
	gate := make(chan struct{})
	inHandler := make(chan struct{}, 1)
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case inHandler <- struct{}{}:
		default:
		}
		<-gate
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer slowSrv.Close()

	v := NewCFAccessVerifier("demo.cloudflareaccess.com", "aud-tag-123")
	v.certsURL = slowSrv.URL
	v.mu.Lock()
	v.keys[kid] = &priv.PublicKey
	v.fetchedAt = time.Now()
	v.mu.Unlock()

	missTok := signTestJWT(t, priv, "unknown-kid", map[string]any{
		"iss":   "https://demo.cloudflareaccess.com",
		"aud":   []string{"aud-tag-123"},
		"email": "alice@example.com",
		"exp":   time.Now().Add(10 * time.Minute).Unix(),
	})
	missDone := make(chan struct{})
	go func() {
		defer close(missDone)
		_, _ = v.VerifyToken(context.Background(), missTok)
	}()

	select {
	case <-inHandler:
	case <-time.After(2 * time.Second):
		t.Fatalf("slow JWKS handler was not reached")
	}

	// Cached key must verify immediately without blocking behind the slow network fetch.
	verifyDone := make(chan error, 1)
	go func() {
		_, err := v.VerifyToken(context.Background(), tok)
		verifyDone <- err
	}()
	select {
	case err := <-verifyDone:
		if err != nil {
			t.Fatalf("expected cached verification to succeed during slow refresh, got: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("cached key verification blocked while JWKS refresh was in flight")
	}

	close(gate)
	<-missDone
}

func TestCFAccessVerifierStaleOutageBackoffAndStrictJWK(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("gen rsa key: %v", err)
	}
	const kid = "cached-kid"

	// 1. Stale cached key (>5m) during CF certs outage must back off for 10s (no refresh storm).
	var hits int
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failSrv.Close()

	v := NewCFAccessVerifier("demo.cloudflareaccess.com", "aud-tag-123")
	v.certsURL = failSrv.URL
	v.mu.Lock()
	v.keys[kid] = &priv.PublicKey
	v.fetchedAt = time.Now().Add(-10 * time.Minute)
	v.mu.Unlock()

	tok := signTestJWT(t, priv, kid, map[string]any{
		"iss":   "https://demo.cloudflareaccess.com",
		"aud":   []string{"aud-tag-123"},
		"email": "alice@example.com",
		"exp":   time.Now().Add(10 * time.Minute).Unix(),
	})
	for i := range 5 {
		if _, err := v.VerifyToken(context.Background(), tok); err != nil {
			t.Fatalf("call %d expected fallback to cached key, got err=%v", i, err)
		}
	}
	if hits != 1 {
		t.Fatalf("expected exactly 1 JWKS refresh attempt within 10s cooldown, got %d", hits)
	}

	// 2. Reject zero-padded short RSA modulus and non-sig (use="enc") JWKs.
	paddedShort := make([]byte, 256)
	paddedShort[255] = 0x05 // 3-bit modulus padded to 256 bytes
	badJWKS, _ := json.Marshal(map[string]any{
		"keys": []map[string]string{
			{
				"kid": "padded-weak",
				"kty": "RSA",
				"alg": "RS256",
				"use": "sig",
				"n":   base64.RawURLEncoding.EncodeToString(paddedShort),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(65537).Bytes()),
			},
			{
				"kid": "enc-only",
				"kty": "RSA",
				"alg": "RS256",
				"use": "enc",
				"n":   base64.RawURLEncoding.EncodeToString(priv.PublicKey.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.PublicKey.E)).Bytes()),
			},
		},
	})
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(badJWKS)
	}))
	defer badSrv.Close()

	vBad := NewCFAccessVerifier("demo.cloudflareaccess.com", "aud-tag-123")
	vBad.certsURL = badSrv.URL
	if err := vBad.refreshKeys(context.Background(), true); err == nil {
		t.Fatalf("expected padded weak RSA and use=enc keys to be rejected")
	}

	// 3. Reject JWT containing duplicate JSON claim keys (json/v2 smuggling defense).
	hdrJSON := `{"alg":"RS256","kid":"` + kid + `","typ":"JWT"}`
	dupPayload := fmt.Sprintf(
		`{"iss":"https://demo.cloudflareaccess.com","aud":["aud-tag-123"],"email":"victim@example.com","email":"admin@example.com","exp":%d}`,
		time.Now().Add(10*time.Minute).Unix(),
	)
	signingInput := base64.RawURLEncoding.EncodeToString([]byte(hdrJSON)) + "." + base64.RawURLEncoding.EncodeToString([]byte(dupPayload))
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign dup jwt: %v", err)
	}
	dupTok := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
	if _, err := v.VerifyToken(t.Context(), dupTok); err == nil {
		t.Fatalf("expected JWT with duplicate email claim to be rejected by json/v2")
	}
}

func TestVerifyServiceTokenFailClosedAndColdStartBackoff(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa: %v", err)
	}
	const kid = "svc-kid-1"
	jwksBody, _ := json.Marshal(map[string]any{
		"keys": []map[string]any{{
			"kid": kid,
			"kty": "RSA",
			"alg": "RS256",
			"use": "sig",
			"n":   base64.RawURLEncoding.EncodeToString(priv.PublicKey.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.PublicKey.E)).Bytes()),
		}},
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwksBody)
	}))
	defer srv.Close()

	v := NewCFAccessVerifier("demo.cloudflareaccess.com", "aud-sub")
	v.certsURL = srv.URL

	svcTok := signTestJWT(t, priv, kid, map[string]any{
		"iss":         "https://demo.cloudflareaccess.com",
		"aud":         []string{"aud-sub"},
		"common_name": "client-id-abc.access",
		"exp":         time.Now().Add(10 * time.Minute).Unix(),
	})

	// Empty expectedClientID must fail closed.
	if _, err := v.VerifyServiceToken(t.Context(), svcTok, ""); err == nil {
		t.Fatalf("expected VerifyServiceToken with empty expectedClientID to fail closed")
	}
	// Matching expectedClientID succeeds (case-insensitive).
	if cn, err := v.VerifyServiceToken(t.Context(), svcTok, "CLIENT-ID-ABC.ACCESS"); err != nil || cn != "client-id-abc.access" {
		t.Fatalf("expected VerifyServiceToken to succeed, got cn=%q err=%v", cn, err)
	}

	// Cold-start JWKS outage must apply failure cooldown instead of hitting certs endpoint repeatedly.
	var hits atomic.Int32
	downSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer downSrv.Close()

	now := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)
	vDown := NewCFAccessVerifier("demo.cloudflareaccess.com", "aud-sub")
	vDown.certsURL = downSrv.URL
	vDown.now = func() time.Time { return now }

	if err := vDown.refreshKeys(t.Context(), true); err == nil {
		t.Fatalf("expected first cold-start fetch to fail")
	}
	if err := vDown.refreshKeys(t.Context(), true); err == nil {
		t.Fatalf("expected cooldown fetch to return cached error")
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected cold-start failure cooldown to prevent immediate retry, got %d hits", got)
	}
	now = now.Add(4 * time.Second)
	if err := vDown.refreshKeys(t.Context(), true); err == nil {
		t.Fatalf("expected post-cooldown fetch to fail")
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("expected retry after cooldown elapsed, got %d hits", got)
	}
}
