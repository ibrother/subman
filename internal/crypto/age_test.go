package crypto

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"filippo.io/age"
	"filippo.io/age/armor"
)

func TestValidatePQPublicKey(t *testing.T) {
	pqID, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatalf("generate hybrid identity: %v", err)
	}
	//nolint:staticcheck // intentionally generates legacy X25519 key to verify PQ-only rejection
	xID, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatalf("generate x25519 identity: %v", err)
	}

	// Valid PQ public key passes.
	rec, canonical, err := ValidatePQPublicKey("  " + pqID.Recipient().String() + "\n")
	if err != nil || rec == nil || canonical != pqID.Recipient().String() {
		t.Fatalf("expected valid PQ key, got rec=%v canonical=%q err=%v", rec, canonical, err)
	}

	// Secret keys MUST be rejected without leaking secret text.
	for _, secret := range []string{pqID.String(), xID.String(), "age-secret-key-pq-1something"} {
		_, _, err := ValidatePQPublicKey(secret)
		if !errors.Is(err, ErrSecretKeySubmitted) {
			t.Fatalf("expected ErrSecretKeySubmitted for secret input, got %v", err)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error message leaked secret material!")
		}
	}

	// Classical X25519 public key MUST be rejected.
	_, _, err = ValidatePQPublicKey(xID.Recipient().String())
	if !errors.Is(err, ErrClassicalKeyOnly) {
		t.Fatalf("expected ErrClassicalKeyOnly, got %v", err)
	}

	// Corrupt PQ prefix rejected.
	_, _, err = ValidatePQPublicKey("age1pq1invalidchecksum")
	if !errors.Is(err, ErrInvalidPublicKey) {
		t.Fatalf("expected ErrInvalidPublicKey, got %v", err)
	}
}

func TestEncryptArmorPQMultiRecipient(t *testing.T) {
	id1, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatalf("gen id1: %v", err)
	}
	id2, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatalf("gen id2: %v", err)
	}
	idOther, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatalf("gen idOther: %v", err)
	}

	plain := []byte("proxies:\n  - name: JP-1\n    type: vless\n")
	ciphertext, err := EncryptArmorPQ(plain, []string{
		id1.Recipient().String(),
		id2.Recipient().String(),
		id1.Recipient().String(), // duplicate should be deduplicated cleanly
	})
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if !strings.HasPrefix(string(ciphertext), armor.Header) {
		t.Fatalf("expected ASCII armor header, got %q", string(ciphertext[:40]))
	}

	// Both authorized identities decrypt identically.
	for idx, id := range []*age.HybridIdentity{id1, id2} {
		r, err := age.Decrypt(armor.NewReader(bytes.NewReader(ciphertext)), id)
		if err != nil {
			t.Fatalf("id %d decrypt failed: %v", idx+1, err)
		}
		got, err := io.ReadAll(r)
		if err != nil {
			t.Fatalf("id %d read failed: %v", idx+1, err)
		}
		if !bytes.Equal(got, plain) {
			t.Fatalf("id %d mismatch: got %q want %q", idx+1, got, plain)
		}
	}

	// Unauthorized identity must fail decryption.
	if _, err := age.Decrypt(armor.NewReader(bytes.NewReader(ciphertext)), idOther); err == nil {
		t.Fatalf("expected unauthorized identity to fail decryption")
	}
}
