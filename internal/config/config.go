package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

type Config struct {
	ListenAddr             string        `yaml:"listen_addr"`
	BaseURL                string        `yaml:"base_url"`
	DBPath                 string        `yaml:"db_path"`
	AdminEmails            []string      `yaml:"admin_emails"`
	CFAccessTeamDomain     string        `yaml:"cf_access_team_domain"`
	CFAccessAudience       string        `yaml:"cf_access_audience"`
	SubCFAccessAudience    string        `yaml:"sub_cf_access_audience"`
	SubCFClientID          string        `yaml:"sub_cf_client_id"`
	SubCFClientSecret      string        `yaml:"sub_cf_client_secret"`
	AgentCFAccessAudience  string        `yaml:"agent_cf_access_audience"`
	AgentCFClientID        string        `yaml:"agent_cf_client_id"`
	AgentCFClientSecret    string        `yaml:"agent_cf_client_secret"`
	AgentPublicURL         string        `yaml:"agent_public_url"`
	DevAuthEmail           string        `yaml:"dev_auth_email"`
	AllowInsecureDevListen bool          `yaml:"allow_insecure_dev_listen"`
	DefaultXrayGRPCAddr    string        `yaml:"default_xray_grpc_addr"`
	XrayBinPath            string        `yaml:"xray_bin_path"`
	InternalResyncSecret   string        `yaml:"internal_resync_secret"`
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
		MaxPublicKeysPerUser: 10,
		UUIDResetCooldown:    60 * time.Second,
		XraySyncInterval:     15 * time.Second,
		XrayStatsInterval:    60 * time.Second,
	}
}

func Load() (Config, error) {
	cfg := Default()

	if path := strings.TrimSpace(os.Getenv("CONFIG_FILE")); path != "" {
		//nolint:gosec // operator-configured CONFIG_FILE path
		raw, err := os.ReadFile(filepath.Clean(path))
		if err != nil {
			return cfg, fmt.Errorf("read config file %q: %w", path, err)
		}
		dec := yaml.NewDecoder(bytes.NewReader(raw))
		dec.KnownFields(true)
		if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
			return cfg, fmt.Errorf("parse config file %q: %w", path, err)
		}
	}

	applyEnvString(&cfg.ListenAddr, "LISTEN_ADDR")
	applyEnvString(&cfg.BaseURL, "BASE_URL")
	applyEnvString(&cfg.DBPath, "DB_PATH")
	applyEnvString(&cfg.CFAccessTeamDomain, "CF_ACCESS_TEAM_DOMAIN")
	applyEnvString(&cfg.CFAccessAudience, "CF_ACCESS_AUDIENCE")
	applyEnvString(&cfg.SubCFAccessAudience, "SUB_CF_ACCESS_AUDIENCE")
	applyEnvString(&cfg.SubCFClientID, "SUB_CF_CLIENT_ID")
	applyEnvString(&cfg.SubCFClientSecret, "SUB_CF_CLIENT_SECRET")
	applyEnvString(&cfg.AgentCFAccessAudience, "AGENT_CF_ACCESS_AUDIENCE")
	applyEnvString(&cfg.AgentCFClientID, "AGENT_CF_CLIENT_ID")
	applyEnvString(&cfg.AgentCFClientSecret, "AGENT_CF_CLIENT_SECRET")
	applyEnvString(&cfg.AgentPublicURL, "AGENT_PUBLIC_URL")
	applyEnvString(&cfg.DevAuthEmail, "DEV_AUTH_EMAIL")
	applyEnvString(&cfg.DefaultXrayGRPCAddr, "DEFAULT_XRAY_GRPC_ADDR")
	applyEnvString(&cfg.XrayBinPath, "XRAY_BIN_PATH")
	applyEnvString(&cfg.InternalResyncSecret, "INTERNAL_RESYNC_SECRET")

	if raw := strings.TrimSpace(os.Getenv("ADMIN_EMAILS")); raw != "" {
		cfg.AdminEmails = splitEmails(raw)
	} else {
		cfg.AdminEmails = normalizeEmails(cfg.AdminEmails)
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
	cfg.AgentPublicURL = strings.TrimRight(strings.TrimSpace(cfg.AgentPublicURL), "/")
	cfg.CFAccessTeamDomain = normalizeTeamDomain(cfg.CFAccessTeamDomain)
	cfg.CFAccessAudience = strings.TrimSpace(cfg.CFAccessAudience)
	cfg.SubCFAccessAudience = strings.TrimSpace(cfg.SubCFAccessAudience)
	cfg.SubCFClientID = strings.TrimSpace(cfg.SubCFClientID)
	cfg.SubCFClientSecret = strings.TrimSpace(cfg.SubCFClientSecret)
	cfg.AgentCFAccessAudience = strings.TrimSpace(cfg.AgentCFAccessAudience)
	cfg.AgentCFClientID = strings.TrimSpace(cfg.AgentCFClientID)
	cfg.AgentCFClientSecret = strings.TrimSpace(cfg.AgentCFClientSecret)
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

	cfDomain := strings.TrimSpace(c.CFAccessTeamDomain)
	cfAud := strings.TrimSpace(c.CFAccessAudience)
	subAud := strings.TrimSpace(c.EffectiveSubCFAudience())
	subID := strings.TrimSpace(c.SubCFClientID)
	subSecret := strings.TrimSpace(c.SubCFClientSecret)
	agentAud := strings.TrimSpace(c.AgentCFAccessAudience)
	agentID := strings.TrimSpace(c.AgentCFClientID)
	agentSecret := strings.TrimSpace(c.AgentCFClientSecret)

	hasCF := cfDomain != "" && cfAud != ""
	hasDev := strings.TrimSpace(c.DevAuthEmail) != ""

	if (cfDomain != "") != (cfAud != "") {
		return errors.New("cf_access_team_domain and cf_access_audience must both be set together")
	}
	if (subID != "") != (subSecret != "") {
		return errors.New("sub_cf_client_id and sub_cf_client_secret must both be set together")
	}
	if strings.TrimSpace(c.SubCFAccessAudience) != "" && (subID == "" || subSecret == "") {
		return errors.New("sub_cf_access_audience requires sub_cf_client_id and sub_cf_client_secret to be configured")
	}
	if agentSecret != "" && agentID == "" {
		return errors.New("agent_cf_client_secret requires agent_cf_client_id to be configured")
	}
	if (agentAud != "") != (agentID != "") {
		return errors.New("agent_cf_access_audience and agent_cf_client_id must both be set together")
	}
	if agentAud != "" && cfDomain == "" {
		return errors.New("agent_cf_access_audience requires cf_access_team_domain to be configured")
	}
	if agentAud != "" && cfAud != "" && agentAud == cfAud {
		return errors.New("agent_cf_access_audience must be a dedicated CF Access Application AUD distinct from cf_access_audience")
	}
	if cfDomain != "" && agentAud != "" && agentID != "" && subID != "" && subSecret != "" {
		if agentAud == subAud {
			return errors.New("agent_cf_access_audience must be distinct from sub_cf_access_audience")
		}
		if strings.EqualFold(agentID, subID) {
			return errors.New("agent_cf_client_id must be distinct from sub_cf_client_id")
		}
	}
	if c.AgentPublicURL != "" && !strings.HasPrefix(c.AgentPublicURL, "wss://") && !strings.HasPrefix(c.AgentPublicURL, "ws://") {
		return errors.New("agent_public_url must start with wss:// or ws://")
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
	return slices.Contains(c.AdminEmails, target)
}

func (c Config) DevAuthEnabled() bool {
	return c.DevAuthEmail != "" && c.CFAccessTeamDomain == ""
}

func (c Config) SubCFServiceTokenEnabled() bool {
	return c.SubCFClientID != "" && c.SubCFClientSecret != ""
}

// AgentCFAuthEnabled reports whether /agent/ws requires a dedicated Cloudflare Access
// Service Token JWT verified against agent_cf_access_audience.
func (c Config) AgentCFAuthEnabled() bool {
	return c.CFAccessTeamDomain != "" && c.AgentCFAccessAudience != "" && c.AgentCFClientID != ""
}

// EffectiveAgentWSURL resolves the WebSocket endpoint URL embedded in pairing bundles.
func (c Config) EffectiveAgentWSURL(fallbackHost string, isHTTPS bool) string {
	if c.AgentPublicURL != "" {
		if strings.HasSuffix(c.AgentPublicURL, "/agent/ws") {
			return c.AgentPublicURL
		}
		return c.AgentPublicURL + "/agent/ws"
	}
	if c.BaseURL != "" {
		switch {
		case strings.HasPrefix(c.BaseURL, "https://"):
			return "wss://" + strings.TrimPrefix(c.BaseURL, "https://") + "/agent/ws"
		case strings.HasPrefix(c.BaseURL, "http://"):
			return "ws://" + strings.TrimPrefix(c.BaseURL, "http://") + "/agent/ws"
		}
	}
	scheme := "ws"
	if isHTTPS {
		scheme = "wss"
	}
	host := strings.TrimSpace(fallbackHost)
	if host == "" {
		host = c.ListenAddr
	}
	return scheme + "://" + host + "/agent/ws"
}

// EffectiveSubCFAudience returns the CF Access Audience tag used to verify
// /sub/{token} Service Token JWTs (defaults to cf_access_audience if unset).
func (c Config) EffectiveSubCFAudience() string {
	if c.SubCFAccessAudience != "" {
		return c.SubCFAccessAudience
	}
	return c.CFAccessAudience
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
	var parts []string
	for item := range strings.SplitSeq(raw, ",") {
		parts = append(parts, item)
	}
	return normalizeEmails(parts)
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
