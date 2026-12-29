// Package telemetry carries the drainer's telemetry: the cost ledger
// (cost.go, pricing.go, consume.go), the stats surfaces (stats.go,
// rollup.go), the ETA machinery (estimate.go, estimate_backtest.go,
// estimate_model.go) and the unproductive-pass tally with its autopsy
// (#1186). It is a pure move out of package queue — every behavior
// unchanged — with the queue-facing seams carried by the function
// variables in seam.go: they sit nil by default and the queue wires
// them in its init, so the dependency stays one-way (queue →
// telemetry).
package telemetry
