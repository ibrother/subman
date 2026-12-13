package crypto

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"

	"github.com/google/uuid"
)

const DeviceTokenPrefix = "smk_"

// GenerateSubToken creates a 256-bit URL-safe random subscription token.
func GenerateSubToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// GenerateDeviceToken creates a 256-bit per-device Bearer token with a recognizable prefix.
func GenerateDeviceToken() (string, error) {
	raw, err := GenerateSubToken()
	if err != nil {
		return "", err
	}
	return DeviceTokenPrefix + raw, nil
}

// HashToken returns the lowercase hex SHA-256 digest of a secret token.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// TokenDisplayPrefix returns a short non-secret prefix for UI display.
func TokenDisplayPrefix(token string) string {
	if len(token) <= 12 {
		return token
	}
	return token[:12]
}

func GenerateUUID() string {
	return uuid.NewString()
}
