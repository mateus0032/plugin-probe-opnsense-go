// Package failover implementa a Máquina de Estados (FSM) com Hold-Down e
// histerese anti-flapping para links/túneis monitorados, além das políticas
// de Failover Kill e Failback Drain.
package failover

import (
	"fmt"
	"sync"
	"time"
)

// LinkState representa o estado de saúde de um link/túnel na FSM.
type LinkState string

const (
	StateHealthy    LinkState = "HEALTHY"
	StateDegraded   LinkState = "DEGRADED"
	StateDown       LinkState = "DOWN"
	StateRecovering LinkState = "RECOVERING"
)

// Sample contém as métricas de um ciclo de sondagem para avaliação da FSM.
type Sample struct {
	Loss          float64   // perda suavizada (EWMA, %)
	RawLoss       float64   // perda bruta do ciclo atual (%, 100 = queda total)
	Latency       float64   // latência suavizada (ms)
	LossThreshold float64   // limiar de perda SLA (%)
	LatThreshold  float64   // limiar de latência SLA (ms); <= 0 desativa checagem de latência
	Timestamp     time.Time // instante da amostra (zero = time.Now())
}

// FSMConfig configura histerese e Hold-Down da FSM.
type FSMConfig struct {
	FailCycles int           // N ciclos consecutivos de violação/queda para sair de HEALTHY (default 3)
	HoldDown   time.Duration // tempo estável em RECOVERING antes de retornar a HEALTHY (default 90s)
}

// DefaultFSMConfig retorna defaults seguros contra flapping (ex.: Starlink).
func DefaultFSMConfig() FSMConfig {
	return FSMConfig{
		FailCycles: 3,
		HoldDown:   90 * time.Second,
	}
}

// Transition descreve uma mudança de estado produzida por LinkFSM.Observe.
type Transition struct {
	Changed   bool
	From      LinkState
	To        LinkState
	Reason    string
	Timestamp time.Time
}

// LinkFSM mantém o estado e contadores de histerese de um único link/túnel.
type LinkFSM struct {
	cfg             FSMConfig
	state           LinkState
	failStreak      int
	downStreak      int
	recoveringSince time.Time
	lastTransition  time.Time
}

// NewLinkFSM cria uma FSM iniciando em HEALTHY.
func NewLinkFSM(cfg FSMConfig) *LinkFSM {
	if cfg.FailCycles <= 0 {
		cfg.FailCycles = 3
	}
	if cfg.HoldDown <= 0 {
		cfg.HoldDown = 90 * time.Second
	}
	return &LinkFSM{
		cfg:   cfg,
		state: StateHealthy,
	}
}

// State retorna o estado atual da FSM.
func (f *LinkFSM) State() LinkState {
	return f.state
}

// RecoveringSince retorna o instante de entrada em RECOVERING (zero se não estiver recuperando).
func (f *LinkFSM) RecoveringSince() time.Time {
	return f.recoveringSince
}

// UpdateConfig atualiza dinamicamente FailCycles e HoldDown sem perder o estado atual.
func (f *LinkFSM) UpdateConfig(cfg FSMConfig) {
	if cfg.FailCycles > 0 {
		f.cfg.FailCycles = cfg.FailCycles
	}
	if cfg.HoldDown > 0 {
		f.cfg.HoldDown = cfg.HoldDown
	}
}

// Observe processa uma nova amostra de SLA e retorna a transição ocorrida (se houver).
func (f *LinkFSM) Observe(s Sample) Transition {
	now := s.Timestamp
	if now.IsZero() {
		now = time.Now()
	}

	isDown := s.RawLoss >= 100.0 || s.Loss >= 100.0
	lossViolated := s.LossThreshold > 0 && s.Loss >= s.LossThreshold
	latViolated := s.LatThreshold > 0 && s.Latency > s.LatThreshold
	slaViolated := isDown || lossViolated || latViolated

	from := f.state

	switch f.state {
	case StateHealthy:
		if !slaViolated {
			f.failStreak = 0
			f.downStreak = 0
			return Transition{From: from, To: f.state, Timestamp: now}
		}
		f.failStreak++
		if isDown {
			f.downStreak++
		} else {
			f.downStreak = 0
		}

		if f.downStreak >= f.cfg.FailCycles {
			return f.transitionTo(StateDown, fmt.Sprintf("100%% loss for %d cycles", f.downStreak), now)
		}
		if f.failStreak >= f.cfg.FailCycles {
			if isDown {
				return f.transitionTo(StateDown, fmt.Sprintf("link down after %d failed cycles", f.failStreak), now)
			}
			return f.transitionTo(StateDegraded, fmt.Sprintf("SLA violated for %d cycles (loss=%.1f%% lat=%.1fms)", f.failStreak, s.Loss, s.Latency), now)
		}
		return Transition{From: from, To: f.state, Timestamp: now}

	case StateDegraded:
		if isDown {
			return f.transitionTo(StateDown, "total packet loss (100%)", now)
		}
		if !slaViolated {
			f.recoveringSince = now
			return f.transitionTo(StateRecovering, "SLA normalized, entering hold-down", now)
		}
		return Transition{From: from, To: f.state, Timestamp: now}

	case StateDown:
		if !slaViolated {
			f.recoveringSince = now
			return f.transitionTo(StateRecovering, "link responding within SLA, entering hold-down", now)
		}
		return Transition{From: from, To: f.state, Timestamp: now}

	case StateRecovering:
		if isDown {
			f.recoveringSince = time.Time{}
			return f.transitionTo(StateDown, "link dropped during hold-down", now)
		}
		if slaViolated {
			f.recoveringSince = time.Time{}
			return f.transitionTo(StateDegraded, fmt.Sprintf("SLA violated during hold-down (loss=%.1f%% lat=%.1fms)", s.Loss, s.Latency), now)
		}
		if !f.recoveringSince.IsZero() && now.Sub(f.recoveringSince) >= f.cfg.HoldDown {
			f.recoveringSince = time.Time{}
			return f.transitionTo(StateHealthy, fmt.Sprintf("hold-down completed (%s)", f.cfg.HoldDown), now)
		}
		return Transition{From: from, To: f.state, Timestamp: now}
	}

	return Transition{From: from, To: f.state, Timestamp: now}
}

func (f *LinkFSM) transitionTo(next LinkState, reason string, now time.Time) Transition {
	from := f.state
	f.state = next
	f.failStreak = 0
	f.downStreak = 0
	f.lastTransition = now
	return Transition{
		Changed:   true,
		From:      from,
		To:        next,
		Reason:    reason,
		Timestamp: now,
	}
}

// Manager gerencia instâncias de LinkFSM por chave ("<domain>:<gateway>") de forma thread-safe.
type Manager struct {
	mu      sync.Mutex
	defaultCfg FSMConfig
	fsms    map[string]*LinkFSM
}

// NewManager cria um gerenciador de FSMs por link.
func NewManager(cfg FSMConfig) *Manager {
	if cfg.FailCycles <= 0 {
		cfg.FailCycles = 3
	}
	if cfg.HoldDown <= 0 {
		cfg.HoldDown = 90 * time.Second
	}
	return &Manager{
		defaultCfg: cfg,
		fsms:       make(map[string]*LinkFSM),
	}
}

// Observe alimenta a FSM do gateway especificado (criando-a se necessário) e retorna a transição.
func (m *Manager) Observe(key string, cfg FSMConfig, s Sample) Transition {
	m.mu.Lock()
	defer m.mu.Unlock()

	if cfg.FailCycles <= 0 {
		cfg.FailCycles = m.defaultCfg.FailCycles
	}
	if cfg.HoldDown <= 0 {
		cfg.HoldDown = m.defaultCfg.HoldDown
	}

	fsm, ok := m.fsms[key]
	if !ok {
		fsm = NewLinkFSM(cfg)
		m.fsms[key] = fsm
	} else {
		fsm.UpdateConfig(cfg)
	}
	return fsm.Observe(s)
}

// State retorna o estado atual da FSM para a chave informada (HEALTHY se desconhecida).
func (m *Manager) State(key string) LinkState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if fsm, ok := m.fsms[key]; ok {
		return fsm.State()
	}
	return StateHealthy
}
