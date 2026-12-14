package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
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
	flag.Parse()
	if *showVersion {
		fmt.Printf("subman %s (commit %s, built %s)\n", version, commit, date)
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
		logger.Info("subman listening", "addr", cfg.ListenAddr, "db", cfg.DBPath)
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
