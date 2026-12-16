package sub

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"filippo.io/age"
	"filippo.io/age/armor"
	"go.yaml.in/yaml/v3"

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

	// With CF Access Service Token headers.
	snippetWithCF := ProxyProviderSnippet(subURL, "cid123.access", "csecret456")
	if !strings.Contains(snippetWithCF, "    interval: 3600\n    proxy: DIRECT\n") {
		t.Fatalf("expected proxy: DIRECT immediately after interval: 3600, got:\n%s", snippetWithCF)
	}
	var parsed struct {
		ProxyProviders map[string]struct {
			URL    string              `yaml:"url"`
			Proxy  string              `yaml:"proxy"`
			Header map[string][]string `yaml:"header"`
		} `yaml:"proxy-providers"`
	}
	if err := yaml.Unmarshal([]byte(snippetWithCF), &parsed); err != nil {
		t.Fatalf("snippet with CF headers is not valid YAML: %v", err)
	}
	provider := parsed.ProxyProviders["my-nodes"]
	if provider.URL != subURL || provider.Proxy != "DIRECT" {
		t.Fatalf("unexpected url/proxy: %+v", provider)
	}
	if len(provider.Header["CF-Access-Client-Id"]) != 1 || provider.Header["CF-Access-Client-Id"][0] != "cid123.access" {
		t.Fatalf("unexpected CF-Access-Client-Id: %+v", provider.Header["CF-Access-Client-Id"])
	}
	if len(provider.Header["CF-Access-Client-Secret"]) != 1 || provider.Header["CF-Access-Client-Secret"][0] != "csecret456" {
		t.Fatalf("unexpected CF-Access-Client-Secret: %+v", provider.Header["CF-Access-Client-Secret"])
	}

	// Without CF Access Service Token headers: omits header block cleanly.
	snippetPlain := ProxyProviderSnippet(subURL, "", "")
	if strings.Contains(snippetPlain, "header:") {
		t.Fatalf("expected no header block when CF Service Token unset, got:\n%s", snippetPlain)
	}
	var parsedPlain map[string]any
	if err := yaml.Unmarshal([]byte(snippetPlain), &parsedPlain); err != nil {
		t.Fatalf("plain snippet is not valid YAML: %v", err)
	}
}
