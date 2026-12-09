package queue

import (
	"bytes"
	"io"
	"regexp"
	"strings"

	"github.com/mlhamel/factory/internal/theme"
)

var (
	logTimestampRe = regexp.MustCompile(`^(?:[0-9]{4}-[0-9]{2}-[0-9]{2}(?:[ T][0-9]{2}:[0-9]{2}(?::[0-9]{2})?)?|[0-9]{2}:[0-9]{2}:[0-9]{2})`)
	logErrRe       = regexp.MustCompile(`[Ee][Rr][Rr][Oo][Rr]|FAIL|✗`)
	logFailedRe    = regexp.MustCompile(`(?:^|[^1-9])0 failed`)
	logWarnRe      = regexp.MustCompile(`[Ww]arn|⚠`)
	logOkRe        = regexp.MustCompile(`PASS|passed|✓|\bok\b`)
)

// colorizeLogLine colors a captured log line with theme roles: a leading
// timestamp dims (Fer), diff lines get @@/+/- colors, and whole-line
// colors win in the order error → warn → pass so a failure beats an ok on
// the same line ("0 failed" with no bigger zero digit stays a pass). The
// zero palette returns the line unchanged.
func colorizeLogLine(line string, p theme.Palette) string {
	if p.Reset == "" {
		return line
	}
	prefix, body := "", line
	if at := logTimestampRe.FindStringIndex(line); at != nil {
		prefix, body = line[:at[1]], line[at[1]:]
	}
	switch {
	case strings.HasPrefix(body, "@@"):
		body = p.Fer + body + p.Reset
	case strings.HasPrefix(body, "+"):
		body = p.Laiton + body + p.Reset
	case strings.HasPrefix(body, "-"):
		body = p.Brique + body + p.Reset
	case logErrRe.MatchString(body) || (strings.Contains(body, "failed") && !logFailedRe.MatchString(body)):
		body = p.Brique + body + p.Reset
	case logWarnRe.MatchString(body):
		body = p.Cuivre + body + p.Reset
	case logOkRe.MatchString(body):
		body = p.Laiton + body + p.Reset
	}
	if prefix == "" {
		return body
	}
	return p.Fer + prefix + p.Reset + body
}

// colorizeLogText colorizes every line of a captured log excerpt — the
// failure-path tail — preserving the trailing line breaks exactly.
func colorizeLogText(text string, p theme.Palette) string {
	if p.Reset == "" {
		return text
	}
	lines := strings.SplitAfter(text, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSuffix(line, "\n")
		if trimmed == "" && line == "" {
			continue
		}
		lines[i] = colorizeLogLine(trimmed, p)
		if line != trimmed {
			lines[i] += "\n"
		}
	}
	return strings.Join(lines, "")
}

// logColorWriter is a line-buffered colorizer for a log stream — `tail -f`
// writes lines and each finished line is colorized and flushed, so follow
// output stays live.
type logColorWriter struct {
	dst io.Writer
	p   theme.Palette
	buf []byte
}

func (w *logColorWriter) Write(p []byte) (int, error) {
	total := len(p)
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			return total, nil
		}
		line := w.buf[:i]
		out := append([]byte(colorizeLogLine(string(line), w.p)), '\n')
		if _, err := w.dst.Write(out); err != nil {
			w.buf = w.buf[i+1:]
			return total, err
		}
		w.buf = w.buf[i+1:]
	}
}

// Flush colorizes and writes any buffered trailing line — the one case
// where a writer ends without a newline, e.g. tail's last line at exit.
func (w *logColorWriter) Flush() {
	if len(w.buf) == 0 {
		return
	}
	line := w.buf
	w.buf = nil
	_, _ = w.dst.Write([]byte(colorizeLogLine(string(line), w.p)))
}

// colorizedLogSink wraps a log stream in the palette for w — or returns w
// unchanged when colors are off (piped, NO_COLOR, not a terminal). The
// gate is theme.For's, evaluated on the exact sink.
func colorizedLogSink(w io.Writer) io.Writer {
	p := theme.For(w)
	if p.Reset == "" {
		return w
	}
	return &logColorWriter{dst: w, p: p}
}
