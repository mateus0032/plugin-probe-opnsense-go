// Package logic implementa a lógica pura de seleção de gateway (EWMA,
// tolerância de jitter/degradação e classificação de status).
// Mantém paridade comportamental exata com probelink/logic.py.
package logic

import (
	"math"
	"sort"

	"github.com/mateus0032/probelink-opnsense-go/internal/config"
)

const MargemPercentual = 10.0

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
		best := primary
		for _, cand := range results[1:] {
			// 1. Avaliação de perda de pacotes (prioridade máxima)
			if best.Loss <= lossLimit && cand.Loss > lossLimit {
				continue
			}
			if cand.Loss <= lossLimit && best.Loss > lossLimit {
				best = cand
				continue
			}
			if best.Loss > lossLimit && cand.Loss > lossLimit {
				if cand.Loss < best.Loss {
					best = cand
				}
				continue
			}

			// 2. Avaliação de latência (ambos abaixo do limite de perda)
			if best.Latency <= latLimit && cand.Latency <= latLimit {
				continue
			}

			degradedThreshold := latLimit * 1.10
			bestDegraded := best.Latency > degradedThreshold
			candDegraded := cand.Latency > degradedThreshold

			if bestDegraded && !candDegraded {
				best = cand
				continue
			}

			// 3. Ambos degradados (> 10%)
			if bestDegraded && candDegraded {
				minLat := math.Min(best.Latency, cand.Latency)
				if minLat > 0 {
					diffPercent := math.Abs(best.Latency-cand.Latency) / minLat
					if diffPercent > 0.05 && cand.Latency < best.Latency {
						best = cand
					}
				}
				continue
			}
		}
		res := best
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
