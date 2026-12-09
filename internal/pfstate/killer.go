package pfstate

import (
	"context"
	"fmt"
	"log"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	DefaultCooldown      = 15 * time.Second
	DefaultBulkThreshold = 500
	DefaultCmdTimeout    = 5 * time.Second
	maxKillSamples       = 10
)

// CommandRunner abstrai a execução de comandos `pfctl` para testes unitários.
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

// KillConfig configura o comportamento do PF Killer cirúrgico.
type KillConfig struct {
	PfctlPath     string
	DryRun        bool
	Cooldown      time.Duration
	BulkThreshold int
	CmdTimeout    time.Duration
}

// DefaultKillConfig retorna configuração segura padrão (dry_run=true, cooldown=15s, bulk=500).
func DefaultKillConfig() KillConfig {
	return KillConfig{
		PfctlPath:     "/sbin/pfctl",
		DryRun:        true,
		Cooldown:      DefaultCooldown,
		BulkThreshold: DefaultBulkThreshold,
		CmdTimeout:    DefaultCmdTimeout,
	}
}

// KillResult resume o resultado de uma operação cirúrgica de encerramento de estados.
type KillResult struct {
	Tunnel          TunnelTarget `json:"-"`
	GatewayName     string       `json:"gateway_name"`
	Interface       string       `json:"interface"`
	Policy          Policy       `json:"policy"`
	Reason          string       `json:"reason"`
	DryRun          bool         `json:"dry_run"`
	SkippedCooldown bool         `json:"skipped_cooldown"`
	BulkFallback    bool         `json:"bulk_fallback"`
	Matched         int          `json:"matched"`
	Protected       int          `json:"protected"`
	Killed          int          `json:"killed"`
	Failed          int          `json:"failed"`
	Timestamp       time.Time    `json:"timestamp"`
	Samples         []string     `json:"samples,omitempty"`
}

// Killer executa limpeza cirúrgica de estados do pf (`pfctl -k id -k <id>` ou fallback `-k <ip>`),
// com modo dry-run e cooldown por túnel contra flapping extremo.
// Nunca executa `pfctl -F states`.
type Killer struct {
	Source StateSource
	Runner CommandRunner
	Config KillConfig
	Logger *log.Logger
	Now    func() time.Time

	mu       sync.Mutex
	lastKill map[string]time.Time
	inFlight map[string]bool
}

// NewKiller cria um Killer cirúrgico com defaults seguros.
func NewKiller(src StateSource, cfg KillConfig, logger *log.Logger) *Killer {
	if src == nil {
		src = NewExecSource()
	}
	if cfg.PfctlPath == "" {
		cfg.PfctlPath = "/sbin/pfctl"
	}
	if cfg.Cooldown <= 0 {
		cfg.Cooldown = DefaultCooldown
	}
	if cfg.BulkThreshold <= 0 {
		cfg.BulkThreshold = DefaultBulkThreshold
	}
	if cfg.CmdTimeout <= 0 {
		cfg.CmdTimeout = DefaultCmdTimeout
	}
	if logger == nil {
		logger = log.Default()
	}
	return &Killer{
		Source:   src,
		Runner:   execRunner{},
		Config:   cfg,
		Logger:   logger,
		Now:      time.Now,
		lastKill: make(map[string]time.Time),
		inFlight: make(map[string]bool),
	}
}

func cooldownKey(target TunnelTarget) string {
	if iface := strings.ToLower(strings.TrimSpace(target.Interface)); iface != "" {
		return iface
	}
	return strings.ToLower(strings.TrimSpace(target.GatewayName))
}

// UpdateRuntimeConfig atualiza DryRun e Cooldown de forma thread-safe.
func (k *Killer) UpdateRuntimeConfig(dryRun bool, cooldown time.Duration) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.Config.DryRun = dryRun
	if cooldown > 0 {
		k.Config.Cooldown = cooldown
	}
}

// KillTunnelStates coleta a tabela atual do pf, aplica o Safety Filter e encerra
// cirurgicamente os estados selecionados (ou apenas registra em dry_run).
func (k *Killer) KillTunnelStates(ctx context.Context, target TunnelTarget, opts FilterOptions, reason string) (KillResult, error) {
	now := k.Now()

	k.mu.Lock()
	dryRun := k.Config.DryRun
	cooldown := k.Config.Cooldown
	bulkThreshold := k.Config.BulkThreshold
	pfctlPath := k.Config.PfctlPath
	cmdTimeout := k.Config.CmdTimeout
	k.mu.Unlock()

	res := KillResult{
		Tunnel:      target,
		GatewayName: target.GatewayName,
		Interface:   target.Interface,
		Policy:      opts.Policy,
		Reason:      reason,
		DryRun:      dryRun,
		Timestamp:   now,
	}

	if opts.Policy == PolicyNone || opts.Policy == "" {
		return res, nil
	}

	// Verifica cooldown e reserva slot in-flight atomicamente (evita rajadas paralelas
	// quando múltiplos Gateway Groups compartilham a mesma interface e degradam juntos).
	key := cooldownKey(target)
	if key != "" {
		k.mu.Lock()
		if k.inFlight == nil {
			k.inFlight = make(map[string]bool)
		}
		if k.inFlight[key] {
			k.mu.Unlock()
			res.SkippedCooldown = true
			return res, nil
		}
		if cooldown > 0 {
			if last, exists := k.lastKill[key]; exists && now.Sub(last) < cooldown {
				k.mu.Unlock()
				res.SkippedCooldown = true
				k.Logger.Printf("[PFKiller] Cooldown ativo para %s (%s) — ignorando rajada (%s restante)",
					target.GatewayName, target.Interface, (cooldown - now.Sub(last)).Round(time.Second))
				return res, nil
			}
		}
		k.inFlight[key] = true
		k.mu.Unlock()

		defer func() {
			k.mu.Lock()
			delete(k.inFlight, key)
			k.mu.Unlock()
		}()
	}

	states, err := k.Source.ListStates(ctx)
	if err != nil {
		return res, fmt.Errorf("list pf states: %w", err)
	}

	filtered := SelectStates(states, target, opts)
	res.Matched = len(filtered.Matched)
	res.Protected = len(filtered.Protected)

	if res.Matched == 0 {
		return res, nil
	}

	for i := 0; i < len(filtered.Matched) && i < maxKillSamples; i++ {
		res.Samples = append(res.Samples, formatKillSample(filtered.Matched[i]))
	}

	// Registra cooldown agora que há uma rajada real (ou dry-run com estados elegíveis).
	if key != "" {
		k.mu.Lock()
		k.lastKill[key] = now
		k.mu.Unlock()
	}

	useBulk := opts.Policy == PolicyFailoverKill &&
		target.LocalIP != nil &&
		res.Matched > bulkThreshold
	res.BulkFallback = useBulk

	if dryRun {
		mode := "id"
		if useBulk {
			mode = "bulk_ip"
		}
		k.Logger.Printf("[PFKiller][DRY-RUN] gw=%s iface=%s reason=%s policy=%s mode=%s matched=%d protected=%d",
			target.GatewayName, target.Interface, reason, opts.Policy, mode, res.Matched, res.Protected)
		for _, sample := range res.Samples {
			k.Logger.Printf("[PFKiller][DRY-RUN]   would_kill: %s", sample)
		}
		return res, nil
	}

	bin := pfctlPath
	if bin == "" {
		bin = "/sbin/pfctl"
	}

	if useBulk {
		cctx, cancel := context.WithTimeout(ctx, cmdTimeout)
		out, err := k.Runner.Run(cctx, bin, "-k", target.LocalIP.String())
		cancel()
		if err != nil {
			res.Failed = res.Matched
			k.Logger.Printf("[PFKiller] ERROR bulk kill (%s -k %s): %v (%s)",
				bin, target.LocalIP.String(), err, strings.TrimSpace(string(out)))
			return res, fmt.Errorf("pfctl bulk kill %s: %w", target.LocalIP.String(), err)
		}
		res.Killed = res.Matched
		k.Logger.Printf("[PFKiller] BULK KILL gw=%s iface=%s ip=%s reason=%s killed=%d protected=%d",
			target.GatewayName, target.Interface, target.LocalIP.String(), reason, res.Killed, res.Protected)
		return res, nil
	}

	// Modo preferencial: kill cirúrgico por ID exato (`pfctl -k id -k <state.ID>`).
	for _, st := range filtered.Matched {
		if st.ID == "" {
			res.Failed++
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, cmdTimeout)
		out, err := k.Runner.Run(cctx, bin, "-k", "id", "-k", st.ID)
		cancel()
		if err != nil {
			res.Failed++
			k.Logger.Printf("[PFKiller] WARNING kill id=%s falhou: %v (%s)", st.ID, err, strings.TrimSpace(string(out)))
			continue
		}
		res.Killed++
	}

	k.Logger.Printf("[PFKiller] KILL gw=%s iface=%s reason=%s policy=%s killed=%d failed=%d protected=%d",
		target.GatewayName, target.Interface, reason, opts.Policy, res.Killed, res.Failed, res.Protected)
	for _, sample := range res.Samples {
		k.Logger.Printf("[PFKiller]   killed: %s", sample)
	}
	return res, nil
}

func formatKillSample(st PFState) string {
	src := formatEndpoint(st.SrcIP, st.SrcPort)
	if st.OrigSrcIP != nil {
		src = formatEndpoint(st.OrigSrcIP, st.OrigSrcPort)
	}
	dst := formatEndpoint(st.DstIP, st.DstPort)
	return fmt.Sprintf("%s -> %s [%s] via %s (id=%s)", src, dst, st.Protocol, st.Interface, st.ID)
}
