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
	"syscall"
	"time"
)

const defaultConfigPath = "twin-runner.json"

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(os.Args[1:], os.LookupEnv, logger); err != nil {
		fmt.Fprintln(os.Stderr, "twin-runner:", err)
		os.Exit(1)
	}
}

func run(args []string, lookupEnv func(string) (string, bool), logger *slog.Logger) error {
	flagSet := flag.NewFlagSet("twin-runner", flag.ContinueOnError)
	flagSet.SetOutput(os.Stderr)
	configPath := flagSet.String("config", defaultConfigPath, "twin-runner JSON config path")
	if err := flagSet.Parse(args); err != nil {
		return err
	}
	cfg, err := LoadConfig(*configPath, lookupEnv)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serve(ctx, cfg, logger)
}

func serve(ctx context.Context, cfg Config, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.Default()
	}
	sessions := newSessionManager(cfg, newRodBrowser(cfg, logger), logger)
	return serveWithSessions(ctx, cfg, sessions, logger)
}

// serveWithSessions 启动 HTTP 控制面，并在 ctx 结束时关闭全部页面与浏览器。
func serveWithSessions(ctx context.Context, cfg Config, sessions *sessionManager, logger *slog.Logger) error {
	handler := NewHTTPHandler(cfg, sessions, logger)
	server := &http.Server{
		Addr:              cfg.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("listen %s: %w", cfg.Listen, err)
	}

	janitorCtx, stopJanitor := context.WithCancel(context.Background())
	go sessions.RunJanitor(janitorCtx)
	defer func() {
		stopJanitor()
		_, _ = sessions.CloseAll("shutdown")
		closeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = sessions.CloseBrowser(closeCtx)
	}()

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("twin-runner listening",
			"listen", listener.Addr().String(),
			"maxPages", cfg.MaxPages,
		)
		err := server.Serve(listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serveErr <- err
	}()

	select {
	case <-ctx.Done():
		logger.Info("twin-runner shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
		}
		return nil
	case err := <-serveErr:
		return err
	}
}
