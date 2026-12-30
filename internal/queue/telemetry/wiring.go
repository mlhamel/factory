package telemetry

import (
	"github.com/mlhamel/factory/internal/queue/config"
	"github.com/mlhamel/factory/internal/queue/drainprompt"
	"github.com/mlhamel/factory/internal/queue/logfmt"
	"github.com/mlhamel/factory/internal/queue/numutil"
	"github.com/mlhamel/factory/internal/queue/team"
)

// Package telemetry holds the drainer's cost ledger and log-estimate
// model (#1186): the cost/estimate slice moved from internal/queue —
// the first tranche of the #1182 decomposition. The moved bodies spell
// the post-#1249 leaf homes through the type aliases, const redeclare
// and var aliases below (the teamwiring.go pattern), so the move stays
// byte-identical and behavior unchanged. Core keeps its call-site
// spellings in internal/queue/telemetrywiring.go.

type (
	Env           = config.Env
	logEvent      = logfmt.LogEvent
	logEventPart  = logfmt.LogEventPart
	toolPartState = logfmt.ToolPartState
	costRecord    = team.CostRecord
)

const (
	promptTemplate   = drainprompt.PromptTemplate
	maxLogValueRunes = logfmt.MaxLogValueRunes
)

var (
	oneLine       = logfmt.OneLine
	truncLogValue = logfmt.TruncLogValue
	statsMedian   = numutil.StatsMedian
	clamp01       = numutil.Clamp01
)
