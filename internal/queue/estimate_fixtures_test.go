package queue

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

// The tracker-plan fixtures shared by core tests live here since
// #1186 moved the estimator (and estimate_test.go, their original
// home) to internal/queue/telemetry: claimcomment, progress, live,
// logs and the estimate backtests still build these producer shapes,
// and cross-package test scope is not a thing — so these are the
// byte-identical pre-move definitions (telemetry keeps its own copies
// for its tests; neither side imports the other).

// todo builds one tracker plan item.
func todo(content, status string) trackerTodo {
	return trackerTodo{Content: content, Status: status}
}

// plan builds a tracker snapshot with done completed items, doing
// in-progress items (labeled with label) and the rest pending.
func plan(done, doing int, label string, total int) []trackerTodo {
	todos := make([]trackerTodo, 0, total)
	for i := 0; i < total; i++ {
		switch {
		case i < done:
			todos = append(todos, todo("done step", "completed"))
		case i < done+doing:
			todos = append(todos, todo(label, "in_progress"))
		default:
			todos = append(todos, todo("pending step", "pending"))
		}
	}
	return todos
}

// todowriteLine renders the producer-shaped JSONL event a todowrite
// invocation logs: a tool_use part whose state.input carries the plan.
func todowriteLine(t *testing.T, at time.Time, todos []trackerTodo) string {
	t.Helper()
	input, err := json.Marshal(trackerInput{Todos: todos})
	if err != nil {
		t.Fatal(err)
	}
	line, err := json.Marshal(logEvent{
		Type:      "tool_use",
		Timestamp: float64(at.UnixMilli()),
		Part: logEventPart{
			Tool:  "todowrite",
			State: &toolPartState{Status: "running", Input: input},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(line)
}

// appendLogBytes appends raw bytes to a session log (no newline added,
// no mtime touched) — the way a producer writing mid-line behaves.
func appendLogBytes(t *testing.T, logFile, chunk string) {
	t.Helper()
	f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(chunk); err != nil {
		t.Fatal(err)
	}
}

// appendTodowriteAt appends one todowrite milestone event dated at (the
// event timestamp AND the log mtime, both feed the estimate: the stamp
// the "updated Nm ago" clause reads, the mtime the freshness gate
// reads) and carries the plan snapshot todos. A nil todos marshals as
// {"todos":null} — the no-signal shape.
func appendTodowriteAt(t *testing.T, logFile string, at time.Time, todos []trackerTodo) {
	t.Helper()
	line := todowriteLine(t, at, todos)
	appendLogBytes(t, logFile, line+"\n")
	if err := os.Chtimes(logFile, at, at); err != nil {
		t.Fatal(err)
	}
}

// appendTodowrite appends a milestone dated to the current wall clock.
func appendTodowrite(t *testing.T, logFile string, todos []trackerTodo) {
	t.Helper()
	appendTodowriteAt(t, logFile, time.Now(), todos)
}

// costRow builds one comparable cost-history record: same repo, a
// pass-kind session that shipped its PR, one duration.
func costRow(repo, issue string, dur float64) costRecord {
	return costRecord{Repo: repo, Issue: issue, Kind: "pass", Outcome: "pr", DurationS: dur}
}
