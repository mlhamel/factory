package queue

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const ghStubBody = `if [ "$1" = "--version" ]; then
  echo "gh version ${GH_STUB_VERSION:-2.104.0} (2026-02-14)"
  exit 0
fi
if [ -n "$GH_STUB_LOG" ]; then echo "gh $*" >> "$GH_STUB_LOG"; fi
if [ "$1" = "issue" ] && [ "$2" = "artifact" ]; then
  if [ -n "$GH_STUB_ARTIFACT_OUT" ]; then echo "$GH_STUB_ARTIFACT_OUT"; fi
  exit ${GH_STUB_ARTIFACT_RC:-0}
fi
if [ "$1" = "pr" ]; then
  fields=""
  prog=""
  prev=""
  for a in "$@"; do
    case "$prev" in
      --json) fields="$a" ;;
      --jq) prog="$a" ;;
    esac
    prev="$a"
  done
  case "${fields:-}" in
    body,url)
      printf '%s\n' "${GH_STUB_PR_URL:-}"
      exit 0
      ;;
    number,headRefName*)
      printf '%s\n' "${GH_STUB_QUEUE_PRS:-}"
      exit 0
      ;;
    mergeStateStatus*)
      printf '%s\t%s\n' "${GH_STUB_MERGE_STATE:-}" "${GH_STUB_PR_SHA:-}"
      exit 0
      ;;
    number)
      printf '%s\n' "${GH_STUB_PR_NUMBERS:-}"
      exit 0
      ;;
    headRefName*)
      printf '%s\n' "${GH_STUB_PR_HEAD-agent-42}"
      exit 0
      ;;
    body*)
      if [ -n "$prog" ]; then
        printf '%s' "${GH_STUB_PR_BODY-Closes #42.}" | jq -Rs '{body: .}' | jq "$prog" 2>/dev/null || printf '0\n'
      else
        printf '%s' "${GH_STUB_PR_BODY-Closes #42.}"
      fi
      exit 0
      ;;
  esac
  search=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --search) search="$2"; break ;;
      *) shift ;;
    esac
  done
  n="$(printf '%s\n' "$search" | sed -E 's/.*#([0-9]+).*/\1/')"
  cat "${GH_STUB_DATA:?}/pr-$n" 2>/dev/null
  exit 0
fi
if [ "$1" = "api" ]; then
  case "$2" in
    graphql)
      src="${GH_STUB_DATA:?}/rows-agent-ready"
      if [ -n "${GH_STUB_CLAIMED:-}" ] && [ -f "$GH_STUB_CLAIMED" ]; then
        grep -Fxv -f "$GH_STUB_CLAIMED" "$src" > "$src.gql" 2>/dev/null || true
        src="$src.gql"
      fi
      nodes=""
      sep=""
      while IFS= read -r num; do
        [ -n "$num" ] || continue
        nodes="$nodes$sep{\"number\":$num}"
        sep=","
      done < "$src"
      prog=""
      prev=""
      for a in "$@"; do
        case "$prev" in
          --jq) prog="$a" ;;
        esac
        prev="$a"
      done
      printf '{"data":{"repository":{"issues":{"nodes":[%s]}}}}' "$nodes" | jq "${prog:-.}" 2>/dev/null || true
      exit 0
      ;;
    */events)
      n="$(printf '%s\n' "$2" | sed -E 's/.*issues\/([0-9]+)\/events/\1/')"
      prog=""
      prev=""
      for a in "$@"; do
        case "$prev" in
          --jq) prog="$a" ;;
        esac
        prev="$a"
      done
      jq "${prog}" "${GH_STUB_DATA:?}/events-$n" 2>/dev/null || true
      exit 0
      ;;
    *commits/*/check-runs)
      printf '%s\n' "${GH_STUB_CHECK_RUNS:-}"
      exit 0
      ;;
    */pulls/*/reviews | */pulls/*/comments | */issues/*/comments)
      n="$(printf '%s\n' "$2" | sed -E 's#.*/pulls/([0-9]+)/reviews#reviews-\1#; s#.*/pulls/([0-9]+)/comments#prcomments-\1#; s#.*/issues/([0-9]+)/comments#issuecomments-\1#')"
      prog=""
      prev=""
      for a in "$@"; do
        case "$prev" in
          --jq) prog="$a" ;;
        esac
        prev="$a"
      done
      jq -r "${prog}" "${GH_STUB_DATA:?}/${n}" 2>/dev/null || true
      exit 0
      ;;
  esac
  n="$(printf '%s\n' "$2" | sed -E 's/.*issues\/([0-9]+)\/timeline.*/\1/')"
  cat "${GH_STUB_DATA:?}/timeline-$n" 2>/dev/null
  exit 0
fi
if [ "$1" = "issue" ] && [ "${2:-}" = "view" ]; then
  n="$3"
  fields=""
  prog=""
  prev=""
  for a in "$@"; do
    case "$prev" in
      --json) fields="$a" ;;
      --jq) prog="$a" ;;
    esac
    prev="$a"
  done
  if [ "${fields:-}" = "comments" ] && [ "$n" = "777" ]; then
    printf 'not-a-number\n'
    exit 0
  fi
  if [ -n "$prog" ]; then
    if [ "$fields" = "comments" ]; then
      jq "$prog" "${GH_STUB_DATA:?}/comments-$n" 2>/dev/null || printf '%s\n' -1
    elif [ "$fields" = "body" ]; then
      jq -Rs '{body: .}' "${GH_STUB_DATA:?}/${fields%%,*}-$n" 2>/dev/null | jq "$prog" 2>/dev/null || true
    else
      jq "$prog" "${GH_STUB_DATA:?}/${fields%%,*}-$n" 2>/dev/null || true
    fi
    exit 0
  fi
  [ -f "${GH_STUB_DATA:?}/view-$n" ] || exit 1
  cat "${GH_STUB_DATA:?}/view-$n"
  exit 0
fi
if [ "$1" = "issue" ] && [ "${2:-}" = "edit" ]; then
  if [ -n "${GH_STUB_CLAIMED:-}" ]; then
    prev=""
    for a in "$@"; do
      if [ "$prev" = "--add-label" ] && [ "$a" = "agent-working" ]; then
        printf '%s\n' "$3" >> "$GH_STUB_CLAIMED"
      fi
      prev="$a"
    done
  fi
  exit 0
fi
if [ "$1" = "issue" ] && [ "$2" = "create" ]; then
  printf '%s\n' "${GH_STUB_TRIAGE_CREATE:-}"
  exit 0
fi
if [ "$1" = "issue" ] && [ "$2" = "list" ]; then
  case "$*" in
    *--search*)
      printf '%s\n' "${GH_STUB_TRIAGE_DIGEST:-}"
      exit 0
      ;;
    *--jq*) ;;
    *--json*)
      cat "${GH_STUB_DATA:?}/triage-pile.json" 2>/dev/null
      exit 0
      ;;
  esac
fi
label=""; jq=""
while [ $# -gt 0 ]; do
  case "$1" in
    --label) label="$2"; shift 2 ;;
    --jq) jq="$2"; shift 2 ;;
    *) shift ;;
  esac
done
if [ "$jq" = "length" ]; then
  cat "${GH_STUB_DATA:?}/count-$label" 2>/dev/null
  exit 0
fi
if [ "$jq" = ".[].number" ]; then
  cat "${GH_STUB_DATA:?}/numbers-$label" 2>/dev/null
  exit 0
fi
if [ -n "$label" ] && [ -n "$jq" ]; then
  if [ -n "${GH_STUB_CLAIMED:-}" ] && [ -f "$GH_STUB_CLAIMED" ]; then
    grep -Fxv -f "$GH_STUB_CLAIMED" "${GH_STUB_DATA:?}/rows-$label" 2>/dev/null || true
    exit 0
  fi
  cat "${GH_STUB_DATA:?}/rows-$label" 2>/dev/null
  exit 0
fi
exit 0`

const tokenStubBody = `if [ "$1" != "gh" ]; then
  echo "stub: expected first arg gh, got: $*" >&2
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
      --abbrev-ref)
        echo "${GIT_STUB_BRANCH:-master}"
        ;;
      HEAD)
        if [ -n "$GIT_STUB_HEAD_RC" ]; then
          exit "$GIT_STUB_HEAD_RC"
        fi
        echo "${GIT_STUB_HEAD:-}"
        ;;
      origin/master)
        echo "${GIT_STUB_UPSTREAM:-}"
        ;;
    esac
    ;;
  fetch)
    exit "${GIT_STUB_FETCH_RC:-0}"
    ;;
  pull)
    exit "${GIT_STUB_PULL_RC:-0}"
    ;;
  status)
    case "$2" in
      *slot-*)
        echo "${GIT_STUB_STATUS_SLOT:-}"
        ;;
      *)
        echo "$GIT_STUB_STATUS"
        ;;
    esac
    exit 0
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
    esac
    exit 0
    ;;
esac
exit 0`

func stubPath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"sed", "cat", "jq", "sleep", "mkdir", "grep"} {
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
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func stubGh(t *testing.T, dir string) {
	t.Helper()
	stubBin(t, dir, "opencode", "exit 0")
	stubBin(t, dir, "gh", ghStubBody)
}

func stubOpencode(t *testing.T, dir string) {
	t.Helper()
	stubBin(t, dir, "opencode",
		`if [ -n "$STUB_OPENCODE_LOG" ]; then echo "opencode $*" >> "$STUB_OPENCODE_LOG"; fi
if [ -n "$STUB_OPENCODE_ECHO" ]; then echo "$STUB_OPENCODE_ECHO"; fi
if [ -n "$STUB_OPENCODE_SLEEP" ]; then sleep "$STUB_OPENCODE_SLEEP" >/dev/null 2>&1; fi
exit ${STUB_OPENCODE_RC:-0}`)
}

func stubTail(t *testing.T, dir string) {
	t.Helper()
	stubBin(t, dir, "tail", "if [ \"$1\" = \"-f\" ]; then shift; fi\ncat \"$@\"")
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
	stubBin(t, dir, "tail", "if [ \"$1\" = \"-f\" ]; then shift; fi\ncat \"$@\"\necho ready > \""+flag+"\"\nsleep 1")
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
	t.Helper()
	data := t.TempDir()
	t.Setenv("GH_STUB_DATA", data)
	return data
}

func writeStubData(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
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

func containsLine(text, want string) bool {
	for _, line := range strings.Split(text, "\n") {
		if line == want {
			return true
		}
	}
	return false
}
