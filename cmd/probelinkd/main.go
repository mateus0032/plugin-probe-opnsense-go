// probelinkd — Daemon Go do Probe Link para OPNsense.
// Binário estático (CGO_ENABLED=0) com SQLite pure-Go, sockets ICMP persistentes,
// janela deslizante + jitter/P95, quórum multi-alvo, listener PF_ROUTE do FreeBSD
// e goroutines independentes para Default Link + Gateway Groups.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mateus0032/probelink-opnsense-go/internal/config"
	"github.com/mateus0032/probelink-opnsense-go/internal/database"
	"github.com/mateus0032/probelink-opnsense-go/internal/netmon"
	"github.com/mateus0032/probelink-opnsense-go/internal/ping"
	"github.com/mateus0032/probelink-opnsense-go/internal/updater"
	"github.com/mateus0032/probelink-opnsense-go/internal/workers"
	"github.com/mateus0032/probelink-opnsense-go/internal/xmlconfig"
)

func setupLogger(logPath string) (*log.Logger, io.Closer, error) {
	if dir := filepath.Dir(logPath); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, nil, err
		}
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, nil, err
	}
	return log.New(f, "", log.LstdFlags), f, nil
}

func main() {
	checkOnly := flag.Bool("check", false, "Run health check only")
	_ = flag.Bool("daemon", false, "Run as daemon (compatibility flag)")
	flag.Parse()

	cfg := config.DefaultConfig()

	if *checkOnly {
		if err := cfg.Validate(); err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("Health check passed")
		os.Exit(0)
	}

	if os.Geteuid() != 0 {
		fmt.Fprintln(os.Stderr, "ERROR: Must run as root")
		os.Exit(1)
	}

	logger, logFile, err := setupLogger(cfg.LogPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "FATAL: cannot open log file: %v\n", err)
		os.Exit(1)
	}
	defer logFile.Close()

	if err := cfg.Validate(); err != nil {
		logger.Printf("ERROR: Health check failed: %v", err)
		os.Exit(1)
	}

	logger.Println(strings.Repeat("=", 60))
	logger.Printf("Probe Link %s (Go High-Performance Engine)", config.Version)
	logger.Println(strings.Repeat("=", 60))

	db, err := database.NewManager(cfg.DBPath, logger)
	if err != nil {
		logger.Printf("FATAL: database init failed: %v", err)
		os.Exit(1)
	}
	defer db.Close()

	pinger := ping.NewEngine(cfg.PacketCount, cfg.PingTimeout, cfg.ConfigXML, logger)
	pinger.SlidingWindowSize = 20
	defer pinger.Close()

	upd := updater.NewXMLUpdater(cfg, logger)
	history := workers.NewHistoryStore()

	snap := xmlconfig.LoadSnapshot(cfg.ConfigXML)
	logger.Printf("DB Path: %s | Config XML: %s", cfg.DBPath, cfg.ConfigXML)
	logger.Printf("Default Link enabled: %v (%d gateways) | Groups enabled: %d",
		snap.Default.Config != nil && snap.Default.Config.Enabled, len(snap.Default.Gateways), len(snap.Groups))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	sched := workers.NewScheduler(
		cfg.ConfigXML,
		db,
		pinger,
		upd,
		history,
		cfg.SmoothingAlpha,
		cfg.PacketCount,
		logger,
	)

	go func() {
		if err := netmon.WatchLinkEvents(ctx, func(ev netmon.LinkEvent) {
			logger.Printf("[PF_ROUTE] Evento %s na interface %q -> invalidando cache e reavaliando links", ev.Type, ev.Iface)
			pinger.InvalidateInterfaceCache()
			sched.WakeAll()
		}); err != nil {
			logger.Printf("WARNING: listener PF_ROUTE indisponivel (%v)", err)
		}
	}()

	go func() {
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = db.CleanupHistory(cfg.HistoryRetentionDays)
			}
		}
	}()

	logger.Println("Monitoring started (Default Link + per-group goroutines + PF_ROUTE)")
	sched.Run(ctx)
	logger.Println("Probe Link daemon stopped")
}
