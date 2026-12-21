package queue

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
)

// costRecord is one JSONL line of the per-repo cost log (costs.jsonl
// at the queue state root, next to the session logs): a finished
// queue session's model, duration, outcome and best-effort token
// counts. SessionRun asks opencode for --format json and sums the
// step_finish usage events (mirroring eval/run.mjs); when the runner
// exposes no usable usage — free models, older output, a truncated
// transcript — the tokens stay nil.
//
// Outcomes:
//
//   - pass sessions: "pr", "needs-human", "timeout", "error", "stalled",
//     "interrupted" (written by the clean reap when it deletes a dead
//     session log that never recorded anything, #992)
//   - review-family sessions ("review", "conflicts", "ci"): "done",
//     "timeout", "error", "stalled"
type costRecord struct {
	Time      string  `json:"time"`
	Repo      string  `json:"repo"`
	Issue     string  `json:"issue"`
	Kind      string  `json:"kind"`
	Model     string  `json:"model"`
	TokensIn  *int64  `json:"tokens_in"`
	TokensOut *int64  `json:"tokens_out"`
	DurationS float64 `json:"duration_s"`
	Outcome   string  `json:"outcome"`
	Reason    string  `json:"reason,omitempty"`
}

// appendCost writes rec as one JSON line onto e.CostFile, creating
// the file and its parent dir on demand and never truncating.
func appendCost(e *Env, rec costRecord) error {
	if e == nil || e.CostFile == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(e.CostFile), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(e.CostFile, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o666)
	if err != nil {
		return err
	}
	defer f.Close()
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	_, err = f.Write(line)
	return err
}

// recordCost appends rec to the cost log, turning any failure into a
// say() warning: cost recording is best-effort and must never break a
// drain or review pass.
func recordCost(e *Env, rec costRecord, say func(string)) {
	if say == nil {
		say = func(string) {}
	}
	if err := appendCost(e, rec); err != nil {
		say(fmt.Sprintf("queue: WARNING cost log: %v\n", err))
	}
}

// costSeconds truncates a duration to milliseconds so the JSONL log
// stays readable.
func costSeconds(s float64) float64 {
	return math.Round(s*1000) / 1000
}
