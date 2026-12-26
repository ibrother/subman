package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"

	"subman/internal/agent"
	"subman/internal/pqws"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-version", "-v":
			fmt.Printf("subman-agent %s (commit %s, built %s, %s %s/%s)\n", version, commit, date, runtime.Version(), runtime.GOOS, runtime.GOARCH)
			return
		case "enroll":
			if err := runEnroll(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "enroll failed: %v\n", err)
				os.Exit(1)
			}
			return
		case "run":
			if err := runAgent(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "subman-agent exited: %v\n", err)
				os.Exit(1)
			}
			return
		}
	}
	if err := runAgent(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "subman-agent exited: %v\n", err)
		os.Exit(1)
	}
}

func runEnroll(args []string) error {
	fs := flag.NewFlagSet("enroll", flag.ExitOnError)
	identityPath := fs.String("identity", agent.DefaultIdentityPath, "path to store enrolled agent identity (mode 0600)")
	xrayGRPC := fs.String("xray-grpc", agent.DefaultXrayGRPCAddr, "local Xray-core gRPC API address")
	xrayBin := fs.String("xray-bin", "", "optional path to local xray binary for version detection")
	if err := fs.Parse(args); err != nil {
		return err
	}

	// Share one buffered reader for piped stdin so multi-line input (bundle + optional CF secret) is never lost.
	var stdinReader *bufio.Reader
	if !isTerminal(os.Stdin) {
		stdinReader = bufio.NewReader(io.LimitReader(os.Stdin, 64<<10))
	}

	rawBundle, err := readSecretLine(stdinReader, "Paste Pairing Bundle (input hidden): ")
	if err != nil {
		return fmt.Errorf("read pairing bundle: %w", err)
	}
	bundle, err := pqws.DecodePairingBundle(rawBundle)
	if err != nil {
		return err
	}

	cfID := bundle.CFClientID
	cfSecret := bundle.CFClientSecret
	if cfID != "" && cfSecret == "" {
		cfSecret, err = readSecretLine(stdinReader, "Enter CF-Access-Client-Secret (input hidden): ")
		if err != nil {
			return fmt.Errorf("read CF client secret: %w", err)
		}
	}

	fmt.Fprintf(os.Stderr, "Enrolling agent %s against %s (verifying ML-KEM-1024 + X25519 server pin)...\n", bundle.AgentID, bundle.URL)
	id, err := agent.Enroll(context.Background(), bundle, cfID, cfSecret, *xrayGRPC, *xrayBin, version)
	if err != nil {
		return err
	}
	if err := agent.SaveIdentity(*identityPath, id); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Enrollment succeeded! Credentials saved to %s (mode 0600).\n", *identityPath)
	fmt.Fprintf(os.Stderr, "Start service: sudo systemctl enable --now subman-agent\n")
	return nil
}

func runAgent(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	identityPath := fs.String("identity", envOrDefault("AGENT_IDENTITY_PATH", agent.DefaultIdentityPath), "path to enrolled identity.json")
	if err := fs.Parse(args); err != nil {
		return err
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	id, err := agent.LoadIdentity(*identityPath)
	if err != nil {
		return err
	}
	runner, err := agent.NewRunner(id, version, logger)
	if err != nil {
		return err
	}
	defer func() { _ = runner.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// SIGUSR1 triggers instant Xray restart replay (used by systemd xray-resync drop-in).
	usrCh := make(chan os.Signal, 1)
	signal.Notify(usrCh, syscall.SIGUSR1)
	defer signal.Stop(usrCh)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-usrCh:
				logger.Info("received SIGUSR1, notifying server of local xray restart")
				runner.NotifyXrayRestart("sigusr1")
			}
		}
	}()

	logger.Info("subman-agent starting",
		"version", version,
		"agent_id", id.AgentID,
		"server_url", id.URL,
		"xray_grpc", id.XrayGRPCAddr,
	)
	err = runner.Run(ctx)
	if ctx.Err() != nil {
		logger.Info("subman-agent stopped cleanly")
		return nil
	}
	return err
}

func readSecretLine(stdinReader *bufio.Reader, prompt string) (string, error) {
	if isTerminal(os.Stdin) {
		fmt.Fprint(os.Stderr, prompt)
		line, err := readHiddenTerminalLine(os.Stdin)
		fmt.Fprintln(os.Stderr)
		return strings.TrimSpace(line), err
	}
	if stdinReader == nil {
		stdinReader = bufio.NewReader(io.LimitReader(os.Stdin, 64<<10))
	}
	line, err := stdinReader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func envOrDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}
