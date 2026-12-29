package telemetry

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const EstimateQuietWindow = 15 * time.Minute

// StepEstimate is the live completion estimate for a working session.
// It has no file of its own: the drainer derives it host-side from the
// session log's todowrite milestones — the same stream it already
// tails. The agent's sandbox cannot write the queue log dir (the
// reason the old .estimate.json sidecar went stale), so nothing here
// asks the agent to write one.
//
// Percent is the point estimate (the interval's midpoint). Low/High
// bound it, Confidence grades how much state backs that midpoint, and
// EtaLow/EtaHigh (seconds) project the remaining comparable-session
// time when history can. Signals carries the raw per-signal values
// behind all of it.
type StepEstimate struct {
	Percent    int              `json:"percent"`
	Step       string           `json:"step"`
	Low        int              `json:"low"`
	High       int              `json:"high"`
	Confidence string           `json:"confidence"`
	EtaLow     float64          `json:"eta_low"`
	EtaHigh    float64          `json:"eta_high"`
	Signals    []estimateSignal `json:"signals,omitempty"`
}

type trackerTodo struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}

type trackerInput struct {
	Todos []trackerTodo `json:"todos"`
}

// parseTrackerTodos extracts the plan snapshot a todowrite invocation
// carries in its tool input: normally {"todos": [...]}; a bare [...]
// is tolerated for older producers. Anything else (and an empty plan)
// yields nil.
func parseTrackerTodos(input []byte) []trackerTodo {
	if len(input) == 0 {
		return nil
	}
	var obj trackerInput
	if json.Unmarshal(input, &obj) == nil && obj.Todos != nil {
		return obj.Todos
	}
	var bare []trackerTodo
	if json.Unmarshal(input, &bare) == nil && len(bare) > 0 {
		return bare
	}
	return nil
}

// estimateFromTodos folds one tracker snapshot into the estimate.
// Completed items count full, the in-progress item(s) count half: a
// started milestone is past its zero point, so the estimate moves when
// a step starts and again when it lands, not only on landing. The
// estimate is advisory display state — it never gates anything.
func estimateFromTodos(todos []trackerTodo) (StepEstimate, bool) {
	total := len(todos)
	if total == 0 {
		return StepEstimate{}, false
	}
	done, doing := 0, 0
	label := ""
	for _, td := range todos {
		switch td.Status {
		case "completed":
			done++
		case "in_progress":
			doing++
			if label == "" {
				label = TruncLogValue(OneLine(td.Content))
			}
		}
	}
	percent := int(math.Round(100 * (float64(done) + 0.5*float64(doing)) / float64(total)))
	if percent > 100 {
		percent = 100
	}
	step := fmt.Sprintf("%d/%d", done, total)
	if label != "" {
		step += " — " + label
	}
	return StepEstimate{Percent: percent, Step: step}, true
}

// EventTime extracts a log line's millisecond-epoch timestamp the same
// way eventStamp renders it; zero when the line carries none.
func EventTime(ev *LogEvent) time.Time {
	switch t := ev.Timestamp.(type) {
	case float64:
		if t >= 0 {
			return time.UnixMilli(int64(t))
		}
	case string:
		if n, err := strconv.ParseInt(t, 10, 64); err == nil && n >= 0 {
			return time.UnixMilli(n)
		}
	}
	return time.Time{}
}

// estimateCacheEntry remembers where tracking stopped on one log so
// re-deriving the estimate reads only bytes appended since the last
// check. It folds the raw state the model rebuilds from — the newest
// plan, its stamps, the churn count — rather than a finished estimate,
// so the point estimate can age (and, deliberately, move down) between
// appends without a rescan.
type estimateCacheEntry struct {
	offset   int64
	todos    []trackerTodo
	at       time.Time // newest plan stamp (the estimate's "as of")
	stepAt   time.Time // newest plan stamp carrying an in-progress todo
	started  time.Time // first todowrite stamp — the session anchor
	churn    int       // todowrites since the done count last advanced
	prevDone int       // done count of the previously folded plan
	found    bool
}

var (
	estimateMu    sync.Mutex
	estimateCache = map[string]estimateCacheEntry{}
)

// resetEstimateCache drops the per-log scan state; tests use it so the
// global cache never leaks between cases.
func resetEstimateCache() {
	estimateMu.Lock()
	defer estimateMu.Unlock()
	estimateCache = map[string]estimateCacheEntry{}
}

// ReadEstimate derives the live estimate for one session log. The
// freshness gate is the log's mtime — the same quiet-window signal the
// live watch attaches on; the state comes from the newest todowrite
// milestones in the log, parsed incrementally per read, and the
// estimate itself is rebuilt from that state on every call so an
// in-progress step ages (and the interval moves) between appends. ok
// is false when the log is quiet, unreadable, or carries no tracker
// milestone — callers degrade to their checkbox/elapsed blend without
// noise.
func ReadEstimate(logFile string, now time.Time) (est StepEstimate, at time.Time, ok bool) {
	info, err := os.Stat(logFile)
	if err != nil || now.Sub(info.ModTime()) > EstimateQuietWindow {
		return StepEstimate{}, time.Time{}, false
	}
	key := filepath.Clean(logFile)
	estimateMu.Lock()
	entry := estimateCache[key]
	estimateMu.Unlock()
	if info.Size() < entry.offset {
		// the log was replaced (a fresh session reused the path) —
		// start the scan over
		entry = estimateCacheEntry{}
	}
	if info.Size() > entry.offset {
		entry = scanTrackerEvents(logFile, entry)
		estimateMu.Lock()
		estimateCache[key] = entry
		estimateMu.Unlock()
	}
	// The default read carries no cost history or milestones — those
	// are wired in by callers that want the sharper model, and the
	// tracker half is the same.
	est, ok = estimateFromState(estimateModelInputs{
		Todos:   entry.todos,
		Now:     now,
		StepAt:  entry.stepAt,
		Started: entry.started,
		Churn:   entry.churn,
	})
	if !ok {
		return StepEstimate{}, time.Time{}, false
	}
	return est, entry.at, true
}

// scanTrackerEvents reads the log from the entry's offset, folding
// todowrite plan snapshots into the entry's raw state, and returns the
// updated entry. Only complete lines are consumed: a torn tail (writer
// mid-line) would fail to parse and be lost, so nothing past the last
// newline counts — the line is re-read whole on the next call, like
// tail().
func scanTrackerEvents(logFile string, entry estimateCacheEntry) estimateCacheEntry {
	f, err := os.Open(logFile)
	if err != nil {
		return entry
	}
	defer f.Close()
	if _, err := f.Seek(entry.offset, io.SeekStart); err != nil {
		return entry
	}
	reader := bufio.NewReader(f)
	for {
		line, rerr := reader.ReadBytes('\n')
		if rerr != nil && rerr != io.EOF {
			break
		}
		if rerr == io.EOF {
			if len(line) == 0 {
				break // exact EOF — nothing pending
			}
			// torn tail: not consumed
			break
		}
		entry.offset += int64(len(line))
		if ev := parseToolUseLine(line); ev != nil {
			if ts := EventTime(ev); !ts.IsZero() && entry.started.IsZero() {
				entry.started = ts // session anchor: first todowrite
			}
			if todos := parseTrackerTodos(ev.Part.State.Input); todos != nil {
				entry = foldTrackerPlan(entry, todos, EventTime(ev))
			}
		}
	}
	return entry
}

// foldTrackerPlan applies one plan snapshot to the entry's raw state:
// the plan, its stamps, and the churn count (todowrites since the done
// count last advanced — the first tracked plan counts zero; an
// advancing done count resets it; anything else is rework). An emptied
// plan clears the signal; a later milestone re-establishes it.
func foldTrackerPlan(entry estimateCacheEntry, todos []trackerTodo, ts time.Time) estimateCacheEntry {
	if len(todos) == 0 {
		entry.todos, entry.at, entry.stepAt, entry.found = nil, time.Time{}, time.Time{}, false
		entry.churn, entry.prevDone = 0, 0
		return entry
	}
	done := 0
	for _, td := range todos {
		if td.Status == "completed" {
			done++
		}
	}
	switch {
	case len(entry.todos) == 0:
		entry.churn = 0
	case done > entry.prevDone:
		entry.churn = 0
	default:
		entry.churn++
	}
	entry.prevDone = done
	entry.todos = todos
	entry.at, entry.found = ts, true
	for _, td := range todos {
		if td.Status == "in_progress" {
			entry.stepAt = ts
			break
		}
	}
	return entry
}

// parseToolUseLine decodes one log line and matches todowrite tool_use
// events with a state payload; nil for anything else.
func parseToolUseLine(line []byte) *LogEvent {
	var ev LogEvent
	if json.Unmarshal(line, &ev) != nil || ev.Type != "tool_use" {
		return nil
	}
	if !strings.EqualFold(ev.Part.Tool, "todowrite") || ev.Part.State == nil {
		return nil
	}
	return &ev
}

func estimateSegment(est StepEstimate) string {
	return fmt.Sprintf("~%d%% (estimate)", est.Percent)
}

func EstimateAgo(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh", int(d.Hours()))
}

func estimateTailSegment(logFile string, now time.Time) string {
	est, at, ok := ReadEstimate(logFile, now)
	if !ok {
		return ""
	}
	seg := estimateSegment(est)
	if est.Step != "" {
		seg += " · " + est.Step
	}
	if !at.IsZero() {
		seg += " · updated " + EstimateAgo(now.Sub(at)) + " ago"
	}
	return seg
}

// OrDash renders an empty string as "-" — the placeholder spelled for
// an unknown field in the estimate tables.
func OrDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}
