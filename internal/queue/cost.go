package queue

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mlhamel/factory/internal/queue/opencodeconfig"
)

// costRecord is one JSONL line of the per-repo cost log (costs.jsonl
// at the queue state root, next to the session logs): a finished
// queue session's model, duration, outcome and best-effort token
// counts. SessionRun asks opencode for --format json and sums the
// step_finish usage events (mirroring eval/run.mjs); when the runner
// exposes no usable usage — free models, older output, a truncated
// transcript — the tokens stay nil.
//
// The per-run identity fields (issue #1198) make any two recorded
// runs comparable on model and prompt, all best-effort and empty when
// the turn never launched far enough to resolve them:
//
//   - model_id: the -m the session launched with; when no -m was
//     passed, the payload's opencode.json default model
//   - model_digest: short sha of the effective launch config (the
//     composed cloud config content when one rode OPENCODE_CONFIG_
//     CONTENT, otherwise the payload's opencode.json) + the -m value
//   - prompt_digest: short sha of the prompt family's TEMPLATE (the
//     {{PLACEHOLDER}} skeleton, not the rendered prompt — the
//     rendered body embeds the issue text and hashes differently
//     every issue)
//   - session_digest: short sha of the session transcript bytes
//   - payload_digest: short sha of the embedded opencodeconfig
//     payload (the skill/command home the session ran against)
//
// Outcomes:
//
//   - pass sessions: "pr", "needs-human", "timeout", "error", "stalled",
//     "interrupted" (written by the clean reap when it deletes a dead
//     session log that never recorded anything, #992)
//   - review-family sessions ("review", "conflicts", "ci"): "done",
//     "timeout", "error", "stalled"
type costRecord struct {
	Time          string  `json:"time"`
	Repo          string  `json:"repo"`
	Issue         string  `json:"issue"`
	Kind          string  `json:"kind"`
	Model         string  `json:"model"`
	ModelID       string  `json:"model_id,omitempty"`
	ModelDigest   string  `json:"model_digest,omitempty"`
	PromptDigest  string  `json:"prompt_digest,omitempty"`
	SessionDigest string  `json:"session_digest,omitempty"`
	PayloadDigest string  `json:"payload_digest,omitempty"`
	TokensIn      *int64  `json:"tokens_in"`
	TokensOut     *int64  `json:"tokens_out"`
	DurationS     float64 `json:"duration_s"`
	Outcome       string  `json:"outcome"`
	Reason        string  `json:"reason,omitempty"`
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

// digestHexLen is the width every recorded digest is truncated to:
// 12 hex chars (48 bits), enough to fingerprint config and prompt
// versions in the cost log without carrying full 64-char lines.
const digestHexLen = 12

// shortDigest finishes a sha256 into the recorded short hex.
func shortDigest(h hash.Hash) string {
	return hex.EncodeToString(h.Sum(nil))[:digestHexLen]
}

// bytesDigest is the short sha over one byte slice — the transcript
// digest's build (the same bytes extractSessionUsage reads).
func bytesDigest(data []byte) string {
	h := sha256.New()
	h.Write(data)
	return shortDigest(h)
}

// promptDigestOf hashes a prompt family's template — the raw const
// with its {{PLACEHOLDER}} holes — so any two runs of the family
// agree until the template itself is edited.
func promptDigestOf(template string) string {
	return bytesDigest([]byte(template))
}

// modelDigestOf hashes the effective launch config: the composed
// config-content bytes when the session ran on OPENCODE_CONFIG_
// CONTENT, otherwise the embedded payload's opencode.json, joined
// with the -m value behind a NUL so the boundary is unambiguous. A
// session that launched with no -m carries the empty model part —
// the config itself holds the default model it resolved.
func modelDigestOf(config []byte, model string) string {
	h := sha256.New()
	h.Write(config)
	h.Write([]byte{0})
	h.Write([]byte(model))
	return shortDigest(h)
}

// payloadRecordedDigest truncates the embedded opencodeconfig
// payload's whole-file-set digest to the recorded width: one value
// per binary until the skill/command home changes, identical under
// every sandbox and launch branch (#1198).
func payloadRecordedDigest() (string, error) {
	full, err := opencodeconfig.Digest()
	if err != nil {
		return "", err
	}
	return full[:digestHexLen], nil
}

// sessionIdentity resolves the launch-resolved identity a cost record
// carries (#1198): the -m the session launched with — the payload's
// default model when none rode argv — the model digest over the
// effective config bytes + NUL + that -m value, and the embedded
// payload's digest. configContent is non-nil only when the launch rode
// OPENCODE_CONFIG_CONTENT (the host cloud branch); every other launch
// — provider, plain -m, none — resolves against the payload's
// opencode.json. Best-effort like the token counts: an unreadable
// payload leaves the identity empty rather than failing a session
// that already ran.
func sessionIdentity(configContent []byte, model string) (modelID, modelDigest, payloadDigest string) {
	config, cfgErr := opencodeconfig.ConfigBytes()
	if cfgErr != nil {
		return "", "", ""
	}
	if configContent != nil {
		config = configContent
	}
	dig, err := payloadRecordedDigest()
	if err != nil {
		dig = ""
	}
	if model == "" {
		fallback, err := opencodeconfig.ConfiguredModel()
		if err == nil {
			modelID = fallback
		}
		return modelID, modelDigestOf(config, model), dig
	}
	modelID = model
	return modelID, modelDigestOf(config, model), dig
}

// costEntry is one costs.jsonl line as the readers see it: the shared
// lens view (stats, rollup) of the writer's costRecord. Issue keeps
// the raw JSON value — the writer serializes a string ("714"), older
// and hand-fed logs carry a bare number, and a typed int field would
// skip the writer's own output the way rollup's int-typed field used
// to (#1162). The nullable json.Number token/duration fields read
// either spelling; Reason feeds the drain-sentinel accounting (#942).
type costEntry struct {
	Time          string          `json:"time"`
	Repo          string          `json:"repo"`
	Issue         json.RawMessage `json:"issue"`
	Kind          string          `json:"kind"`
	Model         string          `json:"model"`
	ModelID       *string         `json:"model_id"`
	ModelDigest   *string         `json:"model_digest"`
	PromptDigest  *string         `json:"prompt_digest"`
	SessionDigest *string         `json:"session_digest"`
	PayloadDigest *string         `json:"payload_digest"`
	TokensIn      *json.Number    `json:"tokens_in"`
	TokensOut     *json.Number    `json:"tokens_out"`
	DurationS     *json.Number    `json:"duration_s"`
	Outcome       string          `json:"outcome"`
	Reason        string          `json:"reason"`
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
