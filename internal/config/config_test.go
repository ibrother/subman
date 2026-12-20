package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadRejectsUnknownYAMLField(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	content := "dev_auth_email: admin@example.com\nunknown_typo_key: true\n"
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("CONFIG_FILE", cfgPath)

	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "unknown_typo_key") {
		t.Fatalf("expected unknown field error, got: %v", err)
	}
}

func TestLoadAllowsEmptyYAMLWithEnv(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "empty.yaml")
	if err := os.WriteFile(cfgPath, []byte("# comment only\n"), 0o600); err != nil {
		t.Fatalf("write empty config: %v", err)
	}
	t.Setenv("CONFIG_FILE", cfgPath)
	t.Setenv("DEV_AUTH_EMAIL", "admin@example.com")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("expected empty yaml + env to succeed, got: %v", err)
	}
	if cfg.DevAuthEmail != "admin@example.com" {
		t.Fatalf("unexpected dev_auth_email: %q", cfg.DevAuthEmail)
	}
}

func TestValidateRejectsOrphanSubCFAudience(t *testing.T) {
	cfg := Default()
	cfg.CFAccessTeamDomain = "demo.cloudflareaccess.com"
	cfg.CFAccessAudience = "panel-aud"
	cfg.SubCFAccessAudience = "sub-aud-only"

	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "sub_cf_access_audience") {
		t.Fatalf("expected orphan sub_cf_access_audience validation error, got: %v", err)
	}
}
