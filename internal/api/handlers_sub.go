package api

import (
	"net/http"
	"strings"

	"subman/internal/auth"
	"subman/internal/sub"
)

// handleSubscription returns ONLY post-quantum age ASCII-armored proxy-provider YAML
// encrypted for ALL registered age1pq1 public keys of the token's owner.
// When Cloudflare Access Service Token protection is configured (sub_cf_client_id +
// sub_cf_client_secret in production CF Access mode), it also verifies the signed
// Cf-Access-Jwt-Assertion Service Token JWT (common_name == sub_cf_client_id).
// Any unauthorized, invalid, disabled, or key-less request returns an opaque empty 404.
func (s *Server) handleSubscription(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if s.subVerifier != nil {
		rawJWT := auth.ExtractTokenFromRequest(r)
		if rawJWT == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if _, err := s.subVerifier.VerifyServiceToken(r.Context(), rawJWT, s.cfg.SubCFClientID); err != nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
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
	if err != nil {
		s.logger.Error("list public keys for subscription", "user_id", user.ID, "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if len(keys) == 0 {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	pubStrings := make([]string, 0, len(keys))
	for _, k := range keys {
		pubStrings = append(pubStrings, k.PublicKey)
	}

	nodes, err := s.store.ListAccessibleNodesForUser(r.Context(), user.ID)
	if err != nil {
		s.logger.Error("list enabled nodes for subscription", "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	etag := sub.ComputeSubscriptionETag(s.subETagKey, user.ID, user.SubToken, user.XrayUUID, pubStrings, nodes)
	w.Header().Set("Cache-Control", "no-store")

	if sub.IfNoneMatchMatches(r.Header.Get("If-None-Match"), etag) {
		w.Header().Set("ETag", etag)
		w.WriteHeader(http.StatusNotModified)
		return
	}

	ciphertext, err := sub.GenerateEncryptedSubscription(nodes, user.XrayUUID, pubStrings)
	if err != nil {
		s.logger.Error("generate encrypted subscription", "user_id", user.ID, "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	w.Header().Set("ETag", etag)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(ciphertext)
}
