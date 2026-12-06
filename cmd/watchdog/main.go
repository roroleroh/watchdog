// Command watchdog is the main entry point.
// Subcommands: serve | keepalive | migrate | apikey create | version
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/roroleroh/watchdog/internal/api"
	"github.com/roroleroh/watchdog/internal/checks"
	"github.com/roroleroh/watchdog/internal/config"
	"github.com/roroleroh/watchdog/internal/engine"
	"github.com/roroleroh/watchdog/internal/keepalive"
	"github.com/roroleroh/watchdog/internal/notify"
	"github.com/roroleroh/watchdog/internal/scheduler"
	"github.com/roroleroh/watchdog/internal/store"
)

// version is set by the release workflow via ldflags.
var version = "dev"

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	switch os.Args[1] {
	case "serve":
		cmdServe()
	case "keepalive":
		cmdKeepalive()
	case "migrate":
		cmdMigrate()
	case "apikey":
		if len(os.Args) < 3 || os.Args[2] != "create" {
			fmt.Fprintln(os.Stderr, "usage: watchdog apikey create --scope admin --name me")
			os.Exit(1)
		}
		cmdApikeyCreate()
	case "notify":
		cmdNotify()
	case "version":
		fmt.Println(version)
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println("usage: watchdog <command>")
	fmt.Println("commands:")
	fmt.Println("  serve             start the monitoring server")
	fmt.Println("  keepalive         run the Oracle idle-reclaim CPU keeper")
	fmt.Println("  migrate           run database migrations and exit")
	fmt.Println("  apikey create     create a new API key")
	fmt.Println("  notify            send a notification via ntfy (reads /etc/watchdog/config.yaml)")
	fmt.Println("  version           print version and exit")
}

// loadConfig loads the config from the path given by WATCHDOG_CONFIG or the first arg after the command.
func loadConfig(args []string) (*config.Config, error) {
	path := "/etc/watchdog/config.yaml"
	if v := os.Getenv("WATCHDOG_CONFIG"); v != "" {
		path = v
	}
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "--config" || args[i] == "-config" {
			path = args[i+1]
		}
	}
	cfg, err := config.Load(path)
	if err != nil {
		// If config file not found, return defaults (for Docker/CI environments)
		if os.IsNotExist(err) {
			return config.DefaultConfig(), nil
		}
		return nil, err
	}
	return cfg, nil
}

func newLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
}

func cmdServe() {
	log := newLogger()

	cfg, err := loadConfig(os.Args[2:])
	if err != nil {
		log.Error("load config", "err", err)
		os.Exit(1)
	}

	// Set GOMEMLIMIT if configured
	if cfg.GoMemLimit != "" {
		if err := setMemLimit(cfg.GoMemLimit); err != nil {
			log.Warn("set GOMEMLIMIT", "err", err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Open database
	db, err := store.Open(ctx, cfg.DBPath, log)
	if err != nil {
		log.Error("open database", "err", err)
		os.Exit(1)
	}
	defer db.Close()

	log.Info("database opened", "path", cfg.DBPath)

	// Set up notifier
	var notifier notify.Notifier
	if cfg.Ntfy.URL != "" && cfg.Ntfy.Topic != "" {
		notifier = notify.NewNtfyNotifier(cfg.Ntfy.URL, cfg.Ntfy.Topic, cfg.Ntfy.Token, log)
	}

	// Check registry
	reg := checks.NewRegistry()

	// API server (created before engine/scheduler so we can pass the broadcaster)
	var apiServer *api.Server // forward declaration for broadcaster

	// Engine
	var bc engine.EventBroadcaster
	bc = &apiBroadcaster{srv: &apiServer}

	apiBase := "https://watchdog-api.ares-studio.net"
	if v := os.Getenv("WATCHDOG_API_BASE"); v != "" {
		apiBase = v
	}

	eng := engine.New(db, notifier, log, apiBase, cfg.PublicDashboardURL, bc)

	// Scheduler
	onResult := func(ctx context.Context, t *store.Target, r checks.Result, checkedAt time.Time) {
		rr := engine.ResultWithTarget{Target: t, Result: r, CheckedAt: checkedAt}
		if err := eng.ProcessResult(ctx, rr); err != nil {
			log.Error("process result", "target", t.Slug, "err", err)
		}
	}
	sched := scheduler.New(db, reg, cfg.Workers, onResult, log)

	// Now create the API server
	apiServer = api.New(db, cfg, reg, sched, eng, log)
	api.SetVersion(version)

	// Load all enabled targets into scheduler
	if err := sched.Reload(ctx); err != nil {
		log.Error("reload scheduler", "err", err)
	}

	// Start scheduler
	go sched.Run(ctx)
	log.Info("scheduler started", "workers", cfg.Workers)

	// Start retention/rollup job
	go retentionLoop(ctx, db, cfg, log)
	go rollupLoop(ctx, db, log)

	// Start reminder loop
	go reminderLoop(ctx, eng, cfg, log)

	// Start heartbeat missed checker
	go heartbeatLoop(ctx, eng, log)

	// HTTP server
	httpSrv := &http.Server{
		Addr:         cfg.Listen,
		Handler:      apiServer,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	// Graceful shutdown on SIGTERM/SIGINT
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)

	go func() {
		log.Info("HTTP server starting", "addr", cfg.Listen)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("HTTP server", "err", err)
			os.Exit(1)
		}
	}()

	<-sigCh
	log.Info("shutting down")
	cancel()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutdownCancel()
	httpSrv.Shutdown(shutdownCtx) //nolint:errcheck
	log.Info("shutdown complete")
}

// apiBroadcaster wraps the API server pointer for event broadcasting.
// The indirection is needed because the API server is created after the engine.
type apiBroadcaster struct {
	srv **api.Server
}

func (b *apiBroadcaster) Broadcast(ev *store.Event) {
	if *b.srv != nil {
		(*b.srv).Broadcast(ev)
	}
}

func retentionLoop(ctx context.Context, db *store.DB, cfg *config.Config, log *slog.Logger) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := db.RunRetention(ctx,
				cfg.Retention.Raw.Duration,
				cfg.Retention.Rollup5m.Duration,
				cfg.Retention.Rollup1h.Duration,
			); err != nil {
				log.Error("retention", "err", err)
			}
		}
	}
}

// rollupLoop keeps 5m/1h rollups current. Rollups resume from the newest written bucket and
// overwrite, so running often (and once at startup, to catch up) is cheap and idempotent.
func rollupLoop(ctx context.Context, db *store.DB, log *slog.Logger) {
	run := func() {
		if err := db.RunRollup5m(ctx); err != nil {
			log.Error("rollup 5m", "err", err)
			return
		}
		if err := db.RunRollup1h(ctx); err != nil {
			log.Error("rollup 1h", "err", err)
		}
	}
	run()
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}

func reminderLoop(ctx context.Context, eng *engine.Engine, cfg *config.Config, log *slog.Logger) {
	reminderEvery := cfg.Ntfy.ReminderEvery.Duration
	if reminderEvery <= 0 {
		reminderEvery = time.Hour
	}
	ticker := time.NewTicker(reminderEvery / 2)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := eng.SendReminders(ctx, reminderEvery); err != nil {
				log.Error("send reminders", "err", err)
			}
		}
	}
}

func heartbeatLoop(ctx context.Context, eng *engine.Engine, log *slog.Logger) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := eng.ProcessHeartbeatMissed(ctx); err != nil {
				log.Error("heartbeat missed check", "err", err)
			}
		}
	}
}

func cmdKeepalive() {
	log := newLogger()
	targetPct := 25.0
	if v := os.Getenv("WATCHDOG_KEEPALIVE_TARGET_PCT"); v != "" {
		fmt.Sscanf(v, "%f", &targetPct)
	}
	for i := 0; i < len(os.Args[2:])-1; i++ {
		if os.Args[2+i] == "--target-pct" {
			fmt.Sscanf(os.Args[2+i+1], "%f", &targetPct)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-sigCh
		cancel()
	}()

	runner := keepalive.New(targetPct, log)
	runner.Run(ctx)
}

func cmdMigrate() {
	log := newLogger()
	cfg, err := loadConfig(os.Args[2:])
	if err != nil {
		log.Error("load config", "err", err)
		os.Exit(1)
	}
	ctx := context.Background()
	db, err := store.Open(ctx, cfg.DBPath, log)
	if err != nil {
		log.Error("open database", "err", err)
		os.Exit(1)
	}
	db.Close()
	log.Info("migrations complete")
}

func cmdApikeyCreate() {
	log := newLogger()
	name := "default"
	scope := "admin"
	for i := 2; i < len(os.Args)-1; i++ {
		switch os.Args[i] {
		case "--name":
			name = os.Args[i+1]
		case "--scope":
			scope = os.Args[i+1]
		}
	}

	cfg, err := loadConfig(os.Args[2:])
	if err != nil {
		log.Error("load config", "err", err)
		os.Exit(1)
	}

	ctx := context.Background()
	db, err := store.Open(ctx, cfg.DBPath, log)
	if err != nil {
		log.Error("open database", "err", err)
		os.Exit(1)
	}
	defer db.Close()

	rawKey, err := generateKey()
	if err != nil {
		log.Error("generate key", "err", err)
		os.Exit(1)
	}

	hash := hashKey(rawKey)
	k := &store.APIKey{Name: name, Hash: hash, Scope: scope}
	if err := db.CreateAPIKey(ctx, k); err != nil {
		log.Error("create api key", "err", err)
		os.Exit(1)
	}

	fmt.Printf("API key created:\n  Name:  %s\n  Scope: %s\n  Key:   %s\n\nStore this key safely — it won't be shown again.\n",
		name, scope, rawKey)
}

func generateKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func hashKey(raw string) string {
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
}

// cmdNotify sends a one-shot notification via ntfy using the config in /etc/watchdog/config.yaml.
// Usage: watchdog notify --title "..." --message "..." [--priority N]
func cmdNotify() {
	title := ""
	message := ""
	priority := 3
	for i := 2; i < len(os.Args); i++ {
		switch os.Args[i] {
		case "--title":
			if i+1 < len(os.Args) {
				title = os.Args[i+1]
				i++
			}
		case "--message":
			if i+1 < len(os.Args) {
				message = os.Args[i+1]
				i++
			}
		case "--priority":
			if i+1 < len(os.Args) {
				fmt.Sscanf(os.Args[i+1], "%d", &priority)
				i++
			}
		}
	}
	if title == "" || message == "" {
		fmt.Fprintln(os.Stderr, "usage: watchdog notify --title <title> --message <message> [--priority 1-5]")
		os.Exit(1)
	}

	log := newLogger()
	cfg, err := loadConfig(os.Args[2:])
	if err != nil {
		log.Error("load config", "err", err)
		os.Exit(1)
	}
	if cfg.Ntfy.URL == "" || cfg.Ntfy.Topic == "" {
		fmt.Fprintln(os.Stderr, "ntfy.url and ntfy.topic must be set in config")
		os.Exit(1)
	}

	notifier := notify.NewNtfyNotifier(cfg.Ntfy.URL, cfg.Ntfy.Topic, cfg.Ntfy.Token, log)
	ctx := context.Background()
	if err := notifier.Send(ctx, notify.Notification{
		Title:    title,
		Body:     message,
		Priority: priority,
	}); err != nil {
		log.Error("send notification", "err", err)
		os.Exit(1)
	}
}

func setMemLimit(limit string) error {
	// Convert "150MiB" to bytes and set GOMEMLIMIT via runtime/debug
	var bytes int64
	switch limit {
	case "150MiB":
		bytes = 150 * 1024 * 1024
	case "200MiB":
		bytes = 200 * 1024 * 1024
	case "100MiB":
		bytes = 100 * 1024 * 1024
	default:
		return fmt.Errorf("unsupported mem limit format: %s", limit)
	}
	debug.SetMemoryLimit(bytes)
	return nil
}
