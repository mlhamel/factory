package telemetry

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CheckpointInfo is one slot's checkpoint state: the session branch,
// the pushed tip's committer date and the commits still un-pushed.
// Branch is empty while the slot carries no session branch (unborn,
// detached, or still seeded on the base branch the claim checked out).
type CheckpointInfo struct {
	Branch   string
	PushedAt time.Time // the pushed tip's committer date; zero when nothing is pushed
	Unpushed int       // commits on HEAD the pushed tip does not reach; with no tip, commits since the claim's base branch — a first-push failure stays visible
}

// SlotLogbookAt returns the logbook's mtime — the "current logbook"
// half of a checkpoint. Zero when the file does not exist yet.
func SlotLogbookAt(dir, n, stamp string) time.Time {
	if dir == "" || n == "" || stamp == "" {
		return time.Time{}
	}
	if st, err := os.Stat(LogbookPathFor(dir, n, stamp)); err == nil {
		return st.ModTime()
	}
	return time.Time{}
}

// SlotPhase reads the session logbook's phase line — the "phase:
// explore (7/15m)" heading the phase-budget contract (#1032) requires
// sessions to keep current in the {{STATE}} logbook. It returns the
// value as written ("explore (7/15m)") — the host reports what the
// session declared, it never infers a phase. The last non-empty
// phase: line wins, so an appended newer line shadows an older one.
// ok is false when the logbook or a phase line is absent — absence
// is reported, never guessed.
func SlotPhase(dir, n, stamp string) (string, bool) {
	if dir == "" || n == "" || stamp == "" {
		return "", false
	}
	data, err := os.ReadFile(LogbookPathFor(dir, n, stamp))
	if err != nil {
		return "", false
	}
	value := ""
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "phase:") {
			continue
		}
		if v := strings.TrimSpace(strings.TrimPrefix(line, "phase:")); v != "" {
			value = v
		}
	}
	if value == "" {
		return "", false
	}
	return value, true
}

// LogbookPathFor resolves the session logbook's path under dir.
func LogbookPathFor(dir, n, stamp string) string {
	return filepath.Join(dir, ".opencode", "STATE-"+n+"-"+stamp+".md")
}

// ClaimedAtFromStamp parses a session stamp into the moment the claim
// was taken (session stamps are local wall-clock). ok is false for an
// unknown stamp. The stamp shape and zone come through the
// StampPattern / StampZone seams — the queue's stampPattern and
// stampZone stay the owners.
func ClaimedAtFromStamp(stamp string) (time.Time, bool) {
	if !StampPattern.MatchString(stamp) {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation("20060102-150405", stamp, StampZone())
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}
