package crypto

import (
	"bytes"
	json "encoding/json/v2"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
	"filippo.io/age/armor"
)

// TestFrontendAgePQCrossVerify executes the real TypeScript web/src/crypto/agePq.ts
// (powered by official FiloSottile/typage / age-encryption) under Node.js and runs a
// full bidirectional cross-verification against filippo.io/age:
//  1. TS keygen -> Go ParseHybridIdentity + byte-for-byte public key match + ValidatePQPublicKey
//  2. Go EncryptArmorPQ (multi-recipient: TS keys + Go key) -> Go Decrypt AND TS decryptArmorPQ
//  3. TS encryptArmorPQ (multi-recipient: Go key + TS key) -> Go Decrypt (both Go and TS identities)
func TestFrontendAgePQCrossVerify(t *testing.T) {
	requireCross := os.Getenv("REQUIRE_FRONTEND_CROSS_TEST") == "1"
	webDir := filepath.Join("..", "..", "web")
	if _, err := os.Stat(filepath.Join(webDir, "node_modules", "age-encryption")); err != nil {
		if requireCross {
			t.Fatalf("REQUIRE_FRONTEND_CROSS_TEST=1 but web/node_modules/age-encryption is missing: %v", err)
		}
		t.Skip("web/node_modules/age-encryption not installed; skipping JS<->Go cross-verification")
	}
	if _, err := exec.LookPath("node"); err != nil {
		if requireCross {
			t.Fatalf("REQUIRE_FRONTEND_CROSS_TEST=1 but node not found in PATH")
		}
		t.Skip("node not found in PATH")
	}

	// Phase 1: Generate 3 PQ keypairs using the real frontend module under Node.js.
	genScript := `
import { generateAgePQKeyPair } from './src/crypto/agePq.ts';
const out = [
  await generateAgePQKeyPair(),
  await generateAgePQKeyPair(),
  await generateAgePQKeyPair(),
];
console.log(JSON.stringify(out));
`
	rawOut := runNodeModule(t, webDir, genScript, nil)
	idx := strings.Index(rawOut, "[")
	if idx < 0 {
		t.Fatalf("unexpected node output: %s", rawOut)
	}

	var pairs []struct {
		PublicKey string `json:"publicKey"`
		SecretKey string `json:"secretKey"`
	}
	if err := json.Unmarshal([]byte(rawOut[idx:]), &pairs); err != nil {
		t.Fatalf("parse node json: %v\nraw: %s", err, rawOut)
	}
	if len(pairs) != 3 {
		t.Fatalf("expected 3 keypairs, got %d", len(pairs))
	}

	sampleYAML := []byte("proxies:\n  - name: CrossVerify-JP\n    type: vless\n    uuid: 11111111-1111-4111-8111-111111111111\n")

	tsIDs := make([]*age.HybridIdentity, len(pairs))
	for i, kp := range pairs {
		if !strings.HasPrefix(kp.PublicKey, "age1pq1") {
			t.Fatalf("pair %d: unexpected public key prefix: %q", i, kp.PublicKey[:20])
		}
		if !strings.HasPrefix(kp.SecretKey, "AGE-SECRET-KEY-PQ-1") {
			t.Fatalf("pair %d: unexpected secret key prefix: %q", i, kp.SecretKey[:25])
		}

		// Go parses TS-generated secret key and derives identical public key.
		id, err := age.ParseHybridIdentity(kp.SecretKey)
		if err != nil {
			t.Fatalf("pair %d: Go ParseHybridIdentity failed: %v", i, err)
		}
		goPub := id.Recipient().String()
		if goPub != kp.PublicKey {
			t.Fatalf("pair %d: public key mismatch!\nTS: %s\nGo: %s", i, kp.PublicKey, goPub)
		}
		if _, canonical, err := ValidatePQPublicKey(kp.PublicKey); err != nil || canonical != kp.PublicKey {
			t.Fatalf("pair %d: ValidatePQPublicKey failed: canonical=%q err=%v", i, canonical, err)
		}
		tsIDs[i] = id
	}

	// Phase 2: Go encrypts to multi-recipient list [tsPub0, tsPub1, goPub] -> verify Go decrypts it.
	goID, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatalf("Go GenerateHybridIdentity failed: %v", err)
	}
	goPub := goID.Recipient().String()
	goCiphertext, err := EncryptArmorPQ(sampleYAML, []string{pairs[0].PublicKey, pairs[1].PublicKey, goPub})
	if err != nil {
		t.Fatalf("Go EncryptArmorPQ failed: %v", err)
	}
	for i, id := range []*age.HybridIdentity{tsIDs[0], tsIDs[1], goID} {
		plain := decryptWithGo(t, goCiphertext, id)
		if !bytes.Equal(plain, sampleYAML) {
			t.Fatalf("Go decrypt check %d: plaintext mismatch", i)
		}
	}

	// Phase 3: Bidirectional TS check:
	//   - TS decryptArmorPQ decrypts Go-produced ciphertext with tsSecret0, tsSecret1, and goSecret.
	//   - TS encryptArmorPQ encrypts sampleYAML to [goPub, tsPub0] -> Go decrypts with both keys.
	payload := struct {
		GoCiphertext string   `json:"goCiphertext"`
		Secrets      []string `json:"secrets"`
		Plaintext    string   `json:"plaintext"`
		Recipients   []string `json:"recipients"`
	}{
		GoCiphertext: string(goCiphertext),
		Secrets:      []string{pairs[0].SecretKey, pairs[1].SecretKey, goID.String()},
		Plaintext:    string(sampleYAML),
		Recipients:   []string{goPub, pairs[0].PublicKey},
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal node payload: %v", err)
	}

	biScript := `
import fs from 'node:fs';
import { decryptArmorPQ, encryptArmorPQ } from './src/crypto/agePq.ts';
const input = JSON.parse(fs.readFileSync(0, 'utf8'));
const decrypted = [];
for (const secret of input.secrets) {
  decrypted.push(await decryptArmorPQ(input.goCiphertext, secret));
}
const tsCiphertext = await encryptArmorPQ(input.plaintext, input.recipients);
console.log(JSON.stringify({ decrypted, tsCiphertext }));
`
	biRaw := runNodeModule(t, webDir, biScript, payloadBytes)
	objIdx := strings.Index(biRaw, "{")
	if objIdx < 0 {
		t.Fatalf("unexpected bidirectional node output: %s", biRaw)
	}

	var biRes struct {
		Decrypted    []string `json:"decrypted"`
		TSCiphertext string   `json:"tsCiphertext"`
	}
	if err := json.Unmarshal([]byte(biRaw[objIdx:]), &biRes); err != nil {
		t.Fatalf("parse bidirectional json: %v\nraw: %s", err, biRaw)
	}
	if len(biRes.Decrypted) != 3 {
		t.Fatalf("expected 3 TS decrypted outputs, got %d", len(biRes.Decrypted))
	}
	for i, got := range biRes.Decrypted {
		if got != string(sampleYAML) {
			t.Fatalf("Go->TS decrypt %d mismatch:\ngot:  %q\nwant: %q", i, got, string(sampleYAML))
		}
	}

	// Verify Go decrypts TS-produced armored ciphertext with both Go-generated and TS-generated identities.
	for i, id := range []*age.HybridIdentity{goID, tsIDs[0]} {
		plain := decryptWithGo(t, []byte(biRes.TSCiphertext), id)
		if !bytes.Equal(plain, sampleYAML) {
			t.Fatalf("TS->Go decrypt %d mismatch", i)
		}
	}
}

func runNodeModule(t *testing.T, dir, script string, stdin []byte) string {
	t.Helper()
	cmd := exec.Command("node", "--input-type=module", "-e", script)
	cmd.Dir = dir
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	rawOut, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("run node failed: %v\noutput:\n%s", err, string(rawOut))
	}
	return strings.TrimSpace(string(rawOut))
}

func decryptWithGo(t *testing.T, armored []byte, id age.Identity) []byte {
	t.Helper()
	r, err := age.Decrypt(armor.NewReader(bytes.NewReader(armored)), id)
	if err != nil {
		t.Fatalf("Go age.Decrypt failed: %v", err)
	}
	plain, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read Go decrypted plaintext failed: %v", err)
	}
	return plain
}
