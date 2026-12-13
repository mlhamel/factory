package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Stall detection (issue #760). Evidence from #746: a session claimed
// and worked productively, then the model provider stopped responding
// — a ~53-minute gap between one `step_finish` and the next
// `step_start` in the JSONL transcript, wrapped in transport retries
// — and the drainer burned the full 3600s session timeout before
// anything reacted. The watcher here tails the same transcript the
// runner writes and kills the session early when meaningful activity
// stops: a window with no known event resets is a stall. Chatter is
// not progress — transport retries, transport-error tool parts and
// anything the log renderer does not treat as a known event type leave
// the window alone — and a tool part still in flight is protected
// (a long test suite is not a provider hang), with the session timeout
// as the backstop for both.
//
// SessionRun reports a watcher kill as SessionStalledRC, distinct from
// the 124 timeout convention; the drain requeues the issue with the
// stall named until stall_max_attempts is reached, and salvageSlot
// commits and pushes whatever work the killed session left behind.
const SessionStalledRC = 125

// stallSecondsDefault is the stall window when QUEUE_STALL_SECONDS is
// unset: 15 minutes, well under the 3600s session timeout it fronts.
const stallSecondsDefault = 900

const (
	stallPollMax = 15 * time.Second
	stallPollMin = 200 * time.Millisecond
)

// stallPollInterval is how often the watcher re-tails the transcript:
// a fifth of the window, clamped so short windows never busy-loop and
// long ones never sleep past their own horizon.
func stallPollInterval(window time.Duration) time.Duration {
	poll := window / 5
	switch {
	case poll > stallPollMax:
		return stallPollMax
	case poll < stallPollMin:
		return stallPollMin
	}
	return poll
}

// StallVerdict is the shared stall reason line — the verdict the claim
// comment, the cost ledger reason and the drain log all carry. Callers
// append " — see <log>".
func StallVerdict(e *Env) string {
	secs := e.stallSeconds()
	label := fmt.Sprintf("%ds", secs)
	if secs >= 60 && secs%60 == 0 {
		label = fmt.Sprintf("%dm", secs/60)
	}
	return fmt.Sprintf("stalled: no session-log activity for %s (provider transport suspected)", label)
}

// stallEvent classifies one parsed JSONL log line. A `reset` result is
// meaningful activity — the stall window restarts. A `blocked` result
// is a tool part still in flight — the watcher must not fire, because
// a slow test suite is not a provider hang. Everything else leaves
// both flags unset: transport retries and transport-error tool parts
// (the #746 burn) are chatter, and no line at all is, a fortiori, not
// progress either.
func stallEvent(ev *logEvent) (reset, blocked bool) {
	switch ev.Type {
	case "step_start", "text", "step_finish", "background_wait":
		return true, false
	case "tool_use":
		status := ""
		if ev.Part.State != nil {
			status = ev.Part.State.Status
		}
		switch status {
		case "completed":
			return true, false
		case "error":
			return false, false
		default: // pending, running, or a part with no state yet
			return false, true
		}
	}
	return false, false
}

// stallWatcher is the per-session stall detector: a goroutine that
// tails the JSONL transcript and, once a window passes with no
// meaningful activity and no tool in flight, reports Fired() and
// cancels the run context.
type stallWatcher struct {
	fired atomic.Bool
	done  chan struct{}
}

// Fired reports whether this watcher killed the session. Always false
// for a nil watcher, so call sites run unchanged when the feature is
// stubbed out.
func (w *stallWatcher) Fired() bool {
	return w != nil && w.fired.Load()
}

// startStallWatcher tails logFile (the same transcript the runner
// appends every event to, and the one the docker script creates inside
// the mount seconds into the run) for the given window. The watcher
// stops when ctx is done; onFire — in practice the run context's
// cancel — is invoked exactly once, the first time the window expires
// quietly.
func startStallWatcher(ctx context.Context, logFile string, window time.Duration, onFire func()) *stallWatcher {
	w := &stallWatcher{done: make(chan struct{})}
	go w.watch(ctx, logFile, window, onFire)
	return w
}

func (w *stallWatcher) fire(onFire func()) {
	if !w.fired.CompareAndSwap(false, true) {
		return
	}
	if onFire != nil {
		onFire()
	}
}

// watch is the tail loop. offset tracks how much of the transcript has
// been consumed; only complete JSONL lines are classified, a trailing
// partial line is carried over to the next poll. A missing file just
// waits (the docker script creates it late); a vanished or shrunken
// file restarts the baseline. A window that passes with no reset —
// and no pending tool part — fires the kill.
func (w *stallWatcher) watch(ctx context.Context, logFile string, window time.Duration, onFire func()) {
	defer close(w.done)
	poll := stallPollInterval(window)
	timer := time.NewTimer(poll)
	defer timer.Stop()
	var (
		offset   int64     = -1 // transcript not seen yet
		rest     []byte         // incomplete trailing JSONL line
		lastGood time.Time      // last meaningful activity
		inFlight bool           // a tool part is pending — do not fire
	)
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		info, err := os.Stat(logFile)
		if err != nil || !info.Mode().IsRegular() {
			// The docker script creates the transcript seconds
			// into the run; until it exists there is nothing to
			// tail and the session timeout stays the backstop.
			timer.Reset(poll)
			continue
		}
		if offset < 0 || info.Size() < offset {
			// First sighting, or the file went backwards (the run
			// restarted it): the baseline is now.
			offset, rest, inFlight = 0, nil, false
			lastGood = time.Now()
		}
		if info.Size() == offset {
			if !inFlight && time.Since(lastGood) >= window {
				w.fire(onFire)
				return
			}
			timer.Reset(poll)
			continue
		}
		chunk, readErr := readTailFrom(logFile, offset)
		if readErr != nil || len(chunk) == 0 {
			timer.Reset(poll)
			continue
		}
		offset += int64(len(chunk))
		sawGood := false
		buf := append(rest, chunk...)
		rest = nil
		for {
			line, leftover, ok := splitTailLine(buf)
			if !ok {
				// The buffer ends mid-line: carry it over and
				// keep waiting for the rest (a poll that adds
				// nothing re-tails from offset, so the carried
				// bytes are never re-classified twice).
				rest = leftover
				break
			}
			buf = leftover
			var ev logEvent
			if json.Unmarshal(line, &ev) == nil {
				reset, blocked := stallEvent(&ev)
				if blocked {
					inFlight = true
				}
				if reset {
					sawGood = true
					inFlight = false
				}
			}
		}
		if sawGood {
			lastGood = time.Now()
		}
		if !inFlight && time.Since(lastGood) >= window {
			w.fire(onFire)
			return
		}
		timer.Reset(poll)
	}
}

// readTailFrom reads the transcript from an offset to its current end,
// whatever the next poll adds on top.
func readTailFrom(logFile string, offset int64) ([]byte, error) {
	f, err := os.Open(logFile)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	return io.ReadAll(f)
}

// splitTailLine peels one complete JSONL line off the front of the
// buffer. The second result is whatever is left — including a
// same-length empty leftover when the buffer held no newline yet (the
// carry case: keep waiting for the rest of the line).
func splitTailLine(buf []byte) (line, leftover []byte, ok bool) {
	i := indexByteIn(buf, '\n')
	if i < 0 {
		return nil, buf, false
	}
	return buf[:i], buf[i+1:], true
}

func indexByteIn(buf []byte, b byte) int {
	for i := range buf {
		if buf[i] == b {
			return i
		}
	}
	return -1
}

// stallAttemptsKey namespaces the stall retry count inside the shared
// state file (e.ConflictsStateFile): "stall:<n>", where the conflicts
// GC only ever collects "<pr>#:…" keys, so a stall count survives the
// GC untouched, and review tasks never write stall keys.
func stallAttemptsKey(n string) string {
	return "stall:" + n
}

// stallAttempts reads how many stalled kills one issue has already
// burned. A missing, unreadable or unparseable record counts as none:
// the cap then simply starts over, never blocks a first retry.
func stallAttempts(e *Env, n string) int {
	cur, err := strconv.Atoi(strings.TrimSpace(reviewWatermark(e.ConflictsStateFile, stallAttemptsKey(n))))
	if err != nil || cur < 0 {
		return 0
	}
	return cur
}

// stallAttemptsAdvance bumps the stall retry count and returns the new
// value. ok is false when the state file could not be written — the
// caller treats that as over-cap, fail-closed: an untrackable stall
// must not be allowed to requeue forever.
func stallAttemptsAdvance(e *Env, n string) (count int, ok bool) {
	count = stallAttempts(e, n) + 1
	if err := reviewAdvance(e.ConflictsStateFile, stallAttemptsKey(n), strconv.Itoa(count)); err != nil {
		return count, false
	}
	return count, true
}

// stallAttemptsDrop forgets the count: on any non-stall ending the
// issue's runs start over with the full retry grace.
func stallAttemptsDrop(e *Env, n string) {
	dropWatermarkKey(e.ConflictsStateFile, stallAttemptsKey(n))
}

func dropWatermarkKey(path, key string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	drop := regexp.MustCompile(`(?m)^  "` + regexp.QuoteMeta(key) + `": "[^"]*",\n`)
	cleaned := drop.ReplaceAll(data, nil)
	if string(cleaned) == string(data) {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp.*")
	if err != nil {
		return
	}
	if _, err := tmp.Write(cleaned); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
	}
}
