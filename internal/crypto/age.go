package crypto

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"filippo.io/age"
	"filippo.io/age/armor"
)

var (
	ErrSecretKeySubmitted = errors.New("检测到 age 私钥（AGE-SECRET-KEY-...），已拒绝保存；切勿向服务端提交私钥，请改贴 age1pq1... 公钥并考虑重新生成密钥对")
	ErrClassicalKeyOnly   = errors.New("仅允许后量子混合公钥（mlkem768-x25519，以 age1pq1 开头），请使用 mihomo age keygen-pq 或 age-keygen -pq 生成")
	ErrInvalidPublicKey   = errors.New("无效的后量子 age 公钥格式，必须为合法的 age1pq1... 公钥")
	ErrNoPublicKeys       = errors.New("未绑定任何后量子 age 公钥，拒绝生成订阅")
)

// ValidatePQPublicKey strictly accepts only post-quantum hybrid age recipients (age1pq1...).
// It explicitly rejects secret keys without echoing any submitted secret material.
func ValidatePQPublicKey(raw string) (*age.HybridRecipient, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, "", ErrInvalidPublicKey
	}
	if strings.Contains(strings.ToUpper(trimmed), "AGE-SECRET-KEY-") {
		return nil, "", ErrSecretKeySubmitted
	}
	if strings.ContainsAny(trimmed, "\r\n\t ") {
		return nil, "", ErrInvalidPublicKey
	}
	if !strings.HasPrefix(trimmed, "age1pq1") {
		if strings.HasPrefix(trimmed, "age1") {
			return nil, "", ErrClassicalKeyOnly
		}
		return nil, "", ErrInvalidPublicKey
	}
	rec, err := age.ParseHybridRecipient(trimmed)
	if err != nil {
		return nil, "", ErrInvalidPublicKey
	}
	canonical := rec.String()
	return rec, canonical, nil
}

// EncryptArmorPQ encrypts plaintext for one or more post-quantum hybrid recipients
// and outputs official ASCII-armored age format compatible with Mihomo proxy-providers.
func EncryptArmorPQ(plaintext []byte, publicKeys []string) ([]byte, error) {
	if len(publicKeys) == 0 {
		return nil, ErrNoPublicKeys
	}
	seen := make(map[string]struct{}, len(publicKeys))
	recipients := make([]age.Recipient, 0, len(publicKeys))
	for _, k := range publicKeys {
		rec, canonical, err := ValidatePQPublicKey(k)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[canonical]; dup {
			continue
		}
		seen[canonical] = struct{}{}
		recipients = append(recipients, rec)
	}
	if len(recipients) == 0 {
		return nil, ErrNoPublicKeys
	}

	var out bytes.Buffer
	armorWriter := armor.NewWriter(&out)
	encWriter, err := age.Encrypt(armorWriter, recipients...)
	if err != nil {
		return nil, fmt.Errorf("init age encryptor: %w", err)
	}
	if _, err := encWriter.Write(plaintext); err != nil {
		_ = encWriter.Close()
		_ = armorWriter.Close()
		return nil, fmt.Errorf("write encrypted payload: %w", err)
	}
	if err := encWriter.Close(); err != nil {
		_ = armorWriter.Close()
		return nil, fmt.Errorf("finalize age stream: %w", err)
	}
	if err := armorWriter.Close(); err != nil {
		return nil, fmt.Errorf("finalize age armor: %w", err)
	}
	return out.Bytes(), nil
}
