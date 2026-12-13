package sub

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"filippo.io/age"
	"filippo.io/age/armor"
	"gopkg.in/yaml.v3"

	"subman/internal/db"
)

func TestValidateAndGenerateEncryptedSubscription(t *testing.T) {
	tpl := `name: "JP-Reality"
type: vless
server: jp.example.com
port: 443
uuid: {{UUID}}
network: tcp
tls: true
udp: true
flow: xtls-rprx-vision
servername: www.microsoft.com
reality-opts:
  public-key: examplepubkey
  short-id: 0123456789abcdef
client-fingerprint: chrome`

	if err := ValidateNodeTemplate(tpl); err != nil {
		t.Fatalf("expected valid template, got %v", err)
	}
	if err := ValidateNodeTemplate("name: bad\ntype: vless\nserver: a\nport: 443"); err == nil {
		t.Fatalf("expected error when {{UUID}} missing")
	}

	id1, _ := age.GenerateHybridIdentity()
	id2, _ := age.GenerateHybridIdentity()

	nodes := []db.Node{{
		ID:                 1,
		Name:               "JP-Reality",
		Protocol:           "vless",
		MihomoYAMLTemplate: tpl,
		Enabled:            true,
	}}
	userUUID := "b831381d-6324-4d53-ad4f-8cda48b30811"

	enc, err := GenerateEncryptedSubscription(nodes, userUUID, []string{
		id1.Recipient().String(),
		id2.Recipient().String(),
	})
	if err != nil {
		t.Fatalf("generate encrypted sub: %v", err)
	}
	if strings.Contains(string(enc), userUUID) || strings.Contains(string(enc), "jp.example.com") {
		t.Fatalf("ciphertext leaked plaintext data!")
	}

	r, err := age.Decrypt(armor.NewReader(bytes.NewReader(enc)), id2)
	if err != nil {
		t.Fatalf("decrypt with device 2: %v", err)
	}
	plain, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read decrypted: %v", err)
	}

	var parsed struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(plain, &parsed); err != nil {
		t.Fatalf("unmarshal decrypted proxies yaml: %v", err)
	}
	if len(parsed.Proxies) != 1 {
		t.Fatalf("expected 1 proxy, got %d", len(parsed.Proxies))
	}
	if parsed.Proxies[0]["uuid"] != userUUID {
		t.Fatalf("expected uuid %q, got %v", userUUID, parsed.Proxies[0]["uuid"])
	}
}

func TestProxyProviderSnippet(t *testing.T) {
	subURL := "https://sub.example.com/sub/test-token"
	snippet := ProxyProviderSnippet(subURL)

	if !strings.Contains(snippet, "    interval: 3600\n    proxy: DIRECT\n") {
		t.Fatalf("expected proxy: DIRECT immediately after interval: 3600, got:\n%s", snippet)
	}

	var parsed struct {
		ProxyProviders map[string]map[string]any `yaml:"proxy-providers"`
	}
	if err := yaml.Unmarshal([]byte(snippet), &parsed); err != nil {
		t.Fatalf("snippet is not valid YAML: %v", err)
	}
	provider := parsed.ProxyProviders["my-nodes"]
	if provider["url"] != subURL {
		t.Fatalf("expected url %q, got %v", subURL, provider["url"])
	}
	if provider["proxy"] != "DIRECT" {
		t.Fatalf("expected proxy DIRECT, got %v", provider["proxy"])
	}
}
