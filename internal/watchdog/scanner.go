// Package watchdog executa varreduras periódicas (somente leitura na Fase 1)
// na tabela de estados do pf para detectar stale states presos em túneis DOWN
// ou sessões UDP antigas presas em túneis de backup quando o Tier 1 está HEALTHY.
package watchdog

import (
	"context"
	"encoding/json"
	"log"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/mateus0032/probelink-opnsense-go/internal/database"
	"github.com/mateus0032/probelink-opnsense-go/internal/pfstate"
)

const (
	ReasonTunnelDown     = "tunnel_down"
	ReasonBackupStaleUDP = "backup_stale_udp"
	maxSamplesPerFinding = 10
)

// MonitoredTunnel representa um gateway/túnel monitorado e seu estado atual de saúde.
type MonitoredTunnel struct {
	GroupID     string // "__default__" ou nome do Gateway Group
	GatewayName string
	Interface   string // interface FreeBSD resolvida (ex: "wg0")
	LocalIP     net.IP // IP local da interface (ex: 10.250.0.2)
	RemoteIP    net.IP // IP remoto/monitor do túnel (ex: 10.250.0.1)
	Status      string // "online", "degraded", "offline"
	IsPrimary   bool   // Tier 1 do domínio
	IsActive    bool   // gateway atualmente ativo
}

// TopologyProvider fornece a visão atual dos túneis monitorados.
type TopologyProvider interface {
	ListMonitoredTunnels() []MonitoredTunnel
}

// Finding representa stale states detectados em um túnel específico durante uma varredura.
type Finding struct {
	GroupID        string   `json:"group_id"`
	GatewayName    string   `json:"gateway_name"`
	Interface      string   `json:"interface"`
	Reason         string   `json:"reason"`
	StaleCount     int      `json:"stale_count"`
	ProtectedCount int      `json:"protected_count"`
	DryRun         bool     `json:"dry_run"`
	Samples        []string `json:"samples,omitempty"`
}

// ScanReport consolida o resultado de uma execução do Watchdog.
type ScanReport struct {
	Timestamp      time.Time `json:"timestamp"`
	TotalPFStates  int       `json:"total_pf_states"`
	TotalStale     int       `json:"total_stale"`
	TotalProtected int       `json:"total_protected"`
	DryRun         bool      `json:"dry_run"`
	Findings       []Finding `json:"findings"`
}

// ReportSink persiste o relatório do Watchdog (ex: SQLite para exibição na WebGUI).
type ReportSink interface {
	SaveWatchdogReport(report ScanReport) error
}

// KillRecorder persiste eventos de limpeza executados pelo Watchdog.
type KillRecorder interface {
	RecordStateKill(rec database.StateKillRecord) error
}

// Config define os parâmetros do Watchdog Scanner.
type Config struct {
	Interval         time.Duration
	BackupUDPMinAge  time.Duration
	DryRun           bool
	OnlyTunnelIfaces bool
	AutoClean        bool
	ProtectedPorts   []uint16
	ProtectedIPs     []net.IP
	ProbeMonitorIPs  []net.IP
}

// DefaultConfig retorna os defaults seguros (modo observação / dry_run, auto_clean=false, apenas túneis).
func DefaultConfig() Config {
	return Config{
		Interval:         30 * time.Second,
		BackupUDPMinAge:  2 * time.Minute,
		DryRun:           true,
		OnlyTunnelIfaces: true,
		AutoClean:        false,
		ProtectedPorts:   []uint16{51820, 51821},
	}
}

// Scanner executa varreduras periódicas da tabela de estados do pf (somente leitura por padrão,
// ou limpeza cirúrgica opcional quando AutoClean=true e DryRun=false).
type Scanner struct {
	Source         pfstate.StateSource
	Topology       TopologyProvider
	Sink           ReportSink
	Killer         *pfstate.Killer
	KillSink       KillRecorder
	ConfigProvider func() Config
	Config         Config
	Logger         *log.Logger
	Now            func() time.Time

	mu                  sync.Mutex
	primaryHealthySince map[string]time.Time
	lastReport          ScanReport
}

// NewScanner cria um Scanner configurado.
func NewScanner(src pfstate.StateSource, topo TopologyProvider, sink ReportSink, cfg Config, logger *log.Logger) *Scanner {
	if logger == nil {
		logger = log.Default()
	}
	if cfg.Interval <= 0 {
		cfg.Interval = 30 * time.Second
	}
	if cfg.BackupUDPMinAge <= 0 {
		cfg.BackupUDPMinAge = 2 * time.Minute
	}
	return &Scanner{
		Source:              src,
		Topology:            topo,
		Sink:                sink,
		Config:              cfg,
		Logger:              logger,
		Now:                 time.Now,
		primaryHealthySince: make(map[string]time.Time),
	}
}

// LastReport retorna o último relatório gerado (thread-safe).
func (s *Scanner) LastReport() ScanReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastReport
}

// Run executa o loop periódico do Watchdog até o cancelamento do contexto.
func (s *Scanner) Run(ctx context.Context) {
	interval := s.Config.Interval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	s.Logger.Printf("[Watchdog] Iniciado em modo observacao (dry_run=%v, intervalo=%s, backup_udp_min_age=%s)",
		s.Config.DryRun, interval, s.Config.BackupUDPMinAge)

	// Executa primeira varredura após um pequeno atraso para dar tempo aos workers popularem o status.
	initTimer := time.NewTimer(5 * time.Second)
	select {
	case <-ctx.Done():
		initTimer.Stop()
		return
	case <-initTimer.C:
		_, _ = s.ScanOnce(ctx)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			s.Logger.Println("[Watchdog] Encerrado")
			return
		case <-ticker.C:
			_, _ = s.ScanOnce(ctx)
		}
	}
}

// ScanOnce executa uma única varredura da tabela do pf.
func (s *Scanner) ScanOnce(ctx context.Context) (ScanReport, error) {
	now := s.Now()
	cfg := s.Config
	if s.ConfigProvider != nil {
		dyn := s.ConfigProvider()
		cfg.DryRun = dyn.DryRun
		cfg.AutoClean = dyn.AutoClean
		cfg.OnlyTunnelIfaces = dyn.OnlyTunnelIfaces
		if len(dyn.ProtectedPorts) > 0 {
			cfg.ProtectedPorts = dyn.ProtectedPorts
		}
		if dyn.BackupUDPMinAge > 0 {
			cfg.BackupUDPMinAge = dyn.BackupUDPMinAge
		}
	}

	effectiveDryRun := cfg.DryRun || !cfg.AutoClean || s.Killer == nil
	report := ScanReport{
		Timestamp: now,
		DryRun:    effectiveDryRun,
		Findings:  []Finding{},
	}

	if s.Topology == nil || s.Source == nil {
		return report, nil
	}

	tunnels := s.Topology.ListMonitoredTunnels()
	if len(tunnels) == 0 {
		s.saveReport(report)
		return report, nil
	}

	states, err := s.Source.ListStates(ctx)
	if err != nil {
		s.Logger.Printf("[Watchdog] WARNING: falha ao ler estados do pf: %v", err)
		return report, err
	}
	report.TotalPFStates = len(states)

	// Atualiza rastreamento de quanto tempo o Tier 1 de cada domínio está HEALTHY e ativo.
	primaryHealthyLongEnough := s.updatePrimaryHealth(tunnels, now)

	// Coleta todos os RemoteIPs como IPs de probe protegidos.
	probeIPs := make([]net.IP, 0, len(s.Config.ProbeMonitorIPs)+len(tunnels))
	probeIPs = append(probeIPs, s.Config.ProbeMonitorIPs...)
	for _, t := range tunnels {
		if t.RemoteIP != nil {
			probeIPs = append(probeIPs, t.RemoteIP)
		}
	}

	for _, t := range tunnels {
		if t.Interface == "" && t.LocalIP == nil {
			continue
		}
		if cfg.OnlyTunnelIfaces && !pfstate.IsTunnelInterface(t.Interface) {
			continue
		}

		status := strings.ToLower(strings.TrimSpace(t.Status))
		var (
			policy pfstate.Policy
			minAge time.Duration
			reason string
		)

		switch {
		case status == "offline":
			policy = pfstate.PolicyFailoverKill
			reason = ReasonTunnelDown
		case !t.IsPrimary && !t.IsActive && primaryHealthyLongEnough[t.GroupID]:
			policy = pfstate.PolicyFailbackUDP
			minAge = cfg.BackupUDPMinAge
			reason = ReasonBackupStaleUDP
		default:
			continue
		}

		target := pfstate.TunnelTarget{
			GatewayName: t.GatewayName,
			Interface:   t.Interface,
			LocalIP:     t.LocalIP,
			RemoteIP:    t.RemoteIP,
		}
		filterOpts := pfstate.FilterOptions{
			Policy:          policy,
			MinAge:          minAge,
			ProtectedPorts:  cfg.ProtectedPorts,
			ProtectedIPs:    cfg.ProtectedIPs,
			ProbeMonitorIPs: probeIPs,
		}
		res := pfstate.SelectStates(states, target, filterOpts)

		if len(res.Matched) == 0 && len(res.Protected) == 0 {
			continue
		}

		samples := make([]string, 0, min(len(res.Matched), maxSamplesPerFinding))
		for i := 0; i < len(res.Matched) && i < maxSamplesPerFinding; i++ {
			samples = append(samples, res.Matched[i].String())
		}

		if len(res.Matched) > 0 {
			finding := Finding{
				GroupID:        t.GroupID,
				GatewayName:    t.GatewayName,
				Interface:      t.Interface,
				Reason:         reason,
				StaleCount:     len(res.Matched),
				ProtectedCount: len(res.Protected),
				DryRun:         effectiveDryRun,
				Samples:        samples,
			}
			report.Findings = append(report.Findings, finding)
			report.TotalStale += finding.StaleCount
			report.TotalProtected += finding.ProtectedCount

			if effectiveDryRun {
				s.Logger.Printf("[Watchdog][DRY-RUN] group=%s gw=%s iface=%s reason=%s stale=%d protected=%d",
					finding.GroupID, finding.GatewayName, finding.Interface, finding.Reason, finding.StaleCount, finding.ProtectedCount)
				for _, sample := range samples {
					s.Logger.Printf("[Watchdog][DRY-RUN]   stale_state: %s", sample)
				}
			} else {
				s.Killer.UpdateRuntimeConfig(false, 0)
				kRes, kErr := s.Killer.KillTunnelStates(ctx, target, filterOpts, "watchdog_"+reason)
				if kErr != nil {
					s.Logger.Printf("[Watchdog] ERROR auto-clean gw=%s iface=%s: %v", t.GatewayName, t.Interface, kErr)
				} else if !kRes.SkippedCooldown && kRes.Matched > 0 && s.KillSink != nil {
					sj, _ := json.Marshal(kRes.Samples)
					_ = s.KillSink.RecordStateKill(database.StateKillRecord{
						Timestamp:    float64(kRes.Timestamp.UnixNano()) / 1e9,
						GroupID:      t.GroupID,
						GatewayName:  kRes.GatewayName,
						Interface:    kRes.Interface,
						Reason:       kRes.Reason,
						Policy:       string(kRes.Policy),
						DryRun:       kRes.DryRun,
						BulkFallback: kRes.BulkFallback,
						Matched:      kRes.Matched,
						Killed:       kRes.Killed,
						Failed:       kRes.Failed,
						Protected:    kRes.Protected,
						SamplesJSON:  string(sj),
					})
				}
			}
		} else {
			report.TotalProtected += len(res.Protected)
		}
	}

	s.saveReport(report)
	return report, nil
}

func (s *Scanner) updatePrimaryHealth(tunnels []MonitoredTunnel, now time.Time) map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	healthyLongEnough := make(map[string]bool)
	seenGroups := make(map[string]bool)

	for _, t := range tunnels {
		if !t.IsPrimary {
			continue
		}
		seenGroups[t.GroupID] = true
		status := strings.ToLower(strings.TrimSpace(t.Status))
		if status == "online" && t.IsActive {
			since, ok := s.primaryHealthySince[t.GroupID]
			if !ok {
				since = now
				s.primaryHealthySince[t.GroupID] = since
			}
			if now.Sub(since) >= s.Config.BackupUDPMinAge {
				healthyLongEnough[t.GroupID] = true
			}
		} else {
			delete(s.primaryHealthySince, t.GroupID)
		}
	}

	// Limpa grupos removidos da topologia.
	for gid := range s.primaryHealthySince {
		if !seenGroups[gid] {
			delete(s.primaryHealthySince, gid)
		}
	}

	return healthyLongEnough
}

func (s *Scanner) saveReport(report ScanReport) {
	s.mu.Lock()
	s.lastReport = report
	s.mu.Unlock()

	if s.Sink != nil {
		if err := s.Sink.SaveWatchdogReport(report); err != nil {
			s.Logger.Printf("[Watchdog] WARNING: falha ao salvar telemetria: %v", err)
		}
	}
}
