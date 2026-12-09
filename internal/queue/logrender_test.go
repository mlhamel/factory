package queue

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const renderTSMillis = 1765224900000

func renderTS(t *testing.T) string {
	t.Helper()
	return time.UnixMilli(renderTSMillis).Format("15:04:05")
}

// renderEvent formats a producer JSON line the way the drainer writes
// it, with the fixed test timestamp.
func renderEvent(typ, rest string) string {
	return fmt.Sprintf(`{"type":%q,"timestamp":%d%s}`, typ, renderTSMillis, rest)
}

func TestRenderLogEvent(t *testing.T) {
	stamp := renderTS(t)
	long := strings.Repeat("a", 120)
	wantLong := strings.Repeat("a", 99) + "…"
	cases := []struct {
		name string
		line string
		want string
	}{
		{
			name: "step start",
			line: `{"type":"step_start","timestamp":` + fmt.Sprint(renderTSMillis) + `,"sessionID":"ses_x","part":{"id":"part_1","type":"step_start"}}`,
			want: stamp + " INFO step start",
		},
		{
			name: "text",
			line: renderEvent("text", `,"sessionID":"ses_x","part":{"type":"text","text":"Reading the issue…"}`),
			want: stamp + " INFO Reading the issue…",
		},
		{
			name: "text multi-line keeps the lines, second one without a head",
			line: renderEvent("text", `,"part":{"type":"text","text":"Reading\nthe issue"}`),
			want: stamp + " INFO Reading\nthe issue",
		},
		{
			name: "tool use command hint",
			line: renderEvent("tool_use", `,"part":{"type":"tool_use","tool":"bash","id":"part_2","state":{"status":"completed","input":{"command":"make test","description":"Run tests"},"output":"ok 12 - suite","title":"Bash"}}`),
			want: stamp + " INFO bash command=make test",
		},
		{
			name: "tool use path hint",
			line: renderEvent("tool_use", `,"part":{"type":"tool_use","tool":"read","state":{"status":"pending","input":{"path":"/a/b.go","limit":10}}}`),
			want: stamp + " INFO read path=/a/b.go",
		},
		{
			name: "tool use without a hintable input",
			line: renderEvent("tool_use", `,"part":{"type":"tool_use","tool":"grep","state":{"status":"completed","input":{"pattern":"x"},"output":"none"}}`),
			want: stamp + " INFO grep",
		},
		{
			name: "tool use without a part",
			line: renderEvent("tool_use", ""),
			want: stamp + " INFO tool",
		},
		{
			name: "tool use error appends the output head and flips the level",
			line: renderEvent("tool_use", `,"part":{"type":"tool_use","tool":"bash","state":{"status":"error","input":{"command":"make test"},"output":"FAIL a.go:12\nboom"}}`),
			want: stamp + " ERROR bash command=make test err=FAIL a.go:12",
		},
		{
			name: "tool use error without output",
			line: renderEvent("tool_use", `,"part":{"type":"tool_use","tool":"bash","state":{"status":"error","input":{},"output":""}}`),
			want: stamp + " ERROR bash",
		},
		{
			name: "step finish totals",
			line: renderEvent("step_finish", `,"part":{"type":"step_finish","reason":"tool-calls","cost":0.042,"tokens":{"input":12000,"output":800,"reasoning":200,"cache":{"read":9000}}}`),
			want: stamp + " INFO step finish reason=tool-calls tokens=13000 cost=0.042",
		},
		{
			name: "step finish without tokens",
			line: renderEvent("step_finish", `,"part":{"type":"step_finish","reason":"stop","cost":0.5}`),
			want: stamp + " INFO step finish reason=stop cost=0.5",
		},
		{
			name: "background wait renders one line per job",
			line: renderEvent("background_wait", `,"jobs":[{"id":"job-1","kind":"factory","title":"run 41"},{"id":"job-2","kind":"shell","title":"make bench"}]`),
			want: stamp + " INFO job=factory:run 41\n" + stamp + " INFO job=shell:make bench",
		},
		{
			name: "background wait without jobs",
			line: renderEvent("background_wait", ""),
			want: stamp + " INFO background wait",
		},
		{
			name: "timestamp as a string of millis",
			line: `{"type":"text","timestamp":"` + fmt.Sprint(renderTSMillis) + `","part":{"type":"text","text":"hi"}}`,
			want: stamp + " INFO hi",
		},
		{
			name: "missing timestamp renders the blank stamp",
			line: `{"type":"step_start","part":{"type":"step_start"}}`,
			want: "--:--:-- INFO step start",
		},
		{
			name: "extra unknown fields and part id shape variance tolerated",
			line: renderEvent("text", `,"sessionID":"ses_x","extra":{"nested":true},"part":{"type":"text","partID":"p9","text":"hi"}`),
			want: stamp + " INFO hi",
		},
		{
			name: "over-long value truncated",
			line: renderEvent("tool_use", `,"part":{"type":"tool_use","tool":"bash","state":{"status":"completed","input":{"command":"`+long+`"}}}`),
			want: stamp + " INFO bash command=" + wantLong,
		},
		{
			name: "non-JSON passes through",
			line: "make: *** No rule to make target 'test'.  Stop.",
			want: "",
		},
		{
			name: "truncated JSON passes through",
			line: `{"type":"tool_use","timestamp":` + fmt.Sprint(renderTSMillis) + `,"part":{"tool":"bash`,
			want: "",
		},
		{
			name: "unknown type passes through",
			line: renderEvent("session_idle", ""),
			want: "",
		},
		{
			name: "tool echo without a top-level type passes through",
			line: `{"body":"ok 12 - passed"}`,
			want: "",
		},
		{
			name: "empty object passes through",
			line: `{}`,
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := renderLogEvent(tc.line)
			if ok != (tc.want != "") {
				t.Fatalf("ok=%v want %q (line %q)", ok, tc.want, tc.line)
			}
			if !ok {
				return
			}
			if got != tc.want {
				t.Fatalf("mismatch:\nwant: %q\ngot:  %q", tc.want, got)
			}
		})
	}
}
