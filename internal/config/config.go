package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	ListenAddr             string        `yaml:"listen_addr"`
	BaseURL                string        `yaml:"base_url"`
	DBPath                 string        `yaml:"db_path"`
	AdminEmails            []string      `yaml:"admin_emails"`
	CFAccessTeamDomain     string        `yaml:"cf_access_team_domain"`
	CFAccessAudience       string        `yaml:"cf_access_audience"`
	DevAuthEmail           string        `yaml:"dev_auth_email"`
	AllowInsecureDevListen bool          `yaml:"allow_insecure_dev_listen"`
	DefaultXrayGRPCAddr    string        `yaml:"default_xray_grpc_addr"`
	XrayBinPath            string        `yaml:"xray_bin_path"`
	InternalResyncSecret   string        `yaml:"internal_resync_secret"`
	SubAllowedUAPrefixes   []string      `yaml:"sub_allowed_ua_prefixes"`
	MaxPublicKeysPerUser   int           `yaml:"max_public_keys_per_user"`
	UUIDResetCooldown      time.Duration `yaml:"uuid_reset_cooldown"`
	XraySyncInterval       time.Duration `yaml:"xray_sync_interval"`
	XrayStatsInterval      time.Duration `yaml:"xray_stats_interval"`
}

func Default() Config {
	return Config{
		ListenAddr:           "127.0.0.1:8080",
		DBPath:               "./data/subman.db",
		DefaultXrayGRPCAddr:  "127.0.0.1:10085",
		SubAllowedUAPrefixes: []string{"mihomo", "clash"},
		MaxPublicKeysPerUser: 10,
		UUIDResetCooldown:    60 * time.Second,
		XraySyncInterval:     15 * time.Second,
		XrayStatsInterval:    60 * time.Second,
	}
}

func Load() (Config, error) {
	cfg := Default()

	if path := strings.TrimSpace(os.Getenv("CONFIG_FILE")); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return cfg, fmt.Errorf("read config file %q: %w", path, err)
		}
		if err := yaml.Unmarshal(raw, &cfg); err != nil {
			return cfg, fmt.Errorf("parse config file %q: %w", path, err)
		}
	}

	applyEnvString(&cfg.ListenAddr, "LISTEN_ADDR")
	applyEnvString(&cfg.BaseURL, "BASE_URL")
	applyEnvString(&cfg.DBPath, "DB_PATH")
	applyEnvString(&cfg.CFAccessTeamDomain, "CF_ACCESS_TEAM_DOMAIN")
	applyEnvString(&cfg.CFAccessAudience, "CF_ACCESS_AUDIENCE")
	applyEnvString(&cfg.DevAuthEmail, "DEV_AUTH_EMAIL")
	applyEnvString(&cfg.DefaultXrayGRPCAddr, "DEFAULT_XRAY_GRPC_ADDR")
	applyEnvString(&cfg.XrayBinPath, "XRAY_BIN_PATH")
	applyEnvString(&cfg.InternalResyncSecret, "INTERNAL_RESYNC_SECRET")

	if raw := strings.TrimSpace(os.Getenv("ADMIN_EMAILS")); raw != "" {
		cfg.AdminEmails = splitEmails(raw)
	} else {
		cfg.AdminEmails = normalizeEmails(cfg.AdminEmails)
	}

	if raw, ok := os.LookupEnv("SUB_ALLOWED_UA_PREFIXES"); ok {
		cfg.SubAllowedUAPrefixes = normalizeStringList(strings.Split(raw, ","))
	} else {
		cfg.SubAllowedUAPrefixes = normalizeStringList(cfg.SubAllowedUAPrefixes)
	}

	if v := strings.TrimSpace(os.Getenv("ALLOW_INSECURE_DEV_LISTEN")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return cfg, fmt.Errorf("invalid ALLOW_INSECURE_DEV_LISTEN: %w", err)
		}
		cfg.AllowInsecureDevListen = b
	}

	if err := applyEnvInt(&cfg.MaxPublicKeysPerUser, "MAX_PUBLIC_KEYS_PER_USER"); err != nil {
		return cfg, err
	}
	if err := applyEnvDuration(&cfg.UUIDResetCooldown, "UUID_RESET_COOLDOWN"); err != nil {
		return cfg, err
	}
	if err := applyEnvDuration(&cfg.XraySyncInterval, "XRAY_SYNC_INTERVAL"); err != nil {
		return cfg, err
	}
	if err := applyEnvDuration(&cfg.XrayStatsInterval, "XRAY_STATS_INTERVAL"); err != nil {
		return cfg, err
	}

	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	cfg.CFAccessTeamDomain = normalizeTeamDomain(cfg.CFAccessTeamDomain)
	cfg.DevAuthEmail = strings.ToLower(strings.TrimSpace(cfg.DevAuthEmail))

	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func (c Config) Validate() error {
	if strings.TrimSpace(c.ListenAddr) == "" {
		return errors.New("listen_addr must not be empty")
	}
	if strings.TrimSpace(c.DBPath) == "" {
		return errors.New("db_path must not be empty")
	}
	if c.MaxPublicKeysPerUser < 1 || c.MaxPublicKeysPerUser > 50 {
		return errors.New("max_public_keys_per_user must be between 1 and 50")
	}
	if c.UUIDResetCooldown < 0 {
		return errors.New("uuid_reset_cooldown must not be negative")
	}
	if c.XraySyncInterval < time.Second {
		return errors.New("xray_sync_interval must be >= 1s")
	}
	if c.XrayStatsInterval < 5*time.Second {
		return errors.New("xray_stats_interval must be >= 5s")
	}

	hasCF := c.CFAccessTeamDomain != "" && c.CFAccessAudience != ""
	hasDev := c.DevAuthEmail != ""

	if (c.CFAccessTeamDomain != "") != (c.CFAccessAudience != "") {
		return errors.New("cf_access_team_domain and cf_access_audience must both be set together")
	}
	if !hasCF && !hasDev {
		return errors.New("authentication not configured: set CF_ACCESS_TEAM_DOMAIN & CF_ACCESS_AUDIENCE (or DEV_AUTH_EMAIL for local dev)")
	}
	if hasDev && !hasCF && !c.AllowInsecureDevListen && !isLoopbackListen(c.ListenAddr) {
		return errors.New("DEV_AUTH_EMAIL mode requires a loopback listen_addr (e.g. 127.0.0.1:8080) unless ALLOW_INSECURE_DEV_LISTEN=true")
	}
	return nil
}

func (c Config) IsSeedAdmin(email string) bool {
	target := strings.ToLower(strings.TrimSpace(email))
	if target == "" {
		return false
	}
	for _, a := range c.AdminEmails {
		if a == target {
			return true
		}
	}
	return false
}

func (c Config) DevAuthEnabled() bool {
	return c.DevAuthEmail != "" && c.CFAccessTeamDomain == ""
}

// IsAllowedSubUA checks whether a subscription request User-Agent matches at least
// one configured prefix (case-insensitive). Empty list or "*" allows any User-Agent.
func (c Config) IsAllowedSubUA(ua string) bool {
	if len(c.SubAllowedUAPrefixes) == 0 {
		return true
	}
	uaLower := strings.ToLower(strings.TrimSpace(ua))
	for _, p := range c.SubAllowedUAPrefixes {
		if p == "*" {
			return true
		}
		if uaLower != "" && strings.HasPrefix(uaLower, p) {
			return true
		}
	}
	return false
}

// RecommendedSubUA returns the User-Agent string emitted in Mihomo YAML snippets.
func (c Config) RecommendedSubUA() string {
	for _, p := range c.SubAllowedUAPrefixes {
		if p == "*" || p == "" {
			continue
		}
		if p == "mihomo" {
			return "mihomo/subman"
		}
		return p
	}
	return "mihomo/subman"
}

func applyEnvString(dst *string, key string) {
	if v, ok := os.LookupEnv(key); ok {
		*dst = strings.TrimSpace(v)
	}
}

func applyEnvInt(dst *int, key string) error {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("invalid %s: %w", key, err)
		}
		*dst = n
	}
	return nil
}

func applyEnvDuration(dst *time.Duration, key string) error {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("invalid %s: %w", key, err)
		}
		*dst = d
	}
	return nil
}

func splitEmails(raw string) []string {
	return normalizeEmails(strings.Split(raw, ","))
}

func normalizeEmails(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, item := range in {
		e := strings.ToLower(strings.TrimSpace(item))
		if e == "" {
			continue
		}
		if _, ok := seen[e]; ok {
			continue
		}
		seen[e] = struct{}{}
		out = append(out, e)
	}
	return out
}

func normalizeStringList(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, item := range in {
		s := strings.ToLower(strings.TrimSpace(item))
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func normalizeTeamDomain(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimRight(s, "/")
	return s
}

func isLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
