// Package metrics implementa janela deslizante (ring buffer), cálculo de jitter
// (RFC 3550), percentil P95 e agregação por quórum entre múltiplos alvos.
package metrics

import (
	"math"
	"sort"
	"sync"
	"time"
)

// Sample representa o resultado de uma única sonda.
type Sample struct {
	OK        bool
	RTT       float64 // em milissegundos (válido quando OK == true)
	Timestamp time.Time
}

// Snapshot é uma fotografia imutável das métricas calculadas sobre a janela.
type Snapshot struct {
	Sent       int
	Received   int
	Loss       float64 // 0..100
	AvgLatency float64 // ms
	P95Latency float64 // ms
	Jitter     float64 // RFC 3550 smoothed jitter (ms)
	Latencies  []float64
}

// SlidingWindow mantém os últimos `capacity` resultados em um ring buffer thread-safe.
type SlidingWindow struct {
	mu       sync.RWMutex
	buf      []Sample
	capacity int
	head     int
	count    int
}

// NewSlidingWindow cria uma janela deslizante com capacidade `capacity` (padrão 20).
func NewSlidingWindow(capacity int) *SlidingWindow {
	if capacity <= 0 {
		capacity = 20
	}
	return &SlidingWindow{
		buf:      make([]Sample, capacity),
		capacity: capacity,
	}
}

// Add insere uma amostra na janela, sobrescrevendo a mais antiga quando cheia.
func (w *SlidingWindow) Add(s Sample) {
	if s.Timestamp.IsZero() {
		s.Timestamp = time.Now()
	}
	w.mu.Lock()
	w.buf[w.head] = s
	w.head = (w.head + 1) % w.capacity
	if w.count < w.capacity {
		w.count++
	}
	w.mu.Unlock()
}

// Reset limpa todas as amostras da janela.
func (w *SlidingWindow) Reset() {
	w.mu.Lock()
	w.head = 0
	w.count = 0
	w.mu.Unlock()
}

// Snapshot calcula perda, média, P95 e jitter RFC 3550 sobre as amostras atuais
// na ordem cronológica (da mais antiga para a mais recente).
func (w *SlidingWindow) Snapshot() Snapshot {
	w.mu.RLock()
	n := w.count
	if n == 0 {
		w.mu.RUnlock()
		return Snapshot{Loss: 100.0}
	}
	ordered := make([]Sample, n)
	start := 0
	if n == w.capacity {
		start = w.head
	}
	for i := 0; i < n; i++ {
		ordered[i] = w.buf[(start+i)%w.capacity]
	}
	w.mu.RUnlock()

	var received int
	var sumLat float64
	lats := make([]float64, 0, n)
	var jitter float64
	hasPrev := false
	var prevRTT float64

	for _, s := range ordered {
		if !s.OK {
			continue
		}
		received++
		sumLat += s.RTT
		lats = append(lats, s.RTT)
		if hasPrev {
			diff := math.Abs(s.RTT - prevRTT)
			// RFC 3550 Section 6.4.1: J(i) = J(i-1) + (|D(i-1,i)| - J(i-1)) / 16
			jitter += (diff - jitter) / 16.0
		}
		prevRTT = s.RTT
		hasPrev = true
	}

	loss := float64(n-received) / float64(n) * 100.0
	avgLat := 0.0
	p95 := 0.0
	if received > 0 {
		avgLat = sumLat / float64(received)
		p95 = Percentile(lats, 95)
	}

	return Snapshot{
		Sent:       n,
		Received:   received,
		Loss:       loss,
		AvgLatency: avgLat,
		P95Latency: p95,
		Jitter:     jitter,
		Latencies:  lats,
	}
}

// ComputeJitter calcula o jitter RFC 3550 sobre uma fatia de latências (em ms).
func ComputeJitter(lats []float64) float64 {
	if len(lats) < 2 {
		return 0.0
	}
	var jitter float64
	for i := 1; i < len(lats); i++ {
		diff := math.Abs(lats[i] - lats[i-1])
		jitter += (diff - jitter) / 16.0
	}
	return jitter
}

// Percentile calcula o percentil p (0..100) via nearest-rank.
func Percentile(vals []float64, p float64) float64 {
	if len(vals) == 0 {
		return 0.0
	}
	sorted := append([]float64(nil), vals...)
	sort.Float64s(sorted)
	if p <= 0 {
		return sorted[0]
	}
	if p >= 100 {
		return sorted[len(sorted)-1]
	}
	idx := int(math.Ceil((p/100.0)*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

// TargetMetrics representa as métricas consolidadas de um único alvo.
type TargetMetrics struct {
	Sent      int
	Received  int
	Loss      float64
	Latencies []float64
}

// AggregatedMetrics é o resultado consolidado de todos os alvos de um gateway.
type AggregatedMetrics struct {
	Loss          float64
	AvgLatency    float64
	P95Latency    float64
	Jitter        float64
	QuorumApplied bool
}

// QuorumAggregate consolida múltiplos alvos evitando falsos positivos quando um
// único alvo externo cai ou bloqueia ICMP:
//   - 1 alvo: usa diretamente o alvo.
//   - 2 alvos: se 1 está 100% fora e o outro está saudável (loss <= healthyLossLimit),
//     usa apenas o saudável (evita 50% de perda falsa por queda de um alvo externo).
//   - >= 3 alvos: se ao menos maioria (len/2 + 1) estiver saudável (loss <= healthyLossLimit),
//     agrega apenas os alvos saudáveis; caso contrário, agrega todos.
func QuorumAggregate(targets []TargetMetrics, healthyLossLimit float64) AggregatedMetrics {
	if len(targets) == 0 {
		return AggregatedMetrics{Loss: 100.0}
	}
	if healthyLossLimit <= 0 {
		healthyLossLimit = 20.0
	}

	selected := targets
	quorumApplied := false

	if len(targets) == 2 {
		t0Healthy := targets[0].Sent > 0 && targets[0].Loss <= healthyLossLimit
		t1Healthy := targets[1].Sent > 0 && targets[1].Loss <= healthyLossLimit
		t0Dead := targets[0].Sent == 0 || targets[0].Loss >= 100.0
		t1Dead := targets[1].Sent == 0 || targets[1].Loss >= 100.0

		if t0Healthy && t1Dead {
			selected = targets[:1]
			quorumApplied = true
		} else if t1Healthy && t0Dead {
			selected = targets[1:]
			quorumApplied = true
		}
	} else if len(targets) >= 3 {
		quorum := (len(targets) / 2) + 1
		healthy := make([]TargetMetrics, 0, len(targets))
		for _, t := range targets {
			if t.Sent > 0 && t.Loss <= healthyLossLimit {
				healthy = append(healthy, t)
			}
		}
		if len(healthy) >= quorum && len(healthy) < len(targets) {
			selected = healthy
			quorumApplied = true
		}
	}

	var totalSent, totalRecv int
	var allLats []float64
	for _, t := range selected {
		totalSent += t.Sent
		totalRecv += t.Received
		allLats = append(allLats, t.Latencies...)
	}

	loss := 100.0
	if totalSent > 0 {
		loss = float64(totalSent-totalRecv) / float64(totalSent) * 100.0
	}
	avgLat := 0.0
	if len(allLats) > 0 {
		var sum float64
		for _, v := range allLats {
			sum += v
		}
		avgLat = sum / float64(len(allLats))
	}

	return AggregatedMetrics{
		Loss:          loss,
		AvgLatency:    avgLat,
		P95Latency:    Percentile(allLats, 95),
		Jitter:        ComputeJitter(allLats),
		QuorumApplied: quorumApplied,
	}
}
