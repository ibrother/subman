package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"go.yaml.in/yaml/v3"

	"subman/internal/api"
	"subman/internal/config"
	"subman/internal/db"
	"subman/internal/xray"
	"subman/web"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	showVersion := flag.Bool("version", false, "print version information and exit")
	doHealthcheck := flag.Bool("healthcheck", false, "check local /healthz endpoint and exit")
	flag.Parse()
	if *showVersion || flag.Arg(0) == "version" {
		fmt.Printf("subman %s (commit %s, built %s, %s %s/%s)\n", version, commit, date, runtime.Version(), runtime.GOOS, runtime.GOARCH)
		return
	}
	if *doHealthcheck || flag.Arg(0) == "healthcheck" {
		if err := runHealthcheck(); err != nil {
			fmt.Fprintf(os.Stderr, "healthcheck failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := run(logger); err != nil {
		logger.Error("subman exited with error", "err", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	if cfg.DevAuthEnabled() {
		logger.Warn("DEV AUTH MODE ENABLED — DO NOT EXPOSE TO PUBLIC INTERNET",
			"dev_auth_email", cfg.DevAuthEmail,
			"listen", cfg.ListenAddr,
		)
	} else {
		logger.Info("cloudflare access jwt auth enabled",
			"team_domain", cfg.CFAccessTeamDomain,
			"seed_admins", len(cfg.AdminEmails),
		)
	}

	store, err := db.Open(cfg.DBPath)
	if err != nil {
		return fmt.Errorf("open sqlite db %q: %w", cfg.DBPath, err)
	}
	defer func() { _ = store.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if cfg.InternalResyncSecret == "replace-with-random-secret" {
		logger.Warn("internal_resync_secret is set to the example placeholder; replace it with a random secret or unset it")
	}

	if err := store.EnsureDefaultServer(ctx, cfg.DefaultXrayGRPCAddr); err != nil {
		return fmt.Errorf("ensure default xray server: %w", err)
	}

	// Compact expired hourly traffic (>35d) into lifetime archive tables and cap audit logs on startup & daily.
	runCompaction := func(runCtx context.Context) {
		rep, err := store.CompactHistory(runCtx, db.DefaultTrafficRetainDays, db.DefaultMaxAuditLogs)
		if err != nil {
			logger.Warn("db history compaction failed", "err", err)
			return
		}
		if rep.CompactedUserHourlyRows > 0 || rep.CompactedInboundHourlyRows > 0 || rep.PrunedAuditLogs > 0 {
			logger.Info("db history compacted",
				"user_hourly_rows", rep.CompactedUserHourlyRows,
				"inbound_hourly_rows", rep.CompactedInboundHourlyRows,
				"pruned_audit_logs", rep.PrunedAuditLogs,
			)
		}
	}
	runCompaction(ctx)

	var bgWG sync.WaitGroup
	bgCtx, bgCancel := context.WithCancel(ctx)
	defer func() {
		bgCancel()
		bgWG.Wait()
	}()
	bgWG.Go(func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-bgCtx.Done():
				return
			case <-ticker.C:
				runCompaction(bgCtx)
			}
		}
	})

	xrayMgr := xray.NewManager(store, cfg.XraySyncInterval, cfg.XrayStatsInterval, logger)
	if cfg.XrayBinPath != "" {
		xrayMgr.SetXrayBinPath(cfg.XrayBinPath)
	}
	defer xrayMgr.Close()
	xrayMgr.Start(bgCtx)

	distFS, err := web.DistFS()
	if err != nil {
		return fmt.Errorf("load embedded frontend: %w", err)
	}

	apiServer := api.NewServer(cfg, store, xrayMgr, distFS, api.BuildInfo{
		Version:   version,
		Commit:    commit,
		GoVersion: runtime.Version(),
		GitHubURL: "https://github.com/ibrother/subman",
	}, logger)
	defer apiServer.Close()

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           apiServer.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("subman listening", "version", version, "go", runtime.Version(), "addr", cfg.ListenAddr, "db", cfg.DBPath)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutting down gracefully...")
	case err := <-errCh:
		if err != nil {
			return fmt.Errorf("http server: %w", err)
		}
	}

	// 1. Stop SSE streams and HTTP listener first so no new clients hit closed hubs.
	apiServer.Close()
	httpCtx, httpCancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer httpCancel()
	if err := httpServer.Shutdown(httpCtx); err != nil {
		logger.Error("http server shutdown error", "err", err)
	}

	// 2. Flush pending Xray traffic deltas with a dedicated bounded timeout before closing clients/DB.
	statsCtx, statsCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer statsCancel()
	if _, err := xrayMgr.CollectStatsAll(statsCtx); err != nil {
		logger.Warn("final stats flush failed", "err", err)
	}
	return nil
}

func resolveHealthcheckAddr() string {
	if envAddr := strings.TrimSpace(os.Getenv("LISTEN_ADDR")); envAddr != "" {
		return envAddr
	}
	if cfgPath := strings.TrimSpace(os.Getenv("CONFIG_FILE")); cfgPath != "" {
		//nolint:gosec // operator-configured CONFIG_FILE path for local healthcheck
		if raw, err := os.ReadFile(filepath.Clean(cfgPath)); err == nil {
			var partial struct {
				ListenAddr string `yaml:"listen_addr"`
			}
			if err := yaml.Unmarshal(raw, &partial); err == nil && strings.TrimSpace(partial.ListenAddr) != "" {
				return strings.TrimSpace(partial.ListenAddr)
			}
		}
	}
	return config.Default().ListenAddr
}

func runHealthcheck() error {
	addr := resolveHealthcheckAddr()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid LISTEN_ADDR %q: %w", addr, err)
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	client := &http.Client{
		Timeout:   2500 * time.Millisecond,
		Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, port)+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return nil
}
