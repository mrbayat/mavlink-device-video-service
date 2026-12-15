package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"mavlink-device-video-service/internal/config"
	"mavlink-device-video-service/internal/httpserver"
	"mavlink-device-video-service/internal/kafka"
	"mavlink-device-video-service/internal/mediamtx"
	"mavlink-device-video-service/internal/policy"
	"mavlink-device-video-service/internal/recording"
	"mavlink-device-video-service/internal/session"
	"mavlink-device-video-service/internal/token"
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
	if args := flag.Args(); len(args) > 0 {
		if args[0] != "recording" {
			fmt.Fprintf(os.Stderr, "unknown command %q\n", args[0])
			return 2
		}
		return runRecordingCommand(cfg, args[1:], os.Stdout, os.Stderr)
	}

	log := newLogger(cfg.LogLevel)
	slog.SetDefault(log)
	mtx := mediamtx.NewClient(cfg.MediaMTXAPIURL, cfg.MediaMTXTimeout)

	var (
		store    *policy.Store
		tokens   *token.Store
		sessions *session.Tracker
		tokenSrv *httpserver.TokenServer
	)
	if cfg.Secured {
		store = policy.NewStore(cfg.Policy.CacheFile)
		loaded, err := store.LoadCache()
		if err != nil && !errors.Is(err, policy.ErrCorruptCache) {
			log.Error("policy cache", "err", err.Error(), "path", cfg.Policy.CacheFile)
			return 1
		}
		if errors.Is(err, policy.ErrCorruptCache) {
			log.Warn("policy cache ignored", "err", err.Error(), "path", cfg.Policy.CacheFile)
		} else if loaded {
			log.Info("policy cache loaded", "revision", store.Current().Published.Revision)
		}
		tokens = token.New(cfg.Token.TTL, cfg.Token.MaxActive)
		sessions = session.NewTracker(cfg.Token.MaxActive)
		tlsCfg, err := httpserver.LoadServerTLS(cfg.TLS.CAFile, cfg.TLS.CertFile, cfg.TLS.KeyFile)
		if err != nil {
			log.Error("tls", "err", err.Error())
			return 1
		}
		tokenSrv = httpserver.NewTokenServer(cfg.Token.Listen, tlsCfg, store, tokens, log)
	}

	plain := httpserver.New(httpserver.Deps{
		Listen:        cfg.Listen,
		MTX:           mtx,
		APITimeout:    cfg.MediaMTXTimeout,
		Log:           log,
		Policy:        store,
		Tokens:        tokens,
		Sessions:      sessions,
		RequirePolicy: cfg.Secured,
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 2)
	go func() {
		errCh <- plain.ListenAndServe()
	}()
	if tokenSrv != nil {
		go func() {
			errCh <- tokenSrv.ListenAndServe()
		}()
	}

	var wg sync.WaitGroup
	if cfg.Secured {
		wake := make(chan struct{}, 1)
		signalPolicy := func() {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
		wg.Add(3)
		go func() {
			defer wg.Done()
			tokens.Run(ctx, time.Second)
		}()
		go func() {
			defer wg.Done()
			runMaintenance(ctx, cfg.ReconcileInterval, wake, sessions, mtx, store, cfg.MediaMTXTimeout, log)
		}()
		go func() {
			defer wg.Done()
			runKafka(ctx, cfg, store, log, func(policy.Published) { signalPolicy() })
		}()
	}

	// Recording is a side job: nothing above depends on it, and an object store
	// that is down or slow only delays uploads.
	if cfg.Recording.DisabledReason != "" {
		log.Error("recording uploads disabled: settings are not usable", "err", cfg.Recording.DisabledReason)
	}
	if rec := cfg.Recording; rec.Enabled {
		store, err := recording.NewMinIOStore(recording.MinIOOptions{
			Endpoint:  rec.MinIO.Endpoint,
			Port:      rec.MinIO.Port,
			UseSSL:    rec.MinIO.UseSSL,
			AccessKey: rec.MinIO.AccessKey,
			SecretKey: rec.MinIO.SecretKey,
		}, rec.Bucket, rec.RetentionDays, log)
		if err != nil {
			log.Error("recording disabled", "err", err.Error())
		} else {
			log.Info("recording uploads enabled", "dir", rec.Dir, "bucket", rec.Bucket,
				"endpoint", rec.MinIO.Endpoint, "port", rec.MinIO.Port, "ssl", rec.MinIO.UseSSL,
				"retention_days", rec.RetentionDays)
			up := recording.NewUploader(rec.Dir, store, rec.ScanInterval, rec.Settle, log)
			wg.Add(1)
			go func() {
				defer wg.Done()
				up.Run(ctx)
			}()
		}
	}
	// Keep MediaMTX recording what the operator's switch says. MediaMTX
	// forgets it on every restart; the state file does not. This also runs
	// when the uploads could not be started: MediaMTX records all the same.
	if rec := cfg.Recording; rec.Enabled || rec.DisabledReason != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			keepRecordingSwitch(ctx, rec.StateFile, rec.Dir, cfg.ReconcileInterval, cfg.MediaMTXTimeout, mtx, log)
		}()
	}

	select {
	case <-ctx.Done():
		log.Info("shutdown signal", "timeout", cfg.ShutdownTimeout.String())
	case err := <-errCh:
		stop()
		if err != nil {
			log.Error("http server failed", "err", err.Error())
			shutdown(cfg, plain, tokenSrv, &wg, log)
			return 1
		}
	}

	return shutdown(cfg, plain, tokenSrv, &wg, log)
}

func shutdown(cfg *config.Config, plain *httpserver.Server, tokenSrv *httpserver.TokenServer, wg *sync.WaitGroup, log *slog.Logger) int {
	shCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	var err error
	if tokenSrv != nil {
		err = errors.Join(err, tokenSrv.Shutdown(shCtx))
	}
	err = errors.Join(err, plain.Shutdown(shCtx))
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-shCtx.Done():
		log.Error("shutdown timed out waiting for background tasks")
		return 1
	}
	if err != nil {
		log.Error("shutdown", "err", err.Error())
		return 1
	}
	log.Info("stopped")
	return 0
}

func runKafka(ctx context.Context, cfg *config.Config, store *policy.Store, log *slog.Logger, onApplied func(policy.Published)) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		client, err := kafka.Open(cfg.Kafka.Brokers, cfg.Kafka.Timeout, cfg.Kafka.Username, cfg.Kafka.Password)
		if err != nil {
			log.Warn("kafka dial", "err", err.Error())
			if !sleepCtx(ctx, backoff) {
				return
			}
			if backoff < 10*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
		groupID := uniqueGroup(cfg.Kafka.GroupID)
		log.Info("kafka consume", "topic", cfg.Kafka.Topic, "group", groupID)
		cons, err := client.Consume(ctx, cfg.Kafka.Topic, groupID, func(_ context.Context, value []byte) error {
			return store.HandleKafka(value, log, onApplied)
		}, log)
		if err != nil {
			log.Warn("kafka consume start", "err", err.Error())
			_ = client.Close()
			if !sleepCtx(ctx, backoff) {
				return
			}
			continue
		}
		<-ctx.Done()
		if err := cons.Close(); err != nil {
			log.Warn("kafka consumer close", "err", err.Error())
		}
		if err := client.Close(); err != nil {
			log.Warn("kafka client close", "err", err.Error())
		}
		return
	}
}

func runMaintenance(ctx context.Context, interval time.Duration, wake <-chan struct{}, tr *session.Tracker, mtx *mediamtx.Client, store *policy.Store, timeout time.Duration, log *slog.Logger) {
	kick := func(proto, id string) error {
		kctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		var err error
		switch proto {
		case "srt":
			err = mtx.KickSRT(kctx, id)
		case "webrtc":
			err = mtx.KickWebRTC(kctx, id)
		default:
			err = fmt.Errorf("unknown protocol %q", proto)
		}
		if err != nil {
			log.Warn("kick failed", "protocol", proto, "id", id, "err", err.Error())
			return err
		}
		log.Info("kicked", "protocol", proto, "id", id)
		return nil
	}
	reconcile := func() {
		rctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		srt, err := mtx.ListSRTConns(rctx)
		if err != nil {
			log.Warn("list srt", "err", err.Error())
			return
		}
		web, err := mtx.ListWebRTCSessions(rctx)
		if err != nil {
			log.Warn("list webrtc", "err", err.Error())
			return
		}
		tr.Reconcile(connIDs(srt), connIDs(web), kick)
	}
	reconcile()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			reconcile()
		case <-wake:
			tr.Reevaluate(store.Current(), kick)
		}
	}
}

func connIDs(items []mediamtx.Conn) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		if it.ID != "" {
			out = append(out, it.ID)
		}
	}
	return out
}

func uniqueGroup(prefix string) string {
	if prefix == "" {
		prefix = "mavlink-device-video-control"
	}
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	}
	return prefix + "-" + hex.EncodeToString(b[:])
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// keepRecordingSwitch applies the recording state file to MediaMTX now and
// then every interval. A problem is logged when it starts and when it changes,
// not on every round.
func keepRecordingSwitch(ctx context.Context, stateFile, dir string, interval, timeout time.Duration, mtx recording.PathConfig, log *slog.Logger) {
	t := time.NewTicker(interval)
	defer t.Stop()
	lastErr := ""
	for {
		st, err := recording.LoadState(stateFile)
		var changes []recording.Change
		if err == nil {
			actx, cancel := context.WithTimeout(ctx, 3*timeout)
			changes, err = recording.Apply(actx, st, dir, mtx)
			cancel()
		}
		for _, c := range changes {
			log.Info("recording switched", "path", c.Name, "record", c.Record)
		}
		msg := ""
		if err != nil && ctx.Err() == nil {
			msg = err.Error()
		}
		if msg != lastErr {
			if msg != "" {
				log.Warn("recording switch not applied", "err", msg)
			} else {
				log.Info("recording switch applied again")
			}
			lastErr = msg
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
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
