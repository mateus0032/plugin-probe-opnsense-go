package pfstate

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net"
	"reflect"
	"testing"
	"time"
)

type stubStateSource struct {
	states []PFState
}

func (s stubStateSource) ListStates(_ context.Context) ([]PFState, error) {
	return s.states, nil
}

type recordedCmd struct {
	name string
	args []string
}

type mockRunner struct {
	cmds []recordedCmd
}

func (m *mockRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	cp := append([]string(nil), args...)
	m.cmds = append(m.cmds, recordedCmd{name: name, args: cp})
	return []byte("killed 1 states"), nil
}

func TestKiller_DryRunNeverExecutesPfctl(t *testing.T) {
	dump := `
wg0 udp 10.250.0.2:51420 (192.168.10.50:5060) -> 10.0.10.20:5060       MULTIPLE:MULTIPLE
   age 00:05:00, expires in 00:00:58, 100:100 pkts, 12000:12000 bytes, rule 142
   id: 0100000000000001 creatorid: 9f8e7d6c gateway: 10.250.0.1
wg0 icmp 10.250.0.2:12345 -> 10.250.0.1:8       0:0
   age 00:00:03, expires in 00:00:07, 5:5 pkts, 420:420 bytes, rule 12
   id: 0100000000000002 creatorid: 9f8e7d6c gateway: 10.250.0.1
`
	var buf bytes.Buffer
	runner := &mockRunner{}
	cfg := DefaultKillConfig()
	cfg.DryRun = true

	k := NewKiller(stubStateSource{states: Parse(dump)}, cfg, log.New(&buf, "", 0))
	k.Runner = runner

	target := TunnelTarget{
		GatewayName: "WG_FIBRA_GW",
		Interface:   "wg0",
		LocalIP:     net.ParseIP("10.250.0.2"),
		RemoteIP:    net.ParseIP("10.250.0.1"),
	}

	res, err := k.KillTunnelStates(context.Background(), target, FilterOptions{
		Policy:         PolicyFailoverKill,
		ProtectedPorts: []uint16{51820, 51821},
	}, "failover_down")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.DryRun || res.Matched != 1 || res.Protected != 1 || res.Killed != 0 {
		t.Fatalf("unexpected dry-run result: %+v", res)
	}
	if len(runner.cmds) != 0 {
		t.Fatalf("dry-run must never run pfctl, ran: %+v", runner.cmds)
	}
}

func TestKiller_ActiveKillByIDAndCooldown(t *testing.T) {
	dump := `
wg0 udp 10.250.0.2:51420 (192.168.10.50:5060) -> 10.0.10.20:5060       MULTIPLE:MULTIPLE
   age 00:05:00, expires in 00:00:58, 100:100 pkts, 12000:12000 bytes, rule 142
   id: 010000000000000a creatorid: 9f8e7d6c gateway: 10.250.0.1
wg0 tcp 10.250.0.2:54122 (192.168.10.50:54122) -> 10.0.10.30:443       ESTABLISHED:ESTABLISHED
   age 00:04:12, expires in 23:59:58, 120:98 pkts, 18400:145000 bytes, rule 142
   id: 010000000000000b creatorid: 9f8e7d6c gateway: 10.250.0.1
igb0 udp 203.0.113.2:51820 -> 198.51.100.10:51820       MULTIPLE:MULTIPLE
   age 04:15:00, expires in 00:00:59, 98000:97500 pkts, 12000000:11500000 bytes, rule 5
   id: 010000000000000c creatorid: 9f8e7d6c
`
	now := time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC)
	var buf bytes.Buffer
	runner := &mockRunner{}
	cfg := DefaultKillConfig()
	cfg.DryRun = false
	cfg.Cooldown = 15 * time.Second

	k := NewKiller(stubStateSource{states: Parse(dump)}, cfg, log.New(&buf, "", 0))
	k.Runner = runner
	k.Now = func() time.Time { return now }

	target := TunnelTarget{
		GatewayName: "WG_FIBRA_GW",
		Interface:   "wg0",
		LocalIP:     net.ParseIP("10.250.0.2"),
		RemoteIP:    net.ParseIP("10.250.0.1"),
	}
	opts := FilterOptions{Policy: PolicyFailoverKill, ProtectedPorts: []uint16{51820, 51821}}

	// 1ª execução: mata os 2 estados de wg0 por ID exato.
	r1, err := k.KillTunnelStates(context.Background(), target, opts, "failover_down")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r1.Killed != 2 || r1.Failed != 0 || r1.BulkFallback {
		t.Fatalf("unexpected r1: %+v", r1)
	}
	wantCmds := []recordedCmd{
		{name: "/sbin/pfctl", args: []string{"-k", "id", "-k", "010000000000000a"}},
		{name: "/sbin/pfctl", args: []string{"-k", "id", "-k", "010000000000000b"}},
	}
	if !reflect.DeepEqual(runner.cmds, wantCmds) {
		t.Fatalf("unexpected pfctl commands:\ngot:  %+v\nwant: %+v", runner.cmds, wantCmds)
	}

	// 2ª execução após 5s: bloqueada pelo cooldown.
	now = now.Add(5 * time.Second)
	r2, err := k.KillTunnelStates(context.Background(), target, opts, "failover_down")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !r2.SkippedCooldown || len(runner.cmds) != 2 {
		t.Fatalf("expected cooldown skip, got r2=%+v cmds=%d", r2, len(runner.cmds))
	}

	// 3ª execução após +11s (total 16s > 15s): executa novamente.
	now = now.Add(11 * time.Second)
	r3, err := k.KillTunnelStates(context.Background(), target, opts, "failover_down")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r3.SkippedCooldown || r3.Killed != 2 || len(runner.cmds) != 4 {
		t.Fatalf("expected kill after cooldown expiry, got r3=%+v cmds=%d", r3, len(runner.cmds))
	}
}

func TestKiller_BulkFallbackOnlyForFailoverKill(t *testing.T) {
	states := make([]PFState, 0, 5)
	for i := 0; i < 5; i++ {
		states = append(states, PFState{
			ID:        fmt.Sprintf("010000000000000%d", i),
			Interface: "wg0",
			Protocol:  "udp",
			SrcIP:     net.ParseIP("10.250.0.2"),
			SrcPort:   uint16(40000 + i),
			DstIP:     net.ParseIP("10.0.10.20"),
			DstPort:   5060,
		})
	}

	var buf bytes.Buffer
	runner := &mockRunner{}
	cfg := DefaultKillConfig()
	cfg.DryRun = false
	cfg.BulkThreshold = 3 // 5 > 3 dispara bulk fallback em PolicyFailoverKill

	k := NewKiller(stubStateSource{states: states}, cfg, log.New(&buf, "", 0))
	k.Runner = runner

	target := TunnelTarget{
		GatewayName: "WG_FIBRA_GW",
		Interface:   "wg0",
		LocalIP:     net.ParseIP("10.250.0.2"),
		RemoteIP:    net.ParseIP("10.250.0.1"),
	}

	// Em udp_only, NUNCA usa bulk `-k <ip>` (para não derrubar TCP); usa por ID.
	rUDP, err := k.KillTunnelStates(context.Background(), target, FilterOptions{Policy: PolicyFailbackUDP}, "failback_drain")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rUDP.BulkFallback || rUDP.Killed != 5 || len(runner.cmds) != 5 {
		t.Fatalf("udp_only must kill by ID, not bulk: r=%+v cmds=%d", rUDP, len(runner.cmds))
	}

	// Em failover_kill com > BulkThreshold, usa fallback em lote `-k <localWgIP>`.
	runner.cmds = nil
	k.Now = func() time.Time { return time.Now().Add(time.Minute) }
	rBulk, err := k.KillTunnelStates(context.Background(), target, FilterOptions{Policy: PolicyFailoverKill}, "failover_down")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !rBulk.BulkFallback || rBulk.Killed != 5 {
		t.Fatalf("expected bulk fallback kill, got: %+v", rBulk)
	}
	wantBulk := []recordedCmd{{name: "/sbin/pfctl", args: []string{"-k", "10.250.0.2"}}}
	if !reflect.DeepEqual(runner.cmds, wantBulk) {
		t.Fatalf("unexpected bulk cmd: got %+v want %+v", runner.cmds, wantBulk)
	}
}

type slowStateSource struct {
	states []PFState
	delay  time.Duration
}

func (s slowStateSource) ListStates(_ context.Context) ([]PFState, error) {
	time.Sleep(s.delay)
	return s.states, nil
}

func TestIsTunnelInterfaceAndConcurrentCooldown(t *testing.T) {
	for _, wan := range []string{"vtnet3", "igb0", "ix1", "pppoe0", "vlan20", ""} {
		if IsTunnelInterface(wan) {
			t.Errorf("expected IsTunnelInterface(%q) == false", wan)
		}
	}
	for _, tun := range []string{"wg0", "wg14", "ovpnc1", "ipsec1000", "gre0"} {
		if !IsTunnelInterface(tun) {
			t.Errorf("expected IsTunnelInterface(%q) == true", tun)
		}
	}

	// 4 goroutines concorrentes tentando kill no mesmo túnel: apenas 1 deve passar, 3 pulam por cooldown/in-flight.
	st := []PFState{{
		ID:        "01000000000000ff",
		Interface: "wg0",
		Protocol:  "udp",
		SrcIP:     net.ParseIP("10.250.0.2"),
		SrcPort:   50000,
		DstIP:     net.ParseIP("10.0.10.20"),
		DstPort:   5060,
	}}
	cfg := DefaultKillConfig()
	cfg.DryRun = true
	cfg.Cooldown = 15 * time.Second

	var buf bytes.Buffer
	k := NewKiller(slowStateSource{states: st, delay: 20 * time.Millisecond}, cfg, log.New(&buf, "", 0))
	target := TunnelTarget{GatewayName: "WG_FIBRA_GW", Interface: "wg0", LocalIP: net.ParseIP("10.250.0.2")}

	results := make(chan KillResult, 4)
	for i := 0; i < 4; i++ {
		go func() {
			r, _ := k.KillTunnelStates(context.Background(), target, FilterOptions{Policy: PolicyFailoverKill}, "failover_degraded")
			results <- r
		}()
	}

	executed := 0
	skipped := 0
	for i := 0; i < 4; i++ {
		r := <-results
		if r.SkippedCooldown {
			skipped++
		} else if r.Matched == 1 {
			executed++
		}
	}
	if executed != 1 || skipped != 3 {
		t.Fatalf("expected 1 executed and 3 skipped by in-flight/cooldown, got executed=%d skipped=%d", executed, skipped)
	}
}
