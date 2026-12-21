package auth

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	ErrMissingToken = errors.New("missing cloudflare access jwt")
	ErrInvalidToken = errors.New("invalid cloudflare access jwt")
)

type Verifier struct {
	teamDomain string
	audience   string
	certsURL   string
	httpClient *http.Client
	now        func() time.Time

	mu             sync.RWMutex
	keys           map[string]*rsa.PublicKey
	fetchedAt      time.Time
	refreshMu      sync.Mutex
	lastRefresh    time.Time
	lastRefreshErr error
}

func NewCFAccessVerifier(teamDomain, audience string) *Verifier {
	td := strings.TrimPrefix(strings.TrimPrefix(strings.TrimRight(strings.TrimSpace(teamDomain), "/"), "https://"), "http://")
	return &Verifier{
		teamDomain: td,
		audience:   strings.TrimSpace(audience),
		certsURL:   "https://" + td + "/cdn-cgi/access/certs",
		httpClient: &http.Client{
			Timeout: 8 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		now:  time.Now,
		keys: make(map[string]*rsa.PublicKey),
	}
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

type jwtClaims struct {
	Iss        string         `json:"iss"`
	Email      string         `json:"email"`
	CommonName string         `json:"common_name"`
	Aud        jsontext.Value `json:"aud"`
	Exp        int64          `json:"exp"`
	Nbf        int64          `json:"nbf"`
}

type jwksResponse struct {
	Keys []struct {
		Kid string `json:"kid"`
		Kty string `json:"kty"`
		Alg string `json:"alg"`
		Use string `json:"use"`
		N   string `json:"n"`
		E   string `json:"e"`
	} `json:"keys"`
}

func ExtractTokenFromRequest(r *http.Request) string {
	if h := strings.TrimSpace(r.Header.Get("Cf-Access-Jwt-Assertion")); h != "" {
		return h
	}
	if c, err := r.Cookie("CF_Authorization"); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value)
	}
	return ""
}

func (v *Verifier) VerifyToken(ctx context.Context, rawToken string) (string, error) {
	email, _, err := v.VerifyTokenWithExpiry(ctx, rawToken)
	return email, err
}

func (v *Verifier) VerifyTokenWithExpiry(ctx context.Context, rawToken string) (string, time.Time, error) {
	claims, err := v.verifyClaims(ctx, rawToken)
	if err != nil {
		return "", time.Time{}, err
	}
	email := strings.ToLower(strings.TrimSpace(claims.Email))
	if email == "" || !strings.Contains(email, "@") {
		return "", time.Time{}, fmt.Errorf("%w: missing email claim", ErrInvalidToken)
	}
	var exp time.Time
	if claims.Exp > 0 {
		exp = time.Unix(claims.Exp, 0).UTC()
	}
	return email, exp, nil
}

// VerifyServiceToken validates a Cloudflare Access Service Token JWT forwarded in
// Cf-Access-Jwt-Assertion (Cloudflare edge consumes CF-Access-Client-Secret and replaces it
// with a signed JWT whose common_name claim equals the Service Token Client ID).
func (v *Verifier) VerifyServiceToken(ctx context.Context, rawToken, expectedClientID string) (string, error) {
	expID := strings.TrimSpace(expectedClientID)
	if expID == "" {
		return "", fmt.Errorf("%w: expected service token client id is required", ErrInvalidToken)
	}
	claims, err := v.verifyClaims(ctx, rawToken)
	if err != nil {
		return "", err
	}
	cn := strings.TrimSpace(claims.CommonName)
	if cn == "" {
		return "", fmt.Errorf("%w: missing service token common_name claim", ErrInvalidToken)
	}
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(cn)), []byte(strings.ToLower(expID))) != 1 {
		return "", fmt.Errorf("%w: service token client id mismatch", ErrInvalidToken)
	}
	return cn, nil
}

func (v *Verifier) verifyClaims(ctx context.Context, rawToken string) (jwtClaims, error) {
	var zero jwtClaims
	parts := strings.Split(strings.TrimSpace(rawToken), ".")
	if len(parts) != 3 {
		return zero, ErrInvalidToken
	}

	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return zero, ErrInvalidToken
	}
	var hdr jwtHeader
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return zero, ErrInvalidToken
	}
	if hdr.Alg != "RS256" || hdr.Kid == "" {
		return zero, fmt.Errorf("%w: unsupported alg or missing kid", ErrInvalidToken)
	}

	pubKey, err := v.getKey(ctx, hdr.Kid)
	if err != nil {
		return zero, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return zero, ErrInvalidToken
	}
	signingInput := parts[0] + "." + parts[1]
	digest := sha256.Sum256([]byte(signingInput))
	if err := rsa.VerifyPKCS1v15(pubKey, crypto.SHA256, digest[:], sigBytes); err != nil {
		return zero, fmt.Errorf("%w: signature mismatch", ErrInvalidToken)
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return zero, ErrInvalidToken
	}
	var claims jwtClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return zero, ErrInvalidToken
	}

	expectedIss := "https://" + v.teamDomain
	if strings.TrimRight(claims.Iss, "/") != expectedIss {
		return zero, fmt.Errorf("%w: issuer mismatch", ErrInvalidToken)
	}
	if !audienceMatches(claims.Aud, v.audience) {
		return zero, fmt.Errorf("%w: audience mismatch", ErrInvalidToken)
	}

	now := v.now().Unix()
	const clockSkew = 30
	if claims.Exp <= now-clockSkew {
		return zero, fmt.Errorf("%w: token expired", ErrInvalidToken)
	}
	if claims.Nbf != 0 && claims.Nbf > now+clockSkew {
		return zero, fmt.Errorf("%w: token not yet valid", ErrInvalidToken)
	}
	return claims, nil
}

func audienceMatches(raw jsontext.Value, expected string) bool {
	if len(raw) == 0 || expected == "" {
		return false
	}
	switch raw.Kind() {
	case '"':
		var single string
		return json.Unmarshal(raw, &single) == nil && single == expected
	case '[':
		var list []string
		return json.Unmarshal(raw, &list) == nil && slices.Contains(list, expected)
	default:
		return false
	}
}

func (v *Verifier) getKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.RLock()
	k, ok := v.keys[kid]
	fresh := !v.fetchedAt.IsZero() && v.now().Sub(v.fetchedAt) < 5*time.Minute
	v.mu.RUnlock()
	if ok && fresh {
		return k, nil
	}

	if err := v.refreshKeys(ctx, !ok); err != nil {
		if ok {
			return k, nil
		}
		return nil, err
	}

	v.mu.RLock()
	defer v.mu.RUnlock()
	k, ok = v.keys[kid]
	if !ok {
		return nil, fmt.Errorf("unknown jwk kid %q", kid)
	}
	return k, nil
}

func (v *Verifier) refreshKeys(ctx context.Context, forceOnMiss bool) error {
	v.refreshMu.Lock()
	defer v.refreshMu.Unlock()

	v.mu.RLock()
	fetchedAt := v.fetchedAt
	hasKeys := len(v.keys) > 0
	v.mu.RUnlock()

	if !forceOnMiss && !fetchedAt.IsZero() && v.now().Sub(fetchedAt) < 5*time.Minute {
		return nil
	}
	if !v.lastRefresh.IsZero() {
		elapsed := v.now().Sub(v.lastRefresh)
		if hasKeys && elapsed < 10*time.Second {
			return nil
		}
		// Apply a short cold-start failure cooldown so queued callers do not serialize
		// repeated 8s outbound fetches when Cloudflare certs are unreachable.
		if !hasKeys && v.lastRefreshErr != nil && elapsed < 3*time.Second {
			return v.lastRefreshErr
		}
	}
	// Bail out if the caller already timed out while queued behind refreshMu (e.g. cold-start outage).
	if err := ctx.Err(); err != nil {
		return err
	}

	// Detach from caller cancellation so a disconnecting client cannot abort a shared
	// JWKS fetch or poison the 10s refresh cooldown during a legitimate key rotation.
	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, v.certsURL, nil)
	if err != nil {
		return err
	}
	resp, err := v.httpClient.Do(req)
	v.lastRefresh = v.now()
	if err != nil {
		v.lastRefreshErr = fmt.Errorf("fetch cf access certs: %w", err)
		return v.lastRefreshErr
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		v.lastRefreshErr = fmt.Errorf("fetch cf access certs: status %d", resp.StatusCode)
		return v.lastRefreshErr
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		v.lastRefreshErr = err
		return err
	}

	var parsed jwksResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		v.lastRefreshErr = fmt.Errorf("parse cf access certs: %w", err)
		return v.lastRefreshErr
	}

	next := make(map[string]*rsa.PublicKey, len(parsed.Keys))
	for _, jwk := range parsed.Keys {
		if jwk.Kty != "RSA" || jwk.Kid == "" || jwk.N == "" || jwk.E == "" {
			continue
		}
		if jwk.Alg != "" && jwk.Alg != "RS256" {
			continue
		}
		if jwk.Use != "" && jwk.Use != "sig" {
			continue
		}
		nb, err := base64.RawURLEncoding.DecodeString(jwk.N)
		if err != nil {
			continue
		}
		n := new(big.Int).SetBytes(nb)
		if n.BitLen() < 2048 || n.Bit(0) == 0 {
			continue
		}
		eb, err := base64.RawURLEncoding.DecodeString(jwk.E)
		if err != nil || len(eb) == 0 || len(eb) > 4 {
			continue
		}
		eInt := 0
		for _, b := range eb {
			eInt = (eInt << 8) | int(b)
		}
		if eInt < 3 || eInt%2 == 0 {
			continue
		}
		next[jwk.Kid] = &rsa.PublicKey{
			N: n,
			E: eInt,
		}
	}
	if len(next) == 0 {
		v.lastRefreshErr = errors.New("no valid RSA keys in cf access certs")
		return v.lastRefreshErr
	}

	v.mu.Lock()
	v.keys = next
	v.fetchedAt = v.now()
	v.mu.Unlock()
	v.lastRefreshErr = nil
	return nil
}
