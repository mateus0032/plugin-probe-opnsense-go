package metrics

import (
	"math"
	"testing"
)

func TestSlidingWindowRingBuffer(t *testing.T) {
	w := NewSlidingWindow(4)
	if snap := w.Snapshot(); snap.Loss != 100.0 || snap.Sent != 0 {
		t.Fatalf("empty window unexpected: %+v", snap)
	}

	// Add 5 samples into capacity-4 ring buffer (first sample 100ms gets evicted)
	w.Add(Sample{OK: true, RTT: 100.0})
	w.Add(Sample{OK: true, RTT: 10.0})
	w.Add(Sample{OK: true, RTT: 20.0})
	w.Add(Sample{OK: false})
	w.Add(Sample{OK: true, RTT: 30.0})

	snap := w.Snapshot()
	if snap.Sent != 4 || snap.Received != 3 {
		t.Fatalf("expected 4 sent / 3 recv, got %+v", snap)
	}
	if math.Abs(snap.Loss-25.0) > 1e-9 {
		t.Fatalf("expected 25%% loss, got %v", snap.Loss)
	}
	if math.Abs(snap.AvgLatency-20.0) > 1e-9 {
		t.Fatalf("expected avg 20ms, got %v", snap.AvgLatency)
	}
	if snap.P95Latency != 30.0 {
		t.Fatalf("expected p95 30ms, got %v", snap.P95Latency)
	}
	if snap.Jitter <= 0 {
		t.Fatalf("expected positive jitter, got %v", snap.Jitter)
	}
}

func TestQuorumAggregate(t *testing.T) {
	// 2 targets: 1 dead (100% loss), 1 healthy (0% loss) -> quorum ignores dead target
	res := QuorumAggregate([]TargetMetrics{
		{Sent: 5, Received: 5, Loss: 0.0, Latencies: []float64{10, 12, 11, 13, 14}},
		{Sent: 5, Received: 0, Loss: 100.0},
	}, 20.0)
	if !res.QuorumApplied || res.Loss != 0.0 || math.Abs(res.AvgLatency-12.0) > 1e-9 {
		t.Fatalf("2-target quorum failed: %+v", res)
	}

	// 3 targets: 2 healthy, 1 dead -> majority healthy -> ignores dead target
	res3 := QuorumAggregate([]TargetMetrics{
		{Sent: 5, Received: 5, Loss: 0.0, Latencies: []float64{10, 10}},
		{Sent: 5, Received: 5, Loss: 0.0, Latencies: []float64{20, 20}},
		{Sent: 5, Received: 0, Loss: 100.0},
	}, 20.0)
	if !res3.QuorumApplied || res3.Loss != 0.0 || math.Abs(res3.AvgLatency-15.0) > 1e-9 {
		t.Fatalf("3-target quorum failed: %+v", res3)
	}

	// 3 targets: only 1 healthy, 2 dead -> below quorum -> aggregates all (link truly bad)
	resBad := QuorumAggregate([]TargetMetrics{
		{Sent: 5, Received: 5, Loss: 0.0, Latencies: []float64{10}},
		{Sent: 5, Received: 0, Loss: 100.0},
		{Sent: 5, Received: 0, Loss: 100.0},
	}, 20.0)
	if resBad.QuorumApplied || resBad.Loss < 60.0 {
		t.Fatalf("expected degraded aggregate when below quorum: %+v", resBad)
	}
}
