package telemetry

import (
	"github.com/mlhamel/factory/internal/queue/config"
	"github.com/mlhamel/factory/internal/queue/team"
)

// Env is the drain environment. The telemetry machinery sees the
// exact type the queue runs on: it is the config.Env alias.
type Env = config.Env

// costRecord is one appended costs.jsonl entry: the team.CostRecord
// alias, kept under the queue's historical spelling so the moved
// files read unchanged.
type costRecord = team.CostRecord

// DieError is the queue's fatal-exit error: the config.DieError alias,
// kept under the queue's historical spelling.
type DieError = config.DieError

// ReconSubIssue is one gh sub-issue row: the team.ReconSubIssue alias,
// kept under the queue's historical spelling so the moved files read
// unchanged.
type ReconSubIssue = team.ReconSubIssue
