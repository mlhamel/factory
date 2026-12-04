package queue

import (
	"path/filepath"
	"testing"
	"time"
)

func TestProgressSegmentCheckboxFallbackAndNA(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	logDir := t.TempDir()
	writeStubData(t, data, "body-70", "- [x] plan it\n- [x] ship it\n- [ ] verify it\n- [x] document it\n")
	writeStubData(t, data, "body-71", "plain prose — no acceptance criteria here\n")
	writeStubData(t, data, "body-72", "- [ ] only an open box\n")
	e := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels}

	if got := progressSegment(e, "mlhamel/factory", "70", "working"); got != "75% (3/4 criteria)" {
		t.Errorf("checked boxes: %q", got)
	}

	orig := statusNow
	statusNow = func() time.Time { return time.Date(2026, 12, 4, 8, 40, 0, 0, time.UTC) }
	defer func() { statusNow = orig }()
	writeLogFile(t, logDir, "issue-71-20261204-080000.log", time.Date(2026, 12, 4, 8, 40, 0, 0, time.UTC))

	if got := progressSegment(e, "mlhamel/factory", "71", "working"); got != "session for 40 min" {
		t.Errorf("checkbox-free live claim: %q", got)
	}
	if got := progressSegment(e, "mlhamel/factory", "71", "done"); got != "n/a" {
		t.Errorf("non-working without boxes must be n/a, got %q", got)
	}
	if got := progressSegment(e, "mlhamel/factory", "72", "working"); got != "0% (0/1 criteria)" {
		t.Errorf("zero checked boxes with a total: %q", got)
	}

	noLog := &Env{Repo: "mlhamel/factory", LogDir: filepath.Join(logDir, "empty"), TokenBin: tokenPath, Labels: defaultLabels}
	if got := progressSegment(noLog, "mlhamel/factory", "71", "working"); got != "n/a" {
		t.Errorf("no boxes and no log: %q", got)
	}
}

func TestLinkedIssueProgressClosesBody(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	writeStubData(t, data, "body-42", "- [x] a\n- [x] b\n- [x] c\n- [ ] d\n")
	e := &Env{Repo: "mlhamel/factory", TokenBin: tokenPath, Labels: defaultLabels}

	closes := ghQuery(e, "pr", "view", "99", "--repo", e.Repo, "--json", "body", "--jq", jqClosesIssue)
	if closes != "42" {
		t.Fatalf("jqClosesIssue = %q, want 42 from the default stub body", closes)
	}
	if got := linkedIssueProgress(e, "mlhamel/factory", 99); got != "75% (3/4 criteria)" {
		t.Errorf("linked issue progress: %q", got)
	}
}
