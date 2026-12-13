package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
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
}
