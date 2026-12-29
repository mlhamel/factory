// Package team carries the team-mode machinery of the drainer: the
// scout episode that judges a teamplan draft, the tracker walk, the
// multi-agent expansion and the post-pass autopsy (#1187). It is a
// pure move of teamgate.go, teamexpand.go, teamautopsy.go and
// teamstatus.go out of package queue — every behavior unchanged — with
// the queue-facing seams carried by the function variables below:
// they sit nil by default and the queue wires them in its init, so the
// dependency stays one-way (queue → team).
package team

import "github.com/mlhamel/factory/internal/queue/config"

// Env is the drain environment. The team machinery sees the exact
// type the queue runs on: it is the config.Env alias.
type Env = config.Env

// Episode is the drain context ScoutEpisode runs in: the issue number
// and queue-issue log path it reports against, the session token
// counters the cost record carries and the episode duration, plus the
// say sink. The queue owns the real drain-task state; the narrow
// struct keeps the episode side free of it.
type Episode struct {
	Issue     string
	LogFile   string
	TokensIn  *int64
	TokensOut *int64
	Duration  float64
	Say       func(string)
}

// Seam to the queue's gh plumbing: the package never imports it.
var (
	// GhFatal runs one gh CLI call through the fatal-on-error helper.
	GhFatal func(e *Env, args ...string) (string, error)

	// GhApp runs one gh CLI call through the app-token helper (stdout
	// only; stderr attaches to the error — not the combined stream).
	GhApp func(e *Env, args ...string) (string, error)

	// RelabelIssue and RelabelIssueAdds rewrite an issue's labels,
	// replacing versus extending the set.
	RelabelIssue     func(e *Env, repo, n, add string, removes ...string) error
	RelabelIssueAdds func(e *Env, repo, n string, adds []string, removes ...string) error

	// ReconSubIssues lists an issue's sub_issues the way the recon
	// slice sees them; ReconNames reduces a label list to names.
	ReconSubIssues func(e *Env, repo string, number int) ([]ReconSubIssue, error)
	ReconNames     func(labels []GhLabel) []string

	// ParseBlockedBy reads the depends-on fence of a body.
	ParseBlockedBy func(body string) []int

	// AutopsyClamp folds a raw failure label onto the canonical
	// failure class name.
	AutopsyClamp func(s string) string

	// BlockIssue blocks an issue with a recorded reason.
	BlockIssue func(e *Env, repo, n, reason, note string) error

	// RecordCost appends one pass cost record.
	RecordCost func(e *Env, rec CostRecord, say func(string))
)
