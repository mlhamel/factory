package queue

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mlhamel/factory/internal/testgh"
)

var ghStubBody = testgh.GhStubBody

// tokenStubBody stands in for the gh-app-token helper. #779: the
// token mode (the repo-scoped mint the app preflight drives) logs its
// invocation to GH_STUB_TOKEN_LOG and answers with a fixed fake token;
// a nonzero GH_STUB_TOKEN_RC dies on stderr with the real helper's
// message shape ("gh-app-token: ERROR: ..."), which is what the report
// classifies on. The gh mode stays a pass-through: TokenBin's gh invocations
// are the drainer's normal calls, served by the gh stub.
const tokenStubBody = `if [ "$1" = "token" ]; then
  if [ -n "$GH_STUB_TOKEN_LOG" ]; then echo "$*" >> "$GH_STUB_TOKEN_LOG"; fi
  rc="${GH_STUB_TOKEN_RC:-0}"
  if [ "$rc" != "0" ]; then
    echo "gh-app-token: ERROR: ${GH_STUB_TOKEN_ERR:-stub token failure}" >&2
    exit "$rc"
  fi
  printf 'v1.stub-installation-token\n'
  exit 0
fi
if [ "$1" != "gh" ]; then
  echo "stub: expected first arg gh or token, got: $*" >&2
  exit 9
fi
shift
exec gh "$@"`

const systemctlStubBody = `if [ "$1 $2" = "--user is-active" ]; then
  echo "$SYSTEMCTL_ACTIVE"
  exit 0
fi
if [ "$1 $2" = "--user show" ]; then
  echo "$SYSTEMCTL_RESULT"
  exit 0
fi`

const gitStubBody = `if [ -n "$GIT_STUB_LOG" ]; then echo "git $*" >> "$GIT_STUB_LOG"; fi
case "${3:-}" in
  remote)
    if [ -n "$GIT_STUB_URL" ]; then
      echo "$GIT_STUB_URL"
      exit 0
    fi
    exit 1
    ;;
  rev-parse)
    case "${4:-}" in
      HEAD)
        if [ -n "$GIT_STUB_HEAD_RC" ]; then
          exit "$GIT_STUB_HEAD_RC"
        fi
        echo "${GIT_STUB_HEAD:-}"
        ;;
      origin/master)
        echo "${GIT_STUB_UPSTREAM:-}"
        ;;
      refs/remotes/origin/*)
        # <ref>:<path> blob probe for the #695 handoff sweep: the fourth
        # arg is "refs/remotes/origin/<branch>:<path>" and the answer
        # comes from the GIT_STUB_ORIGIN_BLOBS manifest — "<path>=<sha>"
        # lines. A path the manifest does not list exits 1, git's own
        # answer for an unknown rev. Colon-less probes
        # ("refs/remotes/origin/<branch>", no ":<path>") also land here
        # and exit 1 with no output — behaviorally the old exit-0/empty
        # for the stub's query() callers, which discard the exit code
        # and gate on empty output; the manifest answer only matters to
        # runOut callers, which probe with a colon. A colon-less probe
        # with GIT_STUB_ORIGIN_REF set answers with that sha and exits
        # 0 — the checkpoint pushed-tip read (#1031).
        case "$4" in
          refs/remotes/origin/*:*) ;;
          *)
            if [ -n "$GIT_STUB_ORIGIN_REF" ]; then
              echo "$GIT_STUB_ORIGIN_REF"
              exit 0
            fi
            ;;
        esac
        probe="${4#*:}"
        found=""
        while IFS= read -r entry; do
          case "$entry" in
            "$probe="*) found="${entry#*=}"; break ;;
          esac
        done <<EOF
${GIT_STUB_ORIGIN_BLOBS:-}
EOF
        if [ -n "$found" ]; then
          printf '%s\n' "$found"
          exit 0
        fi
        exit 1
        ;;
    esac
    ;;
  branch)
    case "${4:-}" in
      --show-current)
        echo "${GIT_STUB_BRANCH:-master}"
        ;;
    esac
    ;;
  log)
    echo "${GIT_STUB_COMMITS:-}"
    ;;
  show)
    # The checkpoint pushed-tip committer date (#1031):
    # "git -C <dir> show -s --format=%cI <tip>".
    echo "${GIT_STUB_SHOW_DATE:-}"
    ;;
  rev-list)
    # The checkpoint un-pushed count (#1031):
    # "git -C <dir> rev-list --count refs/remotes/origin/<b>..HEAD".
    echo "${GIT_STUB_REVLIST:-0}"
    ;;
  symbolic-ref)
    # The checkpoint base resolution (#1031): a local
    # "git -C <dir> symbolic-ref --short refs/remotes/origin/HEAD"
    # read standing in for the ls-remote branch probe, which the
    # render paths must never fire. Unset exits 1, git's own answer
    # for a missing origin/HEAD.
    if [ -z "${5:-}" ] || [ "$5" != "refs/remotes/origin/HEAD" ]; then
      exit 1
    fi
    if [ -n "$GIT_STUB_SYMREF" ]; then
      echo "$GIT_STUB_SYMREF"
      exit 0
    fi
    exit 1
    ;;
  fetch)
    exit "${GIT_STUB_FETCH_RC:-0}"
    ;;
  pull)
    exit "${GIT_STUB_PULL_RC:-0}"
    ;;
  push)
    exit "${GIT_STUB_PUSH_RC:-0}"
    ;;
  -c)
    # The #760 salvage commit runs as "git -C <dir> -c user.name=<x>
    # -c user.email=<x> commit -m <msg>": the -c pairs occupy args
    # 3-6, so arg 7 is the first real subcommand.
    case "${7:-}" in
      commit)
        exit "${GIT_STUB_COMMIT_RC:-0}"
        ;;
    esac
    exit 0
    ;;
  status)
    case "$2" in
      *slot-*)
        if [ -n "$GIT_STUB_LOG" ] && [ -f "${GIT_STUB_LOG%/*}/stash-flip" ]; then
          echo ""
        elif [ -n "${GIT_STUB_CLAIM_STATUS:-}" ] && [ -n "${GH_STUB_LOG:-}" ] &&
          grep -qs "issue edit ${GIT_STUB_CLAIM_ISSUE:-} " "$GH_STUB_LOG"; then
          echo "$GIT_STUB_CLAIM_STATUS"
        else
          echo "${GIT_STUB_STATUS_SLOT:-}"
        fi
        ;;
      *)
        echo "$GIT_STUB_STATUS"
        ;;
    esac
    exit 0
    ;;
  stash)
    if [ "${GIT_STUB_STASH_RC:-0}" = 0 ] && [ -z "${GIT_STUB_STASH_KEEP_DIRTY:-}" ] && [ -n "$GIT_STUB_LOG" ]; then
      : > "${GIT_STUB_LOG%/*}/stash-flip"
    fi
    exit "${GIT_STUB_STASH_RC:-0}"
    ;;
  add)
    exit "${GIT_STUB_ADD_RC:-0}"
    ;;
  diff)
    if [ -n "$GIT_STUB_DIFF_BIG" ]; then printf '%*s' "$GIT_STUB_DIFF_BIG" '' | sed 's/ /x/g'; else echo "$GIT_STUB_DIFF"; fi
    exit 0
    ;;
  checkout)
    exit "${GIT_STUB_CHECKOUT_RC:-0}"
    ;;
  worktree)
    case "${4:-}" in
      add)
        if [ "${5:-}" = "--detach" ]; then
          [ -n "${6:-}" ] && mkdir -p "$6"
          exit "${GIT_STUB_WORKTREE_DETACH_RC:-0}"
        fi
        [ -n "${5:-}" ] && mkdir -p "$5"
        exit "${GIT_STUB_WORKTREE_BRANCH_RC:-0}"
        ;;
      remove)
        exit "${GIT_STUB_WORKTREE_REMOVE_RC:-0}"
        ;;
      list)
        echo "${GIT_STUB_WORKTREE_LIST:-}"
        exit 0
        ;;
    esac
    exit 0
    ;;
esac
exit 0`

// stubPath is the review-fixture harness entry point. The returned dir
// is the PATH that resolves every stub binary; its parent is the env's
// RepoDir/LogDir (drainEnv derives it with filepath.Dir). Two roles,
// two homes — the #413 split, adopted after the single-dir contract
// bit stubOcTokens once:
//
//   - <TempDir>/stubs (the returned dir) holds ONLY executables: the
//     stub files the stub* helpers write (stubGh/stubOpencode/stubBin/
//     stubPgrep/stubTail*, at the dir's root, never subdirectories)
//     and the host-tool passthrough symlinks below.
//   - <TempDir> holds everything else: via drainEnv the env's
//     RepoDir/LogDir/WorktreeDir/LockFile, plus fixture scratch —
//     join those against filepath.Dir(pathDir), never pathDir.
//
// So a stub-dir entry can only ever be an executable, and the old
// bite — mkdir pathDir/opencode/bin failing "not a directory" against
// the opencode stub file, exactly the <RepoDir>/opencode/bin subtree
// the product resolves for the oc-tokens script (review.go) — is
// structurally impossible. A fixture needing a real directory layout
// still builds a standalone t.TempDir() checkout and repoints the env
// (e.RepoDir), as stubOcTokens does.
func stubPath(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	dir := filepath.Join(base, "stubs")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// #1053: the docker cp stub behind the build-marker gate serves the
	// marker through a real `tar -cf -` stream, so every PATH-pinned
	// fixture needs a tar alongside the other real binaries.
	for _, name := range []string{"sed", "cat", "jq", "sleep", "mkdir", "grep", "awk", "tar"} {
		src, err := filepath.EvalSymlinks("/usr/bin/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(src, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	return dir
}

func stubBin(t *testing.T, dir, name, body string) {
	testgh.StubBin(t, dir, name, body)
}

func stubGh(t *testing.T, dir string) {
	testgh.StubGh(t, dir)
}

func stubOpencode(t *testing.T, dir string) {
	testgh.StubOpencode(t, dir)
}

// stubOcTokens builds a throwaway checkout layout — the product
// resolves the usage-report script at <RepoDir>/opencode/bin/oc-tokens —
// and repoints e.RepoDir at it, per the harness constraint documented
// on stubPath: the PATH dir hosts the opencode stub file at
// pathDir/opencode, so the opencode/bin subtree cannot be grafted
// under it. It logs its argv and echoes a settable body.
func stubOcTokens(t *testing.T, e *Env) {
	t.Helper()
	repoDir := t.TempDir()
	dir := filepath.Join(repoDir, "opencode", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "oc-tokens")
	body := "#!/bin/sh\n" +
		"if [ -n \"$STUB_OC_TOKENS_LOG\" ]; then echo \"oc-tokens $*\" >> \"$STUB_OC_TOKENS_LOG\"; fi\n" +
		"if [ -n \"$STUB_OC_TOKENS_OUT\" ]; then echo \"$STUB_OC_TOKENS_OUT\"; fi\n" +
		"exit ${STUB_OC_TOKENS_RC:-0}\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUB_OC_TOKENS_LOG", filepath.Join(repoDir, "oc-tokens.log"))
	e.RepoDir = repoDir
}

func stubTail(t *testing.T, dir string) {
	t.Helper()
	stubBin(t, dir, "tail", "if [ \"$1\" = \"-f\" ] || [ \"$1\" = \"-F\" ]; then shift; fi\ncat \"$@\"")
}

func stubTailExit(t *testing.T, dir string, code string) {
	t.Helper()
	stubBin(t, dir, "tail", "exit "+code)
}

func stubTailSignal(t *testing.T, dir string) {
	t.Helper()
	stubBin(t, dir, "tail", "kill -TERM $$")
}

func stubTailSleep(t *testing.T, dir string, flag string) {
	t.Helper()
	stubBin(t, dir, "tail", "if [ \"$1\" = \"-f\" ] || [ \"$1\" = \"-F\" ]; then shift; fi\ncat \"$@\"\necho ready > \""+flag+"\"\nsleep 1")
}

func stubPgrep(t *testing.T, dir string) {
	t.Helper()
	stubBin(t, dir, "pgrep", "if [ -n \"$PGREP_STUB_LOG\" ]; then echo \"pgrep $*\" >> \"$PGREP_STUB_LOG\"; fi\nn=\"$(printf '%s\\n' \"$2\" | sed -E 's/.*issue #([0-9]+).*/\\1/')\"\n[ -f \"${GH_STUB_DATA:?}/live-$n\" ] && exit 0\nn2=\"$(printf '%s\\n' \"$2\" | sed -nE 's/.*pull request #([0-9]+) in .*/\\1/p')\"\n[ -n \"$n2\" ] && [ -f \"${GH_STUB_DATA:?}/live-$n2\" ] && exit 0\nexit 1")
}

func stubToken(t *testing.T, dir string) string {
	t.Helper()
	tokenPath := filepath.Join(dir, "gh-app-token")
	stubBin(t, dir, "gh-app-token", tokenStubBody)
	return tokenPath
}

func stubGhData(t *testing.T) string {
	return testgh.GhData(t)
}

func writeStubData(t *testing.T, dir, name, content string) {
	testgh.WriteStubData(t, dir, name, content)
}

func writeLogFile(t *testing.T, dir, name string, mtime time.Time) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !mtime.IsZero() {
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func touchTimerFile(t *testing.T, unitDir, timer string) {
	t.Helper()
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unitDir, timer), []byte("unit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// containsWholeLine reports whether text contains want as an exact whole
// line — nothing attached on either side. It deliberately does not match
// substrings: when the line's tail varies between runs (a timestamped log
// path, a PID), no fixed want can equal it. Assert the stable prefix of
// such a line with containsFragment instead.
func containsWholeLine(text, want string) bool {
	for _, line := range strings.Split(text, "\n") {
		if line == want {
			return true
		}
	}
	return false
}

// containsFragment reports whether want appears anywhere in text as a
// substring of a line. Use it when the asserted text is a stable prefix
// whose line tail varies between runs (a timestamped log path); for the
// exact whole-line contract use containsWholeLine. On failure the test's
// Fatalf must show the expected fragment and the actual text.
func containsFragment(text, want string) bool {
	return strings.Contains(text, want)
}

// wipSnapshots returns the WIP snapshots written by snapshotDirtyWorktree
// under logDir whose file name carries prefix (empty matches all).
func wipSnapshots(t *testing.T, logDir, prefix string) []string {
	t.Helper()
	entries, err := os.ReadDir(logDir)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), prefix) && strings.HasSuffix(ent.Name(), "-wip.log") {
			found = append(found, filepath.Join(logDir, ent.Name()))
		}
	}
	return found
}

// equalLines is a staying-package copy of the setup-package helper
// (gh_token_test uses it; the helper moved with issue #1184).
func equalLines(got, want []string) bool {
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

// appMintStub and appTestPEM are staying-package copies of the setup-package
// helpers (gh_token_test uses them; the helpers moved with issue #1184).

func appMintStub(t *testing.T, insts string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/app/installations":
			fmt.Fprint(w, insts)
		case r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/app/installations/") &&
			strings.HasSuffix(r.URL.Path, "/access_tokens"):
			fmt.Fprintf(w, `{"token":"tok-%s"}`,
				strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/app/installations/"), "/access_tokens"))
		default:
			fmt.Fprint(w, `{"name":"stub"}`)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GITHUB_API", srv.URL)
}

func appTestPEM(t *testing.T) []byte {
	t.Helper()
	appPEMOnce.Do(func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			appPEMError = err
			return
		}
		appPEMBytes = pem.EncodeToMemory(&pem.Block{
			Type:  "RSA PRIVATE KEY",
			Bytes: x509.MarshalPKCS1PrivateKey(key),
		})
	})
	if appPEMError != nil {
		t.Fatalf("generating the test key failed: %v", appPEMError)
	}
	return appPEMBytes
}

// Shared RSA test key state for appTestPEM: generating 2048 bits is the
// slow step, so the key is minted once for the whole test binary (staying
// copies of the setup-package vars, moved with issue #1184).
var (
	appPEMOnce  sync.Once
	appPEMBytes []byte
	appPEMError error
)

// wsl2Osrelease is a staying-package copy of the setup-package const
// (sandbox_test's WSL2 case uses it; the const moved with issue #1184).
const wsl2Osrelease = "5.15.167.4-microsoft-standard-WSL2"
