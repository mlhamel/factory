package setup

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/mlhamel/factory/internal/spinner"
)

// #1260 test surface. Two hermetic layers over the ship gate:
//
//   - seam fixtures: the git, PR and stdout seams are fakes, so every
//     rail and flow runs from scripted git output with no repo on
//     disk;
//   - real-checkout fixtures: a handful of rails and the granted flow
//     run against a throwaway git repo with the default shipRunGit —
//     the exact-files-committed promise only counts when the real
//     binary confirms it.
//
// The full-Setup fixtures close the top: the ask fires from Setup
// itself, once, and --check stays silent.

// shipPin swaps a package var for the test and restores it at cleanup.
func shipPin[T any](t *testing.T, v *T, val T) {
	t.Helper()
	old := *v
	*v = val
	t.Cleanup(func() { *v = old })
}

// shipSp is a fresh inert spinner for shipGate/shipOrFinish calls —
// the gate only Stops it, and Stop is a no-op on an inert spinner.
func shipSp() *spinner.Spinner { return spinner.Start("ship fixture") }

// shipDate pins the branch-date seam and reports the branch the gate
// derives from it.
func shipDate(t *testing.T) string {
	t.Helper()
	pin := time.Date(2026, 12, 31, 10, 30, 0, 0, time.UTC)
	shipPin(t, &shipNow, func() time.Time { return pin })
	return "chore/setup-2026-12-31"
}

// fakeGit stands in for shipRunGit: every call is recorded and the
// scripted reply answers by subcommand.
type fakeGit struct {
	// porcelain answers the status call; the granted flows need the
	// seeded paths to line up with the pass feeding the gate.
	porcelain string
	calls     [][]string
	script    func(args []string) (string, error)
}

func (g *fakeGit) run(_ string, args ...string) (string, error) {
	g.calls = append(g.calls, args)
	// porcelain pre-empts the script for status reads: a rail test
	// stages a status answer and scripts every later call into an
	// error ("no rail past status should run").
	if args[0] == "status" && g.porcelain != "" {
		return g.porcelain, nil
	}
	return g.script(args)
}

// argv renders the recorded calls for want-sequence comparisons.
func (g *fakeGit) argv() []string {
	var out []string
	for _, c := range g.calls {
		out = append(out, strings.Join(c, " "))
	}
	return out
}

func (g *fakeGit) ran(head string) bool {
	for _, c := range g.calls {
		if c[0] == head {
			return true
		}
	}
	return false
}

// shipPrCall records one shipPrFn invocation.
type shipPrCall struct {
	repo, base, branch, title, body string
}

// happyGit scripts the porcelain and refs of a seeded three-file
// worktree on branch main with origin/main as its default.
func happyGit() *fakeGit {
	g := &fakeGit{
		// ?? for the two created files, " M" for the appended
		// boundary — both classes a pass leaves.
		porcelain: "?? AGENTS.md\n M .github/ISSUE_TEMPLATE/agent-task.md\n?? factory.toml\n",
	}
	g.script = func(args []string) (string, error) {
		switch {
		case args[0] == "status":
			return g.porcelain, nil
		// the rails run `rev-parse --abbrev-ref HEAD|origin/HEAD`:
		// the symbol sits in args[2], not args[1].
		case args[0] == "rev-parse" && args[2] == "HEAD":
			return "main", nil
		case args[0] == "rev-parse":
			return "origin/main", nil
		case args[0] == "branch":
			return "", nil
		default: // checkout, add, commit, push
			return "", nil
		}
	}
	return g
}

// shipExpect lists the git calls a granted ship makes, in order.
func shipExpect(branch string, paths ...string) []string {
	return []string{
		"status --porcelain -uall",
		"rev-parse --abbrev-ref HEAD",
		"rev-parse --abbrev-ref origin/HEAD",
		"branch --list " + branch,
		"checkout -b " + branch,
		"add -- " + strings.Join(paths, " "),
		"commit -m " + shipCommitTitle,
		"push -u origin " + branch,
	}
}

func TestShipRailsRefuseWithoutMutating(t *testing.T) {
	branch := shipDate(t)
	paths := []string{"AGENTS.md", ".github/ISSUE_TEMPLATE/agent-task.md", "factory.toml"}

	t.Run("foreign worktree entries refuse", func(t *testing.T) {
		for _, tc := range []struct {
			name, status, want string
		}{
			{"staged foreign file", "M  feature.txt\n?? AGENTS.md\n", "changes setup did not seed"},
			{"foreign untracked file", "?? AGENTS.md\n?? other.txt\n", "changes setup did not seed"},
			{"workflow file", "?? AGENTS.md\n?? .github/workflows/ci.yml\n", "refusing to commit foreign work"},
			{"unrecognizable entry", " xx", "unrecognizable status entry"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				g := &fakeGit{porcelain: tc.status}
				g.script = func([]string) (string, error) {
					return "", errors.New("no rail past status should run")
				}
				shipPin(t, &shipRunGit, g.run)
				out := shipRun(&Env{}, t.TempDir(), "owner/repo", branch, paths)
				if !strings.Contains(out, tc.want) {
					t.Fatalf("refusal missing %q in:\n%s", tc.want, out)
				}
				if !strings.Contains(out, "queue: to ship the seeded file(s) by hand") {
					t.Fatalf("refusal carries no hand block:\n%s", out)
				}
				if g.ran("checkout") {
					t.Fatalf("rail refusal must not branch: %v", g.argv())
				}
				if g.ran("add") {
					t.Fatalf("rail refusal must not stage: %v", g.argv())
				}
			})
		}
	})

	t.Run("allowed status classes ship", func(t *testing.T) {
		g := happyGit()
		shipPin(t, &shipRunGit, g.run)
		var pr []shipPrCall
		shipPin(t, &shipPrFn, func(*Env, string, string, string, string, string) (string, error) {
			pr = append(pr, shipPrCall{})
			return "https://github.com/owner/repo/pull/7", nil
		})
		out := shipRun(&Env{}, t.TempDir(), "owner/repo", branch, paths)
		if got, want := g.argv(), shipExpect(branch, paths...); len(out) == 0 ||
			!equalSlices(got, want) {
			t.Fatalf("git calls = %v want %v\ntail:\n%s", got, want, out)
		}
		if !strings.Contains(out, "ship: opened https://github.com/owner/repo/pull/7") {
			t.Fatalf("PR URL missing from tail:\n%s", out)
		}
		if len(pr) != 1 {
			t.Fatalf("pr opened %d times", len(pr))
		}
	})

	t.Run("scripted rails refuse", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			script func([]string) (string, error)
			want   string
		}{
			{"detached HEAD", func(args []string) (string, error) {
				if args[0] == "rev-parse" && args[2] == "HEAD" {
					return "HEAD", nil
				}
				return happyGit().script(args)
			}, "detached HEAD"},
			{"no origin/HEAD", func(args []string) (string, error) {
				if args[0] == "rev-parse" && args[2] == "origin/HEAD" {
					return "", errors.New("unknown revision")
				}
				return happyGit().script(args)
			}, "origin/HEAD is unset"},
			{"branch already exists", func(args []string) (string, error) {
				if args[0] == "branch" {
					return "  " + "chore/setup-2026-12-31", nil
				}
				return happyGit().script(args)
			}, "already exists"},
			{"status read fails", func(args []string) (string, error) {
				if args[0] == "status" {
					return "", errors.New("not a repo")
				}
				return happyGit().script(args)
			}, "reading the worktree failed"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				g := &fakeGit{script: tc.script}
				shipPin(t, &shipRunGit, g.run)
				shipPin(t, &shipPrFn, func(*Env, string, string, string, string, string) (string, error) {
					return "", errors.New("a refused rail must never open a PR")
				})
				out := shipRun(&Env{}, t.TempDir(), "owner/repo", branch, paths)
				if !strings.Contains(out, tc.want) {
					t.Fatalf("refusal missing %q in:\n%s", tc.want, out)
				}
				if g.ran("checkout") || g.ran("add") {
					t.Fatalf("refusal mutated: %v", g.argv())
				}
			})
		}
	})

	t.Run("push and commit failures interrupt with the hand block", func(t *testing.T) {
		for _, tc := range []struct {
			name, head, want string
			afterBranch      bool
		}{
			{"commit fails", "commit", "the commit failed", true},
			{"push fails", "push", "the push failed", true},
			{"checkout fails", "checkout", "the branch checkout failed", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				g := happyGit()
				g.script = func(args []string) (string, error) {
					if args[0] == tc.head {
						return "", fmt.Errorf("git %s: exit status %d", tc.head, 128)
					}
					return happyGit().script(args)
				}
				shipPin(t, &shipRunGit, g.run)
				out := shipRun(&Env{}, t.TempDir(), "owner/repo", branch, paths)
				if !strings.Contains(out, tc.want) {
					t.Fatalf("interrupt missing %q in:\n%s", tc.want, out)
				}
				if !strings.Contains(out, "git add -- AGENTS.md") {
					t.Fatalf("interrupt carries no hand block:\n%s", out)
				}
				// The stage ordering decides the branch line: a failure
				// that already created the branch (staging and later)
				// must not ask the hand ship to create it again, a
				// failed checkout keeps the line.
				if tc.afterBranch && strings.Contains(out, "git checkout -b "+branch) {
					t.Fatalf("hand block kept git checkout -b although the ship created %s:\n%s", branch, out)
				}
				if !tc.afterBranch && !strings.Contains(out, "git checkout -b "+branch) {
					t.Fatalf("hand block lost the branch line:\n%s", out)
				}
			})
		}
	})
}

func equalSlices(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestShipPrBodyAndCall(t *testing.T) {
	branch := shipDate(t)
	g := happyGit()
	shipPin(t, &shipRunGit, g.run)
	var pr []shipPrCall
	shipPin(t, &shipPrFn, func(_ *Env, repo, base, br, title, body string) (string, error) {
		pr = append(pr, shipPrCall{repo, base, br, title, body})
		return "https://github.com/owner/repo/pull/7", nil
	})
	paths := []string{"AGENTS.md", ".github/ISSUE_TEMPLATE/agent-task.md", "factory.toml"}
	shipRun(&Env{}, t.TempDir(), "owner/repo", branch, paths)
	if len(pr) != 1 {
		t.Fatalf("pr opened %d times", len(pr))
	}
	call := pr[0]
	if call.repo != "owner/repo" || call.base != "main" || call.branch != branch ||
		call.title != shipCommitTitle {
		t.Fatalf("pr call = %+v", call)
	}
	wantBody := "- seeds AGENTS.md\n- seeds .github/ISSUE_TEMPLATE/agent-task.md\n- seeds factory.toml"
	if call.body != wantBody {
		t.Fatalf("pr body = %q want %q", call.body, wantBody)
	}
}

func TestShipGateConsentPaths(t *testing.T) {
	branch := shipDate(t)
	// A one-pass report: agents seeded, everything else quiet.
	steps := []setupStep{{"agents", setupCreated, ""}, {"units", setupSkipped, ""}}
	paths := []string{"AGENTS.md"}

	t.Run("decline leaves the checkout to the hand block", func(t *testing.T) {
		g := happyGit()
		shipPin(t, &shipRunGit, g.run)
		var prompt bytes.Buffer
		shipPin(t, &setupPromptOut, io.Writer(&prompt))
		shipPin(t, &setupStdin, promptAnswersFile(t, "n\n"))
		pinSetupHooks(t, nil, nil, true)
		var stdoutCap bytes.Buffer
		shipPin(t, &shipStdout, io.Writer(&stdoutCap))

		var out strings.Builder
		out.WriteString("queue: setup for owner/repo\nagents: created AGENTS.md with the tooling boundary\n")
		tail, hint, err := shipGate(&Env{}, &out, t.TempDir(), "owner/repo", nil, paths, steps, "")
		if err != nil || hint != "" {
			t.Fatalf("decline must not touch (hint, err): err=%v hint=%q", err, hint)
		}
		if !strings.Contains(prompt.String(), "ship setup changes") ||
			!strings.Contains(prompt.String(), "(y/N): ") {
			t.Fatalf("no question on the prompt stream:\n%q", prompt.String())
		}
		if !strings.Contains(stdoutCap.String(), "agents: created AGENTS.md") {
			t.Fatalf("report never reached stdout:\n%q", stdoutCap.String())
		}
		if !strings.Contains(tail, "ship: refused") ||
			!strings.Contains(tail, "git add -- AGENTS.md") ||
			!strings.Contains(tail, "git checkout -b "+branch) {
			t.Fatalf("decline tail incomplete:\n%s", tail)
		}
		if g.ran("checkout") || g.ran("add") {
			t.Fatalf("a refusal ran git: %v", g.argv())
		}
	})

	t.Run("consent ships through the gate", func(t *testing.T) {
		g := happyGit()
		// One seeded file: the rail reads the whole worktree, the
		// ship commits exactly `paths`.
		g.porcelain = "?? AGENTS.md\n"
		shipPin(t, &shipRunGit, g.run)
		shipPin(t, &setupPromptOut, io.Writer(&bytes.Buffer{}))
		shipPin(t, &setupStdin, promptAnswersFile(t, "y\n"))
		pinSetupHooks(t, nil, nil, true)
		shipPin(t, &shipStdout, io.Writer(&bytes.Buffer{}))
		shipPin(t, &shipPrFn, func(*Env, string, string, string, string, string) (string, error) {
			return "https://github.com/owner/repo/pull/9", nil
		})
		var out strings.Builder
		tail, _, err := shipGate(&Env{}, &out, t.TempDir(), "owner/repo", nil, paths, steps, "")
		if err != nil {
			t.Fatalf("granted gate erred: %v", err)
		}
		if !strings.Contains(tail, "ship: committed AGENTS.md") ||
			!strings.Contains(tail, "ship: opened https://github.com/owner/repo/pull/9") {
			t.Fatalf("granted tail incomplete:\n%s", tail)
		}
		if got, want := g.argv(), shipExpect(branch, "AGENTS.md"); !equalSlices(got, want) {
			t.Fatalf("git calls = %v want %v", got, want)
		}
	})

	t.Run("EOF reads as a decline and keeps everything", func(t *testing.T) {
		g := happyGit()
		g.porcelain = "?? AGENTS.md\n"
		shipPin(t, &shipRunGit, g.run)
		shipPin(t, &setupPromptOut, io.Writer(&bytes.Buffer{}))
		shipPin(t, &setupStdin, promptAnswersFile(t, ""))
		pinSetupHooks(t, nil, nil, true)
		shipPin(t, &shipStdout, io.Writer(&bytes.Buffer{}))
		var out strings.Builder
		tail, _, err := shipGate(&Env{}, &out, t.TempDir(), "owner/repo", nil, paths, steps, "")
		if err != nil {
			t.Fatalf("EOF gate erred: %v", err)
		}
		if !strings.Contains(tail, "ship: refused") ||
			!strings.Contains(tail, "git add -- AGENTS.md") {
			t.Fatalf("EOF decline tail incomplete:\n%s", tail)
		}
		if g.ran("checkout") || g.ran("add") {
			t.Fatalf("EOF mutated: %v", g.argv())
		}
	})

	t.Run("no-prompts host never asks", func(t *testing.T) {
		t.Setenv(noPromptsEnv, "1")
		g := happyGit()
		shipPin(t, &shipRunGit, g.run)
		var prompt bytes.Buffer
		shipPin(t, &setupPromptOut, io.Writer(&prompt))
		pinSetupHooks(t, nil, nil, true)
		var out strings.Builder
		out.WriteString("queue: setup for owner/repo\nagents: created AGENTS.md with the tooling boundary\n")
		tail, _, err := shipGate(&Env{}, &out, t.TempDir(), "owner/repo", nil, paths, steps, "")
		if err != nil {
			t.Fatalf("no-prompts gate erred: %v", err)
		}
		if prompt.Len() != 0 {
			t.Fatalf("asked on a no-prompts host:\n%q", prompt.String())
		}
		if !strings.Contains(tail, "queue: to ship the seeded file(s) by hand") {
			t.Fatalf("no-prompts tail lost the hand block:\n%s", tail)
		}
		if g.ran("checkout") || g.ran("add") {
			t.Fatalf("no-prompts ship mutated: %v", g.argv())
		}
	})
}

func TestShipOrFinishTriggersOnlyOnSeeded(t *testing.T) {
	shipDate(t)
	g := happyGit()
	shipPin(t, &shipRunGit, g.run)
	var prompt bytes.Buffer
	shipPin(t, &setupPromptOut, io.Writer(&prompt))
	pinSetupHooks(t, nil, nil, true)

	t.Run("an idempotent pass finishes exactly as before", func(t *testing.T) {
		steps := []setupStep{
			{"agents", setupPresent, ""}, {"template", setupPresent, ""}, {"config", setupPresent, ""},
		}
		var out strings.Builder
		got, hint, err := shipOrFinish(&Env{}, &out, t.TempDir(), "owner/repo", nil,
			[]setupStep{steps[0], steps[1], steps[2]}, steps, "hint line")
		if err != nil || hint != "hint line" {
			t.Fatalf("plain finish touched (hint, err): err=%v hint=%q", err, hint)
		}
		if strings.Contains(got, "ship") || strings.Contains(got, "chore/setup-") {
			t.Fatalf("plain finish leaked a ship tail:\n%s", got)
		}
		if prompt.Len() != 0 {
			t.Fatalf("idempotent pass asked:\n%q", prompt.String())
		}
		if len(g.calls) != 0 {
			t.Fatalf("idempotent pass ran git: %v", g.argv())
		}
	})

	t.Run("one seeded file ships alone", func(t *testing.T) {
		steps := []setupStep{
			{"agents", setupCreated, ""}, {"template", setupPresent, ""}, {"config", setupPresent, ""},
		}
		// Only the agents' file is seeded: the rail reads the whole
		// worktree, so a present template/config in porcelain would
		// refuse the ship before the commit.
		g.porcelain = "?? AGENTS.md\n"
		shipPin(t, &setupStdin, promptAnswersFile(t, "y\n"))
		shipPin(t, &shipStdout, io.Writer(&bytes.Buffer{}))
		shipPin(t, &shipPrFn, func(*Env, string, string, string, string, string) (string, error) {
			return "https://github.com/owner/repo/pull/11", nil
		})
		var out strings.Builder
		got, _, err := shipOrFinish(&Env{}, &out, t.TempDir(), "owner/repo", nil,
			[]setupStep{steps[0], steps[1], steps[2]}, steps, "")
		if err != nil {
			t.Fatalf("one-file ship erred: %v", err)
		}
		if !strings.Contains(got, "ship: committed AGENTS.md") ||
			strings.Contains(got, "factory.toml") {
			t.Fatalf("one-file ship scope wrong:\n%s", got)
		}
	})
}

// shipRealRepo is a throwaway checkout with a seeded commit and, when
// withOrigin, a bare origin whose HEAD names the default branch — the
// minimum the granted flow needs of the real git binary.
func shipRealRepo(t *testing.T, withOrigin bool) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "repo")
	run := func(dir string, args ...string) (string, error) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return string(out), fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
		return string(out), nil
	}
	need := func(dir string, args ...string) {
		t.Helper()
		if _, err := run(dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	need(root, "init")
	need(root, "config", "user.email", "ship-fixture@example.invalid")
	need(root, "config", "user.name", "Ship Fixture")
	need(root, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(root, "seed.txt"), []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	need(root, "add", ".")
	need(root, "commit", "-m", "seed")
	if withOrigin {
		bare := filepath.Join(t.TempDir(), "origin.git")
		if err := os.MkdirAll(bare, 0o755); err != nil {
			t.Fatal(err)
		}
		need(bare, "init", "--bare")
		need(root, "remote", "add", "origin", bare)
		need(root, "push", "origin", "HEAD")
		need(root, "remote", "set-head", "origin", "--auto")
	}
	return root
}

func shipGitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestShipRealCheckout(t *testing.T) {
	branch := shipDate(t)
	allPaths := []string{"AGENTS.md", ".github/ISSUE_TEMPLATE/agent-task.md", "factory.toml"}
	allPorcelain := "?? AGENTS.md\n?? .github/ISSUE_TEMPLATE/agent-task.md\n?? factory.toml\n"

	seedAll := func(t *testing.T, root string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(root, ".github", "ISSUE_TEMPLATE"), 0o755); err != nil {
			t.Fatal(err)
		}
		for p, body := range map[string]string{
			"AGENTS.md":                            "# agents\n",
			".github/ISSUE_TEMPLATE/agent-task.md": "# agent task\n",
			"factory.toml":                         "# factory\n",
		} {
			if err := os.WriteFile(filepath.Join(root, p), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	t.Run("granted ships the exact files", func(t *testing.T) {
		root := shipRealRepo(t, true)
		base := shipGitOut(t, root, "symbolic-ref", "--short", "HEAD")
		seedAll(t, root)
		var pr []shipPrCall
		shipPin(t, &shipPrFn, func(_ *Env, repo, prBase, prBranch, title, body string) (string, error) {
			pr = append(pr, shipPrCall{repo, prBase, prBranch, title, body})
			return "https://github.com/owner/repo/pull/12", nil
		})
		shipPin(t, &setupPromptOut, io.Writer(&bytes.Buffer{}))
		shipPin(t, &setupStdin, promptAnswersFile(t, "y\n"))
		pinSetupHooks(t, nil, nil, true)
		shipPin(t, &shipStdout, io.Writer(&bytes.Buffer{}))

		var out strings.Builder
		tail, hint, err := shipGate(&Env{}, &out, root, "owner/repo", nil, allPaths,
			[]setupStep{{"agents", setupCreated, ""}, {"template", setupCreated, ""}, {"config", setupCreated, ""}}, "")
		if err != nil {
			t.Fatalf("granted gate erred: %v", err)
		}
		if hint != "" {
			t.Fatalf("granted gate altered the hint: %q", hint)
		}
		for _, frag := range []string{"ship: branched " + branch, "ship: pushed " + branch, "ship: opened https"} {
			if !strings.Contains(tail, frag) {
				t.Fatalf("tail missing %q:\n%s", frag, tail)
			}
		}
		if got := shipGitOut(t, root, "branch", "--show-current"); got != branch {
			t.Fatalf("on branch %q want %q", got, branch)
		}
		var committed []string
		for _, line := range strings.Split(shipGitOut(t, root, "diff-tree", "--no-commit-id", "--name-only", "-r", "HEAD"), "\n") {
			committed = append(committed, strings.TrimSpace(line))
		}
		sort.Strings(committed)
		want := append([]string(nil), allPaths...)
		sort.Strings(want)
		if strings.Join(committed, ",") != strings.Join(want, ",") {
			t.Fatalf("commit carried %v want %v", committed, want)
		}
		if msg := shipGitOut(t, root, "log", "-1", "--format=%s"); msg != shipCommitTitle {
			t.Fatalf("commit message %q want %q", msg, shipCommitTitle)
		}
		if shipGitOut(t, root, "status", "--porcelain") != "" {
			t.Fatalf("worktree not clean after ship: %q", shipGitOut(t, root, "status", "--porcelain"))
		}
		if len(pr) != 1 {
			t.Fatalf("pr opened %d times", len(pr))
		}
		call := pr[0]
		if call.repo != "owner/repo" || call.base != base || call.branch != branch ||
			call.title != shipCommitTitle ||
			call.body != "- seeds AGENTS.md\n- seeds .github/ISSUE_TEMPLATE/agent-task.md\n- seeds factory.toml" {
			t.Fatalf("pr call = %+v (base %q)", call, base)
		}
	})

	t.Run("decline and EOF mutate nothing", func(t *testing.T) {
		for _, tc := range []struct {
			name, answers, want string
		}{
			{"refusal", "n\n", "ship: refused"},
			// EOF on the answer is a plain decline, too:
			// readPromptLine yields "" and nil on EOF.
			{"EOF", "", "ship: refused"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				// A repo with a real origin but no default head set:
				// a rail the declined flow must never reach — zero
				// git calls is the promise.
				root := shipRealRepo(t, false)
				seedAll(t, root)
				shipPin(t, &setupPromptOut, io.Writer(&bytes.Buffer{}))
				shipPin(t, &setupStdin, promptAnswersFile(t, tc.answers))
				pinSetupHooks(t, nil, nil, true)
				shipPin(t, &shipStdout, io.Writer(&bytes.Buffer{}))
				var out strings.Builder
				tail, _, err := shipGate(&Env{}, &out, root, "owner/repo", nil, allPaths,
					[]setupStep{{"agents", setupCreated, ""}}, "")
				if err != nil {
					t.Fatalf("%s erred: %v", tc.name, err)
				}
				if !strings.Contains(tail, tc.want) || !strings.Contains(tail, "git add -- AGENTS.md") {
					t.Fatalf("tail incomplete:\n%s", tail)
				}
				// Real git sorts ".github/…" before "AGENTS.md"; the
				// literal keeps the seeded order — compare line sets.
				gotL := strings.Split(shipGitOut(t, root, "status", "--porcelain", "-uall"), "\n")
				wantL := strings.Split(strings.TrimSuffix(allPorcelain, "\n"), "\n")
				sort.Strings(gotL)
				sort.Strings(wantL)
				if strings.Join(gotL, "\n") != strings.Join(wantL, "\n") {
					t.Fatalf("worktree changed: %q", strings.Join(gotL, "\n"))
				}
				if shipGitOut(t, root, "branch", "--list", branch) != "" {
					t.Fatalf("decline created a branch")
				}
			})
		}
	})

	t.Run("real rails refuse", func(t *testing.T) {
		for _, tc := range []struct {
			name, want string
			arrange    func(t *testing.T, root string)
		}{
			{"foreign staged change", "refusing to commit foreign work", func(t *testing.T, root string) {
				seedAll(t, root)
				if err := os.WriteFile(filepath.Join(root, "feature.txt"), []byte("x\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command("git", "-C", root, "add", "feature.txt")
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("stage feature: %v: %s", err, out)
				}
			}},
			{"no origin/HEAD", "origin/HEAD is unset", func(t *testing.T, root string) {
				seedAll(t, root)
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				root := shipRealRepo(t, tc.name == "foreign staged change")
				tc.arrange(t, root)
				shipPin(t, &setupPromptOut, io.Writer(&bytes.Buffer{}))
				shipPin(t, &setupStdin, promptAnswersFile(t, "y\n"))
				pinSetupHooks(t, nil, nil, true)
				shipPin(t, &shipStdout, io.Writer(&bytes.Buffer{}))
				var out strings.Builder
				tail, _, err := shipGate(&Env{}, &out, root, "owner/repo", nil, allPaths,
					[]setupStep{{"agents", setupCreated, ""}, {"template", setupCreated, ""},
						{"config", setupCreated, ""}}, "")
				if err != nil {
					t.Fatalf("rail erred: %v", err)
				}
				if !strings.Contains(tail, tc.want) {
					t.Fatalf("refusal missing %q:\n%s", tc.want, tail)
				}
				if shipGitOut(t, root, "branch", "--list", branch) != "" {
					t.Fatalf("refused ship created a branch")
				}
			})
		}
	})
}

func TestShipGateFullSetupAskAndSilence(t *testing.T) {
	t.Run("a seeded write pass asks once and respects refusal", func(t *testing.T) {
		e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
		writeLabelList(t, listFile)
		stubBin(t, bin, "loginctl", "echo Linger=no")
		sandboxStageScript(t, e, "1.2.3")
		branch := shipDate(t)
		var prompt, stdoutCap bytes.Buffer
		shipPin(t, &setupPromptOut, io.Writer(&prompt))
		shipPin(t, &setupStdin, promptAnswersFile(t, "n\n"))
		pinSetupHooks(t, nil, nil, true)
		shipPin(t, &shipStdout, io.Writer(&stdoutCap))

		out, hint, err := Setup(e, SetupOptions{})
		if err != nil {
			t.Fatalf("write pass with a refusal must stay clean: %v\nout:\n%s", err, out)
		}
		if hint == "" {
			t.Fatal("write pass lost its install hint")
		}
		if strings.Count(prompt.String(), "(y/N): ") != 1 {
			t.Fatalf("ask count = %d, want 1:\n%q", strings.Count(prompt.String(), "(y/N): "), prompt.String())
		}
		if !strings.Contains(prompt.String(), branch) {
			t.Fatalf("question missing the branch:\n%q", prompt.String())
		}
		if !strings.Contains(stdoutCap.String(), "agents: created AGENTS.md") {
			t.Fatalf("report never reached stdout:\n%q", stdoutCap.String())
		}
		for _, frag := range []string{
			"ship: refused",
			"git add -- AGENTS.md .github/ISSUE_TEMPLATE/agent-task.md factory.toml",
			"git checkout -b " + branch,
		} {
			if !strings.Contains(out, frag) {
				t.Fatalf("tail missing %q:\n%s", frag, out)
			}
		}
	})

	t.Run("the second run asks nothing", func(t *testing.T) {
		e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
		writeLabelList(t, listFile)
		stubBin(t, bin, "loginctl", "echo Linger=no")
		sandboxStageScript(t, e, "1.2.3")
		// The fixture PATH's git is a stub that answers nothing: the
		// gate needs scripted refs and porcelain to reach the PR, so
		// the run seam is faked here.
		g := happyGit()
		shipPin(t, &shipRunGit, g.run)
		var prompt, stdoutCap bytes.Buffer
		shipPin(t, &setupPromptOut, io.Writer(&prompt))
		// "\ny\n": the provider stage consumes the first, empty line
		// (no provider configured — Enter to skip), and the gate reads
		// the y that ships.
		shipPin(t, &setupStdin, promptAnswersFile(t, "\ny\n"))
		pinSetupHooks(t, nil, nil, true)
		shipPin(t, &shipStdout, io.Writer(&stdoutCap))
		shipPin(t, &shipPrFn, func(*Env, string, string, string, string, string) (string, error) {
			return "https://github.com/owner/repo/pull/13", nil
		})

		// First pass writes the files; consent shipped them.
		out1, _, err := Setup(e, SetupOptions{})
		if err != nil {
			t.Fatalf("first pass: %v\nout:\n%s", err, out1)
		}
		if !strings.Contains(out1, "ship: opened https://github.com/owner/repo/pull/13") {
			t.Fatalf("first pass did not ship:\n%s", out1)
		}

		// Second pass: everything already present — no gate, no ask,
		// no ship; the PR seam never runs again.
		var prompt2, stdoutCap2 bytes.Buffer
		shipPin(t, &setupPromptOut, io.Writer(&prompt2))
		shipPin(t, &setupStdin, promptAnswersFile(t, "y\n"))
		pinSetupHooks(t, nil, nil, true)
		shipPin(t, &shipStdout, io.Writer(&stdoutCap2))
		prCount := 0
		shipPin(t, &shipPrFn, func(*Env, string, string, string, string, string) (string, error) {
			prCount++
			return "https://github.com/owner/repo/pull/14", nil
		})
		out2, _, err := Setup(e, SetupOptions{})
		if err != nil {
			t.Fatalf("second pass: %v\nout:\n%s", err, out2)
		}
		// The provider stage still prints its question on a TTY; the
		// promise is that no shipping ask appears again.
		if strings.Contains(prompt2.String(), "ship setup changes") {
			t.Fatalf("second pass asked to ship:\n%q", prompt2.String())
		}
		if prCount != 0 {
			t.Fatalf("second pass opened %d PRs", prCount)
		}
		if strings.Contains(out2, "ship:") {
			t.Fatalf("second pass leaked a ship tail:\n%s", out2)
		}
	})

	t.Run("--check stays silent on the prompt streams", func(t *testing.T) {
		e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
		writeLabelList(t, listFile)
		var prompt bytes.Buffer
		shipPin(t, &setupPromptOut, io.Writer(&prompt))
		shipPin(t, &setupStdin, promptAnswersFile(t, "y\n"))
		pinSetupHooks(t, nil, nil, true)
		shipPin(t, &shipStdout, io.Writer(&bytes.Buffer{}))

		_, _, err := Setup(e, SetupOptions{Check: true})
		if !errors.Is(err, ErrSetupAction) {
			t.Fatalf("--check err = %v want ErrSetupAction", err)
		}
		if prompt.Len() != 0 {
			t.Fatalf("--check asked:\n%q", prompt.String())
		}
	})
}
