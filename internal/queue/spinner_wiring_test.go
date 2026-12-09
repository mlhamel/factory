package queue

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mlhamel/factory/internal/spinner"
)

// spinProbe pins the spinner's TTY gate to a fixed answer so the queue
// tests decide whether the wired spinners are live — the factory's own
// test stderr is not a TTY, so without this the gate would silently
// hide every frame byte.
func spinProbe(t *testing.T, live bool) {
	t.Helper()
	old := spinner.Probe
	spinner.Probe = func(io.Writer) bool { return live }
	t.Cleanup(func() { spinner.Probe = old })
	t.Setenv("NO_COLOR", "")
}

// spinSink captures every spinner byte — frames, erases, everything —
// and restores the process sink on cleanup.
func spinSink(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	t.Cleanup(spinner.SetSink(buf))
	return buf
}

// hasFrameByte reports whether s contains any Braille-block rune: the
// spinner frames are the only Braille the queue ever writes, so the
// no-frames pins key on the block, not on the current frame list.
func hasFrameByte(s string) bool {
	for _, r := range s {
		if r >= '\u2800' && r <= '\u28ff' {
			return true
		}
	}
	return false
}

// hasFrameControl reports whether s contains any carriage return — the
// spinner's erase/draw protocol is the only \r writer on the wired
// paths.
func hasFrameControl(s string) bool {
	return strings.Contains(s, "\r")
}

// stampRe matches the drainer's per-tick timestamp stamp (for example
// 20261208-195410) that the identity pin must neutralize: two runs a
// second apart legitimately stamp their scratch paths differently.
var stampRe = regexp.MustCompile(`[0-9]{8}-[0-9]{6}`)

// The issue's pin on the log-capture path: with the spinner live during
// a full respond --once tick (a review session launches and writes its
// session log), no frame byte reaches the session logs, the captured
// stub logs, or the visible output — while the sink (stderr stand-in)
// proves the spinner actually drew.
func TestRespondTickSpinnerNeverReachesLogsOrProgress(t *testing.T) {
	e, data := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	spinProbe(t, true)
	sink := spinSink(t)
	progress := &bytes.Buffer{}
	e.Progress = progress

	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	reviewSessionRan(t, e)
	if !hasFrameByte(sink.String()) {
		t.Fatalf("the live spinner never drew — the no-frames pin is vacuous:\n%q", sink.String())
	}
	for _, log := range stubLogsUnder(t, e.LogDir) {
		if hasFrameByte(log) || hasFrameControl(log) {
			t.Fatalf("spinner bytes reached a log file:\n%q", log)
		}
	}
	for _, name := range map[string]string{"builder output": out, "progress": progress.String()} {
		if hasFrameByte(name) || hasFrameControl(name) {
			t.Fatalf("spinner bytes reached %s:\n%q", name, name)
		}
	}
}

func stubLogsUnder(t *testing.T, dir string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "*.log"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) == 0 {
		t.Fatal("no stub logs captured — the pin cannot run")
	}
	var logs []string
	for _, path := range matches {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		logs = append(logs, string(data))
	}
	return logs
}

// The issue's pin on --watch tick prints: the between-tick helper
// respondSay brackets each line with the spinner's Pause/Resume
// protocol — erase before, redraw after — so a tick line lands on a
// clean line and no frame redraws over it. Pinned exact-byte on the
// combined sink+progress buffer: Pause erases into the sink with the
// line count of the on-screen frame, the say line follows untouched,
// then Resume redraws the frame.
func TestRespondSayBracketsEveryTickPrint(t *testing.T) {
	spinProbe(t, true)
	// The pin needs one buffer for both streams: Pause erases into the
	// sink, respondSay writes the tick line to Progress, Resume redraws
	// into the sink — pointing both at the buffer makes the bracket
	// adjacency visible byte by byte.
	sink := spinSink(t)
	e := &Env{Progress: sink}

	sp := spinner.Start("watching the queue")
	if got := sink.String(); !strings.HasPrefix(got, "\r") {
		t.Fatalf("Start must open with a frame line, got:\n%q", got)
	}
	draw := sink.String()
	line := draw[1:] // draw = "\r" + frame + " " + msg; the leading \r is fixed
	if !strings.HasSuffix(line, "watching the queue") || !hasFrameByte(line) {
		t.Fatalf("unexpected Start draw:\n%q", draw)
	}

	respondSay(e, sp, "queue: the factory binary was replaced — restart it\n")

	combined := sink.String()
	say := "queue: the factory binary was replaced — restart it\n"
	if n := strings.Count(combined, say); n != 1 {
		t.Fatalf("the tick print must land exactly once between the erase and the redraw (%d times):\n%q", n, combined)
	}
	idx := strings.Index(combined, say)
	before, after := combined[:idx], combined[idx+len(say):]
	// before = draw + erase: ends with "\r" + one space per visible rune
	// of the frame line, prefixed by another "\r".
	if !strings.HasSuffix(before, "\r") {
		t.Fatalf("Pause must erase the frame before the tick print:\n%q", combined)
	}
	body := before[:len(before)-1]
	width := utf8.RuneCountInString(line)
	if !strings.HasSuffix(body, "\r"+strings.Repeat(" ", width)) {
		t.Fatalf("erase must blank exactly the visible line (%d runes):\n%q", width, combined)
	}
	// after = Resume's redraw with a fresh frame glyph.
	if !strings.HasPrefix(after, "\r") || !hasFrameByte(after) || !strings.HasSuffix(combined, "watching the queue") {
		t.Fatalf("Resume must redraw the frame after the tick print:\n%q", combined)
	}
}

// The disable-path and byte-identity pin: without a TTY the wired
// spinners write nothing at all (the observed sink stays empty), and a
// TTY-gated run emits exactly the same visible output as the gated-off
// one — the wiring never changes what the command says, only what
// stderr animates while it works.
func TestRespondOnceOutputIdenticalWithAndWithoutTTY(t *testing.T) {
	run := func(live bool) (string, string, string, *bytes.Buffer) {
		e, data := respondRunSetup(t)
		t.Setenv("GH_STUB_PR_NUMBERS", "99")
		writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
		spinProbe(t, live)
		sink := spinSink(t)
		progress := &bytes.Buffer{}
		e.Progress = progress
		out, err := Respond(e, []string{"--once"})
		if err != nil {
			t.Fatalf("Respond --once (live=%v): %v\n%s", live, err, out)
		}
		return out, progress.String(), e.LogDir, sink
	}

	outOff, progOff, dirOff, sinkOff := run(false)
	if sinkOff.Len() != 0 {
		t.Fatalf("a gated-off spinner must write nothing, sink:\n%q", sinkOff.String())
	}
	outOn, progOn, dirOn, sinkOn := run(true)
	if !hasFrameByte(sinkOn.String()) {
		t.Fatalf("the live spinner never drew — the identity pin is vacuous:\n%q", sinkOn.String())
	}
	norm := func(s, dir string) string {
		return stampRe.ReplaceAllString(strings.ReplaceAll(s, dir, "@LOGDIR@"), "@STAMP@")
	}
	if norm(outOff, dirOff) != norm(outOn, dirOn) {
		t.Fatalf("the tick output differs between the gated-off and live runs:\noff=%q\non=%q", outOff, outOn)
	}
	if norm(progOff, dirOff) != norm(progOn, dirOn) {
		t.Fatalf("the progress stream differs between the gated-off and live runs:\noff=%q\non=%q", progOff, progOn)
	}
}
