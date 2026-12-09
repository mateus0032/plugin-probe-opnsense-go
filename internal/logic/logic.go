// Package logic implementa a lógica pura de seleção de gateway (EWMA,
// tolerância de jitter/degradação e classificação de status).
// Mantém paridade comportamental exata com probelink/logic.py.
package logic

import (
	"math"
	"sort"

	"github.com/mateus0032/probelink-opnsense-go/internal/config"
)

const (
	MargemPercentual = 10.0 // margem percentual mínima (10%) para troca por latência
	MinLatencyDiffMs = 10.0 // piso absoluto mínimo (10 ms) contra flapping em links próximos (ex: 3ms vs 4ms, 10ms vs 15ms)
)

// GatewayResult representa a medição suavizada de um gateway num ciclo.
type GatewayResult struct {
	Probe   config.GatewayProbe
	Loss    float64
	Latency float64
}

// CalculateEWMA calcula a Média Móvel Exponencial Ponderada.
func CalculateEWMA(current float64, previous *float64, alpha float64) float64 {
	if previous == nil {
		return current
	}
	return (current * alpha) + (*previous * (1.0 - alpha))
}

// IsWithinMargin verifica se `newVal` está dentro de `marginPercent`% de `current`.
func IsWithinMargin(current, newVal, marginPercent float64) bool {
	if current == 0 {
		return newVal == 0
	}
	diffPercent := math.Abs(newVal-current) / current * 100.0
	return diffPercent <= marginPercent
}

// PickBest seleciona o melhor gateway segundo a estratégia configurada.
// CRÍTICO: o primeiro elemento de `results` é SEMPRE o primário.
func PickBest(results []GatewayResult, strategy string, lossLimit, latLimit float64) *GatewayResult {
	if len(results) == 0 {
		return nil
	}

	primary := results[0]

	switch strategy {
	case "loss_only":
		if primary.Loss <= lossLimit {
			res := primary
			return &res
		}
		cp := append([]GatewayResult(nil), results...)
		sort.SliceStable(cp, func(i, j int) bool {
			return cp[i].Loss < cp[j].Loss
		})
		res := cp[0]
		return &res

	case "latency_only":
		if primary.Latency <= latLimit {
			res := primary
			return &res
		}
		cp := append([]GatewayResult(nil), results...)
		sort.SliceStable(cp, func(i, j int) bool {
			return cp[i].Latency < cp[j].Latency
		})
		res := cp[0]
		return &res

	case "loss_then_latency":
		// 1. Filtra gateways dentro do limite de perda (Loss <= lossLimit).
		var healthy []GatewayResult
		for _, r := range results {
			if r.Loss <= lossLimit {
				healthy = append(healthy, r)
			}
		}

		// Se nenhum está dentro do limite de perda, escolhe o de menor perda
		// (desempate por menor latência, preservando a ordem em empate exato).
		if len(healthy) == 0 {
			best := results[0]
			for _, cand := range results[1:] {
				if cand.Loss < best.Loss || (cand.Loss == best.Loss && cand.Latency < best.Latency) {
					best = cand
				}
			}
			res := best
			return &res
		}

		// 2. Entre os gateways dentro do limite de perda, encontra a menor latência
		// independente da ordem na lista.
		fastest := healthy[0]
		for _, cand := range healthy[1:] {
			if cand.Latency < fastest.Latency {
				fastest = cand
			}
		}

		// 3. Margem híbrida (10% + piso absoluto de 10 ms) sobre o mais rápido:
		// o primeiro gateway na ordem de prioridade cuja latência esteja dentro de
		// fastest.Latency + max(fastest.Latency * 10%, 10 ms) vence.
		// Evita flapping em links rápidos e próximos (3ms vs 4ms, 10ms vs 15ms)
		// e preserva a ordem de prioridade em empates ou variações irrelevantes.
		pctMargin := fastest.Latency * (MargemPercentual / 100.0)
		tolerance := math.Max(pctMargin, MinLatencyDiffMs)
		maxAllowedLat := fastest.Latency + tolerance
		for _, cand := range healthy {
			if cand.Latency <= maxAllowedLat {
				res := cand
				return &res
			}
		}

		res := fastest
		return &res

	default:
		cp := append([]GatewayResult(nil), results...)
		sort.SliceStable(cp, func(i, j int) bool {
			if cp[i].Loss != cp[j].Loss {
				return cp[i].Loss < cp[j].Loss
			}
			return cp[i].Latency < cp[j].Latency
		})
		res := cp[0]
		return &res
	}
}

// CalculateStatus classifica o status do gateway com base na perda.
func CalculateStatus(loss, lossThreshold float64) string {
	if loss < lossThreshold {
		return "online"
	}
	if loss < 100.0 {
		return "degraded"
	}
	return "offline"
}
