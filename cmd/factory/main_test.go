package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mlhamel/factory/internal/queue"
	"github.com/mlhamel/factory/internal/theme"
)

// ctxLine is the command's context line for a test Env with no dir:
// no git probe runs on an empty RepoDir, so the repo stays
// "(unresolved)" and the dir shows ".".
func ctxLine(repo string) string {
	if repo == "" {
		repo = "(unresolved)"
	}
	return "queue: repo " + repo + " · dir .\n"
}

func TestRunNoArgsShowsTopUsageExit2(t *testing.T) {
	orig := showSign
	defer func() { showSign = orig }()
	showSign = func(io.Writer) string { return "" }
	out, errMsg, code := Run(nil, "factory", &queue.Env{})
	if code != 2 {
		t.Fatalf("exit code: want 2, got %d", code)
	}
	if errMsg != "" {
		t.Fatalf("stderr: want empty, got %q", errMsg)
	}
	if out != topUsage {
		t.Fatalf("stdout must be the top-level usage:\nwant: %q\ngot:  %q", topUsage, out)
	}
}

func TestRunNoArgsPrependsSignAboveUsage(t *testing.T) {
	orig := showSign
	defer func() { showSign = orig }()
	showSign = func(io.Writer) string { return "· sign ·\n\n" }
	out, errMsg, code := Run(nil, "factory", &queue.Env{})
	if code != 2 {
		t.Fatalf("exit code: want 2, got %d", code)
	}
	if errMsg != "" {
		t.Fatalf("stderr: want empty, got %q", errMsg)
	}
	want := "· sign ·\n\n" + topUsage
	if out != want {
		t.Fatalf("the sign must sit above the usage text:\nwant: %q\ngot:  %q", want, out)
	}
}

func TestRunHelpFlagsShowTopUsageExit0(t *testing.T) {
	for _, argv := range [][]string{{"-h"}, {"--help"}} {
		out, errMsg, code := Run(argv, "factory", &queue.Env{})
		if code != 0 {
			t.Fatalf("%v: exit code: want 0, got %d", argv, code)
		}
		if errMsg != "" || out != topUsage {
			t.Fatalf("%v: mismatched output", argv)
		}
	}
}

func TestRunUnknownTopCommand(t *testing.T) {
	out, errMsg, code := Run([]string{"bogus"}, "factory", &queue.Env{})
	if code != 2 {
		t.Fatalf("exit code: want 2, got %d", code)
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
	if errMsg != topUsage {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", topUsage, errMsg)
	}
}

// `factory queue` — the bare removed alias — is just an unknown verb
// now: it dies with the top-level usage on stderr and exit 2 (#705).
func TestRunQueueNoArgsDiesWithTopUsage(t *testing.T) {
	out, errMsg, code := Run([]string{"queue"}, "factory", &queue.Env{})
	if code != 2 {
		t.Fatalf("exit code: want 2, got %d", code)
	}
	if out != "" || errMsg != topUsage {
		t.Fatalf("want empty stdout, topUsage on stderr, got stdout %q stderr %q", out, errMsg)
	}
}

func TestRunCleanUnknownArgDies(t *testing.T) {
	out, errMsg, code := Run([]string{"clean", "--force"}, "factory", &queue.Env{})
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	if out != ctxLine("") {
		t.Fatalf("stdout: want the context line, got %q", out)
	}
	want := "queue: clean: unknown argument '--force'\nusage: factory clean [--apply]\n"
	if errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
}

func TestRunCleanApplyRunsExit0(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "pgrep"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	tokenPath := filepath.Join(t.TempDir(), "gh-app-token")
	if err := os.WriteFile(tokenPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e := &queue.Env{Repo: "x/y", TokenBin: tokenPath, LockFile: filepath.Join(t.TempDir(), "queue.lock")}
	out, errMsg, code := Run([]string{"clean", "--apply"}, "factory", e)
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
	if out != ctxLine("x/y") {
		t.Fatalf("stdout: want the context line, got %q", out)
	}
	if errMsg != "" {
		t.Fatalf("stderr: want empty, got %q", errMsg)
	}
}

func TestRunShowDiesExit1(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	out, errMsg, code := Run([]string{"show", "abc"}, "factory", &queue.Env{})
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	if out != ctxLine("") {
		t.Fatalf("stdout: want the context line, got %q", out)
	}
	want := "queue: show: expected an issue number\nusage: factory show <issue-number> [--tree] [--raw]\n"
	if errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
}

func TestRunLogsDiesExit1(t *testing.T) {
	logDir := t.TempDir()
	out, errMsg, code := Run([]string{"logs", "7"}, "factory", &queue.Env{LogDir: logDir})
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	if out != ctxLine("") {
		t.Fatalf("stdout: want the context line, got %q", out)
	}
	want := "queue: no log file for issue #7\n"
	if errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
}

func TestRunLogsFollowOverrideGetsLine(t *testing.T) {
	orig := follow
	defer func() { follow = orig }()
	follow = nil
	logDir := t.TempDir()
	writeLog := func(n string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(logDir, "issue-"+n+"-20261130-101500.log"), []byte("log\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeLog("7")
	out, errMsg, code := Run([]string{"logs", "7"}, "factory", &queue.Env{LogDir: logDir})
	if code != 0 || errMsg != "" {
		t.Fatalf("code %d stderr %q", code, errMsg)
	}
	want := ctxLine("") + "queue: tailing " + filepath.Join(logDir, "issue-7-20261130-101500.log") + " (Ctrl-C to stop)\n"
	if out != want {
		t.Fatalf("stdout:\nwant: %q\ngot:  %q", want, out)
	}
}

func TestRunLogsFollowOverrideStreams(t *testing.T) {
	orig := follow
	defer func() { follow = orig }()
	logDir := t.TempDir()
	path := filepath.Join(logDir, "issue-7-20261130-101500.log")
	if err := os.WriteFile(path, []byte("log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tailLine := ctxLine("") + "queue: tailing " + path + " (Ctrl-C to stop)\n"
	follow = func(line, file string, raw bool) int {
		if line != tailLine || file != path {
			t.Errorf("follow got line %q file %q", line, file)
		}
		if raw {
			t.Error("follow got raw=true — default `logs` renders")
		}
		return 9
	}
	_, errMsg, code := Run([]string{"logs", "7"}, "factory", &queue.Env{LogDir: logDir})
	if code != 9 {
		t.Fatalf("exit code: want 9 from the overridden follow, got %d", code)
	}
	if errMsg != "" {
		t.Fatalf("stderr: want empty, got %q", errMsg)
	}
}

func TestRunLogsPrefersSessionOverReceipt(t *testing.T) {
	orig := follow
	defer func() { follow = orig }()
	follow = nil
	logDir := t.TempDir()
	session := filepath.Join(logDir, "issue-7-20261210-100000.log")
	for name, body := range map[string]string{
		"issue-7-20261210-121500-resume.log": "receipt\n",
		"issue-7-20261210-100000.log":        "log\n",
	} {
		if err := os.WriteFile(filepath.Join(logDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, errMsg, code := Run([]string{"logs", "7"}, "factory", &queue.Env{LogDir: logDir})
	if code != 0 || errMsg != "" {
		t.Fatalf("code %d stderr %q", code, errMsg)
	}
	want := ctxLine("") + "queue: tailing " + session + " (Ctrl-C to stop)\n"
	if out != want {
		t.Fatalf("stdout:\nwant: %q\ngot:  %q", want, out)
	}
}

func TestRunLogsRawFlagPassthrough(t *testing.T) {
	orig := follow
	defer func() { follow = orig }()
	logDir := t.TempDir()
	path := filepath.Join(logDir, "issue-7-20261130-101500.log")
	if err := os.WriteFile(path, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var sawRaw bool
	follow = func(_, _ string, raw bool) int {
		sawRaw = raw
		return 0
	}
	if _, errMsg, code := Run([]string{"logs", "7", "--raw"}, "factory", &queue.Env{LogDir: logDir}); code != 0 || errMsg != "" || !sawRaw {
		t.Fatalf("logs 7 --raw: want code 0 empty stderr raw=true, got code %d stderr %q raw=%v", code, errMsg, sawRaw)
	}
}

func TestRunStatusDelegates(t *testing.T) {
	e := &queue.Env{UnitDir: t.TempDir()}
	out, errMsg, code := Run([]string{"status"}, "factory", e)
	if errMsg != "" || code != 0 {
		t.Fatalf("stderr %q, code %d", errMsg, code)
	}
	want := ctxLine("") + "queue: not installed — re-run: factory install\n"
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
}

func TestRunStatusJSON(t *testing.T) {
	// The live-session probe pgreps the process table, so on a box
	// actually running a factory conflict session (the drainer's own
	// box) the probe lists it and the bare-JSON assertion races with
	// the workload under test. An unlaunchable pgrep makes the list
	// deterministic: no sessions, claims included via the temp unit
	// dir only.
	e := &queue.Env{UnitDir: t.TempDir(), Pgrep: "factory-test-pgrep-absent"}
	out, errMsg, code := Run([]string{"status", "--json"}, "factory", e)
	if errMsg != "" || code != 0 {
		t.Fatalf("stderr %q, code %d", errMsg, code)
	}
	want := "{\n  \"conflictClaims\": [],\n  \"conflictSessions\": []\n}\n"
	if out != want {
		t.Fatalf("output is not bare JSON:\nwant: %q\ngot:  %q", want, out)
	}
}

func TestRunQueueJSONRejected(t *testing.T) {
	out, errMsg, code := Run([]string{"list", "--json"}, "factory", &queue.Env{Repo: "x/y"})
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	if out != ctxLine("x/y") {
		t.Fatalf("stdout: want the context line, got %q", out)
	}
	if !strings.Contains(errMsg, "--json is only supported by status") {
		t.Fatalf("stderr must reject --json, got %q", errMsg)
	}
}

func TestRunListDieError(t *testing.T) {
	// #1142: the die must come from the prerequisite decision, never
	// from whatever the invoking box keeps on PATH — a box with the
	// real opencode and gh installed passes prereqs and the old test
	// went red. Pin PATH to an empty stub dir so checkPrereqs fails
	// deterministically (no opencode anywhere), then assert the die:
	// any list invocation dies at the prereq stage before any repo
	// access, with or without the tools installed. The message pin
	// assumes opencode is the first prereq checked — a reorder would
	// change the wording, not the guarded behavior.
	t.Setenv("PATH", t.TempDir())
	out, errMsg, code := Run([]string{"list"}, "factory", &queue.Env{Repo: "x/y"})
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	if out != ctxLine("x/y") {
		t.Fatalf("stdout: want the context line, got %q", out)
	}
	if !strings.HasPrefix(errMsg, "queue: ") {
		t.Fatalf("stderr must die-prefix, got %q", errMsg)
	}
	if !strings.Contains(errMsg, "opencode not installed") {
		t.Fatalf("stderr must carry the pinned prereq die, got %q", errMsg)
	}
}

func TestRunQueueWatchStatusWiring(t *testing.T) {
	orig := watchRun
	defer func() { watchRun = orig }()
	calls := 0
	var got queue.WatchSpec
	watchRun = func(spec queue.WatchSpec) (string, string, int) {
		calls++
		got = spec
		return "", "", 9
	}
	env := &queue.Env{UnitDir: t.TempDir()}
	_, errMsg, code := Run([]string{"status", "--watch"}, "factory", env)
	if calls != 1 {
		t.Fatalf("watchRun calls: want 1, got %d", calls)
	}
	if code != 9 {
		t.Fatalf("exit code: want 9 from the overridden watchRun, got %d", code)
	}
	if errMsg != "" {
		t.Fatalf("stderr: want empty, got %q", errMsg)
	}
	if got.Interval != 10*time.Second {
		t.Fatalf("interval: want the 10s default, got %v", got.Interval)
	}
	if got.Render == nil {
		t.Fatal("Render must be set")
	}
	if got.Stdout != os.Stdout {
		t.Fatal("watch mode must stream to os.Stdout")
	}
	frame, rc, err := got.Render()
	if err != nil || rc != 0 {
		t.Fatalf("render: code %d err %v", rc, err)
	}
	want, _, wantCode := runReportOnce(env, "status", nil, ctxLine(""), false)
	if frame != want {
		t.Fatalf("watched output must match the non-watch output:\nwant: %q\ngot:  %q", want, frame)
	}
	if wantCode != 0 {
		t.Fatalf("non-watch code: want 0, got %d", wantCode)
	}
}

func TestRunQueueWatchIntervalFlag(t *testing.T) {
	orig := watchRun
	defer func() { watchRun = orig }()
	var got queue.WatchSpec
	calls := 0
	watchRun = func(spec queue.WatchSpec) (string, string, int) {
		calls++
		got = spec
		return "", "", 0
	}
	cases := []struct {
		argv  []string
		want  time.Duration
		calls int
		die   string
	}{
		{argv: []string{"list", "--watch", "--watch-interval", "3"}, want: 3 * time.Second, calls: 1},
		{argv: []string{"show", "7", "--watch", "--watch-interval=2"}, want: 2 * time.Second, calls: 1},
		{argv: []string{"list", "--watch", "--watch-interval", "1"}, want: 2 * time.Second, calls: 1},
		{argv: []string{"status", "--watch", "--watch-interval"},
			die: "queue: flag --watch-interval requires a value (seconds)\nusage: factory status\n"},
		{argv: []string{"status", "--watch", "--watch-interval", "x"},
			die: "queue: invalid --watch-interval \"x\" (seconds)\nusage: factory status\n"},
	}
	for _, c := range cases {
		calls = 0
		out, errMsg, code := Run(c.argv, "factory", &queue.Env{UnitDir: t.TempDir()})
		if c.die != "" {
			if code != 1 || errMsg != c.die || out != ctxLine("") {
				t.Fatalf("%v: want exit 1 stderr %q, got code %d stderr %q stdout %q",
					c.argv, c.die, code, errMsg, out)
			}
			if calls != 0 {
				t.Fatalf("%v: watchRun must not run when the flags fail to parse", c.argv)
			}
			continue
		}
		if code != 0 || errMsg != "" {
			t.Fatalf("%v: code %d stderr %q", c.argv, code, errMsg)
		}
		if calls != c.calls || got.Interval != c.want {
			t.Fatalf("%v: calls %d interval %v, want %d/%v", c.argv, calls, got.Interval, c.calls, c.want)
		}
	}
}

func TestRunQueueNoWatchLeavesWatchRunAlone(t *testing.T) {
	orig := watchRun
	defer func() { watchRun = orig }()
	calls := 0
	watchRun = func(spec queue.WatchSpec) (string, string, int) {
		calls++
		return "", "", 0
	}
	env := &queue.Env{UnitDir: t.TempDir()}
	out, errMsg, code := Run([]string{"status", "--watch-interval", "9"}, "factory", env)
	if calls != 0 {
		t.Fatalf("watchRun calls without --watch: want 0, got %d", calls)
	}
	if code != 0 || errMsg != "" || out == "" {
		t.Fatalf("non-watch output: code %d stderr %q stdout %q", code, errMsg, out)
	}
}

func TestRunQueueWatchShowRenderMatchesDiePath(t *testing.T) {
	orig := watchRun
	defer func() { watchRun = orig }()
	var got queue.WatchSpec
	watchRun = func(spec queue.WatchSpec) (string, string, int) {
		got = spec
		return "", "", 0
	}
	t.Setenv("PATH", t.TempDir())
	env := &queue.Env{UnitDir: t.TempDir()}
	_, errMsg, code := Run([]string{"show", "7", "--watch"}, "factory", env)
	if code != 0 || errMsg != "" {
		t.Fatalf("code %d stderr %q", code, errMsg)
	}
	_, rcode, rerr := got.Render()
	if rerr == nil || rcode != 0 {
		t.Fatalf("render with no gh: want an error, got %v (code %d)", rerr, rcode)
	}
	_, werr := queue.Show(env, []string{"7"})
	if rerr.Error() != werr.Error() {
		t.Fatalf("watched die output differs:\nwant: %q\ngot:  %q", werr.Error(), rerr.Error())
	}
}

func TestRunSetupHelpFlagsExit0(t *testing.T) {
	for _, flag := range []string{"-h", "--help"} {
		out, errMsg, code := Run([]string{"setup", flag}, "factory", &queue.Env{})
		if code != 0 || errMsg != "" {
			t.Fatalf("%s: want exit 0 stdout, got exit %d stderr %q", flag, code, errMsg)
		}
		if out != queue.CommandHelp("setup") {
			t.Fatalf("%s: stdout is not the setup help:\n%s", flag, out)
		}
	}
}

func TestRunSetupUnknownArgumentDies(t *testing.T) {
	out, errMsg, code := Run([]string{"setup", "bogus"}, "factory", &queue.Env{})
	if code != 1 || out != "" {
		t.Fatalf("want exit 1 without stdout, got exit %d stdout %q", code, out)
	}
	want := "queue: setup: unknown argument \"bogus\"\n" + queue.CommandUsage("setup") + "\n"
	if errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
}

func TestRunSetupToolingRepoRequiresValue(t *testing.T) {
	_, errMsg, code := Run([]string{"setup", "--tooling-repo"}, "factory", &queue.Env{})
	want := "queue: setup: --tooling-repo requires a value\n" + queue.CommandUsage("setup") + "\n"
	if code != 1 || errMsg != want {
		t.Fatalf("want exit 1 stderr %q, got exit %d stderr %q", want, code, errMsg)
	}
}

const runSetupGhStubBody = `if [ "$1" = "--version" ]; then echo "gh version 2.106.0"; exit 0; fi
if [ "$1 $2" = "repo view" ]; then printf '{"nameWithOwner":"x/y"}\n'; exit 0; fi
if [ "$2" = "repos/x/y/installation" ]; then echo "gh api: GET $2: 401 Could not use authentication: A JSON web token could not be decoded" >&2; exit 1; fi
if [ "$2" = "repos/x/y" ]; then echo '{"default_branch":"main"}'; exit 0; fi
case "$2" in repos/x/y/contents/*) exit 0 ;; esac
if [ "$1 $2" = "label list" ]; then echo '[]'; exit 0; fi
if [ "$1 $2" = "label create" ]; then exit 0; fi
exit 1
`

// runSetupWriteKey returns a real 2048-bit RSA PEM written at 0600
// (never the old FAKE-PEM-KEY-NOT-REAL fixture): since #890 the setup
// stage signs its one-mint-walks-the-chain JWT in process, so a key
// that never parses dies the mint before the stage renders.
func runSetupWriteKey(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "app-key.pem")
	pemRaw := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key)})
	if err := os.WriteFile(path, pemRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// runSetupMintStub is the cmd-side stand-in for api.github.com (the
// GITHUB_API root the in-process mint resolves): a one-installation
// list matching the x/y owner, a counted-access_tokens-free token
// grant, and a permissive default for the minted token's repo check.
func runSetupMintStub(t *testing.T) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/app/installations", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `[{"id":301,"account":{"login":"x"}}]`)
	})
	mux.HandleFunc("/app/installations/301/access_tokens", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"token":"tok-301"}`)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"name":"stub"}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("GITHUB_API", srv.URL)
}

// runSetupPrereqStubs drops a git and an always-healthy docker stub
// onto a fixture PATH: the #936 prereq stage runs first in every setup
// pass, so a PATH without both stops the pass at the prereqs. The
// docker stub answers the info probe with a healthy daemon line and
// exits 0 for everything else, keeping the sandbox preflight's image
// look-ups present.
func runSetupPrereqStubs(t *testing.T, bin string) {
	t.Helper()
	for _, stub := range [][2]string{
		{"git", "#!/bin/sh\nexit 0\n"},
		{"docker", "#!/bin/sh\ncase $1 in info) echo 'version=29.10.1';; esac\nexit 0\n"},
	} {
		if err := os.WriteFile(filepath.Join(bin, stub[0]), []byte(stub[1]), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRunSetupNoInstallRunsExit0(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	runSetupPrereqStubs(t, bin)
	if err := os.WriteFile(filepath.Join(bin, "gh"),
		[]byte("#!/bin/sh\n"+runSetupGhStubBody), 0o755); err != nil {
		t.Fatal(err)
	}
	tokenPath := filepath.Join(t.TempDir(), "gh-app-token")
	if err := os.WriteFile(tokenPath, []byte("#!/bin/sh\nif [ \"$1\" = token ]; then printf 'v1.stub-installation-token\\n'; exit 0; fi\nif [ \"$1\" = gh ]; then shift; exec gh \"$@\"; fi\nexit 9\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// #746: an absent App key is an action item that flips setup to
	// exit 2, so the fixture presents its own 0600 key instead of
	// leaning on the runner's ambient GITHUB_APP_KEY_FILE. It must be
	// a parseable PEM: the #890 setup stage mints in process (the
	// pair's JWT is signed here, not through the TokenBin stub).
	keyPath := runSetupWriteKey(t)
	t.Setenv("GITHUB_APP_KEY_FILE", keyPath)
	// #883: same hermeticity as the key — appCredentialsResolve reads
	// the App id from the ambient env before any conf fallback, so pin
	// it or the pass only reads clean where the invoking shell leaks
	// one in (CI runners: "the App id is not on record", exit 2).
	t.Setenv("GITHUB_APP_ID", "999999")
	// #890: the pair's mint resolves /app/installations against a
	// local API stand-in, never the real api.github.com.
	runSetupMintStub(t)
	repoDir := t.TempDir()
	e := &queue.Env{Repo: "x/y", RepoDir: repoDir, TokenBin: tokenPath}
	out, errMsg, code := Run([]string{"setup", "--no-install"}, "factory", e)
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d stderr %q", code, errMsg)
	}
	for _, frag := range []string{
		"queue: setup for x/y",
		"app: installed on x/y (installation token minted)",
		"template: created .github/ISSUE_TEMPLATE/agent-task.md",
		"label-state: reconciled by the drainer pass on x/y — no per-repo files required",
		"units: skipped (--no-install)",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("stdout missing %q:\n%s", frag, out)
		}
	}
	if errMsg != "add the drainer later with: factory install\n" {
		t.Fatalf("stderr (hint): %q", errMsg)
	}
	body, err := os.ReadFile(filepath.Join(repoDir, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "in `mlhamel/factory`, label `needs-triage`") {
		t.Fatalf("AGENTS.md:\n%s", body)
	}
}

// Every promoted verb at the top level reaches runQueue with argv
// untouched: dispatched verbs print their help page and exit 0, verbs
// with no help page (bare `sandbox`) die with the one-line usage
// (issue #705).
func TestRunQueueVerbsTopLevelHelp(t *testing.T) {
	for verb := range queueVerbs {
		topOut, topErr, topCode := Run([]string{verb, "--help"}, "factory", &queue.Env{})
		if queue.Dispatched(verb) {
			if topCode != 0 || topOut == "" {
				t.Fatalf("%s --help: want exit 0 stdout, got exit %d stdout %q stderr %q",
					verb, topCode, topOut, topErr)
			}
		} else {
			if topCode != 2 || topOut != "" || topErr == "" {
				t.Fatalf("%s --help: want exit 2 one-liner, got exit %d stdout %q stderr %q",
					verb, topCode, topOut, topErr)
			}
		}
	}
}

// topUsage pins the palette without `queue` and no `factory queue`
// forms anywhere (issue #705).
func TestTopUsageHasNoFactoryQueueForms(t *testing.T) {
	if strings.Contains(topUsage, "|queue|") {
		t.Fatalf("topUsage palette must not name the removed queue verb:\n%s", topUsage)
	}
	if strings.Contains(topUsage, "factory queue") {
		t.Fatalf("topUsage must not carry stale factory-queue forms:\n%s", topUsage)
	}
}

// #746 --check with --no-install is a contradiction: a verification
// pass has no install step to skip. The CLI rejects the pair up front,
// exit 1 with the standard argument error and usage on stderr.
func TestRunSetupCheckAndNoInstallMutuallyExclusive(t *testing.T) {
	out, errMsg, code := Run([]string{"setup", "--check", "--no-install"}, "factory", &queue.Env{})
	want := "queue: setup: --check and --no-install are mutually exclusive\n" + queue.CommandUsage("setup") + "\n"
	if code != 1 || out != "" || errMsg != want {
		t.Fatalf("want exit 1, usage-only stderr — got exit %d stdout %q stderr %q (want stderr %q)",
			code, out, errMsg, want)
	}
}

// #746 --check on an untouched checkout runs read-only and comes back
// with an action-required exit: the report on stdout lists every
// artifact setup would create, and nothing is written anywhere.
// Automation turns on the exit code; a human reads the rows.
func TestRunSetupCheckFreshRepoExits2WithReport(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	runSetupPrereqStubs(t, bin)
	if err := os.WriteFile(filepath.Join(bin, "gh"),
		[]byte("#!/bin/sh\n"+runSetupGhStubBody), 0o755); err != nil {
		t.Fatal(err)
	}
	tokenPath := filepath.Join(t.TempDir(), "gh-app-token")
	if err := os.WriteFile(tokenPath, []byte("#!/bin/sh\nif [ \"$1\" = token ]; then printf 'v1.stub-installation-token\\n'; exit 0; fi\nif [ \"$1\" = gh ]; then shift; exec gh \"$@\"; fi\nexit 9\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Parseable: the #890 --check pins the github-app row through the
	// in-process pair mint, so a non-PEM die would flip it unresolved.
	keyPath := runSetupWriteKey(t)
	t.Setenv("GITHUB_APP_KEY_FILE", keyPath)
	// #883: same hermeticity as the key — appCredentialsResolve reads
	// the App id from the ambient env before any conf fallback, so pin
	// it or the pass only reads clean where the invoking shell leaks
	// one in (CI runners: "the App id is not on record", exit 2).
	t.Setenv("GITHUB_APP_ID", "999999")
	runSetupMintStub(t)
	e := &queue.Env{
		Repo:     "x/y",
		RepoDir:  t.TempDir(),
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		TokenBin: tokenPath,
	}
	out, errMsg, code := Run([]string{"setup", "--check"}, "factory", e)
	if code != 2 || errMsg != "" {
		t.Fatalf("--check on a fresh repo: want exit 2 with an empty stderr, got exit %d stderr %q", code, errMsg)
	}
	for _, frag := range []string{
		"queue: setup for x/y",
		// the credential preflights still read: the app is installed, the
		// key sits at its fixture path in mode 600.
		"app: installed on x/y (installation token minted)",
		"key: present at",
		"queue: setup report",
		"  labels: absent — run: factory setup",
		"  agents: absent — run: factory setup",
		"  template: absent — run: factory setup",
		"  label-state: ✓",
		"  config: absent — run: factory setup",
		"  units: absent — run: factory install",
		"queue: setup action required (5)",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("--check report missing %q:\n%s", frag, out)
		}
	}
	if _, err := os.Stat(filepath.Join(e.RepoDir, "factory.toml")); !os.IsNotExist(err) {
		t.Fatalf("--check must not scaffold factory.toml, stat: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.RepoDir, "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatalf("--check must not scaffold AGENTS.md, stat: %v", err)
	}
}

func TestRunStatsWatchIntervalRouting(t *testing.T) {
	orig := watchRun
	defer func() { watchRun = orig }()
	var got queue.WatchSpec
	calls := 0
	watchRun = func(spec queue.WatchSpec) (string, string, int) {
		calls++
		got = spec
		return "", "", 0
	}
	t.Setenv("QUEUE_COST_FILE", "")
	t.Setenv("HOME", t.TempDir())
	cases := []struct {
		argv []string
		want time.Duration
		die  string
	}{
		{argv: []string{"stats", "810", "--watch", "--watch-interval", "3"}, want: 3 * time.Second},
		{argv: []string{"stats", "810", "--watch", "--watch-interval=3"}, want: 3 * time.Second},
		{argv: []string{"stats", "810", "--watch", "--watch-interval", "1"}, want: 2 * time.Second},
		{argv: []string{"stats", "810", "--watch", "--watch-interval", "x"},
			die: "queue: invalid --watch-interval \"x\" (seconds)\nusage: factory stats [flags] [<job>]\n"},
		{argv: []string{"stats", "--watch"},
			die: "queue: stats: --watch watches one job — give the job number to watch\nusage: factory stats [flags] [<job>]\n"},
		{argv: []string{"stats", "810", "--watch", "--json"},
			die: "queue: stats: --json cannot be combined with the 810 argument — the job view prints text, not JSON\nusage: factory stats [flags] [<job>]\n"},
	}
	for _, c := range cases {
		calls = 0
		env := &queue.Env{UnitDir: t.TempDir(), Repo: "mlhamel/factory", Root: t.TempDir(), LogDir: t.TempDir()}
		out, errMsg, code := Run(c.argv, "factory", env)
		if c.die != "" {
			if code != 1 || errMsg != c.die || out != ctxLine("mlhamel/factory") {
				t.Fatalf("%v: want exit 1 stderr %q, got code %d stderr %q stdout %q",
					c.argv, c.die, code, errMsg, out)
			}
			if calls != 0 {
				t.Fatalf("%v: watchRun must not run when the watch is refused", c.argv)
			}
			continue
		}
		if code != 0 || errMsg != "" {
			t.Fatalf("%v: code %d stderr %q", c.argv, code, errMsg)
		}
		if calls != 1 || got.Interval != c.want {
			t.Fatalf("%v: calls %d interval %v, want 1/%v", c.argv, calls, got.Interval, c.want)
		}
	}
}

func TestRunWatchBrassDialWiring(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	orig := watchRun
	defer func() { watchRun = orig }()
	var got queue.WatchSpec
	watchRun = func(spec queue.WatchSpec) (string, string, int) {
		got = spec
		return "", "", 0
	}
	// os.Stdout is not a TTY in tests, so the palette Run probes is
	// the zero one: no dial installs, watched pipes stay untouched.
	env := &queue.Env{UnitDir: t.TempDir()}
	Run([]string{"status", "--watch"}, "factory", env)
	if got.DialFace != nil {
		t.Fatalf("palette off must ship no dial face, got %p", got.DialFace)
	}

	// palette on: the brass face rides under the frame, sweeping
	// ping-pong on the raw step.
	origProbe := theme.Probe
	defer func() { theme.Probe = origProbe }()
	theme.Probe = func(io.Writer) bool { return true }
	Run([]string{"status", "--watch"}, "factory", env)
	if got.DialFace == nil {
		t.Fatalf("palette on wants the brass dial installed on the report spec")
	}
	face := got.DialFace(0)
	if !strings.Contains(face, "⟨") || !strings.Contains(face, "◆") ||
		!strings.Contains(face, string(rune(0x1b))) {
		t.Fatalf("face(0) wants a colored manometer, got %q", face)
	}
	if got.DialFace(14) != got.DialFace(16) {
		t.Fatalf("want mirrored ping-pong: face(14) != face(16)")
	}
	if got.DialFace(0) != got.DialFace(30) {
		t.Fatalf("want a closed period: face(0) != face(30)")
	}

	// the same face installs on the stats watch too
	env = &queue.Env{UnitDir: t.TempDir(), Repo: "mlhamel/factory", Root: t.TempDir(), LogDir: t.TempDir()}
	t.Setenv("QUEUE_COST_FILE", "")
	t.Setenv("HOME", t.TempDir())
	Run([]string{"stats", "810", "--watch"}, "factory", env)
	if got.DialFace == nil {
		t.Fatalf("palette on wants the brass dial installed on the stats spec")
	}
	sweep := got.DialFace(3)
	if sweep == got.DialFace(4) {
		t.Fatalf("the needle must move as the step advances")
	}
}
