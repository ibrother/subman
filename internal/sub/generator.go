package sub

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"subman/internal/crypto"
	"subman/internal/db"
)

const UUIDPlaceholder = "{{UUID}}"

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
func RenderProxiesYAML(nodes []db.Node, userUUID string) ([]byte, error) {
	if strings.TrimSpace(userUUID) == "" {
		return nil, errors.New("empty user uuid")
	}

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

const (
	DeviceTokenPlaceholder = "<在此替换为绑定设备时生成的拉取凭据>"
	SecretKeyPlaceholder   = "AGE-SECRET-KEY-PQ-1<在此替换为本机私钥>"
)

func ProxyProviderSnippet(subURL, deviceToken, userAgent string) string {
	tok := strings.TrimSpace(deviceToken)
	if tok == "" {
		tok = DeviceTokenPlaceholder
	}
	ua := strings.TrimSpace(userAgent)
	if ua == "" {
		ua = "mihomo/subman"
	}
	return fmt.Sprintf(`proxy-providers:
  my-nodes:
    type: http
    url: "%s"
    path: ./proxy_providers/my-nodes.yaml
    interval: 3600
    proxy: DIRECT
    header:
      User-Agent:
        - "%s"
      Authorization:
        - "Bearer %s"
    age-secret-key: "%s"
    health-check:
      enable: true
      url: https://www.gstatic.com/generate_204
      interval: 300`, subURL, ua, tok, SecretKeyPlaceholder)
}
