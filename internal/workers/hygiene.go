package workers

import (
	"context"
	"encoding/json"
	"log"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/mateus0032/probelink-opnsense-go/internal/config"
	"github.com/mateus0032/probelink-opnsense-go/internal/database"
	"github.com/mateus0032/probelink-opnsense-go/internal/failover"
	"github.com/mateus0032/probelink-opnsense-go/internal/pfstate"
	"github.com/mateus0032/probelink-opnsense-go/internal/ping"
)

// SourceResolver abstrai ping.Engine.ResolveSource para resolução de interface/IP local.
type SourceResolver interface {
	ResolveSource(identifiers ...string) ping.SourceInfo
}

// HygieneEngine conecta a FSM de Failover (Hold-Down/histerese) ao PF Killer cirúrgico
// e registra o histórico de ações no SQLite.
type HygieneEngine struct {
	FSM      *failover.Manager
	Killer   *pfstate.Killer
	Resolver SourceResolver
	DB       *database.Manager
	Logger   *log.Logger
	Now      func() time.Time

	mu  sync.RWMutex
	cfg config.StateHygieneConfig
}

// NewHygieneEngine cria o coordenador de State Hygiene (Fase 2: FSM + Failover Kill).
func NewHygieneEngine(
	cfg config.StateHygieneConfig,
	killer *pfstate.Killer,
	resolver SourceResolver,
	db *database.Manager,
	logger *log.Logger,
) *HygieneEngine {
	if logger == nil {
		logger = log.Default()
	}
	holdDown := time.Duration(cfg.FailbackHoldDownSec) * time.Second
	if holdDown <= 0 {
		holdDown = 90 * time.Second
	}
	return &HygieneEngine{
		FSM:      failover.NewManager(failover.FSMConfig{FailCycles: 3, HoldDown: holdDown}),
		Killer:   killer,
		Resolver: resolver,
		DB:       db,
		Logger:   logger,
		Now:      time.Now,
		cfg:      cfg,
	}
}

// UpdateConfig atualiza dinamicamente as configurações de State Hygiene a partir do config.xml.
func (h *HygieneEngine) UpdateConfig(cfg config.StateHygieneConfig) {
	h.mu.Lock()
	h.cfg = cfg
	h.mu.Unlock()
}

func (h *HygieneEngine) getConfig() config.StateHygieneConfig {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.cfg
}

// ObserveGateway alimenta a FSM do gateway e dispara:
//   - Failover Kill cirúrgico quando o túnel transita para DOWN ou DEGRADED;
//   - Failback Drain (`udp_only` ou `all`) nos túneis de backup quando o Tier 1
//     conclui o Hold-Down (RECOVERING -> HEALTHY) e já está ativo.
func (h *HygieneEngine) ObserveGateway(
	ctx context.Context,
	groupID string,
	probe config.GatewayProbe,
	allProbes []config.GatewayProbe,
	isPrimary bool,
	isActive bool,
	rawLoss, ewmaLoss, ewmaLat, lossThreshold, latThreshold float64,
	failCount int,
) {
	if h == nil || h.FSM == nil {
		return
	}
	cfg := h.getConfig()
	if !cfg.Enabled {
		return
	}

	if failCount <= 0 {
		failCount = 3
	}
	holdDown := time.Duration(cfg.FailbackHoldDownSec) * time.Second
	if holdDown <= 0 {
		holdDown = 90 * time.Second
	}

	key := groupID + ":" + probe.GatewayName
	now := h.Now()
	tr := h.FSM.Observe(key, failover.FSMConfig{
		FailCycles: failCount,
		HoldDown:   holdDown,
	}, failover.Sample{
		Loss:          ewmaLoss,
		RawLoss:       rawLoss,
		Latency:       ewmaLat,
		LossThreshold: lossThreshold,
		LatThreshold:  latThreshold,
		Timestamp:     now,
	})

	if !tr.Changed {
		return
	}

	h.Logger.Printf("[FSM] group=%s gw=%s %s -> %s (%s)", groupID, probe.GatewayName, tr.From, tr.To, tr.Reason)

	decision := failover.EvaluateTransition(tr, isPrimary, failover.PolicyConfig{
		KillOnFailover:    cfg.KillOnFailover,
		FailbackDrainMode: cfg.FailbackDrainMode,
	})

	switch decision.Action {
	case failover.ActionFailoverKill:
		h.executeKill(ctx, groupID, probe, allProbes, decision, cfg)

	case failover.ActionFailbackDrain:
		if !isActive {
			h.Logger.Printf("[FSM] group=%s gw=%s Hold-Down concluido, mas Tier 1 ainda nao esta ativo — Failback Drain adiado",
				groupID, probe.GatewayName)
			return
		}
		h.Logger.Printf("[FSM] group=%s gw=%s Hold-Down concluido -> iniciando Failback Drain (%s) nos tuneis de backup",
			groupID, probe.GatewayName, cfg.FailbackDrainMode)
		for _, backup := range allProbes {
			if SameGW(backup.GatewayName, probe.GatewayName) {
				continue
			}
			h.executeKill(ctx, groupID, backup, allProbes, decision, cfg)
		}
	}
}

func (h *HygieneEngine) executeKill(
	ctx context.Context,
	groupID string,
	probe config.GatewayProbe,
	allProbes []config.GatewayProbe,
	decision failover.Decision,
	cfg config.StateHygieneConfig,
) {
	if h.Killer == nil {
		return
	}

	var iface string
	var localIP net.IP
	if h.Resolver != nil {
		src := h.Resolver.ResolveSource(probe.GatewayName, probe.Interface)
		if src.Known {
			iface = src.Iface
			localIP = net.ParseIP(strings.TrimSpace(src.IP))
		}
	}
	if localIP == nil && probe.LocalIP != "" {
		localIP = net.ParseIP(strings.TrimSpace(probe.LocalIP))
	}
	if iface == "" && localIP == nil {
		h.Logger.Printf("[PFKiller] Ignorando kill para %s: interface/IP local nao resolvidos", probe.GatewayName)
		return
	}
	if cfg.OnlyTunnelIfaces && !pfstate.IsTunnelInterface(iface) {
		return
	}

	probeIPs := make([]net.IP, 0, len(allProbes))
	for _, p := range allProbes {
		if ip := net.ParseIP(strings.TrimSpace(p.MonitorIP)); ip != nil {
			probeIPs = append(probeIPs, ip)
		}
	}

	target := pfstate.TunnelTarget{
		GatewayName: probe.GatewayName,
		Interface:   iface,
		LocalIP:     localIP,
		RemoteIP:    net.ParseIP(strings.TrimSpace(probe.MonitorIP)),
	}

	// Sincroniza parâmetros dinâmicos de forma thread-safe antes de executar.
	var cooldown time.Duration
	if cfg.KillCooldownSec > 0 {
		cooldown = time.Duration(cfg.KillCooldownSec) * time.Second
	}
	h.Killer.UpdateRuntimeConfig(cfg.DryRun, cooldown)

	res, err := h.Killer.KillTunnelStates(ctx, target, pfstate.FilterOptions{
		Policy:          decision.Policy,
		ProtectedPorts:  cfg.ProtectedPorts,
		ProbeMonitorIPs: probeIPs,
	}, decision.Reason)
	if err != nil {
		h.Logger.Printf("[PFKiller] ERROR ao encerrar estados de %s (%s): %v", probe.GatewayName, iface, err)
		return
	}

	if !res.SkippedCooldown && res.Matched > 0 && h.DB != nil {
		samplesJSON, _ := json.Marshal(res.Samples)
		_ = h.DB.RecordStateKill(database.StateKillRecord{
			Timestamp:    float64(res.Timestamp.UnixNano()) / 1e9,
			GroupID:      groupID,
			GatewayName:  res.GatewayName,
			Interface:    res.Interface,
			Reason:       res.Reason,
			Policy:       string(res.Policy),
			DryRun:       res.DryRun,
			BulkFallback: res.BulkFallback,
			Matched:      res.Matched,
			Killed:       res.Killed,
			Failed:       res.Failed,
			Protected:    res.Protected,
			SamplesJSON:  string(samplesJSON),
		})
	}
}
