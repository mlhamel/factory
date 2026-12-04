package queue

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStatusNotInstalled(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)

	e := &Env{
		Repo:     "mlhamel/factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  t.TempDir(),
	}
	out, code := Status(e)
	want := notInstalledLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

// legacySystemctlStubBody is systemctlStubBody plus invocation logging,
// to assert the legacy unit names are what systemd is asked about.
const legacySystemctlStubBody = `if [ "$1 $2" = "--user is-active" ]; then
  echo "$*" >> "$SYSTEMCTL_LOG"
  echo "$SYSTEMCTL_ACTIVE"
  exit 0
fi
if [ "$1 $2" = "--user show" ]; then
  echo "$*" >> "$SYSTEMCTL_LOG"
  echo "$SYSTEMCTL_RESULT"
  exit 0
fi`

func TestStatusLegacyUnitsRunning(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubBin(t, bin, "systemctl", legacySystemctlStubBody)
	t.Setenv("SYSTEMCTL_LOG", t.TempDir()+"/systemctl.log")
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	t.Setenv("SYSTEMCTL_RESULT", "success")
	data := stubGhData(t)
	writeStubData(t, data, "count-agent-ready", "2\n")
	writeStubData(t, data, "count-agent-working", "0\n")
	writeStubData(t, data, "count-needs-human", "0\n")

	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
	}
	touchTimerFile(t, e.UnitDir, legacyTimerName)
	out, code := Status(e)
	want := "queue: timer active, last run success\n" +
		"queue: 2 ready, 0 working, 0 blocked\n" +
		legacyRunningLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}

	log, err := os.ReadFile(os.Getenv("SYSTEMCTL_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	for _, wantLine := range []string{
		"--user is-active " + legacyTimerName,
		"--user show " + legacyServiceName + " -p Result --value",
	} {
		if !containsLine(string(log), wantLine) {
			t.Fatalf("systemctl invocation log missing %q; log:\n%s", wantLine, log)
		}
	}
}

func TestStatusLegacyUnitsNotRunning(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	stubBin(t, bin, "systemctl", legacySystemctlStubBody)
	t.Setenv("SYSTEMCTL_LOG", t.TempDir()+"/systemctl.log")
	t.Setenv("SYSTEMCTL_ACTIVE", "")
	t.Setenv("SYSTEMCTL_RESULT", "")
	stubGhData(t)

	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
	}
	touchTimerFile(t, e.UnitDir, legacyTimerName)
	out, code := Status(e)
	want := "queue: timer unknown, last run never ran\n" +
		"queue: ? ready, ? working, ? blocked\n" +
		legacyNotRunningLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestStatusCountsUnknown(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "")
	t.Setenv("SYSTEMCTL_RESULT", "")
	stubGhData(t)

	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
	}
	touchTimerFile(t, e.UnitDir, instanceTimerName(e))
	out, code := Status(e)
	want := "queue: timer unknown, last run never ran\n" +
		"queue: ? ready, ? working, ? blocked\n" +
		"queue: not running — re-run: factory queue install\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestStatusFull(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	t.Setenv("SYSTEMCTL_RESULT", "success")
	data := stubGhData(t)
	writeStubData(t, data, "count-agent-ready", "3\n")
	writeStubData(t, data, "count-agent-working", "1\n")
	writeStubData(t, data, "count-needs-human", "2\n")
	writeStubData(t, data, "numbers-agent-working", "77\n")
	writeStubData(t, data, "body-77", "- [x] one\n- [x] two\n- [x] three\n- [ ] four\n- [ ] five\n")

	t.Setenv("GH_STUB_LOG", t.TempDir()+"/invocations.log")
	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
	}
	touchTimerFile(t, e.UnitDir, instanceTimerName(e))
	out, code := Status(e)
	want := "queue: timer active, last run success\n" +
		"queue: 3 ready, 1 working, 2 blocked\n" +
		"queue: #77 — 60% (3/5 criteria)\n" +
		"queue: running (a pass every 5 minutes)\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}

	log, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"agent-ready", "agent-working", "needs-human"} {
		wantLine := fmt.Sprintf("gh issue list --repo mlhamel/factory --label %s --limit 100 --json number --jq length", label)
		if !containsLine(string(log), wantLine) {
			t.Fatalf("gh invocation log missing %q; log:\n%s", wantLine, log)
		}
	}
}

func TestStatusCustomLabels(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("GH_STUB_LOG", t.TempDir()+"/invocations.log")
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	t.Setenv("SYSTEMCTL_RESULT", "success")
	data := stubGhData(t)
	writeStubData(t, data, "count-rdy", "5\n")
	writeStubData(t, data, "count-wrk", "2\n")
	writeStubData(t, data, "count-blk", "1\n")

	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   Labels{Ready: "rdy", Working: "wrk", Done: "dun", NeedsHuman: "blk"},
	}
	touchTimerFile(t, e.UnitDir, instanceTimerName(e))
	out, code := Status(e)
	want := "queue: timer active, last run success\n" +
		"queue: 5 ready, 2 working, 1 blocked\n" +
		"queue: running (a pass every 5 minutes)\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}

	log, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"rdy", "wrk", "blk"} {
		wantLine := fmt.Sprintf("gh issue list --repo mlhamel/factory --label %s --limit 100 --json number --jq length", label)
		if !containsLine(string(log), wantLine) {
			t.Fatalf("gh invocation log missing %q; log:\n%s", wantLine, log)
		}
	}
}

func writeNextPassTimer(t *testing.T, e *Env, calendar string) {
	t.Helper()
	if err := os.MkdirAll(e.UnitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "unit\n"
	if calendar != "" {
		body = "[Timer]\nOnCalendar=" + calendar + "\n"
	}
	if err := os.WriteFile(filepath.Join(e.UnitDir, instanceTimerName(e)), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPassProgressLine(t *testing.T) {
	oldNow := statusNow
	t.Cleanup(func() { statusNow = oldNow })
	statusNow = func() time.Time { return time.Date(2026, 12, 3, 10, 23, 50, 0, time.UTC) }

	env := func(t *testing.T) *Env {
		return &Env{
			Slug:        "tester",
			LogDir:      t.TempDir(),
			UnitDir:     t.TempDir(),
			LockFile:    filepath.Join(t.TempDir(), "drain.lock"),
			MaxParallel: "2",
		}
	}

	t.Run("active next pass", func(t *testing.T) {
		e := env(t)
		writeNextPassTimer(t, e, "*:0/5")
		got := passProgressLine(e, "active")
		if got != "queue: next pass at 10:25 (in 2 min)" {
			t.Fatalf("\n got %q\nwant %q", got, "queue: next pass at 10:25 (in 2 min)")
		}
	})

	t.Run("inactive timer", func(t *testing.T) {
		e := env(t)
		writeNextPassTimer(t, e, "*:0/5")
		writeLogFile(t, e.LogDir, "issue-41-20261203-100000.log", time.Time{})
		got := passProgressLine(e, "inactive")
		want := "queue: no next pass (timer inactive); last pass started 10:00"
		if got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("running pass", func(t *testing.T) {
		e := env(t)
		writeNextPassTimer(t, e, "*:0/5")
		writeLogFile(t, e.LogDir, "issue-41-20261203-100000.log", time.Time{})
		holdSlotLock(t, e, 0)
		holdSlotLock(t, e, 1)
		got := passProgressLine(e, "active")
		want := "queue: next pass at 10:25 (in 2 min); a pass is running now (2 sessions, started 10:00)"
		if got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("review logs are not pass logs", func(t *testing.T) {
		e := env(t)
		writeNextPassTimer(t, e, "*:0/5")
		writeLogFile(t, e.LogDir, "issue-41-20261203-100000.log", time.Time{})
		writeLogFile(t, e.LogDir, "issue-42-20261203-101500-review.log", time.Time{})
		got := passProgressLine(e, "inactive")
		want := "queue: no next pass (timer inactive); last pass started 10:00"
		if got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("unknown keeps pass clock", func(t *testing.T) {
		e := env(t)
		writeNextPassTimer(t, e, "*:0/5")
		writeLogFile(t, e.LogDir, "issue-41-20261203-100000.log", time.Time{})
		got := passProgressLine(e, "unknown")
		if got != "queue: last pass started 10:00" {
			t.Fatalf("\n got %q\nwant %q", got, "queue: last pass started 10:00")
		}
	})

	t.Run("spaced OnCalendar", func(t *testing.T) {
		e := env(t)
		if err := os.MkdirAll(e.UnitDir, 0o755); err != nil {
			t.Fatal(err)
		}
		body := "[Timer]\nOnCalendar = *:0/5\n"
		if err := os.WriteFile(filepath.Join(e.UnitDir, instanceTimerName(e)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		got := passProgressLine(e, "active")
		if got != "queue: next pass at 10:25 (in 2 min)" {
			t.Fatalf("\n got %q\nwant %q", got, "queue: next pass at 10:25 (in 2 min)")
		}
	})

	t.Run("empty when nothing known", func(t *testing.T) {
		e := env(t)
		writeNextPassTimer(t, e, "")
		if got := passProgressLine(e, "active"); got != "" {
			t.Fatalf("line omitted: got %q", got)
		}
	})

	t.Run("unparseable calendar omitted", func(t *testing.T) {
		e := env(t)
		writeNextPassTimer(t, e, "banana split")
		if got := passProgressLine(e, "active"); got != "" {
			t.Fatalf("line omitted: got %q", got)
		}
	})
}

func TestNextFiring(t *testing.T) {
	cases := []struct {
		name    string
		value   string
		now     time.Time
		want    string
		wantErr bool
	}{
		{"every five minutes", "*:0/5", at(10, 23, 50), "2026-12-03T10:25:00Z", false},
		{"strict after now", "*:0/5", at(10, 25, 0), "2026-12-03T10:30:00Z", false},
		{"daily morning", "*-*-* 09:00", at(10, 23, 50), "2026-12-04T09:00:00Z", false},
		{"midnight rollover", "*-*-* 00:00", at(23, 59, 30), "2026-12-04T00:00:00Z", false},
		{"weekday next monday", "Mon *-*-* 09:00", at(10, 0, 0), "2026-12-07T09:00:00Z", false},
		{"weekday range weekend", "Sat..Mon *-*-* 09:00", at(10, 0, 0), "2026-12-05T09:00:00Z", false},
		{"hour list", "*-*-* 09,15:30", at(10, 0, 0), "2026-12-03T15:30:00Z", false},
		{"minute list quirk", "*-*-* 09:00,15:30", at(10, 0, 0), "2026-12-04T09:00:30Z", false},
		{"garbage", "banana split", at(10, 0, 0), "", true},
		{"minute overflow", "*:60", at(10, 0, 0), "", true},
		{"hour overflow", "24:00", at(10, 0, 0), "", true},
		{"zero step", "*:0/0", at(10, 0, 0), "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cal, err := parseCalendar(tc.value)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q", tc.value)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseCalendar(%q): %v", tc.value, err)
			}
			got, ok := nextFiring(cal, tc.now)
			if !ok {
				t.Fatalf("nextFiring(%q): no firing", tc.value)
			}
			want, _ := time.Parse(time.RFC3339, tc.want)
			if !got.Equal(want) {
				t.Fatalf("nextFiring(%q) from %v:\n got %v\nwant %v", tc.value, tc.now, got, want)
			}
		})
	}
}

func at(h, m, s int) time.Time {
	return time.Date(2026, 12, 3, h, m, s, 0, time.UTC)
}

func TestTimeSet(t *testing.T) {
	cases := []struct {
		comp string
		max  int
		want []int
	}{
		{"9", 23, []int{9}},
		{"0", 23, []int{0}},
		{"9..11", 23, []int{9, 10, 11}},
		{"3,15", 23, []int{3, 15}},
		{"*", 3, []int{0, 1, 2, 3}},
		{"*/30", 59, []int{0, 30}},
		{"9..11/2", 23, []int{9, 11}},
	}
	for _, tc := range cases {
		got, err := timeSet(tc.comp, tc.max)
		if err != nil {
			t.Fatalf("timeSet(%q, %d): %v", tc.comp, tc.max, err)
		}
		if !sameInts(got, tc.want) {
			t.Fatalf("timeSet(%q, %d): got %v want %v", tc.comp, tc.max, got, tc.want)
		}
	}
	for _, tc := range []string{"60", "-1", "9..30:bad"} {
		if _, err := timeSet(tc, 23); err == nil {
			t.Fatalf("timeSet(%q): expected error", tc)
		}
	}
	if _, err := timeSet("*:0/0", 59); err == nil {
		t.Fatal("timeSet zero step: expected error")
	}
}

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i, v := range a {
		if v != b[i] {
			return false
		}
	}
	return true
}

func TestDurationText(t *testing.T) {
	from := at(10, 0, 0)
	cases := []struct {
		delta time.Duration
		want  string
	}{
		{30 * time.Second, "in 1 min"},
		{time.Minute, "in 1 min"},
		{90 * time.Second, "in 2 min"},
		{59 * time.Minute, "in 59 min"},
		{time.Hour, "in 1h"},
		{time.Hour + time.Minute, "in 1h 1m"},
		{2 * time.Hour, "in 2h"},
		{23*time.Hour + 59*time.Minute, "in 23h 59m"},
		{24 * time.Hour, "in 1d 0h"},
		{25 * time.Hour, "in 1d 1h"},
		{48 * time.Hour, "in 2d 0h"},
	}
	for _, tc := range cases {
		if got := durationText(from, from.Add(tc.delta)); got != tc.want {
			t.Fatalf("durationText(%v): got %q want %q", tc.delta, got, tc.want)
		}
	}
}

func TestPassClock(t *testing.T) {
	now := at(10, 0, 0)
	if got := passClock(now, now.Add(25*time.Minute)); got != "10:25" {
		t.Fatalf("same day: got %q", got)
	}
	if got := passClock(now, at(0, 0, 0).AddDate(0, 0, 1)); got != "2026-12-04 00:00" {
		t.Fatalf("cross day: got %q", got)
	}
}

func TestOnCalendarIn(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode-queue@tester.timer")
	if err := os.WriteFile(path, []byte("[Unit]\nDescription=x\n\n[Timer]\n  OnCalendar=*:0/5\nOnBootSec=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := onCalendarIn(path); got != "*:0/5" {
		t.Fatalf("got %q", got)
	}
	if got := onCalendarIn(filepath.Join(dir, "missing")); got != "" {
		t.Fatalf("missing file: got %q", got)
	}
}

func TestBusySlots(t *testing.T) {
	e := &Env{LockFile: filepath.Join(t.TempDir(), "drain.lock"), MaxParallel: "2"}
	if got := busySlots(e); got != 0 {
		t.Fatalf("idle: got %d", got)
	}
	holdSlotLock(t, e, 0)
	if got := busySlots(e); got != 1 {
		t.Fatalf("one held: got %d", got)
	}
	holdSlotLock(t, e, 1)
	holdSlotLock(t, e, 2)
	if got := busySlots(e); got != 2 {
		t.Fatalf("two held beyond max: got %d", got)
	}
	free := &Env{LockFile: e.LockFile}
	if got := busySlots(free); got != 2 {
		t.Fatalf("default max: got %d", got)
	}
}

func writeReviewState(t *testing.T, path, pr, ts string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf("{\n  %q: %q,\n  \"__sentinel__\": null\n}\n", pr, ts)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func reviewRow(ts, user, body string) string {
	return fmt.Sprintf(`[{"submitted_at":%q,"id":445,"user":{"login":%q},"body":%q}]`, ts, user, body)
}

func TestPrStatusLine(t *testing.T) {
	t.Run("pending one", func(t *testing.T) {
		e, data := reviewQueryEnv(t)
		writeStubData(t, data, "reviews-7", reviewRow("2026-12-02T10:00:00Z", "carol", "please rebase"))
		got := prStatusLine(e, "mlhamel/factory", 7)
		want := "queue: PR #7 — 1 new human comment, handled at the next pass · n/a"
		if got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("pending two", func(t *testing.T) {
		e, data := reviewQueryEnv(t)
		rows := "[{\"submitted_at\":\"2026-12-02T10:00:00Z\",\"id\":445,\"user\":{\"login\":\"carol\"},\"body\":\"one\"}," +
			"{\"submitted_at\":\"2026-12-02T11:00:00Z\",\"id\":446,\"user\":{\"login\":\"alice\"},\"body\":\"two\"}]"
		writeStubData(t, data, "reviews-7", rows)
		want := "queue: PR #7 — 2 new human comments, handled at the next pass · n/a"
		if got := prStatusLine(e, "mlhamel/factory", 7); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("caught up with a closing issue's progress", func(t *testing.T) {
		e, data := reviewQueryEnv(t)
		writeStubData(t, data, "body-42", "- [x] a\n- [x] b\n- [x] c\n- [ ] d\n")
		want := "queue: PR #7 — caught up · 75% (3/4 criteria)"
		if got := prStatusLine(e, "mlhamel/factory", 7); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("caught up past watermark", func(t *testing.T) {
		e, data := reviewQueryEnv(t)
		writeStubData(t, data, "reviews-7", reviewRow("2026-12-02T08:00:00Z", "carol", "older than the watermark"))
		writeReviewState(t, e.ReviewStateFile, "7", "2026-12-02T09:00:00Z")
		want := "queue: PR #7 — caught up · n/a"
		if got := prStatusLine(e, "mlhamel/factory", 7); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("caught up with log clock", func(t *testing.T) {
		e, data := reviewQueryEnv(t)
		writeStubData(t, data, "reviews-7", reviewRow("2026-12-02T10:00:00Z", "carol", "fresh"))
		writeReviewState(t, e.ReviewStateFile, "7", "2026-12-02T10:00:00Z")
		writeLogFile(t, e.LogDir, "issue-7-20261202-120000-review.log", time.Time{})
		want := "queue: PR #7 — caught up (last review session 12:00) · n/a"
		if got := prStatusLine(e, "mlhamel/factory", 7); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("skips bot comments", func(t *testing.T) {
		e, data := reviewQueryEnv(t)
		writeStubData(t, data, "reviews-7",
			`[{"submitted_at":"2026-12-02T10:00:00Z","id":445,"user":{"login":"mlhamel-openhands-agent[bot]"},"body":"mine"}]`)
		want := "queue: PR #7 — caught up · n/a"
		if got := prStatusLine(e, "mlhamel/factory", 7); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("review in progress", func(t *testing.T) {
		e, data := reviewQueryEnv(t)
		stubPgrep(t, e.RepoDir)
		writeStubData(t, data, "live-7", "1\n")
		want := "queue: PR #7 — review in progress · n/a"
		if got := prStatusLine(e, "mlhamel/factory", 7); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("unknown on token failure", func(t *testing.T) {
		e, _ := reviewQueryEnv(t)
		e.TokenBin = filepath.Join(e.RepoDir, "missing-token")
		want := "queue: PR #7 — ?"
		if got := prStatusLine(e, "mlhamel/factory", 7); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})
}

func TestStatusWithPrLines(t *testing.T) {
	oldNow := statusNow
	t.Cleanup(func() { statusNow = oldNow })
	statusNow = func() time.Time { return time.Date(2026, 12, 3, 10, 23, 50, 0, time.UTC) }

	pathDir, data := drainSetup(t)
	stubBin(t, pathDir, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	t.Setenv("SYSTEMCTL_RESULT", "success")
	t.Setenv("GH_STUB_PR_NUMBERS", "9\n7\n8")
	writeStubData(t, data, "count-agent-ready", "0\n")
	writeStubData(t, data, "count-agent-working", "0\n")
	writeStubData(t, data, "count-needs-human", "0\n")
	writeStubData(t, data, "reviews-7", reviewRow("2026-12-02T10:00:00Z", "carol", "please rebase"))
	writeStubData(t, data, "live-9", "1\n")

	e := drainEnv(t, pathDir)
	e.BotUser = "mlhamel-openhands-agent[bot]"
	e.ReviewStateFile = filepath.Join(pathDir, "review-state.json")
	writeReviewState(t, e.ReviewStateFile, "7", "2026-12-02T09:00:00Z")
	original, err := os.ReadFile(e.ReviewStateFile)
	if err != nil {
		t.Fatal(err)
	}
	e.UnitDir = filepath.Join(t.TempDir(), "units")
	writeNextPassTimer(t, e, "*:0/5")
	e.Labels = defaultLabels

	out, code := Status(e)
	want := "queue: timer active, last run success\n" +
		"queue: next pass at 10:25 (in 2 min)\n" +
		"queue: 0 ready, 0 working, 0 blocked\n" +
		"queue: PR #7 — 1 new human comment, handled at the next pass · n/a\n" +
		"queue: PR #8 — caught up · n/a\n" +
		"queue: PR #9 — review in progress · n/a\n" +
		"queue: running (a pass every 5 minutes)\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
	current, err := os.ReadFile(e.ReviewStateFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(current) != string(original) {
		t.Fatalf("watermark must stay untouched, got:\n%s", current)
	}
}

func TestStatusVerboseDetail(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	t.Setenv("SYSTEMCTL_RESULT", "success")
	data := stubGhData(t)
	writeStubData(t, data, "count-agent-ready", "3\n")
	writeStubData(t, data, "count-agent-working", "1\n")
	writeStubData(t, data, "count-needs-human", "2\n")

	t.Setenv("GH_STUB_LOG", t.TempDir()+"/invocations.log")
	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
		Verbose:  true,
	}
	writeNextPassTimer(t, e, "*:0/5")
	if err := os.WriteFile(filepath.Join(e.LogDir, "issue-42-20261204-090000.log"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code := Status(e)
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
	if !containsLine(out, "queue: timer active, last run success") {
		t.Fatalf("the default report must stay, got:\n%s", out)
	}
	timerUnit := filepath.Join(e.UnitDir, instanceTimerName(e))
	if !containsLine(out, "queue: status detail: timer unit "+timerUnit+" fires on schedule *:0/5") {
		t.Fatalf("verbose timer detail missing, got:\n%s", out)
	}
	if !containsLine(out, "queue: status detail: service unit "+filepath.Join(e.UnitDir, instanceServiceName(e))) {
		t.Fatalf("verbose service detail missing, got:\n%s", out)
	}
	if !containsLine(out, "queue: status detail: 1 session log in "+e.LogDir) {
		t.Fatalf("verbose log count missing, got:\n%s", out)
	}
}
