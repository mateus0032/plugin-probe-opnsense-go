package ping

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/mateus0032/probelink-opnsense-go/internal/config"
)

const sampleIfconfig = `igb0: flags=8863<UP,BROADCAST,RUNNING,SIMPLEX,MULTICAST> metric 0 mtu 1500
	description: WAN_FIBRA (wan)
	inet 203.0.113.10 netmask 0xffffff00 broadcast 203.0.113.255
	status: active
igb1: flags=8863<UP,BROADCAST,RUNNING,SIMPLEX,MULTICAST> metric 0 mtu 1500
	description: STARLINK (opt1)
	inet 198.51.100.20 netmask 0xffffff00 broadcast 198.51.100.255
	status: no carrier
igb2: flags=8822<BROADCAST,SIMPLEX,MULTICAST> metric 0 mtu 1500
	description: BACKUP (opt2)
	inet 192.0.2.5 netmask 0xffffff00 broadcast 192.0.2.255
	status: active
igb3: flags=8863<UP,BROADCAST,RUNNING,SIMPLEX,MULTICAST> metric 0 mtu 1500
	description: DHCP_SEM_IP (opt3)
	status: active
`

func TestCalculateChecksum(t *testing.T) {
	pkt := make([]byte, 16)
	pkt[0] = 8
	pkt[5] = 1
	pkt[7] = 1
	cs := CalculateChecksum(pkt)
	pkt[2] = byte(cs >> 8)
	pkt[3] = byte(cs & 0xff)
	// Verifying checksum over packet with checksum populated yields 0
	if verify := CalculateChecksum(pkt); verify != 0 {
		t.Fatalf("expected checksum verification 0, got 0x%x", verify)
	}
	// Odd-length slice should also not panic
	_ = CalculateChecksum([]byte{0x08, 0x00, 0x01})
}

func TestParseIfconfig(t *testing.T) {
	info := ParseIfconfig(sampleIfconfig)

	if !info["igb0"].Up || info["igb0"].IP != "203.0.113.10" || info["igb0"].Logical != "wan" || info["igb0"].Friendly != "WAN_FIBRA" {
		t.Fatalf("unexpected igb0: %+v", info["igb0"])
	}
	if info["igb1"].Up || !strings.Contains(strings.ToLower(info["igb1"].Reason), "carrier") {
		t.Fatalf("unexpected igb1: %+v", info["igb1"])
	}
	if info["igb2"].Up || !strings.Contains(strings.ToLower(info["igb2"].Reason), "desativada") {
		t.Fatalf("unexpected igb2: %+v", info["igb2"])
	}
	if info["igb3"].Up || info["igb3"].IP != "" {
		t.Fatalf("unexpected igb3: %+v", info["igb3"])
	}
}

func TestResolveSourceAndCheckGatewayFailClosed(t *testing.T) {
	eng := NewEngine(5, time.Second, "", nil)
	eng.SeedCache(
		ParseIfconfig(sampleIfconfig),
		map[string]string{"WAN_DHCP": "wan", "STARLINK_GW": "opt1"},
		map[string]string{"wan": "igb0", "opt1": "igb1"},
	)

	up := eng.ResolveSource("WAN_DHCP")
	if !up.Known || !up.Up || up.IP != "203.0.113.10" {
		t.Fatalf("unexpected up source: %+v", up)
	}

	down := eng.ResolveSource("STARLINK_GW")
	if !down.Known || down.Up {
		t.Fatalf("expected known+down, got %+v", down)
	}

	res := eng.CheckGateway(
		context.Background(),
		config.GatewayProbe{GatewayName: "STARLINK_GW", Interface: "STARLINK_GW"},
		[]config.TargetConfig{{Host: "1.1.1.1", Method: "icmp"}},
		5,
	)
	if res.Loss != 100.0 || len(res.Details) != 1 || !strings.Contains(res.Details[0].Error, "Link fora") {
		t.Fatalf("expected fail-closed 100%% loss, got %+v", res)
	}
}

func TestCheckGatewayAggregatesTargets(t *testing.T) {
	eng := NewEngine(4, time.Second, "", nil)
	eng.ProbeTargetFunc = func(ctx context.Context, target config.TargetConfig, sourceIP string, timeout time.Duration, packetCount int) PingResult {
		if target.Host == "1.1.1.1" {
			return PingResult{Target: target.Host, IP: "1.1.1.1", Method: "icmp", Sent: 4, Received: 4, Latencies: []float64{10, 20, 10, 20}}
		}
		return PingResult{Target: target.Host, IP: "8.8.8.8", Method: "icmp", Sent: 4, Received: 2, Latencies: []float64{30, 30}}
	}

	res := eng.CheckGateway(
		context.Background(),
		config.GatewayProbe{GatewayName: "WAN1", Interface: "wan", LocalIP: "203.0.113.10"},
		[]config.TargetConfig{{Host: "1.1.1.1", Method: "icmp"}, {Host: "8.8.8.8", Method: "icmp"}},
		4,
	)
	if math.Abs(res.Loss-25.0) > 1e-9 || math.Abs(res.Latency-20.0) > 1e-9 {
		t.Fatalf("expected loss=25.0 lat=20.0, got %+v", res)
	}
}

func TestCheckGatewayQuorumAndSlidingWindow(t *testing.T) {
	eng := NewEngine(4, time.Second, "", nil)
	eng.SlidingWindowSize = 8
	eng.ProbeTargetFunc = func(ctx context.Context, target config.TargetConfig, sourceIP string, timeout time.Duration, packetCount int) PingResult {
		if target.Host == "1.1.1.1" {
			return PingResult{Target: target.Host, IP: "1.1.1.1", Method: "icmp", Sent: 4, Received: 4, Latencies: []float64{10, 14, 12, 16}}
		}
		// Second external target is 100% unreachable -> quorum should protect the healthy link
		return PingResult{Target: target.Host, IP: "8.8.8.8", Method: "icmp", Sent: 4, Received: 0}
	}

	res := eng.CheckGateway(
		context.Background(),
		config.GatewayProbe{GatewayName: "WAN1", Interface: "wan", LocalIP: "203.0.113.10"},
		[]config.TargetConfig{{Host: "1.1.1.1", Method: "icmp"}, {Host: "8.8.8.8", Method: "icmp"}},
		4,
	)
	if !res.QuorumApplied || res.Loss != 0.0 || res.P95 != 16.0 || res.Jitter <= 0 {
		t.Fatalf("expected quorum+sliding window metrics, got %+v", res)
	}
}
