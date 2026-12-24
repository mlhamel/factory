package queue

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The `state-<n>` stub file for issue view --json state,labels. Real gh
// exports state as "OPEN"/"CLOSED" — tests pin both casings.
func readyState(state, labels string) string {
	return fmt.Sprintf(`{"state":%q,"labels":[%s]}`, state, labels)
}

func TestReadyArgErrorsBeforePrereqs(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	want := "ready: expected an issue number\nusage: factory ready <issue-number>"
	for _, args := range [][]string{nil, {"95x"}, {"95", "extra"}, {"-4"}} {
		out, err := Ready(&Env{}, args)
		if out != "" || err == nil {
			t.Fatalf("%v: want die, got out %q err %v", args, out, err)
		}
		if err.Error() != want {
			t.Fatalf("%v: error:\nwant: %q\ngot:  %q", args, want, err.Error())
		}
	}
}

func TestReadyRefusals(t *testing.T) {
	cases := []struct {
		name   string
		labels string
		state  string
		want   string
	}{
		{"closed", `{"name":"needs-triage"}`, "closed",
			"ready: issue #95 is closed — only an open issue can be made ready"},
		{"closed as gh exports it", `{"name":"needs-triage"}`, "CLOSED",
			"ready: issue #95 is CLOSED — only an open issue can be made ready"},
		{"a live child owns it", `{"name":"agent-working"}`, "open",
			"ready: issue #95 is labeled agent-working — a live child is working it, do not make it ready"},
		// #1106: the gate refuses even beside agent-ready — the slip
		// must be corrected, not no-op'd, and the refusal must beat the
		// already-ready courtesy (which would otherwise exit 0).
		{"a verification gate beside the armed label", `{"name":"agent-ready"},{"name":"human-verification"}`, "open",
			"ready: issue #95 is labeled human-verification — a verification gate is not queue work, never make it ready"},
		{"a verification gate alone", `{"name":"human-verification"}`, "open",
			"ready: issue #95 is labeled human-verification — a verification gate is not queue work, never make it ready"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bin := stubPath(t)
			tokenPath := stubToken(t, bin)
			data := stubGhData(t)
			stubGh(t, bin)
			logDir := t.TempDir()
			t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
			writeStubData(t, data, "state-95", readyState(c.state, c.labels))

			env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels}
			out, err := Ready(env, []string{"95"})
			if out != "" || err == nil {
				t.Fatalf("want die, got out %q err %v", out, err)
			}
			if err.Error() != c.want {
				t.Fatalf("error:\nwant: %q\ngot:  %q", c.want, err.Error())
			}

			ghLog, err := envLog(t, "GH_STUB_LOG")
			if err != nil {
				t.Fatal(err)
			}
			if strings.Count(ghLog, "gh issue edit") != 0 || strings.Count(ghLog, "gh issue comment") != 0 {
				t.Fatalf("refused ready must not write anything:\n%s", ghLog)
			}
			if entries, err := os.ReadDir(logDir); err != nil || len(entries) != 0 {
				t.Fatalf("refused ready must not touch the log dir: %v %v", entries, err)
			}

			// agent-working refuses but is also never armed: the
			// labels fixture must be byte-identical after the run.
			if c.labels != "" {
				got, err := os.ReadFile(filepath.Join(data, "labels-95"))
				if err == nil && strings.Contains(string(got), "agent-ready") {
					t.Fatalf("refusal must not label agent-ready; labels fixture:\n%s", got)
				}
			}
		})
	}
}

func TestReadyAlreadyArmedIsNoOp(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	logDir := t.TempDir()
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95",
		readyState("OPEN", `{"name":"agent-ready"},{"name":"priority:high"}`))
	writeStubData(t, data, "labels-95",
		`{"labels":[{"name":"agent-ready"},{"name":"priority:high"}]}`)

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Ready(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	want := "queue: issue #95: already agent-ready — nothing to change"
	if !containsWholeLine(out, want) {
		t.Fatalf("output missing %q:\n%s", want, out)
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(ghLog, "gh issue edit") != 0 {
		t.Fatalf("already-armed ready must not edit anything:\n%s", ghLog)
	}
	if entries, err := os.ReadDir(logDir); err != nil || len(entries) != 0 {
		t.Fatalf("already-armed ready must not touch the log dir: %v %v", entries, err)
	}
}

// An issue both agent-ready and agent-working: the ready guard sits
// before the working guard in Ready, so already-armed wins — the
// exit-0 no-op with nothing mutated, never a relabel that would rip
// the working mark off a live child (#794 review).
func TestReadyWorkingPlusArmedIsNoOp(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	logDir := t.TempDir()
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95",
		readyState("OPEN", `{"name":"agent-ready"},{"name":"agent-working"}`))
	writeStubData(t, data, "labels-95",
		`{"labels":[{"name":"agent-ready"},{"name":"agent-working"}]}`)

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Ready(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	want := "queue: issue #95: already agent-ready — nothing to change"
	if !containsWholeLine(out, want) {
		t.Fatalf("output missing %q:\n%s", want, out)
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(ghLog, "gh issue edit") != 0 {
		t.Fatalf("armed+working ready must not edit anything:\n%s", ghLog)
	}
	if entries, err := os.ReadDir(logDir); err != nil || len(entries) != 0 {
		t.Fatalf("armed+working ready must not touch the log dir: %v %v", entries, err)
	}
}

// TestReadyBlockedListedIsNoOp: an issue the drainer parked on
// agent-blocked (#862) defers — exit-0 no-op with nothing mutated,
// never a manual arm onto the hold shelf while its blocker stands
// (same courtesy as the already-ready no-op above; the drainer owns
// the unblock, so `factory ready` must not fight it).
func TestReadyBlockedListedIsNoOp(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	logDir := t.TempDir()
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95",
		readyState("OPEN", `{"name":"agent-blocked"}`))
	writeStubData(t, data, "labels-95",
		`{"labels":[{"name":"agent-blocked"}]}`)

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Ready(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	want := "queue: issue #95: already agent-blocked — held until the blocker lands — nothing to change"
	if !containsWholeLine(out, want) {
		t.Fatalf("output missing %q:\n%s", want, out)
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(ghLog, "gh issue edit") != 0 {
		t.Fatalf("blocked-listed ready must not edit anything:\n%s", ghLog)
	}
	if entries, err := os.ReadDir(logDir); err != nil || len(entries) != 0 {
		t.Fatalf("blocked-listed ready must not touch the log dir: %v %v", entries, err)
	}
}

// The queue-state labels come from the env (QUEUE_LABEL_*, read by
// labelsFromEnv), never hardcoded defaults — the rest of the suite
// runs on defaultLabels, so pin a full armed run under overridden
// names, including the kept non-queue label (#794 review).
func TestReadyUsesEnvOverriddenLabels(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	logDir := t.TempDir()
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	t.Setenv("QUEUE_LABEL_READY", "r-ready")
	t.Setenv("QUEUE_LABEL_WORKING", "q-working")
	t.Setenv("QUEUE_LABEL_DONE", "q-done")
	t.Setenv("QUEUE_LABEL_NEEDS_HUMAN", "q-human")
	t.Setenv("QUEUE_LABEL_TRIAGE", "zz-triage")
	// #862: the all-or-nothing env contract extends to Blocked — a
	// five-knob set without it falls back to the defaults wholesale.
	t.Setenv("QUEUE_LABEL_BLOCKED", "b-blocked")
	writeStubData(t, data, "state-95",
		readyState("OPEN", `{"name":"zz-triage"},{"name":"keep:me"}`))
	writeStubData(t, data, "labels-95",
		`{"labels":[{"name":"zz-triage"},{"name":"keep:me"}]}`)

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: labelsFromEnv()}
	out, err := Ready(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"queue: issue #95: relabeled zz-triage → r-ready",
		"queue: issue #95: labels now: keep:me, r-ready",
	} {
		if !containsWholeLine(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "agent-") || strings.Contains(out, "needs-") {
		t.Fatalf("env-overridden ready leaked a default label name:\n%s", out)
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	wantEdit := "gh issue edit 95 --repo mlhamel/factory --remove-label zz-triage --add-label r-ready"
	if !containsWholeLine(ghLog, wantEdit) {
		t.Fatalf("gh log missing %q:\n%s", wantEdit, ghLog)
	}
	if strings.Contains(ghLog, "--remove-label keep:me") {
		t.Fatalf("ready must not strip non-queue labels:\n%s", ghLog)
	}

	logs, err := filepath.Glob(filepath.Join(logDir, "issue-95-*-ready.log"))
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 {
		t.Fatalf("want exactly one ready log in %s, got %v", logDir, logs)
	}
}

func TestReadyArmsEveryNotStartedState(t *testing.T) {
	cases := []struct {
		name        string
		labels      string
		wantRelabel string
		wantEdit    string
		wantNow     string
	}{
		{"needs-triage", `{"name":"needs-triage"}`,
			"queue: issue #95: relabeled needs-triage → agent-ready",
			"gh issue edit 95 --repo mlhamel/factory --remove-label needs-triage --add-label agent-ready",
			"queue: issue #95: labels now: agent-ready"},
		{"needs-human with a kept priority", `{"name":"needs-human"},{"name":"priority:high"}`,
			"queue: issue #95: relabeled needs-human → agent-ready",
			"gh issue edit 95 --repo mlhamel/factory --remove-label needs-human --add-label agent-ready",
			"queue: issue #95: labels now: agent-ready, priority:high"},
		{"needs-triage and needs-human together", `{"name":"needs-triage"},{"name":"needs-human"}`,
			"queue: issue #95: relabeled needs-triage, needs-human → agent-ready",
			"gh issue edit 95 --repo mlhamel/factory --remove-label needs-triage --remove-label needs-human --add-label agent-ready",
			"queue: issue #95: labels now: agent-ready"},
		{"agent-done (re-file a finished run)", `{"name":"agent-done"}`,
			"queue: issue #95: relabeled agent-done → agent-ready",
			"gh issue edit 95 --repo mlhamel/factory --remove-label agent-done --add-label agent-ready",
			"queue: issue #95: labels now: agent-ready"},
		{"bare open issue", "",
			"queue: issue #95: labeled agent-ready",
			"gh issue edit 95 --repo mlhamel/factory --add-label agent-ready",
			"queue: issue #95: labels now: agent-ready"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bin := stubPath(t)
			tokenPath := stubToken(t, bin)
			data := stubGhData(t)
			stubGh(t, bin)
			logDir := t.TempDir()
			t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
			writeStubData(t, data, "state-95", readyState("OPEN", c.labels))
			if c.labels == "" {
				writeStubData(t, data, "labels-95", `{"labels":[]}`)
			} else {
				writeStubData(t, data, "labels-95", fmt.Sprintf(`{"labels":[%s]}`, c.labels))
			}

			env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels}
			out, err := Ready(env, []string{"95"})
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{c.wantRelabel, c.wantNow} {
				if !containsWholeLine(out, want) {
					t.Fatalf("output missing %q:\n%s", want, out)
				}
			}

			ghLog, err := envLog(t, "GH_STUB_LOG")
			if err != nil {
				t.Fatal(err)
			}
			if !containsWholeLine(ghLog, c.wantEdit) {
				t.Fatalf("gh log missing %q:\n%s", c.wantEdit, ghLog)
			}
			if strings.Count(ghLog, "gh issue comment") != 0 {
				t.Fatalf("ready must not comment:\n%s", ghLog)
			}
			if strings.Contains(ghLog, "--remove-label priority:high") {
				t.Fatalf("ready must not strip non-queue labels:\n%s", ghLog)
			}

			logs, err := filepath.Glob(filepath.Join(logDir, "issue-95-*-ready.log"))
			if err != nil {
				t.Fatal(err)
			}
			if len(logs) != 1 {
				t.Fatalf("want exactly one ready log in %s, got %v", logDir, logs)
			}
			logBody, err := os.ReadFile(logs[0])
			if err != nil {
				t.Fatal(err)
			}
			if !containsWholeLine(string(logBody), c.wantRelabel) {
				t.Fatalf("ready log missing the relabel line:\n%s", logBody)
			}
		})
	}
}
