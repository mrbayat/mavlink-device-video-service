package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"mavlink-device-video-service/internal/config"
	"mavlink-device-video-service/internal/httpserver"
	"mavlink-device-video-service/internal/mediamtx"
)

func main() {
	os.Exit(run())
}

func run() int {
	cfgPath := flag.String("config", "config/video-control.local.yaml", "path to video-control YAML config")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config: %v\n", err)
		return 2
	}

	log := newLogger(cfg.LogLevel)
	mtx := mediamtx.NewClient(cfg.MediaMTXAPIURL, cfg.MediaMTXTimeout)
	srv := httpserver.New(cfg.Listen, mtx, cfg.MediaMTXTimeout, log)

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe()
	}()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	select {
	case <-ctx.Done():
		log.Info("shutdown signal", "timeout", cfg.ShutdownTimeout.String())
	case err := <-errCh:
		if err != nil {
			log.Error("http server failed", "err", err)
			return 1
		}
		return 0
	}

	shCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shCtx); err != nil {
		log.Error("shutdown", "err", err)
		return 1
	}
	log.Info("stopped")
	return 0
}

func newLogger(level string) *slog.Logger {
	var lv slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lv = slog.LevelDebug
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	h := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lv})
	return slog.New(h)
}
