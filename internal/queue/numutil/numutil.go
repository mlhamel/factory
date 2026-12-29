// Package numutil holds the tiny numeric helpers the progress bar,
// estimate model and stats rollups share (#1248), moved verbatim from
// internal/queue/live.go (Clamp01) and internal/queue/stats.go
// (StatsMedian) — no behavior change.
package numutil

import "sort"

// Clamp01 clamps v into [0, 1] so blended progress fractions stay in
// range.
func Clamp01(v float64) float64 {
	switch {
	case v < 0:
		return 0
	case v > 1:
		return 1
	}
	return v
}

// StatsMedian is the plain median — even counts average the two
// middles; statsP95 (still in queue's stats.go) is nearest-rank. Both
// report ok=false on empty input so callers render n/a / JSON null
// instead of a fake 0.
func StatsMedian(xs []float64) (float64, bool) {
	if len(xs) == 0 {
		return 0, false
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	mid := len(s) / 2
	if len(s)%2 == 1 {
		return s[mid], true
	}
	return (s[mid-1] + s[mid]) / 2, true
}
