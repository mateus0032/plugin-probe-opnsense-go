package workers

import (
	"bytes"
	"context"
	"log"
	"path/filepath"
	"testing"
	"time"

	"github.com/mateus0032/probelink-opnsense-go/internal/config"
	"github.com/mateus0032/probelink-opnsense-go/internal/database"
	"github.com/mateus0032/probelink-opnsense-go/internal/failover"
	"github.com/mateus0032/probelink-opnsense-go/internal/pfstate"
	"github.com/mateus0032/probelink-opnsense-go/internal/ping"
)

type stubPFSource struct {
	states []pfstate.PFState
}

func (s stubPFSource) ListStates(_ context.Context) ([]pfstate.PFState, error) {
	return s.states, nil
}

type stubPFRunner struct {
	calls [][]string
}

func (r *stubPFRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	cp := append([]string(nil), args...)
	r.calls = append(r.calls, cp)
	return []byte("killed 1 states"), nil
}

type stubResolver struct {
	sources map[string]ping.SourceInfo
}

func (r stubResolver) ResolveSource(identifiers ...string) ping.SourceInfo {
	for _, id := range identifiers {
		if info, ok := r.sources[id]; ok {
			return info
		}
	}
	return ping.SourceInfo{}
}

func TestProcessGroup_Fase2FailoverKillDryRunAndActive(t *testing.T) {
	dump := `
wg0 udp 10.250.0.2:51420 (192.168.10.50:5060) -> 10.0.10.20:5060       MULTIPLE:MULTIPLE
   age 00:12:45, expires in 00:00:58, 1520:1498 pkts, 412000:398000 bytes, rule 142
   id: 0100000000000101 creatorid: 9f8e7d6c gateway: 10.250.0.1
wg0 tcp 10.250.0.2:54122 (192.168.10.50:54122) -> 10.0.10.30:443       ESTABLISHED:ESTABLISHED
   age 00:04:12, expires in 23:59:58, 120:98 pkts, 18400:145000 bytes, rule 142
   id: 0100000000000102 creatorid: 9f8e7d6c gateway: 10.250.0.1
wg0 icmp 10.250.0.2:12345 -> 10.250.0.1:8       0:0
   age 00:00:03, expires in 00:00:07, 5:5 pkts, 420:420 bytes, rule 12
   id: 0100000000000103 creatorid: 9f8e7d6c gateway: 10.250.0.1
igb0 udp 203.0.113.2:51820 -> 198.51.100.10:51820       MULTIPLE:MULTIPLE
   age 04:15:00, expires in 00:00:59, 98000:97500 pkts, 12000000:11500000 bytes, rule 5
   id: 0100000000000104 creatorid: 9f8e7d6c
`
	dir := t.TempDir()
	db, err := database.NewManager(filepath.Join(dir, "probelink.sqlite"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var logBuf bytes.Buffer
	logger := log.New(&logBuf, "", 0)

	now := time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC)
	runner := &stubPFRunner{}
	killCfg := pfstate.DefaultKillConfig()
	killCfg.DryRun = true
	killCfg.Cooldown = 15 * time.Second

	killer := pfstate.NewKiller(stubPFSource{states: pfstate.Parse(dump)}, killCfg, logger)
	killer.Runner = runner
	killer.Now = func() time.Time { return now }

	resolver := stubResolver{sources: map[string]ping.SourceInfo{
		"WG_FIBRA_GW":    {Known: true, Up: true, Iface: "wg0", IP: "10.250.0.2"},
		"WG_STARLINK_GW": {Known: true, Up: true, Iface: "wg1", IP: "10.250.1.2"},
	}}

	shCfg := config.DefaultStateHygieneConfig()
	shCfg.DryRun = true
	shCfg.KillOnFailover = true

	hygiene := NewHygieneEngine(shCfg, killer, resolver, db, logger)
	hygiene.Now = func() time.Time { return now }

	hist := NewHistoryStore()
	hist.Hygiene = hygiene

	upd := &fakeUpd{xmlActive: "WG_FIBRA_GW"}
	fp := &fakePing{res: map[string]ping.CheckResult{
		"WG_FIBRA_GW":    {Loss: 20.0, Latency: 15.0},
		"WG_STARLINK_GW": {Loss: 0.0, Latency: 40.0},
	}}

	entry := config.GroupEntry{
		Config: config.GroupConfig{
			GatewayGroup:  "GRP_TUNEIS",
			Enabled:       true,
			Strategy:      "loss_then_latency",
			LossThreshold: 5.0,
			LatThreshold:  80.0,
			CheckInterval: 1,
			FailCount:     2,
			RecoverCount:  3,
		},
		Gateways: []config.GatewayProbe{
			{GatewayName: "WG_FIBRA_GW", Interface: "WG_FIBRA_GW", MonitorIP: "10.250.0.1"},
			{GatewayName: "WG_STARLINK_GW", Interface: "WG_STARLINK_GW", MonitorIP: "10.250.1.1"},
		},
	}

	// 2 ciclos de perda 20% em WG_FIBRA_GW -> HEALTHY -> DEGRADED -> Failover Kill (DRY-RUN)
	ProcessGroup(context.Background(), entry, db, fp, upd, hist, 0.4, 5, true, logger)
	now = now.Add(3 * time.Second)
	ProcessGroup(context.Background(), entry, db, fp, upd, hist, 0.4, 5, true, logger)

	if st := hygiene.FSM.State("GRP_TUNEIS:WG_FIBRA_GW"); st != failover.StateDegraded {
		t.Fatalf("expected WG_FIBRA_GW FSM=DEGRADED, got %s", st)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("dry_run=true must not invoke pfctl, got %+v", runner.calls)
	}
	kills := db.GetRecentStateKills(10)
	if len(kills) != 1 || !kills[0].DryRun || kills[0].Matched != 2 || kills[0].Killed != 0 {
		t.Fatalf("expected 1 dry-run kill record with matched=2, got %+v", kills)
	}

	// Ativa modo real (dry_run=false), avança além do cooldown (20s) e simula queda 100% -> DEGRADED -> DOWN
	shCfg.DryRun = false
	hygiene.UpdateConfig(shCfg)
	now = now.Add(20 * time.Second)
	fp.res["WG_FIBRA_GW"] = ping.CheckResult{Loss: 100.0, Latency: 0}

	ProcessGroup(context.Background(), entry, db, fp, upd, hist, 0.4, 5, true, logger)

	if st := hygiene.FSM.State("GRP_TUNEIS:WG_FIBRA_GW"); st != failover.StateDown {
		t.Fatalf("expected WG_FIBRA_GW FSM=DOWN, got %s", st)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("expected 2 surgical pfctl -k id calls for wg0 (UDP+TCP), got %d: %+v", len(runner.calls), runner.calls)
	}
	kills = db.GetRecentStateKills(10)
	if len(kills) != 2 || kills[0].DryRun || kills[0].Killed != 2 || kills[0].Protected != 1 {
		t.Fatalf("expected active kill record with killed=2 protected=1, got %+v", kills)
	}
}

func TestProcessGroup_Fase3FailbackDrainUDPOnlyAndAll(t *testing.T) {
	// Tráfego ativo passando pelo backup Starlink (wg1): 1 sessão VoIP UDP + 1 sessão TCP/RDP + 1 ICMP probe.
	dump := `
wg1 udp 10.250.1.2:40001 (192.168.10.50:5060) -> 10.0.10.20:5060       MULTIPLE:MULTIPLE
   age 00:08:00, expires in 00:00:55, 800:800 pkts, 96000:96000 bytes, rule 143
   id: 0200000000000201 creatorid: 9f8e7d6c gateway: 10.250.1.1
wg1 tcp 10.250.1.2:40002 (192.168.10.52:54321) -> 10.0.10.30:3389       ESTABLISHED:ESTABLISHED
   age 00:08:00, expires in 23:59:55, 900:900 pkts, 120000:240000 bytes, rule 143
   id: 0200000000000202 creatorid: 9f8e7d6c gateway: 10.250.1.1
wg1 icmp 10.250.1.2:12345 -> 10.250.1.1:8       0:0
   age 00:00:03, expires in 00:00:07, 5:5 pkts, 420:420 bytes, rule 13
   id: 0200000000000203 creatorid: 9f8e7d6c gateway: 10.250.1.1
`
	dir := t.TempDir()
	db, err := database.NewManager(filepath.Join(dir, "probelink.sqlite"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var logBuf bytes.Buffer
	logger := log.New(&logBuf, "", 0)

	now := time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC)
	runner := &stubPFRunner{}
	killCfg := pfstate.DefaultKillConfig()
	killCfg.DryRun = false
	killCfg.Cooldown = 15 * time.Second

	killer := pfstate.NewKiller(stubPFSource{states: pfstate.Parse(dump)}, killCfg, logger)
	killer.Runner = runner
	killer.Now = func() time.Time { return now }

	resolver := stubResolver{sources: map[string]ping.SourceInfo{
		"WG_FIBRA_GW":    {Known: true, Up: true, Iface: "wg0", IP: "10.250.0.2"},
		"WG_STARLINK_GW": {Known: true, Up: true, Iface: "wg1", IP: "10.250.1.2"},
	}}

	shCfg := config.DefaultStateHygieneConfig()
	shCfg.DryRun = false
	shCfg.KillOnFailover = true
	shCfg.FailbackHoldDownSec = 90
	shCfg.FailbackDrainMode = "udp_only"

	hygiene := NewHygieneEngine(shCfg, killer, resolver, db, logger)
	hygiene.Now = func() time.Time { return now }

	hist := NewHistoryStore()
	hist.Hygiene = hygiene

	upd := &fakeUpd{xmlActive: "WG_FIBRA_GW"}
	fp := &fakePing{res: map[string]ping.CheckResult{
		"WG_FIBRA_GW":    {Loss: 100.0, Latency: 0},
		"WG_STARLINK_GW": {Loss: 0.0, Latency: 40.0},
	}}

	entry := config.GroupEntry{
		Config: config.GroupConfig{
			GatewayGroup:  "GRP_TUNEIS",
			Enabled:       true,
			Strategy:      "loss_then_latency",
			LossThreshold: 5.0,
			LatThreshold:  80.0,
			CheckInterval: 1,
			FailCount:     2,
			RecoverCount:  2,
		},
		Gateways: []config.GatewayProbe{
			{GatewayName: "WG_FIBRA_GW", Interface: "WG_FIBRA_GW", MonitorIP: "10.250.0.1"},
			{GatewayName: "WG_STARLINK_GW", Interface: "WG_STARLINK_GW", MonitorIP: "10.250.1.1"},
		},
	}

	// 1. Fibra cai por 2 ciclos -> vira para Starlink e FSM da Fibra entra em DOWN.
	ProcessGroup(context.Background(), entry, db, fp, upd, hist, 0.4, 5, true, logger)
	now = now.Add(3 * time.Second)
	ProcessGroup(context.Background(), entry, db, fp, upd, hist, 0.4, 5, true, logger)
	if st := hygiene.FSM.State("GRP_TUNEIS:WG_FIBRA_GW"); st != failover.StateDown {
		t.Fatalf("expected WG_FIBRA_GW FSM=DOWN, got %s", st)
	}

	// 2. Fibra normaliza -> entra em RECOVERING e recupera rota após recover_count=2.
	fp.res["WG_FIBRA_GW"] = ping.CheckResult{Loss: 0.0, Latency: 10.0}
	hist.EWMA["grp_GRP_TUNEIS_WG_FIBRA_GW"] = [2]float64{0, 10}
	now = now.Add(3 * time.Second)
	ProcessGroup(context.Background(), entry, db, fp, upd, hist, 0.4, 5, true, logger)
	now = now.Add(3 * time.Second)
	ProcessGroup(context.Background(), entry, db, fp, upd, hist, 0.4, 5, true, logger)

	if st := hygiene.FSM.State("GRP_TUNEIS:WG_FIBRA_GW"); st != failover.StateRecovering {
		t.Fatalf("expected WG_FIBRA_GW FSM=RECOVERING, got %s", st)
	}
	// Ainda dentro do Hold-Down (apenas 3s): NÃO deve ter drenado wg1!
	if len(runner.calls) != 0 {
		t.Fatalf("must not drain backup wg1 before hold-down completes, got calls=%+v", runner.calls)
	}

	// 3. Avança +88s (total > 90s desde início do RECOVERING) -> RECOVERING -> HEALTHY -> Failback Drain udp_only em wg1!
	now = now.Add(88 * time.Second)
	ProcessGroup(context.Background(), entry, db, fp, upd, hist, 0.4, 5, true, logger)

	if st := hygiene.FSM.State("GRP_TUNEIS:WG_FIBRA_GW"); st != failover.StateHealthy {
		t.Fatalf("expected WG_FIBRA_GW FSM=HEALTHY after hold-down, got %s", st)
	}
	// Deve ter encerrado APENAS a sessão VoIP UDP (id 0200000000000201) em wg1, preservando TCP/RDP e ICMP!
	if len(runner.calls) != 1 {
		t.Fatalf("expected exactly 1 pfctl -k id call for UDP VoIP on wg1, got %d: %+v", len(runner.calls), runner.calls)
	}
	if len(runner.calls[0]) != 4 || runner.calls[0][3] != "0200000000000201" {
		t.Fatalf("unexpected pfctl kill args: %+v", runner.calls[0])
	}

	kills := db.GetRecentStateKills(10)
	if len(kills) != 1 || kills[0].Reason != "failback_drain_udp" || kills[0].Interface != "wg1" || kills[0].Killed != 1 {
		t.Fatalf("unexpected failback drain kill history: %+v", kills)
	}
}
