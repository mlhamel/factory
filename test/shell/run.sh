#!/usr/bin/env bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# test/shell/run.sh — committed harness for the bootstrap scripts.
#
# Each case runs the real script with a scratch HOME and stub binaries on
# PATH: no sudo, no apt, no network, no model downloads. Stubs record every
# invocation to $STUB_LOG so cases can assert on what was called.
#
# Scripts are invoked via `bash` on purpose: it keeps the harness working
# regardless of file modes, and `setup.sh` itself invokes the other two
# directly. The harness previously surfaced a missing +x on these three
# scripts (they were mode 644 in git, so direct execution failed 126 on a
# fresh clone); that was fixed on this branch by commit 4a1eec9d ("fix:
# restore executable bit on bootstrap scripts"). See test/README.md. The
# exec-bits case keeps every tracked script guarded now: the GitHub API
# commits behind the web UI's PRs cannot record mode changes, so +x is
# lost again whenever a PR flow rewrites a file.
#
# The bin/oc-tokens cases are a variant on the recipe: instead of stub
# binaries they build a real SQLite database with python3 so the script's
# SQL reporting runs end to end. bin/oc-tokens is invoked via `bash` so the
# suite never depends on its file mode; the exec-bits case guards the mode.
#
#   bash test/shell/run.sh           # run everything
#   bash test/shell/run.sh ollama    # only cases matching "ollama"
#
# Exit code is non-zero when any case fails. The gateway-down case takes
# ~30s: setup-ollama.sh retries the gateway for 30 x 1s by design.

set -u

# A drainer-child shell inherits QUEUE_DRAIN_SNAPSHOT=1, which makes every
# direct `bash opencode/queue-drain.sh` invocation delete that script on exit
# (the snapshot-exec self-cleanup trap treats $0 as the snapshot copy). Unset
# the drainer's own snapshot plumbing so suite runs behave like a normal shell.
unset QUEUE_DRAIN_SNAPSHOT QUEUE_DRAIN_SCRIPT QUEUE_DRAIN_SNAPSHOT_PATH

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
FILTER="${1:-}"
OPENCODE_PIN="$(. "${ROOT}/versions.env" >/dev/null 2>&1; printf '%s' "${OPENCODE_VERSION:-unknown}")"
DIRECTOR_PIN="$(. "${ROOT}/versions.env" >/dev/null 2>&1; printf '%s' "${DIRECTOR_VERSION:-unknown}")"
CANVAS_PIN="$(. "${ROOT}/versions.env" >/dev/null 2>&1; printf '%s' "${AGENT_CANVAS_VERSION:-unknown}")"
export STUB_CANVAS_PIN="$CANVAS_PIN"
export STUB_OPENCODE_VERSION="${STUB_OPENCODE_VERSION:-${OPENCODE_PIN}}"
export STUB_DOCKER_VERSION="${STUB_DOCKER_VERSION:-${OPENCODE_PIN}}"
export STUB_DIRECTOR_VERSION_OUTPUT="${STUB_DIRECTOR_VERSION_OUTPUT:-director version ${DIRECTOR_PIN}}"
PASS_COUNT=0
FAIL_COUNT=0
SKIP_COUNT=0
FAILED=()
CASE_FAILED=0

# --- assertions (set CASE_FAILED, keep going) -------------------------------

check_rc() {
  local want="$1" got="$2" desc="$3"
  if [ "${want}" != "${got}" ]; then
    echo "  FAIL: ${desc} (want exit ${want}, got ${got})" >&2
    CASE_FAILED=1
  fi
}

check_rc_nonzero() {
  local got="$1" desc="$2"
  if [ "${got}" -eq 0 ]; then
    echo "  FAIL: ${desc} (want non-zero exit, got 0)" >&2
    CASE_FAILED=1
  fi
}

check_empty() {
  local file="$1" desc="$2"
  if [ ! -s "${file}" ]; then
    return 0
  fi
  echo "  FAIL: ${desc} (expected empty, got $(wc -c < "${file}") bytes)" >&2
  CASE_FAILED=1
}

check_contains() {
  local file="$1" needle="$2" desc="$3"
  if grep -qF -- "${needle}" "${file}"; then
    return 0
  fi
  echo "  FAIL: ${desc} (missing '${needle}')" >&2
  CASE_FAILED=1
}

check_not_contains() {
  local file="$1" needle="$2" desc="$3"
  if grep -qF -- "${needle}" "${file}"; then
    echo "  FAIL: ${desc} (unexpected '${needle}')" >&2
    CASE_FAILED=1
  fi
}

check_line_order() {
  local file="$1" first="$2" second="$3" desc="$4"
  local ln_first ln_second
  ln_first="$(grep -nF -- "${first}" "${file}" | head -n 1 | cut -d: -f1)"
  ln_second="$(grep -nF -- "${second}" "${file}" | head -n 1 | cut -d: -f1)"
  if [ -n "${ln_first}" ] && [ -n "${ln_second}" ] && [ "${ln_first}" -lt "${ln_second}" ]; then
    return 0
  fi
  echo "  FAIL: ${desc} ('${first}' at line ${ln_first:-none}, '${second}' at line ${ln_second:-none})" >&2
  CASE_FAILED=1
}

check_symlink_to() {
  local link="$1" target="$2" desc="$3"
  if [ -L "${link}" ] && [ "$(readlink "${link}")" = "${target}" ]; then
    return 0
  fi
  echo "  FAIL: ${desc} (want symlink ${link} -> ${target})" >&2
  CASE_FAILED=1
}

check_mode() {
  local want="$1" file="$2" desc="$3" got
  got="$(stat -c %a -- "${file}" 2>/dev/null || echo missing)"
  if [ "${want}" != "${got}" ]; then
    echo "  FAIL: ${desc} (want mode ${want}, got ${got})" >&2
    CASE_FAILED=1
  fi
}

# --- per-case sandbox -------------------------------------------------------

new_case() {
  # A drain-pass agent session exporting the live drainer's env would make
  # the script treat the real file as a snapshot (and rm it on exit);
  # every case starts from a clean drainer environment.
  unset BASH_ENV QUEUE_DRAIN_GH_APP_TOKEN QUEUE_DRAIN_LOCK_FILE \
    QUEUE_DRAIN_LOG_DIR QUEUE_DRAIN_MODEL QUEUE_DRAIN_REPO \
    QUEUE_DRAIN_REPO_DIR QUEUE_DRAIN_SCRIPT QUEUE_DRAIN_SNAPSHOT \
    QUEUE_DRAIN_SNAPSHOT_PATH QUEUE_DRAIN_TIMEOUT_SECONDS
  CASE_HOME="$(mktemp -d "${TMPDIR:-/tmp}/factory-test-home.XXXXXX")"
  CASE_BIN="$(mktemp -d "${TMPDIR:-/tmp}/factory-test-bin.XXXXXX")"
  STUB_LOG="${CASE_HOME}/stub.log"
  export HOME="${CASE_HOME}" STUB_LOG
  # Stubs win (CASE_BIN is first); the rest is inherited so real tools
  # resolve wherever they happen to live — python3 is /usr/local/bin here
  # (python3.13), and the oc-tokens fixtures plus the openhands config
  # validity check need it.
  PATH="${CASE_BIN}:${PATH}"
  export PATH
  touch "${STUB_LOG}"
  trap 'rm -rf "${CASE_HOME}" "${CASE_BIN}"' EXIT
}

finish_case() {
  exit "${CASE_FAILED}"
}

# --- PATH surgery ------------------------------------------------------------

# path_without TOOL... — print PATH with every directory that can resolve one
# of the listed tools removed. Fresh-install scenarios need those tools to be
# genuinely absent on the host; an exit-127 shadow in CASE_BIN cannot fake
# absence because `command -v` resolves any executable found on PATH.
path_without() {
  local out="" d tool skip
  local IFS=':'
  for d in ${PATH}; do
    skip=""
    for tool in "$@"; do
      if [ -x "${d}/${tool}" ]; then
        skip=1
        break
      fi
    done
    [ -n "${skip}" ] || out="${out:+${out}:}${d}"
  done
  printf '%s' "${out}"
}

# require_file — guard for cases exercising oh-fix's text/binary
# classification, which leans on file(1) for mimetypes. Hosts without
# file(1) cannot run those cases meaningfully; bail out as skipped
# (rc 125, caught by run_case) instead of failing spuriously.
require_file() {
  if command -v file >/dev/null 2>&1; then
    return 0
  fi
  echo "SKIP: file(1) not installed; oh-fix mode classification requires it"
  return 125
}

# --- stubs (written into $CASE_BIN, first on PATH) --------------------------

stub_curl() {
  cat > "${CASE_BIN}/curl" <<'CURL_EOF'
#!/bin/sh
echo "curl $*" >> "$STUB_LOG"
case "$*" in
  *localhost:11434*)
    exit "${STUB_GATEWAY_RC:-0}"
    ;;
  *api/info*)
    printf '%s' "${STUB_WEB_CODE:-200}"
    exit 0
    ;;
  *opencode.ai/v2/install*)
    cat <<'INSTALLER_EOF'
#!/bin/sh
echo "fake-opencode-installer args: $*" >> "$STUB_LOG"
# STUB_LAND_OPENCODE=1 lands a binary echoing the requested --version pin
# where the current (drifted or absent) opencode lives on PATH, so a later
# re-check in the sync cases sees the fix.
if [ "${STUB_LAND_OPENCODE:-0}" = "1" ]; then
  VER="$(printf '%s\n' "$*" | sed -n 's/.*--version \([^ ]*\).*/\1/p')"
  OC_PATH="$(command -v opencode 2>/dev/null || printf '%s/opencode' "${PATH%%:*}")"
  { printf '#!/bin/sh\n'
    printf 'echo "opencode %s" >> "%s"\n' "${VER}" "${STUB_LOG}"
    printf 'echo "opencode %s"\n' "${VER}"
  } > "${OC_PATH}"
  chmod +x "${OC_PATH}"
  echo "fake-opencode-installer landed ${OC_PATH} at ${VER}" >> "$STUB_LOG"
fi
INSTALLER_EOF
    exit 0
    ;;
  *raw.githubusercontent.com/mlhamel/director/main/install.sh*)
    cat <<'INSTALLER_EOF'
#!/bin/sh
echo "fake-director-installer args: $*" >> "$STUB_LOG"
echo "fake-director-installer os=$(uname -s) arch=$(uname -m)" >> "$STUB_LOG"
mkdir -p "$HOME/.local/bin"
cat > "$HOME/.local/bin/director" <<'DIRECTOR_EOF'
#!/bin/sh
echo "director $*" >> "$STUB_LOG"
case "$1" in
  doctor) exit 0 ;;
  version) echo "${STUB_DIRECTOR_VERSION_OUTPUT-}" ;;
  install) exit 0 ;;
  *) exit 0 ;;
esac
DIRECTOR_EOF
chmod +x "$HOME/.local/bin/director"
# STUB_LAND_DIRECTOR=1 additionally overwrites the drifted director stub on
# PATH (the sync cases re-check through it after the fix).
if [ "${STUB_LAND_DIRECTOR:-0}" = "1" ]; then
  VER="$(printf '%s\n' "$*" | sed -n 's/.*--version \([^ ]*\).*/\1/p')"
  D_PATH="$(command -v director 2>/dev/null || printf '%s/director' "${PATH%%:*}")"
  { printf '#!/bin/sh\n'
    printf 'echo "director $*" >> "$STUB_LOG"\n'
    printf 'case "$1" in\n'
    printf '  doctor) exit 0 ;;\n'
    printf '  version) echo "director version %s" ;;\n' "${VER}"
    printf '  install) exit 0 ;;\n'
    printf '  *) exit 0 ;;\n'
    printf 'esac\n'
  } > "${D_PATH}"
  chmod +x "${D_PATH}"
  echo "fake-director-installer landed ${D_PATH} at ${VER}" >> "$STUB_LOG"
fi
INSTALLER_EOF
    exit 0
    ;;
  *)
    exit 0
    ;;
esac
CURL_EOF
  chmod +x "${CASE_BIN}/curl"
}

write_ollama_stub_template() {
  cat > "${CASE_BIN}/.ollama-stub-template" <<'OLLAMA_EOF'
#!/bin/sh
echo "ollama $*" >> "$STUB_LOG"
if [ "${1:-}" = "pull" ] && [ "${2:-}" = "${STUB_OLLAMA_FAIL:-}" ]; then
  echo "stub: failing pull of $2" >&2
  exit 1
fi
exit 0
OLLAMA_EOF
}

stub_ollama() {
  write_ollama_stub_template
  cp "${CASE_BIN}/.ollama-stub-template" "${CASE_BIN}/ollama"
  chmod +x "${CASE_BIN}/ollama"
}

stub_uname() {
  cat > "${CASE_BIN}/uname" <<'UNAME_EOF'
#!/bin/sh
# Reports the stubbed OS/arch when set, delegates to the real uname
# otherwise. Lets the harness simulate Darwin on a Linux box.
case "${1:-}" in
  -s)
    if [ -n "${STUB_UNAME_S:-}" ]; then echo "${STUB_UNAME_S}"; exit 0; fi
    ;;
  -m)
    if [ -n "${STUB_UNAME_M:-}" ]; then echo "${STUB_UNAME_M}"; exit 0; fi
    ;;
esac
exec /usr/bin/uname "$@"
UNAME_EOF
  chmod +x "${CASE_BIN}/uname"
}

stub_brew() {
  write_ollama_stub_template
  cat > "${CASE_BIN}/brew" <<'BREW_EOF'
#!/bin/sh
echo "brew $*" >> "$STUB_LOG"
case "$*" in
  "install ollama")
    # The install makes the binary appear, like the real formula does.
    cp "$(dirname "$0")/.ollama-stub-template" "$(dirname "$0")/ollama"
    chmod +x "$(dirname "$0")/ollama"
    exit 0
    ;;
  "services start ollama")
    exit "${STUB_BREW_SERVICES_RC:-0}"
    ;;
  bundle*)
    exit "${STUB_BREW_BUNDLE_RC:-0}"
    ;;
  list*)
    # Nothing installed via brew in the sandbox: empty output.
    exit 0
    ;;
  *)
    exit 0
    ;;
esac
BREW_EOF
  chmod +x "${CASE_BIN}/brew"
}

stub_opencode() {
  cat > "${CASE_BIN}/opencode" <<'OPENCODE_EOF'
#!/bin/sh
echo "opencode $*" >> "$STUB_LOG"
case "${1:-}" in
  --version) echo "${STUB_OPENCODE_VERSION-}" ;;
  reload) exit 0 ;;
  run)
    if [ -n "${STUB_OPENCODE_RUN_SLEEP:-}" ]; then sleep "${STUB_OPENCODE_RUN_SLEEP}"; fi
    exit "${STUB_OPENCODE_RUN_RC:-0}"
    ;;
  *) exit 0 ;;
esac
OPENCODE_EOF
  chmod +x "${CASE_BIN}/opencode"
}

stub_director() {
  cat > "${CASE_BIN}/director" <<'DIRECTOR_EOF'
#!/bin/sh
echo "director $*" >> "$STUB_LOG"
case "${1:-}" in
  doctor) exit "${STUB_DIRECTOR_DOCTOR_RC:-0}" ;;
  version) echo "${STUB_DIRECTOR_VERSION_OUTPUT-}" ;;
  install) exit 0 ;;
  *) exit 0 ;;
esac
DIRECTOR_EOF
  chmod +x "${CASE_BIN}/director"
}

stub_dpkg() {
  cat > "${CASE_BIN}/dpkg" <<'DPKG_EOF'
#!/bin/sh
exit 1
DPKG_EOF
  chmod +x "${CASE_BIN}/dpkg"
}

stub_sudo() {
  cat > "${CASE_BIN}/sudo" <<'SUDO_EOF'
#!/bin/sh
echo "sudo $*" >> "$STUB_LOG"
exit 1
SUDO_EOF
  chmod +x "${CASE_BIN}/sudo"
}

write_ollama_config() {
  mkdir -p "${CASE_HOME}/.config/opencode"
  cat > "${CASE_HOME}/.config/opencode/opencode.json" <<'JSON_EOF'
{
  "providers": {
    "ollama": {
      "models": {
        "qwen3:4b": {},
        "glm-5.3-flash:cloud": {}
      }
    }
  }
}
JSON_EOF
}

stub_docker() {
  cat > "${CASE_BIN}/docker" <<'DOCKER_EOF'
#!/bin/sh
echo "docker $*" >> "$STUB_LOG"
case "$*" in
  "info")
    exit 0
    ;;
  "ps --format {{.Names}}")
    if [ -n "${STUB_DOCKER_PS:-}" ]; then printf '%s\n' "${STUB_DOCKER_PS}"; fi
    exit 0
    ;;
  "ps -a --format {{.Names}}")
    if [ -n "${STUB_DOCKER_PS_A:-}" ]; then
      printf '%s\n' "${STUB_DOCKER_PS_A}"
    elif [ -n "${STUB_DOCKER_LAND_MARK:-}" ] && [ -f "${STUB_DOCKER_LAND_MARK}" ]; then
      printf '%s\n' "openhands-canvas"
    fi
    exit 0
    ;;
  *test\ -x\ /home/openhands/.opencode/bin/opencode*)
    exit "${STUB_DOCKER_TEST_X_RC:-0}"
    ;;
  *test\ -f\ /home/openhands/.openhands/agent-profiles/*)
    # Default: the profile is absent in the "container" (first up).
    # Set STUB_DOCKER_PROFILES_RC=0 to pretend all profiles are present.
    exit "${STUB_DOCKER_PROFILES_RC:-1}"
    ;;
  *--version*)
    if [ -n "${STUB_DOCKER_STALE:-}" ] && ! grep -qs "opencode.ai/v2/install" "${STUB_LOG}"; then
      echo "${STUB_DOCKER_PRE_VERSION-}"
    else
      echo "${STUB_DOCKER_VERSION-}"
    fi
    exit 0
    ;;
  "inspect -f {{.State.Running}} openhands-canvas")
    echo "${STUB_DOCKER_RUNNING:-true}"
    exit 0
    ;;
  "inspect -f {{.Config.Image}} {{.Config.User}} openhands-canvas")
    if [ -n "${STUB_DOCKER_LAND_MARK:-}" ] && [ -f "${STUB_DOCKER_LAND_MARK}" ]; then
      printf '%s\n' "factory/agent-canvas:${STUB_CANVAS_PIN}-uid$(id -u)-gid$(id -g) $(id -u):$(id -g)"
    else
      printf '%s\n' "${STUB_DOCKER_IDENTITY:-factory/agent-canvas:${STUB_CANVAS_PIN}-uid$(id -u)-gid$(id -g) $(id -u):$(id -g)}"
    fi
    exit 0
    ;;
  *inspect*".Source"*)
    printf '%s\n' "${STUB_DOCKER_KEY_SOURCE:-}"
    exit 0
    ;;
  "logs --tail 30 openhands-canvas")
    echo "Browser config directory is not writable"
    exit 0
    ;;
  "stop openhands-canvas")
    exit "${STUB_DOCKER_STOP_RC:-0}"
    ;;
  *"--entrypoint tar"*)
    exit "${STUB_DOCKER_TAR_RC:-0}"
    ;;
  *"/migrate-ownership.sh"*)
    exit "${STUB_DOCKER_MIGRATE_RC:-0}"
    ;;
  *inspect*)
    echo "running"
    exit 0
    ;;
  *factory/agent-canvas:*)
    # STUB_DOCKER_LAND_MARK=path: a build/run touching the local pinned
    # canvas image writes the mark; the sync cases consult it via the
    # identity and ps -a probes above before re-checking the drift.
    # Kept last: the tar and migrate-ownership docker runs carry "$IMAGE"
    # in their args too, so this branch must never shadow theirs.
    if [ -n "${STUB_DOCKER_LAND_MARK:-}" ]; then
      : > "${STUB_DOCKER_LAND_MARK}"
    fi
    exit 0
    ;;
  *)
    exit 0
    ;;
esac
DOCKER_EOF
  chmod +x "${CASE_BIN}/docker"
}

stub_setfacl() {
  cat > "${CASE_BIN}/setfacl" <<'SETFACL_EOF'
#!/bin/sh
echo "setfacl $*" >> "$STUB_LOG"
exit 0
SETFACL_EOF
  chmod +x "${CASE_BIN}/setfacl"
}

stub_tailscale() {
  cat > "${CASE_BIN}/tailscale" <<'TAILSCALE_EOF'
#!/bin/sh
echo "tailscale $*" >> "$STUB_LOG"
case "$*" in
  "ip -4")
    if [ -n "${STUB_TAILSCALE_IP-100.64.0.1}" ]; then
      printf '%s\n' "${STUB_TAILSCALE_IP-100.64.0.1}"
    fi
    exit "${STUB_TAILSCALE_RC:-0}"
    ;;
  *)
    exit 0
    ;;
esac
TAILSCALE_EOF
  chmod +x "${CASE_BIN}/tailscale"
}

stub_systemctl() {
  cat > "${CASE_BIN}/systemctl" <<'SYSTEMCTL_EOF'
#!/bin/sh
echo "systemctl $*" >> "$STUB_LOG"
case "$*" in
  "--user is-active opencode-web.service")
    # STUB_SYSTEMCTL_STATE_FILE (when set) makes the service stateful:
    # restart/start creates the mark, stop removes it — like the docker
    # stub's land-mark, so a fix can flip is-active from inactive to active.
    if [ -n "${STUB_SYSTEMCTL_STATE_FILE:-}" ] && [ -f "${STUB_SYSTEMCTL_STATE_FILE}" ]; then
      printf 'active\n'
      exit 0
    fi
    printf '%s\n' "${STUB_SYSTEMCTL_ACTIVE:-active}"
    if [ "${STUB_SYSTEMCTL_ACTIVE:-active}" = "active" ]; then exit 0; else exit 3; fi
    ;;
  "--user restart opencode-web.service"|"--user start opencode-web.service")
    if [ -n "${STUB_SYSTEMCTL_STATE_FILE:-}" ]; then : > "${STUB_SYSTEMCTL_STATE_FILE}"; fi
    exit 0
    ;;
  "--user stop opencode-web.service")
    if [ -n "${STUB_SYSTEMCTL_STATE_FILE:-}" ]; then rm -f "${STUB_SYSTEMCTL_STATE_FILE}"; fi
    exit 0
    ;;
  "--user is-active opencode-queue-drain.timer")
    # STUB_SYSTEMCTL_DRAIN_STATE_FILE (when set) makes the timer
    # stateful: restart/enable creates the mark, disable removes it —
    # the same land-mark pattern as the web service above.
    if [ -n "${STUB_SYSTEMCTL_DRAIN_STATE_FILE:-}" ] && [ -f "${STUB_SYSTEMCTL_DRAIN_STATE_FILE}" ]; then
      printf 'active\n'
      exit 0
    fi
    printf '%s\n' "${STUB_SYSTEMCTL_DRAIN_TIMER:-active}"
    if [ "${STUB_SYSTEMCTL_DRAIN_TIMER:-active}" = "active" ]; then exit 0; else exit 3; fi
    ;;
  "--user is-active opencode-queue-drain.service")
    printf '%s\n' "${STUB_SYSTEMCTL_DRAIN_SERVICE:-inactive}"
    if [ "${STUB_SYSTEMCTL_DRAIN_SERVICE:-inactive}" = "active" ]; then exit 0; else exit 3; fi
    ;;
  "--user show opencode-queue-drain.service -p Result --value")
    printf '%s\n' "${STUB_SYSTEMCTL_DRAIN_RESULT:-success}"
    exit 0
    ;;
  "--user enable --now opencode-queue-drain.timer"|"--user restart opencode-queue-drain.timer")
    if [ -n "${STUB_SYSTEMCTL_DRAIN_STATE_FILE:-}" ]; then : > "${STUB_SYSTEMCTL_DRAIN_STATE_FILE}"; fi
    exit 0
    ;;
  "--user disable --now opencode-queue-drain.timer")
    if [ -n "${STUB_SYSTEMCTL_DRAIN_STATE_FILE:-}" ]; then rm -f "${STUB_SYSTEMCTL_DRAIN_STATE_FILE}"; fi
    exit 0
    ;;
  *)
    exit 0
    ;;
esac
SYSTEMCTL_EOF
  chmod +x "${CASE_BIN}/systemctl"
}

stub_gh() {
  cat > "${CASE_BIN}/gh" <<'GH_EOF'
#!/bin/sh
echo "gh $*" >> "$STUB_LOG"
case "${1:-}" in
  --version) echo "gh version ${STUB_GH_VERSION:-2.106.0}" ;;
esac
exit 0
GH_EOF
  chmod +x "${CASE_BIN}/gh"
}

# stub_pgrep answers reap's live-session probe; rc 1 (the default)
# means no matching session, rc 0 fakes a live one. It is logged so
# cases can show the probe ran.
stub_pgrep() {
  cat > "${CASE_BIN}/pgrep" <<'PGREP_EOF'
#!/bin/sh
echo "pgrep $*" >> "$STUB_LOG"
exit "${STUB_PGREP_RC:-1}"
PGREP_EOF
  chmod +x "${CASE_BIN}/pgrep"
}

# --- queue-drain.sh ---------------------------------------------------------
# The drainer runs one headless opencode session per agent-ready issue.
# Cases stub gh-app-token (the App helper), opencode, gh and systemctl;
# the checkout is a scratch repo with a bare origin (drain_repo), so no
# case touches the real checkout or the network.

stub_gh_app_token() {
  mkdir -p "${CASE_HOME}/.local/bin"
  cat > "${CASE_HOME}/.local/bin/gh-app-token" <<'GHAPP_EOF'
#!/bin/sh
echo "gh-app-token $*" >> "$STUB_LOG"
# The drainer asks gh --jq for derived values, so the stub answers with
# the final outputs: STUB_GH_OLDEST (bare number or empty),
# STUB_GH_BODY, STUB_GH_PR_URL, STUB_GH_COUNT_* (bare numbers for
# --jq length). STUB_GH_BODY uses '-' (not ':-') so an explicitly empty
# body stays empty. STUB_GH_ARTIFACT_RC fails `issue artifact create`,
# so cases can exercise a failed upload. The list/show reports also need
# row data: STUB_GH_ROW_* (issue list rows), STUB_GH_VIEW_ROW (issue
# view --json title,state,labels fields one per line), STUB_GH_PR_ALL
# (searched PR as newline-separated url/state/createdAt/mergedAt),
# STUB_GH_API_TIME (needs-human timeline event) and STUB_GH_VIEW_RC
# (issue view exit). STUB_GH_CLAIM_AGE answers the claim-comment age
# probe (default -1, none found), STUB_GH_WORKING_LABEL_AGE the
# agent-working label-event probe (default unset, none found),
# STUB_GH_REAP_EDIT_RC fails the reap
# relabel (default 0), and STUB_PGREP_RC fakes the live-session probe's
# verdict (default 1, none).
#
# The review loop adds PR and review-input fixtures: STUB_GH_PR_NUMBERS
# (open queue PR numbers, the pr list --json number call),
# STUB_GH_PR_HEAD (pr view --json headRefName) and STUB_GH_PR_BODY (pr
# view --json body) feed review_launch, and the @tsv rows
# STUB_GH_REVIEWS / STUB_GH_REVIEW_COMMENTS / STUB_GH_ISSUE_COMMENTS
# answer the three api reviews|comments REST calls (columns:
# timestamp, kind, id, author, path, line, body).
# The rebase sweep reads STUB_GH_QUEUE_PRS (num,branch,body @tsv rows of
# the open PRs) and gates on STUB_GH_DONE_ISSUES (agent-done issue
# numbers).
case "$*" in
  *issue\ list*agent-working*number,title*)
    printf '%s\n' "${STUB_GH_ROW_WORKING-}"
    exit 0
    ;;
  *issue\ list*agent-done*number,title*)
    printf '%s\n' "${STUB_GH_ROW_DONE-}"
    exit 0
    ;;
  *issue\ list*agent-done*)
    printf '%s\n' "${STUB_GH_DONE_ISSUES-}"
    exit 0
    ;;
  *issue\ list*needs-human*number,title*)
    printf '%s\n' "${STUB_GH_ROW_BROKEN-}"
    exit 0
    ;;
  *issue\ view*title,state,labels*)
    printf '%s\n' "${STUB_GH_VIEW_ROW-}"
    exit 0
    ;;
  *pr\ list*--search*)
    printf '%s\n' "${STUB_GH_PR_ALL-}"
    exit 0
    ;;
  *pr\ list*number,headRefName*)
    printf '%s\n' "${STUB_GH_QUEUE_PRS-}"
    exit 0
    ;;
  *pr\ list*--json\ number*)
    printf '%s\n' "${STUB_GH_PR_NUMBERS-}"
    exit 0
    ;;
  *pr\ view*--json\ headRefName*)
    printf '%s\n' "${STUB_GH_PR_HEAD-agent-42}"
    exit 0
    ;;
  *pr\ view*--json\ body*)
    printf '%s' "${STUB_GH_PR_BODY-Closes #42.}"
    exit 0
    ;;
  *api*timeline*)
    printf '%s\n' "${STUB_GH_API_TIME-}"
    exit 0
    ;;
  *api*pulls*reviews*)
    printf '%s\n' "${STUB_GH_REVIEWS-}"
    exit 0
    ;;
  *api*pulls*comments*)
    printf '%s\n' "${STUB_GH_REVIEW_COMMENTS-}"
    exit 0
    ;;
  *api*issues*comments*)
    printf '%s\n' "${STUB_GH_ISSUE_COMMENTS-}"
    exit 0
    ;;
  *issues*events*)
    printf '%s\n' "${STUB_GH_WORKING_LABEL_AGE-}"
    exit 0
    ;;
  *issue\ list*agent-ready*)
    case "$*" in
      *sort_by*) printf '%s\n' "${STUB_GH_OLDEST:-}" ;;
      *) printf '%s\n' "${STUB_GH_COUNT_READY:-0}" ;;
    esac
    exit 0
    ;;
  *issue\ list*agent-working*)
    printf '%s\n' "${STUB_GH_COUNT_WORKING:-0}"
    exit 0
    ;;
  *issue\ list*needs-human*)
    printf '%s\n' "${STUB_GH_COUNT_BLOCKED:-0}"
    exit 0
    ;;
  *issue\ artifact\ create*)
    exit "${STUB_GH_ARTIFACT_RC:-0}"
    ;;
  *issue\ view*--json\ comments*)
    printf '%s\n' "${STUB_GH_CLAIM_AGE--1}"
    exit 0
    ;;
  *--remove-label\ agent-working\ --add-label\ needs-human*)
    exit "${STUB_GH_REAP_EDIT_RC:-0}"
    ;;
  *issue\ view*)
    printf '%s' "${STUB_GH_BODY-Do the thing.}"
    exit "${STUB_GH_VIEW_RC:-0}"
    ;;
  *pr\ list*)
    printf '%s\n' "${STUB_GH_PR_URL:-}"
    exit 0
    ;;
  *)
    exit "${STUB_GH_RC:-0}"
    ;;
esac
GHAPP_EOF
  chmod +x "${CASE_HOME}/.local/bin/gh-app-token"
}

# drain_repo prints the path of a scratch git repo with a bare origin:
# clean, on master, up to date — the checkout a drain pass expects. The
# agent-42 branch mirrors the PR head the review sessions check out.
drain_repo() {
  local origin="${CASE_HOME}/origin.git" clone="${CASE_HOME}/repo"
  git init --bare -q "${origin}" 2>/dev/null
  git clone -q "${origin}" "${clone}" 2>/dev/null
  git -C "${clone}" config user.name "Test"
  git -C "${clone}" config user.email "test@example.com"
  printf 'x\n' > "${clone}/file.txt"
  git -C "${clone}" add file.txt
  git -C "${clone}" commit -qm "init"
  git -C "${clone}" push -q -u origin HEAD:master
  git -C "${clone}" branch agent-42
  git -C "${clone}" push -q origin agent-42
  printf '%s' "${clone}"
}

# drain_env points the drainer at the scratch repo (never the real
# checkout) and keeps its logs and lock inside the case HOME.
drain_env() {
  local repo=""
  repo="$(drain_repo)"
  export QUEUE_DRAIN_REPO_DIR="${repo}"
  export QUEUE_DRAIN_REPO="mlhamel/factory"
  export QUEUE_DRAIN_LOG_DIR="${CASE_HOME}/logs"
  export QUEUE_DRAIN_LOCK_FILE="${CASE_HOME}/drain.lock"
}

# reap_log stages the staleness evidence the reap phase looks at: a
# session log for issue N in the drain LOG_DIR, dated `date` (an empty
# date stages no log, so the claim comment becomes the fallback
# evidence).
reap_log() {
  if [ -n "${2:-}" ]; then
    mkdir -p "${QUEUE_DRAIN_LOG_DIR}"
    touch -d "$2" "${QUEUE_DRAIN_LOG_DIR}/issue-${1}-20261130T010101.log"
  fi
}

install_queue_drain_units() {
  mkdir -p "${CASE_HOME}/.config/systemd/user"
  sed "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" "${ROOT}/opencode/opencode-queue-drain.service" > "${CASE_HOME}/.config/systemd/user/opencode-queue-drain.service"
  sed "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" "${ROOT}/opencode/opencode-queue-drain.timer" > "${CASE_HOME}/.config/systemd/user/opencode-queue-drain.timer"
}

stub_getfacl() {
  cat > "${CASE_BIN}/getfacl" <<'GETFACL_EOF'
#!/bin/sh
echo "getfacl $*" >> "$STUB_LOG"
case "$*" in
  *github-app.pem)
    printf 'user::rw-\ngroup::---\nother::---\n'
    exit 0
    ;;
esac
# Pretend the container user already has rwx, so ensure_acl skips the
# recursive walk (STUB_GETFACL_ACL=0 to report no entry instead).
if [ "${STUB_GETFACL_ACL:-1}" = "1" ]; then
  echo "user:10001:rwx"
fi
exit 0
GETFACL_EOF
  chmod +x "${CASE_BIN}/getfacl"
}

# --- setup-ollama.sh --------------------------------------------------------

case_ollama_happy() {
  new_case
  stub_curl
  stub_ollama
  write_ollama_config
  bash "${ROOT}/opencode/setup-ollama.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "happy path exits 0"
  check_contains "${CASE_HOME}/out.log" "pulling local model qwen3:4b" "pulls the local model"
  check_contains "${CASE_HOME}/out.log" "registering cloud model glm-5.3-flash:cloud" "registers the cloud model"
  check_contains "${STUB_LOG}" "ollama pull qwen3:4b" "ollama pull called for local"
  check_contains "${STUB_LOG}" "ollama pull glm-5.3-flash:cloud" "ollama pull called for cloud"
  check_contains "${CASE_HOME}/out.log" "Ollama gateway ready" "ready message"
  finish_case
}

case_openhands_state_failures() {
  new_case
  stub_docker
  STUB_DOCKER_PS_A=openhands-canvas STUB_DOCKER_STOP_RC=1 \
    bash "${ROOT}/openhands/openhands.sh" migrate-state > "${CASE_HOME}/stop.log" 2>&1
  check_rc_nonzero "$?" "failed stop aborts state migration"
  check_not_contains "$STUB_LOG" "--entrypoint tar" "backup does not race a failed stop"
  : > "$STUB_LOG"
  STUB_DOCKER_TAR_RC=1 bash "${ROOT}/openhands/openhands.sh" migrate-state > "${CASE_HOME}/tar.log" 2>&1
  check_rc_nonzero "$?" "failed backup aborts state migration"
  check_not_contains "$STUB_LOG" "dst=/migrate-ownership.sh" "failed backup never changes ownership"
  : > "$STUB_LOG"
  STUB_DOCKER_MIGRATE_RC=1 bash "${ROOT}/openhands/openhands.sh" migrate-state > "${CASE_HOME}/migrate.log" 2>&1
  check_rc_nonzero "$?" "failed ownership migration stays failed"
  check_not_contains "${CASE_HOME}/migrate.log" "Migration done" "no false success after migration error"
  finish_case
}
case_ollama_local_fail() {
  new_case
  stub_curl
  stub_ollama
  write_ollama_config
  STUB_OLLAMA_FAIL="qwen3:4b" bash "${ROOT}/opencode/setup-ollama.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "failed local pull aborts the script"
  check_contains "${CASE_HOME}/out.log" "pulling local model qwen3:4b" "local pull was attempted"
  check_contains "${STUB_LOG}" "ollama pull qwen3:4b" "ollama pull called for local"
  check_not_contains "${STUB_LOG}" "glm-5.3-flash:cloud" "cloud model not attempted after local failure"
  finish_case
}

case_ollama_cloud_fail() {
  new_case
  stub_curl
  stub_ollama
  write_ollama_config
  STUB_OLLAMA_FAIL="glm-5.3-flash:cloud" bash "${ROOT}/opencode/setup-ollama.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "failed cloud registration is a warning, not fatal"
  check_contains "${CASE_HOME}/out.log" "WARN could not register glm-5.3-flash:cloud" "warns about the cloud model"
  check_contains "${CASE_HOME}/out.log" "ollama signin" "points at ollama signin"
  check_contains "${CASE_HOME}/out.log" "gateway ready, but some cloud models are not registered" "reports partial readiness"
  check_contains "${STUB_LOG}" "ollama pull qwen3:4b" "local model still pulled"
  finish_case
}

case_ollama_skip() {
  new_case
  stub_curl
  stub_ollama
  write_ollama_config
  SKIP_OLLAMA=1 bash "${ROOT}/opencode/setup-ollama.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_OLLAMA=1 exits 0"
  check_contains "${CASE_HOME}/out.log" "SKIP_OLLAMA=1" "skip message"
  check_not_contains "${STUB_LOG}" "ollama pull" "no pull attempted when skipped"
  finish_case
}

case_ollama_gateway_down() {
  new_case
  stub_curl
  stub_ollama
  write_ollama_config
  STUB_GATEWAY_RC=1 bash "${ROOT}/opencode/setup-ollama.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "dead gateway aborts the script"
  check_contains "${CASE_HOME}/out.log" "not answering on localhost:11434" "gateway error message"
  check_not_contains "${STUB_LOG}" "ollama pull" "no pull attempted without a gateway"
  finish_case
}

# --- setup-ollama.sh on Darwin ----------------------------------------------
# The VM is Linux, so Darwin is simulated with a stub uname. The brew stub
# makes `ollama` appear on PATH only after `brew install ollama`, like the
# real formula does.

case_ollama_darwin_install() {
  new_case
  PATH="$(path_without ollama)"
  export PATH
  stub_curl
  stub_uname
  stub_brew
  write_ollama_config
  STUB_UNAME_S=Darwin bash "${ROOT}/opencode/setup-ollama.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "darwin install exits 0"
  check_contains "${STUB_LOG}" "brew install ollama" "ollama installed via Homebrew"
  check_contains "${STUB_LOG}" "brew services start ollama" "gateway started as a brew service"
  check_contains "${STUB_LOG}" "ollama pull qwen3:4b" "local model pulled after install"
  check_contains "${STUB_LOG}" "ollama pull glm-5.3-flash:cloud" "cloud model registered after install"
  check_contains "${CASE_HOME}/out.log" "Ollama gateway ready" "ready message"
  finish_case
}

case_ollama_darwin_no_brew() {
  new_case
  PATH="$(path_without ollama brew)"
  export PATH
  stub_curl
  stub_uname
  write_ollama_config
  STUB_UNAME_S=Darwin bash "${ROOT}/opencode/setup-ollama.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "darwin without brew exits 0 (manual hint)"
  check_contains "${CASE_HOME}/out.log" "install manually with: brew install ollama" "manual hint"
  check_not_contains "${STUB_LOG}" "ollama pull" "no pull attempted without ollama"
  finish_case
}

# --- setup.sh ---------------------------------------------------------------

setup_env() {
  SKIP_DIRECTOR=1 SKIP_PACKAGES=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
}

case_setup_skip_pinned() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  setup_env
  local rc=$?
  check_rc 0 "${rc}" "skip path exits 0"
  check_contains "${CASE_HOME}/out.log" "already installed" "reports the installed binary"
  check_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap completes"
  check_not_contains "${STUB_LOG}" "opencode.ai" "no installer download when pinned version is present"
  check_symlink_to "${CASE_HOME}/.config/opencode" "${ROOT}/opencode" "config symlink deployed"
  check_symlink_to "${CASE_HOME}/.local/bin/oh-fix" "${ROOT}/opencode/bin/oh-fix" "oh-fix installed to ~/.local/bin"
  finish_case
}

case_setup_drift() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  export STUB_OPENCODE_VERSION="2.2.0"
  stub_opencode
  setup_env
  local rc=$?
  check_rc 0 "${rc}" "drift path exits 0"
  check_contains "${CASE_HOME}/out.log" "NOTE installed 2.2.0 differs from pinned ${OPENCODE_PIN}" "drift note names both versions"
  check_not_contains "${STUB_LOG}" "opencode.ai" "no reinstall without FORCE_OPENCODE"
  finish_case
}

case_setup_force() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  FORCE_OPENCODE=1 SKIP_DIRECTOR=1 SKIP_PACKAGES=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "force path exits 0"
  check_contains "${STUB_LOG}" "fake-opencode-installer args: --version ${OPENCODE_PIN}" "installer receives the pinned version"
  check_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap completes"
  finish_case
}

case_setup_fresh() {
  new_case
  PATH="$(path_without opencode)"
  export PATH
  stub_curl
  stub_dpkg
  stub_sudo
  setup_env
  local rc=$?
  check_rc 0 "${rc}" "fresh install exits 0"
  check_contains "${STUB_LOG}" "fake-opencode-installer args: --version ${OPENCODE_PIN}" "installer receives the pinned version"
  check_contains "${CASE_HOME}/out.log" "not on PATH" "warns the binary is not on PATH yet"
  check_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap completes"
  check_symlink_to "${CASE_HOME}/.config/opencode" "${ROOT}/opencode" "config symlink deployed"
  check_symlink_to "${CASE_HOME}/.local/bin/oh-fix" "${ROOT}/opencode/bin/oh-fix" "oh-fix installed to ~/.local/bin"
  finish_case
}

case_setup_skip_opencode() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  SKIP_OPENCODE=1 SKIP_DIRECTOR=1 SKIP_PACKAGES=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_OPENCODE=1 exits 0"
  check_contains "${CASE_HOME}/out.log" "SKIP_OPENCODE=1" "skip message"
  check_not_contains "${STUB_LOG}" "opencode.ai" "no installer download when skipped"
  finish_case
}

# --- setup.sh SKIP_* guards -------------------------------------------------
# setup.sh must honor SKIP_DIRECTOR/SKIP_OLLAMA itself instead of relying
# on the sub-scripts: it invokes them directly, so a guard that only lives
# in the sub-script never runs when setup.sh skips the call. These cases
# run setup.sh from a scratch repo tree whose sub-scripts are markers that
# log their invocation and fail — proving setup.sh never calls them.

setup_skip_repo() {
  local repo="${CASE_HOME}/repo"
  mkdir -p "${repo}/opencode"
  cp "${ROOT}/versions.env" "${repo}/versions.env"
  cp "${ROOT}/setup.sh" "${repo}/setup.sh"
  cp "${ROOT}/opencode/install.sh" "${repo}/opencode/install.sh"
  cp "${ROOT}/opencode/opencode.json" "${repo}/opencode/opencode.json"
  cat > "${repo}/opencode/setup-director.sh" <<'MARKER_EOF'
#!/bin/sh
echo "marker-director invoked" >> "$STUB_LOG"
exit 1
MARKER_EOF
  cat > "${repo}/opencode/setup-ollama.sh" <<'MARKER_EOF'
#!/bin/sh
echo "marker-ollama invoked" >> "$STUB_LOG"
exit 1
MARKER_EOF
  chmod +x "${repo}/opencode/setup-director.sh" "${repo}/opencode/setup-ollama.sh"
}

case_setup_skip_both() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  setup_skip_repo
  SKIP_DIRECTOR=1 SKIP_PACKAGES=1 SKIP_OLLAMA=1 bash "${CASE_HOME}/repo/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "both SKIP exit 0"
  check_contains "${CASE_HOME}/out.log" "[director] SKIP_DIRECTOR=1" "director skip message from setup.sh itself"
  check_contains "${CASE_HOME}/out.log" "[ollama] SKIP_OLLAMA=1" "ollama skip message from setup.sh itself"
  check_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap completes"
  check_not_contains "${STUB_LOG}" "marker-director invoked" "director sub-script not invoked"
  check_not_contains "${STUB_LOG}" "marker-ollama invoked" "ollama sub-script not invoked"
  finish_case
}

case_setup_no_skip_calls_director() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  setup_skip_repo
  SKIP_PACKAGES=1 bash "${CASE_HOME}/repo/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "director marker failure aborts setup.sh"
  check_contains "${STUB_LOG}" "marker-director invoked" "director sub-script invoked without SKIP_DIRECTOR"
  check_not_contains "${STUB_LOG}" "marker-ollama invoked" "ollama sub-script not reached after director failure"
  finish_case
}

case_setup_skip_director_only() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  setup_skip_repo
  SKIP_DIRECTOR=1 SKIP_PACKAGES=1 bash "${CASE_HOME}/repo/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "ollama marker failure aborts setup.sh"
  check_contains "${CASE_HOME}/out.log" "[director] SKIP_DIRECTOR=1" "director skip message"
  check_not_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap does not complete"
  check_not_contains "${STUB_LOG}" "marker-director invoked" "director sub-script not invoked"
  check_contains "${STUB_LOG}" "marker-ollama invoked" "ollama sub-script invoked without SKIP_OLLAMA"
  finish_case
}

# --- setup.sh packages step on Darwin ---------------------------------------
# Darwin is simulated with a stub uname; the brew stub records every call.

case_setup_packages_darwin() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_uname
  stub_brew
  STUB_UNAME_S=Darwin SKIP_DIRECTOR=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "darwin packages path exits 0"
  check_contains "${STUB_LOG}" "brew bundle --file=${ROOT}/homebrew/Brewfile" "brew bundle called with the repo Brewfile"
  check_contains "${CASE_HOME}/out.log" "[inotify] SKIP Darwin — Linux-only" "inotify skipped on Darwin"
  check_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap completes"
  finish_case
}

case_setup_packages_darwin_no_brew() {
  new_case
  PATH="$(path_without brew)"
  export PATH
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_uname
  STUB_UNAME_S=Darwin SKIP_DIRECTOR=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "darwin without brew exits 0"
  check_contains "${CASE_HOME}/out.log" "WARN Homebrew not found" "warns Homebrew is missing"
  check_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap continues without brew"
  check_not_contains "${STUB_LOG}" "brew bundle" "no bundle attempted without brew"
  finish_case
}

case_setup_packages_darwin_bundle_fail() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_uname
  stub_brew
  STUB_UNAME_S=Darwin STUB_BREW_BUNDLE_RC=1 SKIP_DIRECTOR=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "failed bundle does not abort the bootstrap"
  check_contains "${CASE_HOME}/out.log" "WARN brew bundle failed" "warns the bundle failed"
  check_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap completes despite the failure"
  finish_case
}

case_setup_packages_darwin_skip() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_uname
  stub_brew
  STUB_UNAME_S=Darwin SKIP_PACKAGES=1 SKIP_DIRECTOR=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_PACKAGES=1 exits 0 on Darwin"
  check_contains "${CASE_HOME}/out.log" "SKIP_PACKAGES=1" "skip message"
  check_not_contains "${STUB_LOG}" "brew bundle" "no bundle attempted when skipped"
  finish_case
}

# --- setup-director.sh ------------------------------------------------------

case_director_skip_pinned() {
  new_case
  stub_director
  bash "${ROOT}/opencode/setup-director.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "healthy pinned install exits 0"
  check_contains "${CASE_HOME}/out.log" "already installed and healthy" "healthy message"
  check_not_contains "${STUB_LOG}" "raw.githubusercontent.com" "no installer download when healthy"
  finish_case
}

case_director_drift() {
  new_case
  stub_director
  STUB_DIRECTOR_VERSION_OUTPUT="director version v1.20.0" bash "${ROOT}/opencode/setup-director.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "drift path exits 0"
  check_contains "${CASE_HOME}/out.log" "NOTE installed version differs from pinned ${DIRECTOR_PIN}" "drift note names the pin"
  check_not_contains "${STUB_LOG}" "raw.githubusercontent.com" "no installer download without FORCE_DIRECTOR"
  finish_case
}

case_director_force_reinstall() {
  new_case
  stub_curl
  stub_director
  STUB_DIRECTOR_VERSION_OUTPUT="director version v1.20.0" FORCE_DIRECTOR=1 bash "${ROOT}/opencode/setup-director.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "FORCE_DIRECTOR reinstall exits 0"
  check_contains "${CASE_HOME}/out.log" "FORCE_DIRECTOR=1" "force message"
  check_contains "${STUB_LOG}" "fake-director-installer args: --version ${DIRECTOR_PIN}" "installer receives the pinned version"
  check_contains "${STUB_LOG}" "director install --opencode" "wires opencode after reinstall"
  check_contains "${CASE_HOME}/out.log" "Director is set up" "setup completes"
  finish_case
}

case_director_fresh() {
  new_case
  PATH="$(path_without director)"
  export PATH
  stub_curl
  bash "${ROOT}/opencode/setup-director.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "fresh install exits 0"
  check_contains "${STUB_LOG}" "fake-director-installer args: --version ${DIRECTOR_PIN}" "installer receives the pinned version"
  check_contains "${STUB_LOG}" "director install --opencode" "wires opencode"
  check_contains "${CASE_HOME}/out.log" "Director is set up" "setup message"
  finish_case
}

case_director_skip() {
  new_case
  stub_director
  SKIP_DIRECTOR=1 bash "${ROOT}/opencode/setup-director.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_DIRECTOR=1 exits 0"
  check_contains "${CASE_HOME}/out.log" "SKIP_DIRECTOR=1" "skip message"
  finish_case
}

# --- setup-director.sh on Darwin --------------------------------------------
# setup-director.sh itself is OS-agnostic; the OS-specific part is the
# fork installer, which maps uname to the upstream asset name. The fake
# installer logs the os/arch it sees, so this case proves the Darwin
# values reach it. Upstream ships darwin_arm64 and darwin_amd64
# tarballs (verified against the release download URLs).

case_director_darwin() {
  new_case
  PATH="$(path_without director)"
  export PATH
  stub_curl
  stub_uname
  STUB_UNAME_S=Darwin STUB_UNAME_M=arm64 bash "${ROOT}/opencode/setup-director.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "darwin fresh install exits 0"
  check_contains "${STUB_LOG}" "fake-director-installer os=Darwin arch=arm64" "installer sees Darwin/arm64"
  check_contains "${STUB_LOG}" "fake-director-installer args: --version ${DIRECTOR_PIN}" "installer receives the pinned version"
  check_contains "${CASE_HOME}/out.log" "Director is set up" "setup message"
  finish_case
}

# --- bin/oc-tokens -----------------------------------------------------------
# oc-tokens reports on the opencode SQLite DB (v2 session_v2 schema, legacy
# v1 session/message schema). Cases call it via `bash` (the file is also
# mode 644 in git, like the bootstrap scripts) and build real fixtures with
# python3's sqlite3 module so the reporting SQL runs end to end. Fixtures
# embed NOW_MS tokens that build_db replaces with the current epoch millis,
# so the --days cases never rot. Per-row token counts stay under 1,000 so
# fmt() emits no commas except where a Total line asserts them.

build_db() {
  mkdir -p "$(dirname "$1")"
  python3 -c '
import sqlite3, sys, time
con = sqlite3.connect(sys.argv[1])
con.executescript(sys.stdin.read().replace("NOW_MS", str(int(time.time() * 1000))))
con.commit()
con.close()
' "$@"
}

case_oc_tokens_happy() {
  new_case
  local db="${CASE_HOME}/.local/share/opencode/opencode.db"
  build_db "${db}" <<'SQL_EOF'
CREATE TABLE session_v2(id TEXT, title TEXT, agent TEXT, model TEXT, tokens_input INT, tokens_output INT, tokens_cache_read INT, time_created INT, time_updated INT);
CREATE TABLE session_message(session_id TEXT, type TEXT);
INSERT INTO session_v2 VALUES('a1','Alpha Co','build','claude-x',900,40,50,NOW_MS-86400000,NOW_MS);
INSERT INTO session_v2 VALUES('b2','Beta Co','build','claude-x',400,30,60,NOW_MS-7200000,NOW_MS);
INSERT INTO session_v2 VALUES('c3','Gamma Co','build','claude-x',90,10,40,NOW_MS-3600000,NOW_MS);
INSERT INTO session_message VALUES('a1','user');
INSERT INTO session_message VALUES('a1','assistant');
INSERT INTO session_message VALUES('b2','user');
INSERT INTO session_message VALUES('c3','user');
SQL_EOF
  bash "${ROOT}/opencode/bin/oc-tokens" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "happy path exits 0"
  check_contains "${CASE_HOME}/out.log" "opencode session efficiency report" "report header"
  check_contains "${CASE_HOME}/out.log" "Total: 3 sessions | input 1,390 | output 80 | cache-read 150" "token totals with comma grouping"
  check_line_order "${CASE_HOME}/out.log" "Alpha Co" "Beta Co" "burners ordered by tokens_input desc (1/2)"
  check_line_order "${CASE_HOME}/out.log" "Beta Co" "Gamma Co" "burners ordered by tokens_input desc (2/3)"
  check_contains "${CASE_HOME}/out.log" "every large session recorded cache-read" "zero-cache section empty"
  check_contains "${CASE_HOME}/out.log" "no session crossed the message threshold" "spirals section empty"
  check_not_contains "${CASE_HOME}/err.log" "oc-tokens:" "stderr clean on a well-formed DB"
  finish_case
}

case_oc_tokens_msg_filter() {
  new_case
  local db="${CASE_HOME}/spiral.db"
  build_db "${db}" <<'SQL_EOF'
CREATE TABLE session_v2(id TEXT, title TEXT, agent TEXT, model TEXT, tokens_input INT, tokens_output INT, tokens_cache_read INT, time_created INT, time_updated INT);
CREATE TABLE session_message(session_id TEXT, type TEXT);
INSERT INTO session_v2 VALUES('s1','Spiral Co','build','claude-x',500,50,50,NOW_MS-3600000,NOW_MS);
INSERT INTO session_message VALUES('s1','user');
INSERT INTO session_message VALUES('s1','assistant');
INSERT INTO session_message VALUES('s1','user');
INSERT INTO session_message VALUES('s1','assistant');
INSERT INTO session_message VALUES('s1','user');
INSERT INTO session_message VALUES('s1','idle');
INSERT INTO session_message VALUES('s1','synthetic');
SQL_EOF
  bash "${ROOT}/opencode/bin/oc-tokens" --db "${db}" --spiral 5 > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "threshold 5 run exits 0"
  check_contains "${CASE_HOME}/out.log" "5 msgs" "session at the threshold is listed (only user/assistant count)"
  check_not_contains "${CASE_HOME}/out.log" "no session crossed the message threshold" "spirals section not empty at threshold 5"
  bash "${ROOT}/opencode/bin/oc-tokens" --db "${db}" --spiral 6 > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err.log"
  rc=$?
  check_rc 0 "${rc}" "threshold 6 run exits 0"
  check_not_contains "${CASE_HOME}/out2.log" "5 msgs" "session below the threshold is not listed"
  check_contains "${CASE_HOME}/out2.log" "no session crossed the message threshold" "spirals section empty at threshold 6"
  finish_case
}

case_oc_tokens_days() {
  new_case
  local db="${CASE_HOME}/days.db"
  build_db "${db}" <<'SQL_EOF'
CREATE TABLE session_v2(id TEXT, title TEXT, agent TEXT, model TEXT, tokens_input INT, tokens_output INT, tokens_cache_read INT, time_created INT, time_updated INT);
CREATE TABLE session_message(session_id TEXT, type TEXT);
INSERT INTO session_v2 VALUES('f1','Fresh Co','build','claude-x',300,30,30,NOW_MS-86400000,NOW_MS);
INSERT INTO session_v2 VALUES('s2','Stale Co','build','claude-x',200,20,20,NOW_MS-2592000000,NOW_MS);
INSERT INTO session_message VALUES('f1','user');
INSERT INTO session_message VALUES('s2','user');
SQL_EOF
  bash "${ROOT}/opencode/bin/oc-tokens" --db "${db}" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "no-filter run exits 0"
  check_contains "${CASE_HOME}/out.log" "Total: 2 sessions" "no filter counts both sessions"
  check_contains "${CASE_HOME}/out.log" "Fresh Co" "one-day-old session listed"
  check_contains "${CASE_HOME}/out.log" "Stale Co" "30-day-old session listed"
  bash "${ROOT}/opencode/bin/oc-tokens" --db "${db}" --days 7 > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err.log"
  rc=$?
  check_rc 0 "${rc}" "--days run exits 0"
  check_contains "${CASE_HOME}/out2.log" "Total: 1 sessions" "--days 7 keeps the one-day-old session"
  check_not_contains "${CASE_HOME}/out2.log" "Stale Co" "--days 7 drops the 30-day-old session everywhere"
  finish_case
}

case_oc_tokens_reconcile_max() {
  new_case
  local db="${CASE_HOME}/reconcile.db"
  build_db "${db}" <<'SQL_EOF'
CREATE TABLE session_v2(id TEXT, title TEXT, agent TEXT, model TEXT, tokens_input INT, tokens_output INT, tokens_cache_read INT, time_created INT, time_updated INT);
CREATE TABLE session_message(session_id TEXT, type TEXT);
CREATE TABLE session(id TEXT, title TEXT, agent TEXT, model TEXT, tokens_input INT, tokens_output INT, tokens_cache_read INT, time_created INT, time_updated INT);
CREATE TABLE message(session_id TEXT, type TEXT);
INSERT INTO session_v2 VALUES('dual','v2-row','v2-agent','claude-x',222,50,60,NOW_MS-3600000,NOW_MS);
INSERT INTO session_message VALUES('dual','user');
INSERT INTO session VALUES('dual','v1-row','v1-agent','claude-x',999,300,500,NOW_MS-3600000,NOW_MS);
INSERT INTO message VALUES('dual','user');
INSERT INTO message VALUES('dual','assistant');
INSERT INTO message VALUES('dual','x1');
INSERT INTO message VALUES('dual','x2');
SQL_EOF
  bash "${ROOT}/opencode/bin/oc-tokens" --db "${db}" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "reconciled v1+v2 DB exits 0"
  check_contains "${CASE_HOME}/out.log" "Total: 1 sessions | input 999 | output 300 | cache-read 500" "MAX(v1,v2) wins the token columns"
  check_contains "${CASE_HOME}/out.log" "v2-row" "v2 title wins the reconcile"
  check_contains "${CASE_HOME}/out.log" "v2-agent" "v2 agent wins the reconcile"
  check_not_contains "${CASE_HOME}/out.log" "v1-row" "v1 title loses the reconcile"
  check_not_contains "${CASE_HOME}/out.log" "v1-agent" "v1 agent loses the reconcile"
  check_not_contains "${CASE_HOME}/out.log" "222" "v1 max beats the v2 token counts"
  finish_case
}

case_oc_tokens_v1_only_rows() {
  new_case
  local db="${CASE_HOME}/v1only.db"
  build_db "${db}" <<'SQL_EOF'
CREATE TABLE session_v2(id TEXT, title TEXT, agent TEXT, model TEXT, tokens_input INT, tokens_output INT, tokens_cache_read INT, time_created INT, time_updated INT);
CREATE TABLE session_message(session_id TEXT, type TEXT);
CREATE TABLE session(id TEXT, title TEXT, agent TEXT, model TEXT, tokens_input INT, tokens_output INT, tokens_cache_read INT, time_created INT, time_updated INT);
CREATE TABLE message(session_id TEXT, type TEXT);
INSERT INTO session_v2 VALUES('v2only','V2 Only','build','claude-x',300,30,30,NOW_MS-3600000,NOW_MS);
INSERT INTO session VALUES('v1only','V1 Only','build','claude-x',700,70,70,NOW_MS-7200000,NOW_MS);
INSERT INTO message VALUES('v1only','user');
INSERT INTO message VALUES('v1only','assistant');
INSERT INTO message VALUES('v1only','tool');
SQL_EOF
  bash "${ROOT}/opencode/bin/oc-tokens" --db "${db}" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "v1-only rows are reconciled in"
  check_contains "${CASE_HOME}/out.log" "Total: 2 sessions" "both the v2-only and v1-only sessions count"
  check_contains "${CASE_HOME}/out.log" "V1 Only" "v1-only session title listed"
  check_contains "${CASE_HOME}/out.log" "V2 Only" "v2-only session title listed"
  check_not_contains "${CASE_HOME}/err.log" "v1 tables incomplete" "complete v1 tables produce no warning"
  finish_case
}

case_oc_tokens_v1_half() {
  new_case
  local db="${CASE_HOME}/v1half.db"
  build_db "${db}" <<'SQL_EOF'
CREATE TABLE session_v2(id TEXT, title TEXT, agent TEXT, model TEXT, tokens_input INT, tokens_output INT, tokens_cache_read INT, time_created INT, time_updated INT);
CREATE TABLE session_message(session_id TEXT, type TEXT);
CREATE TABLE session(id TEXT, title TEXT, agent TEXT, model TEXT, tokens_input INT, tokens_output INT, tokens_cache_read INT, time_created INT, time_updated INT);
INSERT INTO session_v2 VALUES('h1','Half Co','build','claude-x',150,15,15,NOW_MS-3600000,NOW_MS);
INSERT INTO session_message VALUES('h1','user');
SQL_EOF
  bash "${ROOT}/opencode/bin/oc-tokens" --db "${db}" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "half-migrated v1 side is tolerated, not fatal"
  check_contains "${CASE_HOME}/err.log" "v1 tables incomplete; ignoring the v1 side" "warns about the incomplete v1 side"
  check_contains "${CASE_HOME}/out.log" "Total: 1 sessions" "the v2 side still reports"
  finish_case
}

case_oc_tokens_prev2() {
  new_case
  local db="${CASE_HOME}/prev2.db"
  build_db "${db}" <<'SQL_EOF'
CREATE TABLE session(id TEXT, title TEXT, agent TEXT, model TEXT, tokens_input INT, tokens_output INT, tokens_cache_read INT, time_created INT, time_updated INT);
CREATE TABLE message(session_id TEXT, type TEXT);
INSERT INTO session VALUES('p1','Pre V2 Co','build','claude-x',100,10,10,NOW_MS-3600000,NOW_MS);
INSERT INTO message VALUES('p1','user');
SQL_EOF
  bash "${ROOT}/opencode/bin/oc-tokens" --db "${db}" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc_nonzero "${rc}" "a DB without session_v2 is a hard error"
  check_contains "${CASE_HOME}/err.log" "DB predates the v2 schema" "predates message"
  check_not_contains "${CASE_HOME}/out.log" "Total:" "no report is produced"
  finish_case
}

case_oc_tokens_missing_db() {
  new_case
  bash "${ROOT}/opencode/bin/oc-tokens" --db "${CASE_HOME}/absent.db" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "a missing DB is not an error (fresh machine)"
  check_contains "${CASE_HOME}/err.log" "no opencode DB at" "missing-DB note on stderr"
  check_contains "${CASE_HOME}/err.log" "absent.db" "note names the offending path"
  check_not_contains "${CASE_HOME}/out.log" "Total:" "no report is produced"
  finish_case
}

case_oc_tokens_malformed() {
  new_case
  local db="${CASE_HOME}/garbage.db"
  printf 'this is definitely not a sqlite database\n' > "${db}"
  bash "${ROOT}/opencode/bin/oc-tokens" --db "${db}" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc_nonzero "${rc}" "a malformed DB is a hard error"
  check_contains "${CASE_HOME}/err.log" "falling back to the pre-checkpoint view" "WAL-mode warning"
  check_contains "${CASE_HOME}/err.log" "file is not a database" "the sqlite error surfaces in the traceback"
  finish_case
}

case_oc_tokens_bad_args() {
  new_case
  bash "${ROOT}/opencode/bin/oc-tokens" --bogus > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc_nonzero "${rc}" "unknown flag is rejected"
  check_contains "${CASE_HOME}/err.log" "unknown flag: --bogus" "unknown flag message"
  bash "${ROOT}/opencode/bin/oc-tokens" --days abc > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err.log"
  rc=$?
  check_rc_nonzero "${rc}" "non-numeric --days is rejected"
  check_contains "${CASE_HOME}/err.log" "positive integers" "non-numeric value message"
  bash "${ROOT}/opencode/bin/oc-tokens" --days > "${CASE_HOME}/out3.log" 2> "${CASE_HOME}/err.log"
  rc=$?
  check_rc_nonzero "${rc}" "--days without a value is rejected"
  check_contains "${CASE_HOME}/err.log" "needs a value" "missing value message"
  check_not_contains "${CASE_HOME}/out.log" "Total:" "bad args never open the DB"
  finish_case
}

case_oc_tokens_env_db() {
  new_case
  local db="${CASE_HOME}/env.db"
  build_db "${db}" <<'SQL_EOF'
CREATE TABLE session_v2(id TEXT, title TEXT, agent TEXT, model TEXT, tokens_input INT, tokens_output INT, tokens_cache_read INT, time_created INT, time_updated INT);
CREATE TABLE session_message(session_id TEXT, type TEXT);
INSERT INTO session_v2 VALUES('e1','Env db One','build','claude-x',120,12,12,NOW_MS-3600000,NOW_MS);
INSERT INTO session_message VALUES('e1','user');
SQL_EOF
  OPENCODE_DB="${db}" bash "${ROOT}/opencode/bin/oc-tokens" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "OPENCODE_DB env var is honored"
  check_contains "${CASE_HOME}/out.log" "Env db One" "the env-var DB is reported"
  check_contains "${CASE_HOME}/out.log" "Total: 1 sessions" "no missing-DB fallback happened"
  check_not_contains "${CASE_HOME}/err.log" "no opencode DB" "the env-var DB exists"
  finish_case
}

case_oc_tokens_days_zero_pin() {
  new_case
  local db="${CASE_HOME}/days0.db"
  build_db "${db}" <<'SQL_EOF'
CREATE TABLE session_v2(id TEXT, title TEXT, agent TEXT, model TEXT, tokens_input INT, tokens_output INT, tokens_cache_read INT, time_created INT, time_updated INT);
CREATE TABLE session_message(session_id TEXT, type TEXT);
INSERT INTO session_v2 VALUES('f1','Future Co','build','claude-x',333,33,33,NOW_MS+60000,NOW_MS+70000);
INSERT INTO session_v2 VALUES('o1','Old Co','build','claude-x',222,22,22,NOW_MS-86400000,NOW_MS);
INSERT INTO session_message VALUES('f1','user');
INSERT INTO session_message VALUES('o1','user');
SQL_EOF
  bash "${ROOT}/opencode/bin/oc-tokens" --db "${db}" --days 0 > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "--days 0 is accepted"
  check_contains "${CASE_HOME}/out.log" "Total: 1 sessions" "the days-0 cutoff excludes exactly one session"
  check_contains "${CASE_HOME}/out.log" "Future Co" "future-dated session survives the days-0 cutoff"
  # Pin: --days 0 must enforce a real cutoff (not be treated as "no filter"),
  # else the total would be 2 sessions and Old Co would appear.
  check_not_contains "${CASE_HOME}/out.log" "Old Co" "'0' is filtered, not treated as no-filter"
  finish_case
}

# --- bin/oh-fix ------------------------------------------------------------
# oh-fix retakes ownership of files the OpenHands agent (uid 10001) created
# or rewrote in a mounted workspace. Cases call it via `bash` (the file is
# mode 644 in git, like oc-tokens) with OH_CANVAS_UID set to the current
# uid, so the fixture files count as the agent's without needing root or a
# second uid; sudo is stubbed to pass through to the real command.

stub_sudo_passthrough() {
  cat > "${CASE_BIN}/sudo" <<'SUDO_EOF'
#!/bin/sh
echo "sudo $*" >> "$STUB_LOG"
exec "$@"
SUDO_EOF
  chmod +x "${CASE_BIN}/sudo"
}

oh_fix_fixture() {
  local root="$1"
  mkdir -p "${root}/sub"
  printf '# README\n' > "${root}/README.md"; chmod 755 "${root}/README.md"
  printf '#!/usr/bin/env bash\necho hi\n' > "${root}/run.sh"; chmod 644 "${root}/run.sh"
  printf 'node_modules\n' > "${root}/.gitignore"; chmod 654 "${root}/.gitignore"
  cp /bin/true "${root}/data.bin"; chmod 755 "${root}/data.bin"
  printf 'inner\n' > "${root}/sub/inner.md"; chmod 700 "${root}/sub"
  chmod 644 "${root}/sub/inner.md"
}

case_oh_fix_happy() {
  require_file || return 125
  new_case
  stub_sudo_passthrough
  local root="${CASE_HOME}/org/repo"
  oh_fix_fixture "${root}"
  OH_FIX_ROOT="${CASE_HOME}/org" OH_CANVAS_UID="$(id -u)" bash "${ROOT}/opencode/bin/oh-fix" "${root}" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "happy path exits 0"
  check_mode 644 "${root}/README.md" "stray +x removed from text file"
  check_mode 755 "${root}/run.sh" "shebang script gains +x"
  check_mode 644 "${root}/.gitignore" "group-only +x removed"
  check_mode 755 "${root}/data.bin" "binary keeps its mode"
  check_mode 644 "${root}/sub/inner.md" "file inside a 700 dir is fixed"
  check_contains "${CASE_HOME}/out.log" "returned to" "summary reports the retaken entries"
  finish_case
}

case_oh_fix_dry_run() {
  require_file || return 125
  new_case
  stub_sudo_passthrough
  local root="${CASE_HOME}/org/repo"
  oh_fix_fixture "${root}"
  OH_FIX_ROOT="${CASE_HOME}/org" OH_CANVAS_UID="$(id -u)" bash "${ROOT}/opencode/bin/oh-fix" -n "${root}" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "dry-run exits 0"
  check_mode 755 "${root}/README.md" "dry-run leaves the stray +x alone"
  check_mode 644 "${root}/run.sh" "dry-run leaves the script without +x"
  check_mode 654 "${root}/.gitignore" "dry-run leaves the group-only +x alone"
  check_contains "${CASE_HOME}/out.log" "dry-run" "dry-run says so"
  check_contains "${CASE_HOME}/out.log" "would +x" "dry-run previews the mode fixes"
  finish_case
}

case_oh_fix_refuse() {
  new_case
  stub_sudo_passthrough
  mkdir -p "${CASE_HOME}/org" "${CASE_HOME}/outside"
  OH_FIX_ROOT="${CASE_HOME}/org" OH_CANVAS_UID="$(id -u)" bash "${ROOT}/opencode/bin/oh-fix" "${CASE_HOME}/outside" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc_nonzero "${rc}" "target outside the allowed root fails"
  check_contains "${CASE_HOME}/err.log" "outside" "refusal names the allowed root"
  finish_case
}

case_oh_fix_no_args() {
  require_file || return 125
  new_case
  stub_sudo_passthrough
  local root="${CASE_HOME}/org/repo"
  oh_fix_fixture "${root}"
  git init -q "${root}" 2>/dev/null
  ( cd "${root}" && OH_FIX_ROOT="${CASE_HOME}/org" OH_CANVAS_UID="$(id -u)" bash "${ROOT}/opencode/bin/oh-fix" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log" )
  local rc=$?
  check_rc 0 "${rc}" "no-args run exits 0"
  check_mode 644 "${root}/README.md" "no-args run fixes the current repo"
  check_contains "${CASE_HOME}/out.log" "${root}" "no-args run reports the repo root"
  finish_case
}

# --- openhands/openhands.sh -------------------------------------------------
# One-command Canvas setup. Cases run it via `bash` with a stub `docker`
# (plus stub setfacl/getfacl/curl), so no container ever starts: the stub
# logs every docker invocation and pretends the UI answers.

case_openhands_help() {
  new_case
  bash "${ROOT}/openhands/openhands.sh" help > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "help exits 0"
  check_contains "${CASE_HOME}/out.log" "openhands.sh" "help names the script"
  check_contains "${CASE_HOME}/out.log" "Canvas" "help mentions Canvas"
  check_contains "${CASE_HOME}/out.log" "ollama/glm-5.3-flash:cloud" "help shows the ACP model"
  finish_case
}

case_openhands_up() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel"
  bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "up exits 0"
  check_contains "${CASE_HOME}/out.log" "http://localhost:8000/canvas" "summary prints the Canvas URL"
  check_contains "${CASE_HOME}/out.log" "${OPENCODE_PIN}" "summary reports the opencode version"
  check_not_contains "${STUB_LOG}" "opencode.ai/v2/install" "pinned binary is kept without a reinstall"
  local cfg="${CASE_HOME}/.local/share/openhands/opencode-container.jsonc"
  check_contains "${cfg}" "host.docker.internal:11434" "config points Ollama at the host gateway"
  check_contains "${cfg}" "glm-5.3-flash:cloud" "config pins the GLM model"
  check_contains "${cfg}" "http://host.docker.internal:11434/v1" "config uses the OpenAI-compatible base URL"
  check_contains "${cfg}" "\"context\": 65536" "config pins a 64k context limit"
  check_contains "${cfg}" "\"output\": 65536" "config pins a 64k output limit"
  if ! python3 -m json.tool "${cfg}" > "${CASE_HOME}/cfg.json" 2> "${CASE_HOME}/cfg.err"; then
    echo "  FAIL: config is not valid JSON" >&2
    CASE_FAILED=1
  fi
  check_contains "${STUB_LOG}" "ghcr.io/openhands/agent-canvas:${CANVAS_PIN}" "docker run uses the pinned image"
  check_contains "${STUB_LOG}" "mkdir -p /home/openhands/.config/opencode" "config dir is created in the container"
  check_contains "${STUB_LOG}" "/home/openhands/.config/opencode/opencode.jsonc" "config is copied to the container path"
  check_contains "${STUB_LOG}" "chown $(id -u):$(id -g)" "config is chowned to the host identity"
  check_contains "${STUB_LOG}" "--user $(id -u):$(id -g)" "container uses the host identity"
  check_not_contains "${STUB_LOG}" "setfacl -R" "no recursive workspace ACL grants"
  check_contains "${STUB_LOG}" "/home/openhands/.config/opencode/AGENTS.md" "global rules are copied to the container"
  check_contains "${STUB_LOG}" "/home/openhands/.config/opencode/skills" "skills are copied to the container"
  check_not_contains "${STUB_LOG}" "opencode.jsonc:ro" "no read-only file mount for the config"
  check_line_order "${STUB_LOG}" "inspect -f {{.State.Running}}" "docker cp" "container health is checked before installing config"
  check_contains "${STUB_LOG}" "mkdir -p /home/openhands/.openhands/agent-profiles" "profile dir is created in the container"
  check_contains "${STUB_LOG}" "rm -f /home/openhands/.openhands/agent-profiles/opencode-acp.json" "legacy opencode-acp preset is removed"
  check_contains "${CASE_HOME}/out.log" "opencode-build/ask/plan/review" "summary lists the four profile names"
  local stage="${CASE_HOME}/.local/share/openhands/agent-profiles"
  local mode
  for mode in build ask plan review; do
    check_contains "${STUB_LOG}" "agent-profiles/opencode-${mode}.json" "${mode} profile is staged and copied"
    check_contains "${stage}/opencode-${mode}.json" "\"acp_session_mode\": \"${mode}\"" "${mode} profile pins its session mode"
    check_contains "${stage}/opencode-${mode}.json" "\"name\": \"opencode-${mode}\"" "${mode} profile is named opencode-<mode>"
    check_contains "${stage}/opencode-${mode}.json" "\"revision\": 1" "${mode} profile starts at revision 1"
    check_contains "${stage}/opencode-${mode}.json" "ollama/glm-5.3-flash:cloud" "${mode} profile pins the GLM model"
    if ! python3 -m json.tool "${stage}/opencode-${mode}.json" > /dev/null 2> "${CASE_HOME}/${mode}.err"; then
      echo "  FAIL: ${mode} profile is not valid JSON" >&2
      CASE_FAILED=1
    fi
  done
  finish_case
}

case_openhands_up_stale_opencode() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel"
  STUB_DOCKER_STALE=1 STUB_DOCKER_PRE_VERSION="1.99.9" bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "up with a stale 1.x binary reinstalls and passes"
  check_contains "${CASE_HOME}/out.log" "!= pinned version ${OPENCODE_PIN}" "stale version triggers a reinstall"
  check_contains "${STUB_LOG}" "https://opencode.ai/v2/install" "reinstall uses the official v2 installer"
  check_contains "${STUB_LOG}" "--version '${OPENCODE_PIN}'" "installer receives the pinned version"
  check_contains "${CASE_HOME}/out.log" "opencode installed" "post-install summary reports the fresh binary"
  check_not_contains "${CASE_HOME}/out.log" "still present" "leftover 1.x after install would be fatal"
  finish_case
}

case_openhands_up_standalone() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  # Standalone copy: the script lives alone in a bin dir, with no repo
  # tree adjacent. The AGENTS.md + skills sync must be skipped with a
  # warning, not break the setup.
  local solo="${CASE_HOME}/bin/openhands.sh"
  mkdir -p "${CASE_HOME}/bin"
  # The script requires the projects dir to exist (dies otherwise); the up
  # case pre-creates it too.
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel"
  cp "${ROOT}/openhands/openhands.sh" "${solo}"
  cp "${ROOT}/versions.env" "$(dirname "${solo}")/versions.env"
  cp "${ROOT}/openhands/Dockerfile" "${ROOT}/openhands/migrate-ownership.sh" "$(dirname "${solo}")/"
  bash "${solo}" up > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "standalone copy exits 0 without the repo tree"
  check_contains "${CASE_HOME}/out.log" "standalone copy of the script" "standalone copy warns that rules are skipped"
  check_not_contains "${STUB_LOG}" "/home/openhands/.config/opencode/AGENTS.md" "standalone copy does not sync AGENTS.md"
  check_not_contains "${STUB_LOG}" "/home/openhands/.config/opencode/skills" "standalone copy does not sync skills"
  finish_case
}

# Second `up`: when all four profiles are already in the container volume
# (STUB_DOCKER_PROFILES_RC=0), nothing is rewritten — the "kept" branch
# runs, no profile is staged or copied, so UI edits survive. The legacy
# opencode-acp preset removal still runs unconditionally.
case_openhands_up_profiles_keep() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel"
  STUB_DOCKER_PROFILES_RC=0 bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  local mode
  check_rc 0 "${rc}" "up with profiles present exits 0"
  for mode in build ask plan review; do
    check_contains "${CASE_HOME}/out.log" "opencode-${mode} already present — kept" "${mode} profile is kept, not rewritten"
  done
  check_not_contains "${CASE_HOME}/out.log" "written into the container" "no profile was rewritten"
  check_not_contains "${STUB_LOG}" ".local/share/openhands/agent-profiles/opencode-build.json" "no profile was staged for docker cp"
  check_not_contains "${STUB_LOG}" ".local/share/openhands/agent-profiles/opencode-plan.json" "no plan profile was staged"
  check_contains "${STUB_LOG}" "rm -f /home/openhands/.openhands/agent-profiles/opencode-acp.json" "legacy opencode-acp preset is still removed"
  finish_case
}

case_openhands_status() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  STUB_DOCKER_PS="openhands-canvas" STUB_DOCKER_PS_A="openhands-canvas" bash "${ROOT}/openhands/openhands.sh" status > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0"
  check_contains "${CASE_HOME}/out.log" "Container: " "status reports the container state"
  check_contains "${CASE_HOME}/out.log" "running" "status reports the container running"
  check_contains "${CASE_HOME}/out.log" "reachable" "status reports the UI reachable"
  check_contains "${CASE_HOME}/out.log" "${OPENCODE_PIN}" "status reports the opencode version"
  check_contains "${CASE_HOME}/out.log" "Agent profiles: opencode absent" "status reports the profiles missing"
  STUB_DOCKER_PROFILES_RC=0 STUB_DOCKER_PS="openhands-canvas" STUB_DOCKER_PS_A="openhands-canvas" bash "${ROOT}/openhands/openhands.sh" status > "${CASE_HOME}/out2.log" 2>&1
  local rc2=$?
  check_rc 0 "${rc2}" "status with profiles exits 0"
  check_contains "${CASE_HOME}/out2.log" "Agent profiles: opencode (4 modes) present" "status reports the profiles present"
  finish_case
}

case_openhands_gh_app_up() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel" "${CASE_HOME}/.config/openhands"
  printf 'FAKE-PEM-KEY-NOT-REAL\n' > "${CASE_HOME}/.config/openhands/github-app.pem"
  chmod 600 "${CASE_HOME}/.config/openhands/github-app.pem"
  printf 'GITHUB_APP_ID=123456\n' > "${CASE_HOME}/.config/openhands/github-app.conf"
  bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "up with a GitHub App key exits 0"
  check_contains "${STUB_LOG}" "GITHUB_APP_ID=123456" "docker run exports the App ID"
  check_contains "${STUB_LOG}" "${CASE_HOME}/.config/openhands/github-app.pem:/run/openhands-github-app.pem:ro" "the key is bind-mounted read-only outside .config"
  check_not_contains "${STUB_LOG}" ":/home/openhands/.config/github-app.pem" "the key does not create a root-owned .config directory"
  check_contains "${STUB_LOG}" "credential.helper" "git credential helper is configured in the container"
  check_contains "${STUB_LOG}" "gh-app-token credential" "credential helper targets the gh-app-token helper"
  check_contains "${CASE_HOME}/out.log" "GitHub App: wired" "up reports the GitHub App wired"
  check_mode 755 "${CASE_HOME}/.local/share/openhands/opencode/bin/gh-app-token" "the helper is staged executable"
  check_not_contains "${STUB_LOG}" "setfacl -m" "host identity needs no additional key read ACL"
  finish_case
}

case_openhands_gh_app_no_key() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel"
  bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "up without a GitHub App key exits 0"
  check_contains "${CASE_HOME}/out.log" "GitHub App: not wired" "up reports the GitHub App skipped"
  check_contains "${CASE_HOME}/out.log" "key missing" "the notice names the missing key"
  check_not_contains "${STUB_LOG}" "GITHUB_APP_ID=" "no App ID is exported"
  check_not_contains "${STUB_LOG}" "credential.helper" "no credential helper is configured"
  check_not_contains "${STUB_LOG}" "github-app.pem:ro" "no key is bind-mounted"
  finish_case
}

case_openhands_gh_app_bad_mode() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel" "${CASE_HOME}/.config/openhands"
  printf 'FAKE-PEM-KEY-NOT-REAL\n' > "${CASE_HOME}/.config/openhands/github-app.pem"
  printf 'GITHUB_APP_ID=123456\n' > "${CASE_HOME}/.config/openhands/github-app.conf"
  bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "up with a key wider than 600 exits non-zero"
  check_contains "${CASE_HOME}/out.log" "chmod 600" "the error names the chmod fix"
  check_not_contains "${STUB_LOG}" "GITHUB_APP_ID=" "the container never starts with a loose key"
  check_not_contains "${STUB_LOG}" "credential.helper" "no credential helper is configured"
  finish_case
}

case_openhands_gh_app_missing_id() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel" "${CASE_HOME}/.config/openhands"
  printf 'FAKE-PEM-KEY-NOT-REAL\n' > "${CASE_HOME}/.config/openhands/github-app.pem"
  chmod 600 "${CASE_HOME}/.config/openhands/github-app.pem"
  printf 'GITHUB_APP_ID=pasunid\n' > "${CASE_HOME}/.config/openhands/github-app.conf"
  bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "up with a non-integer App ID exits non-zero"
  check_contains "${CASE_HOME}/out.log" "GITHUB_APP_ID" "the error names the App ID conf"
  check_not_contains "${STUB_LOG}" "credential.helper" "no credential helper is configured"
  finish_case
}

case_openhands_gh_app_real_acl() {
  command -v setfacl >/dev/null && command -v getfacl >/dev/null || return 125
  new_case
  local key="${CASE_HOME}/.config/openhands/github-app.pem"
  mkdir -p "$(dirname "$key")"
  printf 'FAKE-PEM-KEY-NOT-REAL\n' > "$key"
  chmod 600 "$key"
  setfacl -m u:10001:r-- "$key"
  printf 'GITHUB_APP_ID=123456\n' > "${key%.pem}.conf"
  bash -c 'source "$1"; ensure_github_app; ensure_github_app' _ \
    "${ROOT}/openhands/openhands.sh" > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "GitHub App setup succeeds twice with real ACL changes"
  check_mode 600 "$key" "legacy read ACL is removed and the key is private"
  getfacl -cpn "$key" > "${CASE_HOME}/acl"
  check_contains "${CASE_HOME}/acl" "group::---" "owning group has no key access"
  check_not_contains "${CASE_HOME}/acl" "user:10001:" "legacy container user no longer has key access"
  setfacl -m u:10001:r-- "$key"
  chmod 600 "$key"
  bash -c 'source "$1"; ensure_github_app' _ \
    "${ROOT}/openhands/openhands.sh" > "${CASE_HOME}/masked.log" 2>&1
  check_rc 0 "$?" "a chmod-masked container ACL is repaired"
  finish_case
}

case_openhands_gh_app_reject_acl() {
  command -v setfacl >/dev/null && command -v getfacl >/dev/null || return 125
  new_case
  local key="${CASE_HOME}/.config/openhands/github-app.pem" acl
  mkdir -p "$(dirname "$key")"
  printf 'FAKE-PEM-KEY-NOT-REAL\n' > "$key"
  for acl in 'g::r--' 'u:10002:r--' 'u:10001:rw-' 'u:10001:r-x' 'o::r--'; do
    setfacl -b "$key"
    chmod 600 "$key"
    setfacl -m "$acl" "$key"
    bash -c 'source "$1"; validate_github_app_key' _ \
      "${ROOT}/openhands/openhands.sh" > "${CASE_HOME}/out.log" 2>&1
    check_rc_nonzero "$?" "unsafe ACL $acl is rejected"
    check_contains "${CASE_HOME}/out.log" "must be private" "unsafe ACL has actionable diagnostics"
  done
  setfacl -b "$key"
  chmod 600 "$key"
  setfacl -m u:10002:r-- "$key"
  chmod 600 "$key"
  bash -c 'source "$1"; validate_github_app_key' _ \
    "${ROOT}/openhands/openhands.sh" > "${CASE_HOME}/out.log" 2>&1
  check_rc_nonzero "$?" "masked unrelated ACL is rejected before setfacl can reactivate it"
  finish_case
}

# gh-app-token credential get: accept both credential-protocol dialects.
# Runs the real helper with a throwaway RSA key and an API stub on PATH —
# no network, no real key, the minted "token" is a stub value.
case_gh_app_token_credential_dialects() {
  new_case
  local out rc lines
  cat > "${CASE_BIN}/curl" <<'CURL_EOF'
#!/bin/sh
echo "curl $*" >> "$STUB_LOG"
case "$*" in
  *access_tokens*)
    printf '%s\n' '{"token":"ghs_stubtoken","expires_at":"2026-11-29T23:59:59Z"}'
    ;;
  *installations?per_page*)
    printf '%s\n' '[{"account":{"login":"mlhamel"},"id":186818739}]'
    ;;
  *repos/*)
    printf '%s\n' '{"full_name":"mlhamel/factory"}'
    ;;
esac
CURL_EOF
  chmod 755 "${CASE_BIN}/curl"
  openssl genrsa -out "${CASE_HOME}/key.pem" 2048 2>/dev/null
  export GITHUB_APP_ID=123456
  export GITHUB_APP_KEY_FILE="${CASE_HOME}/key.pem"
  export GITHUB_API="https://api.github.com"
  out="${CASE_HOME}/cred.out"

  printf 'url=https://github.com/mlhamel/factory.git\n' \
    | bash "${ROOT}/openhands/bin/gh-app-token" credential get > "${out}" 2>&1
  check_contains "${out}" "username=x-access-token" "url= dialect answers with username=x-access-token"
  check_contains "${out}" "password=ghs_stubtoken" "url= dialect mints a token"
  check_contains "${STUB_LOG}" "repos/mlhamel/factory" "url= dialect verifies repo access"

  : > "${STUB_LOG}"
  printf 'protocol=https\nhost=github.com\nwwwauth[]=Basic realm="GitHub"\n' \
    | bash "${ROOT}/openhands/bin/gh-app-token" credential get > "${out}" 2>&1
  check_contains "${out}" "username=x-access-token" "parsed-field dialect answers with username=x-access-token"
  check_contains "${out}" "password=ghs_stubtoken" "no path= (initial 401 query) still mints a token"
  check_not_contains "${STUB_LOG}" "repos/" "no repo derivable -> no repo verification"
  lines="$(grep -c '^curl' "${STUB_LOG}" || true)"
  if [ "${lines}" != "2" ]; then
    echo "  FAIL: exactly 2 API calls for an installation-wide mint (got ${lines})" >&2
    CASE_FAILED=1
  fi

  : > "${STUB_LOG}"
  printf 'protocol=https\nhost=github.com\npath=mlhamel/factory.git\n' \
    | bash "${ROOT}/openhands/bin/gh-app-token" credential get > "${out}" 2>&1
  check_contains "${out}" "password=ghs_stubtoken" "path= dialect mints a token"
  check_contains "${STUB_LOG}" "repos/mlhamel/factory" "path= dialect verifies repo access"

  printf 'protocol=https\nhost=gitlab.com\n' \
    | bash "${ROOT}/openhands/bin/gh-app-token" credential get > "${out}" 2>&1
  rc=$?
  check_rc_nonzero "${rc}" "foreign host is rejected"
  check_contains "${out}" "unsupported host" "foreign host error names the host"
  finish_case
}

case_openhands_early_crash() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel"
  STUB_DOCKER_RUNNING=false bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  check_rc_nonzero "$?" "early container crash aborts startup"
  check_contains "${CASE_HOME}/out.log" "Browser config directory is not writable" "crash logs are surfaced"
  check_contains "${STUB_LOG}" "docker logs --tail 30" "diagnostics include bounded container logs"
  check_not_contains "${STUB_LOG}" "docker exec" "no installation is attempted in a dead container"
  check_not_contains "${STUB_LOG}" "docker cp" "no config is copied into a dead container"
  finish_case
}

case_openhands_status_stopped() {
  new_case
  stub_docker
  STUB_DOCKER_PS_A=openhands-canvas bash "${ROOT}/openhands/openhands.sh" status > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "status of stopped container succeeds"
  check_contains "${CASE_HOME}/out.log" "Internal checks unavailable" "stopped checks are reported as unavailable"
  check_not_contains "${STUB_LOG}" "docker exec" "stopped status never executes internal checks"
  check_not_contains "${CASE_HOME}/out.log" "missing in the container" "stopped status does not falsely report missing files"
  finish_case
}

case_openhands_gh_app_existing_mount() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel" "${CASE_HOME}/.config/openhands"
  local key="${CASE_HOME}/.config/openhands/github-app.pem"
  printf 'FAKE-PEM-KEY-NOT-REAL\n' > "$key"
  chmod 600 "$key"
  printf 'GITHUB_APP_ID=123456\n' > "${key%.pem}.conf"
  STUB_DOCKER_PS_A=openhands-canvas bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  check_rc_nonzero "$?" "existing container with old or missing key mount is rejected"
  check_contains "${CASE_HOME}/out.log" "restart" "mount migration explains how to recreate safely"
  check_not_contains "${STUB_LOG}" "docker start" "incompatible container is not started"
  STUB_DOCKER_PS=openhands-canvas STUB_DOCKER_PS_A=openhands-canvas \
    STUB_DOCKER_KEY_SOURCE="$key" bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/again.log" 2>&1
  check_rc 0 "$?" "existing container with compatible read-only mount is reused"
  check_contains "${CASE_HOME}/again.log" "Container already running" "compatible running container is kept"
  finish_case
}

case_openhands_host_identity() {
  new_case
  stub_docker
  bash -c 'source "$1"; CANVAS_USER=23456; CANVAS_GROUP=23457; ensure_host_image' _ \
    "${ROOT}/openhands/openhands.sh" > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "custom host UID/GID are accepted"
  check_contains "$STUB_LOG" "HOST_UID=23456" "image build receives host UID"
  check_contains "$STUB_LOG" "HOST_GID=23457" "image build receives distinct host GID"
  check_contains "$STUB_LOG" "uid23456-gid23457" "local tag includes both IDs"
  local pair test_uid test_gid
  for pair in '0 1000' '1000 0' 'oops 1000'; do
    read -r test_uid test_gid <<< "$pair"
    bash -c 'source "$1"; CANVAS_USER="$2"; CANVAS_GROUP="$3"; require_host_identity' _ \
      "${ROOT}/openhands/openhands.sh" "$test_uid" "$test_gid" > "${CASE_HOME}/bad.log" 2>&1
    check_rc_nonzero "$?" "invalid or root identity $pair is rejected"
  done
  finish_case
}

case_openhands_legacy_identity() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel"
  STUB_DOCKER_PS_A=openhands-canvas STUB_DOCKER_IDENTITY="old-image openhands" \
    bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  check_rc_nonzero "$?" "legacy container cannot be reused"
  check_contains "${CASE_HOME}/out.log" "migrate-state" "legacy identity needs explicit backed-up migration"
  check_not_contains "$STUB_LOG" "docker start" "legacy container is not started"
  finish_case
}

case_openhands_workspace_migration() {
  new_case
  stub_sudo
  local repo="${CASE_HOME}/src/github.com/mlhamel/example"
  mkdir -p "$repo/.git" "${CASE_HOME}/outside/.git"
  bash "${ROOT}/openhands/openhands.sh" migrate-workspace --dry-run "$repo" > "${CASE_HOME}/out.log" 2>&1
  check_rc_nonzero "$?" "stub sudo deliberately blocks execution"
  check_contains "$STUB_LOG" "--dry-run $(id -u) $(id -g) $repo" "explicit selected repo is passed with dry-run and host identity"
  : > "$STUB_LOG"
  bash "${ROOT}/openhands/openhands.sh" migrate-workspace "${CASE_HOME}/outside" > "${CASE_HOME}/out.log" 2>&1
  check_rc_nonzero "$?" "outside repo is refused"
  check_not_contains "$STUB_LOG" "sudo" "outside refusal precedes privilege escalation"
  bash "${ROOT}/openhands/openhands.sh" migrate-workspace "${CASE_HOME}/src/github.com/mlhamel" > "${CASE_HOME}/out.log" 2>&1
  check_rc_nonzero "$?" "whole projects tree is refused"
  ln -s "${CASE_HOME}/outside" "${repo}/escape"
  bash "${ROOT}/openhands/openhands.sh" migrate-workspace "${repo}/escape" > "${CASE_HOME}/out.log" 2>&1
  check_rc_nonzero "$?" "symlink escaping projects root is refused"
  finish_case
}

case_openhands_state_backup() {
  new_case
  stub_docker
  STUB_DOCKER_PS_A=openhands-canvas bash "${ROOT}/openhands/openhands.sh" migrate-state > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "state migration succeeds with stub Docker"
  check_line_order "$STUB_LOG" "docker stop" "--entrypoint tar" "container stops before consistent backup"
  check_line_order "$STUB_LOG" "--entrypoint tar" "/migrate-ownership.sh" "backup precedes ownership migration"
  check_not_contains "$STUB_LOG" ":/projects" "privileged state migration never mounts projects"
  check_not_contains "$STUB_LOG" "github-app.pem" "private key is never mounted into migration helpers"
  local backup
  for backup in "${CASE_HOME}"/.local/share/openhands/backups/identity-*; do
    check_mode 700 "$backup" "backup directory is private"
    check_mode 600 "$backup/state.tar" "state backup is private"
    check_mode 600 "$backup/opencode.tar" "OpenCode backup is private"
  done
  finish_case
}

# --- banner.sh --------------------------------------------------------------

# require_ptty — the sign's animation and once-per-run guard only run on an
# interactive TTY; hosts without script(1) (used to fake one) skip instead
# of failing spuriously (rc 125, caught by run_case).
require_ptty() {
  if command -v script >/dev/null 2>&1; then
    return 0
  fi
  echo "SKIP: script(1) not installed; banner TTY cases require it"
  return 125
}

case_banner_nontty_silent() {
  new_case
  # Direct execution in a pipe: captured output must stay plain, exit 0.
  ./banner.sh > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "banner.sh exits 0 in a pipe"
  check_empty "${CASE_HOME}/out.log" "banner.sh prints nothing when stdout is not a TTY"
  # Sourcing must be safe under the suite's strict options and expose the
  # palette + hook even when the sign is off (standalone-copy fallback
  # depends on both).
  bash -c 'set -euo pipefail; . ./banner.sh; printf "%s" "${C_OK}"' \
    > "${CASE_HOME}/sourced.log" 2>&1
  check_rc 0 "$?" "sourcing banner.sh is safe under set -euo pipefail"
  bash -c '. ./banner.sh; type show_banner >/dev/null 2>&1 && printf ok' \
    > "${CASE_HOME}/hook.log" 2>&1
  check_rc 0 "$?" "sourcing banner.sh defines show_banner"
  check_contains "${CASE_HOME}/hook.log" "ok" "show_banner is callable after sourcing"
  finish_case
}

case_banner_tty_renders() {
  new_case
  require_ptty
  # On a fake TTY the animated sign renders, then settles (the tail of the
  # animation keeps the last frame rows, so the tagline proves we got past
  # the early frames rather than a half-drawn one).
  script -qec './banner.sh' /dev/null > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "banner.sh exits 0 on a TTY"
  check_contains "${CASE_HOME}/out.log" "agent canvas" "the sign renders on a TTY"
  # NO_COLOR kills it entirely, even on a TTY. Banner's own exit status is
  # captured before the pipe's tr rewrites (or hides) it.
  script -qec 'NO_COLOR=1 ./banner.sh' /dev/null > "${CASE_HOME}/nocolor.raw.log"
  check_rc 0 "$?" "NO_COLOR run exits 0"
  tr -d '\r' < "${CASE_HOME}/nocolor.raw.log" > "${CASE_HOME}/nocolor.log"
  check_empty "${CASE_HOME}/nocolor.log" "NO_COLOR suppresses the sign on a TTY"
  finish_case
}

case_banner_steampunk_palette() {
  new_case
  require_ptty
  # Palette audit of the animated render: the lit letters use only warm
  # steampunk metal codes (gold..iron grey) and the old rainbow trio —
  # green 46, cyan 51, magenta 201 — is gone.
  script -qec './banner.sh' /dev/null > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "banner.sh exits 0 on a TTY"
  local codes c
  codes="$(grep -oE '38;5;[0-9]+' "${CASE_HOME}/out.log" | cut -d ';' -f3 | sort -u | tr '\n' ' ')"
  for c in 46 51 201; do
    case " ${codes} " in
      *" ${c} "*)
        echo "  FAIL: sign still uses banned rainbow code ${c}" >&2
        CASE_FAILED=1
        ;;
    esac
  done
  # Every letter still lights up — all seven steampunk codes plus the unlit
  # grey 238 must appear across the animation.
  for c in 220 214 178 173 137 124 240 238; do
    case " ${codes} " in
      *" ${c} "*) ;;
      *)
        echo "  FAIL: sign never lights steampunk code ${c}" >&2
        CASE_FAILED=1
        ;;
    esac
  done
  finish_case
}

case_banner_guard_shows_once() {
  new_case
  require_ptty
  # Chained scripts share the exported FACTORY_SIGN_SHOWN flag: a child
  # that banners after its parent stays silent, so a full bootstrap shows
  # the sign exactly once per invocation tree.
  script -qec "bash -c '. ./banner.sh; show_banner; bash -c \". ./banner.sh; show_banner; echo child-done\"; echo parent-done'" /dev/null \
    > "${CASE_HOME}/chain.log" 2>&1
  check_rc 0 "$?" "chained banners exit 0"
  local count
  count="$(grep -cF 'agent canvas' "${CASE_HOME}/chain.log")"
  if [ "${count}" -ne 1 ]; then
    echo "  FAIL: chained scripts print the sign exactly once (got ${count})" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_banner_make_help() {
  new_case
  require_ptty
  # `make help` is not script-backed: the Makefile prints the sign itself.
  script -qec 'make help' /dev/null > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "make help exits 0 on a TTY"
  local count
  count="$(grep -cF 'agent canvas' "${CASE_HOME}/out.log")"
  if [ "${count}" -ne 1 ]; then
    echo "  FAIL: make help prints the sign exactly once (got ${count})" >&2
    CASE_FAILED=1
  fi
  finish_case
}

# --- sync cases (sync.sh / make sync) ---------------------------------------

case_sync_all_aligned() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync exits 0 when every component matches the pins"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions (open ${OPENCODE_PIN} / director ${DIRECTOR_PIN} / canvas ${CANVAS_PIN})" "final line names all three pins"
  check_not_contains "${CASE_HOME}/out.log" "aligning" "no fix routes run when already aligned"
  finish_case
}

case_sync_opencode_drift() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  export STUB_OPENCODE_VERSION="1.2.3"
  export STUB_LAND_OPENCODE=1
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync aligns a drifted opencode"
  check_contains "${CASE_HOME}/out.log" "[opencode] drift: 1.2.3 differs from pinned ${OPENCODE_PIN}" "opencode drift is reported"
  check_contains "${CASE_HOME}/out.log" "[opencode] aligning to ${OPENCODE_PIN} (FORCE_OPENCODE=1; isolated from the other components)..." "opencode fix route is used"
  check_not_contains "${CASE_HOME}/out.log" "aligning to ${DIRECTOR_PIN}" "director is not reinstalled"
  check_contains "${STUB_LOG}" "fake-opencode-installer landed" "fake installer lands the pinned binary"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_director_drift() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  export STUB_DIRECTOR_VERSION_OUTPUT="director version v1.20.0"
  export STUB_LAND_DIRECTOR=1
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync aligns a drifted director"
  check_contains "${CASE_HOME}/out.log" "[director] drift: director version v1.20.0 differs from pinned ${DIRECTOR_PIN}" "director drift is reported"
  check_contains "${CASE_HOME}/out.log" "[director] aligning to ${DIRECTOR_PIN} (FORCE_DIRECTOR=1)..." "director fix route is used"
  check_not_contains "${CASE_HOME}/out.log" "aligning to ${OPENCODE_PIN}" "opencode is not reinstalled"
  check_contains "${STUB_LOG}" "fake-director-installer landed" "fake installer lands the pinned director"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_canvas_up() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  stub_opencode
  stub_director
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel"
  export STUB_DOCKER_LAND_MARK="${CASE_HOME}/canvas-land-mark"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync brings the Canvas up when no container exists"
  check_contains "${CASE_HOME}/out.log" "[canvas] drift: no openhands-canvas container" "canvas absence is reported"
  check_contains "${CASE_HOME}/out.log" "[canvas] aligning: no container, bringing the Canvas up..." "canvas up route is used"
  check_contains "${STUB_LOG}" "docker build" "pinned canvas image is built"
  check_contains "${STUB_LOG}" "docker start openhands-canvas" "the landed container is started"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_canvas_restart() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  stub_opencode
  stub_director
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel"
  export STUB_DOCKER_PS_A="openhands-canvas"
  export STUB_DOCKER_IDENTITY="old-image openhands"
  export STUB_DOCKER_LAND_MARK="${CASE_HOME}/canvas-land-mark"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync recreates a drifted canvas container"
  check_contains "${CASE_HOME}/out.log" "[canvas] drift: container is 'old-image openhands'" "identity drift is reported"
  check_contains "${CASE_HOME}/out.log" "[canvas] aligning: recreating the container from the pinned image (restart)..." "restart route is used"
  check_contains "${STUB_LOG}" "docker stop openhands-canvas" "old container is stopped"
  check_contains "${STUB_LOG}" "docker rm openhands-canvas" "old container is removed"
  check_contains "${STUB_LOG}" "docker build" "pinned image is rebuilt"
  check_contains "${STUB_LOG}" "docker start openhands-canvas" "the container comes back on the pinned image"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_check_aligned() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "--check exits 0 when aligned"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "final line still summarizes the pins"
  check_not_contains "${CASE_HOME}/out.log" "aligning" "--check applies no fixes"
  check_not_contains "${STUB_LOG}" "fake-director-installer" "--check runs no installers"
  finish_case
}

case_sync_check_drift() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  export STUB_OPENCODE_VERSION="1.2.3"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 1 "${rc}" "--check exits 1 on drift"
  check_contains "${CASE_HOME}/out.log" "sync --check: drift detected (no fixes applied; re-run make sync to align)" "report-only verdict names the no-fixes behavior"
  check_contains "${CASE_HOME}/out.log" "[opencode] drift: 1.2.3 differs from pinned ${OPENCODE_PIN}" "the drift itself is named"
  check_not_contains "${CASE_HOME}/out.log" "aligning" "--check applies no fixes"
  check_not_contains "${STUB_LOG}" "fake-opencode-installer" "--check runs no installers"
  finish_case
}

case_sync_docker_missing() {
  new_case
  stub_opencode
  stub_director
  # docker must be genuinely unresolvable for sync.sh's `command -v docker`
  # gate, but path_without docker drops /usr/bin wholesale — including the
  # id/grep/head sync.sh itself needs. Mirror /usr/bin (minus docker) into an
  # overlay dir and keep it ahead of the pruned search path.
  local no_docker_bin="${CASE_HOME}/bin-no-docker"
  mkdir -p "${no_docker_bin}"
  for entry in /usr/bin/*; do
    case "${entry##*/}" in docker) continue ;; esac
    ln -s "${entry}" "${no_docker_bin}/"
  done
  PATH="${no_docker_bin}:$(path_without docker)" bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a missing docker never fails a sync"
  check_contains "${CASE_HOME}/out.log" "[canvas] SKIP docker not available — skipping (a broken sync never breaks a session)" "canvas skip is announced"
  check_not_contains "${CASE_HOME}/out.log" "aligning" "nothing is fixed for a missing docker"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "sync still succeeds"
  finish_case
}

case_sync_still_drifting() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  export STUB_OPENCODE_VERSION="1.2.3"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 1 "${rc}" "a fix that does not land is a failure"
  check_contains "${STUB_LOG}" "fake-opencode-installer args" "the fix attempted a reinstall"
  check_not_contains "${STUB_LOG}" "fake-opencode-installer landed" "the installer did not land a binary"
  check_contains "${CASE_HOME}/out.log" "sync: components are still drifting after the fixes" "the honest verdict is reported"
  check_not_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "no success line on failure"
  finish_case
}

case_sync_invalid_args() {
  new_case
  bash "${ROOT}/sync.sh" --oops > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 2 "${rc}" "an unknown flag is rejected with exit 2"
  check_contains "${CASE_HOME}/out.log" "usage:" "usage line is printed"
  check_contains "${CASE_HOME}/out.log" "[--check]" "usage documents --check"
  finish_case
}

# --- status.sh ----------------------------------------------------------------
# `make status` is a report: exit 0 always, mutates nothing. Captured output
# is plain (the banner palette is TTY-only) with the ✅/⚠️/❌ markers intact.
# Host ollama is real, so every case stubs curl; faked ollama presence comes
# from stub_ollama, absence from path_without.

case_status_all_aligned() {
  new_case
  export GIT_CONFIG_GLOBAL="${CASE_HOME}/.gitconfig"
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  stub_gh
  install_host_app_files
  bash "${ROOT}/opencode/gh-app.sh" install > /dev/null 2>&1
  install_queue_drain_units
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 (it is a report, not a gate)"
  check_contains "${CASE_HOME}/out.log" "status: 7 ok, 0 degraded, 0 down" "summary tallies a fully aligned machine"
  check_contains "${CASE_HOME}/out.log" "answering (localhost:11434)" "ollama row probes the gateway"
  check_not_contains "${CASE_HOME}/out.log" "⚠️" "aligned machine has no degraded rows"
  check_not_contains "${CASE_HOME}/out.log" "❌" "aligned machine has no down rows"
  if grep -q "$(printf '\033')" "${CASE_HOME}/out.log"; then
    echo "  FAIL: captured status output is plain (palette must stay TTY-only)" >&2
    CASE_FAILED=1
  fi
  check_not_contains "${STUB_LOG}" "fake-opencode-installer" "status runs no installers"
  check_not_contains "${STUB_LOG}" "fake-director-installer" "status runs no installers"
  finish_case
}

case_status_opencode_drift() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_OPENCODE_VERSION="1.2.3"
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 on drift (make sync --check is the gate)"
  check_contains "${CASE_HOME}/out.log" "❌" "opencode drift is a down row"
  check_contains "${CASE_HOME}/out.log" "differs from pinned" "drift row names the pin"
  check_contains "${CASE_HOME}/out.log" "re-run: make sync" "drift row points at make sync"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 2 degraded, 1 down" "summary counts the drift"
  finish_case
}

case_status_director_drift() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DIRECTOR_VERSION_OUTPUT="director version v1.0.0"
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 on director drift"
  check_contains "${CASE_HOME}/out.log" "❌" "director drift is a down row"
  check_contains "${CASE_HOME}/out.log" "differs from pinned" "drift row names the pin"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 2 degraded, 1 down" "summary counts the drift"
  finish_case
}

case_status_director_doctor() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DIRECTOR_DOCTOR_RC=1
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 when doctor fails"
  check_contains "${CASE_HOME}/out.log" "⚠️" "a broken director is degraded, not down"
  check_contains "${CASE_HOME}/out.log" "doctor failed" "row names the failed health gate"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 3 degraded, 0 down" "summary counts the degraded row"
  finish_case
}

case_status_canvas_stopped() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with a stopped canvas"
  check_contains "${CASE_HOME}/out.log" "⚠️" "a stopped canvas is degraded"
  check_contains "${CASE_HOME}/out.log" "stopped · image matches pin" "row separates running state from pin state"
  check_contains "${CASE_HOME}/out.log" "make openhands" "row points at make openhands"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 3 degraded, 0 down" "summary counts the degraded row"
  finish_case
}

case_status_canvas_stale() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DOCKER_PS="openhands-canvas"
  export STUB_DOCKER_IDENTITY="factory/agent-canvas:0.0.1-uid1234-gid1234 1234:1234"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with a stale canvas image"
  check_contains "${CASE_HOME}/out.log" "⚠️" "a running but stale canvas is degraded"
  check_contains "${CASE_HOME}/out.log" "agent-canvas:0.0.1" "row names the deployed image tag"
  check_contains "${CASE_HOME}/out.log" "differs from pinned" "row names the pin"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 3 degraded, 0 down" "summary counts the degraded row"
  finish_case
}

case_status_canvas_absent() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with no canvas container"
  check_contains "${CASE_HOME}/out.log" "❌" "an absent canvas is down"
  check_contains "${CASE_HOME}/out.log" "absent (pinned" "row names the absent component"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 2 degraded, 1 down" "summary counts the down row"
  finish_case
}

case_status_ollama_down() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  stub_ollama
  export STUB_DOCKER_PS="openhands-canvas"
  export STUB_GATEWAY_RC=7
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with a dead gateway (optional component)"
  check_contains "${CASE_HOME}/out.log" "⚠️" "a dead gateway is degraded, never down"
  check_contains "${CASE_HOME}/out.log" "not answering (localhost:11434)" "row names the probe"
  check_contains "${CASE_HOME}/out.log" "ollama serve" "row names the restart command"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 3 degraded, 0 down" "summary counts the degraded row"
  finish_case
}

case_status_ollama_missing() {
  new_case
  PATH="$(path_without ollama)"
  export PATH
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DOCKER_PS="openhands-canvas"
  export STUB_GATEWAY_RC=7
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 without ollama installed"
  check_contains "${CASE_HOME}/out.log" "⚠️" "a missing gateway is degraded, never down"
  check_contains "${CASE_HOME}/out.log" "not installed (optional)" "row says the gateway is optional"
  check_contains "${CASE_HOME}/out.log" "make ollama" "row points at make ollama"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 3 degraded, 0 down" "summary counts the degraded row"
  finish_case
}

case_status_skips() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export SKIP_OPENCODE=1 SKIP_DIRECTOR=1 SKIP_CANVAS=1 SKIP_WEB=1
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with all SKIP_* set"
  check_contains "${CASE_HOME}/out.log" "skipped (SKIP_OPENCODE=1)" "opencode row honors SKIP_OPENCODE"
  check_contains "${CASE_HOME}/out.log" "skipped (SKIP_DIRECTOR=1)" "director row honors SKIP_DIRECTOR"
  check_contains "${CASE_HOME}/out.log" "skipped (SKIP_CANVAS=1)" "canvas row honors SKIP_CANVAS"
  check_contains "${CASE_HOME}/out.log" "skipped (SKIP_WEB=1)" "web row honors SKIP_WEB"
  check_not_contains "${CASE_HOME}/out.log" "❌" "skipped rows are never down rows"
  check_contains "${CASE_HOME}/out.log" "status: 1 ok, 6 degraded, 0 down" "summary counts only the still-probed component"
  finish_case
}

case_status_help() {
  new_case
  bash "${ROOT}/status.sh" --help > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "--help exits 0"
  check_contains "${CASE_HOME}/out.log" "read-only status board" "help describes the board"
  check_contains "${CASE_HOME}/out.log" "never mutates" "help states the report-only contract"
  check_not_contains "${CASE_HOME}/out.log" "set -euo pipefail" "help prints only the comment header, no code"
  check_not_contains "${CASE_HOME}/out.log" "@help-" "help extraction markers never leak into the output"
  finish_case
}

case_status_invalid_args() {
  new_case
  bash "${ROOT}/status.sh" --oops > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 2 "${rc}" "an unknown flag is rejected with exit 2"
  check_contains "${CASE_HOME}/out.log" "usage:" "usage line is printed"
  finish_case
}

# --- opencode/web.sh ----------------------------------------------------------
# The web UI server: `run` execs `opencode serve` bound to the Tailscale
# IPv4; `install` writes the systemd user unit + password file; `status`
# probes the unit and the HTTP endpoint; `uninstall` removes the unit.
# The harness never touches the real HOME or systemd: new_case gives a
# scratch HOME and the systemctl/tailscale stubs answer for the machine.

case_web_run_tailscale() {
  new_case
  stub_opencode
  stub_tailscale
  mkdir -p "${CASE_HOME}/.config/factory"
  printf 'OPENCODE_PASSWORD=test-password\n' > "${CASE_HOME}/.config/factory/opencode-web.env"
  export OPENCODE_WEB_WAIT_SECONDS=0
  bash "${ROOT}/opencode/web.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "run exits 0 when the stub server starts"
  check_contains "${CASE_HOME}/out.log" "serving the web UI on http://100.64.0.1:4096" "run announces the Tailscale URL"
  check_contains "${STUB_LOG}" "opencode serve --hostname 100.64.0.1 --port 4096" "run serves on the Tailscale IP"
  check_not_contains "${CASE_HOME}/out.log" "no password configured" "a password file silences the warning"
  finish_case
}

case_web_run_host_override() {
  new_case
  stub_opencode
  stub_tailscale
  export OPENCODE_WEB_HOST=10.0.0.5 OPENCODE_WEB_WAIT_SECONDS=0
  bash "${ROOT}/opencode/web.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "run exits 0 with a host override"
  check_contains "${STUB_LOG}" "opencode serve --hostname 10.0.0.5 --port 4096" "the override wins over tailscale"
  check_not_contains "${STUB_LOG}" "tailscale ip -4" "the override skips the tailscale lookup"
  finish_case
}

case_web_run_no_password() {
  new_case
  stub_opencode
  stub_tailscale
  export OPENCODE_WEB_WAIT_SECONDS=0
  bash "${ROOT}/opencode/web.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "run still starts without a password (generated per start)"
  check_contains "${CASE_HOME}/out.log" "no password configured" "the missing password is warned about"
  check_contains "${CASE_HOME}/out.log" "make web-install" "the warning points at the install"
  finish_case
}

case_web_run_no_ip() {
  new_case
  stub_opencode
  stub_tailscale
  export STUB_TAILSCALE_RC=1 STUB_TAILSCALE_IP="" OPENCODE_WEB_WAIT_SECONDS=0
  bash "${ROOT}/opencode/web.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "run fails when tailscale never yields an IP"
  check_contains "${CASE_HOME}/out.log" "no Tailscale IPv4" "the failure names the missing IP"
  check_not_contains "${STUB_LOG}" "opencode serve" "the server never starts without an address"
  finish_case
}

case_web_run_systemd_path() {
  new_case
  mkdir -p "${CASE_HOME}/.opencode/bin"
  cat > "${CASE_HOME}/.opencode/bin/opencode" <<'OPENCODE_EOF'
#!/bin/sh
echo "opencode $*" >> "$STUB_LOG"
exit 0
OPENCODE_EOF
  chmod +x "${CASE_HOME}/.opencode/bin/opencode"
  stub_tailscale
  PATH="$(path_without opencode)"
  export OPENCODE_WEB_WAIT_SECONDS=0
  bash "${ROOT}/opencode/web.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "run finds opencode in ~/.opencode/bin without it on PATH"
  check_contains "${CASE_HOME}/out.log" "serving the web UI on http://100.64.0.1:4096" "systemd-like PATH still announces the URL"
  check_contains "${STUB_LOG}" "opencode serve --hostname 100.64.0.1 --port 4096" "systemd-like PATH still reaches the server"
  check_not_contains "${CASE_HOME}/out.log" "opencode not installed" "the unit failure signature never reappears"
  finish_case
}

case_web_install() {
  new_case
  stub_opencode
  stub_tailscale
  stub_systemctl
  bash "${ROOT}/opencode/web.sh" install > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "install exits 0"
  check_contains "${CASE_HOME}/.config/systemd/user/opencode-web.service" "${ROOT}/opencode/web.sh run" "the unit execs web.sh from the repo root"
  check_contains "${CASE_HOME}/.config/systemd/user/opencode-web.service" "Restart=on-failure" "the unit restarts on failure"
  check_contains "${STUB_LOG}" "systemctl --user daemon-reload" "install reloads systemd"
  check_contains "${STUB_LOG}" "systemctl --user enable --now opencode-web.service" "install enables and starts the unit"
  check_contains "${CASE_HOME}/out.log" "open http://100.64.0.1:4096" "install prints the laptop URL"
  check_contains "${CASE_HOME}/out.log" "password (generated" "install prints the generated password once"
  local mode=""
  mode="$(stat -c '%a' "${CASE_HOME}/.config/factory/opencode-web.env")"
  if [ "${mode}" != "600" ]; then
    echo "  FAIL: password file mode is ${mode}, want 600" >&2
    CASE_FAILED=1
  fi
  check_contains "${CASE_HOME}/.config/factory/opencode-web.env" "OPENCODE_PASSWORD=" "the password file holds the variable"
  finish_case
}

case_web_install_keeps_password() {
  new_case
  stub_opencode
  stub_tailscale
  stub_systemctl
  mkdir -p "${CASE_HOME}/.config/factory"
  printf 'OPENCODE_PASSWORD=keep-me\n' > "${CASE_HOME}/.config/factory/opencode-web.env"
  bash "${ROOT}/opencode/web.sh" install > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "install exits 0 with an existing password"
  check_contains "${CASE_HOME}/out.log" "keeping the existing password" "install does not rotate an existing password"
  check_not_contains "${CASE_HOME}/out.log" "password (generated" "no new password is printed"
  check_contains "${CASE_HOME}/.config/factory/opencode-web.env" "OPENCODE_PASSWORD=keep-me" "the existing password is untouched"
  finish_case
}

case_web_status_running() {
  new_case
  stub_tailscale
  stub_systemctl
  stub_curl
  bash "${ROOT}/opencode/web.sh" status > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 (it is a report, not a gate)"
  check_contains "${CASE_HOME}/out.log" "unit active, HTTP 200" "status reports the unit and the probe"
  check_contains "${CASE_HOME}/out.log" "web UI: running" "a live unit + HTTP is running"
  finish_case
}

case_web_status_down() {
  new_case
  stub_tailscale
  stub_systemctl
  stub_curl
  export STUB_SYSTEMCTL_ACTIVE=inactive STUB_WEB_CODE=000
  bash "${ROOT}/opencode/web.sh" status > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 when the server is down"
  check_contains "${CASE_HOME}/out.log" "web UI: not answering" "a dead server is reported, not hidden"
  finish_case
}

case_web_uninstall() {
  new_case
  stub_systemctl
  mkdir -p "${CASE_HOME}/.config/systemd/user" "${CASE_HOME}/.config/factory"
  printf '[Unit]\n' > "${CASE_HOME}/.config/systemd/user/opencode-web.service"
  printf 'OPENCODE_PASSWORD=keep-me\n' > "${CASE_HOME}/.config/factory/opencode-web.env"
  bash "${ROOT}/opencode/web.sh" uninstall > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "uninstall exits 0"
  check_contains "${STUB_LOG}" "systemctl --user disable --now opencode-web.service" "uninstall disables the unit"
  if [ -f "${CASE_HOME}/.config/systemd/user/opencode-web.service" ]; then
    echo "  FAIL: unit file still present after uninstall" >&2
    CASE_FAILED=1
  fi
  check_contains "${CASE_HOME}/.config/factory/opencode-web.env" "OPENCODE_PASSWORD=keep-me" "uninstall keeps the password file"
  check_contains "${CASE_HOME}/out.log" "password file kept" "uninstall says the password file is kept"
  finish_case
}

case_web_help() {
  new_case
  bash "${ROOT}/opencode/web.sh" --help > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "--help exits 0"
  check_contains "${CASE_HOME}/out.log" "run the opencode web UI" "help describes the command"
  check_contains "${CASE_HOME}/out.log" "never" "help states the tailnet-only rule"
  check_not_contains "${CASE_HOME}/out.log" "set -euo pipefail" "help prints only the comment header, no code"
  check_not_contains "${CASE_HOME}/out.log" "@help-" "help extraction markers never leak into the output"
  finish_case
}

case_web_invalid_args() {
  new_case
  bash "${ROOT}/opencode/web.sh" --oops > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 2 "${rc}" "an unknown subcommand is rejected with exit 2"
  check_contains "${CASE_HOME}/out.log" "usage:" "usage line is printed"
  finish_case
}

case_status_web_down() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DOCKER_PS="openhands-canvas"
  export STUB_SYSTEMCTL_ACTIVE=active STUB_WEB_CODE=000
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with a dead web UI"
  check_contains "${CASE_HOME}/out.log" "❌" "an active unit that does not answer is down"
  check_contains "${CASE_HOME}/out.log" "does not answer" "the row names the failed probe"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 2 degraded, 1 down" "summary counts the down row"
  finish_case
}

case_status_web_absent() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DOCKER_PS="openhands-canvas"
  export STUB_SYSTEMCTL_ACTIVE=inactive STUB_WEB_CODE=000
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with no web UI installed"
  check_contains "${CASE_HOME}/out.log" "⚠️" "an uninstalled web UI is degraded, never down"
  check_contains "${CASE_HOME}/out.log" "not running (unit inactive)" "the row names the unit state"
  check_contains "${CASE_HOME}/out.log" "make web-install" "the row points at the install"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 3 degraded, 0 down" "summary counts the degraded row"
  finish_case
}

case_status_web_manual() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DOCKER_PS="openhands-canvas"
  export STUB_SYSTEMCTL_ACTIVE=inactive STUB_WEB_CODE=401
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with a web UI running outside systemd"
  check_contains "${CASE_HOME}/out.log" "⚠️" "a manual server is degraded, never down"
  check_contains "${CASE_HOME}/out.log" "answering http://100.64.0.1:4096 but the unit is inactive" "the row separates the probe from the unit"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 3 degraded, 0 down" "summary counts the degraded row"
  finish_case
}

# --- sync.sh web UI ---------------------------------------------------------

# Install the web unit the way web.sh install does (template with
# @FACTORY_ROOT@ replaced by this repo), so sync sees an aligned unit.
install_web_unit() {
  mkdir -p "${CASE_HOME}/.config/systemd/user"
  sed "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" "${ROOT}/opencode/opencode-web.service" > "${CASE_HOME}/.config/systemd/user/opencode-web.service"
}

case_sync_web_restart_after_opencode() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  stub_systemctl
  install_web_unit
  export STUB_OPENCODE_VERSION="1.2.3"
  export STUB_LAND_OPENCODE=1
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync restarts the web UI after realigning opencode"
  check_contains "${CASE_HOME}/out.log" "[web] drift: opencode drifted — the service runs the old binary until restarted" "the stale binary is reported as web drift"
  check_contains "${CASE_HOME}/out.log" "[web] aligning: restarting the service..." "the web fix route is used"
  check_contains "${STUB_LOG}" "systemctl --user restart opencode-web.service" "the service is restarted after the new binary lands"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_web_unit_outdated() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_systemctl
  mkdir -p "${CASE_HOME}/.config/systemd/user"
  printf '[Unit]\nDescription=stale unit\n' > "${CASE_HOME}/.config/systemd/user/opencode-web.service"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync refreshes an outdated web unit"
  check_contains "${CASE_HOME}/out.log" "[web] drift: unit differs from the repo template" "the stale unit is reported"
  check_contains "${CASE_HOME}/out.log" "[web] aligning: refreshing the unit from the repo template..." "the unit refresh route is used"
  check_contains "${STUB_LOG}" "systemctl --user daemon-reload" "systemd is reloaded after the refresh"
  check_contains "${STUB_LOG}" "systemctl --user restart opencode-web.service" "the service is restarted"
  check_contains "${CASE_HOME}/.config/systemd/user/opencode-web.service" "Restart=on-failure" "the unit now matches the template"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_web_down() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_systemctl
  install_web_unit
  export STUB_DOCKER_PS_A="openhands-canvas"
  export STUB_SYSTEMCTL_ACTIVE=inactive
  export STUB_SYSTEMCTL_STATE_FILE="${CASE_HOME}/web-active"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync starts a web service that is down"
  check_contains "${CASE_HOME}/out.log" "[web] drift: service not running" "the down service is reported"
  check_contains "${STUB_LOG}" "systemctl --user restart opencode-web.service" "the service is restarted"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_web_absent() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_systemctl
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync succeeds when the web UI is not installed"
  check_contains "${CASE_HOME}/out.log" "[web] SKIP not installed — skipping (run: make web-install)" "an uninstalled web UI is skipped, not drift"
  check_not_contains "${STUB_LOG}" "restart opencode-web" "no service is touched"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "the final line still reports the pins"
  finish_case
}

case_sync_web_check_drift() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_systemctl
  mkdir -p "${CASE_HOME}/.config/systemd/user"
  printf '[Unit]\nDescription=stale unit\n' > "${CASE_HOME}/.config/systemd/user/opencode-web.service"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 1 "${rc}" "sync --check exits 1 on web drift"
  check_contains "${CASE_HOME}/out.log" "[web] drift: unit differs from the repo template" "the drift is reported"
  check_contains "${CASE_HOME}/out.log" "sync --check: drift detected (no fixes applied; re-run make sync to align)" "check mode reports the drift"
  check_not_contains "${STUB_LOG}" "restart opencode-web" "check mode applies no fix"
  finish_case
}

case_sync_web_skips() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_systemctl
  mkdir -p "${CASE_HOME}/.config/systemd/user"
  printf '[Unit]\nDescription=stale unit\n' > "${CASE_HOME}/.config/systemd/user/opencode-web.service"
  export SKIP_WEB=1
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_WEB=1 skips the web UI"
  check_contains "${CASE_HOME}/out.log" "[web] SKIP_WEB=1 — skipping" "the skip is reported"
  check_not_contains "${STUB_LOG}" "restart opencode-web" "no service is touched"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "the final line still reports the pins"
  finish_case
}

# --- opencode/gh-app.sh + host helper fallback -------------------------------

# Fake GitHub App API on PATH: installations (one owner), access_tokens,
# repo verification — the minted "token" is a stub value, no network.
stub_github_api() {
  cat > "${CASE_BIN}/curl" <<'CURL_EOF'
#!/bin/sh
echo "curl $*" >> "$STUB_LOG"
case "$*" in
  *access_tokens*)
    printf '%s\n' '{"token":"ghs_stubtoken","expires_at":"2026-11-29T23:59:59Z"}'
    ;;
  *installations?per_page*)
    printf '%s\n' '[{"account":{"login":"mlhamel"},"id":186818739}]'
    ;;
  *repos/*)
    printf '%s\n' '{"full_name":"mlhamel/factory"}'
    ;;
esac
CURL_EOF
  chmod +x "${CASE_BIN}/curl"
}

# Host App files the way the human sets them up: a throwaway RSA key at
# mode 600 + a conf with a numeric App ID. No env vars are set — the
# helper must resolve both from these files.
install_host_app_files() {
  mkdir -p "${CASE_HOME}/.config/openhands"
  openssl genrsa -out "${CASE_HOME}/.config/openhands/github-app.pem" 2048 2>/dev/null
  chmod 600 "${CASE_HOME}/.config/openhands/github-app.pem"
  printf 'GITHUB_APP_ID=123456\n' > "${CASE_HOME}/.config/openhands/github-app.conf"
}

case_gh_app_install() {
  new_case
  export GIT_CONFIG_GLOBAL="${CASE_HOME}/.gitconfig"
  stub_gh
  install_host_app_files
  bash "${ROOT}/opencode/gh-app.sh" install > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "gh-app install exits 0 with a key + conf + gh"
  check_contains "${CASE_HOME}/out.log" "GitHub App: wired (App ID 123456)" "install reports the App ID"
  check_contains "${CASE_HOME}/out.log" "helper: ${CASE_HOME}/.local/bin/gh-app-token" "install reports the helper link"
  if [ "$(readlink "${CASE_HOME}/.local/bin/gh-app-token")" != "${ROOT}/openhands/bin/gh-app-token" ]; then
    echo "  FAIL: helper link points elsewhere" >&2; CASE_FAILED=1
  fi
  check_contains "${CASE_HOME}/.gitconfig" "${CASE_HOME}/.local/bin/gh-app-token credential" "the helper is the git credential helper"
  check_not_contains "${CASE_HOME}/out.log" "FAKE-PEM" "no key material in the output"
  finish_case
}

case_gh_app_install_keeps_prev_helper() {
  new_case
  export GIT_CONFIG_GLOBAL="${CASE_HOME}/.gitconfig"
  stub_gh
  install_host_app_files
  git config --global credential.helper "!gh auth git-credential"
  bash "${ROOT}/opencode/gh-app.sh" install > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "install exits 0 with a previous helper configured"
  check_contains "${CASE_HOME}/.config/factory/gh-app.prev-helper" "!gh auth git-credential" "the previous helper is recorded"
  check_contains "${CASE_HOME}/.gitconfig" "${CASE_HOME}/.local/bin/gh-app-token credential" "the helper takes over"
  finish_case
}

case_gh_app_install_no_key() {
  new_case
  stub_gh
  bash "${ROOT}/opencode/gh-app.sh" install > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "install without a key exits non-zero"
  check_contains "${CASE_HOME}/out.log" "key missing" "the error names the missing key"
  if [ -e "${CASE_HOME}/.local/bin/gh-app-token" ]; then
    echo "  FAIL: helper link created without a key" >&2; CASE_FAILED=1
  fi
  if [ -f "${CASE_HOME}/.gitconfig" ]; then
    check_not_contains "${CASE_HOME}/.gitconfig" "gh-app-token" "git is untouched"
  fi
  finish_case
}

case_gh_app_install_bad_mode() {
  new_case
  stub_gh
  mkdir -p "${CASE_HOME}/.config/openhands"
  printf 'FAKE-PEM-KEY-NOT-REAL\n' > "${CASE_HOME}/.config/openhands/github-app.pem"
  chmod 644 "${CASE_HOME}/.config/openhands/github-app.pem"
  printf 'GITHUB_APP_ID=123456\n' > "${CASE_HOME}/.config/openhands/github-app.conf"
  bash "${ROOT}/opencode/gh-app.sh" install > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "install with a key wider than 600 exits non-zero"
  check_contains "${CASE_HOME}/out.log" "chmod 600" "the error names the chmod fix"
  finish_case
}

case_gh_app_install_missing_id() {
  new_case
  stub_gh
  mkdir -p "${CASE_HOME}/.config/openhands"
  printf 'FAKE-PEM-KEY-NOT-REAL\n' > "${CASE_HOME}/.config/openhands/github-app.pem"
  chmod 600 "${CASE_HOME}/.config/openhands/github-app.pem"
  bash "${ROOT}/opencode/gh-app.sh" install > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "install with a key but no conf exits non-zero"
  check_contains "${CASE_HOME}/out.log" "github-app.conf missing" "the error names the missing conf"
  finish_case
}

case_gh_app_install_no_gh() {
  new_case
  install_host_app_files
  # gh must be genuinely unresolvable: mirror /usr/bin (minus gh) into an
  # overlay dir ahead of the pruned search path (same pattern as the
  # docker-missing sync case).
  local no_gh_bin="${CASE_HOME}/bin-no-gh"
  mkdir -p "${no_gh_bin}"
  for entry in /usr/bin/*; do
    case "${entry##*/}" in gh) continue ;; esac
    ln -s "${entry}" "${no_gh_bin}/"
  done
  PATH="${no_gh_bin}:$(path_without gh)" bash "${ROOT}/opencode/gh-app.sh" install > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "install without gh exits non-zero"
  check_contains "${CASE_HOME}/out.log" "gh is not installed" "the error names gh"
  check_contains "${CASE_HOME}/out.log" "sudo apt install gh" "the error gives the install command"
  finish_case
}

case_gh_app_status_wired() {
  new_case
  export GIT_CONFIG_GLOBAL="${CASE_HOME}/.gitconfig"
  stub_gh
  install_host_app_files
  bash "${ROOT}/opencode/gh-app.sh" install > /dev/null 2>&1
  bash "${ROOT}/opencode/gh-app.sh" status > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 when wired"
  check_contains "${CASE_HOME}/out.log" "GitHub App: wired (App ID 123456, helper ${CASE_HOME}/.local/bin/gh-app-token, git credential helper configured)" "status reports the wiring"
  finish_case
}

case_gh_app_status_not_wired() {
  new_case
  stub_gh
  bash "${ROOT}/opencode/gh-app.sh" status > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 when not wired"
  check_contains "${CASE_HOME}/out.log" "GitHub App: not wired (key missing" "status reports the missing key"
  finish_case
}

case_gh_app_uninstall() {
  new_case
  export GIT_CONFIG_GLOBAL="${CASE_HOME}/.gitconfig"
  stub_gh
  install_host_app_files
  git config --global credential.helper "!gh auth git-credential"
  bash "${ROOT}/opencode/gh-app.sh" install > /dev/null 2>&1
  bash "${ROOT}/opencode/gh-app.sh" uninstall > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "uninstall exits 0"
  check_contains "${CASE_HOME}/out.log" "helper link removed" "uninstall removes the link"
  check_contains "${CASE_HOME}/out.log" "previous git credential helper restored" "uninstall restores the previous helper"
  if [ -e "${CASE_HOME}/.local/bin/gh-app-token" ]; then
    echo "  FAIL: helper link still present after uninstall" >&2; CASE_FAILED=1
  fi
  check_contains "${CASE_HOME}/.gitconfig" "!gh auth git-credential" "the previous helper is back in git config"
  check_not_contains "${CASE_HOME}/.gitconfig" "gh-app-token credential" "our helper is gone from git config"
  check_contains "${CASE_HOME}/out.log" "key and conf kept" "uninstall keeps the key and the conf"
  finish_case
}

case_gh_app_help() {
  new_case
  bash "${ROOT}/opencode/gh-app.sh" --help > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "--help exits 0"
  check_contains "${CASE_HOME}/out.log" "opencode/gh-app.sh install" "help lists install"
  bash "${ROOT}/opencode/gh-app.sh" bogus > "${CASE_HOME}/out2.log" 2>&1
  check_rc_nonzero "$?" "an unknown subcommand exits non-zero"
  finish_case
}

case_gh_app_token_host_fallback() {
  new_case
  stub_github_api
  install_host_app_files
  # No GITHUB_APP_ID / GITHUB_APP_KEY_FILE in the environment: the helper
  # must resolve both from the host files.
  unset GITHUB_APP_ID GITHUB_APP_KEY_FILE
  bash "${ROOT}/openhands/bin/gh-app-token" token --repo mlhamel/factory > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "token mints from the host files with no env vars"
  check_contains "${CASE_HOME}/out.log" "ghs_stubtoken" "the stub token is printed"
  check_contains "${STUB_LOG}" "repos/mlhamel/factory" "repo access is verified"
  finish_case
}

case_gh_app_token_host_fallback_no_files() {
  new_case
  stub_github_api
  unset GITHUB_APP_ID GITHUB_APP_KEY_FILE
  bash "${ROOT}/openhands/bin/gh-app-token" token --repo mlhamel/factory > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "token without env vars or host files exits non-zero"
  check_contains "${CASE_HOME}/out.log" "GITHUB_APP_ID is not set" "the error names the missing App ID"
  finish_case
}

case_gh_app_token_gh_mode_host() {
  new_case
  stub_github_api
  stub_gh
  install_host_app_files
  unset GITHUB_APP_ID GITHUB_APP_KEY_FILE
  bash "${ROOT}/openhands/bin/gh-app-token" gh pr create --base master --head feat/x-2026-11-30 --title 'test' > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "gh mode works from the host files with no env vars"
  check_contains "${STUB_LOG}" "gh pr create" "gh runs with the minted token"
  check_contains "${STUB_LOG}" "access_tokens" "a token is minted for the gh call"
  finish_case
}

case_status_gh_app_wired() {
  new_case
  export GIT_CONFIG_GLOBAL="${CASE_HOME}/.gitconfig"
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  stub_gh
  install_host_app_files
  bash "${ROOT}/opencode/gh-app.sh" install > /dev/null 2>&1
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with the GitHub App wired"
  check_contains "${CASE_HOME}/out.log" "github app" "the wired row is present"
  check_contains "${CASE_HOME}/out.log" "wired (App ID 123456)" "the row shows the App ID"
  check_contains "${CASE_HOME}/out.log" "status: 6 ok, 1 degraded, 0 down" "summary counts six rows ok and the drainer row not installed"
  finish_case
}

case_status_gh_app_absent() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with no GitHub App key"
  check_contains "${CASE_HOME}/out.log" "github app" "the unwired row is present"
  check_contains "${CASE_HOME}/out.log" "not wired (no key)" "the row names the missing key"
  check_contains "${CASE_HOME}/out.log" "status: 5 ok, 2 degraded, 0 down" "summary counts the degraded row"
  finish_case
}

case_status_gh_app_bad_mode() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  mkdir -p "${CASE_HOME}/.config/openhands"
  printf 'FAKE-PEM-KEY-NOT-REAL\n' > "${CASE_HOME}/.config/openhands/github-app.pem"
  chmod 644 "${CASE_HOME}/.config/openhands/github-app.pem"
  printf 'GITHUB_APP_ID=123456\n' > "${CASE_HOME}/.config/openhands/github-app.conf"
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with a loose GitHub App key"
  check_contains "${CASE_HOME}/out.log" "github app" "the loose key row is present"
  check_contains "${CASE_HOME}/out.log" "key mode 644 (must be 600)" "the row names the mode fix"
  check_contains "${CASE_HOME}/out.log" "status: 5 ok, 1 degraded, 1 down" "summary counts the down row"
  finish_case
}

case_status_gh_app_skips() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DOCKER_PS="openhands-canvas"
  export SKIP_GH_APP=1
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_GH_APP=1 skips the GitHub App row"
  check_contains "${CASE_HOME}/out.log" "github app" "the skipped row is present"
  check_contains "${CASE_HOME}/out.log" "skipped (SKIP_GH_APP=1)" "the skip is reported"
  check_contains "${CASE_HOME}/out.log" "status: 5 ok, 2 degraded, 0 down" "summary counts the skipped row"
  finish_case
}

# --- runner -----------------------------------------------------------------

run_case() {
  local name="$1" fn="$2" rc
  if [ -n "${FILTER}" ] && [[ "${name}" != *"${FILTER}"* ]]; then
    return 0
  fi
  CASE_FAILED=0
  ( "${fn}" ); rc=$?
  if [ "${rc}" -eq 125 ]; then
    SKIP_COUNT=$((SKIP_COUNT + 1))
    echo "SKIP: ${name}"
    return 0
  fi
  if [ "${rc}" -eq 0 ]; then
    PASS_COUNT=$((PASS_COUNT + 1))
    echo "PASS: ${name}"
  else
    FAIL_COUNT=$((FAIL_COUNT + 1))
    FAILED+=("${name}")
    echo "FAIL: ${name}" >&2
  fi
}

# --- repo hygiene: tracked scripts keep their executable bit ----------------

case_exec_bits() {
  new_case
  # The web UI merges PRs through GitHub API commits, which cannot record
  # file modes: status.sh, opencode/gh-app.sh and openhands/bin/gh-app-token
  # were all committed at 100644 and broke their make rules on fresh clones.
  # Rules: every tracked script (first line is a shebang) must agree with
  # the worktree — executable in git iff executable on disk; scripts
  # outside test/ and eval/ may be invoked directly (make rules and
  # setup.sh run scripts straight from the repo) and must be tracked
  # 100755. 25 tracked scripts today; the floor catches
  # a silently broken discovery rather than passing vacuously.
  local f first mode ux gx found=0
  while IFS= read -r f; do
    [ -n "${f}" ] || continue
    IFS= read -r first < "${ROOT}/${f}" || true
    case "${first}" in '#!'*) ;; *) continue ;; esac
    found=$((found + 1))
    mode="$(git -C "${ROOT}" ls-files -s -- "${f}" | awk '{print $1}')"
    if [ -z "${mode}" ]; then
      echo "  FAIL: ${f}: shebang script is not tracked by git" >&2
      CASE_FAILED=1
      continue
    fi
    ux=0; [ -x "${ROOT}/${f}" ] && ux=1
    gx=0; [ "${mode}" = "100755" ] && gx=1
    if [ "${ux}" -ne "${gx}" ]; then
      if [ "${ux}" -eq 1 ]; then
        echo "  FAIL: ${f}: +x on disk but git tracks ${mode} — the next PR strips it again (git add the file)" >&2
      else
        echo "  FAIL: ${f}: git tracks ${mode} but the file lost +x on disk — chmod +x" >&2
      fi
      CASE_FAILED=1
    fi
    case "${f}" in
      test/*|eval/*) ;;
      *)
        if [ "${gx}" -eq 0 ]; then
          echo "  FAIL: ${f}: tracked ${mode} — scripts outside test/ and eval/ are invoked directly and must be 100755" >&2
          CASE_FAILED=1
        fi
        ;;
    esac
  done < <(git -C "${ROOT}" grep -I -l -- '^#!')
  if [ "${found}" -lt 20 ]; then
    echo "  FAIL: exec-bit scan found only ${found} tracked scripts — discovery looks broken" >&2
    CASE_FAILED=1
  fi
  finish_case
}

# --- queue-drain.sh cases -------------------------------------------------

case_queue_drain_empty() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "empty queue exits 0"
  check_contains "${CASE_HOME}/out.log" "queue empty" "reports the empty queue"
  check_not_contains "${STUB_LOG}" "opencode run" "no agent session on an empty queue"
  check_not_contains "${STUB_LOG}" "issue edit" "no claim on an empty queue"
  finish_case
}

case_queue_drain_snapshot() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  local snapdir="${CASE_HOME}/tmpdir/opencode/queue-drain"
  mkdir -p "${snapdir}"
  # BASH_ENV is sourced at startup by the parent run and again by the
  # exec-ed snapshot child; the child sees QUEUE_DRAIN_SNAPSHOT=1, the
  # parent sees it unset — so the log line proves the exec happened.
  cat > "${CASE_HOME}/bashenv" <<BE_EOF
printf 'snap=%s\n' "\${QUEUE_DRAIN_SNAPSHOT-unset}" >> "${CASE_HOME}/snap.log"
BE_EOF
  TMPDIR="${CASE_HOME}/tmpdir" BASH_ENV="${CASE_HOME}/bashenv" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "snapshotted run exits 0"
  check_contains "${CASE_HOME}/out.log" "queue empty" "snapshotted run reports the empty queue"
  check_contains "${CASE_HOME}/snap.log" "snap=unset" "BASH_ENV probe fired in the pre-exec parent"
  check_contains "${CASE_HOME}/snap.log" "snap=1" "the drainer exec-ed a snapshot copy"
  ls "${snapdir}" > "${CASE_HOME}/ls.log" 2>/dev/null
  check_not_contains "${CASE_HOME}/ls.log" "queue-drain." "snapshot removed on exit"
  TMPDIR="${CASE_HOME}/tmpdir" BASH_ENV="${CASE_HOME}/bashenv" \
    bash "${ROOT}/opencode/queue-drain.sh" bogus > "${CASE_HOME}/bogus.log" 2>&1
  local bogus_rc=$?
  check_rc 2 "${bogus_rc}" "unknown subcommand exits 2 in a snapshotted run"
  check_contains "${CASE_HOME}/bogus.log" "usage: ${ROOT}/opencode/queue-drain.sh" "usage names the real script, not the snapshot"
  finish_case
}

case_queue_drain_snapshot_env_inherited() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  local snapdir="${CASE_HOME}/tmpdir/opencode/queue-drain"
  mkdir -p "${snapdir}"
  local script="${ROOT}/opencode/queue-drain.sh"
  # Issue #79: a drainer-child session inherits QUEUE_DRAIN_SNAPSHOT=1;
  # the drainer must not treat the real file as the exec-ed snapshot and
  # rm it on exit — inherited env without the parent's snapshot path
  # re-snapshots instead, and only a byte-exact QUEUE_DRAIN_SNAPSHOT_PATH
  # match counts as the snapshot child.
  TMPDIR="${CASE_HOME}/tmpdir" QUEUE_DRAIN_SNAPSHOT=1 QUEUE_DRAIN_SCRIPT="${script}" \
    bash "${script}" --help > "${CASE_HOME}/inherited.log" 2>&1
  local inherited_rc=$?
  check_rc 0 "${inherited_rc}" "inherited snapshot env exits 0"
  test -f "${script}"
  check_rc 0 "$?" "the original script survives the inherited run"
  cp "${script}" "${CASE_HOME}/repro-copy.sh"
  TMPDIR="${CASE_HOME}/tmpdir" QUEUE_DRAIN_SNAPSHOT=1 \
    bash "${CASE_HOME}/repro-copy.sh" --help \
    > "${CASE_HOME}/repro.log" 2>&1
  local repro_rc=$?
  check_rc 0 "${repro_rc}" "the bare issue #79 repro exits 0"
  test -f "${CASE_HOME}/repro-copy.sh"
  check_rc 0 "$?" "the copy survives the bare repro"
  cp "${script}" "${CASE_HOME}/genuine-snap.sh"
  TMPDIR="${CASE_HOME}/tmpdir" QUEUE_DRAIN_SNAPSHOT=1 \
    QUEUE_DRAIN_SCRIPT="${script}" \
    QUEUE_DRAIN_SNAPSHOT_PATH="${CASE_HOME}/genuine-snap.sh" \
    bash "${CASE_HOME}/genuine-snap.sh" --help \
    > "${CASE_HOME}/genuine.log" 2>&1
  local genuine_rc=$?
  check_rc 0 "${genuine_rc}" "a genuine snapshot-child run exits 0"
  test ! -e "${CASE_HOME}/genuine-snap.sh"
  check_rc 0 "$?" "a genuine snapshot still removes itself on exit"
  ls "${snapdir}" > "${CASE_HOME}/ls.log" 2>/dev/null
  check_not_contains "${CASE_HOME}/ls.log" "queue-drain." "no snapshot leaked from any run"
  finish_case
}

case_queue_drain_happy() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_OLDEST=42 STUB_GH_BODY="Fix the flaky test." STUB_GH_PR_URL="https://github.com/mlhamel/factory/pull/99" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "happy path exits 0"
  check_contains "${STUB_LOG}" "issue edit 42 --repo mlhamel/factory --remove-label agent-ready --add-label agent-working" "claims the issue as agent-working"
  check_contains "${STUB_LOG}" "issue comment 42" "comments the pickup on the issue"
  check_contains "${STUB_LOG}" "opencode run" "launches the agent session"
  check_contains "${STUB_LOG}" "issue #42" "the prompt names the issue"
  check_contains "${STUB_LOG}" "Fix the flaky test." "the prompt carries the issue body"
  check_contains "${STUB_LOG}" "pr list" "verifies a closing PR was opened"
  check_contains "${CASE_HOME}/out.log" "issue #42 done: https://github.com/mlhamel/factory/pull/99" "reports the PR"
  check_not_contains "${STUB_LOG}" "--repo mlhamel/factory --remove-label agent-working --add-label needs-human" "no block on the happy path"
  ls "${CASE_HOME}/logs" > "${CASE_HOME}/ls.log" 2>/dev/null
  check_contains "${CASE_HOME}/ls.log" "issue-42-" "one log file per drained issue"
  finish_case
}

case_queue_drain_prompt_checkboxes() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_OLDEST=42 STUB_GH_BODY="Acceptance criteria: - [ ] works" STUB_GH_PR_URL="https://github.com/mlhamel/factory/pull/102" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "checkbox-prompt run exits 0"
  check_contains "${STUB_LOG}" "gh-app-token gh issue view 42 --json body" "the prompt names how to fetch the issue body via the App helper"
  check_contains "${STUB_LOG}" "gh-app-token gh issue edit 42 --body" "the prompt names how to write the body back via the App helper"
  check_contains "${STUB_LOG}" "implemented AND verified, check its box" "the prompt tells the agent to check boxes as it verifies each criterion"
  check_contains "${STUB_LOG}" "Never check a box speculatively" "the prompt guards against speculative or unverified checks"
  check_contains "${STUB_LOG}" "preserving everything else byte-for-byte" "the prompt requires byte-preserving body edits"
  finish_case
}

case_queue_drain_prompt_summary() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_OLDEST=42 STUB_GH_BODY="Acceptance criteria: - [ ] works" STUB_GH_PR_URL="https://github.com/mlhamel/factory/pull/103" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "summary-prompt run exits 0"
  check_contains "${STUB_LOG}" "post ONE comment on issue #42 with the PR URL and a short summary of what you did" "the prompt tells the agent to post one summary comment with the PR URL"
  check_contains "${STUB_LOG}" "what changed per acceptance criterion (name the checkboxes you checked)" "the summary covers what changed per criterion, tied to the checkboxes"
  check_contains "${STUB_LOG}" "the main files touched, the key decisions and trade-offs made along the way" "the summary covers files touched and key decisions"
  check_contains "${STUB_LOG}" "how the work was verified (tests run and their results)" "the summary covers verification"
  check_contains "${STUB_LOG}" "known limitations and follow-ups if any" "the summary covers limitations and follow-ups"
  check_contains "${STUB_LOG}" "The summary is a summary, not a dump" "the prompt states the brevity rule"
  check_contains "${STUB_LOG}" "never paste the session log into the comment" "the prompt forbids pasting the session log into the comment"
  finish_case
}

case_queue_drain_prompt_agent_done() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_OLDEST=42 STUB_GH_BODY="Ship the thing." STUB_GH_PR_URL="https://github.com/mlhamel/factory/pull/103" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "agent-done prompt run exits 0"
  check_contains "${STUB_LOG}" "gh-app-token gh issue edit 42 --remove-label agent-working --add-label agent-done" "the prompt names the agent-working -> agent-done swap via the App helper"
  check_contains "${STUB_LOG}" "comment the PR URL on issue #42" "the prompt keeps the PR-URL comment requirement"
  check_contains "${STUB_LOG}" "Apply agent-done only once the PR exists" "the prompt forbids agent-done before the PR exists"
  check_line_order "${STUB_LOG}" "push the branch and open a pull request with Closes #42" "gh-app-token gh issue edit 42 --remove-label agent-working --add-label agent-done" "the swap instruction comes after the PR-open instruction"
  finish_case
}

case_queue_drain_prompt_discovery() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_OLDEST=42 STUB_GH_BODY="Fix the stuck sessions." STUB_GH_PR_URL="https://github.com/mlhamel/factory/pull/104" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "discovery-prompt run exits 0"
  check_contains "${STUB_LOG}" "you discover something out of scope that genuinely deserves attention, you MUST file it as a new GitHub issue" "the prompt mandates filing out-of-scope discoveries as issues"
  check_contains "${STUB_LOG}" "in the same repo with gh-app-token gh issue create --repo mlhamel/factory" "the prompt names the App-helper command and enforces the session's own repo"
  check_contains "${STUB_LOG}" "real bugs (wrong behavior, crashes, data-loss risk), security issues, broken invariants, things that will bite later" "the prompt defines the bar a discovery must meet"
  check_contains "${STUB_LOG}" "style nits, minor refactor ideas, vague \"could be improved\" thoughts" "the prompt excludes style nits and vague improvement thoughts"
  check_contains "${STUB_LOG}" "search the open issues first (gh-app-token gh issue list --repo mlhamel/factory" "the prompt requires searching the open issues before filing"
  check_contains "${STUB_LOG}" "link the existing issue from the summary comment instead of creating a duplicate" "existing coverage is linked, not duplicated"
  check_contains "${STUB_LOG}" "If in doubt whether it meets the bar, mention it in the summary comment on issue #42 (see #77) instead of creating an issue" "in-doubt findings go to the summary comment, not an issue"
  check_contains "${STUB_LOG}" "file them at wrap-up together with the PR and the summary, so the main task keeps the focus" "discoveries are filed at wrap-up, keeping the main task in focus"
  check_contains "${STUB_LOG}" "agent-task template (Context, Task, Acceptance criteria, Constraints, Out of scope)" "the discovery issue follows the agent-task template"
  check_contains "${STUB_LOG}" "the context (what was found, where, how to reproduce), the impact, and a concrete suggestion" "the discovery issue carries repro context, impact, and a suggestion"
  check_contains "${STUB_LOG}" "Create it WITHOUT labels — triage owns labels" "discovery issues are created unlabeled for triage"
  finish_case
}

case_queue_drain_prompt_question() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_OLDEST=42 STUB_GH_BODY="Ship the thing." \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "question-prompt run exits 0"
  check_contains "${STUB_LOG}" "Never use the interactive question tool in a session" "the prompt forbids the interactive question tool outright"
  check_contains "${STUB_LOG}" "the run is headless and the attempt is always cancelled" "the prompt explains why the tool cannot work"
  check_contains "${STUB_LOG}" "Ask a question only when the answer materially changes the implementation and cannot be reasonably assumed" "the prompt defines the bar for asking"
  check_contains "${STUB_LOG}" "assume the reasonable default, state the assumption in the summary, and let the review loop (see #91) correct it" "the assume-and-state fallback stays for everything else"
  check_contains "${STUB_LOG}" "post ONE question comment on issue #42 — never one comment per question" "all open questions are batched into one comment"
  check_contains "${STUB_LOG}" "starts with **Question for the human:**" "the question comment carries the marker"
  check_contains "${STUB_LOG}" "numbers the open questions" "the question comment numbers its questions"
  check_contains "${STUB_LOG}" "options (A/B, with what each implies) when there are any" "the question comment carries the options"
  check_contains "${STUB_LOG}" "states what you will do once answered" "the question comment carries the next step"
  check_contains "${STUB_LOG}" "push your dated topic branch first (the WIP is not lost), then post ONE question comment on issue #42" "the WIP branch is pushed before the question goes out"
  check_contains "${STUB_LOG}" "references the pushed branch. Then relabel: gh-app-token gh issue edit 42 --remove-label agent-working --add-label needs-human" "the comment references the branch, then the needs-human relabel follows"
  check_contains "${STUB_LOG}" "Do not loop on the answer, do not merge, do not open a pull request for unfinished work" "the prompt stops the agent after asking"
  finish_case
}

case_queue_drain_oldest_first() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_OLDEST=3 STUB_GH_PR_URL="https://github.com/mlhamel/factory/pull/100" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "oldest-first run exits 0"
  check_contains "${STUB_LOG}" "sort_by(.createdAt)" "asks gh for the oldest issue first"
  check_contains "${STUB_LOG}" "issue #3" "drains the oldest issue"
  finish_case
}

case_queue_drain_rebase_clean() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  local repo="${QUEUE_DRAIN_REPO_DIR}" tip=""
  # the agent cut a branch off an older master; its PR waits for review
  git -C "${repo}" checkout -qb agent/issue-7
  printf 'agent\n' > "${repo}/work.txt"
  git -C "${repo}" add work.txt
  git -C "${repo}" commit -qm "agent work"
  tip="$(git -C "${repo}" rev-parse HEAD)"
  git -C "${repo}" push -q origin HEAD:refs/heads/agent/issue-7
  git -C "${repo}" checkout -q master
  # master moves on while the PR waits
  printf 'master\n' > "${repo}/file.txt"
  git -C "${repo}" commit -qam "master moves"
  git -C "${repo}" push -q origin master
  STUB_GH_QUEUE_PRS=$'7\tagent/issue-7\tShip the thing. Closes #7' STUB_GH_DONE_ISSUES='7' \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "clean rebase run exits 0"
  git --git-dir="${CASE_HOME}/origin.git" merge-base --is-ancestor refs/heads/master refs/heads/agent/issue-7
  check_rc 0 $? "the open PR branch contains the latest master"
  [ "$(git --git-dir="${CASE_HOME}/origin.git" rev-parse refs/heads/agent/issue-7)" != "${tip}" ]
  check_rc 0 $? "the branch was rewritten, not left stale"
  [ "$(git --git-dir="${CASE_HOME}/origin.git" show refs/heads/agent/issue-7:work.txt)" = "agent" ]
  check_rc 0 $? "the agent's own work survives the rebase"
  check_contains "${CASE_HOME}/out.log" "PR #7 rebased onto the latest master and pushed with --force-with-lease" "the pass reports the clean rebase"
  finish_case
}

case_queue_drain_rebase_conflict() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  local repo="${QUEUE_DRAIN_REPO_DIR}" tip=""
  # the agent edited the same line master edits: the rebase conflicts
  git -C "${repo}" checkout -qb agent/issue-4
  printf 'agent\n' > "${repo}/file.txt"
  git -C "${repo}" commit -qam "agent edits the line"
  git -C "${repo}" push -q origin HEAD:refs/heads/agent/issue-4
  tip="$(git --git-dir="${CASE_HOME}/origin.git" rev-parse refs/heads/agent/issue-4)"
  git -C "${repo}" checkout -q master
  printf 'master\n' > "${repo}/file.txt"
  git -C "${repo}" commit -qam "master edits the same line"
  git -C "${repo}" push -q origin master
  STUB_GH_QUEUE_PRS=$'11\tagent/issue-4\tShip the thing. Closes #4' STUB_GH_DONE_ISSUES='4' \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a conflicting rebase never fails the pass"
  [ "$(git --git-dir="${CASE_HOME}/origin.git" rev-parse refs/heads/agent/issue-4)" = "${tip}" ]
  check_rc 0 $? "the conflicted branch is left untouched"
  check_contains "${CASE_HOME}/out.log" "conflicts rebasing PR #11 (agent/issue-4) — handing issue #4 to needs-human: file.txt" "the conflict log names the PR, the issue and the file"
  check_contains "${STUB_LOG}" "gh-app-token gh issue comment 4" "the issue comment reports the conflict"
  check_contains "${STUB_LOG}" "hit conflicts in: file.txt" "the comments name the conflicting files"
  check_contains "${STUB_LOG}" "gh-app-token gh pr comment 11" "the PR comment reports the conflict"
  check_contains "${STUB_LOG}" "gh-app-token gh issue edit 4 --repo mlhamel/factory --remove-label agent-done --add-label needs-human" "the issue is relabeled agent-done -> needs-human"
  finish_case
}

case_queue_drain_rebase_skip() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  local repo="${QUEUE_DRAIN_REPO_DIR}" rogue="" linked=""
  # two PRs wait: one linked to an issue still agent-working, one that
  # links no issue at all
  git -C "${repo}" checkout -qb agent/rogue
  printf 'rogue\n' > "${repo}/rogue.txt"
  git -C "${repo}" add rogue.txt
  git -C "${repo}" commit -qm "rogue work"
  rogue="$(git -C "${repo}" rev-parse HEAD)"
  git -C "${repo}" push -q origin HEAD:refs/heads/agent/rogue
  git -C "${repo}" checkout -q master
  git -C "${repo}" checkout -qb agent/issue-8
  printf 'eight\n' > "${repo}/eight.txt"
  git -C "${repo}" add eight.txt
  git -C "${repo}" commit -qm "eight work"
  linked="$(git -C "${repo}" rev-parse HEAD)"
  git -C "${repo}" push -q origin HEAD:refs/heads/agent/issue-8
  git -C "${repo}" checkout -q master
  printf 'master\n' > "${repo}/file.txt"
  git -C "${repo}" commit -qam "master moves"
  git -C "${repo}" push -q origin master
  STUB_GH_QUEUE_PRS=$'12\tagent/rogue\tNo link here\n13\tagent/issue-8\tShip it. Closes #8' STUB_GH_DONE_ISSUES='' \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "skip run exits 0"
  check_contains "${CASE_HOME}/out.log" "PR #12 does not close an issue with Closes #N — skipping" "a PR with no Closes #N link is skipped"
  check_contains "${CASE_HOME}/out.log" "PR #13 issue #8 is not agent-done — skipping" "a PR whose issue is not agent-done is skipped"
  [ "$(git --git-dir="${CASE_HOME}/origin.git" rev-parse refs/heads/agent/rogue)" = "${rogue}" ]
  check_rc 0 $? "the unlinked branch is untouched"
  [ "$(git --git-dir="${CASE_HOME}/origin.git" rev-parse refs/heads/agent/issue-8)" = "${linked}" ]
  check_rc 0 $? "the agent-working branch is untouched"
  check_not_contains "${CASE_HOME}/out.log" "rebased onto the latest master" "nothing was rebased"
  finish_case
}

case_queue_drain_prompt_rebase() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_OLDEST=42 STUB_GH_BODY="Ship the thing." STUB_GH_PR_URL="https://github.com/mlhamel/factory/pull/105" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "rebase-prompt run exits 0"
  check_contains "${STUB_LOG}" "fetch origin and rebase your dated topic branch onto the latest master" "the prompt tells the agent to rebase before opening the PR"
  check_contains "${STUB_LOG}" "re-run the tests on the rebased branch" "the prompt re-runs the tests after the rebase"
  check_contains "${STUB_LOG}" "Resolve trivial conflicts yourself" "the prompt lets the agent keep trivial conflicts"
  check_contains "${STUB_LOG}" "label the issue needs-human, report what conflicts, and stop" "non-trivial conflicts go needs-human"
  check_contains "${STUB_LOG}" "The only sanctioned force push is --force-with-lease" "the prompt names the sanctioned force push"
  check_contains "${STUB_LOG}" "never a plain --force" "the prompt still bans plain --force"
  check_line_order "${STUB_LOG}" "rebase your dated topic branch onto the latest master" "push the branch and open a pull request with Closes #42" "the rebase rule comes before the PR-open rule"
  finish_case
}

case_queue_drain_agent_fails() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_OLDEST=7 STUB_OPENCODE_RUN_RC=1 \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a failed session still exits 0 (the issue carries the failure)"
  check_contains "${STUB_LOG}" "issue edit 7 --repo mlhamel/factory --remove-label agent-working --add-label needs-human" "blocks the issue"
  check_contains "${STUB_LOG}" "exited 1" "the block comment names the exit code"
  check_not_contains "${CASE_HOME}/out.log" "done:" "no done on failure"
  finish_case
}

case_queue_drain_artifact_happy() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_OLDEST=5 STUB_GH_PR_URL=https://github.com/mlhamel/factory/pull/505 \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$? stamp=""
  check_rc 0 "${rc}" "a successful session exits 0"
  check_contains "${STUB_LOG}" "issue artifact create 5 --repo mlhamel/factory --body-file" "attaches the session log as an issue artifact"
  stamp="$(grep -o 'issue-5-[0-9]\{8\}-[0-9]\{6\}\.log' "${CASE_HOME}/out.log" | head -n 1)"
  stamp="${stamp#issue-5-}"
  stamp="${stamp%.log}"
  if [ -z "${stamp}" ]; then
    echo "  FAIL: the session log filename was not reported by the drain" >&2
    CASE_FAILED=1
  fi
  check_contains "${STUB_LOG}" "--name Agent session log ${stamp}" "the artifact name carries the log file's stamp"
  check_contains "${STUB_LOG}" "--body-file ${CASE_HOME}/logs/issue-5-${stamp}.log" "the uploaded artifact is the session log file"
  check_contains "${CASE_HOME}/out.log" "session log attached as artifact" "reports the upload on success"
  check_contains "${CASE_HOME}/out.log" "done:" "the pass still reports done"
  finish_case
}

case_queue_drain_artifact_failed_session() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_OLDEST=7 STUB_OPENCODE_RUN_RC=1 \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a failed session still exits 0"
  check_contains "${STUB_LOG}" "issue artifact create 7 --repo mlhamel/factory" "a failed session still gets its log attached"
  check_contains "${STUB_LOG}" "issue edit 7 --repo mlhamel/factory --remove-label agent-working --add-label needs-human" "the failed session still blocks the issue"
  check_not_contains "${CASE_HOME}/out.log" "WARNING" "no upload warning on a successful upload"
  finish_case
}

case_queue_drain_artifact_upload_fails() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_OLDEST=7 STUB_GH_PR_URL=https://github.com/mlhamel/factory/pull/707 STUB_GH_ARTIFACT_RC=1 \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "an artifact upload failure never fails the pass"
  check_contains "${CASE_HOME}/out.log" "WARNING could not attach the session log" "the failed upload only warns on the journal"
  check_contains "${CASE_HOME}/out.log" "done:" "the pass still reports done after a failed upload"
  check_not_contains "${STUB_LOG}" "--repo mlhamel/factory --remove-label agent-working --add-label needs-human" "the issue is not blocked over a failed upload"
  finish_case
}

case_queue_drain_gh_too_old() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_VERSION=2.85.0 \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "an old gh refuses to run"
  check_contains "${CASE_HOME}/out.log" "gh >= 2.103.0" "the refusal names the minimum gh version"
  check_not_contains "${STUB_LOG}" "opencode run" "no session starts on an old gh"
  check_not_contains "${STUB_LOG}" "issue edit" "no issue is touched on an old gh"
  finish_case
}

case_queue_drain_timeout() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  QUEUE_DRAIN_TIMEOUT_SECONDS=1 STUB_GH_OLDEST=9 STUB_OPENCODE_RUN_SLEEP=5 \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a timed-out session still exits 0 (the issue carries the failure)"
  check_contains "${STUB_LOG}" "timed out after 1s" "the block comment names the timeout"
  check_contains "${STUB_LOG}" "issue edit 9 --repo mlhamel/factory --remove-label agent-working --add-label needs-human" "blocks the issue on timeout"
  finish_case
}

case_queue_drain_no_pr() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_OLDEST=11 \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a session without a PR still exits 0 (the issue carries the failure)"
  check_contains "${STUB_LOG}" "issue edit 11 --repo mlhamel/factory --remove-label agent-working --add-label needs-human" "blocks the issue when no PR was opened"
  check_contains "${STUB_LOG}" "no open PR with Closes #11" "the block comment names the missing PR"
  check_not_contains "${CASE_HOME}/out.log" "done:" "no done without a PR"
  finish_case
}

case_queue_drain_empty_body() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_OLDEST=5 STUB_GH_BODY="" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "an empty body exits 0 (the issue carries the failure)"
  check_contains "${STUB_LOG}" "issue edit 5 --repo mlhamel/factory --remove-label agent-working --add-label needs-human" "blocks the issue with an empty body"
  check_not_contains "${STUB_LOG}" "opencode run" "no session for an empty body"
  finish_case
}

case_queue_drain_lock() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  exec 9>"${CASE_HOME}/drain.lock"
  flock -n 9
  STUB_GH_OLDEST=42 bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  exec 9>&-
  check_rc 0 "${rc}" "a held lock exits 0 (skip, not failure)"
  check_contains "${CASE_HOME}/out.log" "another drain is running" "reports the lock"
  check_not_contains "${STUB_LOG}" "gh-app-token" "no gh calls under a held lock"
  finish_case
}

case_queue_drain_dirty_tree() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  printf 'dirty\n' >> "${QUEUE_DRAIN_REPO_DIR}/file.txt"
  STUB_GH_OLDEST=42 bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a dirty tree exits 0 (skip, not failure)"
  check_contains "${CASE_HOME}/out.log" "working tree is dirty" "reports the dirty tree"
  check_not_contains "${STUB_LOG}" "gh-app-token" "no gh calls on a dirty tree"
  finish_case
}

case_queue_drain_install() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  stub_systemctl
  bash "${ROOT}/opencode/queue-drain.sh" install > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "install exits 0"
  check_contains "${CASE_HOME}/.config/systemd/user/opencode-queue-drain.service" "${ROOT}/opencode/queue-drain.sh run" "service unit points at the repo script"
  check_contains "${CASE_HOME}/.config/systemd/user/opencode-queue-drain.timer" "OnCalendar=*:0/15" "timer ticks every 15 minutes"
  check_not_contains "${CASE_HOME}/.config/systemd/user/opencode-queue-drain.service" "@FACTORY_ROOT@" "no unexpanded template marker in the service"
  check_not_contains "${CASE_HOME}/.config/systemd/user/opencode-queue-drain.timer" "@FACTORY_ROOT@" "no unexpanded template marker in the timer"
  check_contains "${STUB_LOG}" "systemctl --user daemon-reload" "reloads systemd"
  check_contains "${STUB_LOG}" "systemctl --user enable --now opencode-queue-drain.timer" "enables the timer"
  finish_case
}

case_queue_drain_install_no_helper() {
  new_case
  stub_opencode
  stub_gh
  stub_systemctl
  bash "${ROOT}/opencode/queue-drain.sh" install > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "install without the App helper fails"
  check_contains "${CASE_HOME}/out.log" "make gh-app-install" "points at gh-app-install"
  finish_case
}

case_queue_drain_status() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  stub_systemctl
  bash "${ROOT}/opencode/queue-drain.sh" install > /dev/null 2>&1
  STUB_GH_COUNT_READY=2 STUB_GH_COUNT_WORKING=1 STUB_GH_COUNT_BLOCKED=0 \
    bash "${ROOT}/opencode/queue-drain.sh" status > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 (it is a report, not a gate)"
  check_contains "${CASE_HOME}/out.log" "timer active" "reports the timer"
  check_contains "${CASE_HOME}/out.log" "2 ready, 1 working, 0 blocked" "reports the queue counts"
  check_contains "${CASE_HOME}/out.log" "running (a pass every 15 minutes)" "an active timer is running"
  finish_case
}

case_queue_drain_status_not_installed() {
  new_case
  stub_systemctl
  bash "${ROOT}/opencode/queue-drain.sh" status > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 when not installed"
  check_contains "${CASE_HOME}/out.log" "not installed" "reports the missing install"
  finish_case
}

case_queue_drain_uninstall() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  stub_systemctl
  bash "${ROOT}/opencode/queue-drain.sh" install > /dev/null 2>&1
  bash "${ROOT}/opencode/queue-drain.sh" uninstall > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "uninstall exits 0"
  check_contains "${STUB_LOG}" "systemctl --user disable --now opencode-queue-drain.timer" "disables the timer"
  if [ -e "${CASE_HOME}/.config/systemd/user/opencode-queue-drain.service" ] || [ -e "${CASE_HOME}/.config/systemd/user/opencode-queue-drain.timer" ]; then
    echo "  FAIL: uninstall leaves a unit file behind" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_queue_drain_help() {
  new_case
  bash "${ROOT}/opencode/queue-drain.sh" --help > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "--help exits 0"
  check_contains "${CASE_HOME}/out.log" "queue-drain.sh" "help names the script"
  check_contains "${CASE_HOME}/out.log" "install" "help lists install"
  finish_case
}

case_queue_drain_invalid_args() {
  new_case
  bash "${ROOT}/opencode/queue-drain.sh" bogus > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "unknown command exits non-zero"
  check_contains "${CASE_HOME}/out.log" "usage:" "unknown command prints usage"
  finish_case
}

case_queue_drain_list() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  export STUB_GH_ROW_WORKING="#12 Fix the banner"
  export STUB_GH_ROW_DONE="#7 Ship the docs"
  export STUB_GH_ROW_BROKEN="#5 Stuck on flaky tests"
  export STUB_GH_PR_ALL=$'https://github.com/mlhamel/factory/pull/99\nMERGED\n2026-11-29T10:00:00Z\n2026-11-30T08:00:00Z'
  export STUB_GH_API_TIME="2026-11-29T12:30:00Z"
  mkdir -p "${QUEUE_DRAIN_LOG_DIR}"
  printf 'log 12 earlier\n' > "${QUEUE_DRAIN_LOG_DIR}/issue-12-20261130-091500.log"
  printf 'log 12 latest\n' > "${QUEUE_DRAIN_LOG_DIR}/issue-12-20261130-110000.log"
  printf 'log 7\n' > "${QUEUE_DRAIN_LOG_DIR}/issue-7-20261129-080000.log"
  bash "${ROOT}/opencode/queue-drain.sh" list > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "list exits 0"
  check_contains "${CASE_HOME}/out.log" "queue-drain list (mlhamel/factory)" "list names the repo"
  check_contains "${CASE_HOME}/out.log" "agent-working (1)" "working section header"
  check_contains "${CASE_HOME}/out.log" "  #12 Fix the banner" "working issue row"
  check_contains "${CASE_HOME}/out.log" "🔄 since 2026-11-30 11:00 · log ${QUEUE_DRAIN_LOG_DIR}/issue-12-20261130-110000.log" "working row uses the newest log"
  check_contains "${CASE_HOME}/out.log" "agent-done (1)" "done section header"
  check_contains "${CASE_HOME}/out.log" "  #7 Ship the docs" "done issue row"
  check_contains "${CASE_HOME}/out.log" "✅ since 2026-11-29 08:00 · done 2026-11-29 10:00 · log ${QUEUE_DRAIN_LOG_DIR}/issue-7-20261129-080000.log" "done row uses the PR time"
  check_contains "${CASE_HOME}/out.log" "needs-human (1)" "broken section header"
  check_contains "${CASE_HOME}/out.log" "  #5 Stuck on flaky tests" "broken issue row"
  check_contains "${CASE_HOME}/out.log" "❌ since unknown · broken 2026-11-29 12:30 · log -" "broken row falls back to the timeline"
  finish_case
}

case_queue_drain_list_empty() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  bash "${ROOT}/opencode/queue-drain.sh" list > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "list exits 0 on an empty board"
  check_contains "${CASE_HOME}/out.log" "agent-working (0)" "working header shows the count"
  check_contains "${CASE_HOME}/out.log" "agent-done (0)" "done header shows the count"
  check_contains "${CASE_HOME}/out.log" "needs-human (0)" "broken header shows the count"
  check_contains "${CASE_HOME}/out.log" "  none" "empty sections say none"
  finish_case
}

case_queue_drain_logs_latest() {
  new_case
  drain_env
  mkdir -p "${QUEUE_DRAIN_LOG_DIR}"
  printf 'log 12\n' > "${QUEUE_DRAIN_LOG_DIR}/issue-12-20261130-091500.log"
  printf 'log 13\n' > "${QUEUE_DRAIN_LOG_DIR}/issue-13-20261130-120000.log"
  timeout 2 bash "${ROOT}/opencode/queue-drain.sh" logs > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 124 "${rc}" "logs tails until the timeout"
  check_contains "${CASE_HOME}/out.log" "queue-drain: tailing ${QUEUE_DRAIN_LOG_DIR}/issue-13-20261130-120000.log (Ctrl-C to stop)" "logs picks the newest stamp across issues"
  check_contains "${CASE_HOME}/out.log" "log 13" "the newest log is tailed"
  check_not_contains "${CASE_HOME}/out.log" "log 12" "the older log is not tailed"
  finish_case
}

case_queue_drain_logs_issue() {
  new_case
  drain_env
  mkdir -p "${QUEUE_DRAIN_LOG_DIR}"
  printf 'log 12 later\n' > "${QUEUE_DRAIN_LOG_DIR}/issue-12-20261130-110000.log"
  printf 'log 13\n' > "${QUEUE_DRAIN_LOG_DIR}/issue-13-20261130-120000.log"
  printf 'log 12 earlier\n' > "${QUEUE_DRAIN_LOG_DIR}/issue-12-20261130-091500.log"
  timeout 2 bash "${ROOT}/opencode/queue-drain.sh" logs 12 > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 124 "${rc}" "logs N tails until the timeout"
  check_contains "${CASE_HOME}/out.log" "tailing ${QUEUE_DRAIN_LOG_DIR}/issue-12-20261130-110000.log" "logs N picks the newest log of that issue"
  check_contains "${CASE_HOME}/out.log" "log 12 later" "the per-issue log is tailed"
  check_not_contains "${CASE_HOME}/out.log" "log 13" "other issues are ignored"
  finish_case
}

case_queue_drain_logs_missing() {
  new_case
  drain_env
  bash "${ROOT}/opencode/queue-drain.sh" logs 42 > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "logs N exits non-zero without a log"
  check_contains "${CASE_HOME}/out.log" "queue-drain: no log file for issue #42" "the no-log message is exact"
  bash "${ROOT}/opencode/queue-drain.sh" logs abc > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "logs N rejects non-numeric N"
  check_contains "${CASE_HOME}/out.log" "must be numeric" "non-numeric N is named"
  finish_case
}

case_queue_drain_show() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  export STUB_GH_VIEW_ROW=$'Fix the banner\nOPEN\nagent-working, needs-human'
  export STUB_GH_API_TIME="2026-11-30T09:15:00Z"
  mkdir -p "${QUEUE_DRAIN_LOG_DIR}"
  printf 'line-%s\n' $(seq 1 20) > "${QUEUE_DRAIN_LOG_DIR}/issue-12-20261130-091500.log"
  bash "${ROOT}/opencode/queue-drain.sh" show 12 > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "show exits 0"
  check_contains "${CASE_HOME}/out.log" "queue-drain show #12 (mlhamel/factory)" "show names the repo"
  check_contains "${CASE_HOME}/out.log" "#12 Fix the banner (OPEN)" "show prints the title and state"
  check_contains "${CASE_HOME}/out.log" "labels: agent-working, needs-human" "show prints the labels"
  check_not_contains "${CASE_HOME}/out.log" "pr:" "no line for a missing PR"
  check_contains "${CASE_HOME}/out.log" "working since: 2026-11-30 09:15" "show prints the working time"
  check_contains "${CASE_HOME}/out.log" "broken since: 2026-11-30 09:15" "show prints the broken time"
  check_contains "${CASE_HOME}/out.log" "log: ${QUEUE_DRAIN_LOG_DIR}/issue-12-20261130-091500.log (20 lines)" "show prints the log line count"
  check_contains "${CASE_HOME}/out.log" "  line-6" "the tail starts 15 lines back"
  check_not_contains "${CASE_HOME}/out.log" "line-5" "older lines are omitted"
  finish_case
}

case_queue_drain_show_missing() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  export STUB_GH_VIEW_RC=1
  bash "${ROOT}/opencode/queue-drain.sh" show 42 > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "show exits non-zero on a missing issue"
  check_contains "${CASE_HOME}/out.log" "queue-drain: issue #42 not found in mlhamel/factory" "the not-found message is exact"
  finish_case
}

case_queue_drain_show_no_log() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  export STUB_GH_VIEW_ROW=$'Fix the banner\nOPEN\nagent-working'
  bash "${ROOT}/opencode/queue-drain.sh" show 12 > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "show exits 0 without a log"
  check_contains "${CASE_HOME}/out.log" "log: none yet" "the no-log line is printed"
  check_not_contains "${CASE_HOME}/out.log" "broken since" "no broken time for a working issue"
  finish_case
}

case_queue_drain_clean_dry_run() {
  new_case
  stub_gh
  stub_gh_app_token
  stub_pgrep
  drain_env
  reap_log 7 '3 hours ago'
  STUB_GH_COUNT_WORKING=7 \
    bash "${ROOT}/opencode/queue-drain.sh" clean > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a clean dry-run exits 0"
  check_contains "${CASE_HOME}/out.log" "reap: issue #7 is stuck (quiet since" "the dry-run lists the stuck claim"
  check_contains "${CASE_HOME}/out.log" "--apply would relabel it needs-human and comment the reap" "the dry-run names the --apply action"
  check_not_contains "${STUB_LOG}" "issue edit 7" "a dry run never relabels"
  check_not_contains "${STUB_LOG}" "issue comment 7" "a dry run never comments"
  finish_case
}

case_queue_drain_clean_apply() {
  new_case
  stub_gh
  stub_gh_app_token
  stub_pgrep
  drain_env
  reap_log 7 '3 hours ago'
  STUB_GH_COUNT_WORKING=7 \
    bash "${ROOT}/opencode/queue-drain.sh" clean --apply > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "clean --apply exits 0"
  check_contains "${STUB_LOG}" "issue edit 7 --repo mlhamel/factory --remove-label agent-working --add-label needs-human" "apply relabels the stuck claim needs-human"
  check_contains "${STUB_LOG}" "issue comment 7 --repo mlhamel/factory --body Queue drainer reap: session gone" "apply comments the reap evidence"
  check_line_order "${STUB_LOG}" "issue edit 7" "issue comment 7" "the reap comment follows the relabel"
  check_contains "${CASE_HOME}/out.log" "reap: issue #7 relabeled needs-human" "apply reports the reap"
  finish_case
}

case_queue_drain_reap_auto() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  stub_pgrep
  drain_env
  reap_log 7 '3 hours ago'
  STUB_GH_COUNT_WORKING=7 \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a pass that reaps a stuck claim exits 0"
  check_contains "${STUB_LOG}" "issue edit 7 --repo mlhamel/factory --remove-label agent-working --add-label needs-human" "the pass reaps the stuck claim"
  check_contains "${STUB_LOG}" "issue comment 7 --repo mlhamel/factory --body Queue drainer reap: session gone" "the pass comments the reap"
  check_contains "${CASE_HOME}/out.log" "reap: issue #7 relabeled needs-human" "the pass reports the reap"
  check_contains "${CASE_HOME}/out.log" "queue empty" "the pass still drains after reaping"
  finish_case
}

case_queue_drain_reap_live_session() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  stub_pgrep
  drain_env
  reap_log 7 '3 hours ago'
  STUB_GH_COUNT_WORKING=7 STUB_PGREP_RC=0 \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a pass with a live session exits 0"
  check_contains "${STUB_LOG}" "issue #7([^0-9]|\$)" "the probe bounds the issue number to digit boundaries"
  check_contains "${CASE_HOME}/out.log" "reap: issue #7 has a live session — leaving it alone" "a live claim is left alone"
  check_not_contains "${STUB_LOG}" "issue edit 7" "a live claim is never relabeled"
  check_not_contains "${STUB_LOG}" "issue comment 7" "a live claim is never commented"
  finish_case
}

case_queue_drain_reap_fresh_log() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  stub_pgrep
  drain_env
  reap_log 7 '1 minute ago'
  STUB_GH_COUNT_WORKING=7 \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a pass with a fresh log exits 0"
  check_contains "${CASE_HOME}/out.log" "reap: issue #7 quiet " "the fresh log is reported as quiet"
  check_contains "${CASE_HOME}/out.log" "under the stale threshold) — leaving it alone" "a fresh log stays under the threshold"
  check_not_contains "${STUB_LOG}" "issue edit 7" "a fresh claim is never relabeled"
  finish_case
}

case_queue_drain_reap_threshold_env() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  stub_pgrep
  drain_env
  reap_log 7 '1 hour ago'
  STUB_GH_COUNT_WORKING=7 QUEUE_DRAIN_REAP_STALE_MINUTES=30 \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "an hour-old claim under a 30-minute threshold exits 0"
  check_contains "${STUB_LOG}" "issue edit 7 --repo mlhamel/factory --remove-label agent-working --add-label needs-human" "the env threshold triggers the relabel"
  check_contains "${CASE_HOME}/out.log" "reap: issue #7 relabeled needs-human" "QUEUE_DRAIN_REAP_STALE_MINUTES is honored (the default 120 would leave this claim alone)"
  finish_case
}

case_queue_drain_reap_pgrep_missing() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  reap_log 7 '3 hours ago'
  STUB_GH_COUNT_WORKING=7 QUEUE_DRAIN_PGREP=queue-drain-missing-pgrep \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a pass with pgrep missing still exits 0"
  check_contains "${CASE_HOME}/out.log" "reap: pgrep not found — skipping the stuck-claim check" "a missing pgrep warns"
  check_not_contains "${STUB_LOG}" "issue edit" "a missing pgrep reaps nothing"
  check_contains "${CASE_HOME}/out.log" "queue empty" "the pass continues past the missing pgrep"
  finish_case
}

case_queue_drain_reap_bad_threshold() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  reap_log 7 '3 hours ago'
  STUB_GH_COUNT_WORKING=7 QUEUE_DRAIN_REAP_STALE_MINUTES=soon \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a non-numeric threshold still exits 0"
  check_contains "${CASE_HOME}/out.log" "reap: QUEUE_DRAIN_REAP_STALE_MINUTES is 'soon' — skipping the stuck-claim check" "a bad threshold warns"
  check_not_contains "${STUB_LOG}" "issue edit" "a bad threshold reaps nothing"
  check_contains "${CASE_HOME}/out.log" "queue empty" "the pass continues past the bad threshold"
  finish_case
}

case_queue_drain_reap_no_evidence() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  stub_pgrep
  drain_env
  STUB_GH_COUNT_WORKING=7 \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a pass with no evidence still exits 0"
  check_contains "${STUB_LOG}" "gh-app-token gh issue view 7 --repo mlhamel/factory --json comments" "the claim-comment fallback is consulted without a log"
  check_contains "${STUB_LOG}" "api repos/mlhamel/factory/issues/7/events" "the label-event last resort is consulted without a log or comment"
  check_contains "${CASE_HOME}/out.log" "reap: issue #7 has no session log, no claim comment and no agent-working label event — leaving it alone" "no evidence at all never reaps"
  check_not_contains "${STUB_LOG}" "issue edit 7" "no evidence reaps nothing"
  finish_case
}

case_queue_drain_reap_label_event() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  stub_pgrep
  drain_env
  STUB_GH_COUNT_WORKING=7 \
    STUB_GH_WORKING_LABEL_AGE="$(( $(date +%s) - 10800 ))" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a pass reaping on the label event still exits 0"
  check_line_order "${STUB_LOG}" "issue edit 7" "issue comment 7" "the reap comment follows the relabel"
  check_contains "${STUB_LOG}" "Queue drainer reap: session gone, claim labeled since" "the reap comment names the label event as evidence"
  check_contains "${CASE_HOME}/out.log" "reap: issue #7 relabeled needs-human" "a three-hour-old label event reaps without log or comment"
  check_not_contains "${CASE_HOME}/out.log" "leaving it alone" "the fallback never leaves a stale claim hanging"
  finish_case
}

case_queue_drain_reap_label_event_pages() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  stub_pgrep
  drain_env
  STUB_GH_COUNT_WORKING=7 \
    STUB_GH_WORKING_LABEL_AGE="$(( $(date +%s) - 10000 ))
$(( $(date +%s) - 10 ))
$(( $(date +%s) - 9800 ))" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a pass with a fresh label event on a middle page still exits 0"
  check_contains "${CASE_HOME}/out.log" "reap: issue #7 quiet " "the label-event path is the one consulted"
  check_contains "${CASE_HOME}/out.log" "under the stale threshold" "the label-event max is global, not the last page's max"
  check_not_contains "${STUB_LOG}" "issue edit 7" "a fresh label event on a middle page reaps nothing"
  finish_case
}

case_queue_drain_reap_unresolvable_claim() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  stub_pgrep
  drain_env
  STUB_GH_COUNT_WORKING=7 STUB_GH_CLAIM_AGE=banana \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "an unresolvable claim age still exits 0"
  check_contains "${CASE_HOME}/out.log" "reap: issue #7's claim age is unresolvable — leaving it alone" "an unresolvable claim age never reaps"
  check_not_contains "${STUB_LOG}" "issue edit 7" "an unresolvable claim age reaps nothing"
  finish_case
}

case_queue_drain_reap_edit_fails() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  stub_pgrep
  drain_env
  reap_log 7 '3 hours ago'
  STUB_GH_COUNT_WORKING=7 STUB_GH_REAP_EDIT_RC=1 \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a failed reap relabel still exits 0"
  check_contains "${STUB_LOG}" "issue edit 7 --repo mlhamel/factory --remove-label agent-working --add-label needs-human" "the failed relabel is attempted"
  check_not_contains "${STUB_LOG}" "issue comment 7" "a failed relabel never comments"
  check_contains "${CASE_HOME}/out.log" "reap: WARNING could not relabel issue #7" "a failed reap warns"
  check_contains "${CASE_HOME}/out.log" "queue empty" "the pass continues past the failed reap"
  finish_case
}

case_queue_drain_reap_nonnumeric() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  stub_pgrep
  drain_env
  reap_log 7 '3 hours ago'
  STUB_GH_COUNT_WORKING="7 banana" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a pass with a non-numeric reference still exits 0"
  check_contains "${CASE_HOME}/out.log" "reap: skipping non-numeric issue reference 'banana' — never reaping blindly" "a non-numeric reference is skipped"
  check_contains "${STUB_LOG}" "issue edit 7 --repo mlhamel/factory --remove-label agent-working --add-label needs-human" "the numeric issue is still reaped"
  finish_case
}

# Review-loop fixtures use the stub's 7-column @tsv rows: timestamp,
# kind, id, author, path, line, body.
review_human_comment=$'2026-12-01T10:00:00Z\treview-comment\t111\talice\tsrc/a.sh\t12\tRename the variable'
review_unclear_comment=$'2026-12-01T11:00:00Z\treview-comment\t333\talice\tsrc/a.sh\t12\tAdd more stuff??'
review_bot_conversation=$'2026-12-01T10:05:00Z\tconversation\t222\tmlhamel-openhands-agent[bot]\t\t0\tThanks for the review!'
review_bot_review=$'2026-12-01T10:06:00Z\treview\t555\tmlhamel-openhands-agent[bot]\t\t0\tChanges look good to me.'
review_escaped_comment=$'2026-12-01T12:00:00Z\treview-comment\t444\tbob\tsrc/b.sh\t5\tFirst line\\nSecond "quoted"'
review_carol_body=$'2026-12-01T12:30:00Z\treview\t445\tcarol\t\t0\tPlease also update the docs.'

case_queue_drain_review_new_comment() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_PR_NUMBERS=99 STUB_GH_REVIEW_COMMENTS="${review_human_comment}" \
    STUB_GH_ISSUE_COMMENTS="${review_bot_conversation}" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a pass with new review input exits 0"
  check_contains "${CASE_HOME}/out.log" "review pass launched a session — skipping new issue pickup until the next pass" "the pass reports the review launch"
  check_contains "${STUB_LOG}" "pulls/99/reviews" "collects review bodies"
  check_contains "${STUB_LOG}" "pulls/99/comments" "collects review thread comments"
  check_contains "${STUB_LOG}" "issues/99/comments" "collects PR conversation comments"
  check_contains "${STUB_LOG}" "opencode run" "launches a review session"
  check_contains "${STUB_LOG}" "review session for pull request #99 in mlhamel/factory" "the prompt names the PR"
  check_contains "${STUB_LOG}" "The checkout is on the PR head branch (agent-42)" "the prompt names the head branch"
  check_contains "${STUB_LOG}" "[2026-12-01T10:00:00Z] review thread comment id=111 by alice (file src/a.sh:12)" "the entry header carries id, author and location"
  check_contains "${STUB_LOG}" "Rename the variable" "the human comment is quoted in the prompt"
  check_not_contains "${STUB_LOG}" "Thanks for the review!" "the bot's own comment is not quoted"
  check_contains "${STUB_LOG}" "pulls/99/comments/<id>/replies" "the prompt carries the reply recipe"
  check_contains "${STUB_LOG}" "Never merge the pull request" "the prompt forbids merging"
  check_contains "${STUB_LOG}" "post ONE summary comment on the PR" "the prompt requires the PR summary"
  check_not_contains "${STUB_LOG}" "remove-label agent-ready" "no new issue is picked in the same pass"
  check_contains "${STUB_LOG}" "issue artifact create 42" "the review log is attached to the closing issue"
  check_contains "${CASE_HOME}/logs/review-state.json" '"99": "2026-12-01T10:00:00Z"' "the watermark advanced at trigger time"
  ls "${CASE_HOME}/logs" > "${CASE_HOME}/ls.log" 2>/dev/null
  check_contains "${CASE_HOME}/ls.log" "issue-42-" "one review log file exists"
  check_contains "${CASE_HOME}/ls.log" "-review.log" "the review log carries the review suffix"
  finish_case
}

case_queue_drain_review_seen_comment() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  mkdir -p "${CASE_HOME}/logs"
  printf '{\n  "99": "2026-12-01T10:00:00Z",\n  "__sentinel__": null\n}\n' \
    > "${CASE_HOME}/logs/review-state.json"
  STUB_GH_PR_NUMBERS=99 STUB_GH_REVIEW_COMMENTS="${review_human_comment}" \
    STUB_GH_ISSUE_COMMENTS="${review_bot_conversation}" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a pass whose review input is already seen exits 0"
  check_not_contains "${STUB_LOG}" "opencode run" "no session for an already-seen comment"
  check_not_contains "${CASE_HOME}/out.log" "new human review input" "the pass sees nothing pending"
  check_contains "${CASE_HOME}/logs/review-state.json" '"99": "2026-12-01T10:00:00Z"' "the watermark is unchanged"
  finish_case
}

case_queue_drain_review_bot_comment() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_PR_NUMBERS=99 STUB_GH_REVIEWS="${review_bot_review}" \
    STUB_GH_ISSUE_COMMENTS="${review_bot_conversation}" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a pass with bot-only review input exits 0"
  check_not_contains "${STUB_LOG}" "opencode run" "no session for bot-authored input"
  check_not_contains "${CASE_HOME}/out.log" "new human review input" "bot input is never human input"
  finish_case
}

case_queue_drain_review_needs_human() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_PR_NUMBERS=99 STUB_GH_REVIEW_COMMENTS="${review_unclear_comment}" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a pass with an unclear comment exits 0"
  check_contains "${STUB_LOG}" "reply in its thread asking for clarification" "the prompt tells the agent to ask for clarification"
  check_contains "${STUB_LOG}" "gh issue edit 42 --repo mlhamel/factory --remove-label agent-done --add-label needs-human" "the prompt carries the needs-human relabel recipe"
  check_contains "${STUB_LOG}" "Do not implement a guess, do not silently scope-creep." "the prompt forbids guessing"
  check_contains "${STUB_LOG}" "Add more stuff??" "the unclear comment is quoted so the agent sees it"
  check_contains "${CASE_HOME}/logs/review-state.json" '"99": "2026-12-01T11:00:00Z"' "the unclear comment still consumes its watermark"
  finish_case
}

case_queue_drain_review_manual() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_PR_NUMBERS=99 STUB_GH_REVIEW_COMMENTS="${review_escaped_comment}" \
    STUB_GH_REVIEWS="${review_carol_body}" \
    bash "${ROOT}/opencode/queue-drain.sh" review 99 > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a manual review with human input exits 0"
  check_contains "${CASE_HOME}/out.log" "manual review of PR #99" "the manual review announces itself"
  check_contains "${STUB_LOG}" "opencode run" "the manual review launches a session"
  check_contains "${STUB_LOG}" "[2026-12-01T12:00:00Z] review thread comment id=444 by bob (file src/b.sh:5)" "the escaped entry renders"
  check_contains "${STUB_LOG}" 'First line' "the escaped newline unescapes in the prompt"
  check_contains "${STUB_LOG}" 'Second "quoted"' "the escaped quotes unescape in the prompt"
  check_contains "${STUB_LOG}" "[2026-12-01T12:30:00Z] review body id=445 by carol" "a review body entry renders as its own kind"
  check_contains "${CASE_HOME}/logs/review-state.json" '"99": "2026-12-01T12:30:00Z"' "the watermark advances to the newest entry after the launch"
  ls "${CASE_HOME}/logs" > "${CASE_HOME}/ls.log" 2>/dev/null
  check_contains "${CASE_HOME}/ls.log" "issue-42-" "the review log is named after the closing issue"
  bash "${ROOT}/opencode/queue-drain.sh" review 99 > "${CASE_HOME}/out2.log" 2>&1
  local rc2=$?
  check_rc 0 "${rc2}" "a manual review with nothing to do exits 0"
  check_contains "${CASE_HOME}/out2.log" "no human review input on PR #99 — nothing to do" "empty input is a clean nothing-to-do"
  bash "${ROOT}/opencode/queue-drain.sh" review 9x > "${CASE_HOME}/out3.log" 2>&1
  local rc3=$?
  check_rc_nonzero "${rc3}" "a non-numeric review target fails"
  check_contains "${CASE_HOME}/out3.log" "expected a PR number" "the failure explains itself"
  bash "${ROOT}/opencode/queue-drain.sh" show 42 > "${CASE_HOME}/show.log" 2>&1
  local rc4=$?
  check_rc 0 "${rc4}" "show for the closing issue exits 0"
  check_contains "${CASE_HOME}/show.log" "-review.log" "show discovers the review log"
  finish_case
}

case_queue_drain_review_unstartable() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_PR_NUMBERS=99 STUB_GH_PR_HEAD=missing-branch \
    STUB_GH_REVIEW_COMMENTS="${review_human_comment}" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a pass whose review launch fails before the session starts exits 0"
  check_contains "${CASE_HOME}/out.log" "checkout of missing-branch failed — skipping PR #99" "the failed checkout is reported"
  check_not_contains "${STUB_LOG}" "opencode run" "no session for a launch that never started"
  check_not_contains "${CASE_HOME}/out.log" "review pass launched a session" "the pass does not claim a session was launched"
  check_empty "${CASE_HOME}/logs/review-state.json" "a launch that fails before the session starts does not advance the watermark"
  finish_case
}

case_queue_drain_review_not_queue_pr() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  STUB_GH_PR_NUMBERS=42 STUB_GH_REVIEW_COMMENTS="${review_human_comment}" \
    bash "${ROOT}/opencode/queue-drain.sh" review 99 > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a manual review of a PR outside the queue exits 0"
  check_contains "${CASE_HOME}/out.log" "warning: PR #99 is not an open queue PR right now" "the manual review warns about a non-queue PR"
  check_contains "${STUB_LOG}" "opencode run" "the manual review still runs"
  check_contains "${CASE_HOME}/logs/review-state.json" '"99": "2026-12-01T10:00:00Z"' "the watermark advances"
  finish_case
}

case_queue_drain_review_advance_fails() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  printf 'x' > "${CASE_HOME}/state-dir-blocked"
  QUEUE_DRAIN_REVIEW_STATE_FILE="${CASE_HOME}/state-dir-blocked/state.json" \
    STUB_GH_PR_NUMBERS=99 STUB_GH_REVIEW_COMMENTS="${review_human_comment}" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a pass whose review watermark write fails exits 0"
  check_contains "${CASE_HOME}/out.log" "could not write the watermark for PR #99" "the failed watermark write is reported"
  check_not_contains "${STUB_LOG}" "opencode run" "no session runs when the watermark write fails"
  check_empty "${CASE_HOME}/state-dir-blocked/state.json" "the state file stays untouched when the write fails"
  finish_case
}

# The pre-existing state file must survive a failed watermark write that
# happens AFTER mkdir succeeds: a read-only state directory makes mktemp
# fail, and the previously written watermark must still be there.
case_queue_drain_review_advance_state_preserved() {
  new_case
  stub_opencode
  stub_gh
  stub_gh_app_token
  drain_env
  mkdir "${CASE_HOME}/state-ro"
  printf '{\n  "99": "2026-11-01T10:00:00Z",\n  "__sentinel__": null\n}\n' \
    > "${CASE_HOME}/state-ro/state.json"
  chmod 555 "${CASE_HOME}/state-ro"
  QUEUE_DRAIN_REVIEW_STATE_FILE="${CASE_HOME}/state-ro/state.json" \
    STUB_GH_PR_NUMBERS=99 STUB_GH_REVIEW_COMMENTS="${review_human_comment}" \
    bash "${ROOT}/opencode/queue-drain.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  chmod u+w "${CASE_HOME}/state-ro"
  check_rc 0 "${rc}" "a pass whose watermark write fails on a read-only dir exits 0"
  check_contains "${CASE_HOME}/out.log" "could not write the watermark for PR #99" "the failed watermark write is reported"
  check_not_contains "${STUB_LOG}" "opencode run" "no session runs when the watermark write fails"
  check_contains "${CASE_HOME}/state-ro/state.json" '"99": "2026-11-01T10:00:00Z"' "the pre-existing watermark survives the failed write"
  check_not_contains "${CASE_HOME}/state-ro/state.json" "2026-12-01T10:00:00Z" "the new timestamp is not written over the old one"
  finish_case
}

case_sync_queue_drain_absent() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_systemctl
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync succeeds when the drainer is not installed"
  check_contains "${CASE_HOME}/out.log" "[queue-drain] SKIP not installed — skipping (run: make queue-drain-install)" "an uninstalled drainer is skipped, not drift"
  check_not_contains "${STUB_LOG}" "restart opencode-queue-drain" "no timer is touched"
  finish_case
}

case_sync_queue_drain_unit_outdated() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_systemctl
  install_queue_drain_units
  printf '# hand-edited\n' >> "${CASE_HOME}/.config/systemd/user/opencode-queue-drain.timer"
  export STUB_DOCKER_PS_A="openhands-canvas"
  export STUB_SYSTEMCTL_DRAIN_STATE_FILE="${CASE_HOME}/drain-active"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync refreshes an outdated drainer unit"
  check_contains "${CASE_HOME}/out.log" "[queue-drain] drift: timer unit differs from the repo template" "the outdated timer is reported"
  check_contains "${STUB_LOG}" "systemctl --user daemon-reload" "systemd is reloaded"
  check_contains "${STUB_LOG}" "systemctl --user restart opencode-queue-drain.timer" "the timer is restarted"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_queue_drain_down() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_systemctl
  install_queue_drain_units
  export STUB_DOCKER_PS_A="openhands-canvas"
  export STUB_SYSTEMCTL_DRAIN_TIMER=inactive
  export STUB_SYSTEMCTL_DRAIN_STATE_FILE="${CASE_HOME}/drain-active"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync restarts a drainer timer that is down"
  check_contains "${CASE_HOME}/out.log" "[queue-drain] drift: timer not running" "the down timer is reported"
  check_contains "${STUB_LOG}" "systemctl --user restart opencode-queue-drain.timer" "the timer is restarted"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_queue_drain_check_drift() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_systemctl
  install_queue_drain_units
  export STUB_DOCKER_PS_A="openhands-canvas"
  export STUB_SYSTEMCTL_DRAIN_TIMER=inactive
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "--check exits non-zero on drainer drift"
  check_contains "${CASE_HOME}/out.log" "[queue-drain] drift: timer not running" "the drift is reported"
  check_not_contains "${STUB_LOG}" "restart opencode-queue-drain" "a --check run fixes nothing"
  finish_case
}

case_sync_queue_drain_skips() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_systemctl
  export STUB_DOCKER_PS_A="openhands-canvas"
  SKIP_QUEUE_DRAIN=1 bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_QUEUE_DRAIN=1 exits 0"
  check_contains "${CASE_HOME}/out.log" "[queue-drain] SKIP_QUEUE_DRAIN=1" "skip message"
  finish_case
}

case_status_queue_drain_active() {
  new_case
  export GIT_CONFIG_GLOBAL="${CASE_HOME}/.gitconfig"
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  stub_gh
  install_host_app_files
  bash "${ROOT}/opencode/gh-app.sh" install > /dev/null 2>&1
  install_queue_drain_units
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with an active drainer timer"
  check_contains "${CASE_HOME}/out.log" "queue drain" "the board has a drainer row"
  check_contains "${CASE_HOME}/out.log" "timer active" "an active timer is ok"
  check_contains "${CASE_HOME}/out.log" "status: 7 ok, 0 degraded, 0 down" "summary counts all seven rows ok"
  finish_case
}

case_status_queue_drain_absent() {
  new_case
  export GIT_CONFIG_GLOBAL="${CASE_HOME}/.gitconfig"
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  stub_gh
  install_host_app_files
  bash "${ROOT}/opencode/gh-app.sh" install > /dev/null 2>&1
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with the drainer not installed"
  check_contains "${CASE_HOME}/out.log" "queue drain" "the board has a drainer row"
  check_contains "${CASE_HOME}/out.log" "not installed" "the missing install is a warning, not an error"
  check_contains "${CASE_HOME}/out.log" "status: 6 ok, 1 degraded, 0 down" "summary counts the degraded drainer row"
  finish_case
}

case_status_queue_drain_skips() {
  new_case
  export GIT_CONFIG_GLOBAL="${CASE_HOME}/.gitconfig"
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  stub_gh
  install_host_app_files
  bash "${ROOT}/opencode/gh-app.sh" install > /dev/null 2>&1
  export STUB_DOCKER_PS="openhands-canvas"
  SKIP_QUEUE_DRAIN=1 bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with the drainer skipped"
  check_contains "${CASE_HOME}/out.log" "skipped (SKIP_QUEUE_DRAIN=1)" "the skipped row says so"
  check_contains "${CASE_HOME}/out.log" "status: 6 ok, 1 degraded, 0 down" "summary counts the skipped row"
  finish_case
}

# --- changelog fragments (opencode/changelog.sh aggregate) -------------------

# cl_repo prints the path of a scratch git repo for the changelog fold.
# changelog.sh resolves the root from the cwd, so the real checkout is never
# touched.
cl_repo() {
  local repo="${CASE_HOME}/clrepo"
  git init -q "${repo}" 2>/dev/null
  git -C "${repo}" config user.name "Test"
  git -C "${repo}" config user.email "test@example.com"
  printf '%s' "${repo}"
}

# cl_commit — add everything and commit with a fixed local timestamp: entries
# order by commit time (git show -s --format=%ct), not the fold's wall clock.
# Echoes the short hash of the commit just made.
cl_commit() {
  local repo="$1" ts="$2"
  git -C "${repo}" add -A
  GIT_AUTHOR_DATE="@${ts} +0000" GIT_COMMITTER_DATE="@${ts} +0000" \
    git -C "${repo}" commit -qm "clentry" --allow-empty
  git -C "${repo}" rev-parse --short=7 HEAD
}

# cl_aggregate — run the fold inside the scratch repo; stdout+stderr land in
# CASE_HOME/cl.log so check_contains can assert on the fold's own messages.
cl_aggregate() {
  local repo="$1"
  ( cd "${repo}" && bash "${ROOT}/opencode/changelog.sh" aggregate ) \
    > "${CASE_HOME}/cl.log" 2>&1
}

case_changelog_fold_and_remove() {
  new_case
  local repo h1 h2 rc
  repo="$(cl_repo)"
  cat > "${repo}/CHANGELOG.md" <<'EOF'
# Changelog

All notable changes to this repo.

## 2026-02-01

- `1111111` — old feb entry body.

## 2026-01-01

- `2222222` — old jan entry body.
EOF
  h1="$(cl_commit "${repo}" 1767200000)"
  mkdir -p "${repo}/changelog.d"
  printf '%s\n' "- \`${h1}\` — feb entry, merge lands atop the feb section." \
    > "${repo}/changelog.d/2026-02-01-${h1}.md"
  h2="$(cl_commit "${repo}" 1767300000)"
  printf '%s\n' "- \`${h2}\` — march entry, new newest section." \
    > "${repo}/changelog.d/2026-03-01-${h2}.md"
  cl_aggregate "${repo}"; rc=$?
  check_rc 0 "${rc}" "aggregate exits 0"
  check_contains "${CASE_HOME}/cl.log" "folded 2 fragment(s)" \
    "fold reports the fragment count"
  {
    cat <<'EOF'
# Changelog

All notable changes to this repo.

EOF
    printf '%s\n' \
      "## 2026-03-01" \
      "" \
      "- \`${h2}\` — march entry, new newest section." \
      "" \
      "## 2026-02-01" \
      "" \
      "- \`${h1}\` — feb entry, merge lands atop the feb section." \
      "" \
      "- \`1111111\` — old feb entry body." \
      "" \
      "## 2026-01-01" \
      "" \
      "- \`2222222\` — old jan entry body."
  } > "${CASE_HOME}/want.md"
  cmp -s "${repo}/CHANGELOG.md" "${CASE_HOME}/want.md" || {
    echo "  FAIL: folded CHANGELOG.md must match the expected bytes exactly \
(newest section on top, merge atop the feb section, old lines untouched)" >&2
    CASE_FAILED=1
  }
  ls "${repo}/changelog.d" > "${CASE_HOME}/fraglist.log" 2>/dev/null
  check_empty "${CASE_HOME}/fraglist.log" "folded fragments are removed"
  cp "${repo}/CHANGELOG.md" "${CASE_HOME}/folded.md"
  cl_aggregate "${repo}"; rc=$?
  check_rc 0 "${rc}" "second run with no fragments left exits 0"
  check_contains "${CASE_HOME}/cl.log" "nothing to fold" \
    "second run reports nothing to fold"
  cmp -s "${repo}/CHANGELOG.md" "${CASE_HOME}/folded.md" || {
    echo "  FAIL: second run must leave CHANGELOG.md byte-identical" >&2
    CASE_FAILED=1
  }
  finish_case
}

case_changelog_date_order() {
  new_case
  local repo hN hM hO rc
  repo="$(cl_repo)"
  cat > "${repo}/CHANGELOG.md" <<'EOF'
# Changelog

All notable changes to this repo.

## 2026-01-01

- `1111111` — jan entry.

## 2025-06-01

- `3333333` — jun entry.
EOF
  hN="$(cl_commit "${repo}" 1767300000)"
  hM="$(cl_commit "${repo}" 1767200000)"
  hO="$(cl_commit "${repo}" 1767100000)"
  mkdir -p "${repo}/changelog.d"
  printf '%s\n' "- \`${hN}\` — march entry, newest section." \
    > "${repo}/changelog.d/2026-03-01-${hN}.md"
  printf '%s\n' "- \`${hM}\` — feb entry, new section above jan." \
    > "${repo}/changelog.d/2026-02-01-${hM}.md"
  printf '%s\n' "- \`${hO}\` — dec entry, appended oldest section." \
    > "${repo}/changelog.d/2024-12-31-${hO}.md"
  cl_aggregate "${repo}"; rc=$?
  check_rc 0 "${rc}" "aggregate exits 0"
  check_contains "${CASE_HOME}/cl.log" "folded 3 fragment(s)" \
    "fold reports the fragment count"
  # newest section above the first older heading; sections older than every
  # existing one append at the end; existing sections never reorder
  {
    cat <<'EOF'
# Changelog

All notable changes to this repo.

EOF
    printf '%s\n' \
      "## 2026-03-01" \
      "" \
      "- \`${hN}\` — march entry, newest section." \
      "" \
      "## 2026-02-01" \
      "" \
      "- \`${hM}\` — feb entry, new section above jan." \
      "" \
      "## 2026-01-01" \
      "" \
      "- \`1111111\` — jan entry." \
      "" \
      "## 2025-06-01" \
      "" \
      "- \`3333333\` — jun entry." \
      "" \
      "## 2024-12-31" \
      "" \
      "- \`${hO}\` — dec entry, appended oldest section." \
      ""
  } > "${CASE_HOME}/want.md"
  cmp -s "${repo}/CHANGELOG.md" "${CASE_HOME}/want.md" || {
    echo "  FAIL: dated sections must place newest on top, merge atop jan, and append the oldest section at the end" >&2
    CASE_FAILED=1
  }
  finish_case
}

case_changelog_entry_order() {
  new_case
  local repo repo2 hA hB hC rc
  repo="$(cl_repo)"
  cat > "${repo}/CHANGELOG.md" <<'EOF'
# Changelog

All notable changes to this repo.
EOF
  hA="$(cl_commit "${repo}" 1767400000)"
  hB="$(cl_commit "${repo}" 1767300000)"
  hC="$(cl_commit "${repo}" 1767200000)"
  repo2="${CASE_HOME}/second"
  git clone -q "${repo}" "${repo2}"
  for r in "${repo}" "${repo2}"; do
    mkdir -p "${r}/changelog.d"
    printf '%s\n' "- \`${hA}\` — alpha entry, newest ts." \
      > "${r}/changelog.d/2026-02-01-${hA}.md"
    printf '%s\n' "- \`${hB}\` — beta entry, middle ts." \
      > "${r}/changelog.d/2026-02-01-${hB}.md"
    printf '%s\n' "- \`${hC}\` — gamma entry, oldest ts." \
      > "${r}/changelog.d/2026-02-01-${hC}.md"
    printf '%s\n' "- \`cafeb00\` — unknown hash, kept after known entries." \
      > "${r}/changelog.d/2026-02-01-cafeb00.md"
    printf '%s\n' "- \`deadbee\` — another unknown hash." \
      > "${r}/changelog.d/2026-02-01-deadbee.md"
  done
  cl_aggregate "${repo}"; rc=$?
  check_rc 0 "${rc}" "aggregate exits 0"
  check_contains "${CASE_HOME}/cl.log" "folded 5 fragment(s)" \
    "fold reports the fragment count"
  {
    cat <<'EOF'
# Changelog

All notable changes to this repo.

EOF
    printf '%s\n' \
      "## 2026-02-01" \
      "" \
      "- \`${hA}\` — alpha entry, newest ts." \
      "" \
      "- \`${hB}\` — beta entry, middle ts." \
      "" \
      "- \`${hC}\` — gamma entry, oldest ts." \
      "" \
      "- \`cafeb00\` — unknown hash, kept after known entries." \
      "" \
      "- \`deadbee\` — another unknown hash." \
      ""
  } > "${CASE_HOME}/want.md"
  cmp -s "${repo}/CHANGELOG.md" "${CASE_HOME}/want.md" || {
    echo "  FAIL: entries must order by commit ts (newest first) with unresolved-hash fragments after, filename-ascending" >&2
    CASE_FAILED=1
  }
  cl_aggregate "${repo2}"; rc=$?
  check_rc 0 "${rc}" "aggregate exits 0 in the duplicated repo"
  cmp -s "${repo}/CHANGELOG.md" "${repo2}/CHANGELOG.md" || {
    echo "  FAIL: two repos with identical fragments and commit times must fold byte-identically" >&2
    CASE_FAILED=1
  }
  finish_case
}

case_changelog_noop() {
  new_case
  local repo rc
  repo="$(cl_repo)"
  cat > "${repo}/CHANGELOG.md" <<'EOF'
# Changelog

All notable changes to this repo.

## 2026-01-01

- `1111111` — jan entry.
EOF
  mkdir -p "${repo}/changelog.d"
  cp "${repo}/CHANGELOG.md" "${CASE_HOME}/before.md"
  cl_aggregate "${repo}"; rc=$?
  check_rc 0 "${rc}" "empty changelog.d: aggregate exits 0"
  check_contains "${CASE_HOME}/cl.log" "nothing to fold" \
    "empty changelog.d reports nothing to fold"
  cmp -s "${repo}/CHANGELOG.md" "${CASE_HOME}/before.md" || {
    echo "  FAIL: empty changelog.d must leave CHANGELOG.md byte-identical" >&2
    CASE_FAILED=1
  }
  rm -rf "${repo}/changelog.d"
  cp "${repo}/CHANGELOG.md" "${CASE_HOME}/before2.md"
  cl_aggregate "${repo}"; rc=$?
  check_rc 0 "${rc}" "missing changelog.d: aggregate exits 0"
  check_contains "${CASE_HOME}/cl.log" "nothing to fold" \
    "missing changelog.d reports nothing to fold"
  cmp -s "${repo}/CHANGELOG.md" "${CASE_HOME}/before2.md" || {
    echo "  FAIL: missing changelog.d must leave CHANGELOG.md byte-identical" >&2
    CASE_FAILED=1
  }
  finish_case
}

case_changelog_bad_name() {
  new_case
  local repo rc
  repo="$(cl_repo)"
  cat > "${repo}/CHANGELOG.md" <<'EOF'
# Changelog

All notable changes to this repo.
EOF
  mkdir -p "${repo}/changelog.d"
  printf '%s\n' "- notahash — body does not matter, the name is bad." \
    > "${repo}/changelog.d/2026-02-01-notahash.md"
  cp "${repo}/CHANGELOG.md" "${CASE_HOME}/before.md"
  cl_aggregate "${repo}"; rc=$?
  check_rc_nonzero "${rc}" "malformed fragment name must abort"
  check_contains "${CASE_HOME}/cl.log" "malformed fragment name: 2026-02-01-notahash.md" \
    "abort names the offending fragment"
  cmp -s "${repo}/CHANGELOG.md" "${CASE_HOME}/before.md" || {
    echo "  FAIL: aborted fold must leave CHANGELOG.md byte-identical" >&2
    CASE_FAILED=1
  }
  finish_case
}

case_changelog_bad_body() {
  new_case
  local repo h rc
  repo="$(cl_repo)"
  cat > "${repo}/CHANGELOG.md" <<'EOF'
# Changelog

All notable changes to this repo.
EOF
  h="$(cl_commit "${repo}" 1767300000)"
  mkdir -p "${repo}/changelog.d"
  printf '%s\n' "body without the dash-hash-dash prefix" \
    > "${repo}/changelog.d/2026-02-01-${h}.md"
  cp "${repo}/CHANGELOG.md" "${CASE_HOME}/before.md"
  cl_aggregate "${repo}"; rc=$?
  check_rc_nonzero "${rc}" "fragment body without the entry prefix must abort"
  check_contains "${CASE_HOME}/cl.log" \
    "fragment 2026-02-01-${h}.md must start with" \
    "abort names the fragment and the required prefix"
  cmp -s "${repo}/CHANGELOG.md" "${CASE_HOME}/before.md" || {
    echo "  FAIL: aborted fold must leave CHANGELOG.md byte-identical" >&2
    CASE_FAILED=1
  }
  # the body's hash must be the filename's hash
  printf '%s\n' "- \`deadbee\` — body hash differs from the filename." \
    > "${repo}/changelog.d/2026-02-01-${h}.md"
  cl_aggregate "${repo}"; rc=$?
  check_rc_nonzero "${rc}" "body hash differing from the filename must abort"
  check_contains "${CASE_HOME}/cl.log" \
    "fragment 2026-02-01-${h}.md must start with '- \`${h}\` — '" \
    "abort names the filename's own hash as the required prefix"
  cmp -s "${repo}/CHANGELOG.md" "${CASE_HOME}/before.md" || {
    echo "  FAIL: aborted fold must leave CHANGELOG.md byte-identical" >&2
    CASE_FAILED=1
  }
  finish_case
}


run_case "ollama-happy" case_ollama_happy
run_case "ollama-local-fail" case_ollama_local_fail
run_case "ollama-cloud-fail" case_ollama_cloud_fail
run_case "ollama-skip" case_ollama_skip
run_case "ollama-gateway-down" case_ollama_gateway_down
run_case "ollama-darwin-install" case_ollama_darwin_install
run_case "ollama-darwin-no-brew" case_ollama_darwin_no_brew
run_case "setup-skip-pinned" case_setup_skip_pinned
run_case "setup-drift" case_setup_drift
run_case "setup-force" case_setup_force
run_case "setup-fresh" case_setup_fresh
run_case "setup-skip-opencode" case_setup_skip_opencode
run_case "setup-skip-both" case_setup_skip_both
run_case "setup-no-skip-calls-director" case_setup_no_skip_calls_director
run_case "setup-skip-director-only" case_setup_skip_director_only
run_case "setup-packages-darwin" case_setup_packages_darwin
run_case "setup-packages-darwin-no-brew" case_setup_packages_darwin_no_brew
run_case "setup-packages-darwin-bundle-fail" case_setup_packages_darwin_bundle_fail
run_case "setup-packages-darwin-skip" case_setup_packages_darwin_skip
run_case "director-skip-pinned" case_director_skip_pinned
run_case "director-drift" case_director_drift
run_case "director-force-reinstall" case_director_force_reinstall
run_case "director-fresh" case_director_fresh
run_case "director-skip" case_director_skip
run_case "director-darwin" case_director_darwin

run_case "oc-tokens-happy" case_oc_tokens_happy
run_case "oc-tokens-msg-filter" case_oc_tokens_msg_filter
run_case "oc-tokens-days" case_oc_tokens_days
run_case "oc-tokens-reconcile-max" case_oc_tokens_reconcile_max
run_case "oc-tokens-v1-only-rows" case_oc_tokens_v1_only_rows
run_case "oc-tokens-v1-half" case_oc_tokens_v1_half
run_case "oc-tokens-prev2" case_oc_tokens_prev2
run_case "oc-tokens-missing-db" case_oc_tokens_missing_db
run_case "oc-tokens-malformed" case_oc_tokens_malformed
run_case "oc-tokens-bad-args" case_oc_tokens_bad_args
run_case "oc-tokens-env-db" case_oc_tokens_env_db
run_case "oc-tokens-days-zero-pin" case_oc_tokens_days_zero_pin

run_case "oh-fix-happy" case_oh_fix_happy
run_case "oh-fix-dry-run" case_oh_fix_dry_run
run_case "oh-fix-refuse" case_oh_fix_refuse
run_case "oh-fix-no-args" case_oh_fix_no_args

run_case "openhands-help" case_openhands_help
run_case "openhands-up" case_openhands_up
run_case "openhands-up-stale-opencode" case_openhands_up_stale_opencode
run_case "openhands-up-profiles-keep" case_openhands_up_profiles_keep
run_case "openhands-up-standalone" case_openhands_up_standalone
run_case "openhands-status" case_openhands_status
run_case "openhands-gh-app-up" case_openhands_gh_app_up
run_case "openhands-gh-app-no-key" case_openhands_gh_app_no_key
run_case "openhands-gh-app-bad-mode" case_openhands_gh_app_bad_mode
run_case "openhands-gh-app-missing-id" case_openhands_gh_app_missing_id
run_case "openhands-gh-app-real-acl" case_openhands_gh_app_real_acl
run_case "openhands-gh-app-reject-acl" case_openhands_gh_app_reject_acl
run_case "gh-app-token-credential-dialects" case_gh_app_token_credential_dialects
run_case "openhands-early-crash" case_openhands_early_crash
run_case "openhands-status-stopped" case_openhands_status_stopped
run_case "openhands-gh-app-existing-mount" case_openhands_gh_app_existing_mount
run_case "openhands-host-identity" case_openhands_host_identity
run_case "openhands-legacy-identity" case_openhands_legacy_identity
run_case "openhands-workspace-migration" case_openhands_workspace_migration
run_case "openhands-state-backup" case_openhands_state_backup
run_case "openhands-state-failures" case_openhands_state_failures

run_case "banner-nontty-silent" case_banner_nontty_silent
run_case "banner-tty-renders" case_banner_tty_renders
run_case "banner-steampunk-palette" case_banner_steampunk_palette
run_case "banner-guard-shows-once" case_banner_guard_shows_once
run_case "banner-make-help" case_banner_make_help

run_case "sync-all-aligned" case_sync_all_aligned
run_case "sync-opencode-drift" case_sync_opencode_drift
run_case "sync-director-drift" case_sync_director_drift
run_case "sync-canvas-up" case_sync_canvas_up
run_case "sync-canvas-restart" case_sync_canvas_restart
run_case "sync-check-aligned" case_sync_check_aligned
run_case "sync-check-drift" case_sync_check_drift
run_case "sync-docker-missing" case_sync_docker_missing
run_case "sync-still-drifting" case_sync_still_drifting
run_case "sync-invalid-args" case_sync_invalid_args
run_case "sync-web-restart-after-opencode" case_sync_web_restart_after_opencode
run_case "sync-web-unit-outdated" case_sync_web_unit_outdated
run_case "sync-web-down" case_sync_web_down
run_case "sync-web-absent" case_sync_web_absent
run_case "sync-web-check-drift" case_sync_web_check_drift
run_case "sync-web-skips" case_sync_web_skips
run_case "gh-app-install" case_gh_app_install
run_case "gh-app-install-keeps-prev-helper" case_gh_app_install_keeps_prev_helper
run_case "gh-app-install-no-key" case_gh_app_install_no_key
run_case "gh-app-install-bad-mode" case_gh_app_install_bad_mode
run_case "gh-app-install-missing-id" case_gh_app_install_missing_id
run_case "gh-app-install-no-gh" case_gh_app_install_no_gh
run_case "gh-app-status-wired" case_gh_app_status_wired
run_case "gh-app-status-not-wired" case_gh_app_status_not_wired
run_case "gh-app-uninstall" case_gh_app_uninstall
run_case "gh-app-help" case_gh_app_help
run_case "gh-app-token-host-fallback" case_gh_app_token_host_fallback
run_case "gh-app-token-host-fallback-no-files" case_gh_app_token_host_fallback_no_files
run_case "gh-app-token-gh-mode-host" case_gh_app_token_gh_mode_host
run_case "status-gh-app-wired" case_status_gh_app_wired
run_case "status-gh-app-absent" case_status_gh_app_absent
run_case "status-gh-app-bad-mode" case_status_gh_app_bad_mode
run_case "status-gh-app-skips" case_status_gh_app_skips
run_case "status-all-aligned" case_status_all_aligned
run_case "status-opencode-drift" case_status_opencode_drift
run_case "status-director-drift" case_status_director_drift
run_case "status-director-doctor" case_status_director_doctor
run_case "status-canvas-stopped" case_status_canvas_stopped
run_case "status-canvas-stale" case_status_canvas_stale
run_case "status-canvas-absent" case_status_canvas_absent
run_case "status-ollama-down" case_status_ollama_down
run_case "status-ollama-missing" case_status_ollama_missing
run_case "status-skips" case_status_skips
run_case "status-help" case_status_help
run_case "status-invalid-args" case_status_invalid_args
run_case "status-web-down" case_status_web_down
run_case "status-web-absent" case_status_web_absent
run_case "status-web-manual" case_status_web_manual
run_case "web-run-tailscale" case_web_run_tailscale
run_case "web-run-host-override" case_web_run_host_override
run_case "web-run-no-password" case_web_run_no_password
run_case "web-run-no-ip" case_web_run_no_ip
run_case "web-run-systemd-path" case_web_run_systemd_path
run_case "web-install" case_web_install
run_case "web-install-keeps-password" case_web_install_keeps_password
run_case "web-status-running" case_web_status_running
run_case "web-status-down" case_web_status_down
run_case "web-uninstall" case_web_uninstall
run_case "web-help" case_web_help
run_case "web-invalid-args" case_web_invalid_args
run_case "queue-drain-empty" case_queue_drain_empty
run_case "queue-drain-snapshot" case_queue_drain_snapshot
run_case "queue-drain-snapshot-env-inherited" case_queue_drain_snapshot_env_inherited
run_case "queue-drain-happy" case_queue_drain_happy
run_case "queue-drain-prompt-checkboxes" case_queue_drain_prompt_checkboxes
run_case "queue-drain-prompt-summary" case_queue_drain_prompt_summary
run_case "queue-drain-prompt-agent-done" case_queue_drain_prompt_agent_done
run_case "queue-drain-prompt-discovery" case_queue_drain_prompt_discovery
run_case "queue-drain-prompt-question" case_queue_drain_prompt_question
run_case "queue-drain-oldest-first" case_queue_drain_oldest_first
run_case "queue-drain-rebase-clean" case_queue_drain_rebase_clean
run_case "queue-drain-rebase-conflict" case_queue_drain_rebase_conflict
run_case "queue-drain-rebase-skip" case_queue_drain_rebase_skip
run_case "queue-drain-prompt-rebase" case_queue_drain_prompt_rebase
run_case "queue-drain-agent-fails" case_queue_drain_agent_fails
run_case "queue-drain-artifact-happy" case_queue_drain_artifact_happy
run_case "queue-drain-artifact-failed-session" case_queue_drain_artifact_failed_session
run_case "queue-drain-artifact-upload-fails" case_queue_drain_artifact_upload_fails
run_case "queue-drain-gh-too-old" case_queue_drain_gh_too_old
run_case "queue-drain-timeout" case_queue_drain_timeout
run_case "queue-drain-no-pr" case_queue_drain_no_pr
run_case "queue-drain-empty-body" case_queue_drain_empty_body
run_case "queue-drain-lock" case_queue_drain_lock
run_case "queue-drain-dirty-tree" case_queue_drain_dirty_tree
run_case "queue-drain-install" case_queue_drain_install
run_case "queue-drain-install-no-helper" case_queue_drain_install_no_helper
run_case "queue-drain-status" case_queue_drain_status
run_case "queue-drain-status-not-installed" case_queue_drain_status_not_installed
run_case "queue-drain-uninstall" case_queue_drain_uninstall
run_case "queue-drain-help" case_queue_drain_help
run_case "queue-drain-invalid-args" case_queue_drain_invalid_args
run_case "queue-drain-list" case_queue_drain_list
run_case "queue-drain-list-empty" case_queue_drain_list_empty
run_case "queue-drain-logs-latest" case_queue_drain_logs_latest
run_case "queue-drain-logs-issue" case_queue_drain_logs_issue
run_case "queue-drain-logs-missing" case_queue_drain_logs_missing
run_case "queue-drain-show" case_queue_drain_show
run_case "queue-drain-show-missing" case_queue_drain_show_missing
run_case "queue-drain-show-no-log" case_queue_drain_show_no_log
run_case "queue-drain-clean-dry-run" case_queue_drain_clean_dry_run
run_case "queue-drain-clean-apply" case_queue_drain_clean_apply
run_case "queue-drain-reap-auto" case_queue_drain_reap_auto
run_case "queue-drain-reap-live-session" case_queue_drain_reap_live_session
run_case "queue-drain-reap-fresh-log" case_queue_drain_reap_fresh_log
run_case "queue-drain-reap-threshold-env" case_queue_drain_reap_threshold_env
run_case "queue-drain-reap-pgrep-missing" case_queue_drain_reap_pgrep_missing
run_case "queue-drain-reap-bad-threshold" case_queue_drain_reap_bad_threshold
run_case "queue-drain-reap-no-evidence" case_queue_drain_reap_no_evidence
run_case "queue-drain-reap-label-event" case_queue_drain_reap_label_event
run_case "queue-drain-reap-label-event-pages" case_queue_drain_reap_label_event_pages
run_case "queue-drain-reap-unresolvable-claim" case_queue_drain_reap_unresolvable_claim
run_case "queue-drain-reap-edit-fails" case_queue_drain_reap_edit_fails
run_case "queue-drain-reap-nonnumeric" case_queue_drain_reap_nonnumeric
run_case "queue-drain-review-new-comment" case_queue_drain_review_new_comment
run_case "queue-drain-review-seen-comment" case_queue_drain_review_seen_comment
run_case "queue-drain-review-bot-comment" case_queue_drain_review_bot_comment
run_case "queue-drain-review-needs-human" case_queue_drain_review_needs_human
run_case "queue-drain-review-manual" case_queue_drain_review_manual
run_case "queue-drain-review-unstartable" case_queue_drain_review_unstartable
run_case "queue-drain-review-not-queue-pr" case_queue_drain_review_not_queue_pr
run_case "queue-drain-review-advance-fails" case_queue_drain_review_advance_fails
run_case "queue-drain-review-advance-state-preserved" case_queue_drain_review_advance_state_preserved
run_case "sync-queue-drain-absent" case_sync_queue_drain_absent
run_case "sync-queue-drain-unit-outdated" case_sync_queue_drain_unit_outdated
run_case "sync-queue-drain-down" case_sync_queue_drain_down
run_case "sync-queue-drain-check-drift" case_sync_queue_drain_check_drift
run_case "sync-queue-drain-skips" case_sync_queue_drain_skips
run_case "status-queue-drain-active" case_status_queue_drain_active
run_case "status-queue-drain-absent" case_status_queue_drain_absent
run_case "status-queue-drain-skips" case_status_queue_drain_skips
run_case "changelog-fold-and-remove" case_changelog_fold_and_remove
run_case "changelog-date-order" case_changelog_date_order
run_case "changelog-entry-order" case_changelog_entry_order
run_case "changelog-noop" case_changelog_noop
run_case "changelog-bad-name" case_changelog_bad_name
run_case "changelog-bad-body" case_changelog_bad_body
run_case "exec-bits" case_exec_bits

echo "shell tests: ${PASS_COUNT} passed, ${FAIL_COUNT} failed, ${SKIP_COUNT} skipped"
if [ "${FAIL_COUNT}" -gt 0 ]; then
  printf 'failed cases: %s\n' "${FAILED[@]}" >&2
  exit 1
fi
exit 0
