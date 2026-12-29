package team

// Value types the team machinery shares slice-of-queue with: they were
// definitions of package queue until #1187 moved them here — same
// fields, same json tags, same behavior; queue keeps its call-site
// spellings through aliases. The record-shaped types carry json tags
// because their marshaled form is the wire payload; TrackerChildren
// has no tags — it is assembled in Go and never round-trips the wire.

// GhLabel is one row of a gh label listing.
type GhLabel struct {
	Name string `json:"name"`
}

// ReconSubIssue is one row of the sub_issues listing: the child's
// number, the state GitHub reports it in and the child's labels — the
// REST listing serves each row as a full issue object, and the labels
// are what let the parent see a #1108 gate.
type ReconSubIssue struct {
	Number int       `json:"number"`
	State  string    `json:"state"`
	Labels []GhLabel `json:"labels"`
}

// ReconComment is one row of an issue-comment listing; only the body
// matters — the sentinel scan runs on bodies alone.
type ReconComment struct {
	Body string `json:"body"`
}

// TrackerChildren carries the #1109 waiting-on-children counters a
// tracker row's suffix renders off — the one-level sub-issue page's
// totalCount and how many children closed — plus #1134's nodes slice:
// the page's children as scanned (number, title, state, body, labels),
// the raw material the team slice states map off. comments rides
// along: the tracker comment ledger the team detection scans.
type TrackerChildren struct {
	Closed   int
	Total    int
	Nodes    []GhSubState
	Comments []ReconComment
}

type GhSubState struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	State  string `json:"state"`
	Body   string `json:"body"`
	Labels struct {
		Nodes []GhLabel `json:"nodes"`
	} `json:"labels"`
}

// CostRecord is one JSONL line of the per-repo cost log (costs.jsonl
// at the queue state root, next to the session logs): a finished
// queue session's model, duration, outcome and best-effort token
// counts. SessionRun asks opencode for --format json and sums the
// step_finish usage events (mirroring eval/run.mjs); when the runner
// exposes no usable usage — free models, older output, a truncated
// transcript — the tokens stay nil.
//
// Run identity (#1198): ModelDigest and PromptDigest carry what a
// recorded run ran on, so any two records' model/prompt identity is
// comparable by reading the fields, not guessing. PromptDigest is
// stamped by appendCost on every record — the same 12-hex sha256 of
// the drain prompt template for all records of one binary — and a
// template edit mints a new value, which is the point. ModelDigest is
// the backend's model digest; no reliable source exists for the
// remote (ollama :cloud) models the drainer runs, so it stays empty
// until a source shows up — the field is carried anyway, exactly the
// eval/results convention (modelDigest: null, eval/README.md), so a
// future fill needs no reader change.
//
// Outcomes:
//
//   - pass sessions: "pr", "needs-human", "timeout", "error", "stalled",
//     "interrupted" (written by the clean reap when it deletes a dead
//     session log that never recorded anything, #992)
//   - review-family sessions ("review", "conflicts", "ci"): "done",
//     "timeout", "error", "stalled"
type CostRecord struct {
	Time         string  `json:"time"`
	Repo         string  `json:"repo"`
	Issue        string  `json:"issue"`
	Kind         string  `json:"kind"`
	Model        string  `json:"model"`
	ModelDigest  string  `json:"model_digest,omitempty"`
	PromptDigest string  `json:"prompt_digest,omitempty"`
	TokensIn     *int64  `json:"tokens_in"`
	TokensOut    *int64  `json:"tokens_out"`
	DurationS    float64 `json:"duration_s"`
	Outcome      string  `json:"outcome"`
	Reason       string  `json:"reason,omitempty"`
}
