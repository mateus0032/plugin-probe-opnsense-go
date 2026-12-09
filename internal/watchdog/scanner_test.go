package watchdog

import (
	"bytes"
	"context"
	"log"
	"net"
	"testing"
	"time"

	"github.com/mateus0032/probelink-opnsense-go/internal/pfstate"
)

type stubSource struct {
	states []pfstate.PFState
}

func (s stubSource) ListStates(_ context.Context) ([]pfstate.PFState, error) {
	return s.states, nil
}

type stubTopology struct {
	tunnels []MonitoredTunnel
}

func (s stubTopology) ListMonitoredTunnels() []MonitoredTunnel {
	return s.tunnels
}

type stubSink struct {
	reports []ScanReport
}

func (s *stubSink) SaveWatchdogReport(r ScanReport) error {
	s.reports = append(s.reports, r)
	return nil
}

func TestScanner_DetectsStaleStatesOnDownTunnelWithoutFalsePositives(t *testing.T) {
	dump := `
wg0 udp 10.250.0.2:51420 (192.168.10.50:5060) -> 10.0.10.20:5060       MULTIPLE:MULTIPLE
   age 00:12:45, expires in 00:00:58, 1520:1498 pkts, 412000:398000 bytes, rule 142
   id: 0100000000000001 creatorid: 9f8e7d6c gateway: 10.250.0.1
wg0 tcp 10.250.0.2:54122 (192.168.10.50:54122) -> 10.0.10.30:443       ESTABLISHED:ESTABLISHED
   age 00:04:12, expires in 23:59:58, 120:98 pkts, 18400:145000 bytes, rule 142
   id: 0100000000000002 creatorid: 9f8e7d6c gateway: 10.250.0.1
wg0 icmp 10.250.0.2:12345 -> 10.250.0.1:8       0:0
   age 00:00:03, expires in 00:00:07, 5:5 pkts, 420:420 bytes, rule 12
   id: 0100000000000003 creatorid: 9f8e7d6c gateway: 10.250.0.1
igb0 udp 203.0.113.2:51820 -> 198.51.100.10:51820       MULTIPLE:MULTIPLE
   age 04:15:00, expires in 00:00:59, 98000:97500 pkts, 12000000:11500000 bytes, rule 5
   id: 0100000000000004 creatorid: 9f8e7d6c
wg1 udp 10.250.1.2:40000 (192.168.10.51:5060) -> 10.0.10.20:5060       MULTIPLE:MULTIPLE
   age 00:05:00, expires in 00:00:55, 100:100 pkts, 12000:12000 bytes, rule 143
   id: 0100000000000005 creatorid: 9f8e7d6c gateway: 10.250.1.1
`
	var logBuf bytes.Buffer
	sink := &stubSink{}

	sc := NewScanner(
		stubSource{states: pfstate.Parse(dump)},
		stubTopology{tunnels: []MonitoredTunnel{
			{
				GroupID:     "GRP_TUNEIS",
				GatewayName: "WG_FIBRA_GW",
				Interface:   "wg0",
				LocalIP:     net.ParseIP("10.250.0.2"),
				RemoteIP:    net.ParseIP("10.250.0.1"),
				Status:      "offline",
				IsPrimary:   true,
				IsActive:    false,
			},
			{
				GroupID:     "GRP_TUNEIS",
				GatewayName: "WG_STARLINK_GW",
				Interface:   "wg1",
				LocalIP:     net.ParseIP("10.250.1.2"),
				RemoteIP:    net.ParseIP("10.250.1.1"),
				Status:      "online",
				IsPrimary:   false,
				IsActive:    true,
			},
		}},
		sink,
		DefaultConfig(),
		log.New(&logBuf, "", 0),
	)

	report, err := sc.ScanOnce(context.Background())
	if err != nil {
		t.Fatalf("ScanOnce error: %v", err)
	}
	if !report.DryRun {
		t.Fatalf("expected DryRun=true")
	}
	if report.TotalPFStates != 5 {
		t.Fatalf("expected TotalPFStates=5, got %d", report.TotalPFStates)
	}
	if report.TotalStale != 2 {
		t.Fatalf("expected TotalStale=2, got %d", report.TotalStale)
	}
	if report.TotalProtected != 1 {
		t.Fatalf("expected TotalProtected=1 (ICMP probe), got %d", report.TotalProtected)
	}
	if len(report.Findings) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(report.Findings))
	}
	f := report.Findings[0]
	if f.GatewayName != "WG_FIBRA_GW" || f.Interface != "wg0" || f.Reason != ReasonTunnelDown || f.StaleCount != 2 {
		t.Errorf("unexpected finding: %+v", f)
	}
	if len(sink.reports) != 1 {
		t.Errorf("expected sink to receive 1 report, got %d", len(sink.reports))
	}
}

func TestScanner_DetectsOldBackupUDPOnlyAfterPrimaryHealthyHold(t *testing.T) {
	dump := `
wg1 udp 10.250.1.2:40001 (192.168.10.50:5060) -> 10.0.10.20:5060       MULTIPLE:MULTIPLE
   age 00:05:00, expires in 00:00:55, 500:500 pkts, 60000:60000 bytes, rule 143
   id: 0200000000000001 creatorid: 9f8e7d6c gateway: 10.250.1.1
wg1 udp 10.250.1.2:40002 (192.168.10.51:5060) -> 10.0.10.20:5060       MULTIPLE:MULTIPLE
   age 00:00:30, expires in 00:00:55, 5:5 pkts, 600:600 bytes, rule 143
   id: 0200000000000002 creatorid: 9f8e7d6c gateway: 10.250.1.1
wg1 tcp 10.250.1.2:40003 (192.168.10.52:54321) -> 10.0.10.30:443       ESTABLISHED:ESTABLISHED
   age 00:10:00, expires in 23:59:55, 900:900 pkts, 100000:200000 bytes, rule 143
   id: 0200000000000003 creatorid: 9f8e7d6c gateway: 10.250.1.1
`
	now := time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC)
	var logBuf bytes.Buffer

	sc := NewScanner(
		stubSource{states: pfstate.Parse(dump)},
		stubTopology{tunnels: []MonitoredTunnel{
			{
				GroupID:     "GRP_TUNEIS",
				GatewayName: "WG_FIBRA_GW",
				Interface:   "wg0",
				LocalIP:     net.ParseIP("10.250.0.2"),
				RemoteIP:    net.ParseIP("10.250.0.1"),
				Status:      "online",
				IsPrimary:   true,
				IsActive:    true,
			},
			{
				GroupID:     "GRP_TUNEIS",
				GatewayName: "WG_STARLINK_GW",
				Interface:   "wg1",
				LocalIP:     net.ParseIP("10.250.1.2"),
				RemoteIP:    net.ParseIP("10.250.1.1"),
				Status:      "online",
				IsPrimary:   false,
				IsActive:    false,
			},
		}},
		nil,
		DefaultConfig(),
		log.New(&logBuf, "", 0),
	)
	sc.Now = func() time.Time { return now }

	// Primeira varredura (t=0): Tier 1 acabou de ficar healthy, ainda não atingiu 2 min.
	r1, err := sc.ScanOnce(context.Background())
	if err != nil {
		t.Fatalf("ScanOnce #1 error: %v", err)
	}
	if r1.TotalStale != 0 {
		t.Fatalf("expected 0 stale states before 2m primary hold, got %d", r1.TotalStale)
	}

	// Avança relógio em 2m01s: agora o Watchdog deve detectar apenas o estado UDP antigo (> 2 min).
	now = now.Add(2*time.Minute + time.Second)
	r2, err := sc.ScanOnce(context.Background())
	if err != nil {
		t.Fatalf("ScanOnce #2 error: %v", err)
	}
	if r2.TotalStale != 1 || len(r2.Findings) != 1 {
		t.Fatalf("expected 1 stale backup UDP state after 2m hold, got total=%d findings=%+v", r2.TotalStale, r2.Findings)
	}
	if r2.Findings[0].Reason != ReasonBackupStaleUDP || r2.Findings[0].GatewayName != "WG_STARLINK_GW" {
		t.Errorf("unexpected finding: %+v", r2.Findings[0])
	}
}
