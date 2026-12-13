package api

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"subman/internal/crypto"
	"subman/internal/db"
	"subman/internal/sub"
)

// handleSubscription returns ONLY post-quantum age ASCII-armored proxy-provider YAML
// encrypted specifically for the single registered device key authenticated by:
//  1. Allowed User-Agent prefix (blocks accidental browser opens / generic crawlers)
//  2. Valid per-device Authorization: Bearer <device_token> bound to a registered age1pq1 key
//  3. Valid user /sub/{token} path parameter & enabled account
//
// Any missing or mismatched credential returns an opaque empty 404 with zero info leak,
// and never emits plaintext Subscription-Userinfo headers.
func (s *Server) handleSubscription(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.IsAllowedSubUA(r.UserAgent()) {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	deviceToken, ok := extractBearerToken(r.Header.Get("Authorization"))
	if !ok || len(deviceToken) < 16 {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	token := strings.TrimSpace(r.PathValue("token"))
	if len(token) < 16 {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	user, err := s.store.GetUserBySubToken(r.Context(), token)
	if err != nil || !user.Enabled {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	keys, err := s.store.ListUserPublicKeys(r.Context(), user.ID)
	if err != nil || len(keys) == 0 {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	gotHash := []byte(crypto.HashToken(deviceToken))
	var matchedKey *db.UserPublicKey
	for i := range keys {
		k := &keys[i]
		if k.FetchTokenHash == "" {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(k.FetchTokenHash), gotHash) == 1 {
			matchedKey = k
			break
		}
	}
	if matchedKey == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	nodes, err := s.store.ListNodes(r.Context(), true)
	if err != nil {
		s.logger.Error("list enabled nodes for subscription", "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	// Single-device encryption: encrypt ONLY for the authenticated device's PQ public key,
	// minimizing ciphertext size and leaking zero information about total device count.
	ciphertext, err := sub.GenerateEncryptedSubscription(nodes, user.XrayUUID, []string{matchedKey.PublicKey})
	if err != nil {
		s.logger.Error("generate encrypted subscription", "user_id", user.ID, "key_id", matchedKey.ID, "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	if err := s.store.TouchUserPublicKeyFetch(r.Context(), matchedKey.ID); err != nil {
		s.logger.Warn("touch device key last_fetch_at failed", "key_id", matchedKey.ID, "err", err)
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(ciphertext)
}

func extractBearerToken(header string) (string, bool) {
	parts := strings.Fields(strings.TrimSpace(header))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	tok := strings.TrimSpace(parts[1])
	if tok == "" {
		return "", false
	}
	return tok, true
}
