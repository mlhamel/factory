package queue

import (
	"bytes"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mlhamel/factory/internal/theme"
)

const (
	paletteErr   = "\x1b[38;5;124m"
	paletteOk    = "\x1b[38;5;178m"
	paletteWarn  = "\x1b[38;5;173m"
	paletteReset = "\x1b[0m"
	paletteDim   = "\x1b[38;5;240m"
)

func TestColorizeLogLine(t *testing.T) {
	full := fullHUD(t)
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"error", "make: *** [target] Error 1", paletteErr + "make: *** [target] Error 1" + paletteReset},
		{"fail", "checks: FAIL", paletteErr + "checks: FAIL" + paletteReset},
		{"failed", "shell tests: 3 failed", paletteErr + "shell tests: 3 failed" + paletteReset},
		{"cross", "✗ gate", paletteErr + "✗ gate" + paletteReset},
		{"zero failed passes", "suite: 130 passed, 0 failed", paletteOk + "suite: 130 passed, 0 failed" + paletteReset},
		{"ten failed stays red", "suite: 10 failed", paletteErr + "suite: 10 failed" + paletteReset},
		{"error beats pass", "warning: broken with error", paletteErr + "warning: broken with error" + paletteReset},
		{"uppercase ERROR red like awk", "ERROR: gate died", paletteErr + "ERROR: gate died" + paletteReset},
		{"uppercase WARN stays plain like awk", "WARN: soft drift", "WARN: soft drift"},
		{"warn", "warning: stale cache", paletteWarn + "warning: stale cache" + paletteReset},
		{"warn glyph", "⚠ drift", paletteWarn + "⚠ drift" + paletteReset},
		{"pass", "PASS shell suite", paletteOk + "PASS shell suite" + paletteReset},
		{"passed", "3 passed", paletteOk + "3 passed" + paletteReset},
		{"pass glyph", "✓ gate", paletteOk + "✓ gate" + paletteReset},
		{"ok word", "make bench ok", paletteOk + "make bench ok" + paletteReset},
		{"ok not a word", "broken token", "broken token"},
		{"diff add", "+added", paletteOk + "+added" + paletteReset},
		{"diff del", "-removed", paletteErr + "-removed" + paletteReset},
		{"diff hunk", "@@ -12,3 +12,4 @@", paletteDim + "@@ -12,3 +12,4 @@" + paletteReset},
		{"plain", "queue: draining", "queue: draining"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := colorizeLogLine(c.in, full); got != c.want {
				t.Fatalf("want %q, got %q", c.want, got)
			}
		})
	}
}

func TestColorizeLogLineTimestamp(t *testing.T) {
	full := fullHUD(t)
	cases := []struct{ in, want string }{
		{"2026-12-03T07:31:02 error: x", paletteDim + "2026-12-03T07:31:02" + paletteReset + paletteErr + " error: x" + paletteReset},
		{"2026-12-03 07:31 FAIL", paletteDim + "2026-12-03 07:31" + paletteReset + paletteErr + " FAIL" + paletteReset},
		{"2026-12-03 plain text", paletteDim + "2026-12-03" + paletteReset + " plain text"},
		{"07:31:02 warn", paletteDim + "07:31:02" + paletteReset + paletteWarn + " warn" + paletteReset},
		{"2026-12-03T07:31", paletteDim + "2026-12-03T07:31" + paletteReset},
		{"07:31 out of place", "07:31 out of place"},
	}
	for _, c := range cases {
		if got := colorizeLogLine(c.in, full); got != c.want {
			t.Fatalf("%q: want %q, got %q", c.in, c.want, got)
		}
	}
}

func TestColorizeLogLineEmptyPalette(t *testing.T) {
	for _, line := range []string{"Error x", "+d", "@@ h", "2026-12-03 ok", "PASS"} {
		if got := colorizeLogLine(line, theme.Palette{}); got != line {
			t.Fatalf("passthrough: want %q, got %q", line, got)
		}
	}
}

func TestLogColorWriter(t *testing.T) {
	var buf bytes.Buffer
	cw := &logColorWriter{dst: &buf, p: fullHUD(t)}
	for _, chunk := range []string{"PASS ", "a\n", "error: 1\nwa", "rn: 2\nclean"} {
		if _, err := cw.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	cw.Flush()
	want := paletteOk + "PASS a" + paletteReset + "\n" + paletteErr + "error: 1" + paletteReset + "\n" + paletteWarn + "warn: 2" + paletteReset + "\nclean"
	if got := buf.String(); got != want {
		t.Fatalf("streamed:\nwant: %q\ngot:  %q", want, got)
	}
}

func TestLogColorWriterPassthrough(t *testing.T) {
	var buf bytes.Buffer
	sink := colorizedLogSink(&buf, false)
	if _, ok := sink.(*logColorWriter); ok {
		t.Fatal("non-TTY writer must not wrap")
	}
	text := "PASS\nerror\n2026-12-03 plain\n"
	if _, err := sink.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != text {
		t.Fatalf("want %q, got %q", text, got)
	}
}

func TestColorizeLogText(t *testing.T) {
	full := fullHUD(t)
	got := colorizeLogText("PASS a\nerror: 1\n", full)
	want := paletteOk + "PASS a" + paletteReset + "\n" + paletteErr + "error: 1" + paletteReset + "\n"
	if got != want {
		t.Fatalf("want %q, got %q", want, got)
	}
	if got := colorizeLogText("PASS a\nerror: 1\n", theme.Palette{}); got != "PASS a\nerror: 1\n" {
		t.Fatalf("passthrough: got %q", got)
	}
}

// lockedBuffer guards one buffer read by the test goroutine while
// FollowOut's tail stream writes it from the exec copy goroutine.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (lb *lockedBuffer) Write(p []byte) (int, error) {
	lb.mu.Lock()
	defer lb.mu.Unlock()
	return lb.buf.Write(p)
}

func (lb *lockedBuffer) String() string {
	lb.mu.Lock()
	defer lb.mu.Unlock()
	return lb.buf.String()
}

func TestFollowOutStreamsColored(t *testing.T) {
	file := t.TempDir() + "/issue-9-20261203-100000.log"
	if err := os.WriteFile(file, []byte("PASS one\nerror: two\nplain\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fullHUD(t)
	var buf lockedBuffer
	codeCh := make(chan int, 1)
	go func() { codeCh <- FollowOut(&buf, io.Discard, file, false) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if strings.Contains(buf.String(), "plain") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("follow output never appeared (so far: %q)", buf.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	var code int
	select {
	case code = <-codeCh:
	case <-time.After(5 * time.Second):
		t.Fatal("FollowOut did not return after SIGINT")
	}
	if code != 128+int(syscall.SIGINT) {
		t.Fatalf("signal exit: want %d, got %d", 128+int(syscall.SIGINT), code)
	}
	out := buf.String()
	if !strings.Contains(out, paletteOk+"PASS one"+paletteReset) || !strings.Contains(out, paletteErr+"error: two"+paletteReset) {
		t.Fatalf("colored follow output missing: %q", out)
	}
	if !strings.Contains(out, "plain") {
		t.Fatalf("uncolored line lost: %q", out)
	}
}

func TestColorizeLogLineRendered(t *testing.T) {
	full := fullHUD(t)
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"info head stays dim, body plain", "12:34:56 INFO step start",
			paletteDim + "12:34:56 INFO" + paletteReset + " step start"},
		{"info head blocks content rules", "12:34:56 INFO step finish reason=error-retry",
			paletteDim + "12:34:56 INFO" + paletteReset + " step finish reason=error-retry"},
		{"error token and body go brique despite pass words", "12:34:56 ERROR bash command=make test err=stop passed",
			paletteDim + "12:34:56" + paletteReset + " " + paletteErr + "ERROR" + paletteReset + paletteErr + " bash command=make test err=stop passed" + paletteReset},
		{"blank stamp renders dim", "--:--:-- INFO job=shell:x",
			paletteDim + "--:--:-- INFO" + paletteReset + " job=shell:x"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := colorizeLogLine(tc.in, full); got != tc.want {
				t.Fatalf("want %q\ngot:  %q", tc.want, got)
			}
		})
	}
}

func TestLogColorWriterStreamRendered(t *testing.T) {
	full := fullHUD(t)
	var buf bytes.Buffer
	w := &logColorWriter{dst: &buf, p: full, render: true}
	stamp := time.UnixMilli(1765224900000).Format("15:04:05")
	if _, err := w.Write([]byte(`{"type":"background_wait","timestamp":1765224900000,"jobs":[{"id":"j1","kind":"shell","title":"make bench"}]}` + "\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(`{"type":"text","timestamp":1,"part":{"type":"text","text":"before\nerror: line2"}}` + "\ntruncated trailing")); err != nil {
		t.Fatal(err)
	}
	w.Flush()
	want := paletteDim + stamp + " INFO" + paletteReset + " job=shell:make bench\n" +
		paletteDim + time.UnixMilli(1).Format("15:04:05") + " INFO" + paletteReset + " before\n" +
		paletteErr + "error: line2" + paletteReset + "\n" +
		"truncated trailing"
	if got := buf.String(); got != want {
		t.Fatalf("streamed render:\nwant: %q\ngot:  %q", want, got)
	}
}

func TestLogSinkRenderOnPipe(t *testing.T) {
	var buf bytes.Buffer
	sink := colorizedLogSink(&buf, true)
	if _, ok := sink.(*logColorWriter); !ok {
		t.Fatal("rendering sink must wrap even a zero palette — rendering is a reading aid, not color")
	}
	line := `{"type":"text","timestamp":1765224900000,"part":{"type":"text","text":"hi"}}` + "\nplain passthrough\n"
	if _, err := sink.Write([]byte(line)); err != nil {
		t.Fatal(err)
	}
	want := time.UnixMilli(1765224900000).Format("15:04:05") + " INFO hi\nplain passthrough\n"
	if strings.Contains(want, "\x1b[") {
		t.Fatal("piped render must not contain ANSI")
	}
	if got := buf.String(); got != want {
		t.Fatalf("piped render:\nwant: %q\ngot:  %q", want, got)
	}
}
