package main

import (
	"errors"
	"testing"

	"github.com/mlhamel/factory/internal/changelog"
	"github.com/mlhamel/factory/internal/queue"
)

var changelogVerbs = []string{"fold", "aggregate", "pending"}

// stubChangelogRunners swaps both changelog runners for one stub so every
// verb loop subtest exercises its stub no matter which runner its verb
// dispatches to.
func stubChangelogRunners(t *testing.T, stub func() (changelog.Result, error)) {
	t.Helper()
	origFold, origPending := foldRun, pendingRun
	foldRun, pendingRun = stub, stub
	t.Cleanup(func() {
		foldRun, pendingRun = origFold, origPending
	})
}

func TestChangelogUsageFormsExit0(t *testing.T) {
	want := "usage: factory changelog fold|aggregate|pending\n"
	for _, argv := range [][]string{{"changelog"}, {"changelog", "-h"}, {"changelog", "--help"}} {
		out, errMsg, code := Run(argv, "factory", &queue.Env{})
		if code != 0 {
			t.Fatalf("exit code for %v: want 0, got %d", argv, code)
		}
		if out != want {
			t.Fatalf("stdout for %v:\nwant: %q\ngot:  %q", argv, want, out)
		}
		if errMsg != "" {
			t.Fatalf("stderr for %v: want empty, got %q", argv, errMsg)
		}
	}
}

func TestChangelogUnknownSubcommand(t *testing.T) {
	out, errMsg, code := Run([]string{"changelog", "bogus"}, "factory", &queue.Env{})
	if code != 2 {
		t.Fatalf("exit code: want 2, got %d", code)
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
	want := "usage: factory changelog fold|aggregate|pending\nchangelog: unknown subcommand: bogus (try 'factory changelog fold')\n"
	if errMsg != want {
		t.Fatalf("stderr must lead with the usage and name the verb:\nwant: %q\ngot:  %q", want, errMsg)
	}
	_, errMsg, _ = Run([]string{"changelog", "bogus"}, "oc", &queue.Env{})
	wantOC := "usage: oc changelog fold|aggregate|pending\nchangelog: unknown subcommand: bogus (try 'oc changelog fold')\n"
	if errMsg != wantOC {
		t.Fatalf("the label must interpolate into the usage and try line:\nwant: %q\ngot:  %q", wantOC, errMsg)
	}
}

func TestChangelogFoldAndAggregateRejectExtraArgs(t *testing.T) {
	for _, verb := range changelogVerbs {
		t.Run(verb, func(t *testing.T) {
			stubChangelogRunners(t, func() (changelog.Result, error) {
				t.Fatal(verb + " must not run when it takes extra arguments")
				return changelog.Result{}, nil
			})
			out, errMsg, code := Run([]string{"changelog", verb, "extra"}, "factory", &queue.Env{})
			if code != 1 {
				t.Fatalf("exit code: want 1, got %d", code)
			}
			if out != "" {
				t.Fatalf("stdout: want empty, got %q", out)
			}
			want := "changelog: " + verb + " takes no arguments\nusage: factory changelog fold|aggregate|pending\n"
			if errMsg != want {
				t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
			}
		})
	}
}

func TestChangelogFoldAndAggregatePrefixesStdoutAndEachWarning(t *testing.T) {
	for _, verb := range changelogVerbs {
		t.Run(verb, func(t *testing.T) {
			stubChangelogRunners(t, func() (changelog.Result, error) {
				return changelog.Result{
					Stdout: "folded 2 fragment(s) into CHANGELOG.md\n",
					Warnings: []string{
						"warning: fragment 0ddba11 references 0ddba11, which is not reachable from origin/master HEAD",
						"WARNING: prettier not on PATH; CHANGELOG.md was folded but not reflowed",
					},
				}, nil
			})
			out, errMsg, code := Run([]string{"changelog", verb}, "factory", &queue.Env{})
			if code != 0 {
				t.Fatalf("exit code: want 0, got %d", code)
			}
			wantOut := "changelog: folded 2 fragment(s) into CHANGELOG.md\n"
			if out != wantOut {
				t.Fatalf("stdout must carry the changelog lead:\nwant: %q\ngot:  %q", wantOut, out)
			}
			wantMsg := "changelog: warning: fragment 0ddba11 references 0ddba11, which is not reachable from origin/master HEAD\n" +
				"changelog: WARNING: prettier not on PATH; CHANGELOG.md was folded but not reflowed\n"
			if errMsg != wantMsg {
				t.Fatalf("warnings must print one prefixed line each:\nwant: %q\ngot:  %q", wantMsg, errMsg)
			}
		})
	}
}

func TestChangelogFoldAndAggregateNoopKeepsScriptBytes(t *testing.T) {
	for _, verb := range changelogVerbs {
		t.Run(verb, func(t *testing.T) {
			stubChangelogRunners(t, func() (changelog.Result, error) {
				return changelog.Result{Stdout: "no fragments in changelog.d/ — nothing to fold\n"}, nil
			})
			out, errMsg, code := Run([]string{"changelog", verb}, "factory", &queue.Env{})
			if code != 0 {
				t.Fatalf("exit code: want 0, got %d", code)
			}
			wantOut := "changelog: no fragments in changelog.d/ — nothing to fold\n"
			if out != wantOut {
				t.Fatalf("stdout:\nwant: %q\ngot:  %q", wantOut, out)
			}
			if errMsg != "" {
				t.Fatalf("stderr: want empty, got %q", errMsg)
			}
		})
	}
}

func TestChangelogFoldAndAggregateSurfacesFoldErrors(t *testing.T) {
	for _, verb := range changelogVerbs {
		t.Run(verb, func(t *testing.T) {
			stubChangelogRunners(t, func() (changelog.Result, error) {
				return changelog.Result{
					Stdout:   "folded 1 fragment(s) into CHANGELOG.md\n",
					Warnings: []string{"warning: fragment ff00aa1 references ff00aa1, which is not reachable from origin/master HEAD"},
				}, errors.New("prettier --write failed; CHANGELOG.md is folded but not reflowed")
			})
			out, errMsg, code := Run([]string{"changelog", verb}, "factory", &queue.Env{})
			if code != 1 {
				t.Fatalf("exit code: want 1, got %d", code)
			}
			wantOut := "changelog: folded 1 fragment(s) into CHANGELOG.md\n"
			if out != wantOut {
				t.Fatalf("the folded line must survive an error exit:\nwant: %q\ngot:  %q", wantOut, out)
			}
			wantMsg := "changelog: warning: fragment ff00aa1 references ff00aa1, which is not reachable from origin/master HEAD\n" +
				"changelog: prettier --write failed; CHANGELOG.md is folded but not reflowed\n"
			if errMsg != wantMsg {
				t.Fatalf("warnings must precede the die line:\nwant: %q\ngot:  %q", wantMsg, errMsg)
			}
		})
	}
}

func TestChangelogFoldAndAggregateErrorWithoutStdoutStaysBare(t *testing.T) {
	for _, verb := range changelogVerbs {
		t.Run(verb, func(t *testing.T) {
			stubChangelogRunners(t, func() (changelog.Result, error) {
				return changelog.Result{}, errors.New("no CHANGELOG.md at /tmp/nowhere")
			})
			out, errMsg, code := Run([]string{"changelog", verb}, "factory", &queue.Env{})
			if code != 1 {
				t.Fatalf("exit code: want 1, got %d", code)
			}
			if out != "" {
				t.Fatalf("an empty fold stdout must not gain a bare changelog lead: got %q", out)
			}
			wantMsg := "changelog: no CHANGELOG.md at /tmp/nowhere\n"
			if errMsg != wantMsg {
				t.Fatalf("stderr:\nwant: %q\ngot:  %q", wantMsg, errMsg)
			}
		})
	}
}

func TestChangelogPendingDispatchesToPendingRunner(t *testing.T) {
	origFold, origPending := foldRun, pendingRun
	defer func() { foldRun, pendingRun = origFold, origPending }()
	foldRun = func() (changelog.Result, error) {
		t.Fatal("pending dispatched into the fold runner")
		return changelog.Result{}, nil
	}
	pendingRun = func() (changelog.Result, error) {
		return changelog.Result{Stdout: "no pending fragments in changelog.d/ — everything is folded\n"}, nil
	}
	out, errMsg, code := Run([]string{"changelog", "pending"}, "factory", &queue.Env{})
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
	wantOut := "changelog: no pending fragments in changelog.d/ — everything is folded\n"
	if out != wantOut {
		t.Fatalf("stdout:\nwant: %q\ngot:  %q", wantOut, out)
	}
	if errMsg != "" {
		t.Fatalf("stderr: want empty, got %q", errMsg)
	}
}
