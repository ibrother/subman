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
	"runtime"
	"strings"
	"syscall"
	"time"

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

	cfg, err := config.Load()
	if err != nil {
		logger.Error("load config failed", "err", err)
		os.Exit(1)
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
		logger.Error("open sqlite db failed", "path", cfg.DBPath, "err", err)
		os.Exit(1)
	}
	defer func() { _ = store.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := store.EnsureDefaultServer(ctx, cfg.DefaultXrayGRPCAddr); err != nil {
		logger.Error("ensure default xray server failed", "err", err)
		os.Exit(1)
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
	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runCompaction(ctx)
			}
		}
	}()

	xrayMgr := xray.NewManager(store, cfg.XraySyncInterval, cfg.XrayStatsInterval, logger)
	if cfg.XrayBinPath != "" {
		xrayMgr.SetXrayBinPath(cfg.XrayBinPath)
	}
	defer xrayMgr.Close()
	xrayMgr.Start(ctx)

	distFS, err := web.DistFS()
	if err != nil {
		logger.Error("load embedded frontend failed", "err", err)
		os.Exit(1)
	}

	apiServer := api.NewServer(cfg, store, xrayMgr, distFS, api.BuildInfo{
		Version:   version,
		Commit:    commit,
		GoVersion: runtime.Version(),
		GitHubURL: "https://github.com/ibrother/subman",
	}, logger)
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
			logger.Error("http server error", "err", err)
			os.Exit(1)
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Close SSE streams first so graceful HTTP shutdown doesn't wait for open admin tabs.
	apiServer.Close()

	// Flush pending Xray traffic deltas before exit so restart loses zero stats.
	if err := xrayMgr.CollectStatsAll(shutdownCtx); err != nil {
		logger.Warn("final stats flush failed", "err", err)
	}
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("http server shutdown error", "err", err)
	}
}

func runHealthcheck() error {
	addr := strings.TrimSpace(os.Getenv("LISTEN_ADDR"))
	if addr == "" {
		addr = config.Default().ListenAddr
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid LISTEN_ADDR %q: %w", addr, err)
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 2500 * time.Millisecond}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return nil
}
