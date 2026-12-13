package api

import (
	"net/http"
	"strings"

	"subman/internal/sub"
)

// handleSubscription returns ONLY post-quantum age ASCII-armored proxy-provider YAML.
// It deliberately returns an opaque empty 404 for invalid tokens, disabled users, or users
// without any registered age1pq1 public keys, and never emits plaintext Subscription-Userinfo headers.
func (s *Server) handleSubscription(w http.ResponseWriter, r *http.Request) {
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

	pubStrings := make([]string, 0, len(keys))
	for _, k := range keys {
		pubStrings = append(pubStrings, k.PublicKey)
	}

	nodes, err := s.store.ListNodes(r.Context(), true)
	if err != nil {
		s.logger.Error("list enabled nodes for subscription", "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	ciphertext, err := sub.GenerateEncryptedSubscription(nodes, user.XrayUUID, pubStrings)
	if err != nil {
		s.logger.Error("generate encrypted subscription", "user_id", user.ID, "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(ciphertext)
}
