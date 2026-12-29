package queue

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// renderLogEvent turns one producer JSON log line into a readable
// `HH:MM:SS LEVEL message (key=value …)` block (background_wait renders
// one such line per job). ok is false for anything that is not a known
// event — non-JSON lines, truncated JSON, and JSON without a known
// `type` (tool echoes like {"body":…}) — which the caller shows raw.
func renderLogEvent(line string) (string, bool) {
	var ev logEvent
	if err := json.Unmarshal([]byte(line), &ev); err != nil {
		return "", false
	}
	msgs, known := eventMessages(&ev)
	if !known {
		return "", false
	}
	stamp, level := eventStamp(&ev), eventLevel(&ev)
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, stamp+" "+level+" "+m)
	}
	return strings.Join(out, "\n"), true
}

// eventMessages renders the per-type message part: a step boundary, the
// agent text verbatim (multi-line stays multi-line), the tool with a
// command/path hint, the step-finish totals, or one `job=kind:title`
// per background job.
func eventMessages(ev *logEvent) ([]string, bool) {
	switch ev.Type {
	case "step_start":
		return []string{"step start"}, true
	case "text":
		return []string{ev.Part.Text}, true
	case "tool_use":
		return []string{toolMessage(ev)}, true
	case "step_finish":
		return []string{stepFinishMessage(ev)}, true
	case "background_wait":
		return jobMessages(ev), true
	}
	return nil, false
}

func toolMessage(ev *logEvent) string {
	name := ev.Part.Tool
	if name == "" {
		name = "tool"
	}
	msg := name
	if key, val, ok := toolInputHint(ev); ok {
		msg += " " + key + "=" + truncLogValue(oneLine(val))
	}
	if ev.Part.State != nil && ev.Part.State.Status == "error" {
		if head, _, _ := strings.Cut(ev.Part.State.Output, "\n"); head != "" {
			msg += " err=" + truncLogValue(oneLine(head))
		}
	}
	return msg
}

// toolInputHint picks the one key the renderer surfaces: `command` for
// shell tools, `path` for file tools; any other input shape renders
// the tool name alone.
func toolInputHint(ev *logEvent) (key, val string, ok bool) {
	if ev.Part.State == nil || len(ev.Part.State.Input) == 0 {
		return "", "", false
	}
	keys := map[string]any{}
	if json.Unmarshal(ev.Part.State.Input, &keys) != nil {
		return "", "", false
	}
	for _, k := range []string{"command", "path"} {
		if v, found := keys[k].(string); found && v != "" {
			return k, v, true
		}
	}
	return "", "", false
}

func stepFinishMessage(ev *logEvent) string {
	msg := "step finish reason=" + truncLogValue(oneLine(ev.Part.Reason))
	if t := ev.Part.Tokens; t != nil {
		sum := t.Input + t.Output + t.Reasoning
		msg += " tokens=" + strconv.FormatFloat(sum, 'f', -1, 64)
	}
	return msg + " cost=" + strconv.FormatFloat(ev.Part.Cost, 'f', -1, 64)
}

func jobMessages(ev *logEvent) []string {
	if len(ev.Jobs) == 0 {
		return []string{"background wait"}
	}
	msgs := make([]string, 0, len(ev.Jobs))
	for _, j := range ev.Jobs {
		kind, title := j.Kind, j.Title
		if kind == "" {
			kind = "job"
		}
		msgs = append(msgs, "job="+kind+":"+truncLogValue(oneLine(title)))
	}
	return msgs
}

// eventStamp formats the millisecond-epoch timestamp as local
// HH:MM:SS; a missing or unparseable one renders as `--:--:--`.
func eventStamp(ev *logEvent) string {
	switch t := ev.Timestamp.(type) {
	case float64:
		if t >= 0 {
			return time.UnixMilli(int64(t)).Format("15:04:05")
		}
	case string:
		if n, err := strconv.ParseInt(t, 10, 64); err == nil && n >= 0 {
			return time.UnixMilli(n).Format("15:04:05")
		}
	}
	return "--:--:--"
}

// eventLevel derives the level: no event carries one — a tool_use that
// ended in an error is ERROR, everything else is INFO.
func eventLevel(ev *logEvent) string {
	if ev.Type == "tool_use" && ev.Part.State != nil && ev.Part.State.Status == "error" {
		return "ERROR"
	}
	return "INFO"
}
