package crypto

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
	"filippo.io/age/armor"
)

// TestFrontendAgePQCrossVerify executes the real TypeScript web/src/crypto/agePq.ts keygen
// under Node.js and cross-verifies every generated keypair against filippo.io/age v1.4.0:
//   - Go ParseHybridIdentity(tsSecretKey) succeeds
//   - Go id.Recipient().String() == tsPublicKey (byte-for-byte identical)
//   - Go EncryptArmorPQ(..., tsPublicKey) decrypts cleanly with Go id (Mihomo-compatible)
func TestFrontendAgePQCrossVerify(t *testing.T) {
	requireCross := os.Getenv("REQUIRE_FRONTEND_CROSS_TEST") == "1"
	webDir := filepath.Join("..", "..", "web")
	if _, err := os.Stat(filepath.Join(webDir, "node_modules", "@noble", "post-quantum")); err != nil {
		if requireCross {
			t.Fatalf("REQUIRE_FRONTEND_CROSS_TEST=1 but web/node_modules is missing: %v", err)
		}
		t.Skip("web/node_modules not installed; skipping JS<->Go cross-verification")
	}
	if _, err := exec.LookPath("node"); err != nil {
		if requireCross {
			t.Fatalf("REQUIRE_FRONTEND_CROSS_TEST=1 but node not found in PATH")
		}
		t.Skip("node not found in PATH")
	}

	script := `
import { deriveAgePQKeyPairFromSeed, generateAgePQKeyPair } from './src/crypto/agePq.ts';
const fixedSeed = new Uint8Array(32);
for (let i = 0; i < 32; i++) fixedSeed[i] = i;
const out = [
  deriveAgePQKeyPairFromSeed(fixedSeed),
  generateAgePQKeyPair(),
  generateAgePQKeyPair(),
  generateAgePQKeyPair(),
];
console.log(JSON.stringify(out));
`
	cmd := exec.Command("node", "--input-type=module", "-e", script)
	cmd.Dir = webDir
	rawOut, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("run node agePq.ts failed: %v\noutput:\n%s", err, string(rawOut))
	}

	// Strip any Node experimental warning lines before JSON array.
	outStr := strings.TrimSpace(string(rawOut))
	idx := strings.Index(outStr, "[")
	if idx < 0 {
		t.Fatalf("unexpected node output: %s", outStr)
	}

	var pairs []struct {
		PublicKey string `json:"publicKey"`
		SecretKey string `json:"secretKey"`
	}
	if err := json.Unmarshal([]byte(outStr[idx:]), &pairs); err != nil {
		t.Fatalf("parse node json: %v\nraw: %s", err, outStr)
	}
	if len(pairs) != 4 {
		t.Fatalf("expected 4 keypairs, got %d", len(pairs))
	}

	sampleYAML := []byte("proxies:\n  - name: CrossVerify-JP\n    type: vless\n    uuid: 11111111-1111-4111-8111-111111111111\n")

	for i, kp := range pairs {
		if !strings.HasPrefix(kp.PublicKey, "age1pq1") {
			t.Fatalf("pair %d: unexpected public key prefix: %q", i, kp.PublicKey[:20])
		}
		if !strings.HasPrefix(kp.SecretKey, "AGE-SECRET-KEY-PQ-1") {
			t.Fatalf("pair %d: unexpected secret key prefix: %q", i, kp.SecretKey[:25])
		}

		// 1. Go filippo.io/age parses the JS-generated secret key.
		id, err := age.ParseHybridIdentity(kp.SecretKey)
		if err != nil {
			t.Fatalf("pair %d: Go ParseHybridIdentity failed: %v", i, err)
		}

		// 2. Go-derived public key matches JS-generated public key byte-for-byte.
		goPub := id.Recipient().String()
		if goPub != kp.PublicKey {
			t.Fatalf("pair %d: public key mismatch!\nJS: %s\nGo: %s", i, kp.PublicKey, goPub)
		}

		// 3. Backend validator accepts JS-generated public key.
		if _, canonical, err := ValidatePQPublicKey(kp.PublicKey); err != nil || canonical != kp.PublicKey {
			t.Fatalf("pair %d: ValidatePQPublicKey failed: canonical=%q err=%v", i, canonical, err)
		}

		// 4. Backend encrypts to JS public key -> Go identity decrypts back to exact plaintext.
		ciphertext, err := EncryptArmorPQ(sampleYAML, []string{kp.PublicKey})
		if err != nil {
			t.Fatalf("pair %d: EncryptArmorPQ failed: %v", i, err)
		}
		r, err := age.Decrypt(armor.NewReader(bytes.NewReader(ciphertext)), id)
		if err != nil {
			t.Fatalf("pair %d: Go age.Decrypt failed: %v", i, err)
		}
		plain, err := io.ReadAll(r)
		if err != nil {
			t.Fatalf("pair %d: read decrypted: %v", i, err)
		}
		if !bytes.Equal(plain, sampleYAML) {
			t.Fatalf("pair %d: decrypted plaintext mismatch", i)
		}
	}
}
