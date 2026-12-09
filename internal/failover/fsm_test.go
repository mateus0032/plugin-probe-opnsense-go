package failover

import (
	"testing"
	"time"

	"github.com/mateus0032/probelink-opnsense-go/internal/pfstate"
)

func TestLinkFSM_HysteresisAntiFlappingAndHoldDown(t *testing.T) {
	now := time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC)
	fsm := NewLinkFSM(FSMConfig{
		FailCycles: 3,
		HoldDown:   90 * time.Second,
	})

	// 1. Micro-oscilação Starlink (2 ciclos de perda seguidos de normalização): NÃO deve sair de HEALTHY.
	for i := 0; i < 2; i++ {
		tr := fsm.Observe(Sample{Loss: 20, RawLoss: 20, Latency: 30, LossThreshold: 5, LatThreshold: 80, Timestamp: now})
		if tr.Changed {
			t.Fatalf("micro-oscillation cycle %d should not transition, got %+v", i+1, tr)
		}
		now = now.Add(3 * time.Second)
	}
	tr := fsm.Observe(Sample{Loss: 0, RawLoss: 0, Latency: 20, LossThreshold: 5, LatThreshold: 80, Timestamp: now})
	if tr.Changed || fsm.State() != StateHealthy {
		t.Fatalf("expected HEALTHY after micro-oscillation, got state=%s tr=%+v", fsm.State(), tr)
	}

	// 2. 3 ciclos seguidos de perda 20%: HEALTHY -> DEGRADED.
	for i := 0; i < 2; i++ {
		now = now.Add(3 * time.Second)
		if tr := fsm.Observe(Sample{Loss: 20, RawLoss: 20, Latency: 30, LossThreshold: 5, LatThreshold: 80, Timestamp: now}); tr.Changed {
			t.Fatalf("expected no transition on fail cycle %d", i+1)
		}
	}
	now = now.Add(3 * time.Second)
	tr = fsm.Observe(Sample{Loss: 20, RawLoss: 20, Latency: 30, LossThreshold: 5, LatThreshold: 80, Timestamp: now})
	if !tr.Changed || tr.From != StateHealthy || tr.To != StateDegraded {
		t.Fatalf("expected HEALTHY -> DEGRADED, got %+v", tr)
	}

	// 3. Queda total (100%) a partir de DEGRADED: DEGRADED -> DOWN imediato.
	now = now.Add(3 * time.Second)
	tr = fsm.Observe(Sample{Loss: 60, RawLoss: 100, Latency: 0, LossThreshold: 5, LatThreshold: 80, Timestamp: now})
	if !tr.Changed || tr.From != StateDegraded || tr.To != StateDown {
		t.Fatalf("expected DEGRADED -> DOWN, got %+v", tr)
	}

	// 4. Link normaliza: DOWN -> RECOVERING.
	now = now.Add(3 * time.Second)
	tr = fsm.Observe(Sample{Loss: 0, RawLoss: 0, Latency: 15, LossThreshold: 5, LatThreshold: 80, Timestamp: now})
	if !tr.Changed || tr.From != StateDown || tr.To != StateRecovering {
		t.Fatalf("expected DOWN -> RECOVERING, got %+v", tr)
	}

	// 5. Falha durante Hold-Down (aos 30s): RECOVERING -> DEGRADED e zera Hold-Down.
	now = now.Add(30 * time.Second)
	tr = fsm.Observe(Sample{Loss: 10, RawLoss: 10, Latency: 20, LossThreshold: 5, LatThreshold: 80, Timestamp: now})
	if !tr.Changed || tr.From != StateRecovering || tr.To != StateDegraded {
		t.Fatalf("expected RECOVERING -> DEGRADED on flap, got %+v", tr)
	}

	// 6. Normaliza novamente (DEGRADED -> RECOVERING) e permanece estável por 90s -> HEALTHY.
	now = now.Add(3 * time.Second)
	tr = fsm.Observe(Sample{Loss: 0, RawLoss: 0, Latency: 15, LossThreshold: 5, LatThreshold: 80, Timestamp: now})
	if !tr.Changed || tr.To != StateRecovering {
		t.Fatalf("expected DEGRADED -> RECOVERING, got %+v", tr)
	}

	// Aos 89s ainda está em RECOVERING.
	now = now.Add(89 * time.Second)
	tr = fsm.Observe(Sample{Loss: 0, RawLoss: 0, Latency: 15, LossThreshold: 5, LatThreshold: 80, Timestamp: now})
	if tr.Changed || fsm.State() != StateRecovering {
		t.Fatalf("expected still RECOVERING at 89s, got state=%s tr=%+v", fsm.State(), tr)
	}

	// Aos 90s conclui Hold-Down: RECOVERING -> HEALTHY.
	now = now.Add(1 * time.Second)
	tr = fsm.Observe(Sample{Loss: 0, RawLoss: 0, Latency: 15, LossThreshold: 5, LatThreshold: 80, Timestamp: now})
	if !tr.Changed || tr.From != StateRecovering || tr.To != StateHealthy {
		t.Fatalf("expected RECOVERING -> HEALTHY at 90s, got %+v", tr)
	}
}

func TestLinkFSM_DirectHealthyToDown(t *testing.T) {
	now := time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC)
	fsm := NewLinkFSM(FSMConfig{FailCycles: 2, HoldDown: 60 * time.Second})

	tr1 := fsm.Observe(Sample{Loss: 40, RawLoss: 100, LossThreshold: 5, Timestamp: now})
	if tr1.Changed {
		t.Fatalf("expected no change on 1st 100%% loss cycle")
	}
	tr2 := fsm.Observe(Sample{Loss: 70, RawLoss: 100, LossThreshold: 5, Timestamp: now.Add(3 * time.Second)})
	if !tr2.Changed || tr2.From != StateHealthy || tr2.To != StateDown {
		t.Fatalf("expected HEALTHY -> DOWN on 2nd 100%% loss cycle, got %+v", tr2)
	}
}

func TestEvaluateTransition_Policies(t *testing.T) {
	cfg := PolicyConfig{
		KillOnFailover:    true,
		FailbackDrainMode: "udp_only",
	}

	// Failover Kill em HEALTHY -> DOWN
	d1 := EvaluateTransition(Transition{Changed: true, From: StateHealthy, To: StateDown}, true, cfg)
	if d1.Action != ActionFailoverKill || d1.Policy != pfstate.PolicyFailoverKill || d1.TargetRole != "self" {
		t.Fatalf("unexpected failover decision: %+v", d1)
	}

	// Failover Kill em HEALTHY -> DEGRADED
	d2 := EvaluateTransition(Transition{Changed: true, From: StateHealthy, To: StateDegraded}, false, cfg)
	if d2.Action != ActionFailoverKill || d2.Policy != pfstate.PolicyFailoverKill {
		t.Fatalf("unexpected degraded failover decision: %+v", d2)
	}

	// Failback Drain em RECOVERING -> HEALTHY no Tier 1
	d3 := EvaluateTransition(Transition{Changed: true, From: StateRecovering, To: StateHealthy}, true, cfg)
	if d3.Action != ActionFailbackDrain || d3.Policy != pfstate.PolicyFailbackUDP || d3.TargetRole != "backup" {
		t.Fatalf("unexpected failback drain decision: %+v", d3)
	}

	// Failback Drain NÃO dispara em link secundário voltando a HEALTHY
	d4 := EvaluateTransition(Transition{Changed: true, From: StateRecovering, To: StateHealthy}, false, cfg)
	if d4.Action != ActionNone {
		t.Fatalf("secondary recovering to HEALTHY should not trigger failback drain, got %+v", d4)
	}

	// KillOnFailover desativado
	d5 := EvaluateTransition(Transition{Changed: true, From: StateHealthy, To: StateDown}, true, PolicyConfig{KillOnFailover: false})
	if d5.Action != ActionNone {
		t.Fatalf("expected ActionNone when KillOnFailover=false, got %+v", d5)
	}
}
