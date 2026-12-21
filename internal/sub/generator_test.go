package sub

import (
	"bytes"
	"fmt"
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

	if _, _, err := ParseNodeTemplateMeta(tpl); err != nil {
		t.Fatalf("expected valid template, got %v", err)
	}
	if _, _, err := ParseNodeTemplateMeta("name: bad\ntype: vless\nserver: a\nport: 443"); err == nil {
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

func TestPrecompiledRenderMatchesYAML(t *testing.T) {
	nodes := []db.Node{
		{
			ID:       1,
			Name:     "JP-Reality",
			Protocol: "vless",
			MihomoYAMLTemplate: `name: "JP-Reality"
type: vless
server: jp.example.com
port: 443
uuid: {{UUID}}
network: tcp
tls: true
udp: true
flow: xtls-rprx-vision
reality-opts:
  public-key: examplepubkey
  short-id: 0123456789abcdef`,
		},
		{
			ID:       2,
			Name:     "SG-WS",
			Protocol: "vmess",
			MihomoYAMLTemplate: `name: "SG-WS"
type: vmess
server: sg.example.com
port: 443
uuid: "{{UUID}}"
alterId: 0
cipher: auto
network: ws
tls: true`,
		},
	}
	uid := "b831381d-6324-4d53-ad4f-8cda48b30811"

	got, err := RenderProxiesYAML(nodes, uid)
	if err != nil {
		t.Fatalf("precompiled render: %v", err)
	}
	want, err := renderProxiesYAMLFallback(nodes, uid)
	if err != nil {
		t.Fatalf("fallback render: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("precompiled output differs from YAML encoder:\ngot:\n%s\nwant:\n%s", got, want)
	}

	emptyGot, err := RenderProxiesYAML(nil, uid)
	if err != nil {
		t.Fatalf("empty render: %v", err)
	}
	if string(emptyGot) != "proxies: []\n" {
		t.Fatalf("unexpected empty render: %q", string(emptyGot))
	}
}

func TestComputeSubscriptionETagAndIfNoneMatch(t *testing.T) {
	nodes := []db.Node{
		{ID: 1, Name: "JP-1", MihomoYAMLTemplate: "name: JP-1\ntype: vless\nserver: a\nport: 443\nuuid: {{UUID}}"},
		{ID: 2, Name: "SG-1", MihomoYAMLTemplate: "name: SG-1\ntype: vless\nserver: b\nport: 443\nuuid: {{UUID}}"},
	}
	hmacKey := []byte("0123456789abcdef0123456789abcdef")
	otherKey := []byte("fedcba9876543210fedcba9876543210")
	tok := "secret-sub-token-0123456789abcdef"
	uid := "11111111-1111-4111-8111-111111111111"
	keysA := []string{"age1pq1keyb", "age1pq1keya"}
	keysB := []string{"age1pq1keya", "age1pq1keyb"}

	etag1 := ComputeSubscriptionETag(hmacKey, 1, tok, uid, keysA, nodes)
	etag2 := ComputeSubscriptionETag(hmacKey, 1, tok, uid, keysB, nodes)
	if etag1 != etag2 {
		t.Fatalf("ETag should be invariant to public key order: %s vs %s", etag1, etag2)
	}
	if !strings.HasPrefix(etag1, `W/"`) || !strings.HasSuffix(etag1, `"`) {
		t.Fatalf("ETag should be an RFC 9110 weak validator W/\"...\": %s", etag1)
	}

	// Any semantic or server-key change must alter the ETag.
	if ComputeSubscriptionETag(otherKey, 1, tok, uid, keysA, nodes) == etag1 {
		t.Fatalf("expected different ETag for different server HMAC key")
	}
	if ComputeSubscriptionETag(hmacKey, 2, tok, uid, keysA, nodes) == etag1 {
		t.Fatalf("expected different ETag for different user ID")
	}
	if ComputeSubscriptionETag(hmacKey, 1, "other-token-0123456789abcdef", uid, keysA, nodes) == etag1 {
		t.Fatalf("expected different ETag for different token")
	}
	if ComputeSubscriptionETag(hmacKey, 1, tok, "22222222-2222-4222-8222-222222222222", keysA, nodes) == etag1 {
		t.Fatalf("expected different ETag for different UUID")
	}
	if ComputeSubscriptionETag(hmacKey, 1, tok, uid, []string{"age1pq1keya"}, nodes) == etag1 {
		t.Fatalf("expected different ETag after removing a public key")
	}
	if ComputeSubscriptionETag(hmacKey, 1, tok, uid, keysA, []db.Node{nodes[1], nodes[0]}) == etag1 {
		t.Fatalf("expected different ETag after reordering nodes")
	}

	// RFC 9110 If-None-Match matching (weak comparison: both W/"..." and "..." match).
	if !IfNoneMatchMatches(etag1, etag1) {
		t.Fatalf("exact weak match failed")
	}
	if !IfNoneMatchMatches(strings.TrimPrefix(etag1, "W/"), etag1) {
		t.Fatalf("strong-vs-weak match failed")
	}
	if !IfNoneMatchMatches(`"deadbeef", `+etag1, etag1) {
		t.Fatalf("comma list match failed")
	}
	if !IfNoneMatchMatches("*", etag1) {
		t.Fatalf("wildcard match failed")
	}
	if IfNoneMatchMatches(`"deadbeef"`, etag1) || IfNoneMatchMatches("", etag1) {
		t.Fatalf("mismatch should return false")
	}
}

func TestProxyProviderSnippetYAMLEscaping(t *testing.T) {
	snippet := ProxyProviderSnippet(
		`https://panel.example.com/sub/tok"evil`,
		`cid"quote`,
		`sec\slash"quote`,
	)
	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(snippet), &parsed); err != nil {
		t.Fatalf("snippet must remain valid YAML with quotes/backslashes: %v\n%s", err, snippet)
	}
}

func makeBenchmarkNodes(n int) []db.Node {
	nodes := make([]db.Node, n)
	for i := range n {
		nodes[i] = db.Node{
			ID:       int64(i + 1),
			Name:     fmt.Sprintf("Node-%03d", i+1),
			Protocol: "vless",
			MihomoYAMLTemplate: fmt.Sprintf(`name: "Node-%03d"
type: vless
server: n%03d.example.com
port: 443
uuid: {{UUID}}
network: tcp
tls: true
udp: true
flow: xtls-rprx-vision
servername: www.microsoft.com
reality-opts:
  public-key: examplepubkey0123456789
  short-id: 0123456789abcdef
client-fingerprint: chrome`, i+1, i+1),
		}
	}
	return nodes
}

func BenchmarkRenderProxiesYAML100Nodes(b *testing.B) {
	nodes := makeBenchmarkNodes(100)
	uid := "b831381d-6324-4d53-ad4f-8cda48b30811"
	if _, err := RenderProxiesYAML(nodes, uid); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for b.Loop() {
		if _, err := RenderProxiesYAML(nodes, uid); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRenderProxiesYAMLFallback100Nodes(b *testing.B) {
	nodes := makeBenchmarkNodes(100)
	uid := "b831381d-6324-4d53-ad4f-8cda48b30811"
	b.ResetTimer()
	for b.Loop() {
		if _, err := renderProxiesYAMLFallback(nodes, uid); err != nil {
			b.Fatal(err)
		}
	}
}
