package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrNotFound        = errors.New("record not found")
	ErrDuplicate       = errors.New("duplicate record")
	ErrKeyLimitReached = errors.New("public key limit reached")
	ErrProtectedTarget = errors.New("operation affects protected admin target")
)

type CooldownError struct {
	Remaining time.Duration
}

func (e *CooldownError) Error() string {
	return fmt.Sprintf("cooldown active (%s remaining)", e.Remaining.Round(time.Second))
}

func isConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "constraint failed")
}

func DedupePositiveIDs(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// GetOrCreateSecret loads an internal server-side secret from SQLite or atomically
// generates and persists a cryptographically random numBytes secret on first use.
func (s *Store) GetOrCreateSecret(ctx context.Context, key string, numBytes int) ([]byte, error) {
	key = strings.TrimSpace(key)
	if key == "" || numBytes <= 0 {
		return nil, errors.New("invalid secret key or length")
	}

	var rawHex string
	err := s.readDB.QueryRowContext(ctx, `SELECT value FROM app_secrets WHERE key = ?`, key).Scan(&rawHex)
	if err == nil {
		b, decErr := hex.DecodeString(strings.TrimSpace(rawHex))
		if decErr == nil && len(b) == numBytes {
			return b, nil
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read app secret %q: %w", key, err)
	}

	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return nil, fmt.Errorf("generate random secret %q: %w", key, err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO app_secrets (key, value, created_at) VALUES (?, ?, ?)`,
		key, hex.EncodeToString(buf), now,
	); err != nil {
		return nil, fmt.Errorf("persist app secret %q: %w", key, err)
	}

	if err := s.db.QueryRowContext(ctx, `SELECT value FROM app_secrets WHERE key = ?`, key).Scan(&rawHex); err != nil {
		return nil, fmt.Errorf("reload app secret %q: %w", key, err)
	}
	b, err := hex.DecodeString(strings.TrimSpace(rawHex))
	if err != nil || len(b) != numBytes {
		return nil, fmt.Errorf("corrupt app secret %q", key)
	}
	return b, nil
}
