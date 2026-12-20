package sub

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"

	"subman/internal/crypto"
	"subman/internal/db"
)

const (
	UUIDPlaceholder = "{{UUID}}"
	uuidSentinel    = "__SUBMAN_UUID_SENTINEL__"
	maxCompiledTpl  = 4096
)

type compiledTemplate struct {
	parts []string
}

var (
	tplCacheMu sync.RWMutex
	tplCache   = make(map[string]*compiledTemplate)
)

func compileNodeTemplate(raw string) (*compiledTemplate, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.Contains(trimmed, uuidSentinel) {
		return nil, nil
	}

	tplCacheMu.RLock()
	cached, ok := tplCache[trimmed]
	tplCacheMu.RUnlock()
	if ok {
		return cached, nil
	}

	rendered := strings.ReplaceAll(trimmed, UUIDPlaceholder, uuidSentinel)
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(rendered), &doc); err != nil {
		return nil, err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("template did not render to a YAML mapping")
	}

	root := &yaml.Node{
		Kind: yaml.MappingNode,
		Tag:  "!!map",
		Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "proxies"},
			{
				Kind:    yaml.SequenceNode,
				Tag:     "!!seq",
				Content: []*yaml.Node{doc.Content[0]},
			},
		},
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(root); err != nil {
		_ = enc.Close()
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}

	encoded := buf.String()
	const prefix = "proxies:\n"
	if !strings.HasPrefix(encoded, prefix) {
		return nil, errors.New("unexpected encoded yaml prefix")
	}
	itemYAML := encoded[len(prefix):]
	compiled := &compiledTemplate{
		parts: strings.Split(itemYAML, uuidSentinel),
	}

	tplCacheMu.Lock()
	if len(tplCache) >= maxCompiledTpl {
		clear(tplCache)
	}
	tplCache[trimmed] = compiled
	tplCacheMu.Unlock()

	return compiled, nil
}

// ValidateNodeTemplate checks that a Mihomo proxy YAML template contains {{UUID}}
// and parses into a valid single proxy mapping with required fields.
func ValidateNodeTemplate(raw string) error {
	_, _, err := ParseNodeTemplateMeta(raw)
	return err
}

// ParseNodeTemplateMeta validates a Mihomo proxy YAML template and returns its name and type.
func ParseNodeTemplateMeta(raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", errors.New("Mihomo YAML 模板不能为空")
	}
	if !strings.Contains(trimmed, UUIDPlaceholder) {
		return "", "", fmt.Errorf("Mihomo YAML 模板必须包含 %s 占位符", UUIDPlaceholder)
	}

	rendered := strings.ReplaceAll(trimmed, UUIDPlaceholder, "00000000-0000-4000-8000-000000000000")
	var obj map[string]any
	if err := yaml.Unmarshal([]byte(rendered), &obj); err != nil {
		return "", "", fmt.Errorf("YAML 语法错误: %w", err)
	}
	if len(obj) == 0 {
		return "", "", errors.New("模板必须为单个 YAML 节点对象（mapping）")
	}
	for _, reqField := range []string{"name", "type", "server", "port"} {
		if _, ok := obj[reqField]; !ok {
			return "", "", fmt.Errorf("模板缺少必填字段 %q", reqField)
		}
	}
	name, _ := obj["name"].(string)
	proto, _ := obj["type"].(string)
	return strings.TrimSpace(name), strings.ToLower(strings.TrimSpace(proto)), nil
}

// RenderProxiesYAML renders enabled nodes with the user's UUID into a Mihomo
// proxy-provider YAML document (`proxies: [...]`), preserving template key ordering.
// Templates are precompiled into canonical YAML list-item fragments so hot-path
// subscription rendering avoids per-request YAML unmarshal/encode overhead.
func RenderProxiesYAML(nodes []db.Node, userUUID string) ([]byte, error) {
	if strings.TrimSpace(userUUID) == "" {
		return nil, errors.New("empty user uuid")
	}
	if len(nodes) == 0 {
		return []byte("proxies: []\n"), nil
	}
	// Defense-in-depth: only splice directly into precompiled YAML fragments when
	// userUUID is free of control/YAML-structural characters.
	if strings.ContainsAny(userUUID, "\r\n\t\"'\\:{}[]#") {
		return renderProxiesYAMLFallback(nodes, userUUID)
	}

	compiled := make([]*compiledTemplate, len(nodes))
	estimatedSize := len("proxies:\n")
	for i, n := range nodes {
		ct, err := compileNodeTemplate(n.MihomoYAMLTemplate)
		if err != nil {
			return nil, fmt.Errorf("render node %q (id=%d): %w", n.Name, n.ID, err)
		}
		if ct == nil {
			return renderProxiesYAMLFallback(nodes, userUUID)
		}
		compiled[i] = ct
		for _, p := range ct.parts {
			estimatedSize += len(p)
		}
		if len(ct.parts) > 1 {
			estimatedSize += (len(ct.parts) - 1) * len(userUUID)
		}
	}

	var buf bytes.Buffer
	buf.Grow(estimatedSize)
	buf.WriteString("proxies:\n")
	for _, ct := range compiled {
		for j, p := range ct.parts {
			if j > 0 {
				buf.WriteString(userUUID)
			}
			buf.WriteString(p)
		}
	}
	return buf.Bytes(), nil
}

func renderProxiesYAMLFallback(nodes []db.Node, userUUID string) ([]byte, error) {
	seqNode := &yaml.Node{
		Kind: yaml.SequenceNode,
		Tag:  "!!seq",
	}

	for _, n := range nodes {
		rendered := strings.ReplaceAll(strings.TrimSpace(n.MihomoYAMLTemplate), UUIDPlaceholder, userUUID)
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(rendered), &doc); err != nil {
			return nil, fmt.Errorf("render node %q (id=%d): %w", n.Name, n.ID, err)
		}
		if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
			return nil, fmt.Errorf("node %q (id=%d) template did not render to a YAML mapping", n.Name, n.ID)
		}
		seqNode.Content = append(seqNode.Content, doc.Content[0])
	}

	root := &yaml.Node{
		Kind: yaml.MappingNode,
		Tag:  "!!map",
		Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "proxies"},
			seqNode,
		},
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(root); err != nil {
		_ = enc.Close()
		return nil, fmt.Errorf("encode proxies yaml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("close yaml encoder: %w", err)
	}
	return buf.Bytes(), nil
}

// ComputeSubscriptionETag derives a stable, opaque semantic ETag using a server-side
// secret HMAC key (never exposed to clients or URLs). Any change to the user's ID,
// token, UUID, bound PQ public keys, or accessible node list/templates immediately
// changes the ETag without allowing offline confirmation attacks.
func ComputeSubscriptionETag(hmacKey []byte, userID int64, subToken, userUUID string, publicKeys []string, nodes []db.Node) string {
	mac := hmac.New(sha256.New, hmacKey)
	writeLenStr := func(s string) {
		var lenBuf [8]byte
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(s)))
		_, _ = mac.Write(lenBuf[:])
		_, _ = mac.Write([]byte(s))
	}

	writeLenStr("subman-sub-etag-v1")
	var uidBuf [8]byte
	binary.BigEndian.PutUint64(uidBuf[:], uint64(userID))
	_, _ = mac.Write(uidBuf[:])
	writeLenStr(subToken)
	writeLenStr(userUUID)

	sortedKeys := slices.Clone(publicKeys)
	slices.Sort(sortedKeys)
	var countBuf [8]byte
	binary.BigEndian.PutUint64(countBuf[:], uint64(len(sortedKeys)))
	_, _ = mac.Write(countBuf[:])
	for _, k := range sortedKeys {
		writeLenStr(k)
	}

	binary.BigEndian.PutUint64(countBuf[:], uint64(len(nodes)))
	_, _ = mac.Write(countBuf[:])
	for _, n := range nodes {
		var idBuf [8]byte
		binary.BigEndian.PutUint64(idBuf[:], uint64(n.ID))
		_, _ = mac.Write(idBuf[:])
		writeLenStr(n.Name)
		writeLenStr(strings.TrimSpace(n.MihomoYAMLTemplate))
	}

	sum := mac.Sum(nil)
	// Use an RFC 9110 weak validator (W/"...") because each 200 response is freshly
	// encrypted with a new random age file key (semantically identical plaintext,
	// distinct ciphertext bytes). If-None-Match uses weak comparison and matches 304.
	return `W/"` + hex.EncodeToString(sum[:16]) + `"`
}

// IfNoneMatchMatches reports whether an HTTP If-None-Match header matches etag
// per RFC 9110 (handling comma-separated lists, weak W/ tags, and wildcard *).
func IfNoneMatchMatches(headerVal, etag string) bool {
	if strings.TrimSpace(headerVal) == "" || etag == "" {
		return false
	}
	target := strings.TrimPrefix(strings.TrimSpace(etag), "W/")
	for part := range strings.SplitSeq(headerVal, ",") {
		cand := strings.TrimSpace(part)
		if cand == "" {
			continue
		}
		if cand == "*" {
			return true
		}
		cand = strings.TrimPrefix(cand, "W/")
		if len(cand) == len(target) && subtle.ConstantTimeCompare([]byte(cand), []byte(target)) == 1 {
			return true
		}
	}
	return false
}

// GenerateEncryptedSubscription renders the proxy-provider node list and encrypts it
// with all of the user's registered post-quantum age public keys.
func GenerateEncryptedSubscription(nodes []db.Node, userUUID string, publicKeys []string) ([]byte, error) {
	if len(publicKeys) == 0 {
		return nil, crypto.ErrNoPublicKeys
	}
	plainYAML, err := RenderProxiesYAML(nodes, userUUID)
	if err != nil {
		return nil, err
	}
	return crypto.EncryptArmorPQ(plainYAML, publicKeys)
}

const SecretKeyPlaceholder = "AGE-SECRET-KEY-PQ-1<在此替换为本机私钥>"

func ProxyProviderSnippet(subURL, cfClientID, cfClientSecret string) string {
	cid := strings.TrimSpace(cfClientID)
	csec := strings.TrimSpace(cfClientSecret)

	headerBlock := ""
	if cid != "" && csec != "" {
		headerBlock = fmt.Sprintf(`    header:
      CF-Access-Client-Id:
        - %s
      CF-Access-Client-Secret:
        - %s
`, strconv.Quote(cid), strconv.Quote(csec))
	}

	return fmt.Sprintf(`proxy-providers:
  my-nodes:
    type: http
    url: %s
    path: ./proxy_providers/my-nodes.yaml
    interval: 3600
    proxy: DIRECT
%s    age-secret-key: %s
    health-check:
      enable: true
      url: https://www.gstatic.com/generate_204
      interval: 300`, strconv.Quote(subURL), headerBlock, strconv.Quote(SecretKeyPlaceholder))
}
