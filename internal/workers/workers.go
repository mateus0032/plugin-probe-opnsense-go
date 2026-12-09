// Package workers orquestra os dois domínios do OPNsense (Default Link e Gateway Groups)
// em goroutines independentes, com escrita em lote no SQLite, histerese assimétrica
// (fail_count para failover, recover_count para failback) e wakeup imediato via PF_ROUTE.
package workers

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/mateus0032/probelink-opnsense-go/internal/config"
	"github.com/mateus0032/probelink-opnsense-go/internal/database"
	"github.com/mateus0032/probelink-opnsense-go/internal/logic"
	"github.com/mateus0032/probelink-opnsense-go/internal/ping"
	"github.com/mateus0032/probelink-opnsense-go/internal/xmlconfig"
)

// PingChecker abstrai ping.Engine para testes unitários.
type PingChecker interface {
	CheckGateway(ctx context.Context, probe config.GatewayProbe, sharedTargets []config.TargetConfig, packetCount int) ping.CheckResult
}

// ConfigUpdater abstrai updater.XMLUpdater para testes unitários.
type ConfigUpdater interface {
	GetCurrentGatewayFromXML() string
	GetCurrentGroupGatewayFromXML(groupName string) string
	UpdateDefaultGatewayPriorities(bestGWID string, ranked []logic.GatewayResult) bool
	UpdateGatewayGroupTiers(bestGWID, groupName string, ranked []logic.GatewayResult) bool
}

// HistoryStore mantém EWMA em memória de forma thread-safe e opcionalmente
// referencia o HygieneEngine (FSM + PF Killer cirúrgico).
type HistoryStore struct {
	mu      sync.Mutex
	EWMA    map[string][2]float64
	Hygiene *HygieneEngine
}

func NewHistoryStore() *HistoryStore {
	return &HistoryStore{EWMA: make(map[string][2]float64)}
}

func SameGW(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

func orderWithWinner(best logic.GatewayResult, results []logic.GatewayResult) []logic.GatewayResult {
	ordered := make([]logic.GatewayResult, 0, len(results))
	ordered = append(ordered, best)
	for _, r := range results {
		if r.Probe.GatewayName != best.Probe.GatewayName {
			ordered = append(ordered, r)
		}
	}
	return ordered
}

// ProcessDefault executa um ciclo do domínio Default Link (def_*).
func ProcessDefault(
	ctx context.Context,
	entry config.DefaultEntry,
	db *database.Manager,
	pinger PingChecker,
	upd ConfigUpdater,
	history *HistoryStore,
	smoothingAlpha float64,
	packetCount int,
	forceRun bool,
	logger *log.Logger,
) {
	if logger == nil {
		logger = log.Default()
	}
	if entry.Config == nil || !entry.Config.Enabled || len(entry.Gateways) == 0 {
		return
	}
	cfg := entry.Config
	probes := entry.Gateways

	now := float64(time.Now().UnixNano()) / 1e9
	state := db.GetDefaultState()
	interval := cfg.CheckInterval
	if interval <= 0 {
		interval = 10
	}
	if !forceRun && (now-state.LastRun) < interval {
		return
	}

	currentGW := state.CurrentGateway
	xmlActiveGW := upd.GetCurrentGatewayFromXML()
	if currentGW == "" && xmlActiveGW != "" {
		currentGW = xmlActiveGW
		state.CurrentGateway = currentGW
		_ = db.UpdateDefState(state)
	}

	rawResults := make([]ping.CheckResult, len(probes))
	var wg sync.WaitGroup
	for i, p := range probes {
		wg.Add(1)
		go func(idx int, probe config.GatewayProbe) {
			defer wg.Done()
			rawResults[idx] = pinger.CheckGateway(ctx, probe, cfg.Targets, packetCount)
		}(i, p)
	}
	wg.Wait()

	results := make([]logic.GatewayResult, 0, len(probes))
	batch := make([]database.StatusRecord, 0, len(probes))

	for i, probe := range probes {
		raw := rawResults[i]
		gwName := probe.GatewayName
		histKey := "def_" + gwName

		history.mu.Lock()
		var prevLoss, prevLat *float64
		if prev, ok := history.EWMA[histKey]; ok {
			pl, pa := prev[0], prev[1]
			prevLoss, prevLat = &pl, &pa
		}
		finalLoss := logic.CalculateEWMA(raw.Loss, prevLoss, smoothingAlpha)
		finalLat := logic.CalculateEWMA(raw.Latency, prevLat, smoothingAlpha)
		if finalLoss < 0.01 {
			finalLoss = 0.0
		}
		if finalLat < 0.01 {
			finalLat = 0.0
		}
		history.EWMA[histKey] = [2]float64{finalLoss, finalLat}
		history.mu.Unlock()

		status := logic.CalculateStatus(finalLoss, cfg.LossThreshold)
		if raw.Loss >= 100.0 {
			status = "offline"
		}
		detailsJSON, _ := json.Marshal(raw.Details)
		batch = append(batch, database.StatusRecord{
			GatewayName: gwName,
			Interface:   probe.Interface,
			Loss:        finalLoss,
			Latency:     finalLat,
			Status:      status,
			Details:     string(detailsJSON),
		})
		results = append(results, logic.GatewayResult{Probe: probe, Loss: finalLoss, Latency: finalLat})
	}

	_ = db.UpdateDefStatusBatch(batch)

	if len(results) == 0 {
		return
	}

	best := logic.PickBest(results, cfg.Strategy, cfg.LossThreshold, cfg.LatThreshold)
	if best == nil {
		return
	}
	bestGW := best.Probe.GatewayName
	primaryGW := probes[0].GatewayName

	if !SameGW(bestGW, currentGW) {
		if !SameGW(state.PendingGateway, bestGW) {
			state.PendingGateway = bestGW
			state.PendingCount = 1
		} else {
			state.PendingCount++
		}

		required := cfg.FailCount
		isFailback := currentGW != "" && SameGW(bestGW, primaryGW) && !SameGW(currentGW, primaryGW)
		if isFailback && cfg.RecoverCount > 0 {
			required = cfg.RecoverCount
		}
		if required <= 0 {
			required = 1
		}

		logger.Printf("[DEBUG] Default GW pending switch to %s (%d/%d, failback=%v)", bestGW, state.PendingCount, required, isFailback)
		if state.PendingCount >= required {
			ordered := orderWithWinner(*best, results)
			if upd.UpdateDefaultGatewayPriorities(bestGW, ordered) {
				logger.Printf("[DEBUG] -> SWITCH DEFAULT to %s", bestGW)
				state.CurrentGateway = bestGW
				state.PendingGateway = ""
				state.PendingCount = 0
			} else {
				logger.Printf("[DEBUG] -> FALHA ao aplicar troca Default para %s no XML, tentando novamente no proximo ciclo", bestGW)
			}
		}
	} else {
		if state.PendingCount > 0 {
			logger.Println("[DEBUG] Default GW stabilized. Resetting pending counts.")
		}
		state.PendingGateway = ""
		state.PendingCount = 0

		if xmlActiveGW != "" && !SameGW(xmlActiveGW, primaryGW) && SameGW(bestGW, primaryGW) {
			ordered := orderWithWinner(*best, results)
			if upd.UpdateDefaultGatewayPriorities(primaryGW, ordered) {
				logger.Printf("[DEBUG] -> SWITCH BACK DEFAULT to primary %s", primaryGW)
				state.CurrentGateway = primaryGW
			}
		}
	}

	state.LastRun = now
	_ = db.UpdateDefState(state)

	if history != nil && history.Hygiene != nil {
		for i, res := range results {
			isActive := state.CurrentGateway == "" || SameGW(res.Probe.GatewayName, state.CurrentGateway)
			history.Hygiene.ObserveGateway(
				ctx, "__default__", res.Probe, probes, i == 0, isActive,
				rawResults[i].Loss, res.Loss, res.Latency, cfg.LossThreshold, cfg.LatThreshold, cfg.FailCount,
			)
		}
	}
}

// ProcessGroup executa um ciclo de um Gateway Group (grp_*).
func ProcessGroup(
	ctx context.Context,
	entry config.GroupEntry,
	db *database.Manager,
	pinger PingChecker,
	upd ConfigUpdater,
	history *HistoryStore,
	smoothingAlpha float64,
	packetCount int,
	forceRun bool,
	logger *log.Logger,
) {
	if logger == nil {
		logger = log.Default()
	}
	grp := entry.Config
	probes := entry.Gateways
	if len(probes) == 0 {
		return
	}
	groupID := grp.GatewayGroup

	now := float64(time.Now().UnixNano()) / 1e9
	state := db.GetGroupState(groupID)
	interval := grp.CheckInterval
	if interval <= 0 {
		interval = 10
	}
	if !forceRun && (now-state.LastRun) < interval {
		return
	}

	currentGW := state.CurrentGateway
	xmlActiveGW := upd.GetCurrentGroupGatewayFromXML(groupID)
	if currentGW == "" && xmlActiveGW != "" {
		currentGW = xmlActiveGW
		state.CurrentGateway = currentGW
		_ = db.UpdateGrpState(state)
	}

	rawResults := make([]ping.CheckResult, len(probes))
	var wg sync.WaitGroup
	for i, p := range probes {
		wg.Add(1)
		go func(idx int, probe config.GatewayProbe) {
			defer wg.Done()
			rawResults[idx] = pinger.CheckGateway(ctx, probe, grp.Targets, packetCount)
		}(i, p)
	}
	wg.Wait()

	results := make([]logic.GatewayResult, 0, len(probes))
	batch := make([]database.StatusRecord, 0, len(probes))

	for i, probe := range probes {
		raw := rawResults[i]
		gwName := probe.GatewayName
		histKey := "grp_" + groupID + "_" + gwName

		history.mu.Lock()
		var prevLoss, prevLat *float64
		if prev, ok := history.EWMA[histKey]; ok {
			pl, pa := prev[0], prev[1]
			prevLoss, prevLat = &pl, &pa
		}
		finalLoss := logic.CalculateEWMA(raw.Loss, prevLoss, smoothingAlpha)
		finalLat := logic.CalculateEWMA(raw.Latency, prevLat, smoothingAlpha)
		if finalLoss < 0.01 {
			finalLoss = 0.0
		}
		if finalLat < 0.01 {
			finalLat = 0.0
		}
		history.EWMA[histKey] = [2]float64{finalLoss, finalLat}
		history.mu.Unlock()

		status := logic.CalculateStatus(finalLoss, grp.LossThreshold)
		if raw.Loss >= 100.0 {
			status = "offline"
		}
		detailsJSON, _ := json.Marshal(raw.Details)
		batch = append(batch, database.StatusRecord{
			GroupID:     groupID,
			GatewayName: gwName,
			Interface:   probe.Interface,
			Loss:        finalLoss,
			Latency:     finalLat,
			Status:      status,
			Details:     string(detailsJSON),
		})
		results = append(results, logic.GatewayResult{Probe: probe, Loss: finalLoss, Latency: finalLat})
	}

	_ = db.UpdateGrpStatusBatch(batch)

	if len(probes) > 1 && len(results) > 0 {
		best := logic.PickBest(results, grp.Strategy, grp.LossThreshold, grp.LatThreshold)
		if best != nil {
			bestGW := best.Probe.GatewayName
			primaryGW := probes[0].GatewayName

			if !SameGW(bestGW, currentGW) {
				if !SameGW(state.PendingGateway, bestGW) {
					state.PendingGateway = bestGW
					state.PendingCount = 1
				} else {
					state.PendingCount++
				}

				required := grp.FailCount
				isFailback := currentGW != "" && SameGW(bestGW, primaryGW) && !SameGW(currentGW, primaryGW)
				if isFailback && grp.RecoverCount > 0 {
					required = grp.RecoverCount
				}
				if required <= 0 {
					required = 1
				}

				logger.Printf("[DEBUG] Group %s pending switch to %s (%d/%d, failback=%v)", groupID, bestGW, state.PendingCount, required, isFailback)
				if state.PendingCount >= required {
					ordered := orderWithWinner(*best, results)
					if upd.UpdateGatewayGroupTiers(bestGW, groupID, ordered) {
						logger.Printf("[DEBUG] -> SWITCH GROUP %s to %s", groupID, bestGW)
						state.CurrentGateway = bestGW
						state.PendingGateway = ""
						state.PendingCount = 0
					} else {
						logger.Printf("[DEBUG] -> FALHA ao aplicar troca do grupo %s para %s no XML", groupID, bestGW)
					}
				}
			} else {
				if state.PendingCount > 0 {
					logger.Printf("[DEBUG] Group %s stabilized. Resetting pending counts.", groupID)
				}
				state.PendingGateway = ""
				state.PendingCount = 0

				if xmlActiveGW != "" && !SameGW(xmlActiveGW, bestGW) {
					ordered := orderWithWinner(*best, results)
					if upd.UpdateGatewayGroupTiers(bestGW, groupID, ordered) {
						logger.Printf("[DEBUG] -> SYNC GROUP %s XML to %s (was %s)", groupID, bestGW, xmlActiveGW)
						state.CurrentGateway = bestGW
					}
				}
			}

			state.LastRun = now
			_ = db.UpdateGrpState(state)
		}
	}

	if history != nil && history.Hygiene != nil {
		for i, res := range results {
			isActive := state.CurrentGateway == "" || SameGW(res.Probe.GatewayName, state.CurrentGateway)
			history.Hygiene.ObserveGateway(
				ctx, groupID, res.Probe, probes, i == 0, isActive,
				rawResults[i].Loss, res.Loss, res.Latency, grp.LossThreshold, grp.LatThreshold, grp.FailCount,
			)
		}
	}
}

type loopHandle struct {
	cancel context.CancelFunc
	wakeup chan struct{}
	mu     sync.RWMutex
	def    *config.DefaultEntry
	grp    *config.GroupEntry
}

// Scheduler executa uma goroutine independente para o Default Link e uma para cada
// Gateway Group habilitado, reagindo a eventos PF_ROUTE e recarregando config.xml por mtime.
type Scheduler struct {
	Loader         *xmlconfig.CachedLoader
	DB             *database.Manager
	Pinger         PingChecker
	Updater        ConfigUpdater
	History        *HistoryStore
	SmoothingAlpha float64
	PacketCount    int
	Logger         *log.Logger

	mu      sync.Mutex
	runners map[string]*loopHandle
}

func NewScheduler(
	configXMLPath string,
	db *database.Manager,
	pinger PingChecker,
	upd ConfigUpdater,
	history *HistoryStore,
	smoothingAlpha float64,
	packetCount int,
	logger *log.Logger,
) *Scheduler {
	if logger == nil {
		logger = log.Default()
	}
	return &Scheduler{
		Loader:         xmlconfig.NewCachedLoader(configXMLPath),
		DB:             db,
		Pinger:         pinger,
		Updater:        upd,
		History:        history,
		SmoothingAlpha: smoothingAlpha,
		PacketCount:    packetCount,
		Logger:         logger,
		runners:        make(map[string]*loopHandle),
	}
}

func (s *Scheduler) WakeAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.runners {
		select {
		case h.wakeup <- struct{}{}:
		default:
		}
	}
}

func (s *Scheduler) syncWorkers(parentCtx context.Context) {
	snap := s.Loader.Load()
	if s.History != nil && s.History.Hygiene != nil {
		s.History.Hygiene.UpdateConfig(snap.StateHygiene)
	}
	seen := make(map[string]bool)

	s.mu.Lock()
	defer s.mu.Unlock()

	// Default Link worker
	if snap.Default.Config != nil && snap.Default.Config.Enabled {
		const defKey = "__default__"
		seen[defKey] = true
		defCopy := snap.Default
		if h, ok := s.runners[defKey]; ok {
			h.mu.Lock()
			h.def = &defCopy
			h.mu.Unlock()
		} else {
			wCtx, cancel := context.WithCancel(parentCtx)
			h := &loopHandle{cancel: cancel, wakeup: make(chan struct{}, 1), def: &defCopy}
			s.runners[defKey] = h
			go s.runDefaultLoop(wCtx, h)
		}
	}

	// Group workers
	for _, entry := range snap.Groups {
		key := "grp:" + entry.Config.GatewayGroup
		seen[key] = true
		grpCopy := entry
		if h, ok := s.runners[key]; ok {
			h.mu.Lock()
			h.grp = &grpCopy
			h.mu.Unlock()
		} else {
			wCtx, cancel := context.WithCancel(parentCtx)
			h := &loopHandle{cancel: cancel, wakeup: make(chan struct{}, 1), grp: &grpCopy}
			s.runners[key] = h
			go s.runGroupLoop(wCtx, h)
		}
	}

	for key, h := range s.runners {
		if !seen[key] {
			h.cancel()
			delete(s.runners, key)
		}
	}
}

func (s *Scheduler) runDefaultLoop(ctx context.Context, h *loopHandle) {
	get := func() config.DefaultEntry {
		h.mu.RLock()
		defer h.mu.RUnlock()
		return *h.def
	}
	ProcessDefault(ctx, get(), s.DB, s.Pinger, s.Updater, s.History, s.SmoothingAlpha, s.PacketCount, true, s.Logger)
	for {
		e := get()
		interval := e.Config.CheckInterval
		if interval < 1.0 {
			interval = 1.0
		}
		t := time.NewTimer(time.Duration(interval * float64(time.Second)))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-h.wakeup:
			t.Stop()
			ProcessDefault(ctx, get(), s.DB, s.Pinger, s.Updater, s.History, s.SmoothingAlpha, s.PacketCount, true, s.Logger)
		case <-t.C:
			ProcessDefault(ctx, get(), s.DB, s.Pinger, s.Updater, s.History, s.SmoothingAlpha, s.PacketCount, false, s.Logger)
		}
	}
}

func (s *Scheduler) runGroupLoop(ctx context.Context, h *loopHandle) {
	get := func() config.GroupEntry {
		h.mu.RLock()
		defer h.mu.RUnlock()
		return *h.grp
	}
	ProcessGroup(ctx, get(), s.DB, s.Pinger, s.Updater, s.History, s.SmoothingAlpha, s.PacketCount, true, s.Logger)
	for {
		e := get()
		interval := e.Config.CheckInterval
		if interval < 1.0 {
			interval = 1.0
		}
		t := time.NewTimer(time.Duration(interval * float64(time.Second)))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-h.wakeup:
			t.Stop()
			ProcessGroup(ctx, get(), s.DB, s.Pinger, s.Updater, s.History, s.SmoothingAlpha, s.PacketCount, true, s.Logger)
		case <-t.C:
			ProcessGroup(ctx, get(), s.DB, s.Pinger, s.Updater, s.History, s.SmoothingAlpha, s.PacketCount, false, s.Logger)
		}
	}
}

func (s *Scheduler) Run(ctx context.Context) {
	s.syncWorkers(ctx)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			s.mu.Lock()
			for _, h := range s.runners {
				h.cancel()
			}
			s.runners = make(map[string]*loopHandle)
			s.mu.Unlock()
			return
		case <-ticker.C:
			s.syncWorkers(ctx)
		}
	}
}
