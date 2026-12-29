package queue

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// costRecord is one JSONL line of the per-repo cost log (costs.jsonl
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
type costRecord struct {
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

// costPromptDigest resolves the prompt-version digest stamped on every
// cost record: the first 12 hex chars of the sha256 over the drain
// prompt template the binary embeds. sync.OnceValue pins it to one
// computation — the template is a compile-time const, so the digest is
// constant per binary and any two records carry comparable values.
var costPromptDigest = sync.OnceValue(func() string {
	sum := sha256.Sum256([]byte(promptTemplate))
	return hex.EncodeToString(sum[:6])
})

// appendCost writes rec as one JSON line onto e.CostFile, creating
// the file and its parent dir on demand and never truncating. It is
// the single write funnel for the cost log, which is why the
// prompt-version stamp happens here: sentinel, pass, review-family
// and clean-reap records all carry the identity without any call-site
// remembering to set it.
func appendCost(e *Env, rec costRecord) error {
	if e == nil || e.CostFile == "" {
		return nil
	}
	if rec.PromptDigest == "" {
		rec.PromptDigest = costPromptDigest()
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

// costEntry is one costs.jsonl line as the readers see it: the shared
// lens view (stats, rollup) of the writer's costRecord. Issue keeps
// the raw JSON value — the writer serializes a string ("714"), older
// and hand-fed logs carry a bare number, and a typed int field would
// skip the writer's own output the way rollup's int-typed field used
// to (#1162). The nullable json.Number token/duration fields read
// either spelling; Reason feeds the drain-sentinel accounting (#942).
// The digest fields read empty on pre-#1198 lines — old logs surface
// as "no identity on record", never as an error.
type costEntry struct {
	Time         string          `json:"time"`
	Repo         string          `json:"repo"`
	Issue        json.RawMessage `json:"issue"`
	Kind         string          `json:"kind"`
	Model        string          `json:"model"`
	ModelDigest  string          `json:"model_digest"`
	PromptDigest string          `json:"prompt_digest"`
	TokensIn     *json.Number    `json:"tokens_in"`
	TokensOut    *json.Number    `json:"tokens_out"`
	DurationS    *json.Number    `json:"duration_s"`
	Outcome      string          `json:"outcome"`
	Reason       string          `json:"reason"`
}

// readCostEntries is the shared costs.jsonl reader: one costEntry per
// non-blank line, malformed lines skipped and counted — never dropped
// silently, the callers report the count — undated lines keep flowing
// to the caller's window logic, and a missing file is an empty log,
// not an error. read counts the non-blank lines the reader attempted.
func readCostEntries(path string) ([]costEntry, int, int, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, 0, 0, nil
	}
	if err != nil {
		return nil, 0, 0, err
	}
	var entries []costEntry
	read, skipped := 0, 0
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		read++
		var en costEntry
		if json.Unmarshal([]byte(line), &en) != nil {
			skipped++
			continue
		}
		entries = append(entries, en)
	}
	return entries, read, skipped, nil
}

// costIssueText flattens the raw JSON issue value to plain text: a
// JSON string unquotes to its content, a bare number (or any other
// JSON shape) passes through its raw text, null and absent flatten to
// "". The lens renderings (statsIssueLabel, costIssueNumber) build on
// it so the string form the writer emits and the numeric form legacy
// logs carry decode through one path.
func costIssueText(raw json.RawMessage) string {
	txt := strings.TrimSpace(string(raw))
	if txt == "" || txt == "null" {
		return ""
	}
	if s, err := strconv.Unquote(txt); err == nil {
		return strings.TrimSpace(s)
	}
	return txt
}

// costIssueNumber flattens the raw issue to its number: a bare number
// or a JSON string of digits decodes, anything else is 0 — the lens'
// "no issue" for grouping and labels.
func costIssueNumber(raw json.RawMessage) int64 {
	txt := strings.TrimSpace(costIssueText(raw))
	n, err := strconv.ParseInt(txt, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}
