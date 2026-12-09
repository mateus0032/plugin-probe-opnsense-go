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
	"github.com/mateus0032/probelink-opnsense-go/internal/pfstate"
	"github.com/mateus0032/probelink-opnsense-go/internal/ping"
	"github.com/mateus0032/probelink-opnsense-go/internal/symmetry"
	"github.com/mateus0032/probelink-opnsense-go/internal/updater"
	"github.com/mateus0032/probelink-opnsense-go/internal/watchdog"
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
	auditSymmetryOnly := flag.Bool("audit-symmetry", false, "Run symmetry audit once and exit")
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

	if *auditSymmetryOnly {
		snapOnce := xmlconfig.LoadSnapshot(cfg.ConfigXML)
		aud := symmetry.NewAuditor(
			symmetry.NewExecCollector(cfg.ConfigXML, pfstate.NewExecSource()),
			&symmetry.DBReportSink{DB: db},
			5*time.Minute,
			logger,
		)
		aud.Options = symmetry.Options{
			OnlyGatewayTunnels: snapOnce.SymmetryAudit.OnlyGatewayTunnels,
			IgnoredInterfaces:  snapOnce.SymmetryAudit.IgnoredInterfaces,
			IgnoredSNATSubnets: snapOnce.SymmetryAudit.IgnoredSNATSubnets,
		}
		rep, err := aud.AuditOnce(context.Background())
		if err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: symmetry audit failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Symmetry audit completed: status=%s errors=%d warns=%d ok=%d\n",
			rep.OverallStatus, rep.ErrorCount, rep.WarnCount, rep.OKCount)
		os.Exit(0)
	}

	pinger := ping.NewEngine(cfg.PacketCount, cfg.PingTimeout, cfg.ConfigXML, logger)
	pinger.SlidingWindowSize = 20
	defer pinger.Close()

	upd := updater.NewXMLUpdater(cfg, logger)
	history := workers.NewHistoryStore()

	snap := xmlconfig.LoadSnapshot(cfg.ConfigXML)
	shCfg := snap.StateHygiene

	pfSrc := pfstate.NewExecSource()
	killCfg := pfstate.DefaultKillConfig()
	killCfg.DryRun = shCfg.DryRun
	if shCfg.KillCooldownSec > 0 {
		killCfg.Cooldown = time.Duration(shCfg.KillCooldownSec) * time.Second
	}
	pfKiller := pfstate.NewKiller(pfSrc, killCfg, logger)
	history.Hygiene = workers.NewHygieneEngine(shCfg, pfKiller, pinger, db, logger)

	logger.Printf("DB Path: %s | Config XML: %s", cfg.DBPath, cfg.ConfigXML)
	logger.Printf("Default Link enabled: %v (%d gateways) | Groups enabled: %d",
		snap.Default.Config != nil && snap.Default.Config.Enabled, len(snap.Default.Gateways), len(snap.Groups))
	logger.Printf("State Hygiene enabled=%v dry_run=%v kill_on_failover=%v hold_down=%ds cooldown=%ds",
		shCfg.Enabled, shCfg.DryRun, shCfg.KillOnFailover, shCfg.FailbackHoldDownSec, shCfg.KillCooldownSec)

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
		var lastWake time.Time
		if err := netmon.WatchLinkEvents(ctx, func(ev netmon.LinkEvent) {
			logger.Printf("[PF_ROUTE] Evento %s na interface %q -> invalidando cache da interface", ev.Type, ev.Iface)
			pinger.InvalidateInterfaceCache(ev.Iface)
			if time.Since(lastWake) >= 500*time.Millisecond {
				lastWake = time.Now()
				sched.WakeAll()
			}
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

	if shCfg.Enabled {
		wdCfg := watchdog.DefaultConfig()
		wdCfg.DryRun = shCfg.DryRun
		wdCfg.AutoClean = shCfg.WatchdogAutoClean
		wdCfg.OnlyTunnelIfaces = shCfg.OnlyTunnelIfaces
		if shCfg.WatchdogIntervalSec > 0 {
			wdCfg.Interval = time.Duration(shCfg.WatchdogIntervalSec) * time.Second
		}
		if len(shCfg.ProtectedPorts) > 0 {
			wdCfg.ProtectedPorts = shCfg.ProtectedPorts
		}
		wdScanner := watchdog.NewScanner(
			pfSrc,
			&watchdog.LiveTopologyProvider{
				Loader:   sched.Loader,
				DB:       db,
				Resolver: pinger,
			},
			&watchdog.DBReportSink{DB: db},
			wdCfg,
			logger,
		)
		wdScanner.Killer = pfKiller
		wdScanner.KillSink = db
		wdScanner.ConfigProvider = func() watchdog.Config {
			cur := sched.Loader.Load().StateHygiene
			return watchdog.Config{
				DryRun:           cur.DryRun,
				AutoClean:        cur.WatchdogAutoClean,
				OnlyTunnelIfaces: cur.OnlyTunnelIfaces,
				ProtectedPorts:   cur.ProtectedPorts,
			}
		}
		go wdScanner.Run(ctx)
	}

	symCfg := snap.SymmetryAudit
	if symCfg.Enabled {
		symInterval := time.Duration(symCfg.IntervalSec) * time.Second
		if symInterval <= 0 {
			symInterval = 5 * time.Minute
		}
		auditor := symmetry.NewAuditor(
			symmetry.NewExecCollector(cfg.ConfigXML, pfSrc),
			&symmetry.DBReportSink{DB: db},
			symInterval,
			logger,
		)
		auditor.Options = symmetry.Options{
			OnlyGatewayTunnels: symCfg.OnlyGatewayTunnels,
			IgnoredInterfaces:  symCfg.IgnoredInterfaces,
			IgnoredSNATSubnets: symCfg.IgnoredSNATSubnets,
		}
		auditor.OptionsProvider = func() symmetry.Options {
			cur := sched.Loader.Load().SymmetryAudit
			return symmetry.Options{
				OnlyGatewayTunnels: cur.OnlyGatewayTunnels,
				IgnoredInterfaces:  cur.IgnoredInterfaces,
				IgnoredSNATSubnets: cur.IgnoredSNATSubnets,
			}
		}
		go auditor.Run(ctx)
	}

	logger.Println("Monitoring started (Default Link + per-group goroutines + PF_ROUTE + Watchdog + Symmetry)")
	sched.Run(ctx)
	logger.Println("Probe Link daemon stopped")
}
