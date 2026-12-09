package failover

import (
	"strings"

	"github.com/mateus0032/probelink-opnsense-go/internal/pfstate"
)

// ActionType define qual ação de limpeza de estados deve ser disparada por uma transição da FSM.
type ActionType string

const (
	ActionNone          ActionType = "none"
	ActionFailoverKill  ActionType = "failover_kill"
	ActionFailbackDrain ActionType = "failback_drain"
)

// PolicyConfig controla quais ações automáticas estão habilitadas para transições da FSM.
type PolicyConfig struct {
	KillOnFailover    bool
	FailbackDrainMode string // "none" | "udp_only" | "all"
}

// Decision representa a ação recomendada pela política para uma transição da FSM.
type Decision struct {
	Action     ActionType
	Policy     pfstate.Policy
	TargetRole string // "self" (túnel degradado/caído) ou "backup" (túneis de backup)
	Reason     string
}

// EvaluateTransition traduz uma transição da FSM em uma ação cirúrgica de State Hygiene.
func EvaluateTransition(tr Transition, isPrimary bool, cfg PolicyConfig) Decision {
	if !tr.Changed {
		return Decision{Action: ActionNone, Policy: pfstate.PolicyNone}
	}

	// 1. Failover Kill: túnel degradou ou caiu (HEALTHY/RECOVERING -> DOWN/DEGRADED, ou DEGRADED -> DOWN)
	if (tr.To == StateDown || tr.To == StateDegraded) &&
		(tr.From == StateHealthy || tr.From == StateRecovering || (tr.From == StateDegraded && tr.To == StateDown)) {
		if !cfg.KillOnFailover {
			return Decision{Action: ActionNone, Policy: pfstate.PolicyNone}
		}
		reason := "failover_" + strings.ToLower(string(tr.To))
		return Decision{
			Action:     ActionFailoverKill,
			Policy:     pfstate.PolicyFailoverKill,
			TargetRole: "self",
			Reason:     reason,
		}
	}

	// 2. Failback Drain: Tier 1 concluiu Hold-Down e voltou a HEALTHY
	if tr.From == StateRecovering && tr.To == StateHealthy && isPrimary {
		mode := strings.ToLower(strings.TrimSpace(cfg.FailbackDrainMode))
		switch mode {
		case string(pfstate.PolicyFailbackUDP):
			return Decision{
				Action:     ActionFailbackDrain,
				Policy:     pfstate.PolicyFailbackUDP,
				TargetRole: "backup",
				Reason:     "failback_drain_udp",
			}
		case string(pfstate.PolicyFailbackAll):
			return Decision{
				Action:     ActionFailbackDrain,
				Policy:     pfstate.PolicyFailbackAll,
				TargetRole: "backup",
				Reason:     "failback_drain_all",
			}
		}
	}

	return Decision{Action: ActionNone, Policy: pfstate.PolicyNone}
}
