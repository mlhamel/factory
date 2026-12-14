package queue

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

const estimateQuietWindow = 15 * time.Minute

// stepEstimate is the live completion estimate for a working session.
// It has no file of its own: the drainer derives it host-side from the
// session log's todowrite milestones — the same stream it already
// tails. The agent's sandbox cannot write the queue log dir (the
// reason the old .estimate.json sidecar went stale), so nothing here
// asks the agent to write one.
type stepEstimate struct {
	Percent int    `json:"percent"`
	Step    string `json:"step"`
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
func estimateFromTodos(todos []trackerTodo) (stepEstimate, bool) {
	total := len(todos)
	if total == 0 {
		return stepEstimate{}, false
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
				label = truncLogValue(oneLine(td.Content))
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
	return stepEstimate{Percent: percent, Step: step}, true
}

// eventTime extracts a log line's millisecond-epoch timestamp the same
// way eventStamp renders it; zero when the line carries none.
func eventTime(ev *logEvent) time.Time {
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
// check. est/at/found carry the newest milestone across appends that
// contain none.
type estimateCacheEntry struct {
	offset int64
	est    stepEstimate
	at     time.Time
	found  bool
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

// readEstimate derives the live estimate for one session log. The
// freshness gate is the log's mtime — the same quiet-window signal the
// live watch attaches on; the percent comes from the newest todowrite
// milestone in the log, parsed incrementally per read. ok is false
// when the log is quiet, unreadable, or carries no tracker milestone —
// callers degrade to their checkbox/elapsed blend without noise.
func readEstimate(logFile string, now time.Time) (est stepEstimate, at time.Time, ok bool) {
	info, err := os.Stat(logFile)
	if err != nil || now.Sub(info.ModTime()) > estimateQuietWindow {
		return stepEstimate{}, time.Time{}, false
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
		entry.offset, entry.est, entry.at, entry.found = scanTrackerEvents(
			logFile, entry.offset, entry.est, entry.at, entry.found)
		estimateMu.Lock()
		estimateCache[key] = entry
		estimateMu.Unlock()
	}
	return entry.est, entry.at, entry.found
}

// scanTrackerEvents reads the log from offset, folding todowrite
// milestones into the carried estimate, and returns the resume offset.
// Only complete lines are consumed: a torn tail (writer mid-line)
// would fail to parse and be lost, so nothing past the last newline
// counts — the line is re-read whole on the next call, like tail().
func scanTrackerEvents(logFile string, offset int64, est stepEstimate, at time.Time, found bool) (int64, stepEstimate, time.Time, bool) {
	f, err := os.Open(logFile)
	if err != nil {
		return offset, est, at, found
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return offset, est, at, found
	}
	reader := bufio.NewReader(f)
	resume := offset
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
		resume += int64(len(line))
		if ev := parseToolUseLine(line); ev != nil {
			if todos := parseTrackerTodos(ev.Part.State.Input); todos != nil {
				if next, ok := estimateFromTodos(todos); ok {
					est, at, found = next, eventTime(ev), true
				} else {
					// an emptied plan clears the signal; a later
					// milestone re-establishes it
					est, at, found = stepEstimate{}, time.Time{}, false
				}
			}
		}
	}
	return resume, est, at, found
}

// parseToolUseLine decodes one log line and matches todowrite tool_use
// events with a state payload; nil for anything else.
func parseToolUseLine(line []byte) *logEvent {
	var ev logEvent
	if json.Unmarshal(line, &ev) != nil || ev.Type != "tool_use" {
		return nil
	}
	if !strings.EqualFold(ev.Part.Tool, "todowrite") || ev.Part.State == nil {
		return nil
	}
	return &ev
}

func estimateSegment(est stepEstimate) string {
	return fmt.Sprintf("~%d%% (estimate)", est.Percent)
}

func estimateAgo(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh", int(d.Hours()))
}

func estimateTailSegment(logFile string, now time.Time) string {
	est, at, ok := readEstimate(logFile, now)
	if !ok {
		return ""
	}
	seg := estimateSegment(est)
	if est.Step != "" {
		seg += " · " + est.Step
	}
	if !at.IsZero() {
		seg += " · updated " + estimateAgo(now.Sub(at)) + " ago"
	}
	return seg
}
