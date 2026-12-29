package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/queue"
)

// stubTools wires the tools checkPrereqs probes plus an executable
// token path: WithTarget rebuilds the Env from the environment, so the
// target-flag tests pin every knob the rebuild re-derives.
func stubTools(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	for _, tool := range []struct{ name, body string }{
		// #1217: the gh stub's issue-list mode must carry a valid empty
		// payload — a failed call dies loudly through List now, so an
		// empty stdout can no longer ride through as an empty board.
		{"gh", "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'gh version 2.103.1'; fi\nif [ \"$1\" = \"issue\" ] && [ \"$2\" = \"list\" ]; then echo '[]'; fi\nexit 0\n"},
		{"opencode", "#!/bin/sh\nexit 0\n"},
	} {
		if err := os.WriteFile(filepath.Join(bin, tool.name), []byte(tool.body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// #881's mint-first contract: the helper's token mode must print a
	// token before any gh spawn, mirroring main_test.go's fixture.
	token := filepath.Join(bin, "gh-app-token")
	if err := os.WriteFile(token, []byte("#!/bin/sh\nif [ \"$1\" = token ]; then printf 'v1.stub-installation-token\\n'; exit 0; fi\nif [ \"$1\" = gh ]; then shift; exec gh \"$@\"; fi\nexit 9\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QUEUE_GH_APP_TOKEN", token)
}

func TestQueueRepoFlagOverridesEnv(t *testing.T) {
	stubTools(t)
	t.Setenv("QUEUE_REPO_DIR", "")
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	out, errMsg, code := Run([]string{"list", "--repo", "a/b"}, "factory", &queue.Env{Repo: "x/y"})
	if code != 0 || errMsg != "" {
		t.Fatalf("code %d stderr %q", code, errMsg)
	}
	want := "queue: repo a/b · dir " + cwd + "\nfactory list (a/b)\n"
	if !strings.HasPrefix(out, want) {
		t.Fatalf("stdout must open with the flag ctxLine and the flagged list header:\nwant prefix %q\ngot:  %q", want, out)
	}
}

func TestQueueDirFlagTargetsAnotherCheckout(t *testing.T) {
	stubTools(t)
	t.Setenv("QUEUE_REPO", "")
	dir := t.TempDir()
	out, errMsg, code := Run([]string{"list", "--dir", dir}, "factory", &queue.Env{Repo: "x/y"})
	if code != 1 {
		t.Fatalf("exit code: want 1 (the dir has no origin to discover), got %d", code)
	}
	want := "queue: repo (unresolved) · dir " + dir + "\n"
	if out != want {
		t.Fatalf("stdout:\nwant: %q\ngot:  %q", want, out)
	}
	if !strings.Contains(errMsg, "cannot resolve the repo") {
		t.Fatalf("stderr must name the missed discovery: %q", errMsg)
	}
}

func TestQueueTargetFlagEqualsForms(t *testing.T) {
	stubTools(t)
	dir := t.TempDir()
	out, errMsg, code := Run([]string{"list", "--repo=a/b", "--dir=" + dir}, "factory", &queue.Env{})
	if code != 0 || errMsg != "" {
		t.Fatalf("code %d stderr %q", code, errMsg)
	}
	want := "queue: repo a/b · dir " + dir + "\n"
	if !strings.HasPrefix(out, want) {
		t.Fatalf("stdout must open with the target line:\nwant prefix %q\ngot:  %q", want, out)
	}
}

func TestQueueTargetFlagRequiresValue(t *testing.T) {
	for _, tc := range []struct{ argv, hint string }{
		{"--repo", "owner/repo"},
		{"--dir", "path to the repo checkout"},
	} {
		out, errMsg, code := Run([]string{"list", tc.argv}, "factory", &queue.Env{})
		if code != 1 {
			t.Fatalf("%s: exit code: want 1, got %d", tc.argv, code)
		}
		want := "queue: flag " + tc.argv + " requires a value (" + tc.hint + ")\n" + queue.CommandUsage("list") + "\n"
		if errMsg != want {
			t.Fatalf("%s stderr:\nwant: %q\ngot:  %q", tc.argv, want, errMsg)
		}
		if out != ctxLine("") {
			t.Fatalf("%s: stdout: want the context line, got %q", tc.argv, out)
		}
	}
}

func TestQueueShowPositionalSurvivesTargetFlags(t *testing.T) {
	stubTools(t)
	t.Setenv("QUEUE_REPO_DIR", "")
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	out, errMsg, code := Run([]string{"show", "--repo", "a/b", "7"}, "factory", &queue.Env{})
	if code != 0 || errMsg != "" {
		t.Fatalf("code %d stderr %q", code, errMsg)
	}
	if !strings.Contains(out, "factory show #7 (a/b)") {
		t.Fatalf("stdout must open with the flagged show header:\n%s", out)
	}
	if !strings.HasPrefix(out, "queue: repo a/b · dir "+cwd+"\n") {
		t.Fatalf("stdout must open with the context line:\n%s", out)
	}
}

func TestParseTargetArgsStripsVerbose(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		verbose bool
		rest    string
	}{
		{"flag first", []string{"--verbose", "run", "build it"}, true, "run build it"},
		{"flag last", []string{"show", "42", "--verbose"}, true, "show 42"},
		{"flag mid", []string{"clean", "--apply", "--verbose"}, true, "clean --apply"},
		{"plain verb", []string{"review", "7"}, false, "review 7"},
		{"exact match only", []string{"run", "--verbose=1"}, false, "run --verbose=1"},
		{"v flag last", []string{"show", "42", "-v"}, true, "show 42"},
		{"v flag mid", []string{"status", "--repo", "a/b", "-v"}, true, "status"},
		{"v has no value form", []string{"run", "-v=1"}, false, "run -v=1"},
	}
	for _, tc := range cases {
		flags, rest, err := parseTargetArgs(tc.args)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if flags.verbose != tc.verbose {
			t.Errorf("%s: verbose = %v, want %v", tc.name, flags.verbose, tc.verbose)
		}
		if got := strings.Join(rest, " "); got != tc.rest {
			t.Errorf("%s: rest = %q, want %q", tc.name, got, tc.rest)
		}
	}
}

// captureStderr runs f with the process stderr redirected into a
// pipe and returns everything written; nothing leaks to the harness
// stderr, and the real stderr is restored even on failure.
func captureStderr(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	defer func() {
		os.Stderr = old
		w.Close()
		r.Close()
	}()
	f()
	w.Close()
	buf := new(bytes.Buffer)
	if _, err := io.Copy(buf, r); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestQueueListVerbosePlumbsDetailLine(t *testing.T) {
	stubTools(t)
	var out, errMsg string
	var code int
	captureStderr(t, func() {
		out, errMsg, code = Run([]string{"list", "--repo", "a/b", "--verbose"}, "factory", &queue.Env{Repo: "x/y"})
	})
	if code != 0 || errMsg != "" {
		t.Fatalf("code %d stderr %q", code, errMsg)
	}
	if !strings.Contains(out, "list detail: the log path per issue is the newest session log in ") {
		t.Fatalf("the --verbose flag must reach the queue verb as detail lines:\n%s", out)
	}
}

func TestQueueListVFlagTracesToStderr(t *testing.T) {
	stubTools(t)
	var out, errMsg string
	var code int
	trace := captureStderr(t, func() {
		out, errMsg, code = Run([]string{"list", "--repo", "a/b", "-v"}, "factory", &queue.Env{Repo: "x/y"})
	})
	if code != 0 || errMsg != "" {
		t.Fatalf("code %d stderr %q", code, errMsg)
	}
	if !strings.Contains(out, "list detail: the log path per issue is the newest session log in ") {
		t.Fatalf("the -v flag must keep the stdout detail lines:\n%s", out)
	}
	if !strings.Contains(trace, "queue: list: verbose") {
		t.Fatalf("`-v` must trace to stderr:\n%s", trace)
	}
	if !strings.Contains(trace, "queue: list: done — ") {
		t.Fatalf("the trace must end with the summary:\n%s", trace)
	}
}

func TestQueueRunStreamsContextLineFirst(t *testing.T) {
	stubTools(t)
	dir := t.TempDir()
	token := filepath.Join(t.TempDir(), "gh-app-token")
	if err := os.WriteFile(token, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	origFollow := follow
	follow = nil
	defer func() { follow = origFollow }()
	buf := &bytes.Buffer{}
	e := &queue.Env{
		Progress: buf,
		Repo:     "a/b",
		RepoDir:  dir,
		LockFile: filepath.Join(dir, "queue.lock"),
		LogDir:   filepath.Join(dir, "logs"),
		TokenBin: token,
	}
	out, errMsg, code := Run([]string{"run"}, "factory", e)
	if code != 0 || errMsg != "" {
		t.Fatalf("code %d stderr %q", code, errMsg)
	}
	skipWant := "queue: no origin remote in " + dir + " — skipping this pass\n" +
		"queue: checkout not ready — skipping this pass\n"
	if out != skipWant {
		t.Fatalf("run output:\nwant: %q\ngot:  %q", skipWant, out)
	}
	got := buf.String()
	want := "queue: repo a/b · dir " + dir + "\n"
	if !strings.HasPrefix(got, want) {
		t.Fatalf("the run progress must open with the context line naming the checkout:\nwant prefix %q\ngot:  %q", want, got)
	}
}

func TestQueueDirFlagBeatsQueueRepoDir(t *testing.T) {
	stubTools(t)
	t.Setenv("QUEUE_REPO", "")
	dir := t.TempDir()
	t.Setenv("QUEUE_REPO_DIR", filepath.Join(dir, "not-this"))
	out, errMsg, code := Run([]string{"list", "--dir", dir}, "factory", &queue.Env{})
	if code != 1 {
		t.Fatalf("exit code: want 1 (the flag dir has no origin to discover), got %d", code)
	}
	want := "queue: repo (unresolved) · dir " + dir + "\n"
	if out != want {
		t.Fatalf("stdout:\nwant: %q\ngot:  %q", want, out)
	}
	if !strings.Contains(errMsg, "cannot resolve the repo") {
		t.Fatalf("stderr must name the missed discovery: %q", errMsg)
	}
}

func TestQueueRepeatedTargetFlagsLastWins(t *testing.T) {
	stubTools(t)
	t.Setenv("QUEUE_REPO_DIR", "")
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	out, errMsg, code := Run([]string{"list", "--repo", "x/y", "--repo", "a/b"}, "factory", &queue.Env{})
	if code != 0 || errMsg != "" {
		t.Fatalf("code %d stderr %q", code, errMsg)
	}
	want := "queue: repo a/b · dir " + cwd + "\nfactory list (a/b)\n"
	if !strings.HasPrefix(out, want) {
		t.Fatalf("stdout must open with the last --repo's context line and header:\nwant prefix %q\ngot:  %q", want, out)
	}
}
