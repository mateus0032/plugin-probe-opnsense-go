package logic

import (
	"math"
	"testing"

	"github.com/mateus0032/probelink-opnsense-go/internal/config"
)

func gw(name string, loss, lat float64) GatewayResult {
	return GatewayResult{
		Probe:   config.GatewayProbe{GatewayName: name},
		Loss:    loss,
		Latency: lat,
	}
}

func TestCalculateEWMA(t *testing.T) {
	if got := CalculateEWMA(42.0, nil, 0.4); got != 42.0 {
		t.Fatalf("expected 42.0, got %v", got)
	}
	prev := 0.0
	if got := CalculateEWMA(100.0, &prev, 0.4); math.Abs(got-40.0) > 1e-9 {
		t.Fatalf("expected 40.0, got %v", got)
	}
	prev = 20.0
	if got := CalculateEWMA(10.0, &prev, 0.4); math.Abs(got-16.0) > 1e-9 {
		t.Fatalf("expected 16.0, got %v", got)
	}
}

func TestCalculateStatus(t *testing.T) {
	cases := []struct {
		loss float64
		want string
	}{
		{0.0, "online"},
		{2.99, "online"},
		{3.0, "degraded"},
		{99.9, "degraded"},
		{100.0, "offline"},
	}
	for _, tc := range cases {
		if got := CalculateStatus(tc.loss, 3.0); got != tc.want {
			t.Errorf("CalculateStatus(%v, 3.0) = %q, want %q", tc.loss, got, tc.want)
		}
	}
}

func TestPickBest(t *testing.T) {
	if got := PickBest(nil, "loss_then_latency", 3.0, 50.0); got != nil {
		t.Fatalf("expected nil for empty results")
	}

	tests := []struct {
		name     string
		results  []GatewayResult
		strategy string
		want     string
	}{
		{"loss_only keeps primary", []GatewayResult{gw("WAN1", 2.5, 200), gw("WAN2", 0, 10)}, "loss_only", "WAN1"},
		{"loss_only switches", []GatewayResult{gw("WAN1", 5.0, 10), gw("WAN2", 1.0, 100)}, "loss_only", "WAN2"},
		{"latency_only keeps primary", []GatewayResult{gw("WAN1", 50, 45), gw("WAN2", 0, 10)}, "latency_only", "WAN1"},
		{"latency_only switches", []GatewayResult{gw("WAN1", 0, 80), gw("WAN2", 0, 20)}, "latency_only", "WAN2"},
		{"loss_then_latency loss priority", []GatewayResult{gw("WAN1", 10, 5), gw("WAN2", 1, 200)}, "loss_then_latency", "WAN2"},
		{"loss_then_latency both high loss", []GatewayResult{gw("WAN1", 40, 10), gw("WAN2", 20, 100)}, "loss_then_latency", "WAN2"},
		{"loss_then_latency picks faster link over hybrid margin regardless of order", []GatewayResult{gw("WAN1", 0, 41.1), gw("WAN2", 0, 11.1), gw("WAN3", 0, 20.9)}, "loss_then_latency", "WAN2"},
		{"loss_then_latency keeps priority on 4ms vs 3ms (within 10ms floor)", []GatewayResult{gw("WAN1", 0, 4.0), gw("WAN2", 0, 3.0)}, "loss_then_latency", "WAN1"},
		{"loss_then_latency keeps priority on 15ms vs 10ms (within 10ms floor)", []GatewayResult{gw("WAN1", 0, 15.0), gw("WAN2", 0, 10.0)}, "loss_then_latency", "WAN1"},
		{"loss_then_latency switches on 45ms vs 15ms (over 10pct and 10ms)", []GatewayResult{gw("WAN1", 0, 45.0), gw("WAN2", 0, 15.0)}, "loss_then_latency", "WAN2"},
		{"loss_then_latency degraded primary switches", []GatewayResult{gw("WAN1", 0, 56), gw("WAN2", 0, 20)}, "loss_then_latency", "WAN2"},
		{"loss_then_latency degraded primary picks lowest latency healthy backup", []GatewayResult{gw("WAN1", 0, 80), gw("WAN2", 0, 40), gw("WAN3", 0, 11.5)}, "loss_then_latency", "WAN3"},
		{"loss_then_latency failed primary picks lowest latency healthy backup", []GatewayResult{gw("WAN1", 100, 0), gw("WAN2", 0, 41.7), gw("WAN3", 0, 11.5), gw("WAN4", 0, 21.2)}, "loss_then_latency", "WAN3"},
		{"loss_then_latency high latency within 10pct keeps primary", []GatewayResult{gw("WAN1", 0, 150), gw("WAN2", 0, 138)}, "loss_then_latency", "WAN1"},
		{"loss_then_latency high latency over 10pct switches", []GatewayResult{gw("WAN1", 0, 155), gw("WAN2", 0, 138)}, "loss_then_latency", "WAN2"},
		{"unknown strategy fallback", []GatewayResult{gw("WAN1", 5, 10), gw("WAN2", 1, 40)}, "unknown", "WAN2"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := PickBest(tc.results, tc.strategy, 3.0, 50.0)
			if got == nil || got.Probe.GatewayName != tc.want {
				t.Fatalf("got %v, want %s", got, tc.want)
			}
		})
	}
}
