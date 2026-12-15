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
# The case filter is the first positional argument — a substring match on
# the case name, read from "$1". It is NOT an env var: exporting FILTER=...
# is silently discarded (the assignment below reloads it from "$1" and
# finds nothing) and the full suite runs. `make test-shell FILTER=...`
# passes it through positionally.
#
# Exit code is non-zero when any case fails. The gateway-down case takes
# ~30s: setup-ollama.sh retries the gateway for 30 x 1s by design.
#
# A failing case's scratch sandbox (the case home and its stub bin) is kept
# (git-ignored test/shell/.last-failures/, or
# ${TMPDIR:-/tmp}/factory-last-failures/ on a read-only checkout) with its
# path printed next to the FAIL output, so a full run's failures can be
# diagnosed without a rerun. Safe to clear.

set -u

# The suite runs for minutes while the repo keeps changing; on every start,
# exec a byte-identical mktemp snapshot first so bash never parses shifting
# bytes (issue #175: a mid-run edit of run.sh used to truncate the run to
# exit 0 with no aggregate line). RUN_SH_SCRIPT carries the original path
# for ROOT below. Only the exec-ed snapshot removes itself on exit: the
# parent exports its path as RUN_SH_SNAPSHOT_PATH and $0 must match it
# byte-for-byte — any inherited RUN_SH_SNAPSHOT=1 without that match
# re-snapshots instead (issue #79 lesson).
# Case subshells replace the EXIT trap in new_case, and stray fires elsewhere
# only unlink the copy bash is already reading through an open fd.
if [ -n "${RUN_SH_SNAPSHOT:-}" ] &&
   [ -n "${RUN_SH_SNAPSHOT_PATH:-}" ] &&
   [ "$0" = "${RUN_SH_SNAPSHOT_PATH}" ]; then
  trap 'rm -f -- "$0"' EXIT
else
  run_sh_self="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)/$(basename -- "${BASH_SOURCE[0]}")"
  run_sh_snapdir="${TMPDIR:-/tmp}/opencode/run-sh"
  mkdir -p "${run_sh_snapdir}"
  run_sh_snapshot="$(mktemp "${run_sh_snapdir}/run-sh.XXXXXX")"
  cp -- "${run_sh_self}" "${run_sh_snapshot}"
  export RUN_SH_SNAPSHOT=1 RUN_SH_SCRIPT="${run_sh_self}" \
    RUN_SH_SNAPSHOT_PATH="${run_sh_snapshot}"
  exec bash "${run_sh_snapshot}" "$@"
fi

run_sh_script="${RUN_SH_SCRIPT:-${BASH_SOURCE[0]}}"
ROOT="$(cd "$(dirname "${run_sh_script}")/../.." && pwd)"
FILTER="${1:-}"
OPENCODE_PIN="$(. "${ROOT}/versions.env" >/dev/null 2>&1; printf '%s' "${OPENCODE_VERSION:-unknown}")"
GO_PIN="$(. "${ROOT}/versions.env" >/dev/null 2>&1; printf '%s' "${GO_VERSION:-unknown}")"
DIRECTOR_PIN="$(. "${ROOT}/versions.env" >/dev/null 2>&1; printf '%s' "${DIRECTOR_VERSION:-unknown}")"
CANVAS_PIN="$(. "${ROOT}/versions.env" >/dev/null 2>&1; printf '%s' "${AGENT_CANVAS_VERSION:-unknown}")"
export STUB_CANVAS_PIN="$CANVAS_PIN"
export STUB_OPENCODE_VERSION="${STUB_OPENCODE_VERSION:-${OPENCODE_PIN}}"
export STUB_DOCKER_VERSION="${STUB_DOCKER_VERSION:-${OPENCODE_PIN}}"
export STUB_DIRECTOR_VERSION_OUTPUT="${STUB_DIRECTOR_VERSION_OUTPUT:-director ${DIRECTOR_PIN}}"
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
  # A drain-pass agent session exporting the live drainer's env would leak
  # real drainer state (lock, logs, repo) into a case — docker/session-run.sh
  # even exports TITLE into every session it spawns — so every case starts
  # from a clean drainer environment.
  unset BASH_ENV QUEUE_GH_APP_TOKEN QUEUE_LOCK_FILE \
    QUEUE_LOG_DIR QUEUE_MODEL QUEUE_REPO \
    QUEUE_REPO_DIR QUEUE_SANDBOX QUEUE_TIMEOUT_SECONDS DIRECTOR_CLEANUP_LEGACY TITLE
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
  # A host may carry a real runsc (a prior `make gvisor-install`); pin
  # both gvisor paths at the sandbox so gVisor joins a sync only when a
  # case opts in — fixture binaries in CASE_HOME/bin, or a queue env
  # file. The isolation HOME/CASE_BIN already give `make sync`'s other
  # components.
  GVISOR_BIN_DIR="${CASE_HOME}/bin"
  GVISOR_DAEMON_JSON="${CASE_HOME}/etc/docker/daemon.json"
  export GVISOR_BIN_DIR GVISOR_DAEMON_JSON
  # prek and uv are stubbed for every case: without a prek stub, setup.sh's
  # hooks step would run the real prek against the actual repo tree (DIR
  # points at it), and a host uv would reach the network mid-test. Cases
  # that need a tool absent hide it with `mv` inside CASE_BIN.
  stub_prek
  stub_uv
  trap 'case_sandbox_cleanup "$?"' EXIT
}

finish_case() {
  exit "${CASE_FAILED}"
}

# case_sandbox_cleanup RC — EXIT trap body for every case. On pass and skip
# (rc 0 / 125) the scratch home is discarded exactly as before. On any other
# non-zero rc — assertion failure, a set -u crash, a signal — the case's
# CASE_HOME and CASE_BIN are kept so a full run's failures stay diagnosable
# without a rerun: the kept path is printed next to the FAIL output. First
# choice is a git-ignored directory inside the repo (what a developer looks
# at); a read-only checkout falls back to TMPDIR; if neither is writable the
# home is left in place rather than destroying the only copy of the output.
# A keep root holding same-named leftovers is skipped for the next root, so
# artifacts can never be nested into or split across stale directories.
# Everything here returns 0: an EXIT trap's status must not override the
# case's own exit status.
case_sandbox_cleanup() {
  local rc="$1" keep home_base bin_base
  if [ "${rc}" -eq 0 ] || [ "${rc}" -eq 125 ]; then
    rm -rf "${CASE_HOME}" "${CASE_BIN}"
    return 0
  fi
  home_base="$(basename "${CASE_HOME}")"
  bin_base="$(basename "${CASE_BIN}")"
  for keep in "${ROOT}/test/shell/.last-failures" "${TMPDIR:-/tmp}/factory-last-failures"; do
    if [ -e "${keep}/${home_base}" ] || [ -e "${keep}/${bin_base}" ]; then
      continue
    fi
    if mkdir -p "${keep}" 2>/dev/null \
      && mv "${CASE_HOME}" "${keep}/${home_base}" 2>/dev/null \
      && mv "${CASE_BIN}" "${keep}/${bin_base}" 2>/dev/null; then
      echo "  case sandbox kept for diagnosis: ${keep}/${home_base}" >&2
      return 0
    fi
  done
  echo "  case sandbox left in place, could not keep it: ${CASE_HOME}" >&2
  return 0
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

# require_python3 — guard for the egress-fence cases, which run the real
# docker/egress-proxy.py against a local port; hosts without python3 bail
# as skipped (rc 125) instead of failing spuriously.
require_python3() {
  if command -v python3 >/dev/null 2>&1; then
    return 0
  fi
  echo "SKIP: python3 not installed; the egress fence cases require it"
  return 125
}

# free_port — lease a free TCP port number for a listener the case starts
# right after (bind-then-listen race is small and the suite is serialized).
free_port() {
  python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()'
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
VER="$(printf '%s\n' "$*" | sed -n 's/.*--version \([^ ]*\).*/\1/p')"
cat > "$HOME/.local/bin/director" <<DIRECTOR_EOF
#!/bin/sh
echo "director \$*" >> "\$STUB_LOG"
case "\$1" in
  doctor) exit 0 ;;
  version) echo "director ${VER}" ;;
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
  *"go.dev/dl/?mode=json"*)
    # go/install.sh replay: the release manifest and the toolchain tarball
    # both come from fixtures built by go_fixture; a missing -o dest or
    # fixture fails the download the same way a network error would.
    for arg in "$@"; do
      if [ "${prev_arg:-}" = "-o" ]; then
        cat "${STUB_GO_JSON:?STUB_GO_JSON fixture missing (go_fixture)}" > "${arg}"
      fi
      prev_arg="${arg}"
    done
    exit 0
    ;;
  *"go.dev/dl/"*)
    for arg in "$@"; do
      if [ "${prev_arg:-}" = "-o" ]; then
        cat "${STUB_GO_TARBALL:?STUB_GO_TARBALL fixture missing (go_fixture)}" > "${arg}"
      fi
      prev_arg="${arg}"
    done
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

stub_prek() {
  cat > "${CASE_BIN}/prek" <<'PREK_EOF'
#!/bin/sh
echo "prek $*" >> "$STUB_LOG"
exit 0
PREK_EOF
  chmod +x "${CASE_BIN}/prek"
}

stub_uv() {
  cat > "${CASE_BIN}/uv" <<'UV_EOF'
#!/bin/sh
echo "uv $*" >> "$STUB_LOG"
if [ -n "${STUB_UV_FAIL:-}" ]; then
  echo "stub-uv: simulated tool install failure" >&2
  exit 1
fi
if [ "${1:-}" = "tool" ] && [ "${2:-}" = "install" ]; then
  mkdir -p "${HOME}/.local/bin"
  cat > "${HOME}/.local/bin/prek" <<'PREK_BIN_EOF'
#!/bin/sh
echo "prek $*" >> "$STUB_LOG"
exit 0
PREK_BIN_EOF
  chmod +x "${HOME}/.local/bin/prek"
fi
exit 0
UV_EOF
  chmod +x "${CASE_BIN}/uv"
}

stub_director() {
  mkdir -p "${HOME}/.local/bin"
  cat > "${HOME}/.local/bin/director" <<'DIRECTOR_EOF'
#!/bin/sh
echo "director $*" >> "$STUB_LOG"
case "${1:-}" in
  doctor)
    if [ -n "${STUB_DIRECTOR_LEGACY:-}" ] && [ -e "${STUB_DIRECTOR_LEGACY}" ]; then
      echo "incompatible legacy Director: ${STUB_DIRECTOR_LEGACY}" >&2
      exit 1
    fi
    printf '%s\n' "${STUB_DIRECTOR_DOCTOR_OUTPUT:-}"
    exit "${STUB_DIRECTOR_DOCTOR_RC:-0}"
    ;;
  version) echo "${STUB_DIRECTOR_VERSION_OUTPUT-}" ;;
  install) exit 0 ;;
  *) exit 0 ;;
esac
DIRECTOR_EOF
  chmod +x "${HOME}/.local/bin/director"
  ln -sf "${HOME}/.local/bin/director" "${CASE_BIN}/director"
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
    # STUB_DOCKER_INFO_FILE (when set and present) makes the daemon
    # stateful like the systemd stub's land-mark: a `systemctl restart
    # docker` flips the payload to STUB_DOCKER_INFO_POST_RESTART, so a
    # fix that restarts docker sees the post-restart probe answer. The
    # static STUB_DOCKER_INFO is the stateless fallback.
    if [ -n "${STUB_DOCKER_INFO_FILE:-}" ] && [ -f "${STUB_DOCKER_INFO_FILE}" ]; then
      cat "${STUB_DOCKER_INFO_FILE}"
    elif [ -n "${STUB_DOCKER_INFO:-}" ]; then printf '%s\n' "${STUB_DOCKER_INFO}"; fi
    # STUB_DOCKER_INFO_RC=1 emulates an unreachable daemon: setup-wsl2.sh's
    # stage-9 gate must stop loudly on it, never downgrade silently, and the
    # #805 status board's docker-knob probe must report the outage in the
    # same terms (not claim the docker sandbox silently).
    exit "${STUB_DOCKER_INFO_RC:-0}"
    ;;
  "ps -q")
    if [ -n "${STUB_DOCKER_PS_Q:-}" ]; then printf '%s\n' "${STUB_DOCKER_PS_Q}"; fi
    # STUB_DOCKER_PS_Q_RC=1 emulates a daemon that cannot answer `docker
    # ps -q` (the gvisor status board's load line must stay aligned while
    # flagging the read failure, since the info line already carries the
    # unreachable verdict).
    exit "${STUB_DOCKER_PS_Q_RC:-0}"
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
  *"network create --internal"*)
    # #612 fence provisioning: rc is switchable for the abort path; the
    # default 0 lets the real egress proxy bind 127.0.0.2 in-test.
    exit "${STUB_DOCKER_NET_CREATE_RC:-0}"
    ;;
  *"network inspect"*)
    printf '%s\n' "${STUB_DOCKER_FENCE_GW:-127.0.0.2}"
    exit 0
    ;;
  *"network rm"*)
    exit 0
    ;;
  *"image inspect"*)
    # sync.sh's image probe: a ref named in STUB_DOCKER_MISSING_IMAGES
    # probes as absent (docker rmi or daemon GC simulation); all others exist.
    for missing in ${STUB_DOCKER_MISSING_IMAGES:-}; do
      case " $* " in
        *" ${missing} "*) exit 1 ;;
      esac
    done
    exit 0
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
  *"run --runtime=runsc"*)
    # setup-wsl2.sh's stage-9 proof (`docker run --runtime=runsc --rm
    # hello-world`): the default exit 0 is the proven gVisor route;
    # STUB_RUNSC_PROOF_RC=1 emulates the unproven route, where the script
    # declares the docker-sandbox posture loudly and keeps going.
    exit "${STUB_RUNSC_PROOF_RC:-0}"
    ;;
  *)
    exit 0
    ;;
esac
DOCKER_EOF
  chmod +x "${CASE_BIN}/docker"
}

# Pre-write the image stamps for a sync case, so every docker-stubbing sync
# case starts with images that match the pin and only the component the case
# deliberately drifts reports drift.
seed_image_stamps() {
  local stamp_dir="${HOME}/.local/share/factory/docker"
  mkdir -p "${stamp_dir}"
  printf '%s\n' "${OPENCODE_PIN}" > "${stamp_dir}/base.stamp"
  printf '%s\n' "${OPENCODE_PIN}" > "${stamp_dir}/factory.stamp"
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
  "--user is-active opencode-queue@"*".timer")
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
  "--user show opencode-queue@"*".service -p Result --value")
    printf '%s\n' "${STUB_SYSTEMCTL_DRAIN_RESULT:-success}"
    exit 0
    ;;
  "--user enable --now opencode-queue@"*".timer"|"--user restart opencode-queue@"*".timer")
    if [ -n "${STUB_SYSTEMCTL_DRAIN_STATE_FILE:-}" ]; then : > "${STUB_SYSTEMCTL_DRAIN_STATE_FILE}"; fi
    exit 0
    ;;
  "--user disable --now opencode-queue@"*".timer")
    if [ -n "${STUB_SYSTEMCTL_DRAIN_STATE_FILE:-}" ]; then rm -f "${STUB_SYSTEMCTL_DRAIN_STATE_FILE}"; fi
    exit 0
    ;;
  "--user is-active opencode-queue-rollup@"*".timer")
    # The weekly rollup timer answers with its own knobs
    # (STUB_SYSTEMCTL_ROLLUP_*), stateful like the drainer's mark, so
    # a case stopping one timer does not cascade into the other's
    # checks.
    if [ -n "${STUB_SYSTEMCTL_ROLLUP_STATE_FILE:-}" ] && [ -f "${STUB_SYSTEMCTL_ROLLUP_STATE_FILE}" ]; then
      printf 'active\n'
      exit 0
    fi
    printf '%s\n' "${STUB_SYSTEMCTL_ROLLUP_TIMER:-active}"
    if [ "${STUB_SYSTEMCTL_ROLLUP_TIMER:-active}" = "active" ]; then exit 0; else exit 3; fi
    ;;
  "--user restart opencode-queue-rollup@"*".timer")
    if [ -n "${STUB_SYSTEMCTL_ROLLUP_STATE_FILE:-}" ]; then : > "${STUB_SYSTEMCTL_ROLLUP_STATE_FILE}"; fi
    exit 0
    ;;
  "restart docker")
    # The gvisor installer's forced daemon restart: when the case seeds
    # STUB_DOCKER_INFO_POST_RESTART, the live-daemon probe (docker info,
    # served from STUB_DOCKER_INFO_FILE) flips to runsc — the docker
    # daemon is stateful under the stub like the systemd services above.
    if [ -n "${STUB_DOCKER_INFO_FILE:-}" ] && [ -n "${STUB_DOCKER_INFO_POST_RESTART:-}" ]; then
      printf '%s\n' "${STUB_DOCKER_INFO_POST_RESTART}" > "${STUB_DOCKER_INFO_FILE}"
    fi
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

# --- setup-wsl2.sh stubs (#806) ----------------------------------------------
# Repo-adjacent binaries the WSL2 bootstrap drives (directly or through
# sudo). apt-get covers the stage-2 prereq install; git answers the origin
# remote the stage-8 slug resolution falls back to; make and factory are
# plain loggers with exit knobs.

stub_apt_get() {
  cat > "${CASE_BIN}/apt-get" <<'APT_GET_EOF'
#!/bin/sh
echo "apt-get $*" >> "$STUB_LOG"
exit "${STUB_APT_GET_RC:-0}"
APT_GET_EOF
  chmod +x "${CASE_BIN}/apt-get"
}

stub_git() {
  cat > "${CASE_BIN}/git" <<'GIT_EOF'
#!/bin/sh
echo "git $*" >> "$STUB_LOG"
case "$*" in
  *"remote get-url origin"*)
    # a failing `git remote get-url` prints nothing on stdout
    [ "${STUB_GIT_RC:-0}" = 0 ] && printf '%s\n' "${STUB_GIT_URL:-git@github.com:mlhamel/factory.git}"
    ;;
esac
exit "${STUB_GIT_RC:-0}"
GIT_EOF
  chmod +x "${CASE_BIN}/git"
}

stub_make() {
  cat > "${CASE_BIN}/make" <<'MAKE_EOF'
#!/bin/sh
echo "make $*" >> "$STUB_LOG"
exit "${STUB_MAKE_RC:-0}"
MAKE_EOF
  chmod +x "${CASE_BIN}/make"
}

# stub_factory — stage 10's `factory setup` pass exits 0 by default;
# STUB_FACTORY_SETUP_RC replays the exit-2 manual-action relay (and any
# other non-zero exit) without running setup's real checks.
stub_factory() {
  cat > "${CASE_BIN}/factory" <<'FACTORY_EOF'
#!/bin/sh
echo "factory $*" >> "$STUB_LOG"
exit "${STUB_FACTORY_SETUP_RC:-0}"
FACTORY_EOF
  chmod +x "${CASE_BIN}/factory"
}

# stub_go — stage 5 re-probes `go version` after the go/install.sh marker:
# answering the versions.env pin (exported by the sourcing script) proves
# the no-retry branch; STUB_GO_CURRENT_FILE pins a stale install so the
# FORCE_GO retry runs instead.
stub_go() {
  cat > "${CASE_BIN}/go" <<'GO_EOF'
#!/bin/sh
echo "go $*" >> "$STUB_LOG"
case "$*" in
  version)
    if [ -n "${STUB_GO_CURRENT_FILE:-}" ] && [ -f "${STUB_GO_CURRENT_FILE}" ]; then
      printf 'go version go%s linux/amd64\n' "$(cat "${STUB_GO_CURRENT_FILE}")"
    else
      printf 'go version go%s linux/amd64\n' "${GO_VERSION:-unknown}"
    fi
    ;;
esac
exit 0
GO_EOF
  chmod +x "${CASE_BIN}/go"
}

# --- queue unit helpers (sync.sh and status cases) --------------------

# install_queue_units stages one drainer instance exactly the way
# `factory install` renders it: all four units (the drain pair
# and the weekly-rollup pair) come from the repo templates with the
# same three substitutions the installer applies — @FACTORY_ROOT@
# replaced by the repo root, @SELF_BIN@ by the binary the unit runs
# (issue #255: the installing binary; the default here is
# ~/.local/bin/factory, where make install puts it; the first
# argument overrides for per-binary installs like build/factory) and
# @STATE_ROOT@ by the per-repo state root, the rollup log's append
# target — and the instance env file carries the QUEUE_REPO_DIR knob
# that value came from. The slug is arbitrary — sync and status
# derive it from the staged unit's own name. SKIP_ROLLUP_UNITS=1
# stages the pre-rollup history (#385): a pair-only install with no
# rollup units on disk.
QUEUE_SLUG="mlhamel--factory"

install_queue_units() {
  local self="${1:-${HOME}/.local/bin/factory}"
  local dir="${CASE_HOME}/.config/systemd/user"
  mkdir -p "${dir}"
  sed -e "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" -e "s|@SELF_BIN@|${self//&/\\&}|g" "${ROOT}/internal/queue/templates/opencode-queue@.service" > "${dir}/opencode-queue@${QUEUE_SLUG}.service"
  sed "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" "${ROOT}/internal/queue/templates/opencode-queue@.timer" > "${dir}/opencode-queue@${QUEUE_SLUG}.timer"
  {
    printf '# EnvironmentFile for systemd unit opencode-queue@%s\n' "${QUEUE_SLUG}"
    printf '# Regenerated by every run of: factory install\n'
    printf 'QUEUE_REPO=git@github.com:mlhamel/factory.git\n'
    printf 'QUEUE_REPO_DIR=%s\n' "${ROOT}"
  } > "${dir}/opencode-queue@${QUEUE_SLUG}.env"
  if [ "${SKIP_ROLLUP_UNITS:-0}" = "1" ]; then
    return 0
  fi
  local state="${HOME}/.local/share/factory/queue/${QUEUE_SLUG}"
  sed -e "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" -e "s|@SELF_BIN@|${self//&/\\&}|g" -e "s|@STATE_ROOT@|${state//&/\\&}|g" "${ROOT}/internal/queue/templates/opencode-queue-rollup@.service" > "${dir}/opencode-queue-rollup@${QUEUE_SLUG}.service"
  sed "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" "${ROOT}/internal/queue/templates/opencode-queue-rollup@.timer" > "${dir}/opencode-queue-rollup@${QUEUE_SLUG}.timer"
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
  SKIP_GO=1 SKIP_DIRECTOR=1 SKIP_PACKAGES=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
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
  FORCE_OPENCODE=1 SKIP_GO=1 SKIP_DIRECTOR=1 SKIP_PACKAGES=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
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
  SKIP_GO=1 SKIP_OPENCODE=1 SKIP_DIRECTOR=1 SKIP_PACKAGES=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_OPENCODE=1 exits 0"
  check_contains "${CASE_HOME}/out.log" "SKIP_OPENCODE=1" "skip message"
  check_not_contains "${STUB_LOG}" "opencode.ai" "no installer download when skipped"
  finish_case
}

# --- setup.sh SKIP_* guards -------------------------------------------------
# setup.sh must honor SKIP_GO/SKIP_DIRECTOR/SKIP_OLLAMA itself instead of
# relying on the sub-scripts: it invokes them directly, so a guard that only
# lives in the sub-script never runs when setup.sh skips the call. These
# cases run setup.sh from a scratch repo tree whose sub-scripts are markers
# that log their invocation and fail — proving setup.sh never calls them.

setup_skip_repo() {
  local repo="${CASE_HOME}/repo"
  mkdir -p "${repo}/opencode" "${repo}/go"
  cp "${ROOT}/versions.env" "${repo}/versions.env"
  cp "${ROOT}/setup.sh" "${repo}/setup.sh"
  cp "${ROOT}/opencode/install.sh" "${repo}/opencode/install.sh"
  cp "${ROOT}/opencode/opencode.json" "${repo}/opencode/opencode.json"
  cat > "${repo}/go/install.sh" <<'MARKER_EOF'
#!/bin/sh
echo "marker-go invoked" >> "$STUB_LOG"
exit 1
MARKER_EOF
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
  chmod +x "${repo}/go/install.sh" "${repo}/opencode/setup-director.sh" "${repo}/opencode/setup-ollama.sh"
}

# wsl2_meta — stands up a fixture kernel-identity host for setup-wsl2.sh
# (#806): the file names and layout the script derives from WSL_META_DIR,
# mirroring the #803 identity probes it imitates. Pass 1 (default) to also
# create the systemd run-dir — systemd already init, stage 3 resumes — or
# 0 for an idle distro, where stage 3 writes the conf and stops.
wsl2_meta() {
  local dir="${CASE_HOME}/wsl-meta"
  mkdir -p "${dir}"
  printf '5.15.167.4-microsoft-standard-WSL2\n' > "${dir}/osrelease"
  printf 'Linux version 5.15.167.4-microsoft-standard-WSL2 (gcc) #1 SMP\n' > "${dir}/version"
  if [ "${1:-1}" != 0 ]; then mkdir -p "${dir}/systemd"; fi
  printf '%s' "${dir}"
}

# wsl2_meta_native — the same fixture with a non-WSL kernel: stage-1
# detection must stop with the ./setup.sh pointer before stage 2.
wsl2_meta_native() {
  local dir="${CASE_HOME}/wsl-meta-native"
  mkdir -p "${dir}"
  printf '6.1.0-18-amd64\n' > "${dir}/osrelease"
  printf 'Linux version 6.1.0-18-amd64 (gcc) #1 SMP\n' > "${dir}/version"
  printf '%s' "${dir}"
}

# wsl2_repo — the repo-adjacent sub-scripts setup-wsl2.sh invokes are
# markers (mirror of setup_skip_repo): the observable contract is that the
# right sub-script ran from the right DIR, not what the installer does —
# the real installers are exercised in their own suites. The gh-app and
# gvisor markers carry exit knobs (the auth stop is exit 2 for real; the
# gvisor-provision failure is the unproven-downgrade route).
wsl2_repo() {
  local repo="${CASE_HOME}/repo"
  mkdir -p "${repo}/opencode" "${repo}/go" "${repo}/apt" "${repo}/docker"
  cp "${ROOT}/setup-wsl2.sh" "${repo}/setup-wsl2.sh"
  cp "${ROOT}/versions.env" "${repo}/versions.env"
  cat > "${repo}/opencode/install.sh" <<'MARKER_EOF'
#!/bin/sh
echo "marker-opencode-config invoked" >> "$STUB_LOG"
exit 0
MARKER_EOF
  cat > "${repo}/opencode/gh-app.sh" <<'MARKER_EOF'
#!/bin/sh
echo "marker-gh-app invoked" >> "$STUB_LOG"
exit "${STUB_GH_APP_RC:-0}"
MARKER_EOF
  cat > "${repo}/go/install.sh" <<'MARKER_EOF'
#!/bin/sh
echo "marker-go invoked" >> "$STUB_LOG"
exit 0
MARKER_EOF
  cat > "${repo}/apt/sources.sh" <<'MARKER_EOF'
#!/bin/sh
echo "marker-apt-sources invoked" >> "$STUB_LOG"
exit 0
MARKER_EOF
  cat > "${repo}/apt/install.sh" <<'MARKER_EOF'
#!/bin/sh
echo "marker-apt-install invoked" >> "$STUB_LOG"
exit 0
MARKER_EOF
  cat > "${repo}/docker/gvisor.sh" <<'MARKER_EOF'
#!/bin/sh
echo "marker-gvisor invoked" >> "$STUB_LOG"
exit "${STUB_GVISOR_RC:-0}"
MARKER_EOF
  chmod +x "${repo}/opencode/install.sh" "${repo}/opencode/gh-app.sh" \
    "${repo}/go/install.sh" "${repo}/apt/sources.sh" "${repo}/apt/install.sh" \
    "${repo}/docker/gvisor.sh"
}

# wsl2_stubs_full — the PATH tools setup-wsl2.sh touches at repo-adjacent
# stages: every case with a clean host PATH needs exactly this set to
# reach the end. Cases that test a specific absence (docker missing, gh
# missing) opt out of the matching stub.
wsl2_stubs_full() {
  stub_sudo_passthrough
  stub_apt_get
  stub_curl
  stub_go
  stub_make
  stub_factory
  stub_docker
}

case_setup_skip_both() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  setup_skip_repo
  SKIP_GO=1 SKIP_DIRECTOR=1 SKIP_PACKAGES=1 SKIP_OLLAMA=1 bash "${CASE_HOME}/repo/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "both SKIP exit 0"
  check_contains "${CASE_HOME}/out.log" "[go] SKIP_GO=1" "go skip message from setup.sh itself"
  check_contains "${CASE_HOME}/out.log" "[director] SKIP_DIRECTOR=1" "director skip message from setup.sh itself"
  check_contains "${CASE_HOME}/out.log" "[ollama] SKIP_OLLAMA=1" "ollama skip message from setup.sh itself"
  check_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap completes"
  check_not_contains "${STUB_LOG}" "marker-go invoked" "go sub-script not invoked"
  check_not_contains "${STUB_LOG}" "marker-director invoked" "director sub-script not invoked"
  check_not_contains "${STUB_LOG}" "marker-ollama invoked" "ollama sub-script not invoked"
  finish_case
}

# --- setup.sh git hooks (prek provisioning + wiring) -------------------------
# The hooks step must be self-provisioning: a bootstrap on a fresh machine
# has neither prek nor (necessarily) ~/.local/bin on PATH, so uv installs
# prek and setup.sh re-exports its bin dir. Everything here is stubbed:
# real prek would wire hooks into the actual repo tree (DIR points at it)
# and a real uv would hit the network mid-test.

case_setup_hooks_uv_provisions_and_wires() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  mv "${CASE_BIN}/prek" "${CASE_BIN}/prek.hidden"
  PATH="$(path_without prek)"
  export PATH
  setup_env
  local rc=$?
  check_rc 0 "${rc}" "uv provisioning path exits 0"
  check_contains "${CASE_HOME}/out.log" "installing via 'uv tool install prek'" "provisioning announced"
  check_contains "${CASE_HOME}/out.log" "prek installed via uv" "provisioning success reported"
  check_contains "${STUB_LOG}" "uv tool install prek" "uv invoked with the prek tool install"
  check_contains "${STUB_LOG}" "prek install" "git hook wired after provisioning"
  check_contains "${CASE_HOME}/out.log" "done: commits in" "wiring success reported"
  finish_case
}

case_setup_hooks_prek_present_skips_uv() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  setup_env
  local rc=$?
  check_rc 0 "${rc}" "prek-present path exits 0"
  check_not_contains "${STUB_LOG}" "uv tool" "uv not touched when prek already on PATH"
  check_contains "${STUB_LOG}" "prek install" "git hook wired"
  finish_case
}

case_setup_hooks_uv_fail_degrades() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  mv "${CASE_BIN}/prek" "${CASE_BIN}/prek.hidden"
  PATH="$(path_without prek)"
  export PATH
  STUB_UV_FAIL=1 setup_env
  local rc=$?
  check_rc 0 "${rc}" "failed provisioning still exits 0"
  check_contains "${STUB_LOG}" "uv tool install prek" "uv was attempted"
  check_contains "${CASE_HOME}/out.log" "WARN 'uv tool install prek' failed" "failure warns instead of aborting"
  check_contains "${CASE_HOME}/out.log" "SKIP prek not found on PATH" "gates degrade to CI-only"
  check_not_contains "${STUB_LOG}" "prek install" "no wiring when prek absent"
  finish_case
}

case_setup_hooks_no_uv_no_prek() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  mv "${CASE_BIN}/prek" "${CASE_BIN}/prek.hidden"
  mv "${CASE_BIN}/uv" "${CASE_BIN}/uv.hidden"
  PATH="$(path_without prek uv)"
  export PATH
  setup_env
  local rc=$?
  check_rc 0 "${rc}" "no prek and no uv exits 0"
  check_contains "${CASE_HOME}/out.log" "SKIP prek not found on PATH" "CI-only degradation message"
  check_not_contains "${STUB_LOG}" "uv tool" "no uv attempted when absent"
  check_not_contains "${STUB_LOG}" "prek install" "no wiring when prek absent"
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
  SKIP_GO=1 SKIP_DIRECTOR=1 SKIP_PACKAGES=1 bash "${CASE_HOME}/repo/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "ollama marker failure aborts setup.sh"
  check_contains "${CASE_HOME}/out.log" "[go] SKIP_GO=1" "go skip message"
  check_contains "${CASE_HOME}/out.log" "[director] SKIP_DIRECTOR=1" "director skip message"
  check_not_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap does not complete"
  check_not_contains "${STUB_LOG}" "marker-go invoked" "go sub-script not invoked"
  check_not_contains "${STUB_LOG}" "marker-director invoked" "director sub-script not invoked"
  check_contains "${STUB_LOG}" "marker-ollama invoked" "ollama sub-script invoked without SKIP_OLLAMA"
  finish_case
}

case_setup_no_skip_calls_go() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  setup_skip_repo
  # SKIP_GO is the only missing guard in this invocation: after the skipped
  # Director and packages steps, setup.sh must reach the go step itself.
  SKIP_DIRECTOR=1 SKIP_PACKAGES=1 bash "${CASE_HOME}/repo/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "go marker failure aborts setup.sh"
  check_contains "${STUB_LOG}" "marker-go invoked" "go sub-script invoked without SKIP_GO"
  check_not_contains "${STUB_LOG}" "marker-ollama invoked" "ollama sub-script not reached after go failure"
  check_not_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap does not complete"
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
  STUB_UNAME_S=Darwin SKIP_GO=1 SKIP_DIRECTOR=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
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
  STUB_UNAME_S=Darwin SKIP_GO=1 SKIP_DIRECTOR=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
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
  STUB_UNAME_S=Darwin STUB_BREW_BUNDLE_RC=1 SKIP_GO=1 SKIP_DIRECTOR=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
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
  STUB_UNAME_S=Darwin SKIP_PACKAGES=1 SKIP_GO=1 SKIP_DIRECTOR=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_PACKAGES=1 exits 0 on Darwin"
  check_contains "${CASE_HOME}/out.log" "SKIP_PACKAGES=1" "skip message"
  check_not_contains "${STUB_LOG}" "brew bundle" "no bundle attempted when skipped"
  finish_case
}

# --- go/install.sh + setup.sh go step ---------------------------------------

# Fixture for the go.dev downloads: a fake Go distribution (VERSION file +
# stub tools) and the release-manifest slice pinning its sha256. The digest
# is computed from the real tarball bytes, so go/install.sh's checksum step
# sees a genuine match — and a genuine mismatch when a case doctors the
# JSON. STUB_GO_PLATFORM (default linux-amd64) retargets the filename for
# the Darwin simulation.
go_fixture() {
  STUB_GO_PLATFORM="${STUB_GO_PLATFORM:-linux-amd64}"
  local root="${CASE_HOME}/go-fixture" sha
  mkdir -p "${root}/go/bin"
  printf 'go%s\n' "${GO_PIN}" > "${root}/go/VERSION"
  for tool in go gofmt; do
    printf '#!/bin/sh\necho "fixture-%s $*"\n' "${tool}" > "${root}/go/bin/${tool}"
    chmod +x "${root}/go/bin/${tool}"
  done
  STUB_GO_TARBALL="${CASE_HOME}/go${GO_PIN}.tar.gz"
  tar -C "${root}" -czf "${STUB_GO_TARBALL}" go
  sha="$(sha256sum "${STUB_GO_TARBALL}" | awk '{print $1}')"
  STUB_GO_JSON="${CASE_HOME}/dl.json"
  printf '[{"files":[{"filename":"go%s.%s.tar.gz","sha256":"%s"}]}]\n' \
    "${GO_PIN}" "${STUB_GO_PLATFORM}" "${sha}" > "${STUB_GO_JSON}"
  export STUB_GO_TARBALL STUB_GO_JSON
}

case_go_install_happy() {
  new_case
  stub_curl
  stub_sudo
  go_fixture
  GO_VERSION="${GO_PIN}" GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "fresh install exits 0"
  check_contains "${CASE_HOME}/out.log" "installed ${GO_PIN} at ${CASE_HOME}/go" "install reports the prefix"
  check_contains "${CASE_HOME}/out.log" "done: go${GO_PIN} at ${CASE_HOME}/go" "post-install version reads the new tree"
  check_contains "${STUB_LOG}" "go.dev/dl/?mode=json" "release manifest fetched"
  check_contains "${STUB_LOG}" "dl/go${GO_PIN}.linux-amd64.tar.gz" "pinned tarball downloaded"
  check_contains "${CASE_HOME}/go/VERSION" "go${GO_PIN}" "VERSION file carries the pin"
  if [ ! -L "${CASE_HOME}/bin/go" ] || [ ! -L "${CASE_HOME}/bin/gofmt" ]; then
    echo "  FAIL: PATH symlinks created" >&2
    CASE_FAILED=1
  fi
  "${CASE_HOME}/bin/go" version > "${CASE_HOME}/go-version.txt" 2>&1
  check_contains "${CASE_HOME}/go-version.txt" "fixture-go version" "symlink runs the installed go"
  finish_case
}

case_go_install_idempotent_force() {
  new_case
  stub_curl
  stub_sudo
  go_fixture
  GO_VERSION="${GO_PIN}" GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out1.log" 2>&1
  check_rc 0 "$?" "first install exits 0"
  GO_VERSION="${GO_PIN}" GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out2.log" 2>&1
  check_rc 0 "$?" "reinstall at the pin exits 0"
  check_contains "${CASE_HOME}/out2.log" "already at go${GO_PIN} — skipping install" "pin version short-circuits"
  check_not_contains "${CASE_HOME}/out2.log" "installed ${GO_PIN} at" "no reinstall at the pin"
  GO_VERSION="${GO_PIN}" FORCE_GO=1 GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out3.log" 2>&1
  check_rc 0 "$?" "FORCE_GO reinstall exits 0"
  check_contains "${CASE_HOME}/out3.log" "replacing go${GO_PIN} with go${GO_PIN}" "FORCE_GO notes the replacement"
  check_contains "${CASE_HOME}/out3.log" "installed ${GO_PIN} at" "FORCE_GO installs again"
  finish_case
}

case_go_install_sha_mismatch() {
  new_case
  stub_curl
  stub_sudo
  go_fixture
  printf '[{"files":[{"filename":"go%s.linux-amd64.tar.gz","sha256":"%064d"}]}]\n' "${GO_PIN}" 0 \
    > "${STUB_GO_JSON}"
  GO_VERSION="${GO_PIN}" GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "checksum mismatch aborts"
  check_contains "${CASE_HOME}/out.log" "checksum mismatch" "mismatch is reported"
  check_not_contains "${CASE_HOME}/out.log" "installed ${GO_PIN} at" "nothing installed"
  if [ -e "${CASE_HOME}/go" ]; then
    echo "  FAIL: no go prefix directory after a failed checksum" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_go_install_dry_run() {
  new_case
  stub_curl
  stub_sudo
  go_fixture
  GO_VERSION="${GO_PIN}" GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" --dry-run > "${CASE_HOME}/out1.log" 2>&1
  check_rc 0 "$?" "dry-run exits 0"
  check_contains "${CASE_HOME}/out1.log" "curl -fsSL --retry 3 -o <tmp>/go${GO_PIN}.linux-amd64.tar.gz" "plan shows the tarball URL"
  check_contains "${CASE_HOME}/out1.log" "sha256 check of <tmp>/go${GO_PIN}.linux-amd64.tar.gz" "plan shows the checksum step"
  check_contains "${CASE_HOME}/out1.log" "ln -sfn ${CASE_HOME}/go/bin/go ${CASE_HOME}/bin/go" "plan shows the PATH symlink"
  check_not_contains "${STUB_LOG}" "go.dev" "dry-run fetches nothing"
  if [ -e "${CASE_HOME}/go" ]; then
    echo "  FAIL: dry-run installed nothing" >&2
    CASE_FAILED=1
  fi
  GO_VERSION="${GO_PIN}" GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out2.log" 2>&1
  check_rc 0 "$?" "real install after the dry run exits 0"
  GO_VERSION="${GO_PIN}" GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" --dry-run > "${CASE_HOME}/out3.log" 2>&1
  check_rc 0 "$?" "dry-run at the pin exits 0"
  check_contains "${CASE_HOME}/out3.log" "# ${CASE_HOME}/go is go${GO_PIN} — download/install would be skipped" "dry-run reports the skip"
  finish_case
}

case_go_install_darwin() {
  new_case
  stub_curl
  stub_sudo
  stub_uname
  STUB_GO_PLATFORM=darwin-arm64 go_fixture
  GO_VERSION="${GO_PIN}" STUB_UNAME_S=Darwin STUB_UNAME_M=arm64 \
    GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "darwin install exits 0"
  check_contains "${STUB_LOG}" "dl/go${GO_PIN}.darwin-arm64.tar.gz" "darwin tarball name from uname"
  check_contains "${CASE_HOME}/out.log" "installed ${GO_PIN} at ${CASE_HOME}/go" "darwin install lands the toolchain"
  finish_case
}

case_go_skip_install_symlinks() {
  new_case
  stub_curl
  stub_sudo
  GO_VERSION="${GO_PIN}" GO_SKIP_INSTALL=1 GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out1.log" 2>&1
  check_rc 0 "$?" "GO_SKIP_INSTALL with nothing installed exits 0"
  check_contains "${CASE_HOME}/out1.log" "symlinks only" "missing prefix warns about symlinks only"
  check_not_contains "${STUB_LOG}" "go.dev" "GO_SKIP_INSTALL downloads nothing"
  if [ ! -L "${CASE_HOME}/bin/go" ]; then
    echo "  FAIL: PATH symlink still written with GO_SKIP_INSTALL" >&2
    CASE_FAILED=1
  fi
  mkdir -p "${CASE_HOME}/go"
  printf 'go%s\n' "${GO_PIN}" > "${CASE_HOME}/go/VERSION"
  GO_VERSION="${GO_PIN}" GO_SKIP_INSTALL=1 GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out2.log" 2>&1
  check_rc 0 "$?" "GO_SKIP_INSTALL at the pin exits 0"
  check_not_contains "${CASE_HOME}/out2.log" "WARN" "no warning when the prefix already matches"
  finish_case
}

case_go_bin_dir_none() {
  new_case
  stub_curl
  stub_sudo
  go_fixture
  GO_VERSION="${GO_PIN}" GO_BIN_DIR=none GO_PREFIX="${CASE_HOME}/go" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "GO_BIN_DIR=none install exits 0"
  check_contains "${CASE_HOME}/out.log" "GO_BIN_DIR=none — skipping PATH symlinks" "none reports the skip"
  check_contains "${CASE_HOME}/out.log" "installed ${GO_PIN} at" "toolchain still installs"
  if [ -e "${CASE_HOME}/bin" ]; then
    echo "  FAIL: no bin directory with GO_BIN_DIR=none" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_setup_go_toolchain() {
  new_case
  PATH="$(path_without opencode)"
  export PATH
  stub_curl
  stub_dpkg
  stub_sudo
  go_fixture
  GO_VERSION="${GO_PIN}" GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    SKIP_DIRECTOR=1 SKIP_PACKAGES=1 SKIP_OLLAMA=1 \
    bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "bootstrap with the go step exits 0"
  check_contains "${CASE_HOME}/out.log" "installing pinned toolchain go${GO_PIN}" "setup runs the go step"
  check_contains "${CASE_HOME}/out.log" "installed ${GO_PIN} at ${CASE_HOME}/go" "toolchain lands under GO_PREFIX"
  check_contains "${CASE_HOME}/go/VERSION" "go${GO_PIN}" "pinned VERSION installed"
  check_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap completes"
  finish_case
}

# --- setup-director.sh ------------------------------------------------------
director_fixture() {
  local repo="${CASE_HOME}/director-repo"
  mkdir -p "${repo}/opencode" "${CASE_HOME}/legacy"
  cp "${ROOT}/versions.env" "${ROOT}/sync.sh" "${ROOT}/setup.sh" "${repo}/"
  cp "${ROOT}/opencode/install.sh" "${ROOT}/opencode/opencode.json" "${repo}/opencode/"
  sed "s|/usr/local/bin/director|${CASE_HOME}/legacy/director|g" \
    "${ROOT}/opencode/setup-director.sh" > "${repo}/opencode/setup-director.sh"
  chmod +x "${repo}/opencode/setup-director.sh"
  DIRECTOR_SETUP_SCRIPT="${repo}/opencode/setup-director.sh"
}
director_legacy_fixture() {
  director_fixture
  stub_director
  stub_curl
  stub_sudo
  export STUB_DIRECTOR_LEGACY="${CASE_HOME}/legacy/director"
  cat > "${STUB_DIRECTOR_LEGACY}" <<'LEGACY_EOF'
#!/bin/sh
case "${1:-}" in
  version) printf '%s\n' "${STUB_LEGACY_VERSION:-director v1.14.0}" ;;
  *) exit 1 ;;
esac
LEGACY_EOF
  chmod +x "${STUB_DIRECTOR_LEGACY}"
}

case_director_legacy_refuse() {
  new_case
  director_legacy_fixture
  FORCE_DIRECTOR=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  check_rc 1 "$?" "legacy deletion requires explicit opt-in"
  check_contains "${CASE_HOME}/out.log" "DIRECTOR_CLEANUP_LEGACY=1" "actionable opt-in hint"
  check_contains "${CASE_HOME}/out.log" "${STUB_DIRECTOR_LEGACY} (1.14.0" "legacy path and version reported"
  check_not_contains "${STUB_LOG}" "fake-director-installer" "no reinstall loop"
  check_not_contains "${STUB_LOG}" "sudo" "no privilege escalation without opt-in"
  check_rc 0 "$([ -x "${STUB_DIRECTOR_LEGACY}" ]; printf '%s' "$?")" "legacy binary remains"
  finish_case
}

case_director_legacy_cleanup() {
  new_case
  director_legacy_fixture
  PATH="${CASE_HOME}/legacy:${HOME}/.local/bin:${PATH}" \
    DIRECTOR_CLEANUP_LEGACY=1 FORCE_DIRECTOR=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "opt-in cleanup succeeds"
  check_contains "${CASE_HOME}/out.log" "Deleting stale Director binary:" "deletion is announced"
  check_not_contains "${STUB_LOG}" "fake-director-installer" "pinned canonical avoids reinstall even when forced"
  check_not_contains "${STUB_LOG}" "sudo" "writable legacy directory needs no sudo"
  ls -A "${CASE_HOME}/legacy" > "${CASE_HOME}/legacy.list"
  check_empty "${CASE_HOME}/legacy.list" "legacy binary removed without a backup"
  DIRECTOR_CLEANUP_LEGACY=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/again.log" 2>&1
  check_rc 0 "$?" "second setup is a no-op"
  check_not_contains "${CASE_HOME}/again.log" "Deleting" "second run does not repeat deletion"
  check_not_contains "${STUB_LOG}" "fake-director-installer" "second run does not install"
  finish_case
}

case_director_legacy_permissions() {
  new_case
  if [ "$(id -u)" = "0" ]; then return 125; fi
  director_legacy_fixture
  chmod 555 "${CASE_HOME}/legacy"
  DIRECTOR_CLEANUP_LEGACY=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  chmod 755 "${CASE_HOME}/legacy"
  check_rc 1 "${rc}" "sudo failure aborts cleanup"
  check_contains "${STUB_LOG}" "sudo rm -- ${STUB_DIRECTOR_LEGACY}" "sudo limited to authorized legacy path"
  check_contains "${CASE_HOME}/out.log" "sudo permission is required" "permission failure is actionable"
  check_rc 0 "$([ -x "${STUB_DIRECTOR_LEGACY}" ]; printf '%s' "$?")" "failed cleanup preserves legacy"
  finish_case
}

case_director_legacy_sudo() {
  new_case
  if [ "$(id -u)" = "0" ]; then return 125; fi
  director_legacy_fixture
  cat > "${CASE_BIN}/sudo" <<'SUDO_EOF'
#!/bin/sh
echo "sudo $*" >> "$STUB_LOG"
[ "$*" = "rm -- ${STUB_DIRECTOR_LEGACY}" ] || exit 1
chmod 755 "$(dirname "${STUB_DIRECTOR_LEGACY}")" || exit 1
exec /bin/rm -- "${STUB_DIRECTOR_LEGACY}"
SUDO_EOF
  chmod 555 "${CASE_HOME}/legacy"
  DIRECTOR_CLEANUP_LEGACY=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  chmod 755 "${CASE_HOME}/legacy"
  check_rc 0 "${rc}" "stubbed privilege escalation permits cleanup"
  check_contains "${STUB_LOG}" "sudo rm -- ${STUB_DIRECTOR_LEGACY}" "only legacy path passed to sudo"
  ls -A "${CASE_HOME}/legacy" > "${CASE_HOME}/legacy.list"
  check_empty "${CASE_HOME}/legacy.list" "sudo cleanup leaves no backup"
  finish_case
}

case_director_legacy_install_replacement() {
  new_case
  director_legacy_fixture
  mv "${HOME}/.local/bin/director" "${CASE_HOME}/original-director"
  PATH="${CASE_HOME}/legacy:${HOME}/.local/bin:${PATH}" \
    DIRECTOR_CLEANUP_LEGACY=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "missing canonical is installed before cleanup"
  check_contains "${STUB_LOG}" "fake-director-installer args: --version ${DIRECTOR_PIN}" "replacement install uses pin"
  check_line_order "${CASE_HOME}/out.log" "Installing Director" "Deleting stale" "install precedes deletion"
  check_rc 0 "$([ -x "${HOME}/.local/bin/director" ]; printf '%s' "$?")" "canonical replacement remains"
  ls -A "${CASE_HOME}/legacy" > "${CASE_HOME}/legacy.list"
  check_empty "${CASE_HOME}/legacy.list" "legacy deleted only after replacement"
  finish_case
}

case_director_legacy_preserve() {
  new_case
  director_legacy_fixture
  cat > "${CASE_BIN}/curl" <<'CURL_EOF'
#!/bin/sh
echo 'exit 0'
CURL_EOF
  local version
  for version in "director version ${DIRECTOR_PIN}" "director version v999.0.0" "unknown" "director version v1.14.0-dev" "v18446744073709551617.0.0"; do
    STUB_LEGACY_VERSION="${version}" DIRECTOR_CLEANUP_LEGACY=1 \
      bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
    check_rc_nonzero "$?" "unhealthy preserved duplicate still fails verification"
    check_not_contains "${CASE_HOME}/out.log" "Deleting stale" "equal/newer/unknown versions are never deleted"
    check_rc 0 "$([ -x "${STUB_DIRECTOR_LEGACY}" ]; printf '%s' "$?")" "unapproved version remains"
  done
  finish_case
}

case_director_legacy_bad_replacement() {
  new_case
  director_legacy_fixture
  export STUB_DIRECTOR_VERSION_OUTPUT="director version v1.0.0"
  cat > "${CASE_BIN}/curl" <<'CURL_EOF'
#!/bin/sh
echo 'exit 0'
CURL_EOF
  DIRECTOR_CLEANUP_LEGACY=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  check_rc 1 "$?" "unpinned replacement blocks cleanup"
  check_contains "${CASE_HOME}/out.log" "refusing legacy cleanup" "explains replacement guard"
  check_rc 0 "$([ -x "${STUB_DIRECTOR_LEGACY}" ]; printf '%s' "$?")" "legacy preserved without verified replacement"
  finish_case
}

case_director_shadowing() {
  new_case
  director_fixture
  stub_director
  mkdir -p "${CASE_HOME}/shadow"
  cp "${HOME}/.local/bin/director" "${CASE_HOME}/shadow/director"
  PATH="${CASE_HOME}/shadow:${PATH}" bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  check_rc 1 "$?" "unrelated shadowing is not silently accepted"
  check_contains "${CASE_HOME}/out.log" "shadows ${HOME}/.local/bin/director" "diagnostic names canonical path"
  finish_case
}

case_director_legacy_same_file() {
  new_case
  director_fixture
  stub_director
  ln -s "${HOME}/.local/bin/director" "${CASE_HOME}/legacy/director"
  DIRECTOR_CLEANUP_LEGACY=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "same-file alias remains safe"
  check_symlink_to "${CASE_HOME}/legacy/director" "${HOME}/.local/bin/director" "canonical alias is not deleted"
  finish_case
}

case_sync_director_legacy() {
  new_case
  director_legacy_fixture
  stub_opencode
  export SKIP_CANVAS=1 SKIP_WEB=1 SKIP_QUEUE=1 SKIP_IMAGES=1
  DIRECTOR_CLEANUP_LEGACY=1 bash "${CASE_HOME}/director-repo/sync.sh" --check > "${CASE_HOME}/check.log" 2>&1
  check_rc 1 "$?" "check-only reports failed health"
  check_contains "${CASE_HOME}/check.log" "incompatible legacy Director:" "doctor stderr survives sync"
  check_rc 0 "$([ -x "${STUB_DIRECTOR_LEGACY}" ]; printf '%s' "$?")" "check-only never deletes even with opt-in"
  check_not_contains "${STUB_LOG}" "fake-director-installer" "check-only never installs"
  DIRECTOR_CLEANUP_LEGACY=1 bash "${CASE_HOME}/director-repo/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "sync passes opt-in through setup"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "sync recheck succeeds"
  check_not_contains "${STUB_LOG}" "fake-director-installer" "sync avoids reinstalling pinned canonical"
  bash "${CASE_HOME}/director-repo/sync.sh" > "${CASE_HOME}/again.log" 2>&1
  check_rc 0 "$?" "second sync succeeds without opt-in"
  check_not_contains "${CASE_HOME}/again.log" "aligning" "second sync is a no-op"
  finish_case
}

case_director_skip_pinned() {
  new_case
  director_fixture
  stub_director
  bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "healthy pinned install exits 0"
  check_contains "${CASE_HOME}/out.log" "already installed and healthy" "healthy message"
  check_not_contains "${STUB_LOG}" "raw.githubusercontent.com" "no installer download when healthy"
  finish_case
}

case_director_drift() {
  new_case
  director_fixture
  stub_curl
  stub_director
  STUB_DIRECTOR_VERSION_OUTPUT="director version v1.20.0" bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "drift path exits 0"
  check_contains "${STUB_LOG}" "fake-director-installer args: --version ${DIRECTOR_PIN}" "drifted canonical binary is aligned"
  finish_case
}

case_director_force_reinstall() {
  new_case
  director_fixture
  stub_curl
  stub_director
  STUB_DIRECTOR_VERSION_OUTPUT="director version v1.20.0" FORCE_DIRECTOR=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "FORCE_DIRECTOR reinstall exits 0"
  check_contains "${CASE_HOME}/out.log" "FORCE_DIRECTOR=1" "force message"
  check_contains "${STUB_LOG}" "fake-director-installer args: --version ${DIRECTOR_PIN}" "installer receives the pinned version"
  check_not_contains "${STUB_LOG}" "install --opencode" "no installer opencode wiring on reinstall"
  check_contains "${CASE_HOME}/out.log" "Director is set up" "setup completes"
  finish_case
}

case_director_fresh() {
  new_case
  director_fixture
  PATH="$(path_without director)"
  export PATH
  stub_curl
  bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "fresh install exits 0"
  check_contains "${STUB_LOG}" "fake-director-installer args: --version ${DIRECTOR_PIN}" "installer receives the pinned version"
  check_not_contains "${STUB_LOG}" "install --opencode" "leaves the opencode wiring to the repo"
  check_contains "${CASE_HOME}/out.log" "Director is set up" "setup message"
  finish_case
}

case_director_skip() {
  new_case
  director_fixture
  stub_director
  SKIP_DIRECTOR=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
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
  director_fixture
  PATH="$(path_without director)"
  export PATH
  stub_curl
  stub_uname
  STUB_UNAME_S=Darwin STUB_UNAME_M=arm64 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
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

case_oc_tokens_title_filter() {
  new_case
  local db="${CASE_HOME}/title.db"
  build_db "${db}" <<'SQL_EOF'
CREATE TABLE session_v2(id TEXT, title TEXT, agent TEXT, model TEXT, tokens_input INT, tokens_output INT, tokens_cache_read INT, time_created INT, time_updated INT);
CREATE TABLE session_message(session_id TEXT, type TEXT);
INSERT INTO session_v2 VALUES('s1','mlhamel--factory #99: conflicts','build','claude-x',500,50,50,NOW_MS-3600000,NOW_MS);
INSERT INTO session_message VALUES('s1','user');
INSERT INTO session_message VALUES('s1','assistant');
INSERT INTO session_v2 VALUES('s2','other work','build','claude-x',200,20,20,NOW_MS-7200000,NOW_MS);
INSERT INTO session_message VALUES('s2','user');
INSERT INTO session_message VALUES('s2','assistant');
SQL_EOF
  bash "${ROOT}/opencode/bin/oc-tokens" --db "${db}" --title "factory #99: conflicts" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "title-filtered run exits 0"
  check_contains "${CASE_HOME}/out.log" "Matched: 1 session(s)" "only the matching session is counted"
  check_contains "${CASE_HOME}/out.log" "factory #99: conflicts" "the matching session is listed"
  check_not_contains "${CASE_HOME}/out.log" "other work" "the non-matching session is not listed"
  bash "${ROOT}/opencode/bin/oc-tokens" --db "${db}" --title "nothing matches this" > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  rc=$?
  check_rc 0 "${rc}" "zero-match run exits 0"
  check_empty "${CASE_HOME}/out2.log" "zero-match run prints nothing on stdout"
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

case_oc_tokens_env_title_guard() {
  new_case
  local db="${CASE_HOME}/guard.db"
  build_db "${db}" <<'SQL_EOF'
CREATE TABLE session_v2(id TEXT, title TEXT, agent TEXT, model TEXT, tokens_input INT, tokens_output INT, tokens_cache_read INT, time_created INT, time_updated INT);
CREATE TABLE session_message(session_id TEXT, type TEXT);
INSERT INTO session_v2 VALUES('g1','Guard One','build','claude-x',420,42,42,NOW_MS-3600000,NOW_MS);
INSERT INTO session_message VALUES('g1','user');
INSERT INTO session_message VALUES('g1','assistant');
INSERT INTO session_v2 VALUES('g2','other work','build','claude-x',260,26,26,NOW_MS-7200000,NOW_MS);
INSERT INTO session_message VALUES('g2','user');
INSERT INTO session_message VALUES('g2','assistant');
SQL_EOF
  # #676 regression (fix in 8d7df62 for #670): the drainer exports
  # TITLE=<issue title> into every session, and before the script-side init
  # any ambient value acted as an implicit --title filter — emptying the
  # report and returning 0 whenever it matched nothing. TITLE below replays
  # the drainer's literal shape (docker/session-run.sh passes the claimed
  # issue's title, e.g. "queue #42 (docker proto)"); it matches no
  # fixture session.
  TITLE="queue #42 (docker proto)" \
    bash "${ROOT}/opencode/bin/oc-tokens" --db "${db}" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "ambient-TITLE run exits 0"
  check_contains "${CASE_HOME}/out.log" "Total: 2 sessions" "an ambient TITLE is not an implicit --title filter"
  check_contains "${CASE_HOME}/out.log" "Guard One" "both sessions survive the ambient TITLE"
  check_contains "${CASE_HOME}/out.log" "other work" "the non-matching title is still listed"
  # Byte-parity: with --title absent the TITLE-bearing run must print
  # exactly what a clean run prints.
  bash "${ROOT}/opencode/bin/oc-tokens" --db "${db}" > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  if cmp -s "${CASE_HOME}/out.log" "${CASE_HOME}/out2.log"; then
    :
  else
    echo "  FAIL: ambient TITLE changed the no-flag report" >&2
    CASE_FAILED=1
  fi
  check_empty "${CASE_HOME}/err.log" "stderr clean under an ambient TITLE"
  check_empty "${CASE_HOME}/err2.log" "stderr clean on the clean run"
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
# emulate sudo's own argv handling: every leading option (-n, -E, ...)
# is consumed before the command is exec'd, so `sudo -n true` and
# `sudo -n env VAR=1 cmd` pass through exactly like `sudo cmd` does.
while [ "$#" -gt 0 ]; do
  case "$1" in
    -*) shift ;;
    *) break ;;
  esac
done
exec "$@"
SUDO_EOF
  chmod +x "${CASE_BIN}/sudo"
}

# stub_sudo_locked — a sudo stub that emulates a host where passwordless
# sudo is unavailable (`sudo -n` fails the way a locked-down sudoers
# does): every invocation is refused, nothing is ever exec'd. Cases
# using it assert that sync warns instead of delegating — no
# escalation, no installer run, no restart crosses the harness.
stub_sudo_locked() {
  cat > "${CASE_BIN}/sudo" <<'SUDO_EOF'
#!/bin/sh
echo "sudo $*" >> "$STUB_LOG"
exit 1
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

# --- cmd/factory Go sign e2e --------------------------------------------------
#
# The banner * cases drive banner.sh; these drive the Go binary's
# (internal/banner) sign through the real cmd/factory build so the
# showSign(os.Stdout) + topUsage wiring in main.go's bare-invocation branch
# cannot drift silently. The gate's Go unit tests stub isTTY; here the real
# terminal probe runs under script(1) (see require_ptty) or with stdout
# piped, so only genuine TTY/NO_COLOR behavior passes. The pty shapes the
# assertable bytes: script merges stdout+stderr, so a stderr-only claim
# (unknown verb) redirects stderr into a file inside the pty, and every
# byte-compare strips the pty's CR line endings first (verified matrix from
# the #202/#215 sessions: 7 ESC-bearing lines, 18 hits of `38;5;2..`, usage
# right after the tagline). Embedding CASE_HOME paths inside the `script -c`
# strings is safe because CASE_HOME is a bare mktemp path: no spaces,
# metacharacters or quotes. The ESC/palette counts double as a regression
# lock on the #202 steampunk palette: they break the moment a glyph color
# code changes.

require_gobuild() {
  # The cases build ./cmd/factory like the Makefile does. No go toolchain
  # at all means the cases skip instead of failing spuriously; a present
  # but broken toolchain still fails the build loudly (a wrong version
  # against go.mod is a real failure, not a missing prerequisite).
  if [ -x /usr/local/go/bin/go ] || command -v go >/dev/null 2>&1; then
    return 0
  fi
  echo "SKIP: no go toolchain; factory-sign cases require building cmd/factory"
  return 125
}

build_factory() {
  # Builds ./cmd/factory like the Makefile's build rule; the subshell is
  # the last command, so the build's exit status is the function's —
  # callers must check_rc it immediately.
  local go out="$1"
  if [ -x /usr/local/go/bin/go ]; then
    go=/usr/local/go/bin/go
  else
    go="$(command -v go)"
  fi
  ( cd "${ROOT}" && CGO_ENABLED=0 "${go}" build -trimpath -o "${out}" ./cmd/factory )
}

check_zero_esc() {
  local file="$1" desc="$2" count
  count="$(grep -c "$(printf '\033')" "${file}")"
  if [ "${count}" -eq 0 ]; then
    return 0
  fi
  echo "  FAIL: ${desc} (want zero ANSI escapes, got ${count} lines)" >&2
  CASE_FAILED=1
}

check_count() {
  local file="$1" re="$2" options="$3" want="$4" desc="$5" got
  if [ "${options}" = "-o" ]; then
    got="$(grep -oE -- "${re}" "${file}" | awk '{ n += 1 } END { print n + 0 }')"
  else
    got="$(grep -cE -- "${re}" "${file}")"
  fi
  if [ "${got}" = "${want}" ]; then
    return 0
  fi
  echo "  FAIL: ${desc} (want ${want}, got ${got})" >&2
  CASE_FAILED=1
}

case_factory_sign_plain() {
  new_case
  require_gobuild
  build_factory "${CASE_HOME}/factory"
  check_rc 0 "$?" "cmd/factory builds"
  # Bare invocation with stdout captured: the sign is suppressed and stdout
  # carries exactly the plain topUsage text — byte-identical to `factory -h`.
  "${CASE_HOME}/factory" > "${CASE_HOME}/bare.out" 2> "${CASE_HOME}/bare.err"
  check_rc 2 "$?" "bare invocation exits 2 with stdout captured"
  check_empty "${CASE_HOME}/bare.err" "bare invocation writes nothing to stderr"
  check_not_contains "${CASE_HOME}/bare.out" "agent canvas" "captured bare invocation renders no sign"
  "${CASE_HOME}/factory" -h > "${CASE_HOME}/help.out" 2> "${CASE_HOME}/help.err"
  check_rc 0 "$?" "-h exits 0 with stdout captured"
  if cmp -s "${CASE_HOME}/bare.out" "${CASE_HOME}/help.out"; then
    :
  else
    echo "  FAIL: captured bare output is not the plain topUsage (-h) text" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_factory_sign_pty() {
  new_case
  require_ptty
  require_gobuild
  build_factory "${CASE_HOME}/factory"
  check_rc 0 "$?" "cmd/factory builds"
  # Bare invocation on a real pty: terminal probe runs for true, so the
  # 6 glyph rows plus the tagline carry their sign escapes and the
  # grouped #697 help follows — group labels and command names in the
  # Heading role, the flags tail and pointer lines dim, usage and
  # description plain behind the plain first usage line, and the
  # process keeps its routing exit 2.
  script -qec "\"${CASE_HOME}/factory\"" /dev/null > "${CASE_HOME}/bare.raw"
  check_rc 2 "$?" "bare invocation exits 2 on a pty"
  tr -d '\r' < "${CASE_HOME}/bare.raw" > "${CASE_HOME}/bare.log"
  check_contains "${CASE_HOME}/bare.log" "agent canvas" "the sign renders on a pty"
  check_line_order "${CASE_HOME}/bare.log" "agent canvas" "usage: factory {setup|triage|changelog}" "plain usage follows the tagline"
  # #202/#697 verification matrix: 13 ESC-bearing lines — the sign's
  # 6 glyph rows + tagline (the tagline's 90m carries no 38;5) plus the
  # help's 6 colored lines (flags tail, 3 group rows, 2 pointers), all
  # 12 38;5 lines; 44 hits of 38;5;2.. (the warm 2xx codes: sign's
  # f/a/y at 18 — 3 per row x 6 rows — plus the help's 26 spans: 1 flag
  # tail + 23 command/label tokens across the 3 group rows + 2 pointer
  # lines).
  check_count "${CASE_HOME}/bare.log" "$(printf '\033')" "" 13 "6 glyph rows + tagline + 6 help lines carry escapes"
  check_count "${CASE_HOME}/bare.log" '38;5;' "" 12 "exactly the 6 glyph rows and 6 help lines use the 38;5 palette"
  check_count "${CASE_HOME}/bare.log" '38;5;2..' "-o" 44 "warm codes hit 18 times in the sign, 26 in the help"
  # `factory -h` on a pty is colored now: the grouped help with its
  # Heading/Dim spans — usage line and description plain, groups in
  # daily/manual/admin order, the per-command pointer present — and
  # exit 0, still without the sign.
  script -qec "\"${CASE_HOME}/factory\" -h" /dev/null > "${CASE_HOME}/help.raw"
  check_rc 0 "$?" "-h exits 0 on a pty"
  tr -d '\r' < "${CASE_HOME}/help.raw" > "${CASE_HOME}/help.log"
  check_contains "${CASE_HOME}/help.log" "usage: factory {setup|triage|changelog}" "-h prints the usage"
  check_count "${CASE_HOME}/help.log" "$(printf '\033')" "" 6 "help on a pty carries exactly its 6 colored lines"
  check_count "${CASE_HOME}/help.log" '38;5;2..' "-o" 26 "help tokens wear 26 warm-code spans"
  check_line_order "${CASE_HOME}/help.log" "daily:" "manual:" "admin:" "groups render in daily/manual/admin order"
  check_contains "${CASE_HOME}/help.log" "try 'factory <command> --help'" "-h points at the per-command help"
  # NO_COLOR=1 on a pty: the gate closes for both the sign and the
  # help — bare is the sign-suppressed plain topUsage and NO_COLOR -h
  # the same help, the two byte-identical once the pty CRs are stripped.
  script -qec "NO_COLOR=1 \"${CASE_HOME}/factory\"" /dev/null > "${CASE_HOME}/nocolor.raw"
  check_rc 2 "$?" "NO_COLOR=1 bare invocation exits 2 on a pty"
  tr -d '\r' < "${CASE_HOME}/nocolor.raw" > "${CASE_HOME}/nocolor.log"
  check_zero_esc "${CASE_HOME}/nocolor.log" "NO_COLOR suppresses sign and help color on a pty"
  script -qec "NO_COLOR=1 \"${CASE_HOME}/factory\" -h" /dev/null > "${CASE_HOME}/nc-help.raw"
  check_rc 0 "$?" "NO_COLOR=1 -h exits 0 on a pty"
  tr -d '\r' < "${CASE_HOME}/nc-help.raw" > "${CASE_HOME}/nc-help.log"
  check_zero_esc "${CASE_HOME}/nc-help.log" "NO_COLOR -h on a pty stays plain"
  if cmp -s "${CASE_HOME}/nocolor.log" "${CASE_HOME}/nc-help.log"; then
    :
  else
    echo "  FAIL: NO_COLOR bare output is not the plain topUsage (-h) text" >&2
    CASE_FAILED=1
  fi
  # Unknown verb: usage lands on stderr (redirected out of the pty so it is
  # assertable); stdout stays empty — a wrongly rendered sign would show.
  script -qec "\"${CASE_HOME}/factory\" bogus 2>\"${CASE_HOME}/bogus.err\"" /dev/null > "${CASE_HOME}/bogus.raw"
  check_rc 2 "$?" "unknown verb exits 2 on a pty"
  check_empty "${CASE_HOME}/bogus.raw" "unknown verb renders nothing on pty stdout"
  check_contains "${CASE_HOME}/bogus.err" "usage: factory {setup|triage|changelog}" "unknown verb prints usage on stderr"
  check_not_contains "${CASE_HOME}/bogus.err" "agent canvas" "no sign on stderr"
  finish_case
}

# --- sync cases (sync.sh / make sync) ---------------------------------------

case_sync_all_aligned() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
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
  seed_image_stamps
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
  director_fixture
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  export STUB_DIRECTOR_VERSION_OUTPUT="director version v1.20.0"
  export STUB_LAND_DIRECTOR=1
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${CASE_HOME}/director-repo/sync.sh" > "${CASE_HOME}/out.log" 2>&1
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
  seed_image_stamps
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
  seed_image_stamps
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
  seed_image_stamps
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
  seed_image_stamps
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
  check_contains "${CASE_HOME}/out.log" "[images] SKIP docker not available — skipping (a broken sync never breaks a session)" "images skip is announced with the canvas one"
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
  seed_image_stamps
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

case_sync_images_noop_when_pin_unchanged() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync exits 0 when images already match the pin"
  check_contains "${CASE_HOME}/out.log" "[images] aligned: factory-queue-base:${OPENCODE_PIN}" "the base layer probes aligned"
  check_contains "${CASE_HOME}/out.log" "[images] aligned: factory-queue-factory:${OPENCODE_PIN}" "the repo layer probes aligned"
  check_not_contains "${STUB_LOG}" "docker build" "unchanged pin + present images rebuild nothing"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "final line unchanged"
  finish_case
}

case_sync_images_rebuild_when_pin_moves() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  printf '%s\n' "1.2.3" > "${HOME}/.local/share/factory/docker/base.stamp"
  printf '%s\n' "1.2.3" > "${HOME}/.local/share/factory/docker/factory.stamp"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a moved pin rebuilds and re-lands"
  check_contains "${CASE_HOME}/out.log" "[images] drift: factory-queue-base:${OPENCODE_PIN} was stamped 1.2.3 — the pinned tag is ${OPENCODE_PIN}" "the stale stamp is named"
  check_contains "${CASE_HOME}/out.log" "[images] aligning: building the session images at factory (docker/build.sh)..." "the rebuild is dispatched"
  check_contains "${STUB_LOG}" "docker build" "docker/build.sh ran"
  check_contains "${HOME}/.local/share/factory/docker/base.stamp" "${OPENCODE_PIN}" "base stamp refreshed to the pin"
  check_contains "${HOME}/.local/share/factory/docker/factory.stamp" "${OPENCODE_PIN}" "repo stamp refreshed to the pin"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "final line unchanged"
  finish_case
}

case_sync_images_never_built_converges() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a machine that never built the images converges"
  check_contains "${CASE_HOME}/out.log" "[images] drift: no stamp for factory-queue-base:${OPENCODE_PIN} — never built for this machine" "the absence is named"
  check_contains "${CASE_HOME}/out.log" "[images] aligning: building the session images at factory (docker/build.sh)..." "the build is dispatched"
  check_contains "${STUB_LOG}" "docker build" "docker/build.sh ran"
  check_contains "${HOME}/.local/share/factory/docker/base.stamp" "${OPENCODE_PIN}" "base stamp lands after the build"
  check_contains "${HOME}/.local/share/factory/docker/factory.stamp" "${OPENCODE_PIN}" "repo stamp lands after the build"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "final line unchanged"
  finish_case
}

case_sync_images_gc_heals() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  export STUB_DOCKER_PS_A="openhands-canvas"
  export STUB_DOCKER_MISSING_IMAGES="factory-queue-factory:${OPENCODE_PIN}"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 1 "${rc}" "an image the rebuild does not restore is still drift"
  check_contains "${CASE_HOME}/out.log" "[images] drift: image factory-queue-factory:${OPENCODE_PIN} is gone — its stamp still reads ${OPENCODE_PIN} (docker rmi or daemon GC?)" "the vanishing is named"
  check_contains "${CASE_HOME}/out.log" "[images] aligning: building the session images at factory (docker/build.sh)..." "the rebuild is attempted"
  check_contains "${CASE_HOME}/out.log" "sync: components are still drifting after the fixes" "the honest verdict is reported"
  export STUB_DOCKER_MISSING_IMAGES=""
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out2.log" 2>&1
  local rc2=$?
  check_rc 0 "${rc2}" "once the image exists again, sync heals"
  check_contains "${CASE_HOME}/out2.log" "[images] aligned: factory-queue-factory:${OPENCODE_PIN}" "the repo layer is aligned again"
  check_contains "${CASE_HOME}/out2.log" "sync: all components at the pinned versions" "final line unchanged"
  finish_case
}

case_sync_images_check_reports_drift() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 1 "${rc}" "--check exits 1 when the images drifted"
  check_contains "${CASE_HOME}/out.log" "[images] drift: no stamp for factory-queue-base:${OPENCODE_PIN} — never built for this machine" "the absence is named"
  check_contains "${CASE_HOME}/out.log" "sync --check: drift detected (no fixes applied; re-run make sync to align)" "report-only verdict names the no-fixes behavior"
  check_not_contains "${CASE_HOME}/out.log" "aligning" "--check applies no fixes"
  check_not_contains "${STUB_LOG}" "docker build" "--check never rebuilds"
  finish_case
}

case_sync_images_skipped_when_disabled() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  export STUB_DOCKER_PS_A="openhands-canvas"
  SKIP_IMAGES=1 bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_IMAGES opts every image step out"
  check_contains "${CASE_HOME}/out.log" "[images] SKIP_IMAGES=1 — skipping" "the opt-out is announced"
  check_not_contains "${STUB_LOG}" "image inspect" "the probes are skipped too"
  check_not_contains "${STUB_LOG}" "docker build" "no builds either"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "final line unchanged"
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
# status.sh is a report: exit 0 always, mutates nothing. Captured output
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
  install_queue_units
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 (it is a report, not a gate)"
  check_contains "${CASE_HOME}/out.log" "status: 7 ok, 0 degraded, 0 down" "summary tallies a fully aligned machine"
  check_contains "${CASE_HOME}/out.log" "answering (localhost:11434)" "ollama row probes the gateway"
  check_not_contains "${CASE_HOME}/out.log" "⚠️" "aligned machine has no degraded rows"
  check_not_contains "${CASE_HOME}/out.log" "❌" "aligned machine has no down rows"
  check_not_contains "${CASE_HOME}/out.log" "queue sandbox" "the WSL2 posture row stays native-silent (#805)"
  if grep -q "$(printf '\033')" "${CASE_HOME}/out.log"; then
    echo "  FAIL: captured status output is plain (palette must stay TTY-only)" >&2
    CASE_FAILED=1
  fi
  check_not_contains "${STUB_LOG}" "fake-opencode-installer" "status runs no installers"
  check_not_contains "${STUB_LOG}" "fake-director-installer" "status runs no installers"
  finish_case
}

# --- status.sh WSL2 posture row (#805) ----------------------------------------
# The row exists only on a WSL2 kernel, staged here through the
# WSL_OSRELEASE / WSL_VERSION seam because a test box is native. The row
# mirrors resolveSandboxKnobs' resolution: a QUEUE_SANDBOX that trims
# non-empty wins in the environment, else the first opencode-queue@*.env
# value backfills it, else the knob is empty (the loud host mode).

stage_wsl2_host() {
  # The same strings a real WSL2 kernel carries in both files.
  printf '5.15.167.4-microsoft-standard-WSL2\n' > "${CASE_HOME}/osrelease"
  printf 'Linux version 5.15.167.4-microsoft-standard-WSL2 (Microsoft@WSL2)\n' > "${CASE_HOME}/version"
  export WSL_OSRELEASE="${CASE_HOME}/osrelease" WSL_VERSION="${CASE_HOME}/version"
}

case_status_wsl2_docker_sandbox() {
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
  install_queue_units
  export STUB_DOCKER_PS="openhands-canvas"
  stage_wsl2_host
  export QUEUE_SANDBOX=docker
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 (it is a report, not a gate)"
  check_contains "${CASE_HOME}/out.log" "docker sandbox (supported route: docker-ce inside the distro" "docker knob states the supported WSL2 route"
  check_contains "${CASE_HOME}/out.log" "docs/queue-docker.md#wsl2" "the posture row points at the WSL2 doc"
  check_contains "${CASE_HOME}/out.log" "status: 8 ok, 0 degraded, 0 down" "docker sandbox raises the aligned tally to 8"
  check_not_contains "${CASE_HOME}/out.log" "unproven" "the docker knob carries no gVisor verdict"
  finish_case
}

case_status_wsl2_docker_daemon_down() {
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
  install_queue_units
  export STUB_DOCKER_PS="openhands-canvas"
  stage_wsl2_host
  export QUEUE_SANDBOX=docker STUB_DOCKER_INFO_RC=1
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 (it is a report, not a gate)"
  check_contains "${CASE_HOME}/out.log" "QUEUE_SANDBOX=docker but the docker daemon is unreachable" "a configured sandbox the host cannot serve is loud, not silent"
  check_contains "${CASE_HOME}/out.log" "status: 7 ok, 0 degraded, 1 down" "the unreachable daemon is a down row"
  finish_case
}

case_status_wsl2_gvisor_unproven() {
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
  install_queue_units
  export STUB_DOCKER_PS="openhands-canvas"
  stage_wsl2_host
  export QUEUE_SANDBOX=gvisor
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 (it is a report, not a gate)"
  check_contains "${CASE_HOME}/out.log" "QUEUE_SANDBOX=gvisor — unproven on this WSL2 kernel" "the gvisor knob is stated unproven, not gvisor"
  check_contains "${CASE_HOME}/out.log" "docker run --runtime=runsc --rm hello-world" "the row carries the #805 proof command"
  check_not_contains "${CASE_HOME}/out.log" "proven — the" "a read-only board never claims the proof"
  check_contains "${CASE_HOME}/out.log" "status: 7 ok, 1 degraded, 0 down" "the unproven posture is a degraded row"
  finish_case
}

case_status_wsl2_host_mode() {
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
  install_queue_units
  export STUB_DOCKER_PS="openhands-canvas"
  stage_wsl2_host
  # No QUEUE_SANDBOX anywhere: install_queue_units' env file names no
  # QUEUE_SANDBOX and the environment stays unset, so the knob is empty —
  # the host-mode warning, never a silent claim.
  unset QUEUE_SANDBOX
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 (it is a report, not a gate)"
  check_contains "${CASE_HOME}/out.log" "host mode — sessions run straight on the WSL2 VM" "an empty knob warns host mode loudly"
  check_contains "${CASE_HOME}/out.log" "set QUEUE_SANDBOX=docker" "the warning names the supported knob"
  check_contains "${CASE_HOME}/out.log" "status: 7 ok, 1 degraded, 0 down" "host mode is a degraded row"
  finish_case
}

case_status_wsl2_envfile_knob_backfills() {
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
  install_queue_units
  export STUB_DOCKER_PS="openhands-canvas"
  stage_wsl2_host
  # resolveSandboxKnobs' mirror: a set-but-empty QUEUE_SANDBOX backfills
  # from the installed env file — the docker knob there wins.
  export QUEUE_SANDBOX=
  printf 'QUEUE_SANDBOX=docker\n' >> "${HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.env"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 (it is a report, not a gate)"
  check_contains "${CASE_HOME}/out.log" "docker sandbox (supported route: docker-ce inside the distro" "the env-file knob backfills the empty environment value"
  check_contains "${CASE_HOME}/out.log" "status: 8 ok, 0 degraded, 0 down" "the backfilled docker knob tallies 8"
  check_not_contains "${CASE_HOME}/out.log" "host mode" "the env-file value must not collapse into host mode"
  # A systemd-shaped line — leading whitespace, spaces around =, quotes —
  # still resolves: the board endpoint-trims the line and strips the
  # surrounding quoting like the EnvironmentFile parse the drain runs
  # under. The line-endpoint trim must not eat the value's insides.
  sed -i 's|^QUEUE_SANDBOX=docker$|  QUEUE_SANDBOX = "docker"  |' "${HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.env"
  check_contains "${HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.env" 'QUEUE_SANDBOX = "docker"' "the staged systemd-shaped line replaced the plain one"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out-shaped.log" 2>&1
  local rc_shaped=$?
  check_rc 0 "${rc_shaped}" "status exits 0 on the shaped env-file knob"
  check_contains "${CASE_HOME}/out-shaped.log" "docker sandbox (supported route: docker-ce inside the distro" "a whitespace-padded quoted env-file value still resolves docker"
  check_contains "${CASE_HOME}/out-shaped.log" "status: 8 ok, 0 degraded, 0 down" "the shaped knob tallies 8"
  check_not_contains "${CASE_HOME}/out-shaped.log" "host mode" "the shaped value must not collapse into host mode"
  # Value-internal whitespace stays invalid, mirror of the drain: the
  # endpoint-trimmed environment wins, the knob is "dock er", and the
  # board must show the invalid-knob row — not docker — for it.
  export QUEUE_SANDBOX='dock er'
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out-invalid.log" 2>&1
  local rc_invalid=$?
  check_rc 0 "${rc_invalid}" "status exits 0 on an invalid knob too"
  check_contains "${CASE_HOME}/out-invalid.log" "QUEUE_SANDBOX=dock er is not a supported knob value" "an internal-space knob stays invalid, raw value shown"
  check_not_contains "${CASE_HOME}/out-invalid.log" "docker sandbox" "the invalid knob must not be sanitized into a docker row"
  check_contains "${CASE_HOME}/out-invalid.log" "status: 7 ok, 1 degraded, 0 down" "the invalid knob tallies as one degraded row"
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
  check_contains "${CASE_HOME}/out.log" "openhands/openhands.sh up" "row points at the canvas script"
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
  check_contains "${CASE_HOME}/out.log" "opencode/setup-ollama.sh" "row points at the ollama script"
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
  check_contains "${CASE_HOME}/out.log" "opencode/web.sh install" "the warning points at the install"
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
  check_contains "${CASE_HOME}/out.log" "opencode/web.sh install" "the row points at the install"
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
  seed_image_stamps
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
  seed_image_stamps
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
  seed_image_stamps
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
  seed_image_stamps
  stub_systemctl
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync succeeds when the web UI is not installed"
  check_contains "${CASE_HOME}/out.log" "[web] SKIP not installed — skipping (run: opencode/web.sh install)" "an uninstalled web UI is skipped, not drift"
  check_not_contains "${STUB_LOG}" "restart opencode-web" "no service is touched"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "the final line still reports the pins"
  finish_case
}

case_sync_web_check_drift() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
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
  seed_image_stamps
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
  # 100755. 26 tracked scripts today; the floor catches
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

# --- test/e2e scratch root (#790) ---------------------------------------------

# A virgin CI runner has no /tmp/opencode — the dir only exists where
# opencode or the queue ran on the host first — and `mktemp -d` refuses
# a missing parent, which is how the first e2e-setup CI run died before
# `factory setup` was ever exercised. lib.sh now mints every e2e
# workdir through e2e_mktemp_workdir, which makes the root on demand;
# FACTORY_E2E_TMP_ROOT is a tests-only override this section aims at a
# missing dir to reproduce the bug without touching the live shared
# /tmp/opencode.

case_e2e_scratch_root_missing() {
  new_case
  # offline.sh calls e2e_scrub_env (strips GITHUB_*/GH_*/QUEUE_*) and
  # keeps the FACTORY_E2E_* test namespace — exactly the channel the
  # override rides through. The root's own parent is unmade too:
  # mkdir -p in the helper creates ancestors on the way to the root.
  export FACTORY_E2E_TMP_ROOT="${CASE_HOME}/e2e/missing-root"
  bash "${ROOT}/test/e2e/offline.sh" > "${CASE_HOME}/offline.out" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "offline.sh runs with its scratch root absent"
  check_contains "${CASE_HOME}/offline.out" "4/4 cases passed" "the offline cases pass"
  check_contains "${CASE_HOME}/offline.out" "all 4 cases green" "the green summary line"
  if [ ! -d "${FACTORY_E2E_TMP_ROOT}" ]; then
    echo "  FAIL: the missing scratch root was not created (${FACTORY_E2E_TMP_ROOT})" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_e2e_ensure_work_reuses() {
  new_case
  # Driver runs as its own bash so its own `set -euo pipefail` never
  # leaks into this suite process (which runs under `set -u` only);
  # lib.sh sets no flags at source time — its errexit lines live in
  # the generated wrappers' heredocs.
  cat > "${CASE_HOME}/driver.sh" <<'DRIVER_EOF'
#!/usr/bin/env bash
set -euo pipefail
source "${DRIVER_ROOT}/test/e2e/lib.sh"
unset E2E_WORK
e2e_ensure_work
w1="${E2E_WORK}"
e2e_ensure_work
[ "${w1}" = "${E2E_WORK}" ] || { echo "FAIL: the second call minted a second workdir" >&2; exit 1; }
printf 'base=%s\nroot=%s\nmode=%s\n' \
  "$(basename "${w1}")" "$(dirname "${w1}")" "$(stat -c %a "${w1}")"
DRIVER_EOF
  FACTORY_E2E_TMP_ROOT="${CASE_HOME}/ensure-roots" DRIVER_ROOT="${ROOT}" \
    bash "${CASE_HOME}/driver.sh" > "${CASE_HOME}/ensure.out" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "e2e_ensure_work mints once and reuses the workdir"
  check_contains "${CASE_HOME}/ensure.out" "root=${CASE_HOME}/ensure-roots" "the workdir lands under the configured root"
  check_contains "${CASE_HOME}/ensure.out" "base=factory-e2e-" "the template prefix survives"
  check_contains "${CASE_HOME}/ensure.out" "mode=700" "the workdir is private (0700)"
  if [ ! -d "${CASE_HOME}/ensure-roots" ]; then
    echo "  FAIL: e2e_ensure_work did not create a missing scratch root" >&2
    CASE_FAILED=1
  fi
  finish_case
}

run_case "e2e-scratch-root-missing" case_e2e_scratch_root_missing
run_case "e2e-ensure-work-reuses" case_e2e_ensure_work_reuses

# --- test/e2e/wsl2.sh gates (#822) --------------------------------------------

# The WSL2 leg is opt-in and standalone (run.sh's default pass never calls
# it), so its shell cases exercise only the gates, through the #806 fixture
# knob WSL_META_DIR: the guard's host identity, the FACTORY_E2E_WSL2=1
# opt-in, and the run.sh-shaped credentials die. The real steps downstream —
# bootstrap, factory setup, drain pass — need a WSL2 distro plus the test-App
# creds and stay out of the suite by the same opt-in contract.

case_e2e_wsl2_native_host_skip() {
  new_case
  # A non-WSL2 host, pinned through the fixture instead of the runner's real
  # /proc: the osrelease string must surface VERBATIM in the skip line, so
  # this case fails if the fixture knob ever stops reaching the guard.
  local metas="${CASE_HOME}/meta-native"
  mkdir -p "${metas}"
  printf '6.8.0-40-generic\n' > "${metas}/osrelease"
  printf '#40-Ubuntu SMP PREEMPT_DYNAMIC\n' > "${metas}/version"
  unset FACTORY_E2E_WSL2 FACTORY_E2E_APP_ID FACTORY_E2E_APP_PRIVATE_KEY \
    FACTORY_E2E_APP_KEY_FILE
  # FACTORY_E2E_WSL2=1 on purpose: the host guard must win over the opt-in
  # flag — the skip message is the contract on native hosts either way.
  WSL_META_DIR="${metas}" FACTORY_E2E_WSL2=1 \
    bash "${ROOT}/test/e2e/wsl2.sh" > "${CASE_HOME}/wsl2.out" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "the skip path exits 0 (a skip is not a failure)"
  check_contains "${CASE_HOME}/wsl2.out" "SKIP — this host is not a WSL2 distro" "the explicit skip message is present"
  check_contains "${CASE_HOME}/wsl2.out" "kernel release: 6.8.0-40-generic" "the guard read the fixture osrelease, not the runner's /proc"
  check_contains "${CASE_HOME}/wsl2.out" "wsl --install" "enable path 1 (windows-latest runner) is named"
  check_contains "${CASE_HOME}/wsl2.out" "physical Windows box" "enable path 2 (manual) is named"
  check_not_contains "${CASE_HOME}/wsl2.out" "leg finished" "a skip never reads as a proven green"
  check_not_contains "${CASE_HOME}/wsl2.out" "wsl2: bootstrap:" "nothing ran on a native host"
  finish_case
}

case_e2e_wsl2_optin_gate() {
  new_case
  # A WSL2-distro fixture (the #803 substring in the kernel release) with
  # the opt-in flag ABSENT and no creds either: the opt-in gate must fire
  # before the credential gate — a creds die (exit 1) would fail this case.
  local metas="${CASE_HOME}/meta-wsl"
  mkdir -p "${metas}"
  printf '5.15.167.4-microsoft-standard-WSL2\n' > "${metas}/osrelease"
  printf '#1 SMP Fri Jan 6 15:00:00 UTC 2023\n' > "${metas}/version"
  unset FACTORY_E2E_WSL2 FACTORY_E2E_APP_ID FACTORY_E2E_APP_PRIVATE_KEY \
    FACTORY_E2E_APP_KEY_FILE
  WSL_META_DIR="${metas}" \
    bash "${ROOT}/test/e2e/wsl2.sh" > "${CASE_HOME}/wsl2.out" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "an unprompted run on a WSL2 distro exits 0"
  check_contains "${CASE_HOME}/wsl2.out" "WSL2 host detected but the leg is opt-in" "the opt-in notice rides the WSL fixture"
  check_contains "${CASE_HOME}/wsl2.out" "FACTORY_E2E_WSL2=1" "the notice names the opt-in variable"
  check_not_contains "${CASE_HOME}/wsl2.out" "no test-App id" "the creds gate is never reached (gate order)"
  check_not_contains "${CASE_HOME}/wsl2.out" "wsl2: bootstrap:" "nothing runs without the opt-in"
  finish_case
}

case_e2e_wsl2_creds_gate() {
  new_case
  # WSL2 fixture + opt-in flag but no test-App credentials: the leg must
  # abort with the run.sh-shaped die BEFORE any bootstrap or repo step.
  local metas="${CASE_HOME}/meta-creds"
  mkdir -p "${metas}"
  printf '5.15.167.4-microsoft-standard-WSL2\n' > "${metas}/osrelease"
  printf '#1 SMP Fri Jan 6 15:00:00 UTC 2023\n' > "${metas}/version"
  unset FACTORY_E2E_APP_ID FACTORY_E2E_APP_PRIVATE_KEY FACTORY_E2E_APP_KEY_FILE
  WSL_META_DIR="${metas}" FACTORY_E2E_WSL2=1 \
    bash "${ROOT}/test/e2e/wsl2.sh" > "${CASE_HOME}/wsl2.out" 2>&1
  local rc=$?
  check_rc 1 "${rc}" "missing test-App creds abort the leg (exit 1, no half-run)"
  check_contains "${CASE_HOME}/wsl2.out" "no test-App id" "the id die names the missing credential"
  check_contains "${CASE_HOME}/wsl2.out" "export FACTORY_E2E_APP_ID=" "the die carries the export instruction"
  check_contains "${CASE_HOME}/wsl2.out" "ONLY for the e2e test App" "the die carries the production-safety line"
  check_not_contains "${CASE_HOME}/wsl2.out" "not a WSL2 distro" "the guard passed on the WSL fixture"
  check_not_contains "${CASE_HOME}/wsl2.out" "wsl2: bootstrap:" "the die fires before any bootstrap work"
  finish_case
}

# --- test/e2e/wsl2.sh checkpoint content (#823) -------------------------------

# The cases above prove the gates; the leg's pipeline content lives in
# lib.sh's e2e_wsl2_check_setup / e2e_wsl2_check_drain. The leg is opt-in
# and standalone, so — like the gates — its checkpoints are covered by
# sourcing lib.sh against fixture logs in a generated driver: the consistent
# fixture passes, and every missing or lying checkpoint shape fails with a
# nonzero exit whose message names the failed assert. Setup fixtures mirror
# internal/queue/setup.go's renderSetupReport byte-for-byte — the row glyphs
# (`  wsl2: ✓`, `  clock: skipped`) and the em-dash fix rows included. The keepalive
# assertion (#804) is unconditional: a log whose manual-actions block says
# "none" fails with the designed honest red until #804's keepalive naming
# lands. The structural case holds the #804 boundary itself: the leg NAMES
# the keepalive and never performs any Windows host disruption.

case_e2e_wsl2_check_setup_green() {
  new_case
  # #803 rows all render, the manual-actions block is consistent, and the
  # #804 keepalive rides the block as a named manual action: pass.
  cat > "${CASE_HOME}/setup-green.log" <<'LOG_EOF'
queue: setup report
  wsl2: ✓
  paths: ✓
  clock: skipped
  keepalive: action required — install the drain keepalive on the Windows host
queue: remaining manual actions:
  - keepalive: install the drain keepalive on the Windows host
queue: setup action required (1)
LOG_EOF
  cat > "${CASE_HOME}/driver.sh" <<'DRIVER_EOF'
#!/usr/bin/env bash
set -euo pipefail
E2E_LEG="wsl2"
source "${DRIVER_ROOT}/test/e2e/lib.sh"
e2e_wsl2_check_setup "$1"
DRIVER_EOF
  DRIVER_ROOT="${ROOT}" bash "${CASE_HOME}/driver.sh" \
    "${CASE_HOME}/setup-green.log" > "${CASE_HOME}/driver.out" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a consistent setup log naming the keepalive passes"
  finish_case
}

case_e2e_wsl2_check_setup_none_red() {
  new_case
  # Today's green host: every check passes and setup says "none" — the
  # unconditional #804 assertion then fails, naming exactly what is
  # missing. The leg reads honestly red until #804 lands.
  cat > "${CASE_HOME}/setup-none.log" <<'LOG_EOF'
queue: setup report
  wsl2: ✓
  paths: ✓
  clock: skipped
queue: remaining manual actions: none
queue: setup ready
LOG_EOF
  cat > "${CASE_HOME}/driver.sh" <<'DRIVER_EOF'
#!/usr/bin/env bash
set -euo pipefail
E2E_LEG="wsl2"
source "${DRIVER_ROOT}/test/e2e/lib.sh"
e2e_wsl2_check_setup "$1"
DRIVER_EOF
  DRIVER_ROOT="${ROOT}" bash "${CASE_HOME}/driver.sh" \
    "${CASE_HOME}/setup-none.log" > "${CASE_HOME}/driver.out" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "a 'none' manual-actions block fails the keepalive assertion"
  check_contains "${CASE_HOME}/driver.out" "do not name the Windows-side drain keepalive" \
    "the failure names the missing #804 keepalive"
  finish_case
}

case_e2e_wsl2_check_setup_missing_row_red() {
  new_case
  # A setup log that drops one of the #803 checkpoint rows — the clock row
  # here — fails: all three rows must render, whatever the host states are.
  cat > "${CASE_HOME}/setup-missing-row.log" <<'LOG_EOF'
queue: setup report
  wsl2: ✓
  paths: ✓
  keepalive: action required — install the drain keepalive on the Windows host
queue: remaining manual actions:
  - keepalive: install the drain keepalive on the Windows host
queue: setup action required (1)
LOG_EOF
  cat > "${CASE_HOME}/driver.sh" <<'DRIVER_EOF'
#!/usr/bin/env bash
set -euo pipefail
E2E_LEG="wsl2"
source "${DRIVER_ROOT}/test/e2e/lib.sh"
e2e_wsl2_check_setup "$1"
DRIVER_EOF
  DRIVER_ROOT="${ROOT}" bash "${CASE_HOME}/driver.sh" \
    "${CASE_HOME}/setup-missing-row.log" > "${CASE_HOME}/driver.out" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "a dropped checkpoint row fails the setup check"
  check_contains "${CASE_HOME}/driver.out" "clock checkpoint row" \
    "the failure names the missing row"
  finish_case
}

case_e2e_wsl2_check_setup_lying_trailer_red() {
  new_case
  # A log asserting both verdicts — "none" behind a named item list and
  # the trailing count — is lying output: the consistency pair fails it.
  cat > "${CASE_HOME}/setup-lying.log" <<'LOG_EOF'
queue: setup report
  wsl2: ✓
  paths: ✓
  clock: skipped
  keepalive: action required — install the drain keepalive on the Windows host
queue: remaining manual actions: none
  - keepalive: install the drain keepalive on the Windows host
queue: setup action required (1)
queue: setup ready
LOG_EOF
  cat > "${CASE_HOME}/driver.sh" <<'DRIVER_EOF'
#!/usr/bin/env bash
set -euo pipefail
E2E_LEG="wsl2"
source "${DRIVER_ROOT}/test/e2e/lib.sh"
e2e_wsl2_check_setup "$1"
DRIVER_EOF
  DRIVER_ROOT="${ROOT}" bash "${CASE_HOME}/driver.sh" \
    "${CASE_HOME}/setup-lying.log" > "${CASE_HOME}/driver.out" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "a manual-actions block claiming both verdicts fails"
  check_contains "${CASE_HOME}/driver.out" "no count behind ready" \
    "the failure names the inconsistent verdict"
  finish_case
}

case_e2e_wsl2_check_setup_row_without_item_red() {
  new_case
  # The renderer derives one item per actionable row, so an "action
  # required" wsl2 row whose fix never shows up in the remaining-actions
  # list is lying output — the cross-check catches it.
  cat > "${CASE_HOME}/setup-no-item.log" <<'LOG_EOF'
queue: setup report
  wsl2: action required — run the bootstrap's wsl2 stage, then rerun factory setup
  paths: ✓
  clock: skipped
  keepalive: action required — install the drain keepalive on the Windows host
queue: remaining manual actions:
  - keepalive: install the drain keepalive on the Windows host
queue: setup action required (1)
LOG_EOF
  cat > "${CASE_HOME}/driver.sh" <<'DRIVER_EOF'
#!/usr/bin/env bash
set -euo pipefail
E2E_LEG="wsl2"
source "${DRIVER_ROOT}/test/e2e/lib.sh"
e2e_wsl2_check_setup "$1"
DRIVER_EOF
  DRIVER_ROOT="${ROOT}" bash "${CASE_HOME}/driver.sh" \
    "${CASE_HOME}/setup-no-item.log" > "${CASE_HOME}/driver.out" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "an actionable row without its named item fails"
  check_contains "${CASE_HOME}/driver.out" "wsl2 fix named in remaining actions" \
    "the failure names the row whose item is missing"
  finish_case
}

case_e2e_wsl2_check_drain_posture_green() {
  new_case
  # #805: the drain log must carry the loud WSL2 posture line — any of its
  # four variants; the green fixture uses the gvisor-proven one.
  cat > "${CASE_HOME}/drain-green.log" <<'LOG_EOF'
queue: pre-claim sandbox check
sandbox posture on WSL2: gvisor proven (runsc binary present)
drain: claimed issue 823
drain: resetting the repository to baseline
LOG_EOF
  cat > "${CASE_HOME}/driver.sh" <<'DRIVER_EOF'
#!/usr/bin/env bash
set -euo pipefail
E2E_LEG="wsl2"
source "${DRIVER_ROOT}/test/e2e/lib.sh"
e2e_wsl2_check_drain "$1"
DRIVER_EOF
  DRIVER_ROOT="${ROOT}" bash "${CASE_HOME}/driver.sh" \
    "${CASE_HOME}/drain-green.log" > "${CASE_HOME}/driver.out" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a drain log with the loud WSL2 posture line passes"
  finish_case
}

case_e2e_wsl2_check_drain_posture_absent_red() {
  new_case
  # The #805 downgrade: a posture line that lost its WSL2 framing — the
  # Linux-shaped text — fails. Posture stated without "on WSL2" reads as
  # the silent downgrade #805 forbids on this leg.
  cat > "${CASE_HOME}/drain-absent.log" <<'LOG_EOF'
queue: pre-claim sandbox check
sandbox posture: gvisor proven (runsc binary present)
drain: claimed issue 823
drain: resetting the repository to baseline
LOG_EOF
  cat > "${CASE_HOME}/driver.sh" <<'DRIVER_EOF'
#!/usr/bin/env bash
set -euo pipefail
E2E_LEG="wsl2"
source "${DRIVER_ROOT}/test/e2e/lib.sh"
e2e_wsl2_check_drain "$1"
DRIVER_EOF
  DRIVER_ROOT="${ROOT}" bash "${CASE_HOME}/driver.sh" \
    "${CASE_HOME}/drain-absent.log" > "${CASE_HOME}/driver.out" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "a posture line without its WSL2 framing fails"
  check_contains "${CASE_HOME}/driver.out" "sandbox posture printed on WSL2 (#805)" \
    "the failure names the missing WSL2 posture line"
  finish_case
}

case_e2e_wsl2_no_windows_disruption() {
  new_case
  # #804's boundary is a naming boundary: setup NAMES the Windows-side
  # drain keepalive as a manual action and the leg asserts that naming —
  # it never performs the keepalive or anything else that disrupts the
  # Windows host. The leg text is the surface: no wsl shutdown, no
  # Windows reboot, no Task Scheduler writes — and the two checkpoint
  # functions stay wired at their call sites.
  local leg="${ROOT}/test/e2e/wsl2.sh"
  check_not_contains "${leg}" 'wsl --shutdown' 'the leg never shuts WSL down'
  check_not_contains "${leg}" 'Restart-Computer' 'the leg never reboots the Windows host'
  check_not_contains "${leg}" 'schtasks' 'the leg never writes Task Scheduler entries'
  check_not_contains "${leg}" 'reboot' 'the leg never reboots anything'
  # shellcheck disable=SC2016  # the needle matches the literal wsl2.sh call site, ${...} must not expand here
  check_contains "${leg}" 'e2e_wsl2_check_setup "$setup_log"' \
    'the setup checkpoints stay wired after the setup pass'
  # shellcheck disable=SC2016  # the needle matches the literal wsl2.sh call site, ${...} must not expand here
  check_contains "${leg}" 'e2e_wsl2_check_drain "$drain_log"' \
    'the drain checkpoint stays wired after the drain'
  finish_case
}

run_case "e2e-wsl2-native-host-skip" case_e2e_wsl2_native_host_skip
run_case "e2e-wsl2-optin-gate" case_e2e_wsl2_optin_gate
run_case "e2e-wsl2-creds-gate" case_e2e_wsl2_creds_gate
run_case "e2e-wsl2-check-setup-green" case_e2e_wsl2_check_setup_green
run_case "e2e-wsl2-check-setup-none-red" case_e2e_wsl2_check_setup_none_red
run_case "e2e-wsl2-check-setup-missing-row-red" case_e2e_wsl2_check_setup_missing_row_red
run_case "e2e-wsl2-check-setup-lying-trailer-red" case_e2e_wsl2_check_setup_lying_trailer_red
run_case "e2e-wsl2-check-setup-row-without-item-red" case_e2e_wsl2_check_setup_row_without_item_red
run_case "e2e-wsl2-check-drain-posture-green" case_e2e_wsl2_check_drain_posture_green
run_case "e2e-wsl2-check-drain-posture-absent-red" case_e2e_wsl2_check_drain_posture_absent_red
run_case "e2e-wsl2-leg-no-windows-disruption" case_e2e_wsl2_no_windows_disruption

# --- suite header: self-snapshot exec (issue #175) ----------------------------

# Runs whenever the suite filters for it, including inside the child suites of
# case_suite_self_snapshot: every assert must read like the shell parsing the
# exec-ed snapshot clone, not a live-editable path.
case_self_snapshot_guard_asserts() {
  new_case
  local snapshot="${RUN_SH_SNAPSHOT_PATH:-}" original="${RUN_SH_SCRIPT:-}"
  if [ -z "${snapshot}" ]; then
    echo "  FAIL: RUN_SH_SNAPSHOT_PATH is exported by the guard" >&2
    CASE_FAILED=1
  fi
  if [ -z "${original}" ]; then
    echo "  FAIL: RUN_SH_SCRIPT carries the original script path" >&2
    CASE_FAILED=1
  fi
  if [ "$0" != "${snapshot}" ]; then
    echo "  FAIL: \$0 is the exec-ed snapshot copy (got ${0})" >&2
    CASE_FAILED=1
  fi
  if [ ! -f "${snapshot}" ]; then
    echo "  FAIL: the snapshot copy exists while the run is live" >&2
    CASE_FAILED=1
  fi
  if [ ! -f "${original}" ]; then
    echo "  FAIL: the original script path still exists" >&2
    CASE_FAILED=1
  fi
  if ! cmp -s "${snapshot}" "${original}"; then
    echo "  FAIL: the snapshot copy is byte-identical to the original" >&2
    echo "  HINT: live run.sh diverges from the suite snapshot — was run.sh edited while the suite was running?" >&2
    CASE_FAILED=1
  fi
  if [[ "${snapshot}" != *"/opencode/run-sh/"* ]]; then
    echo "  FAIL: the snapshot lives in opencode/run-sh under TMPDIR" >&2
    CASE_FAILED=1
  fi
  finish_case
}

# The guard's contract, end to end: a copy of the suite reaches its aggregate
# line through the snapshot exec, an inherited snapshot marker whose path
# cannot match $0 makes the child re-snapshot instead of arming the cleanup
# trap against a foreign file (issue #79), and snapshots take themselves away.
case_suite_self_snapshot() {
  new_case
  local child_run child_log rc diverged_snapshot
  child_run="${CASE_HOME}/run.sh"
  cp -- "${ROOT}/test/shell/run.sh" "${child_run}"
  # Scope the children's snapshots into this case's home: no cross-talk
  # with any other suite running concurrently.
  export TMPDIR="${CASE_HOME}/tmp"
  mkdir -p "${TMPDIR}"
  child_log="${CASE_HOME}/child.log"
  bash "${child_run}" suite-self-snapshot-guard > "${child_log}" 2>&1
  rc=$?
  check_rc 0 "${rc}" "a copy of the suite runs to its aggregate line"
  check_contains "${child_log}" "shell tests: 1 passed, 0 failed, 0 skipped" \
    "the child prints the full aggregate line"
  check_not_contains "${child_log}" "FAIL:" "the child reports no failed case"
  if ! cmp -s "${child_run}" "${ROOT}/test/shell/run.sh"; then
    echo "  FAIL: the suite copy is left untouched after the run" >&2
    CASE_FAILED=1
  fi
  # An inherited marker naming a foreign path must not arm the cleanup trap
  # against it: the child re-snapshots (its $0 is the copy, not the marker's
  # path) and the foreign file survives.
  cp -- "${ROOT}/test/shell/run.sh" "${CASE_HOME}/precious.sh"
  child_log="${CASE_HOME}/inherited.log"
  RUN_SH_SNAPSHOT=1 RUN_SH_SNAPSHOT_PATH="${CASE_HOME}/precious.sh" \
    bash "${child_run}" suite-self-snapshot-guard > "${child_log}" 2>&1
  rc=$?
  check_rc 0 "${rc}" "an inherited marker with a mismatched \$0 re-snapshots (issue #79)"
  check_contains "${child_log}" "PASS: suite-self-snapshot-guard" \
    "the re-snapshot child runs its filtered case"
  if ! cmp -s "${CASE_HOME}/precious.sh" "${ROOT}/test/shell/run.sh"; then
    echo "  FAIL: the file the stale marker named is never deleted" >&2
    CASE_FAILED=1
  fi
  # A live edit diverges run.sh from the in-flight snapshot; the guard must
  # still fail the run and pin the cause with the #227 hint. Armed markers
  # ($0 is the snapshot copy) pointing RUN_SH_SCRIPT at an already-diverged
  # file replay the same observed state: deterministic, no mid-run edit race.
  cp -- "${ROOT}/test/shell/run.sh" "${CASE_HOME}/run-diverged.sh"
  printf '# live edit\n' >> "${CASE_HOME}/run-diverged.sh"
  mkdir -p "${TMPDIR}/opencode/run-sh"
  diverged_snapshot="$(mktemp "${TMPDIR}/opencode/run-sh/run-sh.XXXXXX")"
  cp -- "${ROOT}/test/shell/run.sh" "${diverged_snapshot}"
  child_log="${CASE_HOME}/diverged.log"
  RUN_SH_SNAPSHOT=1 RUN_SH_SNAPSHOT_PATH="${diverged_snapshot}" \
    RUN_SH_SCRIPT="${CASE_HOME}/run-diverged.sh" \
    bash "${diverged_snapshot}" suite-self-snapshot-guard > "${child_log}" 2>&1
  rc=$?
  check_rc 1 "${rc}" "the guard fails the run when live run.sh diverges (#227)"
  check_contains "${child_log}" "FAIL: the snapshot copy is byte-identical to the original" \
    "the divergence is reported by its own assert"
  check_contains "${child_log}" \
    "HINT: live run.sh diverges from the suite snapshot — was run.sh edited while the suite was running?" \
    "the divergence hint prints beside the FAIL (#227)"
  check_contains "${child_log}" "shell tests: 0 passed, 1 failed, 0 skipped" \
    "the diverged child still reaches its aggregate line"
  # Snapshot copies clean up after themselves: the children are gone,
  # they took their mktemp copies with them.
  find "${TMPDIR}/opencode/run-sh" -name 'run-sh.*' > "${CASE_HOME}/leftover.log"
  check_empty "${CASE_HOME}/leftover.log" "no snapshot copies remain after the children exit"
  finish_case
}

# --- queue drift as seen by sync.sh and status.sh ---------------------

case_sync_queue_absent() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync succeeds when the drainer is not installed"
  check_contains "${CASE_HOME}/out.log" "[queue] SKIP not installed — skipping (run: factory install)" "an uninstalled drainer is skipped, not drift"
  check_not_contains "${STUB_LOG}" "restart opencode-queue" "no timer is touched"
  finish_case
}

case_sync_queue_unit_outdated() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  printf '# hand-edited\n' >> "${CASE_HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.timer"
  export STUB_DOCKER_PS_A="openhands-canvas"
  export STUB_SYSTEMCTL_DRAIN_STATE_FILE="${CASE_HOME}/drain-active"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync refreshes an outdated drainer unit"
  check_contains "${CASE_HOME}/out.log" "[queue] drift: opencode-queue@${QUEUE_SLUG}.timer differs from the repo template" "the outdated timer is reported"
  check_contains "${STUB_LOG}" "systemctl --user daemon-reload" "systemd is reloaded"
  check_contains "${STUB_LOG}" "systemctl --user restart opencode-queue@${QUEUE_SLUG}.timer" "the timer is restarted"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_queue_down() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  export STUB_DOCKER_PS_A="openhands-canvas"
  export STUB_SYSTEMCTL_DRAIN_TIMER=inactive
  export STUB_SYSTEMCTL_DRAIN_STATE_FILE="${CASE_HOME}/drain-active"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync restarts a drainer timer that is down"
  check_contains "${CASE_HOME}/out.log" "[queue] drift: opencode-queue@${QUEUE_SLUG}.timer not running" "the down timer is reported"
  check_contains "${STUB_LOG}" "systemctl --user restart opencode-queue@${QUEUE_SLUG}.timer" "the timer is restarted"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_queue_check_drift() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  export STUB_DOCKER_PS_A="openhands-canvas"
  export STUB_SYSTEMCTL_DRAIN_TIMER=inactive
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "--check exits non-zero on drainer drift"
  check_contains "${CASE_HOME}/out.log" "[queue] drift: opencode-queue@${QUEUE_SLUG}.timer not running" "the drift is reported"
  check_not_contains "${STUB_LOG}" "restart opencode-queue" "a --check run fixes nothing"
  finish_case
}

case_sync_queue_skips() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  export STUB_DOCKER_PS_A="openhands-canvas"
  SKIP_QUEUE=1 bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_QUEUE=1 exits 0"
  check_contains "${CASE_HOME}/out.log" "[queue] SKIP_QUEUE=1" "skip message"
  finish_case
}

case_sync_queue_unit_aligned() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  # A healthy install resolves BOTH placeholders (issue #255: the unit
  # runs the installing binary) — like a real `factory install
  # build/factory`. The check must stay quiet about it: with only
  # @FACTORY_ROOT@ substituted it flagged exactly this unit as drift
  # and fix-mode rewrote it borked (issue #350).
  install_queue_units "${ROOT}/build/factory"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a healthy per-binary install is aligned"
  check_not_contains "${CASE_HOME}/out.log" "differs from the repo template" "a fully rendered unit is not reported as drift"
  check_contains "${CASE_HOME}/out.log" "[queue] aligned: timer active" "the drainer reports aligned"
  finish_case
}

case_sync_queue_heals_borked() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  # What fix-mode sync used to write: only @FACTORY_ROOT@ substituted,
  # ExecStart left raw (issue #350) — systemd rejects the unit with
  # status=203/EXEC.
  sed "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" "${ROOT}/internal/queue/templates/opencode-queue@.service" > "${CASE_HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.service"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync heals the borked unit"
  check_contains "${CASE_HOME}/out.log" "[queue] drift: opencode-queue@${QUEUE_SLUG}.service differs from the repo template" "the borked unit is reported in fix mode"
  local unit="${CASE_HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.service"
  check_contains "${unit}" "ExecStart=${HOME}/.local/bin/factory spawn" "the borked ExecStart is healed to the canonical binary"
  check_not_contains "${unit}" "@SELF_BIN@" "no raw placeholder survives the heal"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out2.log" 2>&1
  local rc2=$?
  check_rc 0 "${rc2}" "the healed unit reaches a stable fixpoint"
  check_not_contains "${CASE_HOME}/out2.log" "differs from the repo template" "the next pass does not flag the healed unit again"
  finish_case
}

case_sync_queue_heals_borked_respond() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  # The responder picked up the same partially substituted unit
  # (issue #350: raw @SELF_BIN@ in ExecStart → status=203/EXEC); this
  # is its first test coverage.
  sed "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" "${ROOT}/internal/queue/templates/opencode-queue-respond@.service" > "${CASE_HOME}/.config/systemd/user/opencode-queue-respond@${QUEUE_SLUG}.service"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync heals the borked responder unit"
  check_contains "${CASE_HOME}/out.log" "[queue-respond] drift: opencode-queue-respond@${QUEUE_SLUG}.service differs from the repo template" "the borked responder unit is reported"
  local unit="${CASE_HOME}/.config/systemd/user/opencode-queue-respond@${QUEUE_SLUG}.service"
  check_contains "${unit}" "ExecStart=${HOME}/.local/bin/factory respond --watch" "the borked ExecStart is healed to the canonical binary"
  check_not_contains "${unit}" "@SELF_BIN@" "no raw placeholder survives the heal"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out2.log" 2>&1
  local rc2=$?
  check_rc 0 "${rc2}" "the healed responder unit reaches a stable fixpoint"
  check_not_contains "${CASE_HOME}/out2.log" "differs from the repo template" "the next pass does not flag the healed responder again"
  finish_case
}

case_sync_queue_rollup_down() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  export STUB_DOCKER_PS_A="openhands-canvas"
  export STUB_SYSTEMCTL_ROLLUP_TIMER=inactive
  export STUB_SYSTEMCTL_ROLLUP_STATE_FILE="${CASE_HOME}/rollup-active"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync restarts a rollup timer that is down"
  check_contains "${CASE_HOME}/out.log" "[queue] drift: opencode-queue-rollup@${QUEUE_SLUG}.timer not running" "the down rollup timer is reported"
  check_contains "${STUB_LOG}" "systemctl --user restart opencode-queue-rollup@${QUEUE_SLUG}.timer" "the rollup timer is restarted"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_queue_rollup_diverged() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  printf '# hand-edited\n' >> "${CASE_HOME}/.config/systemd/user/opencode-queue-rollup@${QUEUE_SLUG}.service"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "--check exits non-zero on rollup drift"
  check_contains "${CASE_HOME}/out.log" "[queue] drift: opencode-queue-rollup@${QUEUE_SLUG}.service differs from the repo template" "the diverged rollup unit is reported"
  check_not_contains "${STUB_LOG}" "restart opencode-queue" "a --check run fixes nothing"
  finish_case
}

case_sync_queue_rollup_absent() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  # A pre-rollup install (issue #385): the drainer pair is current,
  # the rollup pair was never written. Absence is not drift — sync
  # stays refresh-only — so the check stays green and only prints the
  # re-run hint.
  SKIP_ROLLUP_UNITS=1 install_queue_units
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "an install without rollup units is not drift"
  check_contains "${CASE_HOME}/out.log" "[queue] rollup: not installed — re-run: factory install for the weekly spend report" "the missing rollup pair prints its re-run hint"
  check_not_contains "${CASE_HOME}/out.log" "differs from the repo template" "nothing else is flagged"
  finish_case
}

# --- sync gVisor (sync.sh's check_gvisor/fix_gvisor routing) ------------------
#
# gVisor joins a sync only when it is in scope: provisioned binaries in
# GVISOR_BIN_DIR (new_case pins it at the sandbox), or a queue instance's
# env file opting in with QUEUE_SANDBOX=gvisor. Cases that let gvisor.sh
# install pass the fixture's pins inline — versions.env's `${VAR:-…}`
# assignment keeps them, and sync.sh passes them through to gvisor.sh — so
# the fake release is verified against its own hash, not versions.env's.

# sync_gvisor_seed_binaries — model a completed gvisor.sh install minus
# the daemon.json registration: the fixture runsc + shim at the pin plus
# the gvisor-bin/ companions and the install marker gvisor.sh writes
# only after landing all of them. sync_gvisor_seed_aligned writes the
# registered daemon.json on top — the exact on-disk state gvisor.sh's
# fast path accepts. sync_gvisor_seed_half_install keeps only the
# binaries and the registration: the state the pre-sidecar installer of
# 2026-12-10 left behind (pinned `runsc version`, registered runtime,
# unusable sandbox). All need gvisor_fixture run first.
sync_gvisor_seed_binaries() {
  local gv_bin="${CASE_HOME}/bin"
  mkdir -p "${gv_bin}"
  install -m 0755 "${CASE_HOME}/fixture/payload/runsc" "${gv_bin}/runsc"
  install -m 0755 "${CASE_HOME}/fixture/payload/containerd-shim-runsc-v1" \
    "${gv_bin}/containerd-shim-runsc-v1"
  mkdir -p "${gv_bin}/gvisor-bin"
  install -m 0755 "${CASE_HOME}/fixture/payload/gvisor-bin/gvisor_sentry" \
    "${gv_bin}/gvisor-bin/gvisor_sentry"
  install -m 0755 "${CASE_HOME}/fixture/payload/gvisor-bin/runsc-netgofer" \
    "${gv_bin}/gvisor-bin/runsc-netgofer"
  printf 'release-%s\n' "${GV_TEST_VER}" \
    > "${gv_bin}/.factory-gvisor-installed"
}

sync_gvisor_seed_aligned() {
  local gv_bin="${CASE_HOME}/bin" gv_json="${CASE_HOME}/etc/docker/daemon.json"
  sync_gvisor_seed_binaries
  mkdir -p "$(dirname "${gv_json}")"
  printf '{\n  "runtimes": {\n    "runsc": {\n      "path": "%s"\n    }\n  }\n}\n' \
    "${gv_bin}/runsc" > "${gv_json}"
}

sync_gvisor_seed_half_install() {
  local gv_bin="${CASE_HOME}/bin" gv_json="${CASE_HOME}/etc/docker/daemon.json"
  mkdir -p "${gv_bin}"
  install -m 0755 "${CASE_HOME}/fixture/payload/runsc" "${gv_bin}/runsc"
  install -m 0755 "${CASE_HOME}/fixture/payload/containerd-shim-runsc-v1" \
    "${gv_bin}/containerd-shim-runsc-v1"
  mkdir -p "$(dirname "${gv_json}")"
  printf '{\n  "runtimes": {\n    "runsc": {\n      "path": "%s"\n    }\n  }\n}\n' \
    "${gv_bin}/runsc" > "${gv_json}"
}

case_sync_gvisor_drift_heals() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  stub_sudo_passthrough
  gvisor_fixture || return 125
  stub_gvisor_curl
  # Binaries at the pin but no registration yet: in scope by the
  # provisioned-binaries rule, drift at the daemon.json layer. The daemon
  # is up but blind to runsc before the fix's restart; the post-restart
  # payload comes from the systemctl stub's restart arm.
  sync_gvisor_seed_binaries
  export STUB_DOCKER_PS_A="openhands-canvas"
  printf 'Runtimes: runc\n' > "${CASE_HOME}/docker-info"
  export STUB_DOCKER_INFO_FILE="${CASE_HOME}/docker-info" \
    STUB_DOCKER_INFO_POST_RESTART=" Runtimes: runsc runc"
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync converges a drifted gvisor install"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] drift: ${CASE_HOME}/etc/docker/daemon.json does not register the runsc runtime" \
    "the unregistered runtime is named as drift"
  check_not_contains "${CASE_HOME}/out.log" "no runsc binary" \
    "the binaries report the pin — no binary drift"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] aligning: running docker/gvisor.sh (FORCE_GVISOR_RESTART=1) to land release-${GV_TEST_VER}..." \
    "the fix route runs the gvisor installer"
  check_contains "${CASE_HOME}/out.log" \
    "installed runsc + containerd-shim-runsc-v1 (release-${GV_TEST_VER}) to ${CASE_HOME}/bin" \
    "the fix lands the pinned binaries"
  check_contains "${CASE_HOME}/out.log" \
    "creating ${CASE_HOME}/etc/docker/daemon.json with the runsc runtime" \
    "the fix registers the runtime"
  check_contains "${CASE_HOME}/out.log" \
    "restarted docker to activate the runsc runtime" "the forced restart happens"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] aligned: runsc release-${GV_TEST_VER} installed, registered and live" \
    "the re-check verifies all four layers"
  check_contains "${CASE_HOME}/out.log" \
    "sync: all components at the pinned versions (open ${OPENCODE_PIN} / director ${DIRECTOR_PIN} / canvas ${CANVAS_PIN}) / gvisor ${GV_TEST_VER}" \
    "final line appends the gvisor segment"
  check_mode 755 "${CASE_HOME}/bin/runsc" "runsc installed 0755"
  check_contains "${STUB_LOG}" "systemctl restart docker" "the restart ran under the harness"
  check_contains "${STUB_LOG}" "sudo -n true" \
    "the fix probed for passwordless sudo before delegating"
  check_contains "${STUB_LOG}" "sudo -n env FORCE_GVISOR_RESTART=1 bash" \
    "the fix delegated to gvisor.sh through sudo -n (not its interactive sudo)"
  finish_case
}

case_sync_gvisor_no_sudo_warns() {
  # AC1 of the sudo-gate contract: on a host where passwordless sudo is
  # unavailable (locked sudoers), the drifted gVisor is NOT auto-repaired
  # and does NOT abort the sync. The gate probe runs, the delegation
  # never happens, the human gets `make gvisor-install`, and sync still
  # exits 0 with the classic three-pin final line.
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  stub_sudo_locked
  # Binaries at the pin but no registration: in scope, drift at the
  # daemon.json layer, exactly like the drift-heals case — the only
  # difference is the sudo stub. The fixture exists (pins GV_TEST_VER
  # / GV_TEST_SHA for the invocation) even though nothing downloads it.
  gvisor_fixture || return 125
  sync_gvisor_seed_binaries
  export STUB_DOCKER_PS_A="openhands-canvas"
  printf 'Runtimes: runc\n' > "${CASE_HOME}/docker-info"
  export STUB_DOCKER_INFO_FILE="${CASE_HOME}/docker-info" \
    STUB_DOCKER_INFO_POST_RESTART=" Runtimes: runsc runc"
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a locked sudo never fails make sync"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] drift: ${CASE_HOME}/etc/docker/daemon.json does not register the runsc runtime" \
    "the drift is still named"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] warning: no passwordless sudo — gVisor not repaired; run 'make gvisor-install' once by hand and re-run make sync" \
    "the locked-sudo warning names the human command"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] warning: gVisor is still drifting — run 'make gvisor-install' when convenient; never enough to fail a sync" \
    "the residual gvisor-only drift is a warning, not a failure"
  check_not_contains "${CASE_HOME}/out.log" "components are still drifting after the fixes" \
    "the gvisor-only drift takes no exit-1 branch"
  check_contains "${CASE_HOME}/out.log" \
    "sync: all components at the pinned versions (open ${OPENCODE_PIN} / director ${DIRECTOR_PIN} / canvas ${CANVAS_PIN})" \
    "the classic final line prints, without the gvisor segment"
  check_not_contains "${STUB_LOG}" "env FORCE_GVISOR_RESTART=1 bash" \
    "locked sudo: no delegation to gvisor.sh happened"
  check_not_contains "${STUB_LOG}" "systemctl restart docker" \
    "locked sudo: nothing restarted the daemon"
  check_contains "${STUB_LOG}" "sudo -n true" \
    "the locked-sudo branch came from the gate probe itself"
  finish_case
}

case_sync_gvisor_delegate_fails_warns() {
  # The delegation runs (passwordless sudo) but gvisor.sh itself fails —
  # here at its download step, before any escalation — and sync still
  # exits 0 with the warning that names the human command, instead of
  # letting `set -euo pipefail` kill the whole run.
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  stub_sudo_passthrough
  gvisor_fixture || return 125
  sync_gvisor_seed_binaries
  export STUB_DOCKER_PS_A="openhands-canvas"
  printf 'Runtimes: runc\n' > "${CASE_HOME}/docker-info"
  export STUB_DOCKER_INFO_FILE="${CASE_HOME}/docker-info" \
    STUB_DOCKER_INFO_POST_RESTART=" Runtimes: runsc runc"
  # a curl that refuses: gvisor.sh dies at its download, before its
  # first sudo escalation, so the STUB_LOG shows the delegation attempt
  # and no restart.
  cat > "${CASE_BIN}/curl" <<'CURL_EOF'
#!/bin/sh
echo "curl $*" >> "$STUB_LOG"
exit 1
CURL_EOF
  chmod +x "${CASE_BIN}/curl"
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a failed gvisor.sh delegation never fails make sync"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] aligning: running docker/gvisor.sh (FORCE_GVISOR_RESTART=1) to land release-${GV_TEST_VER}..." \
    "the fix route still tries the delegation"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] warning: docker/gvisor.sh did not align gVisor (see its output above); run 'make gvisor-install' by hand and re-run make sync" \
    "the delegation-failure warning names the human command"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] warning: gVisor is still drifting — run 'make gvisor-install' when convenient; never enough to fail a sync" \
    "the residual gvisor-only drift is a warning, not a failure"
  check_not_contains "${CASE_HOME}/out.log" "components are still drifting after the fixes" \
    "the gvisor-only drift takes no exit-1 branch"
  check_contains "${CASE_HOME}/out.log" \
    "sync: all components at the pinned versions (open ${OPENCODE_PIN} / director ${DIRECTOR_PIN} / canvas ${CANVAS_PIN})" \
    "the classic final line prints, without the gvisor segment"
  check_contains "${STUB_LOG}" "sudo -n env FORCE_GVISOR_RESTART=1 bash" \
    "the delegation was attempted through sudo -n"
  check_not_contains "${STUB_LOG}" "systemctl restart docker" \
    "the failed installer never reached the restart"
  finish_case
}

case_sync_gvisor_aligned_noop() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  gvisor_fixture || return 125
  sync_gvisor_seed_aligned
  export STUB_DOCKER_PS_A="openhands-canvas" STUB_DOCKER_INFO=" Runtimes: runsc runc"
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "an aligned gvisor keeps sync green"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] aligned: runsc release-${GV_TEST_VER} installed, registered and live" \
    "all four gvisor layers verify without a fix"
  check_not_contains "${CASE_HOME}/out.log" "aligning" "no fix route runs"
  check_not_contains "${STUB_LOG}" "curl" "nothing is fetched"
  check_contains "${CASE_HOME}/out.log" \
    "sync: all components at the pinned versions (open ${OPENCODE_PIN} / director ${DIRECTOR_PIN} / canvas ${CANVAS_PIN}) / gvisor ${GV_TEST_VER}" \
    "final line appends the gvisor segment"
  finish_case
}

case_sync_gvisor_half_install_heals() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  stub_sudo_passthrough
  require_jq || return 125
  gvisor_fixture || return 125
  stub_gvisor_curl
  sync_gvisor_seed_half_install
  export STUB_DOCKER_PS_A="openhands-canvas" STUB_DOCKER_INFO=" Runtimes: runsc runc"
  # The 2026-12-10 incident state: binaries at the pin, runtime
  # registered, daemon live — but the install marker and the gvisor-bin/
  # companions missing, so `runsc version` keeps reporting healthy while
  # every `--runtime runsc` container 127s. The marker layer must flag
  # the drift and the fix must land the companions without touching the
  # registered, live daemon.
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync converges a half-installed gvisor"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] drift: ${CASE_HOME}/bin/.factory-gvisor-installed missing or stale — the release-${GV_TEST_VER} install never completed (gvisor-bin/ companions absent)" \
    "the incomplete install is named as drift"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] aligning: running docker/gvisor.sh (FORCE_GVISOR_RESTART=1) to land release-${GV_TEST_VER}..." \
    "the fix route runs the gvisor installer"
  check_contains "${CASE_HOME}/out.log" \
    "installed gvisor-bin/ companions to ${CASE_HOME}/bin/gvisor-bin" \
    "the fix lands the companion sidecar"
  check_contains "${CASE_HOME}/out.log" \
    "runsc runtime already registered in ${CASE_HOME}/etc/docker/daemon.json" \
    "the fix leaves the registration alone"
  check_contains "${CASE_HOME}/out.log" \
    "docker daemon already offers runsc" "the daemon needs no restart to heal"
  check_not_contains "${STUB_LOG}" "systemctl restart" "the fix never restarts the daemon"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] aligned: runsc release-${GV_TEST_VER} installed, registered and live" \
    "the re-check verifies all four layers"
  check_contains "${CASE_HOME}/out.log" \
    "sync: all components at the pinned versions (open ${OPENCODE_PIN} / director ${DIRECTOR_PIN} / canvas ${CANVAS_PIN}) / gvisor ${GV_TEST_VER}" \
    "final line appends the gvisor segment"
  finish_case
}

case_sync_gvisor_restart_pending_heals() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  stub_sudo_passthrough
  require_jq || return 125
  gvisor_fixture || return 125
  stub_gvisor_curl
  sync_gvisor_seed_aligned
  export STUB_DOCKER_PS_A="openhands-canvas"
  # Binary and daemon.json are at the pin, but the live daemon has not
  # been told yet — the state `make gvisor-install` leaves on a box with
  # running containers. The fix's forced restart flips the probe even
  # though `docker ps -q` is non-empty.
  printf 'Runtimes: runc\n' > "${CASE_HOME}/docker-info"
  export STUB_DOCKER_INFO_FILE="${CASE_HOME}/docker-info" \
    STUB_DOCKER_INFO_POST_RESTART=" Runtimes: runsc runc" \
    STUB_DOCKER_PS_Q="prod-container-id"
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync converges the restart-pending state"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] drift: the live docker daemon does not offer runsc (restart pending)" \
    "the pending restart is the drift"
  check_not_contains "${CASE_HOME}/out.log" "no runsc binary" "the binaries are at the pin"
  check_contains "${CASE_HOME}/out.log" \
    "restarted docker to activate the runsc runtime" \
    "the forced restart happens despite the containers"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] aligned: runsc release-${GV_TEST_VER} installed, registered and live" \
    "the re-check sees a daemon that now offers runsc"
  check_contains "${CASE_HOME}/out.log" \
    "sync: all components at the pinned versions (open ${OPENCODE_PIN} / director ${DIRECTOR_PIN} / canvas ${CANVAS_PIN}) / gvisor ${GV_TEST_VER}" \
    "final line appends the gvisor segment"
  check_contains "${STUB_LOG}" "systemctl restart docker" "the restart ran under the harness"
  finish_case
}

case_sync_gvisor_skipped() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  gvisor_fixture || return 125
  sync_gvisor_seed_aligned
  export STUB_DOCKER_PS_A="openhands-canvas" \
    STUB_DOCKER_INFO=" Runtimes: runsc runc" \
    SKIP_GVISOR=1
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_GVISOR=1 keeps sync green"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] SKIP_GVISOR=1 — skipping" "the skip line names the off switch"
  check_not_contains "${CASE_HOME}/out.log" "[gvisor] aligned" \
    "a skipped gvisor is not verified"
  check_not_contains "${CASE_HOME}/out.log" "/ gvisor" \
    "final line keeps the three-pin form"
  finish_case
}

case_sync_gvisor_out_of_scope() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "an unprovisioned, unopted-in machine stays green"
  check_not_contains "${CASE_HOME}/out.log" "[gvisor]" \
    "gVisor is silent when out of scope"
  check_contains "${CASE_HOME}/out.log" \
    "sync: all components at the pinned versions (open ${OPENCODE_PIN} / director ${DIRECTOR_PIN} / canvas ${CANVAS_PIN})" \
    "the three-pin final line is unchanged"
  check_not_contains "${CASE_HOME}/out.log" "/ gvisor" \
    "final line does not claim a gvisor segment"
  finish_case
}

case_sync_gvisor_env_opt_in() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  gvisor_fixture || return 125
  sync_gvisor_seed_aligned
  install_queue_units
  printf 'QUEUE_SANDBOX=gvisor\n' \
    >> "${CASE_HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.env"
  export STUB_DOCKER_PS_A="openhands-canvas" STUB_DOCKER_INFO=" Runtimes: runsc runc"
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a queue instance's opt-in puts gVisor in scope"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] aligned: runsc release-${GV_TEST_VER} installed, registered and live" \
    "the opt-in scope verifies gvisor even on a machine without a prior install"
  check_not_contains "${CASE_HOME}/out.log" "aligning" "gvisor already aligned — nothing to fix"
  check_contains "${CASE_HOME}/out.log" \
    "sync: all components at the pinned versions (open ${OPENCODE_PIN} / director ${DIRECTOR_PIN} / canvas ${CANVAS_PIN}) / gvisor ${GV_TEST_VER}" \
    "final line appends the gvisor segment"
  finish_case
}

case_sync_gvisor_check_report_only() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  # A queue instance's QUEUE_SANDBOX=gvisor puts gVisor in scope on a
  # machine with no binaries: --check reports the binary drift and exits
  # 1 without applying any fix (also covers the binary-layer drift line,
  # which the short-circuit hides from the other fix cases).
  install_queue_units
  printf 'QUEUE_SANDBOX=gvisor\n' \
    >> "${CASE_HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.env"
  export STUB_DOCKER_PS_A="openhands-canvas" STUB_DOCKER_INFO=" Runtimes: runc"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 1 "${rc}" "--check exits 1 with gvisor drifted"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] drift: no runsc binary in ${CASE_HOME}/bin" "the missing runsc binary is named"
  check_not_contains "${CASE_HOME}/out.log" "does not register the runsc runtime" \
    "a binary drift short-circuits the deeper layers"
  check_not_contains "${CASE_HOME}/out.log" "aligning" "--check applies no fixes"
  check_not_contains "${CASE_HOME}/out.log" "/ gvisor" \
    "final line keeps the three-pin form"
  check_not_contains "${STUB_LOG}" "sudo install" "--check runs no installer"
  finish_case
}

case_status_queue_active() {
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
  install_queue_units
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with an active drainer timer"
  check_contains "${CASE_HOME}/out.log" "opencode-queue@${QUEUE_SLUG}.timer active" "the board has an ok drainer row"
  check_contains "${CASE_HOME}/out.log" "timer active" "an active timer is ok"
  check_contains "${CASE_HOME}/out.log" "status: 7 ok, 0 degraded, 0 down" "summary counts all seven rows ok"
  finish_case
}

case_status_queue_absent() {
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
  check_contains "${CASE_HOME}/out.log" "not installed" "the missing install is a warning, not an error"
  check_contains "${CASE_HOME}/out.log" "status: 6 ok, 1 degraded, 0 down" "summary counts the degraded drainer row"
  finish_case
}

case_status_queue_skips() {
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
  SKIP_QUEUE=1 bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with the drainer skipped"
  check_contains "${CASE_HOME}/out.log" "skipped (SKIP_QUEUE=1)" "the skipped row says so"
  check_contains "${CASE_HOME}/out.log" "status: 6 ok, 1 degraded, 0 down" "summary counts the skipped row"
  finish_case
}

# --- queue list batched graphql timelines (#447, #500) --------------------------
# The list path fetches each shown human/ready issue's label timeline and each
# done issue's linked pull request with ONE `gh api graphql` call carrying an
# i<N>: issue(number: N) alias per issue, instead of per-row `gh api
# .../timeline --paginate` and `gh pr list --search "Closes #N"` calls. The
# case replays all call shapes against the very GhStubBody the Go tests embed
# (#324: stubbed here, also tested there), asserting the per-issue envelope
# and that the claim-flow issues(labels:) query still falls through the
# dispatch.

case_queue_list_graphql_timelines() {
  new_case
  awk '
    !started && /^const GhStubBody = `/ { sub(/^const GhStubBody = `/,""); started=1 }
    started {
      line=$0
      sub(/`$/, "", line)
      print line
      if (line != $0) exit
    }
  ' "${ROOT}/internal/testgh/testgh.go" > "${CASE_HOME}/gh-stub-body.sh"
  { printf '#!/bin/sh\n'; cat "${CASE_HOME}/gh-stub-body.sh"; } > "${CASE_BIN}/gh"
  chmod +x "${CASE_BIN}/gh"
  mkdir -p "${CASE_HOME}/stub-data"
  : > "${CASE_HOME}/stub-data/gqltimeline-43"
  printf 'needs-human 2026-11-28T18:00:00Z\nneeds-human 2026-11-29T23:05:00Z\n' > "${CASE_HOME}/stub-data/gqltimeline-44"
  printf 'agent-ready 2026-12-06T22:10:00Z\n' > "${CASE_HOME}/stub-data/gqltimeline-45"
  printf '{"url":"https://github.com/mlhamel/factory/pull/99","state":"MERGED","createdAt":"2026-11-30T14:30:00Z","mergedAt":"2026-12-01T09:00:01Z"}\n' > "${CASE_HOME}/stub-data/gqlpr-42"
  printf '45\n' > "${CASE_HOME}/stub-data/rows-agent-ready"
  export GH_STUB_DATA="${CASE_HOME}/stub-data"
  export GH_STUB_LOG="${CASE_HOME}/gh-stub.log"

  timeline_query='query{repository(owner:"mlhamel/factory",name:"factory"){i43: issue(number: 43) { labeled: timelineItems(last: 50, itemTypes: [LABELED_EVENT]) { nodes { ... on LabeledEvent { createdAt label { name } } } } }, i44: issue(number: 44) { labeled: timelineItems(last: 50, itemTypes: [LABELED_EVENT]) { nodes { ... on LabeledEvent { createdAt label { name } } } } }, i45: issue(number: 45) { labeled: timelineItems(last: 50, itemTypes: [LABELED_EVENT]) { nodes { ... on LabeledEvent { createdAt label { name } } } } } }}'
  gh api graphql -f "query=${timeline_query}" > "${CASE_HOME}/gql-timelines.json"
  local rc=$?
  check_rc 0 "${rc}" "the graphql stub replays the batched timeline query"
  check_contains "${CASE_HOME}/gql-timelines.json" '"i43":{"labeled":{"nodes":[]}}' "i43 with no fixture events folds to an empty nodes array"
  check_contains "${CASE_HOME}/gql-timelines.json" '"i44":{"labeled":{"nodes":[{"createdAt":"2026-11-28T18:00:00Z","label":{"name":"needs-human"}},{"createdAt":"2026-11-29T23:05:00Z","label":{"name":"needs-human"}}]}}' "i44 folds both fixture events oldest-first"
  check_contains "${CASE_HOME}/gql-timelines.json" '"i45":{"labeled":{"nodes":[{"createdAt":"2026-12-06T22:10:00Z","label":{"name":"agent-ready"}}]}}' "i45 folds its one agent-ready event"
  check_contains "${GH_STUB_LOG}" "gh api graphql" "the stub log records the graphql call"
  check_not_contains "${GH_STUB_LOG}" "/timeline" "no per-row REST timeline call is left in the shape"

  done_query='query{repository(owner:"mlhamel/factory",name:"factory"){i42: issue(number: 42) { prs: timelineItems(last: 50, itemTypes: [CONNECTED_EVENT]) { nodes { ... on ConnectedEvent { subject { ... on PullRequest { url state createdAt mergedAt } } } } } } }}'
  gh api graphql -f "query=${done_query}" > "${CASE_HOME}/gql-prs.json"
  check_rc 0 "$?" "the graphql stub replays the batched linked-PR query"
  check_contains "${CASE_HOME}/gql-prs.json" '"i42":{"labeled":{"nodes":[]},"prs":{"nodes":[{"subject":{"url":"https://github.com/mlhamel/factory/pull/99","state":"MERGED","createdAt":"2026-11-30T14:30:00Z","mergedAt":"2026-12-01T09:00:01Z"}}]}}' "the gqlpr fixture folds under the done issue's prs.subject nodes"

  claim_out="$(gh api graphql -f query='{ repository(owner: "mlhamel/factory", name: "factory") { issues(labels: ["agent-ready"], states: [OPEN], first: 100, orderBy: { field: CREATED_AT, direction: ASC }) { nodes { number } } } }' --jq '.data.repository.issues.nodes[0].number // empty')"
  printf '%s\n' "${claim_out}" > "${CASE_HOME}/claim.out"
  check_contains "${CASE_HOME}/claim.out" "45" "the claim-flow issues(labels:) call still falls through the graphql dispatch"

  # #504: the stub refuses a GitHub-rejected document instead of replaying
  # a fixture — the #496 truncation class exits 4 with the reject line.
  gh api graphql -f query="${timeline_query%%nodes*}" > "${CASE_HOME}/gql-truncated.out" 2> "${CASE_HOME}/gql-truncated.err"
  check_rc_nonzero "$?" "a truncated graphql document is refused, not replayed"
  check_contains "${CASE_HOME}/gql-truncated.err" "gh: graphql query rejected: " "the refusal names the validation reason on stderr"
  finish_case
}

# --- docker/session-run.sh: dry-run mints no real token (#246) ---------------

# session_run_fix_repo DIR — minimal repo checkout that satisfies
# session-run.sh's prerequisites: a .git with one commit, git identity, and
# an executable openhands/bin/gh-app-token stub that records invocations in
# STUB_LOG and prints a fake token.
session_run_fix_repo() {
  local repo="$1"
  git init -q "${repo}"
  git -C "${repo}" config user.name "Session-run test"
  git -C "${repo}" config user.email "session-run@example.invalid"
  git -C "${repo}" commit -q --allow-empty -m "fixture"
  mkdir -p "${repo}/openhands/bin"
  cat > "${repo}/openhands/bin/gh-app-token" <<'TOKEN_EOF'
#!/bin/sh
echo "gh-app-token $*" >> "${STUB_LOG}"
printf '%s' "ghs_faketoken0000000000000000000000000000"
TOKEN_EOF
  chmod +x "${repo}/openhands/bin/gh-app-token"
}

# session_run_env REPO — export the env a sandboxed session-run.sh call needs.
session_run_env() {
  local repo="$1"
  export QUEUE_REPO_DIR="${repo}"
  export QUEUE_WORKTREE_DIR="${CASE_HOME}/worktrees"
  export QUEUE_LOG_DIR="${CASE_HOME}/logs"
  export XDG_RUNTIME_DIR="${CASE_HOME}/xdgrt"
  export QUEUE_GH_APP_ID="999998"
  export GITHUB_APP_KEY_FILE="${CASE_HOME}/app.pem"
  mkdir -p "${CASE_HOME}/worktrees" "${CASE_HOME}/logs" "${CASE_HOME}/xdgrt"
  : > "${GITHUB_APP_KEY_FILE}"
}

# session_run_mount_path FILE — the /secrets/gh-token ro-mount's host source
# as printed in the docker run line, or empty when the mount is absent.
session_run_mount_path() {
  local file="$1"
  grep -o -- '-v [^ ]*:/secrets/gh-token:ro' "${file}" | head -n 1 \
    | sed -e 's/^-v //' -e 's#:/secrets/gh-token:ro$##'
}

case_docker_session_run_dryrun_no_token() {
  require_python3 || return 0
  new_case
  local repo rc mnt
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  bash -x "${ROOT}/docker/session-run.sh" 246 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 0 "${rc}" "dry-run exits 0"
  check_not_contains "${STUB_LOG}" "gh-app-token token" \
    "dry-run never calls gh-app-token"
  mnt="$(session_run_mount_path "${CASE_HOME}/dry.out")"
  case "${mnt}" in
    */factory-gh-token-dryrun.[A-Za-z0-9]*) : ;;
    *) echo "  FAIL: printed mount source is not a dry-run placeholder (got '${mnt:-none}')" >&2
       CASE_FAILED=1 ;;
  esac
  case "${mnt}" in
    "${CASE_HOME}/xdgrt"/*) : ;;
    *) echo "  FAIL: placeholder is not in XDG_RUNTIME_DIR (got '${mnt:-none}')" >&2
       CASE_FAILED=1 ;;
  esac
  ls -A "${CASE_HOME}/xdgrt" > "${CASE_HOME}/xdgrt.listing" 2>/dev/null
  check_empty "${CASE_HOME}/xdgrt.listing" \
    "EXIT trap cleared the dry-run placeholder file"
  check_contains "${CASE_HOME}/dry.err" \
    "<dry-run placeholder: not a real GitHub App token>" \
    "placeholder file carries the canary content"
  check_contains "${CASE_HOME}/dry.err" "chmod 600 " \
    "placeholder file is chmod 600"
  finish_case
}

case_docker_session_run_real_mints_token() {
  require_python3 || return 0
  new_case
  local repo rc mnt
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  bash -x "${ROOT}/docker/session-run.sh" 246 --prompt "hello" \
    > "${CASE_HOME}/real.out" 2> "${CASE_HOME}/real.err" || rc=$?
  check_rc 0 "${rc}" "real run exits 0 against the docker stub"
  check_contains "${STUB_LOG}" "gh-app-token token --repo mlhamel/factory" \
    "real run still mints the token"
  mnt="$(session_run_mount_path "${STUB_LOG}")"
  case "${mnt}" in
    "${CASE_HOME}/xdgrt"/factory-gh-token.[A-Za-z0-9]*) : ;;
    *) echo "  FAIL: docker run did not mount a real token file (got '${mnt:-none}')" >&2
       CASE_FAILED=1 ;;
  esac
  ls -A "${CASE_HOME}/xdgrt" > "${CASE_HOME}/xdgrt.listing" 2>/dev/null
  check_empty "${CASE_HOME}/xdgrt.listing" \
    "EXIT trap cleared the real token file"
  finish_case
}

# --- #613: the docker-mode drainer hands the script its own stamp and
# transcript name (QUEUE_DOCKER_STAMP / QUEUE_DOCKER_LOG_NAME) so the Go-side
# logFile and the script-side session identity stay in sync, and passes the
# prompt as --prompt-file instead of --prompt.

case_docker_session_run_drainer_knobs_dryrun() {
  require_python3 || return 0
  new_case
  local repo rc logf
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  printf '%s\n' "canary-613-prompt" > "${CASE_HOME}/prompt.txt"
  export QUEUE_DOCKER_STAMP="20261210-114905"
  export QUEUE_DOCKER_LOG_NAME="issue-42-20261210-114905.log"
  rc=0
  bash "${ROOT}/docker/session-run.sh" 42 --prompt-file "${CASE_HOME}/prompt.txt" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 0 "${rc}" "dry-run with drainer knobs exits 0"
  check_contains "${CASE_HOME}/dry.out" \
    "-v ${CASE_HOME}/logs/issue-42-20261210-114905.log:/logs/session.log" \
    "QUEUE_DOCKER_LOG_NAME is joined onto QUEUE_LOG_DIR"
  check_contains "${CASE_HOME}/dry.out" "docker-42-20261210-114905" \
    "the session dir carries the drainer stamp"
  check_contains "${CASE_HOME}/dry.out" \
    "--name factory-queue-42-20261210-114905" \
    "the container name carries the drainer stamp"
  check_contains "${CASE_HOME}/dry.out" 'PROMPT=\<redacted\ len=17\>' \
    "the redacted prompt length mirrors the --prompt-file content"
  check_not_contains "${CASE_HOME}/dry.out" "canary-613-prompt" \
    "the prompt text is redacted in the dry-run line"
  check_contains "${CASE_HOME}/dry.out" '--format\ json' \
    "the dry-run inner command carries --format json"
  check_not_contains "${STUB_LOG}" "docker run " \
    "dry-run never runs a container (fence bootstrap may touch docker)"
  logf="${CASE_HOME}/logs/issue-42-20261210-114905.log"
  if [ ! -f "${logf}" ]; then
    echo "  FAIL: the drainer-named transcript is not pre-created" >&2
    CASE_FAILED=1
  fi
  check_contains "${logf}" "BOUND 127.0.0.2:" \
    "the fence proxy bootstrap is visible in the pre-created transcript"
  check_not_contains "${logf}" "session exited" \
    "dry-run leaves no container output in the transcript"
  finish_case
}

# --- docker/session-run.sh: QUEUE_DOCKER_RUNTIME passthrough (#597) -------
# gVisor mode (#597) names this runsc; the knob itself is generic — unset
# keeps the docker daemon default with no --runtime flag on the run line.

case_docker_session_run_runtime_passthrough() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  export QUEUE_DOCKER_RUNTIME="runsc"
  export QUEUE_DOCKER_STAMP="20261210-114905"
  rc=0
  bash "${ROOT}/docker/session-run.sh" 597 --prompt "hello" --dry-run \
    > "${CASE_HOME}/gvisor.out" 2> "${CASE_HOME}/gvisor.err" || rc=$?
  check_rc 0 "${rc}" "dry-run with QUEUE_DOCKER_RUNTIME=runsc exits 0"
  check_contains "${CASE_HOME}/gvisor.out" '--runtime runsc' \
    "the runtime knob rides the run line as --runtime runsc"
  unset QUEUE_DOCKER_RUNTIME
  export QUEUE_DOCKER_STAMP="20261210-114906"
  rc=0
  bash "${ROOT}/docker/session-run.sh" 597 --prompt "hello" --dry-run \
    > "${CASE_HOME}/default.out" 2> "${CASE_HOME}/default.err" || rc=$?
  check_rc 0 "${rc}" "dry-run without the runtime knob exits 0"
  check_not_contains "${CASE_HOME}/default.out" '--runtime' \
    "an unset QUEUE_DOCKER_RUNTIME stays flag-free (daemon default)"
  finish_case
}

case_docker_session_run_prompt_file_real() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  printf '%s\n' "canary-613-prompt" > "${CASE_HOME}/prompt.txt"
  export QUEUE_DOCKER_STAMP="20261210-114905"
  export QUEUE_DOCKER_LOG_NAME="issue-42-20261210-114905.log"
  rc=0
  bash "${ROOT}/docker/session-run.sh" 42 --prompt-file "${CASE_HOME}/prompt.txt" \
    > "${CASE_HOME}/real.out" 2> "${CASE_HOME}/real.err" || rc=$?
  check_rc 0 "${rc}" "a --prompt-file real run exits 0 against the docker stub"
  check_contains "${CASE_HOME}/real.out" "session exited rc=0" \
    "the script relays the container exit code"
  check_contains "${STUB_LOG}" "gh-app-token token --repo mlhamel/factory" \
    "the real run still mints the token"
  check_contains "${STUB_LOG}" "-e PROMPT=canary-613-prompt" \
    "--prompt-file content arrives as the container's PROMPT env"
  check_not_contains "${STUB_LOG}" "canary-613-promptcanary" \
    "the prompt file content must reach the container exactly once"
  check_contains "${STUB_LOG}" "--format json" \
    "the container command keeps --format json"
  check_contains "${STUB_LOG}" \
    "-v ${CASE_HOME}/logs/issue-42-20261210-114905.log:/logs/session.log" \
    "the drainer-named transcript is mounted at /logs/session.log"
  check_contains "${STUB_LOG}" "--name factory-queue-42-20261210-114905" \
    "the container name carries the drainer stamp"
  if [ -d "${CASE_HOME}/worktrees/docker-42-20261210-114905/.git" ]; then
    : ;
  else
    echo "  FAIL: the session clone is kept under the drainer-stamped worktree name" >&2
    CASE_FAILED=1
  fi
  finish_case
}

# --- egress allow-list as config (#649): defaults live in
# docker/egress-allow-hosts.txt, per-repo extras ride
# QUEUE_EGRESS_ALLOW_HOSTS (factory.toml egress_allow_hosts); the
# loader is fail-closed on a missing or host-less data file.

case_docker_session_run_egress_extras_dryrun() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  export QUEUE_EGRESS_ALLOW_HOSTS=" host.docker.internal , reg.example , reg.example "
  rc=0
  bash "${ROOT}/docker/session-run.sh" 649 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 0 "${rc}" "fence dry-run with extras exits 0"
  check_contains "${CASE_HOME}/dry.err" \
    "allow=api.github.com,github.com,proxy.golang.org,sum.golang.org,crates.io,index.crates.io,static.crates.io,registry.npmjs.org,models.opencode.ai,host.docker.internal,reg.example,reg.example" \
    "extras append trimmed to the full default allow-list"
  finish_case
}

case_docker_session_run_egress_list_missing() {
  new_case
  local fixture rc
  fixture="${CASE_HOME}/fake"
  mkdir -p "${fixture}/docker"
  cp "${ROOT}/docker/session-run.sh" "${fixture}/docker/session-run.sh"
  printf 'OPENCODE_VERSION=0.0.0-egress-fixture\n' > "${fixture}/versions.env"
  rc=0
  bash "${fixture}/docker/session-run.sh" 649 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 3 "${rc}" "a missing egress data file aborts fail-closed (exit 3)"
  check_contains "${CASE_HOME}/dry.err" \
    "egress-allow-hosts.txt missing" \
    "the missing data file is named on stderr"
  finish_case
}

case_docker_session_run_egress_list_hostless() {
  new_case
  local fixture rc
  fixture="${CASE_HOME}/fake"
  mkdir -p "${fixture}/docker"
  cp "${ROOT}/docker/session-run.sh" "${fixture}/docker/session-run.sh"
  printf 'OPENCODE_VERSION=0.0.0-egress-fixture\n' > "${fixture}/versions.env"
  printf '# comment-only file, no host anywhere\n#\n' \
    > "${fixture}/docker/egress-allow-hosts.txt"
  rc=0
  bash "${fixture}/docker/session-run.sh" 649 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 3 "${rc}" "a host-less egress data file aborts fail-closed (exit 3)"
  check_contains "${CASE_HOME}/dry.err" \
    "has no allow-listed host" \
    "the host-less data file is named on stderr"
  finish_case
}

# --- docker/egress fence (#612): per-session --internal net + allow-list
# proxy. The docker network probes go through stub_docker (create/inspect/rm
# branches above) so the REAL egress-proxy.py runs, bound to the stub's
# 127.0.0.2 gateway; the proxy's own CONNECT gating has direct cases below.

case_docker_session_run_fence_dryrun_args() {
  require_python3 || return 0
  new_case
  local repo rc proxy_env digits port
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  bash "${ROOT}/docker/session-run.sh" 612 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 0 "${rc}" "fence dry-run exits 0"
  check_contains "${STUB_LOG}" \
    "docker network create --internal factory-fence-612-" \
    "dry-run provisions the fence network for real"
  check_contains "${CASE_HOME}/dry.err" \
    "queue-docker: fence factory-fence-612-" \
    "the fence bootstrap is echoed"
  check_contains "${CASE_HOME}/dry.err" \
    "allow=api.github.com,github.com,proxy.golang.org,sum.golang.org,crates.io,index.crates.io,static.crates.io,registry.npmjs.org,models.opencode.ai" \
    "the fence echo renders the full EGRESS_ALLOW_HOSTS list"
  check_contains "${CASE_HOME}/dry.out" \
    "--network factory-fence-612-" \
    "the docker run joins the fenced network"
  check_contains "${CASE_HOME}/dry.out" \
    "--add-host host.docker.internal:127.0.0.2" \
    "the fence gateway is pinned as host.docker.internal"
  proxy_env="$(grep -o 'HTTPS_PROXY=http://host.docker.internal:[0-9]*' "${CASE_HOME}/dry.out" | head -n 1)"
  digits="${proxy_env#HTTPS_PROXY=http://host.docker.internal:}"
  case "${digits}" in
    ''|*[!0-9]*)
      echo "  FAIL: HTTPS_PROXY points at the fence proxy port (got '${proxy_env:-none}')" >&2
      CASE_FAILED=1 ;;
    *) : ;;
  esac
  port="$(grep -o 'proxy=:[0-9]*' "${CASE_HOME}/dry.err" | head -n 1 | cut -d: -f2)"
  if [ -n "${port}" ] && [ "${digits}" = "${port}" ]; then
    : > "${CASE_HOME}/proxy.port-matches"
  else
    echo "  FAIL: printed proxy port agrees with the fence echo (env '${digits}', echo '${port:-none}')" >&2
    CASE_FAILED=1
  fi
  check_contains "${CASE_HOME}/dry.out" \
    'NO_PROXY=host.docker.internal\,localhost\,127.0.0.1' \
    "the gateway and loopback are exempt from the proxy"
  check_not_contains "${STUB_LOG}" "docker run " \
    "dry-run still prints args instead of running"
  check_contains "${STUB_LOG}" "network rm factory-fence-612-" \
    "the EXIT trap tears down the fence network"
  ls -A "${CASE_HOME}/xdgrt" > "${CASE_HOME}/xdgrt.listing" 2>/dev/null
  check_empty "${CASE_HOME}/xdgrt.listing" \
    "the EXIT trap cleared the fence port file too"
  finish_case
}

case_docker_session_run_fence_create_fails() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  STUB_DOCKER_NET_CREATE_RC=1 bash "${ROOT}/docker/session-run.sh" 612 --prompt "hello" --dry-run \
    > "${CASE_HOME}/fail.out" 2> "${CASE_HOME}/fail.err" || rc=$?
  check_rc_nonzero "${rc}" "a failed fence create aborts the session"
  check_contains "${CASE_HOME}/fail.err" \
    "queue-docker: fence network create failed; aborting" \
    "the abort names the fence failure"
  check_not_contains "${STUB_LOG}" "docker run " \
    "fail-closed: no container is launched without the fence"
  finish_case
}

case_docker_session_run_fence_proxy_dead() {
  require_python3 || return 0
  new_case
  local repo rc
  # python3 present but the bind IP is not — the proxy dies before writing
  # the port file and the session aborts instead of running unfenced.
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  STUB_DOCKER_FENCE_GW="999.999.999.999" bash "${ROOT}/docker/session-run.sh" 612 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dead.out" 2> "${CASE_HOME}/dead.err" || rc=$?
  check_rc_nonzero "${rc}" "a proxy that cannot bind aborts the session"
  check_contains "${CASE_HOME}/dead.err" \
    "queue-docker: fence proxy failed to start; aborting (fail-closed)" \
    "the abort names the dead proxy"
  check_not_contains "${STUB_LOG}" "docker run " \
    "fail-closed: no container is launched without the proxy alive"
  check_contains "${STUB_LOG}" "network rm factory-fence-612-" \
    "the EXIT trap tears down the half-built fence"
  finish_case
}

case_docker_session_run_fence_pidfile() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  bash -x "${ROOT}/docker/session-run.sh" 612 --prompt "hello" --dry-run \
    > "${CASE_HOME}/pid.out" 2> "${CASE_HOME}/pid.err" || rc=$?
  check_rc 0 "${rc}" "fence dry-run exits 0"
  grep -Eq "printf '%s\\\\n' [0-9]+( > .*issue-612-[0-9]+\.fence\.pid)?$" \
    "${CASE_HOME}/pid.err" || {
    echo "  FAIL: no trace of writing the fence proxy pidfile" >&2
    CASE_FAILED=1
  }
  grep -Eq "rm -f .*issue-612-[0-9]+\.fence\.pid$" \
    "${CASE_HOME}/pid.err" || {
    echo "  FAIL: no trace of the EXIT trap clearing the fence pidfile" >&2
    CASE_FAILED=1
  }
  ls "${CASE_HOME}/logs"/issue-612-*.fence.pid \
    > "${CASE_HOME}/pid.left" 2>/dev/null
  check_empty "${CASE_HOME}/pid.left" \
    "no fence pidfile survives the session"
  finish_case
}

case_docker_session_run_bridge_override_unfenced() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  export QUEUE_DOCKER_NETWORK=bridge
  rc=0
  bash "${ROOT}/docker/session-run.sh" 612 --prompt "hello" --dry-run \
    > "${CASE_HOME}/bridge.out" 2> "${CASE_HOME}/bridge.err" || rc=$?
  check_rc 0 "${rc}" "the explicit bridge override exits 0"
  check_contains "${CASE_HOME}/bridge.err" \
    "network=bridge override: session container is UNFENCED" \
    "the unfenced override is loudly warned about"
  check_contains "${CASE_HOME}/bridge.out" "--network bridge" \
    "the explicit mode is honored"
  check_contains "${CASE_HOME}/bridge.out" \
    "--add-host host.docker.internal:host-gateway" \
    "the host-gateway pin survives in bridge mode"
  check_not_contains "${STUB_LOG}" "network create" \
    "no fence network is provisioned in override mode"
  check_not_contains "${CASE_HOME}/bridge.out" "HTTPS_PROXY" \
    "no proxy env is injected in bridge override mode"
  finish_case
}

case_docker_egress_proxy_deny_default() {
  require_python3 || return 0
  new_case
  local pid port
  python3 "${ROOT}/docker/egress-proxy.py" \
    --bind 127.0.0.1 --port-file "${CASE_HOME}/port" \
    --allow github.com > "${CASE_HOME}/proxy.err" 2>&1 &
  pid=$!
  port=""
  for _ in $(seq 1 50); do
    if [ -s "${CASE_HOME}/port" ]; then
      port="$(cat "${CASE_HOME}/port")"
      break
    fi
    if ! kill -0 "${pid}" 2>/dev/null; then
      break
    fi
    sleep 0.2
  done
  [ -n "${port}" ] || {
    echo "  FAIL: egress proxy never published a port within 10s" >&2
    sed 's/^/    /' "${CASE_HOME}/proxy.err" >&2
    CASE_FAILED=1
  }
  python3 - "${port}" > "${CASE_HOME}/deny.out" <<'PROBE_EOF'
import socket, sys
s = socket.create_connection(("127.0.0.1", int(sys.argv[1])), timeout=10)
s.sendall(b"CONNECT example.com:443 HTTP/1.1\r\nHost: example.com\r\n\r\n")
resp = s.recv(4096)
print(resp.split(b"\r\n")[0].decode())
print("closed" if not s.recv(4096) else "open")
s.close()
PROBE_EOF
  check_contains "${CASE_HOME}/deny.out" "403 Forbidden" \
    "an unlisted host is answered 403, never tunneled"
  check_contains "${CASE_HOME}/deny.out" "closed" \
    "the gate closes the connection after the 403"
  check_contains "${CASE_HOME}/proxy.err" "DENY example.com:443" \
    "the denial is logged to the proxy stderr"
  kill "${pid}" 2>/dev/null || true
  wait "${pid}" 2>/dev/null || true
  finish_case
}

case_docker_egress_proxy_allow_tunnel() {
  require_python3 || return 0
  new_case
  local pid hpid http_port port
  http_port="$(free_port)"
  python3 -m http.server "${http_port}" --bind 127.0.0.1 \
    > "${CASE_HOME}/http.err" 2>&1 &
  hpid=$!
  python3 "${ROOT}/docker/egress-proxy.py" \
    --bind 127.0.0.1 --port-file "${CASE_HOME}/port" \
    --allow 127.0.0.1 > "${CASE_HOME}/proxy.err" 2>&1 &
  pid=$!
  port=""
  for _ in $(seq 1 50); do
    if [ -s "${CASE_HOME}/port" ]; then
      port="$(cat "${CASE_HOME}/port")"
      break
    fi
    if ! kill -0 "${pid}" 2>/dev/null; then
      break
    fi
    sleep 0.2
  done
  [ -n "${port}" ] || {
    echo "  FAIL: egress proxy never published a port within 10s" >&2
    sed 's/^/    /' "${CASE_HOME}/proxy.err" >&2
    CASE_FAILED=1
  }
  python3 - "${port}" "${http_port}" > "${CASE_HOME}/allow.out" <<'PROBE_EOF'
import socket, sys
proxy_port, target_port = int(sys.argv[1]), int(sys.argv[2])
s = socket.create_connection(("127.0.0.1", proxy_port), timeout=10)
s.sendall(b"CONNECT 127.0.0.1:%d HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n" % target_port)
head = b""
while b"\r\n\r\n" not in head:
    head += s.recv(4096)
print(head.split(b"\r\n")[0].decode())
s.sendall(b"GET / HTTP/1.0\r\n\r\n")
body = b""
while True:
    chunk = s.recv(4096)
    if not chunk:
        break
    body += chunk
print("listing" if b"Directory listing for /" in body else "no-listing")
s.close()
PROBE_EOF
  check_contains "${CASE_HOME}/allow.out" "200 Connection established" \
    "a listed host gets the CONNECT tunnel established"
  check_contains "${CASE_HOME}/allow.out" "listing" \
    "the tunnel actually carries the HTTP round-trip"
  check_contains "${CASE_HOME}/proxy.err" \
    "ALLOW 127.0.0.1:${http_port}" \
    "the allowed tunnel is logged"
  kill "${pid}" "${hpid}" 2>/dev/null || true
  wait "${pid}" "${hpid}" 2>/dev/null || true
  finish_case
}

# --- docker/build.sh: make docker-build builds the session images (#639) ------
#
# docker itself is stubbed (stub_docker): these cases pin the argv that
# docker/build.sh runs — build order (base before layer), the versions.env
# opencode pin as tag (pre-set env override wins), REPO selection and
# validation — never a real image build.

case_docker_build_defaults() {
  new_case
  local pin rc builds
  stub_docker
  unset OPENCODE_VERSION
  . "${ROOT}/versions.env"
  pin="${OPENCODE_VERSION}"
  rc=0
  ( cd "${ROOT}" && make docker-build ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log" || rc=$?
  check_rc 0 "${rc}" "make docker-build exits 0"
  check_contains "${STUB_LOG}" \
    "docker build -f docker/base.Dockerfile -t factory-queue-base:${pin} ." \
    "base builds with the versions.env pin as tag"
  check_contains "${STUB_LOG}" \
    "-f docker/projects/factory.Dockerfile -t factory-queue-factory:${pin} ." \
    "REPO defaults to the factory layer"
  check_contains "${STUB_LOG}" "--build-arg BASE_IMAGE_TAG=${pin}" \
    "the layer FROM follows the base tag"
  check_line_order "${STUB_LOG}" \
    "-f docker/base.Dockerfile" "-f docker/projects/factory.Dockerfile" \
    "base image builds before the repo layer"
  builds="$(grep -c '^docker build ' "${STUB_LOG}")"
  [ "${builds}" -eq 2 ] || {
    echo "  FAIL: exactly two docker builds run (got ${builds})" >&2
    CASE_FAILED=1
  }
  unset OPENCODE_VERSION
  finish_case
}

case_docker_build_repo_layer_select() {
  new_case
  local pin rc
  stub_docker
  unset OPENCODE_VERSION
  . "${ROOT}/versions.env"
  pin="${OPENCODE_VERSION}"
  rc=0
  ( cd "${ROOT}" && make docker-build REPO=second-velocity ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log" || rc=$?
  check_rc 0 "${rc}" "REPO=second-velocity exits 0"
  check_contains "${STUB_LOG}" \
    "-f docker/projects/second-velocity.Dockerfile -t factory-queue-second-velocity:${pin} ." \
    "REPO=second-velocity builds the second-velocity layer"
  check_not_contains "${STUB_LOG}" "factory.Dockerfile" \
    "only the requested layer builds"
  unset OPENCODE_VERSION
  finish_case
}

case_docker_build_unknown_repo_fails() {
  new_case
  local rc
  stub_docker
  rc=0
  ( cd "${ROOT}" && make docker-build REPO=nope ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log" || rc=$?
  check_rc_nonzero "${rc}" "an unknown REPO fails the build"
  check_contains "${CASE_HOME}/err.log" "unknown REPO 'nope'" \
    "the error names the rejected REPO"
  check_contains "${CASE_HOME}/err.log" \
    "available layers: factory second-velocity" \
    "the error names the available layers"
  check_empty "${STUB_LOG}" "no docker command runs for an unknown REPO"
  finish_case
}

case_docker_build_env_override_wins() {
  new_case
  local rc
  stub_docker
  unset OPENCODE_VERSION
  export OPENCODE_VERSION=9.9.9
  rc=0
  ( cd "${ROOT}" && make docker-build ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log" || rc=$?
  check_rc 0 "${rc}" "a build with a pre-set pin override exits 0"
  check_contains "${STUB_LOG}" "factory-queue-base:9.9.9 ." \
    "the override drives the base tag"
  check_contains "${STUB_LOG}" "--build-arg BASE_IMAGE_TAG=9.9.9" \
    "the override feeds the layer FROM"
  unset OPENCODE_VERSION
  finish_case
}

# --- setup-wsl2.sh (#806) ----------------------------------------------------
# The fixture host comes from wsl2_meta (kernel identity files plus an
# optional systemd run-dir) and wsl2_repo (the repo-adjacent sub-scripts as
# log markers); the PATH tools come from wsl2_stubs_full. Every case resets
# each script knob first (new_case only sanitizes the drainer env), then
# exports exactly what it exercises.

# wsl2_reset_env — a leftover SKIP_*/STUB_*/WSL_* from an earlier wsl2 case
# would silently reshuffle a later run, so unset them all up front.
wsl2_reset_env() {
  unset WSL_META_DIR WSL_CONF SKIP_PREREQ SKIP_OPENCODE FORCE_OPENCODE \
    SKIP_GO FORCE_GO SKIP_PACKAGES SKIP_SANDBOX QUEUE_REPO QUEUE_REPO_DIR \
    STUB_APT_GET_RC STUB_GIT_URL STUB_GIT_RC STUB_MAKE_RC \
    STUB_FACTORY_SETUP_RC STUB_GO_CURRENT_FILE STUB_GH_APP_RC \
    STUB_GVISOR_RC STUB_DOCKER_INFO_RC STUB_RUNSC_PROOF_RC
}

# wsl2_run — invokes the fixture copy the way a user does (bash <repo>/… from
# the case HOME) and captures both streams; the exit code is read right after.
wsl2_run() {
  ( cd "${CASE_HOME}" && bash "${CASE_HOME}/repo/setup-wsl2.sh" ) \
    > "${CASE_HOME}/out.log" 2>&1
}

case_setup_wsl2_happy() {
  new_case
  wsl2_reset_env
  # the dev box may carry a real opencode (host /usr/local/bin); strip the
  # dir before the stubs land one in CASE_BIN — `command -v opencode`
  # must miss here so stage 4 takes the install route, and the fake
  # installer must never overwrite a real host binary (it lands exactly
  # where `command -v opencode` resolves).
  local no_oc_path
  no_oc_path="$(path_without opencode)"
  wsl2_repo
  WSL_META_DIR="$(wsl2_meta)"
  export WSL_META_DIR
  wsl2_stubs_full
  export QUEUE_REPO="mlhamel/factory-queue"
  export STUB_LAND_OPENCODE=1
  export PATH="${CASE_BIN}:${no_oc_path}"
  wsl2_run
  local rc=$?
  check_rc 0 "${rc}" "the full bootstrap exits 0"
  check_contains "${CASE_HOME}/out.log" "[wsl2] WSL2 distro detected" "stage 1 detects the fixture distro"
  check_contains "${CASE_HOME}/out.log" "[prereqs] installing git curl ca-certificates make" "stage 2 installs the prereqs"
  check_contains "${CASE_HOME}/out.log" "[systemd] SKIP systemd is already init" "stage 3 skips on an active systemd"
  check_contains "${CASE_HOME}/out.log" "[opencode] running official V2 install script (pinned ${OPENCODE_PIN})" "stage 4 installs the pinned opencode"
  check_contains "${CASE_HOME}/out.log" "[go] installing pinned toolchain go${GO_PIN}" "stage 5 installs the pinned toolchain"
  check_contains "${CASE_HOME}/out.log" "[factory] make install" "stage 6 installs the factory CLI"
  check_contains "${CASE_HOME}/out.log" "[gh-app] credential helper wired" "stage 7 wires the credential helper"
  check_contains "${CASE_HOME}/out.log" "[queue] QUEUE_REPO=mlhamel/factory-queue" "stage 8 resolves the explicit slug"
  check_contains "${CASE_HOME}/out.log" "QUEUE_REPO_DIR=${CASE_HOME}/repo" "stage 8 echoes the checkout dir"
  check_contains "${CASE_HOME}/out.log" "[sandbox] runsc runtime provisioned" "stage 9 provisions runsc"
  check_contains "${CASE_HOME}/out.log" "runsc proof passed" "stage 9 proves the runsc probe"
  check_contains "${CASE_HOME}/out.log" "[setup] running the final factory setup pass" "stage 10 runs the setup pass"
  check_contains "${CASE_HOME}/out.log" "=== factory WSL2 bootstrap complete" "the pipeline completes"
  check_line_order "${CASE_HOME}/out.log" "[wsl2] WSL2 distro detected" "[opencode] running official V2 install script" "stage order: detection precedes opencode"
  check_line_order "${CASE_HOME}/out.log" "[go] installing pinned toolchain" "[gh-app] credential helper wired" "stage order: go precedes gh-app"
  check_line_order "${CASE_HOME}/out.log" "[gh-app] credential helper wired" "[sandbox] runsc runtime provisioned" "stage order: gh-app precedes sandbox"
  check_line_order "${CASE_HOME}/out.log" "runsc proof passed" "[setup] running the final factory setup pass" "stage order: sandbox precedes the setup pass"
  check_contains "${STUB_LOG}" "marker-opencode-config invoked" "opencode config deploys through DIR"
  check_contains "${STUB_LOG}" "marker-gh-app invoked" "gh-app wires through DIR"
  check_contains "${STUB_LOG}" "marker-go invoked" "go/install.sh runs through DIR"
  check_contains "${STUB_LOG}" "fake-opencode-installer landed" "the installer lands the pinned binary"
  check_contains "${STUB_LOG}" "marker-gvisor invoked" "gvisor.sh runs through DIR"
  check_contains "${STUB_LOG}" "factory setup" "the final pass invokes factory setup"
  finish_case
}

case_setup_wsl2_idempotent_resume() {
  new_case
  wsl2_reset_env
  wsl2_repo
  WSL_META_DIR="$(wsl2_meta)"
  export WSL_META_DIR
  wsl2_stubs_full
  export QUEUE_REPO="mlhamel/factory-queue"
  stub_gh
  # a preinstalled opencode at the pin answers its own --version
  cat > "${CASE_BIN}/opencode" <<OC_VERSION_EOF
#!/bin/sh
echo "opencode ${OPENCODE_PIN}"
OC_VERSION_EOF
  chmod +x "${CASE_BIN}/opencode"
  export SKIP_PREREQ=1 SKIP_GO=1 SKIP_SANDBOX=1
  wsl2_run
  local rc=$?
  check_rc 0 "${rc}" "the resume run completes"
  check_contains "${CASE_HOME}/out.log" "[prereqs] SKIP_PREREQ=1" "stage 2 honors SKIP_PREREQ"
  check_contains "${CASE_HOME}/out.log" "[opencode] SKIP" "stage 4 skips the installed binary"
  check_contains "${CASE_HOME}/out.log" "already at the pin" "the installed binary sits at the pin"
  check_contains "${CASE_HOME}/out.log" "[go] SKIP_GO=1" "stage 5 honors SKIP_GO"
  check_contains "${CASE_HOME}/out.log" "[packages] SKIP gh and docker present" "stage 7 skips when both tools resolve"
  check_contains "${CASE_HOME}/out.log" "[sandbox] SKIP_SANDBOX=1" "stage 9 honors SKIP_SANDBOX"
  check_contains "${STUB_LOG}" "marker-opencode-config invoked" "the config deploy still runs on a resume"
  check_contains "${CASE_HOME}/out.log" "=== factory WSL2 bootstrap complete" "a fully-served run still completes"
  finish_case
}

case_setup_wsl2_native_dies() {
  new_case
  wsl2_reset_env
  wsl2_repo
  WSL_META_DIR="$(wsl2_meta_native)"
  export WSL_META_DIR
  wsl2_run
  local rc=$?
  check_rc 1 "${rc}" "a native boot refuses to run the WSL2 script"
  check_contains "${CASE_HOME}/out.log" "this is not a WSL2 distro" "the verdict names the host kind"
  check_contains "${CASE_HOME}/out.log" "native Linux/macOS machines: ./setup.sh" "the pointer at setup.sh is printed"
  check_not_contains "${CASE_HOME}/out.log" "[prereqs]" "stage 2 never runs on a native host"
  finish_case
}

case_setup_wsl2_conf_write_stops() {
  new_case
  wsl2_reset_env
  wsl2_repo
  WSL_META_DIR="$(wsl2_meta 0)"
  export WSL_META_DIR
  mkdir -p "${CASE_HOME}/etc"
  export WSL_CONF="${CASE_HOME}/etc/wsl.conf"
  wsl2_stubs_full
  wsl2_run
  local rc=$?
  check_rc 2 "${rc}" "the enablement stop exits 2"
  printf '[boot]\nsystemd=true\n' > "${CASE_HOME}/expected-wsl.conf"
  cmp -s "${WSL_CONF}" "${CASE_HOME}/expected-wsl.conf"
  check_rc 0 "$?" "the written conf holds exactly the boot stanza"
  check_contains "${CASE_HOME}/out.log" "[systemd] systemd is not running — /etc/wsl.conf" "stage 3 announces the opt-in"
  check_contains "${CASE_HOME}/out.log" "[systemd] enabled: [boot] systemd=true written to" "the conf write is verbatim"
  check_contains "${CASE_HOME}/out.log" "=== MANUAL ACTION — systemd enablement (Windows side) ===" "the Windows-side step is named"
  check_contains "${CASE_HOME}/out.log" "wsl --shutdown" "the verbatim Windows command is printed"
  check_not_contains "${CASE_HOME}/out.log" "[opencode]" "stage 4 waits behind the restart"
  finish_case
}

case_setup_wsl2_conf_already_set_waits() {
  new_case
  wsl2_reset_env
  wsl2_repo
  WSL_META_DIR="$(wsl2_meta 0)"
  export WSL_META_DIR
  mkdir -p "${CASE_HOME}/etc"
  printf 'PRE-EXISTING\n[boot]\nsystemd=true\n' > "${CASE_HOME}/etc/wsl.conf"
  cp "${CASE_HOME}/etc/wsl.conf" "${CASE_HOME}/wsl.conf.bak"
  export WSL_CONF="${CASE_HOME}/etc/wsl.conf"
  wsl2_stubs_full
  wsl2_run
  local rc=$?
  check_rc 2 "${rc}" "the already-enabled stop exits 2"
  check_contains "${CASE_HOME}/out.log" "[systemd] /etc/wsl.conf already enables systemd — waiting on the restart" "the wait is announced"
  cmp -s "${WSL_CONF}" "${CASE_HOME}/wsl.conf.bak"
  check_rc 0 "$?" "an already-enabled conf is never rewritten"
  check_not_contains "${CASE_HOME}/out.log" "[systemd] enabled: [boot]" "no duplicate enablement line"
  check_contains "${CASE_HOME}/out.log" "=== MANUAL ACTION — systemd enablement (Windows side) ===" "the restart is still the manual action"
  finish_case
}

case_setup_wsl2_gh_app_missing_stops() {
  new_case
  wsl2_reset_env
  wsl2_repo
  WSL_META_DIR="$(wsl2_meta)"
  export WSL_META_DIR
  wsl2_stubs_full
  export STUB_GH_APP_RC=1
  wsl2_run
  local rc=$?
  check_rc 2 "${rc}" "a missing App credential stops the script"
  check_contains "${CASE_HOME}/out.log" "=== MANUAL ACTION — GitHub App auth (once, human step) ===" "the auth manual action is named"
  check_contains "${CASE_HOME}/out.log" "docs/github-app-opencode.md" "the steps doc is pointed at"
  check_contains "${CASE_HOME}/out.log" "github-app.pem" "the key artifact is named"
  check_not_contains "${CASE_HOME}/out.log" "[queue]" "stage 8 waits behind the auth"
  finish_case
}

case_setup_wsl2_queue_slug_from_remote() {
  new_case
  wsl2_reset_env
  wsl2_repo
  WSL_META_DIR="$(wsl2_meta)"
  export WSL_META_DIR
  wsl2_stubs_full
  stub_git
  wsl2_run
  local rc=$?
  check_rc 0 "${rc}" "the origin remote resolves the slug"
  check_contains "${CASE_HOME}/out.log" "[queue] QUEUE_REPO=mlhamel/factory QUEUE_REPO_DIR=${CASE_HOME}/repo" "the ssh url strips to owner/repo"
  check_contains "${STUB_LOG}" "remote get-url origin" "the checkout's origin is consulted"
  check_contains "${CASE_HOME}/out.log" "=== factory WSL2 bootstrap complete" "a resolved slug completes the run"
  finish_case
}

case_setup_wsl2_queue_slug_unresolved() {
  new_case
  wsl2_reset_env
  wsl2_repo
  WSL_META_DIR="$(wsl2_meta)"
  export WSL_META_DIR
  wsl2_stubs_full
  stub_git
  export STUB_GIT_RC=1
  wsl2_run
  local rc=$?
  check_rc 1 "${rc}" "an unresolvable slug stops the run"
  check_contains "${CASE_HOME}/out.log" "[queue] ERROR could not resolve the queue slug" "the error names the resolution failure"
  check_contains "${CASE_HOME}/out.log" "set QUEUE_REPO=owner/repo and re-run" "the recovery knob is named"
  check_not_contains "${CASE_HOME}/out.log" "[sandbox]" "stage 9 waits behind the slug"
  finish_case
}

case_setup_wsl2_daemon_unreachable_stops() {
  new_case
  wsl2_reset_env
  wsl2_repo
  WSL_META_DIR="$(wsl2_meta)"
  export WSL_META_DIR
  wsl2_stubs_full
  export QUEUE_REPO="mlhamel/factory-queue"
  export STUB_DOCKER_INFO_RC=1
  wsl2_run
  local rc=$?
  check_rc 1 "${rc}" "an unverifiable daemon stops the run"
  check_contains "${CASE_HOME}/out.log" "[sandbox] ERROR docker daemon not reachable (docker info failed)" "the daemon is named the blocker"
  check_contains "${CASE_HOME}/out.log" "sudo systemctl start docker" "the daemon recovery is named"
  check_not_contains "${CASE_HOME}/out.log" "[sandbox] provisioning the pinned runsc runtime" "no provisioning on an unverifiable daemon"
  check_not_contains "${CASE_HOME}/out.log" "=== factory WSL2 bootstrap complete" "the run stops before completion"
  finish_case
}

case_setup_wsl2_docker_missing_stops() {
  new_case
  wsl2_reset_env
  wsl2_repo
  WSL_META_DIR="$(wsl2_meta)"
  export WSL_META_DIR
  # docker must be genuinely unresolvable, but path_without docker drops
  # /usr/bin wholesale — mirror /usr/bin minus docker into an overlay kept
  # ahead of the pruned search path (the case_sync_docker_missing pattern).
  local no_docker_bin="${CASE_HOME}/bin-no-docker"
  mkdir -p "${no_docker_bin}"
  for entry in /usr/bin/*; do
    case "${entry##*/}" in docker) continue ;; esac
    ln -s "${entry}" "${no_docker_bin}/"
  done
  # the full set minus stub_docker: nothing on PATH answers `docker`
  stub_sudo_passthrough
  stub_apt_get
  stub_curl
  stub_go
  stub_make
  stub_factory
  export QUEUE_REPO="mlhamel/factory-queue"
  PATH="${CASE_BIN}:${no_docker_bin}:$(path_without docker)" wsl2_run
  local rc=$?
  check_rc 1 "${rc}" "a missing docker stops before the sandbox work"
  check_contains "${STUB_LOG}" "marker-apt-sources invoked" "the Aptfile sources run through DIR"
  check_contains "${STUB_LOG}" "marker-apt-install invoked" "the Aptfile install runs through DIR"
  check_contains "${CASE_HOME}/out.log" "[sandbox] ERROR docker is not installed — the packages stage should have installed docker-ce" "the error names the Aptfile as the source"
  check_not_contains "${CASE_HOME}/out.log" "[sandbox] provisioning the pinned runsc runtime" "no gvisor work without docker"
  check_not_contains "${CASE_HOME}/out.log" "=== factory WSL2 bootstrap complete" "the run stops before completion"
  finish_case
}

case_setup_wsl2_runsc_unproven_declares_docker() {
  new_case
  wsl2_reset_env
  wsl2_repo
  WSL_META_DIR="$(wsl2_meta)"
  export WSL_META_DIR
  wsl2_stubs_full
  export QUEUE_REPO="mlhamel/factory-queue"
  export STUB_RUNSC_PROOF_RC=1
  wsl2_run
  local rc=$?
  check_rc 0 "${rc}" "an unproven probe never fails the run"
  check_contains "${CASE_HOME}/out.log" "[sandbox] runsc runtime provisioned" "the runtime landed before the probe"
  check_contains "${CASE_HOME}/out.log" "WARNING gVisor unproven: the runsc probe failed" "the unproven verdict is loud"
  check_contains "${CASE_HOME}/out.log" "the container posture is docker-sandbox" "the docker-sandbox posture is declared"
  check_contains "${CASE_HOME}/out.log" "docker/gvisor.sh status re-checks" "the #805 recheck path is pointed at"
  check_contains "${CASE_HOME}/out.log" "=== factory WSL2 bootstrap complete" "the declared posture completes the run"
  finish_case
}

case_setup_wsl2_gvisor_provision_fail_nonfatal() {
  new_case
  wsl2_reset_env
  wsl2_repo
  WSL_META_DIR="$(wsl2_meta)"
  export WSL_META_DIR
  wsl2_stubs_full
  export QUEUE_REPO="mlhamel/factory-queue"
  export STUB_GVISOR_RC=1
  wsl2_run
  local rc=$?
  check_rc 0 "${rc}" "a provisioning failure never fails the run"
  check_contains "${CASE_HOME}/out.log" "[sandbox] WARNING gvisor provisioning failed — treating runsc as unproven" "the provisioning failure is a warning"
  check_contains "${CASE_HOME}/out.log" "runsc proof passed" "the probe still decides the posture"
  check_contains "${CASE_HOME}/out.log" "=== factory WSL2 bootstrap complete" "the run completes"
  finish_case
}

case_setup_wsl2_factory_setup_relay_manual() {
  new_case
  wsl2_reset_env
  wsl2_repo
  WSL_META_DIR="$(wsl2_meta)"
  export WSL_META_DIR
  wsl2_stubs_full
  export QUEUE_REPO="mlhamel/factory-queue"
  export STUB_FACTORY_SETUP_RC=2
  wsl2_run
  local rc=$?
  check_rc 2 "${rc}" "setup's manual-action stop is relayed"
  check_contains "${CASE_HOME}/out.log" "[setup] running the final factory setup pass" "stage 10 runs the pass"
  check_contains "${CASE_HOME}/out.log" "=== factory setup named manual actions above (exit 2) — fix them, then re-run setup-wsl2.sh ===" "the manual-action relay is verbatim"
  check_not_contains "${CASE_HOME}/out.log" "drain keepalive" "the keepalive sketch waits behind a successful pass"
  finish_case
}

case_setup_wsl2_factory_setup_fail() {
  new_case
  wsl2_reset_env
  wsl2_repo
  WSL_META_DIR="$(wsl2_meta)"
  export WSL_META_DIR
  wsl2_stubs_full
  export QUEUE_REPO="mlhamel/factory-queue"
  export STUB_FACTORY_SETUP_RC=5
  wsl2_run
  local rc=$?
  check_rc 5 "${rc}" "the setup failure propagates"
  check_contains "${CASE_HOME}/out.log" "=== factory setup failed (exit 5) — see the output above, then re-run setup-wsl2.sh ===" "the non-2 failure relay is verbatim"
  finish_case
}

case_docker_build_make_help_lists() {
  new_case
  ( cd "${ROOT}" && make help ) > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "make help exits 0"
  check_contains "${CASE_HOME}/out.log" "docker-build" \
    "make help lists the docker-build target"
  check_contains "${CASE_HOME}/out.log" \
    "Docker (docker/build.sh" \
    "make help carries the Docker section"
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
run_case "setup-hooks-uv-provisions-and-wires" case_setup_hooks_uv_provisions_and_wires
run_case "setup-hooks-prek-present-skips-uv" case_setup_hooks_prek_present_skips_uv
run_case "setup-hooks-uv-fail-degrades" case_setup_hooks_uv_fail_degrades
run_case "setup-hooks-no-uv-no-prek" case_setup_hooks_no_uv_no_prek
run_case "setup-no-skip-calls-director" case_setup_no_skip_calls_director
run_case "setup-no-skip-calls-go" case_setup_no_skip_calls_go
run_case "setup-skip-director-only" case_setup_skip_director_only
run_case "setup-packages-darwin" case_setup_packages_darwin
run_case "setup-packages-darwin-no-brew" case_setup_packages_darwin_no_brew
run_case "setup-packages-darwin-bundle-fail" case_setup_packages_darwin_bundle_fail
run_case "setup-packages-darwin-skip" case_setup_packages_darwin_skip
run_case "go-install-happy" case_go_install_happy
run_case "go-install-idempotent-force" case_go_install_idempotent_force
run_case "go-install-sha-mismatch" case_go_install_sha_mismatch
run_case "go-install-dry-run" case_go_install_dry_run
run_case "go-install-darwin" case_go_install_darwin
run_case "go-skip-install-symlinks" case_go_skip_install_symlinks
run_case "go-bin-dir-none" case_go_bin_dir_none
run_case "setup-go-toolchain" case_setup_go_toolchain
run_case "setup-wsl2-happy" case_setup_wsl2_happy
run_case "setup-wsl2-idempotent-resume" case_setup_wsl2_idempotent_resume
run_case "setup-wsl2-native-dies" case_setup_wsl2_native_dies
run_case "setup-wsl2-conf-write-stops" case_setup_wsl2_conf_write_stops
run_case "setup-wsl2-conf-already-set-waits" case_setup_wsl2_conf_already_set_waits
run_case "setup-wsl2-gh-app-missing-stops" case_setup_wsl2_gh_app_missing_stops
run_case "setup-wsl2-queue-slug-from-remote" case_setup_wsl2_queue_slug_from_remote
run_case "setup-wsl2-queue-slug-unresolved" case_setup_wsl2_queue_slug_unresolved
run_case "setup-wsl2-daemon-unreachable-stops" case_setup_wsl2_daemon_unreachable_stops
run_case "setup-wsl2-docker-missing-stops" case_setup_wsl2_docker_missing_stops
run_case "setup-wsl2-runsc-unproven-declares-docker" case_setup_wsl2_runsc_unproven_declares_docker
run_case "setup-wsl2-gvisor-provision-fail-nonfatal" case_setup_wsl2_gvisor_provision_fail_nonfatal
run_case "setup-wsl2-factory-setup-relay-manual" case_setup_wsl2_factory_setup_relay_manual
run_case "setup-wsl2-factory-setup-fail" case_setup_wsl2_factory_setup_fail
run_case "director-skip-pinned" case_director_skip_pinned
run_case "director-drift" case_director_drift
run_case "director-force-reinstall" case_director_force_reinstall
run_case "director-fresh" case_director_fresh
run_case "director-skip" case_director_skip
run_case "director-darwin" case_director_darwin
run_case "director-legacy-refuse" case_director_legacy_refuse
run_case "director-legacy-cleanup" case_director_legacy_cleanup
run_case "director-legacy-permissions" case_director_legacy_permissions
run_case "director-legacy-sudo" case_director_legacy_sudo
run_case "director-legacy-install-replacement" case_director_legacy_install_replacement
run_case "director-legacy-preserve" case_director_legacy_preserve
run_case "director-legacy-bad-replacement" case_director_legacy_bad_replacement
run_case "director-shadowing" case_director_shadowing
run_case "director-legacy-same-file" case_director_legacy_same_file
run_case "sync-director-legacy" case_sync_director_legacy

run_case "oc-tokens-happy" case_oc_tokens_happy
run_case "oc-tokens-msg-filter" case_oc_tokens_msg_filter
run_case "oc-tokens-title-filter" case_oc_tokens_title_filter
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
run_case "oc-tokens-env-title-guard" case_oc_tokens_env_title_guard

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

run_case "factory-sign-plain" case_factory_sign_plain
run_case "factory-sign-pty" case_factory_sign_pty

run_case "sync-all-aligned" case_sync_all_aligned
run_case "sync-opencode-drift" case_sync_opencode_drift
run_case "sync-director-drift" case_sync_director_drift
run_case "sync-canvas-up" case_sync_canvas_up
run_case "sync-canvas-restart" case_sync_canvas_restart
run_case "sync-check-aligned" case_sync_check_aligned
run_case "sync-check-drift" case_sync_check_drift
run_case "sync-docker-missing" case_sync_docker_missing
run_case "sync-still-drifting" case_sync_still_drifting
run_case "sync-images-noop-when-pin-unchanged" case_sync_images_noop_when_pin_unchanged
run_case "sync-images-rebuild-when-pin-moves" case_sync_images_rebuild_when_pin_moves
run_case "sync-images-never-built-converges" case_sync_images_never_built_converges
run_case "sync-images-gc-heals" case_sync_images_gc_heals
run_case "sync-images-check-reports-drift" case_sync_images_check_reports_drift
run_case "sync-images-skipped-when-disabled" case_sync_images_skipped_when_disabled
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
run_case "status-wsl2-docker-sandbox" case_status_wsl2_docker_sandbox
run_case "status-wsl2-docker-daemon-down" case_status_wsl2_docker_daemon_down
run_case "status-wsl2-gvisor-unproven" case_status_wsl2_gvisor_unproven
run_case "status-wsl2-host-mode" case_status_wsl2_host_mode
run_case "status-wsl2-envfile-knob-backfills" case_status_wsl2_envfile_knob_backfills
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
run_case "sync-queue-absent" case_sync_queue_absent
run_case "sync-queue-unit-outdated" case_sync_queue_unit_outdated
run_case "sync-queue-down" case_sync_queue_down
run_case "sync-queue-check-drift" case_sync_queue_check_drift
run_case "sync-queue-skips" case_sync_queue_skips
run_case "sync-queue-unit-aligned" case_sync_queue_unit_aligned
run_case "sync-queue-heals-borked" case_sync_queue_heals_borked
run_case "sync-queue-heals-borked-respond" case_sync_queue_heals_borked_respond
run_case "sync-queue-rollup-down" case_sync_queue_rollup_down
run_case "sync-queue-rollup-diverged" case_sync_queue_rollup_diverged
run_case "sync-queue-rollup-absent" case_sync_queue_rollup_absent
run_case "status-queue-active" case_status_queue_active
run_case "status-queue-absent" case_status_queue_absent
run_case "status-queue-skips" case_status_queue_skips
run_case "queue-list-graphql-timelines" case_queue_list_graphql_timelines

# --- opencode/bin/lint-renames: rename-residue lint (issue #178) --------------

# Scratch-repo recipe for the lint-renames cases: script + pattern list
# copied beside a minimal tracked tree so a case can never touch the live
# tree, with optional planted stale invocations of the #135 removed names.
renames_lint_fixture() {
  local root="$1" stale="$2"
  mkdir -p "${root}/src"
  printf 'package main\n' > "${root}/src/main.go"
  printf 'docs for the current factory queue CLI\n' > "${root}/README.md"
  cp "${ROOT}/opencode/bin/lint-renames" "${root}/"
  cp "${ROOT}/opencode/renames.list" "${root}/"
  if [ "${stale}" -eq 1 ]; then
    printf 'run it with make queue-drain-install or plain make queue-drain\n' \
      > "${root}/src/stale.txt"
    printf 'old verb: factory queue-drain clean\n' >> "${root}/src/stale.txt"
    printf 'old pkg path internal/queuedrain is gone\n' >> "${root}/src/stale.txt"
  fi
  git -C "${root}" init -q -b main
  git -C "${root}" add -A
}

case_renames_lint_clean() {
  new_case
  local root="${CASE_HOME}/repo"
  renames_lint_fixture "${root}" 0
  ( cd "${root}" && LINT_RENAMES_LIST="${root}/renames.list" ./lint-renames . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "clean tree exits 0"
  check_empty "${CASE_HOME}/out.log" "clean tree prints no hits"
  check_empty "${CASE_HOME}/err.log" "clean tree prints no summary"
  finish_case
}

case_renames_lint_stale() {
  new_case
  local root="${CASE_HOME}/repo"
  renames_lint_fixture "${root}" 1
  ( cd "${root}" && LINT_RENAMES_LIST="${root}/renames.list" ./lint-renames . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc_nonzero "${rc}" "stale invocations fail the lint"
  check_contains "${CASE_HOME}/out.log" "src/stale.txt:1:" \
    "make queue-drain hit is reported as path:line"
  check_contains "${CASE_HOME}/out.log" "src/stale.txt:2:" \
    "old factory queue-drain verb reported at path:line"
  check_contains "${CASE_HOME}/out.log" "src/stale.txt:3:" \
    "old queuedrain package reported at path:line"
  check_contains "${CASE_HOME}/err.log" "stale invocation(s) found" \
    "summary names the residue"
  finish_case
}

case_renames_lint_allowlist() {
  new_case
  local root="${CASE_HOME}/repo"
  renames_lint_fixture "${root}" 0
  printf 'old make targets make queue-drain-list are history\n' \
    > "${root}/CHANGELOG.md"
  printf 'P2 note: the old make queue-drain-watch-install\n' > "${root}/TODOs.md"
  mkdir -p "${root}/changelog.d"
  printf 'fragment about QUEUE_DRAIN_SIGNALS\n' \
    > "${root}/changelog.d/2026-01-01-abcd123.md"
  git -C "${root}" add -A
  ( cd "${root}" && LINT_RENAMES_LIST="${root}/renames.list" ./lint-renames . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "allowlisted historical files pass"
  check_empty "${CASE_HOME}/out.log" "no hits printed for allowlisted paths"
  finish_case
}

case_renames_lint_missing_list() {
  new_case
  local root="${CASE_HOME}/repo"
  mkdir -p "${root}"
  cp "${ROOT}/opencode/bin/lint-renames" "${root}/"
  printf 'make queue-drain show\n' > "${root}/stale.txt"
  ( cd "${root}" && ./lint-renames . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "missing pattern list is a hard error (exit 2)"
  check_contains "${CASE_HOME}/err.log" "pattern list missing" \
    "missing list is reported loudly"
  check_empty "${CASE_HOME}/out.log" "no hits printed when the list is missing"
  finish_case
}

# --- opencode/bin/lint-dockerfiles: Dockerfile hadolint (issue #594) ---------

# Scratch-repo recipe for the lint-dockerfiles cases: the script copied beside
# a minimal tracked tree of Dockerfiles so a case can never touch the live
# tree. fault=1 plants a DL-FAULT marker comment the fake hadolint reports as
# a finding (the real hadolint is never needed here); a clean exact-name
# Dockerfile (openhands/Dockerfile) sits in each tree too.
dockerfile_lint_fixture() {
  local root="$1" fault="$2"
  mkdir -p "${root}/docker/projects" "${root}/openhands"
  cp "${ROOT}/opencode/bin/lint-dockerfiles" "${root}/"
  if [ "${fault}" -eq 1 ]; then
    printf 'FROM scratch\n# DL-FAULT trigger line\nRUN echo hi\n' \
      > "${root}/docker/base.Dockerfile"
    printf 'FROM factory-queue-base\n# DL-FAULT trigger line\nRUN echo hi\n' \
      > "${root}/docker/projects/factory.Dockerfile"
  else
    printf 'FROM scratch\nRUN echo hi\n' > "${root}/docker/base.Dockerfile"
    printf 'FROM factory-queue-base\nRUN echo hi\n' \
      > "${root}/docker/projects/factory.Dockerfile"
  fi
  printf 'FROM debian:13-slim\nRUN echo hi\n' > "${root}/openhands/Dockerfile"
  git -C "${root}" init -q -b main
  git -C "${root}" add -A
}

# fake_hadolint DIR — hadolint stand-in on the case PATH: one
# `path:2 DL3070 warning` finding per file argument carrying the DL-FAULT
# marker, clean otherwise; findings exit 1, like the real binary.
fake_hadolint_bin() {
  local bin="$1"
  cat > "${bin}/hadolint" <<'FAKE'
#!/usr/bin/env bash
rc=0
for f in "$@"; do
  if grep -q 'DL-FAULT' "${f}" 2>/dev/null; then
    printf '%s:2 DL3070 warning: fake finding\n' "${f}"
    rc=1
  fi
done
exit "${rc}"
FAKE
  chmod 0755 "${bin}/hadolint"
}

# hadolint_release_pin ASSET — the sha256 pin the live script embeds for the
# release asset, so download cases stay robust to a pin/asset bump.
hadolint_release_pin() {
  local asset="$1"
  grep -F "${asset}) echo" "${ROOT}/opencode/bin/lint-dockerfiles" |
    sed 's/.*echo "\([0-9a-f]\{64\}\)".*/\1/'
}

case_dockerfile_lint_clean() {
  new_case
  local root="${CASE_HOME}/repo"
  dockerfile_lint_fixture "${root}" 0
  fake_hadolint_bin "${CASE_BIN}"
  unset HADOLINT_BIN
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "clean Dockerfiles exit 0"
  check_empty "${CASE_HOME}/out.log" "clean tree prints no findings"
  check_empty "${CASE_HOME}/err.log" "clean tree prints no summary"
  finish_case
}

case_dockerfile_lint_findings() {
  new_case
  local root="${CASE_HOME}/repo"
  dockerfile_lint_fixture "${root}" 1
  fake_hadolint_bin "${CASE_BIN}"
  unset HADOLINT_BIN
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 1 "${rc}" "findings fail the lint (exit 1)"
  check_contains "${CASE_HOME}/out.log" "docker/base.Dockerfile:2 DL3070" \
    "base.Dockerfile finding reported as path:line"
  check_contains "${CASE_HOME}/out.log" \
    "docker/projects/factory.Dockerfile:2 DL3070" \
    "nested Dockerfile finding reported as path:line"
  check_not_contains "${CASE_HOME}/out.log" "openhands/Dockerfile" \
    "clean Dockerfile is not reported"
  check_contains "${CASE_HOME}/err.log" "2 finding(s) across 3 Dockerfile(s)" \
    "summary counts findings and scanned files"
  finish_case
}

case_dockerfile_lint_bin_not_executable() {
  new_case
  local root="${CASE_HOME}/repo"
  dockerfile_lint_fixture "${root}" 0
  fake_hadolint_bin "${CASE_BIN}"
  : > "${CASE_BIN}/not-executable"
  export HADOLINT_BIN="${CASE_BIN}/not-executable"
  export HADOLINT_CACHE_DIR="${CASE_HOME}/cache"
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "non-executable HADOLINT_BIN is a hard error"
  check_contains "${CASE_HOME}/err.log" "HADOLINT_BIN is not executable" \
    "failure names the unusable HADOLINT_BIN"
  check_empty "${CASE_HOME}/out.log" "hard error prints no findings"
  if [ -e "${CASE_HOME}/cache" ]; then
    echo "  FAIL: unusable HADOLINT_BIN must not reach the download path" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_dockerfile_lint_hadolint_error() {
  new_case
  local root="${CASE_HOME}/repo"
  dockerfile_lint_fixture "${root}" 0
  cat > "${CASE_BIN}/hadolint-boom" <<'FAKE'
#!/usr/bin/env bash
echo "hadolint: boom" >&2
exit 2
FAKE
  chmod 0755 "${CASE_BIN}/hadolint-boom"
  export HADOLINT_BIN="${CASE_BIN}/hadolint-boom"
  export HADOLINT_CACHE_DIR="${CASE_HOME}/cache"
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "hadolint exiting 2 aborts the lint"
  check_contains "${CASE_HOME}/err.log" "hadolint error on" \
    "hadolint failure is reported with the file"
  check_contains "${CASE_HOME}/err.log" "hadolint: boom" \
    "hadolint's own stderr is relayed"
  check_empty "${CASE_HOME}/out.log" "hard error prints no findings"
  finish_case
}

case_dockerfile_lint_download_cache() {
  new_case
  local root="${CASE_HOME}/repo"
  dockerfile_lint_fixture "${root}" 1
  local os arch asset pin cache_file
  case "$(uname -s)" in
    Darwin) os=macos ;;
    *) os=linux ;;
  esac
  case "$(uname -m)" in
    x86_64) arch=x86_64 ;;
    *) arch=arm64 ;;
  esac
  asset="hadolint-${os}-${arch}"
  pin="$(hadolint_release_pin "${asset}")"
  if [ -z "${pin}" ]; then
    echo "  FAIL: no embedded sha256 pin found for ${asset}" >&2
    CASE_FAILED=1
    finish_case
  fi
  # The fake download payload IS a hadolint stand-in: run 1 verifies its
  # checksum, caches and execs it (and reports the planted finding); run 2
  # must reuse the cached binary without curling again.
  cat > "${CASE_HOME}/hadolint.payload" <<'FAKE'
#!/usr/bin/env bash
rc=0
for f in "$@"; do
  if grep -q 'DL-FAULT' "${f}" 2>/dev/null; then
    printf '%s:2 DL3070 warning: fake download finding\n' "${f}"
    rc=1
  fi
done
exit "${rc}"
FAKE
  cat > "${CASE_BIN}/curl" <<FAKE
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "${CASE_HOME}/curl.log"
cat "${CASE_HOME}/hadolint.payload"
FAKE
  chmod 0755 "${CASE_BIN}/curl"
  cat > "${CASE_BIN}/sha256sum" <<FAKE
#!/usr/bin/env bash
echo "${pin}"
FAKE
  chmod 0755 "${CASE_BIN}/sha256sum"
  export HADOLINT_CACHE_DIR="${CASE_HOME}/cache"
  unset HADOLINT_BIN XDG_CACHE_HOME
  . "${ROOT}/versions.env"
  # The script scopes the cache under factory/hadolint inside the cache dir.
  cache_file="${HADOLINT_CACHE_DIR}/factory/hadolint/${HADOLINT_VERSION}-${asset}"
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out1.log" 2> "${CASE_HOME}/err1.log"
  local rc1=$?
  check_rc 1 "${rc1}" "downloaded hadolint runs and reports findings"
  check_contains "${CASE_HOME}/out1.log" \
    "docker/base.Dockerfile:2 DL3070 warning: fake download finding" \
    "downloaded binary scanned the tree"
  check_contains "${CASE_HOME}/curl.log" \
    "releases/download/v${HADOLINT_VERSION}/${asset}" \
    "curl fetched the pinned release asset"
  check_mode 755 "${cache_file}" "cached binary is executable"
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  local rc2=$?
  check_rc 1 "${rc2}" "second run reuses the cache"
  check_contains "${CASE_HOME}/out2.log" "DL3070" "cache-hit run still lints"
  if [ "$(wc -l < "${CASE_HOME}/curl.log")" -eq 1 ]; then
    :;
  else
    echo "  FAIL: second run must hit the cache, not re-download" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_dockerfile_lint_checksum_mismatch() {
  new_case
  local root="${CASE_HOME}/repo"
  dockerfile_lint_fixture "${root}" 0
  local os arch asset cache_file
  case "$(uname -s)" in
    Darwin) os=macos ;;
    *) os=linux ;;
  esac
  case "$(uname -m)" in
    x86_64) arch=x86_64 ;;
    *) arch=arm64 ;;
  esac
  asset="hadolint-${os}-${arch}"
  cat > "${CASE_BIN}/curl" <<FAKE
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "${CASE_HOME}/curl.log"
printf 'downloaded-bytes\n'
FAKE
  chmod 0755 "${CASE_BIN}/curl"
  cat > "${CASE_BIN}/sha256sum" <<'FAKE'
#!/usr/bin/env bash
echo "0000000000000000000000000000000000000000000000000000000000000000"
FAKE
  chmod 0755 "${CASE_BIN}/sha256sum"
  export HADOLINT_CACHE_DIR="${CASE_HOME}/cache"
  unset HADOLINT_BIN XDG_CACHE_HOME
  . "${ROOT}/versions.env"
  # The script scopes the cache under factory/hadolint inside the cache dir.
  cache_file="${HADOLINT_CACHE_DIR}/factory/hadolint/${HADOLINT_VERSION}-${asset}"
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "checksum mismatch is a hard error"
  check_contains "${CASE_HOME}/err.log" "checksum mismatch for ${asset}" \
    "mismatch names the asset"
  check_empty "${CASE_HOME}/out.log" "no findings before the binary is trusted"
  if [ -e "${cache_file}" ]; then
    echo "  FAIL: unverified download must not be cached" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_dockerfile_lint_git_discovery() {
  new_case
  local root="${CASE_HOME}/repo"
  dockerfile_lint_fixture "${root}" 1
  fake_hadolint_bin "${CASE_BIN}"
  unset HADOLINT_BIN
  printf 'FROM scratch\n# DL-FAULT trigger line\nRUN echo hi\n' \
    > "${root}/docker/untracked.Dockerfile"
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 1 "${rc}" "tracked findings fail the lint"
  check_contains "${CASE_HOME}/out.log" "docker/base.Dockerfile:2 DL3070" \
    "tracked Dockerfile is scanned"
  check_contains "${CASE_HOME}/out.log" \
    "docker/projects/factory.Dockerfile:2 DL3070" \
    "nested tracked Dockerfile is matched by basename"
  check_not_contains "${CASE_HOME}/out.log" "untracked.Dockerfile" \
    "untracked file is skipped inside a git repo"
  check_contains "${CASE_HOME}/err.log" "2 finding(s) across 3 Dockerfile(s)" \
    "summary counts only tracked candidates"
  git -C "${root}" add -A
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  local rc2=$?
  check_rc 1 "${rc2}" "newly tracked file is picked up"
  check_contains "${CASE_HOME}/out2.log" "untracked.Dockerfile:2 DL3070" \
    "newly tracked Dockerfile is scanned"
  check_contains "${CASE_HOME}/err2.log" \
    "3 finding(s) across 4 Dockerfile(s)" \
    "summary follows the discovered set"
  # Outside a git repo every *Dockerfile* file is scanned instead.
  mkdir -p "${CASE_HOME}/nogit"
  printf 'FROM scratch\n# DL-FAULT trigger line\nRUN echo hi\n' \
    > "${CASE_HOME}/nogit/lone.Dockerfile"
  printf 'notes\n' > "${CASE_HOME}/nogit/notes.md"
  ( cd "${CASE_HOME}/nogit" && "${root}/lint-dockerfiles" . ) \
    > "${CASE_HOME}/out3.log" 2> "${CASE_HOME}/err3.log"
  local rc3=$?
  check_rc 1 "${rc3}" "non-git directory lints its Dockerfiles"
  check_contains "${CASE_HOME}/out3.log" "lone.Dockerfile:2 DL3070" \
    "non-git discovery finds lone.Dockerfile"
  check_not_contains "${CASE_HOME}/out3.log" "notes.md" \
    "non-Dockerfile files are never scanned"
  finish_case
}

# The download leg's egress failure (issue #689): the pinned release fetch
# fails, so the stage warns on stderr and exits 0 — no scan ran, so this is
# a skip, not a pass; CI's dockerfiles job gates the lint. Also pins that
# no verified binary ever reaches the cache and sha256sum is never reached.
case_dockerfile_lint_download_unavailable() {
  new_case
  local root="${CASE_HOME}/repo"
  dockerfile_lint_fixture "${root}" 0
  local os arch asset cache_file
  case "$(uname -s)" in
    Darwin) os=macos ;;
    *) os=linux ;;
  esac
  case "$(uname -m)" in
    x86_64) arch=x86_64 ;;
    *) arch=arm64 ;;
  esac
  asset="hadolint-${os}-${arch}"
  cat > "${CASE_BIN}/curl" <<'FAKE'
#!/usr/bin/env bash
echo "curl: (56) CONNECT tunnel failed, response 403" >&2
exit 56
FAKE
  chmod 0755 "${CASE_BIN}/curl"
  cat > "${CASE_BIN}/sha256sum" <<FAKE
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "${CASE_HOME}/sha.log"
echo "0000000000000000000000000000000000000000000000000000000000000000"
FAKE
  chmod 0755 "${CASE_BIN}/sha256sum"
  export HADOLINT_CACHE_DIR="${CASE_HOME}/cache"
  unset HADOLINT_BIN XDG_CACHE_HOME
  . "${ROOT}/versions.env"
  cache_file="${HADOLINT_CACHE_DIR}/factory/hadolint/${HADOLINT_VERSION}-${asset}"
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "failed download degrades to a skip with exit 0"
  check_contains "${CASE_HOME}/err.log" "download failed:" \
    "the failure names the release URL"
  check_contains "${CASE_HOME}/err.log" "releases/download" \
    "the warning carries the pinned URL"
  check_contains "${CASE_HOME}/err.log" "skipping the Dockerfile lint" \
    "the skip warning names CI's gate"
  check_empty "${CASE_HOME}/out.log" "no findings output on the skip path"
  [ ! -e "${cache_file}" ] || {
    echo "  FAIL: failed download must not be cached: ${cache_file}" >&2
    CASE_FAILED=1
  }
  if [ -e "${CASE_HOME}/sha.log" ]; then
    echo "  FAIL: checksum verification must not run on a failed fetch" >&2
    CASE_FAILED=1
  fi
  finish_case
}

run_case "renames-lint-clean" case_renames_lint_clean
run_case "renames-lint-stale" case_renames_lint_stale
run_case "renames-lint-allowlist" case_renames_lint_allowlist
run_case "renames-lint-missing-list" case_renames_lint_missing_list
run_case "dockerfile-lint-clean" case_dockerfile_lint_clean
run_case "dockerfile-lint-findings" case_dockerfile_lint_findings
run_case "dockerfile-lint-bin-not-executable" \
  case_dockerfile_lint_bin_not_executable
run_case "dockerfile-lint-hadolint-error" case_dockerfile_lint_hadolint_error
run_case "dockerfile-lint-download-cache" case_dockerfile_lint_download_cache
run_case "dockerfile-lint-checksum-mismatch" \
  case_dockerfile_lint_checksum_mismatch
run_case "dockerfile-lint-download-unavailable" \
  case_dockerfile_lint_download_unavailable
run_case "dockerfile-lint-git-discovery" case_dockerfile_lint_git_discovery
run_case "exec-bits" case_exec_bits
run_case "suite-self-snapshot" case_suite_self_snapshot
run_case "suite-self-snapshot-guard" case_self_snapshot_guard_asserts
run_case "docker-session-run-dryrun-no-token" case_docker_session_run_dryrun_no_token
run_case "docker-session-run-real-mints-token" case_docker_session_run_real_mints_token
run_case "docker-session-run-drainer-knobs-dryrun" case_docker_session_run_drainer_knobs_dryrun
run_case "docker-session-run-prompt-file-real" case_docker_session_run_prompt_file_real
run_case "docker-session-run-fence-dryrun-args" case_docker_session_run_fence_dryrun_args
run_case "docker-session-run-egress-extras-dryrun" case_docker_session_run_egress_extras_dryrun
run_case "docker-session-run-egress-list-missing" case_docker_session_run_egress_list_missing
run_case "docker-session-run-egress-list-hostless" case_docker_session_run_egress_list_hostless
run_case "docker-session-run-fence-create-fails" case_docker_session_run_fence_create_fails
run_case "docker-session-run-fence-proxy-dead" case_docker_session_run_fence_proxy_dead
run_case "docker-session-run-fence-pidfile" case_docker_session_run_fence_pidfile
run_case "docker-session-run-bridge-override-unfenced" case_docker_session_run_bridge_override_unfenced
run_case "docker-session-run-runtime-passthrough" case_docker_session_run_runtime_passthrough
run_case "egress-proxy-deny-default" case_docker_egress_proxy_deny_default
run_case "egress-proxy-allow-tunnel" case_docker_egress_proxy_allow_tunnel
run_case "docker-build-defaults" case_docker_build_defaults
run_case "docker-build-repo-layer-select" case_docker_build_repo_layer_select
run_case "docker-build-unknown-repo-fails" case_docker_build_unknown_repo_fails
run_case "docker-build-env-override-wins" case_docker_build_env_override_wins
run_case "docker-build-make-help-lists" case_docker_build_make_help_lists

# --- opencode/bin/lint-workflows: Actions-config zizmor (issue #595) ---------

# Scratch-repo recipe for the lint-workflows cases: the script copied beside
# a minimal tracked tree of Actions configs so a case can never touch the
# live tree. fault=1 plants a WF-FAULT marker comment the fake zizmor
# reports as a finding (the real zizmor is never needed here); a clean
# workflow (main.yml) sits in every tree too.
workflows_lint_fixture() {
  local root="$1" fault="$2"
  mkdir -p "${root}/.github/workflows"
  cp "${ROOT}/opencode/bin/lint-workflows" "${root}/"
  if [ "${fault}" -eq 1 ]; then
    printf 'name: ci\non: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo "WF-FAULT"\n' \
      > "${root}/.github/workflows/ci.yml"
  else
    printf 'name: ci\non: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo hi\n' \
      > "${root}/.github/workflows/ci.yml"
  fi
  printf 'name: main\non: pull_request\njobs:\n  b:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo ok\n' \
    > "${root}/.github/workflows/main.yml"
  git -C "${root}" init -q -b main
  git -C "${root}" add -A
}

# make_fake_zizmor DEST — a zizmor stand-in whose behavior the cases steer
# through two knobs: FAKE_ZIZMOR_LOG collects the argv (one `$*` line per
# run) so the --config auto-pass can be asserted, and FAKE_ZIZMOR_RC forces
# an exit code with a printed diagnostic. Left unset, it scans
# .github/workflows/ci.yml relative to the cwd (the wrapper never cd's, so
# the cwd is the scanned dir): a WF-FAULT hit prints an error finding and
# exits 14, the highest-severity zizmor code.
make_fake_zizmor() {
  mkdir -p -- "$(dirname -- "$1")"
  cat > "$1" <<'FAKE'
#!/usr/bin/env bash
if [ -n "${FAKE_ZIZMOR_LOG:-}" ]; then
  printf '%s\n' "$*" >> "${FAKE_ZIZMOR_LOG}"
fi
rc="${FAKE_ZIZMOR_RC:-}"
if [ -n "${rc}" ]; then
  printf 'fake zizmor diagnostic (rc=%s)\n' "${rc}"
else
  rc=0
  if grep -q 'WF-FAULT' .github/workflows/ci.yml 2>/dev/null; then
    printf '%s\n' \
      '.github/workflows/ci.yml:7:25 error[template-injection]: fake workflow finding (WF-FAULT)'
    rc=14
  fi
fi
exit "${rc}"
FAKE
  chmod 0755 "$1"
}

fake_zizmor_bin() {
  make_fake_zizmor "${1}/zizmor"
}

# zizmor_release_pin ASSET — the embedded sha256 pin for a release asset,
# extracted from the live script the way hadolint_release_pin does.
zizmor_release_pin() {
  local asset="$1"
  grep -F "${asset}) echo" "${ROOT}/opencode/bin/lint-workflows" |
    sed 's/.*echo "\([0-9a-f]\{64\}\)".*/\1/'
}

case_workflows_lint_clean() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 0
  fake_zizmor_bin "${CASE_BIN}"
  unset ZIZMOR_BIN ZIZMOR_VERSION XDG_CACHE_HOME
  ( cd "${root}" && ./lint-workflows . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "clean Actions tree exits 0"
  check_empty "${CASE_HOME}/out.log" "clean tree prints no findings"
  check_empty "${CASE_HOME}/err.log" "clean tree prints no summary"
  finish_case
}

case_workflows_lint_findings() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 1
  fake_zizmor_bin "${CASE_BIN}"
  unset ZIZMOR_BIN FAKE_ZIZMOR_RC FAKE_ZIZMOR_LOG
  ( cd "${root}" && ./lint-workflows . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 1 "${rc}" "findings fail the lint (exit 1)"
  check_contains "${CASE_HOME}/out.log" \
    "ci.yml:7:25 error[template-injection]: fake workflow finding" \
    "finding relayed to stdout as zizmor prints it"
  check_not_contains "${CASE_HOME}/out.log" "main.yml" \
    "clean workflow is not reported"
  check_contains "${CASE_HOME}/err.log" \
    "zizmor reported findings under ." \
    "summary names the scanned dir"
  check_contains "${CASE_HOME}/err.log" "zizmor.yml" \
    "summary points at the scoped-suppression config"
  finish_case
}

case_workflows_lint_vacuous() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 0
  fake_zizmor_bin "${CASE_BIN}"
  unset ZIZMOR_BIN
  ( cd "${root}" && FAKE_ZIZMOR_RC=3 ./lint-workflows . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "zizmor exit 3 (no inputs) passes vacuously"
  check_empty "${CASE_HOME}/out.log" "vacuous pass prints nothing"
  check_empty "${CASE_HOME}/err.log" "vacuous pass prints nothing"
  finish_case
}

case_workflows_lint_zizmor_error() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 0
  fake_zizmor_bin "${CASE_BIN}"
  unset ZIZMOR_BIN
  ( cd "${root}" && FAKE_ZIZMOR_RC=1 ./lint-workflows . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "unmapped zizmor exit code is a hard error"
  check_contains "${CASE_HOME}/err.log" "fake zizmor diagnostic (rc=1)" \
    "zizmor output relayed to stderr"
  check_contains "${CASE_HOME}/err.log" "zizmor error under ." \
    "summary names the scanned dir"
  check_empty "${CASE_HOME}/out.log" "hard error prints nothing on stdout"
  finish_case
}

case_workflows_lint_bin_not_executable() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 0
  fake_zizmor_bin "${CASE_BIN}"
  chmod 0644 "${CASE_BIN}/zizmor"
  export ZIZMOR_BIN="${CASE_BIN}/zizmor"
  ( cd "${root}" && ./lint-workflows . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "non-executable ZIZMOR_BIN is a hard error"
  check_contains "${CASE_HOME}/err.log" "ZIZMOR_BIN is not executable" \
    "error names the override bin"
  check_empty "${CASE_HOME}/out.log" "no findings before the binary runs"
  finish_case
}

case_workflows_lint_usage_and_flag() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 0
  fake_zizmor_bin "${CASE_BIN}"
  unset ZIZMOR_BIN FAKE_ZIZMOR_RC FAKE_ZIZMOR_LOG
  ( cd "${root}" && ./lint-workflows -h ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "-h prints usage and exits 0"
  check_contains "${CASE_HOME}/err.log" "usage: lint-workflows [dir]" \
    "usage text on stderr"
  ( cd "${root}" && ./lint-workflows --bogus ) \
    > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  check_rc 2 "$?" "unknown flag exits 2"
  ( cd "${root}" && ./lint-workflows "${root}/does-not-exist" ) \
    > "${CASE_HOME}/out3.log" 2> "${CASE_HOME}/err3.log"
  check_rc 2 "$?" "missing directory exits 2"
  check_contains "${CASE_HOME}/err3.log" "not a directory" \
    "missing directory is named"
  finish_case
}

case_workflows_lint_auto_config() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 0
  fake_zizmor_bin "${CASE_BIN}"
  unset ZIZMOR_BIN ZIZMOR_VERSION XDG_CACHE_HOME
  printf '# fixture config\nrules:\n  artipacked:\n    ignore:\n      - ci.yml:7\n' \
    > "${root}/zizmor.yml"
  export FAKE_ZIZMOR_LOG="${CASE_HOME}/argv.log"
  ( cd "${root}" && ./lint-workflows . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  check_rc 0 "$?" "fixture config keeps the scan clean"
  check_contains "${CASE_HOME}/argv.log" \
    "--config ./zizmor.yml ." \
    "--config auto-passed with the scanned dir last"
  mv "${root}/zizmor.yml" "${CASE_HOME}/zizmor.yml.bak"
  : > "${CASE_HOME}/argv.log"
  ( cd "${root}" && ./lint-workflows . ) \
    > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  check_rc 0 "$?" "run without the config file keeps passing"
  check_not_contains "${CASE_HOME}/argv.log" "--config" \
    "no --config when zizmor.yml is absent"
  finish_case
}

case_workflows_lint_download_cache() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 1
  local os arch asset pin cache_file
  case "$(uname -s)" in
    Darwin) os=apple-darwin ;;
    *) os=unknown-linux-gnu ;;
  esac
  case "$(uname -m)" in
    x86_64) arch=x86_64 ;;
    *) arch=aarch64 ;;
  esac
  asset="zizmor-${arch}-${os}"
  pin="$(zizmor_release_pin "${asset}")"
  if [ -z "${pin}" ]; then
    echo "  FAIL: no embedded sha256 pin found for ${asset}" >&2
    CASE_FAILED=1
    finish_case
  fi
  # The fake download payload IS a zizmor stand-in: run 1 verifies the
  # checksum, caches the tarball and execs the unpacked binary (which
  # reports the planted finding); run 2 must reuse the cached tarball
  # without curling again.
  make_fake_zizmor "${CASE_HOME}/staging/zizmor"
  tar -czf "${CASE_HOME}/zizmor.payload" -C "${CASE_HOME}/staging" zizmor
  chmod 0644 "${CASE_HOME}/zizmor.payload"
  cat > "${CASE_BIN}/curl" <<FAKE
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "${CASE_HOME}/curl.log"
cat "${CASE_HOME}/zizmor.payload"
FAKE
  chmod 0755 "${CASE_BIN}/curl"
  cat > "${CASE_BIN}/sha256sum" <<FAKE
#!/usr/bin/env bash
echo "${pin}"
FAKE
  chmod 0755 "${CASE_BIN}/sha256sum"
  export ZIZMOR_CACHE_DIR="${CASE_HOME}/cache"
  unset ZIZMOR_BIN ZIZMOR_VERSION XDG_CACHE_HOME FAKE_ZIZMOR_RC FAKE_ZIZMOR_LOG
  . "${ROOT}/versions.env"
  cache_file="${ZIZMOR_CACHE_DIR}/factory/zizmor/${ZIZMOR_VERSION}-${asset}.tar.gz"
  ( cd "${root}" && ./lint-workflows . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 1 "${rc}" "downloaded binary reports the planted finding"
  check_contains "${CASE_HOME}/out.log" \
    "ci.yml:7:25 error[template-injection]: fake workflow finding" \
    "downloaded zizmor stand-in relays the finding"
  check_contains "${CASE_HOME}/curl.log" "${asset}.tar.gz" \
    "curl fetched the pinned release asset"
  [ -f "${cache_file}" ] || {
    echo "  FAIL: verified tarball not cached: ${cache_file}" >&2
    CASE_FAILED=1
  }
  ( cd "${root}" && ./lint-workflows . ) \
    > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  check_rc 1 "$?" "run 2 reuses the cache and still reports findings"
  [ "$(wc -l < "${CASE_HOME}/curl.log")" -eq 1 ] || {
    echo "  FAIL: run 2 downloaded again: $(wc -l < "${CASE_HOME}/curl.log") curl lines" >&2
    CASE_FAILED=1
  }
  finish_case
}

case_workflows_lint_checksum_mismatch() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 1
  local os arch asset cache_file
  case "$(uname -s)" in
    Darwin) os=apple-darwin ;;
    *) os=unknown-linux-gnu ;;
  esac
  case "$(uname -m)" in
    x86_64) arch=x86_64 ;;
    *) arch=aarch64 ;;
  esac
  asset="zizmor-${arch}-${os}"
  cat > "${CASE_BIN}/curl" <<FAKE
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "${CASE_HOME}/curl.log"
printf 'downloaded-bytes\n'
FAKE
  chmod 0755 "${CASE_BIN}/curl"
  cat > "${CASE_BIN}/sha256sum" <<'FAKE'
#!/usr/bin/env bash
echo "0000000000000000000000000000000000000000000000000000000000000000"
FAKE
  chmod 0755 "${CASE_BIN}/sha256sum"
  export ZIZMOR_CACHE_DIR="${CASE_HOME}/cache"
  unset ZIZMOR_BIN ZIZMOR_VERSION XDG_CACHE_HOME
  . "${ROOT}/versions.env"
  cache_file="${ZIZMOR_CACHE_DIR}/factory/zizmor/${ZIZMOR_VERSION}-${asset}.tar.gz"
  ( cd "${root}" && ./lint-workflows . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "checksum mismatch is a hard error"
  check_contains "${CASE_HOME}/err.log" "checksum mismatch for ${asset}" \
    "mismatch names the asset"
  check_empty "${CASE_HOME}/out.log" "no findings before the binary is trusted"
  [ ! -e "${cache_file}" ] || {
    echo "  FAIL: unverified download must not be cached: ${cache_file}" >&2
    CASE_FAILED=1
  }
  finish_case
}

# The download leg's egress failure (issue #689): the pinned release fetch
# fails, so the stage warns on stderr and exits 0 — no scan ran, so this is
# a skip, not a pass; CI's workflows job gates the lint. Also pins that
# no verified tarball ever reaches the cache and sha256sum is never reached.
case_workflows_lint_download_unavailable() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 0
  local os arch asset
  case "$(uname -s)" in
    Darwin) os=apple-darwin ;;
    *) os=unknown-linux-gnu ;;
  esac
  case "$(uname -m)" in
    x86_64) arch=x86_64 ;;
    *) arch=aarch64 ;;
  esac
  asset="zizmor-${arch}-${os}"
  cat > "${CASE_BIN}/curl" <<'FAKE'
#!/usr/bin/env bash
echo "curl: (56) CONNECT tunnel failed, response 403" >&2
exit 56
FAKE
  chmod 0755 "${CASE_BIN}/curl"
  cat > "${CASE_BIN}/sha256sum" <<FAKE
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "${CASE_HOME}/sha.log"
echo "0000000000000000000000000000000000000000000000000000000000000000"
FAKE
  chmod 0755 "${CASE_BIN}/sha256sum"
  export ZIZMOR_CACHE_DIR="${CASE_HOME}/cache"
  unset ZIZMOR_BIN ZIZMOR_VERSION XDG_CACHE_HOME FAKE_ZIZMOR_RC FAKE_ZIZMOR_LOG
  . "${ROOT}/versions.env"
  local cache_file="${ZIZMOR_CACHE_DIR}/factory/zizmor/${ZIZMOR_VERSION}-${asset}.tar.gz"
  ( cd "${root}" && ./lint-workflows . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "failed download degrades to a skip with exit 0"
  check_contains "${CASE_HOME}/err.log" "download failed:" \
    "the failure names the release URL"
  check_contains "${CASE_HOME}/err.log" "releases/download" \
    "the warning carries the pinned URL"
  check_contains "${CASE_HOME}/err.log" "skipping the workflows lint" \
    "the skip warning names CI's gate"
  check_empty "${CASE_HOME}/out.log" "no findings output on the skip path"
  [ ! -e "${cache_file}" ] || {
    echo "  FAIL: failed download must not be cached: ${cache_file}" >&2
    CASE_FAILED=1
  }
  if [ -e "${CASE_HOME}/sha.log" ]; then
    echo "  FAIL: checksum verification must not run on a failed fetch" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_workflows_lint_versions_env() {
  new_case
  unset ZIZMOR_VERSION
  export ZIZMOR_VERSION=9.9.9
  ( . "${ROOT}/versions.env" && printf '%s\n' "${ZIZMOR_VERSION}" ) \
    > "${CASE_HOME}/out.log"
  check_contains "${CASE_HOME}/out.log" "9.9.9" \
    "environment override wins over the file"
  unset ZIZMOR_VERSION
  ( . "${ROOT}/versions.env" && printf '%s\n' "${ZIZMOR_VERSION}" ) \
    > "${CASE_HOME}/out2.log"
  check_contains "${CASE_HOME}/out2.log" "1.33.1" \
    "versions.env carries the zizmor pin"
  finish_case
}

# --- docker/gvisor.sh --------------------------------------------------------

# require_jq — guard for the gvisor daemon.json merge cases, which exercise
# the script's jq-based conservative merge. Hosts without jq bail out as
# skipped (rc 125) instead of failing spuriously; the create-from-scratch
# branch deliberately avoids jq and stays runnable without it.
require_jq() {
  if command -v jq >/dev/null 2>&1; then
    return 0
  fi
  echo "SKIP: jq not installed; the gvisor daemon.json merge cases require it"
  return 125
}

# gvisor_fixture VER — build the fake gVisor release tarball the curl stub
# "downloads", and surface the pins as GV_TEST_VER / GV_TEST_SHA for the
# case to pass inline to the script (`RUNSC_VERSION=… RUNSC_SHA512=…`);
# versions.env keeps any pre-set assignment, so the inline env wins there.
# The payload runsc answers like the real binary (`runsc version
# release-<ver>`); the shim is a token file. Bail out as skipped when the
# host tar cannot emit bzip2.
gvisor_fixture() {
  local ver="${1:-20261207.3}"
  local payload="${CASE_HOME}/fixture/payload"
  GVISOR_TEST_TARBALL="${CASE_HOME}/fixture/gvisor.tar.bz2"
  mkdir -p "${payload}"
  cat > "${payload}/runsc" <<GVRUNSC
#!/bin/sh
echo "runsc version release-${ver}"
GVRUNSC
  chmod 0755 "${payload}/runsc"
  printf 'runsc-shim-token\n' > "${payload}/containerd-shim-runsc-v1"
  # The pinned release also ships a gvisor-bin/ directory of companion
  # binaries next to runsc; runsc cannot start containers without it
  # (the 2026-12-10 incident: an installer that dropped the dir left
  # `runsc version` healthy while every sandboxed container 127'd). The
  # fixture mirrors the tarball layout.
  mkdir -p "${payload}/gvisor-bin"
  cat > "${payload}/gvisor-bin/gvisor_sentry" <<GVSENTRY
#!/bin/sh
echo "gvisor_sentry release-${ver}"
GVSENTRY
  chmod 0755 "${payload}/gvisor-bin/gvisor_sentry"
  printf 'gofer-token\n' > "${payload}/gvisor-bin/runsc-netgofer"
  tar -cjf "${GVISOR_TEST_TARBALL}" -C "${payload}" \
    runsc containerd-shim-runsc-v1 gvisor-bin \
    || { echo "SKIP: tar(1) cannot write bzip2; gvisor fixtures require it"; return 125; }
  GV_TEST_VER="${ver}"
  GV_TEST_SHA="$(sha512sum "${GVISOR_TEST_TARBALL}" | cut -d' ' -f1)"
}

# stub_gvisor_curl — a curl stub that "downloads" the case's fixture tarball:
# writes it to the -o target like the real curl would, so the script's
# sha512 check and tar extraction run against genuinely real bytes. The
# fixture path is baked per case; $STUB_LOG resolves at stub runtime.
stub_gvisor_curl() {
  cat > "${CASE_BIN}/curl" <<GV_CURL
#!/bin/sh
echo "curl \$*" >> "\${STUB_LOG}"
out=""
prev=""
for a in "\$@"; do
  if [ "\${prev}" = "-o" ]; then out="\${a}"; fi
  prev="\${a}"
done
if [ -n "\${out}" ]; then
  cp "${GVISOR_TEST_TARBALL}" "\${out}"
fi
exit 0
GV_CURL
  chmod 0755 "${CASE_BIN}/curl"
}

case_gvisor_install_fresh() {
  new_case
  stub_docker
  stub_systemctl
  stub_sudo_passthrough
  gvisor_fixture || return 125
  stub_gvisor_curl
  local gv_bin="${CASE_HOME}/bin" gv_json="${CASE_HOME}/etc/docker/daemon.json"
  export GVISOR_BIN_DIR="${gv_bin}" GVISOR_DAEMON_JSON="${gv_json}"
  # Persisted across both invocations of this case: the stub env is
  # one-shot when passed as a command prefix, so the second run would
  # otherwise see an empty `docker info` and never reach the fast path.
  export STUB_DOCKER_INFO=" Runtimes: runsc runc"
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/docker/gvisor.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "fresh install exits 0"
  check_contains "${CASE_HOME}/out.log" \
    "installed runsc + containerd-shim-runsc-v1 (release-${GV_TEST_VER})" \
    "installs both binaries"
  check_mode 755 "${gv_bin}/runsc" "runsc installed 0755"
  check_mode 755 "${gv_bin}/containerd-shim-runsc-v1" "shim installed 0755"
  check_contains "${CASE_HOME}/out.log" \
    "installed gvisor-bin/ companions to ${gv_bin}/gvisor-bin" \
    "lands the release's companion sidecar"
  check_mode 755 "${gv_bin}/gvisor-bin/gvisor_sentry" \
    "companion installed 0755"
  check_contains "${gv_bin}/.factory-gvisor-installed" \
    "release-${GV_TEST_VER}" "the marker certifies the completed install"
  check_contains "${gv_json}" "\"path\": \"${gv_bin}/runsc\"" \
    "creates daemon.json with the runsc path"
  jq -e . "${gv_json}" > /dev/null
  check_rc 0 "$?" "created daemon.json is valid JSON"
  check_line_order "${STUB_LOG}" "sudo install" "systemctl restart docker" \
    "installs before restarting"
  check_contains "${CASE_HOME}/out.log" \
    "restarted docker to activate the runsc runtime" "restarts the daemon"
  check_contains "${CASE_HOME}/out.log" "docker daemon now offers runsc" \
    "probes runsc after the restart"
  # Idempotent second run: the install is now aligned — the marker
  # certifies the completed install — so the fast path short-circuits,
  # with no second fetch and no second restart.
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/docker/gvisor.sh" > "${CASE_HOME}/out2.log" 2>&1
  check_rc 0 "$?" "second run exits 0"
  check_contains "${CASE_HOME}/out2.log" "already aligned" \
    "second run takes the aligned fast path"
  check_count "${STUB_LOG}" "curl -fsSL" "" 1 "fetches the tarball only once"
  check_count "${STUB_LOG}" "^systemctl" "" 1 \
    "restarts the daemon only once"
  finish_case
}

case_gvisor_aligned_fast_path() {
  new_case
  stub_docker
  stub_sudo_passthrough
  gvisor_fixture || return 125
  local gv_bin="${CASE_HOME}/bin" gv_json="${CASE_HOME}/etc/docker/daemon.json"
  export GVISOR_BIN_DIR="${gv_bin}" GVISOR_DAEMON_JSON="${gv_json}"
  # The aligned state gvisor.sh's fast path accepts in one seed call:
  # binaries + gvisor-bin/ companions + install marker + registration.
  sync_gvisor_seed_aligned
  STUB_DOCKER_INFO=" Runtimes: runsc runc" \
    RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/docker/gvisor.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "aligned install short-circuits"
  check_contains "${CASE_HOME}/out.log" \
    "already aligned: runsc release-${GV_TEST_VER}" "aligned message names the pin"
  check_not_contains "${STUB_LOG}" "curl" "aligned install never fetches"
  check_not_contains "${STUB_LOG}" "sudo" "aligned install never writes"
  check_not_contains "${STUB_LOG}" "systemctl" "aligned install never restarts"
  finish_case
}

case_gvisor_half_install_heals() {
  new_case
  stub_docker
  stub_sudo_passthrough
  require_jq || return 125
  gvisor_fixture || return 125
  stub_gvisor_curl
  local gv_bin="${CASE_HOME}/bin" gv_json="${CASE_HOME}/etc/docker/daemon.json"
  export GVISOR_BIN_DIR="${gv_bin}" GVISOR_DAEMON_JSON="${gv_json}"
  # The 2026-12-10 incident: a pinned runsc, a registered runtime and a
  # live daemon — everything the old alignment check inspected — while
  # the gvisor-bin/ companions are missing, so `docker run --runtime
  # runsc` exits 127. The missing marker must force a refetch, the
  # sidecar must land, and no restart is needed.
  sync_gvisor_seed_half_install
  export STUB_DOCKER_INFO=" Runtimes: runsc runc"
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/docker/gvisor.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "half-install heal exits 0"
  check_not_contains "${CASE_HOME}/out.log" "already aligned" \
    "a missing marker disqualifies the fast path"
  check_contains "${CASE_HOME}/out.log" \
    "installed gvisor-bin/ companions to ${gv_bin}/gvisor-bin" \
    "the refetch lands the missing companions"
  check_contains "${CASE_HOME}/out.log" \
    "runsc runtime already registered in ${gv_json}" \
    "the registered runtime is left alone"
  check_contains "${CASE_HOME}/out.log" \
    "docker daemon already offers runsc" "the daemon needs no restart to heal"
  check_not_contains "${STUB_LOG}" "systemctl" "never restarts the daemon"
  check_contains "${gv_bin}/.factory-gvisor-installed" \
    "release-${GV_TEST_VER}" "the healed install is certified by the marker"
  finish_case
}

case_gvisor_daemon_json_merge() {
  new_case
  require_jq || return 125
  stub_docker
  stub_systemctl
  stub_sudo_passthrough
  gvisor_fixture || return 125
  stub_gvisor_curl
  local gv_bin="${CASE_HOME}/bin" gv_json="${CASE_HOME}/etc/docker/daemon.json"
  export GVISOR_BIN_DIR="${gv_bin}" GVISOR_DAEMON_JSON="${gv_json}"
  mkdir -p "$(dirname "${gv_json}")"
  cat > "${gv_json}" <<'JSON_EOF'
{
  "dns": ["10.0.0.10"],
  "log-driver": "json-file",
  "runtimes": {
    "runc": {
      "path": "/usr/sbin/runc"
    }
  }
}
JSON_EOF
  STUB_DOCKER_INFO=" Runtimes: runsc runc" \
    RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/docker/gvisor.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "merge install exits 0"
  check_contains "${CASE_HOME}/out.log" "registered runsc runtime" \
    "merge registers the runtime"
  jq -e --arg path "${gv_bin}/runsc" \
    '.runtimes.runsc.path == $path
      and .runtimes.runc.path == "/usr/sbin/runc"
      and .dns[0] == "10.0.0.10"
      and .["log-driver"] == "json-file"' \
    "${gv_json}" > /dev/null \
    || { echo "  FAIL: merge preserves the pre-existing keys" >&2; CASE_FAILED=1; }
  check_contains "${STUB_LOG}" "systemctl restart docker" \
    "changed registration restarts the daemon"
  finish_case
}

case_gvisor_sha_mismatch() {
  new_case
  stub_docker
  stub_systemctl
  stub_sudo_passthrough
  gvisor_fixture || return 125
  stub_gvisor_curl
  local gv_bin="${CASE_HOME}/bin" gv_json="${CASE_HOME}/etc/docker/daemon.json"
  export GVISOR_BIN_DIR="${gv_bin}" GVISOR_DAEMON_JSON="${gv_json}"
  RUNSC_VERSION="${GV_TEST_VER}" \
    RUNSC_SHA512="0000000000000000000000000000000000000000000000000000000000000000" \
    bash "${ROOT}/docker/gvisor.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "sha512 mismatch aborts the install"
  check_contains "${CASE_HOME}/out.log" "sha512 mismatch" "mismatch names the cause"
  check_not_contains "${STUB_LOG}" "sudo install" "bad checksum never installs"
  check_not_contains "${STUB_LOG}" "systemctl" "bad checksum never restarts"
  if [ -e "${gv_json}" ]; then
    echo "  FAIL: bad checksum never writes daemon.json" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_gvisor_restart_deferred() {
  new_case
  require_jq || return 125
  stub_docker
  stub_systemctl
  stub_sudo_passthrough
  gvisor_fixture || return 125
  stub_gvisor_curl
  local gv_bin="${CASE_HOME}/bin" gv_json="${CASE_HOME}/etc/docker/daemon.json"
  export GVISOR_BIN_DIR="${gv_bin}" GVISOR_DAEMON_JSON="${gv_json}"
  mkdir -p "$(dirname "${gv_json}")"
  printf '{\n  "dns": ["10.0.0.10"]\n}\n' > "${gv_json}"
  STUB_DOCKER_PS_Q="deebee0001" \
    RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/docker/gvisor.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "deferred restart still exits 0"
  check_contains "${CASE_HOME}/out.log" \
    "registered runsc runtime" "merge happened"
  check_contains "${CASE_HOME}/out.log" "carries running containers" \
    "running containers block the restart"
  check_contains "${CASE_HOME}/out.log" "FORCE_GVISOR_RESTART" \
    "the deferral names the override"
  check_not_contains "${STUB_LOG}" "systemctl" "no restart while draining"
  finish_case
}

case_gvisor_restart_forced() {
  new_case
  require_jq || return 125
  stub_docker
  stub_systemctl
  stub_sudo_passthrough
  gvisor_fixture || return 125
  stub_gvisor_curl
  local gv_bin="${CASE_HOME}/bin" gv_json="${CASE_HOME}/etc/docker/daemon.json"
  export GVISOR_BIN_DIR="${gv_bin}" GVISOR_DAEMON_JSON="${gv_json}"
  mkdir -p "$(dirname "${gv_json}")"
  printf '{\n  "dns": ["10.0.0.10"]\n}\n' > "${gv_json}"
  STUB_DOCKER_INFO=" Runtimes: runsc runc" \
    FORCE_GVISOR_RESTART=1 \
    RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/docker/gvisor.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "forced restart exits 0"
  check_contains "${CASE_HOME}/out.log" "restarted docker" \
    "the override restarts the daemon"
  check_contains "${STUB_LOG}" "systemctl restart docker" "restart recorded"
  finish_case
}

case_gvisor_daemon_json_invalid() {
  new_case
  require_jq || return 125
  stub_docker
  stub_systemctl
  stub_sudo_passthrough
  gvisor_fixture || return 125
  stub_gvisor_curl
  local gv_bin="${CASE_HOME}/bin" gv_json="${CASE_HOME}/etc/docker/daemon.json"
  export GVISOR_BIN_DIR="${gv_bin}" GVISOR_DAEMON_JSON="${gv_json}"
  mkdir -p "$(dirname "${gv_json}")"
  printf '{ "runtimes": ' > "${gv_json}"
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/docker/gvisor.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "corrupt daemon.json aborts the install"
  check_contains "${CASE_HOME}/out.log" "is not valid JSON" \
    "the error names the corrupt config"
  check_not_contains "${STUB_LOG}" "sudo tee" "corrupt config is never overwritten"
  check_not_contains "${STUB_LOG}" "systemctl" "corrupt config never restarts"
  finish_case
}

case_gvisor_install_as_root() {
  new_case
  stub_docker
  stub_systemctl
  gvisor_fixture || return 125
  stub_gvisor_curl
  # Simulate the make target's root invocation (`sudo docker/gvisor.sh`
  # runs as uid 0): an `id` stub reporting 0 flips the script to the
  # no-sudo branch. A shadowing `sudo` there fails loudly, so any sudo
  # call in root mode is a case failure — the empty string SUDO used to
  # break this exact path with bash exit 127 ("line 86: : command not
  # found") on 2026-12-10.
  local rootbin="${CASE_HOME}/root-uid-bin"
  mkdir -p "${rootbin}"
  printf '#!/bin/sh\necho 0\n' > "${rootbin}/id"
  cat > "${rootbin}/sudo" <<'ROOT_SUDO_EOF'
#!/bin/sh
echo "unexpected sudo in root mode: $*" >> "${STUB_LOG}"
exit 1
ROOT_SUDO_EOF
  chmod +x "${rootbin}/id" "${rootbin}/sudo"
  local gv_bin="${CASE_HOME}/bin" gv_json="${CASE_HOME}/etc/docker/daemon.json"
  export GVISOR_BIN_DIR="${gv_bin}" GVISOR_DAEMON_JSON="${gv_json}"
  STUB_DOCKER_INFO=" Runtimes: runsc runc" \
    RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    PATH="${rootbin}:${PATH}" \
    bash "${ROOT}/docker/gvisor.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "root-mode install exits 0"
  check_contains "${CASE_HOME}/out.log" \
    "installed runsc + containerd-shim-runsc-v1 (release-${GV_TEST_VER})" \
    "root mode installs both binaries"
  check_mode 755 "${gv_bin}/runsc" "runsc installed 0755 in root mode"
  check_mode 755 "${gv_bin}/containerd-shim-runsc-v1" \
    "shim installed 0755 in root mode"
  check_contains "${gv_json}" "\"path\": \"${gv_bin}/runsc\"" \
    "root mode creates daemon.json with the runsc path"
  check_contains "${STUB_LOG}" "systemctl restart docker" \
    "root mode registers and restarts the daemon"
  check_not_contains "${STUB_LOG}" "sudo" "root mode never invokes sudo"
  finish_case
}

# gvisor-status snapshot — the only CASE_HOME state the status verb may
# touch is its own log redirection: a `find` over every directory the
# board could realistically write (the binary dir, the daemon.json dir,
# the queue env dir) must be identical across runs.
gvisor_status_snapshot() {
  find "${1}" "${2}" "${3}" -type f 2>/dev/null | sort
}

case_gvisor_status_unprovisioned() {
  new_case
  stub_docker
  gvisor_fixture || return 125
  local gv_bin="${CASE_HOME}/bin" gv_json="${CASE_HOME}/etc/docker/daemon.json"
  export GVISOR_BIN_DIR="${gv_bin}" GVISOR_DAEMON_JSON="${gv_json}"
  # Nothing provisioned: no binary, no marker, no runsc on PATH, a daemon
  # that lists no runsc, no daemon.json. Every gated area drifts — yet the
  # board stays a report in the default mode (exit 0), and an env file
  # with no sandbox knobs is informational truth that aligns regardless.
  export STUB_DOCKER_INFO=" Runtimes: runc"
  mkdir -p "${CASE_HOME}/.config/systemd/user"
  printf 'QUEUE_REPO=mlhamel/factory\n' \
    > "${CASE_HOME}/.config/systemd/user/opencode-queue@mlhamel--factory.env"
  # A sudo stub that fails loudly: an accidental mutating call aborts the
  # script instead of prompting, and leaves a trace for the assertions.
  cat > "${CASE_BIN}/sudo" <<'STATUS_SUDO_EOF'
#!/bin/sh
echo "unexpected sudo in status mode: $*" >> "${STUB_LOG}"
exit 1
STATUS_SUDO_EOF
  chmod 0755 "${CASE_BIN}/sudo"
  gvisor_status_snapshot "${gv_bin}" "$(dirname "${gv_json}")" \
    "${CASE_HOME}/.config" | sort > "${CASE_HOME}/files.start"
  PATH="$(path_without runsc)" \
    RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/docker/gvisor.sh" status > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "plain status exits 0 while drifted"
  check_contains "${CASE_HOME}/out.log" \
    "aligned pins: RUNSC_VERSION=${GV_TEST_VER}" "the version pin is read from versions.env"
  check_contains "${CASE_HOME}/out.log" \
    "aligned pins: RUNSC_SHA512=${GV_TEST_SHA}" "the sha pin is read from versions.env"
  check_contains "${CASE_HOME}/out.log" \
    "drift   host: installed runsc missing" "a missing binary is drift"
  check_contains "${CASE_HOME}/out.log" \
    "host: complete-install marker missing or stale" "the marker line reports the gap"
  check_contains "${CASE_HOME}/out.log" "host: runsc not on PATH" \
    "a PATH gap is drift"
  check_contains "${CASE_HOME}/out.log" \
    "daemon: docker info does not list the runsc runtime" \
    "a daemon without runsc is drift"
  check_contains "${CASE_HOME}/out.log" "daemon: ${gv_json} absent" \
    "a missing daemon.json is drift"
  check_contains "${CASE_HOME}/out.log" \
    "aligned load: 0 running containers" "the load line is informational"
  check_contains "${CASE_HOME}/out.log" \
    "aligned instances: mlhamel--factory QUEUE_SANDBOX=unset" \
    "unset instance knobs align while drifted (informational)"
  gvisor_status_snapshot "${gv_bin}" "$(dirname "${gv_json}")" \
    "${CASE_HOME}/.config" | sort > "${CASE_HOME}/files.before"
  if ! cmp -s "${CASE_HOME}/files.start" "${CASE_HOME}/files.before"; then
    echo "  FAIL: plain status rewrote the probe tree" >&2
    diff "${CASE_HOME}/files.start" "${CASE_HOME}/files.before" \
      | head -n 3 >&2
    CASE_FAILED=1
  fi
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/docker/gvisor.sh" status --check \
    >> "${CASE_HOME}/out.log" 2>&1
  check_rc_nonzero "$?" "--check exits nonzero when the board drifts"
  gvisor_status_snapshot "${gv_bin}" "$(dirname "${gv_json}")" \
    "${CASE_HOME}/.config" | sort > "${CASE_HOME}/files.after"
  if ! cmp -s "${CASE_HOME}/files.before" "${CASE_HOME}/files.after"; then
    echo "  FAIL: status rewrote the probe tree" >&2
    diff "${CASE_HOME}/files.before" "${CASE_HOME}/files.after" \
      | head -n 3 >&2
    CASE_FAILED=1
  fi
  check_contains "${STUB_LOG}" "docker info" "the board probes with docker info"
  check_contains "${STUB_LOG}" "docker ps -q" "the board probes with docker ps -q"
  check_not_contains "${STUB_LOG}" "curl" "status never fetches"
  check_not_contains "${STUB_LOG}" "sudo" "status never invokes the installer"
  check_not_contains "${STUB_LOG}" "systemctl" "status never restarts the daemon"
  finish_case
}

case_gvisor_status_all_aligned() {
  new_case
  stub_docker
  gvisor_fixture || return 125
  local gv_bin="${CASE_HOME}/bin" gv_json="${CASE_HOME}/etc/docker/daemon.json"
  export GVISOR_BIN_DIR="${gv_bin}" GVISOR_DAEMON_JSON="${gv_json}"
  # The exact state #650's provisioning leaves: binaries + companions +
  # marker + registered daemon.json. With runsc on PATH, a daemon that
  # lists runsc and one loaded container, everything aligns — including
  # an instance whose env knobs demand the now-usable sandbox.
  sync_gvisor_seed_aligned
  # The "registers the pinned runsc" assertion rides the jq-present arm
  # of the daemon.json verdict; hosts without jq report the shallow
  # mention line instead, so the case needs jq to be meaningful.
  require_jq || return 125
  export STUB_DOCKER_INFO=" Runtimes: runsc runc" STUB_DOCKER_PS_Q="abc123de"
  mkdir -p "${CASE_HOME}/.config/systemd/user"
  printf 'QUEUE_REPO=mlhamel/factory\nQUEUE_SANDBOX=gvisor\nQUEUE_DOCKER_RUNTIME=runsc\n' \
    > "${CASE_HOME}/.config/systemd/user/opencode-queue@mlhamel--factory.env"
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    PATH="${gv_bin}:${PATH}" \
    bash "${ROOT}/docker/gvisor.sh" status --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "--check exits 0 when everything aligns"
  check_contains "${CASE_HOME}/out.log" \
    "aligned host: installed runsc runsc version release-${GV_TEST_VER}" \
    "the host line reports the installed pin"
  check_contains "${CASE_HOME}/out.log" \
    "aligned host: complete-install marker" "the marker certifies a complete install"
  check_contains "${CASE_HOME}/out.log" \
    "aligned host: runsc on PATH at ${gv_bin}/runsc" "the PATH line reports the binary"
  check_contains "${CASE_HOME}/out.log" \
    "aligned daemon: docker info lists the runsc runtime" "the daemon line reports runsc"
  check_contains "${CASE_HOME}/out.log" \
    "registers the pinned runsc" "the registration line reports the pinned path"
  check_contains "${CASE_HOME}/out.log" \
    "aligned load: 1 running containers" "the load line reports the running container"
  check_contains "${CASE_HOME}/out.log" \
    "aligned instances: mlhamel--factory QUEUE_SANDBOX=gvisor QUEUE_DOCKER_RUNTIME=runsc" \
    "a demanded sandbox aligns once the host can honour it"
  check_not_contains "${STUB_LOG}" "curl" "status never fetches"
  check_not_contains "${STUB_LOG}" "sudo" "status never invokes the installer"
  check_not_contains "${STUB_LOG}" "systemctl" "status never restarts the daemon"
  finish_case
}

case_gvisor_status_instance_drift() {
  new_case
  stub_docker
  gvisor_fixture || return 125
  local gv_bin="${CASE_HOME}/bin" gv_json="${CASE_HOME}/etc/docker/daemon.json"
  export GVISOR_BIN_DIR="${gv_bin}" GVISOR_DAEMON_JSON="${gv_json}"
  # Binaries + daemon.json registration in place, but NO install
  # marker (sync_gvisor_seed_half_install) and a daemon that lists no
  # runsc: host, daemon and the instance whose knobs demand the
  # sandbox all drift; a knob-less neighbour stays aligned. The load
  # read failing underneath must not add a second failure: the load
  # line holds aligned and informational.
  sync_gvisor_seed_half_install
  export STUB_DOCKER_INFO=" Runtimes: runc" STUB_DOCKER_PS_Q_RC=1
  mkdir -p "${CASE_HOME}/.config/systemd/user"
  printf 'QUEUE_SANDBOX=gvisor\nQUEUE_DOCKER_RUNTIME=runsc\n' \
    > "${CASE_HOME}/.config/systemd/user/opencode-queue@mlhamel--factory.env"
  printf 'QUEUE_REPO=mlhamel/factory\n' \
    > "${CASE_HOME}/.config/systemd/user/opencode-queue@mlhamel--sandbox.env"
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    PATH="${gv_bin}:${PATH}" \
    bash "${ROOT}/docker/gvisor.sh" status --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "--check exits nonzero while a knob demand is unmet"
  check_contains "${CASE_HOME}/out.log" \
    "drift   instances: mlhamel--factory QUEUE_SANDBOX=gvisor" \
    "a demanded sandbox drifts while the daemon cannot serve it"
  check_contains "${CASE_HOME}/out.log" \
    "sandbox demand unmet" "the instance line names the unmet demand"
  check_contains "${CASE_HOME}/out.log" \
    "aligned instances: mlhamel--sandbox QUEUE_SANDBOX=unset" \
    "a knob-less neighbour stays aligned"
  check_contains "${CASE_HOME}/out.log" \
    "aligned load: 0 running containers (docker ps -q failed; daemon unreachable)" \
    "a failed load read stays an aligned observation"
  finish_case
}

case_gvisor_status_pins_absent() {
  new_case
  stub_docker
  # A versions.env that forgot the RUNSC pins: the board reads the pins
  # through the sourced file (never hardcoded), so a pin-less file drifts
  # the pins area and --check fails. The script tree is copied verbatim
  # minus the pins; banner.sh's absence is guarded by the script itself.
  local fake_root="${CASE_HOME}/fake-root"
  mkdir -p "${fake_root}/docker"
  cp "${ROOT}/docker/gvisor.sh" "${fake_root}/docker/gvisor.sh"
  cp "${ROOT}/versions.env" "${fake_root}/versions.env"
  grep -v '^export RUNSC' "${fake_root}/versions.env" \
    > "${fake_root}/versions.env.tmp"
  mv "${fake_root}/versions.env.tmp" "${fake_root}/versions.env"
  bash "${fake_root}/docker/gvisor.sh" status --check \
    > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "--check exits nonzero when versions.env lacks the pins"
  check_contains "${CASE_HOME}/out.log" \
    "drift   pins: RUNSC_VERSION absent from versions.env" "the version pin gap is named"
  check_contains "${CASE_HOME}/out.log" \
    "drift   pins: RUNSC_SHA512 absent from versions.env" "the sha pin gap is named"
  finish_case
}

run_case "workflows-lint-clean" case_workflows_lint_clean
run_case "workflows-lint-findings" case_workflows_lint_findings
run_case "workflows-lint-vacuous" case_workflows_lint_vacuous
run_case "workflows-lint-zizmor-error" case_workflows_lint_zizmor_error
run_case "workflows-lint-bin-not-executable" \
  case_workflows_lint_bin_not_executable
run_case "workflows-lint-usage-and-flag" case_workflows_lint_usage_and_flag
run_case "workflows-lint-auto-config" case_workflows_lint_auto_config
run_case "workflows-lint-download-cache" case_workflows_lint_download_cache
run_case "workflows-lint-checksum-mismatch" \
  case_workflows_lint_checksum_mismatch
run_case "workflows-lint-download-unavailable" \
  case_workflows_lint_download_unavailable
run_case "workflows-lint-versions-env" case_workflows_lint_versions_env
run_case "gvisor-install-fresh" case_gvisor_install_fresh
run_case "gvisor-aligned-fast-path" case_gvisor_aligned_fast_path
run_case "gvisor-half-install-heals" case_gvisor_half_install_heals
run_case "gvisor-daemon-json-merge" case_gvisor_daemon_json_merge
run_case "gvisor-sha-mismatch" case_gvisor_sha_mismatch
run_case "gvisor-restart-deferred" case_gvisor_restart_deferred
run_case "gvisor-restart-forced" case_gvisor_restart_forced
run_case "gvisor-daemon-json-invalid" case_gvisor_daemon_json_invalid
run_case "gvisor-install-as-root" case_gvisor_install_as_root
run_case "gvisor-status-unprovisioned" case_gvisor_status_unprovisioned
run_case "gvisor-status-all-aligned" case_gvisor_status_all_aligned
run_case "gvisor-status-instance-drift" case_gvisor_status_instance_drift
run_case "gvisor-status-pins-absent" case_gvisor_status_pins_absent
run_case "sync-gvisor-drift-heals" case_sync_gvisor_drift_heals
run_case "sync-gvisor-no-sudo-warns" case_sync_gvisor_no_sudo_warns
run_case "sync-gvisor-delegate-fails-warns" case_sync_gvisor_delegate_fails_warns
run_case "sync-gvisor-aligned-noop" case_sync_gvisor_aligned_noop
run_case "sync-gvisor-half-install-heals" case_sync_gvisor_half_install_heals
run_case "sync-gvisor-restart-pending-heals" case_sync_gvisor_restart_pending_heals
run_case "sync-gvisor-skipped" case_sync_gvisor_skipped
run_case "sync-gvisor-out-of-scope" case_sync_gvisor_out_of_scope
run_case "sync-gvisor-env-opt-in" case_sync_gvisor_env_opt_in
run_case "sync-gvisor-check-report-only" case_sync_gvisor_check_report_only

# --- opencode/bin/lint-blockquotes: markdown blockquote-continuation
# lint (issue #663) -------------------------------------------------------

# Scratch-repo recipe for the lint-blockquotes cases: script copied beside
# a minimal tracked tree so a case can never touch the live tree.
blockquotes_lint_fixture() {
  local root="$1"
  mkdir -p "${root}/docs"
  printf 'A plain paragraph wraps here and the\ncontinuation leads with a word.\n' \
    > "${root}/docs/plain.md"
  cp "${ROOT}/opencode/bin/lint-blockquotes" "${root}/"
  git -C "${root}" init -q -b main
  git -C "${root}" add -A
}

case_blockquotes_lint_clean() {
  new_case
  local root="${CASE_HOME}/repo"
  blockquotes_lint_fixture "${root}"
  cat > "${root}/docs/kitchen.md" <<'EOF'
Intro prose ends without a quote.

> An intentional blockquote stands alone.

> Two quote lines continue
> the quotation as one block.

## a heading is followed by
> a deliberate quote under the heading

- a bullet item is followed by
> a deliberate quote beside the item

1. an ordered item is followed by
> a deliberate quote beside it too

| a | table |
> a deliberate quote under the row

[ref]: https://example.com
> a deliberate quote under the refdef

***

> a deliberate quote after the break

    > >=5-point moves here are indented code

```
>=5-point moves inside a fence are code
```
EOF
  ( cd "${root}" && ./lint-blockquotes . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "clean markdown exits 0"
  check_empty "${CASE_HOME}/out.log" "clean markdown prints no hits"
  check_empty "${CASE_HOME}/err.log" "clean markdown prints no summary"
  finish_case
}

case_blockquotes_lint_continuation() {
  new_case
  local root="${CASE_HOME}/repo"
  blockquotes_lint_fixture "${root}"
  printf 'The step change is real: the regime shifts\n>=5-point moves in the metric.\n' \
    > "${root}/docs/rule.md"
  git -C "${root}" add -A
  ( cd "${root}" && ./lint-blockquotes . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc_nonzero "${rc}" "a prose wrap into a quote continuation fails"
  check_contains "${CASE_HOME}/out.log" "docs/rule.md:2: >=5-point moves" \
    "hit is reported as path:line with the quoted text"
  check_not_contains "${CASE_HOME}/out.log" "docs/plain.md" \
    "the clean tracked page stays unflagged"
  check_contains "${CASE_HOME}/err.log" "blockquote-continuation hit(s) found" \
    "summary names the residue"
  finish_case
}

case_blockquotes_lint_untracked() {
  new_case
  local root="${CASE_HOME}/repo"
  blockquotes_lint_fixture "${root}"
  printf 'tracked prose ends\n>a quoted-continuation line\n' \
    > "${root}/docs/tracked.md"
  git -C "${root}" add -A
  ( cd "${root}" && ./lint-blockquotes . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc_nonzero "${rc}" "the tracked finding fails the lint"
  check_contains "${CASE_HOME}/out.log" "docs/tracked.md:2:" \
    "tracked markdown is scanned"
  printf '^an untracked quote-continuation\n' > "${root}/scratch.md"
  ( cd "${root}" && ./lint-blockquotes . ) \
    > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  local rc2=$?
  check_rc_nonzero "${rc2}" "untracked files cannot turn the lint green"
  check_not_contains "${CASE_HOME}/out2.log" "scratch.md" \
    "untracked markdown stays out of the scan"
  check_contains "${CASE_HOME}/out2.log" "docs/tracked.md:2:" \
    "the tracked hit is still reported with untracked files present"
  finish_case
}

case_blockquotes_lint_usage() {
  new_case
  local root="${CASE_HOME}/repo"
  blockquotes_lint_fixture "${root}"
  ( cd "${root}" && ./lint-blockquotes --bogus ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "a bad flag exits 2"
  check_contains "${CASE_HOME}/err.log" "usage: lint-blockquotes [dir]" \
    "the usage line is printed on a bad flag"
  check_empty "${CASE_HOME}/out.log" "nothing on stdout for bad usage"
  ( cd "${root}" && ./lint-blockquotes missing-dir ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  rc=$?
  check_rc 2 "${rc}" "a missing directory exits 2"
  ( cd "${root}" && ./lint-blockquotes --help ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  rc=$?
  check_rc 0 "${rc}" "--help exits 0"
  check_contains "${CASE_HOME}/err.log" "usage: lint-blockquotes [dir]" \
    "the usage line is printed for --help"
  finish_case
}

run_case "blockquotes-lint-clean" case_blockquotes_lint_clean
run_case "blockquotes-lint-continuation" case_blockquotes_lint_continuation
run_case "blockquotes-lint-untracked" case_blockquotes_lint_untracked
run_case "blockquotes-lint-usage" case_blockquotes_lint_usage

# --- opencode/bin/lint-hooks: prek hooks lint (issue #780) -------------------

# Scratch-repo recipe for the lint-hooks cases: script copied beside a
# minimal tracked tree so a case can never touch the live tree. nogit=1
# leaves the tree outside any git work tree (prek needs one, the script
# skips); dirty=1 leaves a tracked file modified after the commit (the
# fixer hooks in the real config would rewrite it, so the script skips).
# Both paths end in a commit so `git status --porcelain` is trustworthy.
hooks_lint_fixture() {
  local root="$1" nogit="${2:-0}" dirty="${3:-0}"
  mkdir -p "${root}/scripts"
  printf '#!/usr/bin/env bash\necho hi\n' > "${root}/scripts/hi.sh"
  cp "${ROOT}/opencode/bin/lint-hooks" "${root}/"
  if [ "${nogit}" -eq 0 ]; then
    git -C "${root}" init -q -b main
    git -C "${root}" add -A
    git -C "${root}" -c user.email=case@example -c user.name=case commit -qm fixture
    if [ "${dirty}" -eq 1 ]; then
      printf '# uncommitted change\n' >> "${root}/scripts/hi.sh"
    fi
  fi
}

# hooks_lint_fake_prek DIR — prek stand-in for PREK_BIN or the case PATH:
# records its argv (the exact invocation the script runs) to
# PREK_ARGV_FILE when set, prints one Failed hook line when PREK_FAULT is
# set, exits ${PREK_EXIT} (default 0, findings exit 1 like the real prek,
# a prek-infra exit >1 carries an env-build error line).
hooks_lint_fake_prek() {
  local dir="$1"
  cat > "${dir}/prek" <<'FAKE'
#!/usr/bin/env bash
[ -n "${PREK_ARGV_FILE:-}" ] && printf '%s\n' "$*" > "${PREK_ARGV_FILE}"
if [ -n "${PREK_FAULT:-}" ]; then
  printf 'shebang-check...................................Failed\n'
  exit 1
fi
if [ "${PREK_EXIT:-0}" -gt 1 ]; then
  printf 'prek: environment build failed (uv unavailable)\n'
fi
exit "${PREK_EXIT:-0}"
FAKE
  chmod 0755 "${dir}/prek"
}

case_lint_hooks_clean() {
  new_case
  local root="${CASE_HOME}/repo"
  hooks_lint_fixture "${root}"
  hooks_lint_fake_prek "${CASE_BIN}"
  ( cd "${root}" && PREK_BIN="${CASE_BIN}/prek" ./lint-hooks . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "clean hooked tree exits 0"
  check_empty "${CASE_HOME}/out.log" "clean run forwards nothing"
  check_empty "${CASE_HOME}/err.log" "clean run prints no skip warning"
  finish_case
}

case_lint_hooks_findings() {
  new_case
  local root="${CASE_HOME}/repo"
  hooks_lint_fixture "${root}"
  hooks_lint_fake_prek "${CASE_BIN}"
  ( cd "${root}" && PREK_BIN="${CASE_BIN}/prek" PREK_FAULT=1 ./lint-hooks . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 1 "${rc}" "findings fail the lint (exit 1)"
  check_contains "${CASE_HOME}/out.log" "shebang-check" \
    "prek's finding output reaches the make log"
  check_contains "${CASE_HOME}/err.log" "prek reported hook findings under ." \
    "findings verdict names the repo"
  finish_case
}

case_lint_hooks_ci_parity_invocation() {
  new_case
  local root="${CASE_HOME}/repo" dump="${CASE_HOME}/argv.log"
  hooks_lint_fixture "${root}"
  hooks_lint_fake_prek "${CASE_BIN}"
  : > "${dump}"
  ( cd "${root}" && unset PREK_BIN PREK_EXIT PREK_FAULT; PREK_ARGV_FILE="${dump}" ./lint-hooks . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "PATH-resolved prek runs the hooks"
  check_contains "${dump}" "run --show-diff-on-failure --color never --all-files" \
    "invocation matches CI's prek line with colors muted for the make log"
  finish_case
}

case_lint_hooks_no_prek() {
  new_case
  local root="${CASE_HOME}/repo"
  hooks_lint_fixture "${root}"
  ( cd "${root}" && unset PREK_BIN; PATH="$(path_without prek)" ./lint-hooks . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "absent prek skips the stage (exit 0)"
  check_contains "${CASE_HOME}/err.log" "no executable prek" \
    "skip names the missing prek"
  check_contains "${CASE_HOME}/err.log" "skipping the hooks lint" \
    "skip points at CI's gate"
  finish_case
}

case_lint_hooks_prek_bin_not_executable() {
  new_case
  local root="${CASE_HOME}/repo"
  hooks_lint_fixture "${root}"
  printf '#!/usr/bin/env bash\n' > "${CASE_BIN}/dull"
  chmod 0644 "${CASE_BIN}/dull"
  ( cd "${root}" && PREK_BIN="${CASE_BIN}/dull" ./lint-hooks . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "unusable PREK_BIN is a setup error (exit 2)"
  check_contains "${CASE_HOME}/err.log" "PREK_BIN is not executable" \
    "setup error names the unusable binary"
  finish_case
}

case_lint_hooks_dirty_tree() {
  new_case
  local root="${CASE_HOME}/repo" dump="${CASE_HOME}/argv.log"
  hooks_lint_fixture "${root}" 0 1
  hooks_lint_fake_prek "${CASE_BIN}"
  : > "${dump}"
  ( cd "${root}" && PREK_BIN="${CASE_BIN}/prek" PREK_ARGV_FILE="${dump}" ./lint-hooks . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "dirty tracked tree skips rather than lets fixers loose (exit 0)"
  check_contains "${CASE_HOME}/err.log" "uncommitted changes" \
    "skip names the dirty tree"
  check_empty "${dump}" "prek is never invoked on a dirty tree"
  finish_case
}

case_lint_hooks_no_git() {
  new_case
  local root="${CASE_HOME}/repo" dump="${CASE_HOME}/argv.log"
  hooks_lint_fixture "${root}" 1 0
  hooks_lint_fake_prek "${CASE_BIN}"
  : > "${dump}"
  ( cd "${root}" && PREK_BIN="${CASE_BIN}/prek" PREK_ARGV_FILE="${dump}" ./lint-hooks . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "non-git tree skips (exit 0)"
  check_contains "${CASE_HOME}/err.log" "is not a git work tree" \
    "skip names the missing git root"
  check_empty "${dump}" "prek is never invoked outside a work tree"
  finish_case
}

case_lint_hooks_prek_error() {
  new_case
  local root="${CASE_HOME}/repo" dump="${CASE_HOME}/argv.log"
  hooks_lint_fixture "${root}"
  hooks_lint_fake_prek "${CASE_BIN}"
  : > "${dump}"
  ( cd "${root}" && PREK_BIN="${CASE_BIN}/prek" PREK_EXIT=3 PREK_ARGV_FILE="${dump}" ./lint-hooks . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "prek infra failure skips, not fails (exit 0)"
  check_contains "${CASE_HOME}/err.log" "prek run failed (exit 3)" \
    "skip carries prek's own exit code"
  check_contains "${CASE_HOME}/err.log" "prek: environment build failed" \
    "prek's own output reaches the make log"
  finish_case
}

case_lint_hooks_usage() {
  new_case
  local root="${CASE_HOME}/repo"
  hooks_lint_fixture "${root}"
  ( cd "${root}" && ./lint-hooks -x ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "unknown option is a usage error"
  check_contains "${CASE_HOME}/err.log" "usage: lint-hooks [dir]" \
    "usage line printed on stderr"
  ( cd "${root}" && ./lint-hooks "${CASE_HOME}/missing" ) \
    > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  local rc2=$?
  check_rc 2 "${rc2}" "missing directory is a setup error"
  check_contains "${CASE_HOME}/err2.log" "not a directory" \
    "setup error names the bad path"
  finish_case
}

run_case "hooks-lint-clean" case_lint_hooks_clean
run_case "hooks-lint-findings" case_lint_hooks_findings
run_case "hooks-lint-ci-parity-invocation" case_lint_hooks_ci_parity_invocation
run_case "hooks-lint-no-prek" case_lint_hooks_no_prek
run_case "hooks-lint-prek-bin-not-executable" case_lint_hooks_prek_bin_not_executable
run_case "hooks-lint-dirty-tree-skip" case_lint_hooks_dirty_tree
run_case "hooks-lint-no-git-skip" case_lint_hooks_no_git
run_case "hooks-lint-prek-error-skip" case_lint_hooks_prek_error
run_case "hooks-lint-usage" case_lint_hooks_usage

# --- label-state (issue #678: queue label state machine) --------------------
#
# opencode/bin/enforce-label-state takes the event context from env only, so
# a case passes LS_* per invocation and asserts on the gh calls recorded in
# $STUB_LOG. Issues and PRs share one script path (the issues API mutates
# both), so the cases exercise one; the handoff workflow mirrors all three
# actions on both triggers. Removals are blind and idempotent by design:
# absent labels surface as HTTP 404 and are tolerated.

# stub_gh_label_state — gh records every call to $STUB_LOG and succeeds;
# STUB_GH_LS_DELETE_CODE / STUB_GH_LS_POST_CODE (must be exported) turn the
# matching call into an "HTTP <code>" failure.
stub_gh_label_state() {
  cat > "${CASE_BIN}/gh" <<'GH_EOF'
#!/bin/sh
echo "gh $*" >> "$STUB_LOG"
case "$*" in
  *"-X DELETE"*)
    if [ -n "${STUB_GH_LS_DELETE_CODE:-}" ]; then
      echo "gh: stubbed failure (HTTP ${STUB_GH_LS_DELETE_CODE})" >&2
      exit 1
    fi
    ;;
  *"-X POST"*)
    if [ -n "${STUB_GH_LS_POST_CODE:-}" ]; then
      echo "gh: stubbed failure (HTTP ${STUB_GH_LS_POST_CODE})" >&2
      exit 1
    fi
    ;;
esac
exit 0
GH_EOF
  chmod +x "${CASE_BIN}/gh"
}

# run_enforce OUT ERR ACTION [LABEL] [NUMBER] [STATE] — normalize one event.
# #664 is the drifted issue that motivated #678, so it stands in as the
# number and every call passes it explicitly. STATE is the LS_STATE env value:
# "" (the default) is what a stale workflow passes — the pre-#764, state-blind
# shape — and every pre-existing case runs that path; explicit closed rows are
# new-with-#764.
run_enforce() {
  local out="$1" err="$2" action="$3" label="${4:-}" number="${5-}" state="${6-}"
  LS_EVENT_ACTION="$action" LS_LABEL="$label" LS_NUMBER="$number" LS_STATE="$state" \
    GITHUB_REPOSITORY="mlhamel/factory" GH_TOKEN="stub" \
    bash "${ROOT}/opencode/bin/enforce-label-state" \
    > "${CASE_HOME}/${out}" 2> "${CASE_HOME}/${err}"
}

case_label_state_labeled_last_set_wins() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled agent-ready 664
  local rc=$?
  check_rc 0 "${rc}" "labeled agent-ready exits 0"
  local l
  for l in needs-triage agent-working agent-done needs-human; do
    check_contains "${CASE_HOME}/stub.log" \
      "-X DELETE repos/mlhamel/factory/issues/664/labels/${l}" \
      "agent-ready removes ${l}"
  done
  check_not_contains "${CASE_HOME}/stub.log" "labels/agent-ready" \
    "agent-ready itself stays"
  check_not_contains "${CASE_HOME}/stub.log" "-f labels[]=" "no label is added"
  check_contains "${CASE_HOME}/out.log" "removed needs-triage" \
    "each removal is reported"
  finish_case
}

case_label_state_labeled_needs_human() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled needs-human 664
  local rc=$?
  check_rc 0 "${rc}" "labeled needs-human exits 0"
  local l
  for l in needs-triage agent-ready agent-done; do
    check_contains "${CASE_HOME}/stub.log" "labels/${l}" \
      "needs-human removes ${l}"
  done
  check_not_contains "${CASE_HOME}/stub.log" "labels/agent-working" \
    "decision 1: agent-working stays beside needs-human"
  check_not_contains "${CASE_HOME}/stub.log" "labels/needs-human" \
    "needs-human itself stays"
  finish_case
}

case_label_state_labeled_non_state() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled "priority:high" 664
  local rc=$?
  check_rc 0 "${rc}" "a non-state label exits 0"
  check_empty "${CASE_HOME}/stub.log" "non-state labels make no API call"
  check_contains "${CASE_HOME}/out.log" "not a state label" \
    "the no-op is reported"
  finish_case
}

case_label_state_removal_404_idempotent() {
  new_case
  stub_gh_label_state
  export STUB_GH_LS_DELETE_CODE=404
  run_enforce out.log err.log labeled agent-working 664
  local rc=$?
  check_rc 0 "${rc}" "removing an absent label does not fail the run"
  local n
  n="$(grep -c -- '-X DELETE' "${CASE_HOME}/stub.log")"
  if [ "${n}" -eq 4 ]; then
    :
  else
    echo "  FAIL: expected 4 blind DELETEs, got ${n}" >&2
    CASE_FAILED=1
  fi
  local l
  for l in needs-triage agent-ready agent-done needs-human; do
    check_contains "${CASE_HOME}/out.log" "not set: ${l} (nothing to remove)" \
      "absent ${l} is reported, not an error"
  done
  check_empty "${CASE_HOME}/err.log" "nothing lands on stderr"
  finish_case
}

case_label_state_removal_api_fail() {
  new_case
  stub_gh_label_state
  export STUB_GH_LS_DELETE_CODE=500
  run_enforce out.log err.log labeled agent-done 664
  local rc=$?
  check_rc_nonzero "${rc}" "a non-404 failure fails the run"
  check_contains "${CASE_HOME}/err.log" \
    "removing 'needs-triage' from mlhamel/factory#664 failed" \
    "the failure names the step"
  local n
  n="$(grep -c -- '-X DELETE' "${CASE_HOME}/stub.log")"
  if [ "${n}" -eq 1 ]; then
    :
  else
    echo "  FAIL: run stops at the first failing removal, got ${n} DELETEs" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_label_state_closed_keeps_done() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log closed "" 664
  local rc=$?
  check_rc 0 "${rc}" "closed exits 0"
  local l
  for l in needs-triage agent-ready agent-working needs-human; do
    check_contains "${CASE_HOME}/stub.log" "labels/${l}" \
      "closed strips ${l}"
  done
  check_not_contains "${CASE_HOME}/stub.log" "labels/agent-done" \
    "closed keeps agent-done as provenance"
  check_not_contains "${CASE_HOME}/stub.log" "-f labels[]=" \
    "closed adds nothing"
  finish_case
}

# The issue-#764 rows: a labeled event landing on an already-closed object
# (#721's shape — a relabel after the close) runs the closed-state rule
# instead of the live one. Removals only — the machine never mints
# agent-done on the relabel.
case_label_state_closed_labeled_active() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled "priority:high" 664 closed
  local rc=$?
  check_rc 0 "${rc}" "a non-state label is a no-op on a closed object too"
  check_empty "${CASE_HOME}/stub.log" "the no-op still makes no API call"
  run_enforce out2.log err2.log labeled agent-working 664 closed
  rc=$?
  check_rc 0 "${rc}" "a labeled active state on a closed object exits 0"
  local l
  for l in needs-triage agent-ready agent-working needs-human; do
    check_contains "${CASE_HOME}/stub.log" \
      "-X DELETE repos/mlhamel/factory/issues/664/labels/${l}" \
      "closed strips ${l} — the just-set label goes out with the actives"
  done
  local n
  n="$(grep -c -- '-X DELETE' "${CASE_HOME}/stub.log")"
  if [ "${n}" -eq 4 ]; then
    :
  else
    echo "  FAIL: expected the 4 non-kept labels removed, got ${n} DELETEs" >&2
    CASE_FAILED=1
  fi
  check_not_contains "${CASE_HOME}/stub.log" "-f labels[]=" \
    "removals only: agent-done is not minted on a closed object"
  finish_case
}

# Labeled agent-done on a closed object: the label just set is the one the
# closed rule keeps, so only the four others go; removals only, nothing added.
case_label_state_closed_labeled_agent_done() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled agent-done 664 closed
  local rc=$?
  check_rc 0 "${rc}" "labeled agent-done on a closed object exits 0"
  local l
  for l in needs-triage agent-ready agent-working needs-human; do
    check_contains "${CASE_HOME}/stub.log" \
      "-X DELETE repos/mlhamel/factory/issues/664/labels/${l}" \
      "closed strips ${l}"
  done
  check_not_contains "${CASE_HOME}/stub.log" "labels/agent-done" \
    "the label just set survives: agent-done stays as provenance"
  check_not_contains "${CASE_HOME}/stub.log" "-f labels[]=" \
    "removals only: closed adds nothing"
  local n
  n="$(grep -c -- '-X DELETE' "${CASE_HOME}/stub.log")"
  if [ "${n}" -eq 4 ]; then
    :
  else
    echo "  FAIL: expected exactly 4 DELETEs, got ${n}" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_label_state_closed_labeled_needs_human() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled needs-human 664 closed
  local rc=$?
  check_rc 0 "${rc}" "a labeled needs-human on a closed object exits 0"
  local l
  for l in needs-triage agent-ready agent-working needs-human; do
    check_contains "${CASE_HOME}/stub.log" "labels/${l}" \
      "closed strips ${l}"
  done
  check_not_contains "${CASE_HOME}/stub.log" "labels/agent-done" \
    "agent-done stays as provenance, never removed"
  check_not_contains "${CASE_HOME}/stub.log" "-f labels[]=" \
    "closed adds nothing"
  finish_case
}

# Reflection-on-#764 rows: the two actives the cases above do not cover.
# Same removals-only code path, but the closed×labeled table rows stay
# fully under test — every active state label lands in the override.
case_label_state_closed_labeled_agent_ready() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled agent-ready 664 closed
  local rc=$?
  check_rc 0 "${rc}" "labeled agent-ready on a closed object exits 0"
  local l
  for l in needs-triage agent-ready agent-working needs-human; do
    check_contains "${CASE_HOME}/stub.log" \
      "-X DELETE repos/mlhamel/factory/issues/664/labels/${l}" \
      "closed strips ${l} — the just-set label goes out with the actives"
  done
  local n
  n="$(grep -c -- '-X DELETE' "${CASE_HOME}/stub.log")"
  if [ "${n}" -eq 4 ]; then
    :
  else
    echo "  FAIL: expected the 4 non-kept labels removed, got ${n} DELETEs" >&2
    CASE_FAILED=1
  fi
  check_not_contains "${CASE_HOME}/stub.log" "-f labels[]=" \
    "removals only: agent-done is not minted on a closed object"
  finish_case
}

case_label_state_closed_labeled_needs_triage() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled needs-triage 664 closed
  local rc=$?
  check_rc 0 "${rc}" "labeled needs-triage on a closed object exits 0"
  local l
  for l in needs-triage agent-ready agent-working needs-human; do
    check_contains "${CASE_HOME}/stub.log" \
      "-X DELETE repos/mlhamel/factory/issues/664/labels/${l}" \
      "closed strips ${l} — needs-triage is an active like the others"
  done
  local n
  n="$(grep -c -- '-X DELETE' "${CASE_HOME}/stub.log")"
  if [ "${n}" -eq 4 ]; then
    :
  else
    echo "  FAIL: expected the 4 non-kept labels removed, got ${n} DELETEs" >&2
    CASE_FAILED=1
  fi
  check_not_contains "${CASE_HOME}/stub.log" "-f labels[]=" \
    "removals only: agent-done is not minted on a closed object"
  finish_case
}

# LS_STATE itself: garbage is a usage error, and the explicit open value
# keeps the live rules — the open-object rows do not change with #764.
case_label_state_state_input() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled agent-working 664 nonsense
  local rc=$?
  check_rc 2 "${rc}" "an unknown state is a usage error"
  check_contains "${CASE_HOME}/err.log" \
    "LS_STATE must be open or closed, got 'nonsense'" \
    "the error names the bad input"
  check_empty "${CASE_HOME}/stub.log" "nothing is removed on a bad input"
  run_enforce out2.log err2.log labeled needs-human 664 open
  rc=$?
  check_rc 0 "${rc}" "an explicit open state runs the live rules"
  check_not_contains "${CASE_HOME}/stub.log" "labels/agent-working" \
    "decision 1 survives on an open object: agent-working stays"
  check_contains "${CASE_HOME}/stub.log" "labels/agent-done" \
    "the open rules remove agent-done beside the others"
  finish_case
}

case_label_state_reopened_needs_triage() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log reopened "" 664
  local rc=$?
  check_rc 0 "${rc}" "reopened exits 0"
  local l
  for l in agent-ready agent-working agent-done needs-human; do
    check_contains "${CASE_HOME}/stub.log" \
      "-X DELETE repos/mlhamel/factory/issues/664/labels/${l}" \
      "reopened removes ${l}"
  done
  local n
  n="$(grep -c -- '-X DELETE' "${CASE_HOME}/stub.log")"
  if [ "${n}" -eq 4 ]; then
    :
  else
    echo "  FAIL: reopen evicts the other four state labels, got ${n} DELETEs" >&2
    CASE_FAILED=1
  fi
  check_contains "${CASE_HOME}/stub.log" "-f labels[]=needs-triage" \
    "decision 2: reopen sets needs-triage"
  check_contains "${CASE_HOME}/out.log" "set needs-triage" \
    "the add is reported"
  finish_case
}

# Reflection-on-#764 rows: the `closed`/`reopened` actions keep their own
# rules with a SET LS_STATE too — the state is validated up front, but
# only the `labeled` branch consults it, so a set value changes nothing.
case_label_state_closed_action_state_set() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log closed "" 664 closed
  local rc=$?
  check_rc 0 "${rc}" "closed with LS_STATE=closed runs the closed rule"
  local l
  for l in needs-triage agent-ready agent-working needs-human; do
    check_contains "${CASE_HOME}/stub.log" "labels/${l}" \
      "closed strips ${l} with the state set too"
  done
  check_not_contains "${CASE_HOME}/stub.log" "labels/agent-done" \
    "agent-done stays as provenance"
  check_not_contains "${CASE_HOME}/stub.log" "-f labels[]=" \
    "closed adds nothing"
  finish_case
}

case_label_state_reopened_state_set() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log reopened "" 664 open
  local rc=$?
  check_rc 0 "${rc}" "reopened with LS_STATE=open exits 0"
  local l
  for l in agent-ready agent-working agent-done needs-human; do
    check_contains "${CASE_HOME}/stub.log" \
      "-X DELETE repos/mlhamel/factory/issues/664/labels/${l}" \
      "reopened removes ${l} with the state set too"
  done
  local n
  n="$(grep -c -- '-X DELETE' "${CASE_HOME}/stub.log")"
  if [ "${n}" -eq 4 ]; then
    :
  else
    echo "  FAIL: reopen evicts the other four state labels, got ${n} DELETEs" >&2
    CASE_FAILED=1
  fi
  check_contains "${CASE_HOME}/stub.log" "-f labels[]=needs-triage" \
    "decision 2: reopen sets needs-triage"
  check_contains "${CASE_HOME}/out.log" "set needs-triage" \
    "the add is reported"
  finish_case
}

case_label_state_reopen_add_conflict() {
  new_case
  stub_gh_label_state
  export STUB_GH_LS_POST_CODE=422
  run_enforce out.log err.log reopened "" 664
  local rc=$?
  check_rc 0 "${rc}" "needs-triage already present is tolerated"
  check_contains "${CASE_HOME}/out.log" "already set: needs-triage" \
    "the 422 is reported as already set"
  check_contains "${CASE_HOME}/err.log" "gh: stubbed failure (HTTP 422)" \
    "the API body is echoed to stderr so a missing-label 422 is diagnosable"
  finish_case
}

case_label_state_noop_and_bad_input() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log unlabeled agent-ready 664
  local rc=$?
  check_rc 0 "${rc}" "unlabeled is a no-op"
  check_empty "${CASE_HOME}/stub.log" "no-op makes no API call"
  check_contains "${CASE_HOME}/out.log" "not state-changing" \
    "the no-op is reported"
  run_enforce out2.log err2.log labeled agent-working ""
  rc=$?
  check_rc_nonzero "${rc}" "a missing number fails"
  check_contains "${CASE_HOME}/err2.log" "LS_NUMBER is required" \
    "the error names the missing input"
  run_enforce out3.log err3.log closed "" notanumber
  rc=$?
  check_rc_nonzero "${rc}" "a non-numeric number fails"
  check_contains "${CASE_HOME}/err3.log" "must be a number" \
    "the error names the bad input"
  LS_EVENT_ACTION=labeled LS_LABEL=agent-ready LS_NUMBER=664 \
    GITHUB_REPOSITORY="mlhamel/factory" GH_TOKEN="stub" \
    bash "${ROOT}/opencode/bin/enforce-label-state" extra-arg \
    > "${CASE_HOME}/out4.log" 2> "${CASE_HOME}/err4.log"
  rc=$?
  check_rc 2 "${rc}" "a positional argument is a usage error"
  check_contains "${CASE_HOME}/err4.log" "usage: enforce-label-state" \
    "the usage line names the env contract"
  finish_case
}

run_case "label-state-labeled-last-set-wins" case_label_state_labeled_last_set_wins
run_case "label-state-labeled-needs-human" case_label_state_labeled_needs_human
run_case "label-state-labeled-non-state" case_label_state_labeled_non_state
run_case "label-state-removal-404" case_label_state_removal_404_idempotent
run_case "label-state-removal-api-fail" case_label_state_removal_api_fail
run_case "label-state-closed-keeps-done" case_label_state_closed_keeps_done
run_case "label-state-closed-labeled-active" case_label_state_closed_labeled_active
run_case "label-state-closed-labeled-agent-done" case_label_state_closed_labeled_agent_done
run_case "label-state-closed-labeled-needs-human" case_label_state_closed_labeled_needs_human
run_case "label-state-closed-labeled-agent-ready" case_label_state_closed_labeled_agent_ready
run_case "label-state-closed-labeled-needs-triage" case_label_state_closed_labeled_needs_triage
run_case "label-state-state-input" case_label_state_state_input
run_case "label-state-closed-action-state-set" case_label_state_closed_action_state_set
run_case "label-state-reopened-state-set" case_label_state_reopened_state_set
run_case "label-state-reopened" case_label_state_reopened_needs_triage
run_case "label-state-reopen-422" case_label_state_reopen_add_conflict
run_case "label-state-noop-and-bad-input" case_label_state_noop_and_bad_input

# --- scripts/release-build.sh -------------------------------------------------
#
# The release pipeline's six-pair matrix (issue #842): every GOOS/GOARCH
# build runs CGO_ENABLED=0 with -trimpath and stamps the tag through the
# #841 ldflags variable (-X main.version=<tag>), then packages the pinned
# factory-<version>-<os>-<arch>.tar.gz assets — binary at the archive root
# as `factory`, windows as `factory.exe` — and emits one SHA256SUMS in the
# fixed pair order. The stub `go` records every invocation and writes the
# -o payload, so the CI `test` job — no Go toolchain — still asserts the
# exact matrix; tar + sha256sum stay real because packaging is the
# under-test logic. The release-built binary's own --version stamp is
# asserted out-of-band on a Go host.

release_stub_go() {
  # stub go — log argv plus the cross-compile env release-build.sh sets,
  # and write a per-pair marker to the -o destination so every archive's
  # binary is verifiable after extraction.
  cat > "${CASE_BIN}/go" <<'EOF'
#!/bin/bash
printf 'go CGO_ENABLED=%s GOOS=%s GOARCH=%s\n' \
  "${CGO_ENABLED:-unset}" "${GOOS:-unset}" "${GOARCH:-unset}" >> "$STUB_LOG"
printf 'go %s\n' "$*" >> "$STUB_LOG"
prev=""
for arg in "$@"; do
  if [ "${prev}" = "-o" ]; then
    printf 'stub-go %s-%s\n' "${GOOS:-unset}" "${GOARCH:-unset}" > "${arg}"
    chmod 755 "${arg}"
  fi
  prev="${arg}"
done
EOF
  chmod +x "${CASE_BIN}/go"
}

case_release_build_six_pairs() {
  new_case
  release_stub_go
  bash "${ROOT}/scripts/release-build.sh" v0.1.2 "${CASE_HOME}/dist" \
    > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "six-pair build exits 0"

  # The stub log records the cross-compile env of every invocation; the
  # fixed pair order means the six lines appear in the contract's order.
  check_contains "${STUB_LOG}" \
    "CGO_ENABLED=0 GOOS=linux GOARCH=amd64" "linux/amd64 cross-compiled"
  check_contains "${STUB_LOG}" \
    "CGO_ENABLED=0 GOOS=linux GOARCH=arm64" "linux/arm64 cross-compiled"
  check_contains "${STUB_LOG}" \
    "CGO_ENABLED=0 GOOS=darwin GOARCH=amd64" "darwin/amd64 cross-compiled"
  check_contains "${STUB_LOG}" \
    "CGO_ENABLED=0 GOOS=darwin GOARCH=arm64" "darwin/arm64 cross-compiled"
  check_contains "${STUB_LOG}" \
    "CGO_ENABLED=0 GOOS=windows GOARCH=amd64" "windows/amd64 cross-compiled"
  check_contains "${STUB_LOG}" \
    "CGO_ENABLED=0 GOOS=windows GOARCH=arm64" "windows/arm64 cross-compiled"
  check_not_contains "${STUB_LOG}" "CGO_ENABLED=1" "no pair builds with cgo"

  local builds
  builds="$(grep -c '^go build -trimpath' "${STUB_LOG}" || true)"
  if [ "${builds}" != "6" ]; then
    echo "  FAIL: exactly six go builds (got ${builds})" >&2
    CASE_FAILED=1
  fi
  check_contains "${STUB_LOG}" "go build -trimpath -ldflags -X main.version=v0.1.2" \
    "the build stamps the tag per the #841 mechanism"
  local cmd_targets
  cmd_targets="$(grep -cF ' ./cmd/factory' "${STUB_LOG}" || true)"
  if [ "${cmd_targets}" != "6" ]; then
    echo "  FAIL: six builds target ./cmd/factory (got ${cmd_targets})" >&2
    CASE_FAILED=1
  fi

  # The pinned assets: six archives + one checksum file, nothing else.
  local dist="${CASE_HOME}/dist"
  local entries
  entries="$(ls -A "${dist}" 2>/dev/null || true)"
  if [ "$(printf '%s\n' "${entries}" | wc -l | tr -d ' ')" != "7" ]; then
    echo "  FAIL: dist holds seven files, got ${entries}" >&2
    CASE_FAILED=1
  fi

  # Per-pair archive: exact name, exactly one entry (the binary at the
  # archive root), and that entry carries the stub marker for its pair —
  # proving the -o payload landed inside the archive.
  local spec os arch exe want tar_list extract content
  for spec in "linux:amd64:factory" "linux:arm64:factory" \
    "darwin:amd64:factory" "darwin:arm64:factory" \
    "windows:amd64:factory.exe" "windows:arm64:factory.exe"; do
    IFS=: read -r os arch exe <<< "${spec}"
    want="factory-v0.1.2-${os}-${arch}.tar.gz"
    if [ ! -f "${dist}/${want}" ]; then
      echo "  FAIL: expected asset missing: ${want}" >&2
      CASE_FAILED=1
      continue
    fi
    tar_list="$(tar tzf "${dist}/${want}")"
    if [ "${tar_list}" != "${exe}" ]; then
      echo "  FAIL: ${want} entry (want '${exe}', got '${tar_list}')" >&2
      CASE_FAILED=1
    fi
    extract="${CASE_HOME}/extract-${os}-${arch}"
    mkdir -p "${extract}"
    tar xzf "${dist}/${want}" -C "${extract}"
    if [ ! -f "${extract}/${exe}" ]; then
      echo "  FAIL: ${want} carries no ${exe}" >&2
      CASE_FAILED=1
      continue
    fi
    check_mode 755 "${extract}/${exe}" "${want}: binary executable"
    content="$(cat "${extract}/${exe}")"
    if [ "${content}" != "stub-go ${os}-${arch}" ]; then
      echo "  FAIL: ${want} binary payload (want 'stub-go ${os}-${arch}', got '${content}')" >&2
      CASE_FAILED=1
    fi
  done

  # One SHA256SUMS, sha256sum line format, six lines, fixed pair order,
  # and self-verifying in the dist dir.
  local sums="${dist}/SHA256SUMS"
  local hex_lines
  hex_lines="$(grep -cE '^[0-9a-f]{64}  [^ ]+$' "${sums}" || true)"
  if [ "${hex_lines}" != "6" ]; then
    echo "  FAIL: SHA256SUMS holds six sha256sum lines (got ${hex_lines})" >&2
    CASE_FAILED=1
  fi
  local names
  names="$(awk '{print $2}' "${sums}")"
  if [ "${names}" != "$(printf '%s\n' \
    "factory-v0.1.2-linux-amd64.tar.gz" \
    "factory-v0.1.2-linux-arm64.tar.gz" \
    "factory-v0.1.2-darwin-amd64.tar.gz" \
    "factory-v0.1.2-darwin-arm64.tar.gz" \
    "factory-v0.1.2-windows-amd64.tar.gz" \
    "factory-v0.1.2-windows-arm64.tar.gz" \
  )" ]; then
    echo "  FAIL: SHA256SUMS names/order outside the pinned contract" >&2
    CASE_FAILED=1
  fi
  (cd "${dist}" && sha256sum -c SHA256SUMS) \
    > "${CASE_HOME}/sums-check.log" 2>&1
  rc=$?
  check_rc 0 "${rc}" "SHA256SUMS -c verifies all six archives"
  local oks
  oks="$(grep -c ': OK$' "${CASE_HOME}/sums-check.log" || true)"
  if [ "${oks}" != "6" ]; then
    echo "  FAIL: six OK checksums expected (got ${oks})" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_release_build_guards() {
  new_case
  release_stub_go

  # A non-semver tag is refused before anything is built or written.
  bash "${ROOT}/scripts/release-build.sh" v1.2 "${CASE_HOME}/dist" \
    > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "a non-semver tag fails"
  check_contains "${CASE_HOME}/out.log" "not a semver tag: 'v1.2'" \
    "the error names the rejected tag"
  check_not_contains "${STUB_LOG}" "go build" "no build for a rejected tag"
  if [ -e "${CASE_HOME}/dist" ]; then
    echo "  FAIL: no dist created for a rejected tag" >&2
    CASE_FAILED=1
  fi

  # A missing go toolchain — genuinely off PATH, not just shadowed — is
  # refused before any work, pointing at the pinned install.
  local bash_bin
  bash_bin="$(command -v bash)"
  PATH="$(path_without go)" "${bash_bin}" "${ROOT}/scripts/release-build.sh" \
    v0.1.2 "${CASE_HOME}/dist2" > "${CASE_HOME}/out2.log" 2>&1
  local rc2=$?
  check_rc_nonzero "${rc2}" "a missing go toolchain fails"
  check_contains "${CASE_HOME}/out2.log" "no 'go' on PATH" \
    "the error names the missing toolchain"
  check_not_contains "${STUB_LOG}" "build -trimpath" \
    "no build reached the stub without a toolchain"

  # Trailing-slash typos must not bypass the dangerous-dist guard: the
  # roots are matched exactly, so "/…/" and "/…//" must normalize onto
  # the same rejection. A copy of the script inside CASE_HOME stands in
  # for the checkout — a broken guard here deletes only the throwaway
  # copy, never the real tree being tested.
  local sentinel
  sentinel="${CASE_HOME}/fake/cmd/factory/main.go"
  mkdir -p "${CASE_HOME}/fake/scripts" "${CASE_HOME}/fake/cmd/factory"
  : > "${sentinel}"
  cp "${ROOT}/scripts/release-build.sh" \
    "${CASE_HOME}/fake/scripts/release-build.sh"

  bash "${CASE_HOME}/fake/scripts/release-build.sh" \
    v0.1.0 "${CASE_HOME}/fake/" > "${CASE_HOME}/out3.log" 2>&1
  local rc3=$?
  check_rc_nonzero "${rc3}" "a trailing-slash dist fails"
  check_contains "${CASE_HOME}/out3.log" "refusing dangerous dist dir" \
    "the guard names the dangerous dist"
  check_not_contains "${STUB_LOG}" "go build" "no build for a rejected dist"
  if [ ! -f "${sentinel}" ]; then
    echo "  FAIL: the guard deleted its stand-in checkout" >&2
    CASE_FAILED=1
  fi

  bash "${CASE_HOME}/fake/scripts/release-build.sh" \
    v0.1.0 "${CASE_HOME}/fake//" > "${CASE_HOME}/out4.log" 2>&1
  local rc4=$?
  check_rc_nonzero "${rc4}" "a double-slash dist fails"
  check_contains "${CASE_HOME}/out4.log" "refusing dangerous dist dir" \
    "the guard fires again with two trailing slashes"
  if [ ! -f "${sentinel}" ]; then
    echo "  FAIL: the guard deleted its stand-in checkout (second run)" >&2
    CASE_FAILED=1
  fi
  finish_case
}

run_case "release-build-six-pairs" case_release_build_six_pairs
run_case "release-build-guards" case_release_build_guards

# --- install.sh ---------------------------------------------------------------
#
# The curl|sh release installer (issue #843). Cases run it under /bin/sh
# (dash here), not bash: it is the one script that must be POSIX-clean for
# a bare host, so the file-mode regression convention is deliberately
# dropped for it. Downloads are served by a per-case stub curl over a
# real fixture — a real `tar czf` archive whose factory is a stub binary
# carrying the release behavior surface the upgrade path drives
# (--version stamp, respond restart, install env round-trip + stamp
# re-record) — and a real sha256sum-built SHA256SUMS in the #842 line
# format, with one real sum for the requested asset and five decoy lines
# with distinct fake sums so name-based line selection is observable.
# uname is stubbed per run; TMPDIR is pinned at CASE_HOME so the
# installer's mktemp scratch stays inside the case sandbox.

install_stub_factory() {
  # stub factory — the release asset's binary surface: --version prints
  # the baked stamp (the -X main.version contract), `respond restart`
  # logs, and `install` logs the env the Makefile-parity round-trip
  # exported (QUEUE_SANDBOX bracketed, to tell a defaulted '' from an
  # unset var) and re-records FACTORY_BIN_STAMP in the queue env file
  # the way the real stamped binary's factory install does.
  local dest="$1" version="$2"
  cat > "${dest}" <<EOF
#!/bin/sh
version='${version}'
case "\${1:-}" in
  --version)
    printf 'factory version %s\n' "\${version}"
    ;;
  respond)
    printf 'factory respond %s\n' "\${2:-}" >> "\${STUB_LOG:?}"
    ;;
  install)
    {
      printf 'factory install\n'
      [ -n "\${QUEUE_REPO_DIR:-}" ] \
        && printf 'factory install env QUEUE_REPO_DIR=%s\n' "\${QUEUE_REPO_DIR}"
      [ -n "\${QUEUE_MODEL:-}" ] \
        && printf 'factory install env QUEUE_MODEL=%s\n' "\${QUEUE_MODEL}"
      if [ "\${QUEUE_SANDBOX+set}" = set ]; then
        printf 'factory install env QUEUE_SANDBOX=[%s]\n' "\${QUEUE_SANDBOX}"
      else
        printf 'factory install env QUEUE_SANDBOX=UNSET\n'
      fi
      if [ -n "\${QUEUE_REPO_DIR:-}" ]; then
        envfile="\${HOME}/.config/systemd/user/opencode-queue@\$(basename "\${QUEUE_REPO_DIR}").env"
        if [ -f "\${envfile}" ]; then
          grep -v '^FACTORY_BIN_STAMP=' "\${envfile}" > "\${envfile}.new" && mv -f "\${envfile}.new" "\${envfile}"
          printf 'FACTORY_BIN_STAMP=%s\n' "\${version}" >> "\${envfile}"
        fi
      fi
    } >> "\${STUB_LOG:?}"
    ;;
esac
EOF
  chmod +x "${dest}"
}

install_stub_uname() {
  # stub uname — pins uname -s/-m to the pair a run wants.
  local kernel="$1" machine="$2"
  cat > "${CASE_BIN}/uname" <<EOF
#!/bin/sh
case "\$1" in
  -s) printf '%s\n' '${kernel}' ;;
  -m) printf '%s\n' '${machine}' ;;
  *) printf 'stub-uname\n' ;;
esac
EOF
  chmod +x "${CASE_BIN}/uname"
}

install_stub_curl() {
  # stub curl — builds and serves a release fixture: the pinned archive
  # is a real tar with the fixture factory at the archive root (factory
  # .exe for the windows pair, per the #842 contract); SHA256SUMS carries
  # five decoy lines with distinct fake sums and — unless mode is
  # "missing" — the requested asset's real sum. mode bad swaps the asset
  # line's sum for a wrong-but-well-formed one. The latest-tag probe is
  # answered with a GitHub-shaped 302 Location header.
  local tag="$1" asset="$2" mode="$3"
  local fixture="${CASE_HOME}/release-fixture"
  local exe="factory"
  case "${asset}" in
    *-windows-*) exe="factory.exe" ;;
  esac
  mkdir -p "${fixture}/root"
  install_stub_factory "${fixture}/root/${exe}" "${tag}"
  tar czf "${fixture}/${asset}" -C "${fixture}/root" "${exe}"
  local sum
  case "${mode}" in
    bad) sum="$(printf 'b%063d' 5)" ;;
    *) sum="$(sha256sum "${fixture}/${asset}" | cut -d' ' -f1)" ;;
  esac
  {
    [ "factory-${tag}-linux-arm64.tar.gz" != "${asset}" ] \
      && printf 'a%063d  factory-%s-linux-arm64.tar.gz\n' 11 "${tag}"
    [ "factory-${tag}-darwin-amd64.tar.gz" != "${asset}" ] \
      && printf 'c%063d  factory-%s-darwin-amd64.tar.gz\n' 22 "${tag}"
    [ "factory-${tag}-darwin-arm64.tar.gz" != "${asset}" ] \
      && printf 'd%063d  factory-%s-darwin-arm64.tar.gz\n' 33 "${tag}"
    [ "factory-${tag}-windows-amd64.tar.gz" != "${asset}" ] \
      && printf 'e%063d  factory-%s-windows-amd64.tar.gz\n' 44 "${tag}"
    [ "factory-${tag}-windows-arm64.tar.gz" != "${asset}" ] \
      && printf 'f%063d  factory-%s-windows-arm64.tar.gz\n' 55 "${tag}"
    [ "${mode}" != missing ] \
      && printf '%s  %s\n' "${sum}" "${asset}"
  } > "${fixture}/SHA256SUMS"
  cat > "${CASE_BIN}/curl" <<EOF
#!/bin/sh
# stub curl — answers the latest-tag redirect probe from headers and
# serves the baked fixture for every download URL.
prev=""
url=""
dest=""
for arg in "\$@"; do
  case "\${prev}" in
    -o)
      dest="\${arg}"
      ;;
  esac
  case "\${arg}" in
    -o) ;;
    -*) ;;
    *) url="\${arg}" ;;
  esac
  prev="\${arg}"
done
case "\${url}" in
  https://github.com/mlhamel/factory/releases/latest)
    printf 'HTTP/1.1 302 Found\\r\\nLocation: https://github.com/mlhamel/factory/releases/tag/%s\\r\\n\\r\\n' '${tag}'
    ;;
  *)
    base="\${url##*/}"
    if [ ! -f "${fixture}/\${base}" ]; then
      printf 'curl: 404 for %s\n' "\${url}" >&2
      exit 22
    fi
    cat "${fixture}/\${base}" > "\${dest}"
    ;;
esac
EOF
  chmod +x "${CASE_BIN}/curl"
}

install_sh_run() {
  # install_sh_run <stublog> <outfile> [env assignments...] — runs the
  # installer the way a host would: dash, not bash, and TMPDIR pinned
  # inside the case sandbox so mktemp scratch stays hermetic. Trailing
  # args are env assignments (FACTORY_INSTALL_VERSION=...) handed to env:
  # plain prefix words are not re-parsed as assignments when "$@"
  # expands, so a bare 'TMPDIR=... "$@" /bin/sh' turns them into
  # commands — env is the one that parses them.
  local stub="$1" out="$2"
  shift 2
  STUB_LOG="${stub}"
  export STUB_LOG
  touch "${STUB_LOG}"
  env TMPDIR="${CASE_HOME}" "$@" /bin/sh "${ROOT}/install.sh" \
    > "${out}" 2>&1
}

case_install_sh_os_arch_mapping() {
  new_case
  local tag="v9.9.9"
  local install_dir="${CASE_HOME}/.local/bin"

  # linux/amd64 — the supported pair, resolved end to end: latest tag
  # comes from the 302 Location header, the download URL carries the
  # platform mapping verbatim, and the fixture stamp feeds the version
  # probe on the installed line.
  install_stub_uname Linux x86_64
  install_stub_curl "${tag}" "factory-${tag}-linux-amd64.tar.gz" good
  install_sh_run "${CASE_HOME}/stub1.log" "${CASE_HOME}/out1.log"
  local rc=$?
  check_rc 0 "${rc}" "linux/amd64 install exits 0"
  check_contains "${CASE_HOME}/out1.log" \
    "platform: linux/amd64 (uname -s 'Linux', uname -m 'x86_64')" \
    "the kernel/machine pair maps to linux/amd64"
  check_contains "${CASE_HOME}/out1.log" "linux is the supported factory platform" \
    "linux gets the supported-platform line"
  check_contains "${CASE_HOME}/out1.log" \
    "downloading https://github.com/mlhamel/factory/releases/download/${tag}/factory-${tag}-linux-amd64.tar.gz" \
    "the asset name follows the #842 contract"
  check_contains "${CASE_HOME}/out1.log" "checksum verified for factory-${tag}-linux-amd64.tar.gz" \
    "the real sum passed verification"
  check_contains "${CASE_HOME}/out1.log" \
    "installed ${install_dir}/factory — factory version ${tag}" \
    "the version probe stamps the installed line"
  check_contains "${CASE_HOME}/stub1.log" "factory respond restart" \
    "the best-effort respond restart ran"
  check_contains "${CASE_HOME}/out1.log" \
    "no seeded repos — nothing to re-render (factory install seeds the first one); verify the install with: factory status" \
    "an empty seed root hits the make-parity seeds==0 line"
  check_contains "${CASE_HOME}/out1.log" \
    "2. opencode: git clone https://github.com/mlhamel/factory, then run opencode/install.sh from the checkout — the pinned opencode version lives in versions.env" \
    "next steps guide opencode through the checkout pin"

  # linux/arm64 — the second supported arch on the supported OS.
  install_stub_uname Linux aarch64
  install_stub_curl "${tag}" "factory-${tag}-linux-arm64.tar.gz" good
  install_sh_run "${CASE_HOME}/stub2.log" "${CASE_HOME}/out2.log"
  rc=$?
  check_rc 0 "${rc}" "linux/arm64 install exits 0"
  check_contains "${CASE_HOME}/out2.log" \
    "platform: linux/arm64 (uname -s 'Linux', uname -m 'aarch64')" \
    "aarch64 maps to arm64"
  check_contains "${CASE_HOME}/out2.log" \
    "downloading https://github.com/mlhamel/factory/releases/download/${tag}/factory-${tag}-linux-arm64.tar.gz" \
    "the arm64 asset is requested"

  # darwin/amd64 — the binary installs, but the honesty line must not
  # pretend native macOS is supported (#713).
  install_stub_uname Darwin x86_64
  install_stub_curl "${tag}" "factory-${tag}-darwin-amd64.tar.gz" good
  install_sh_run "${CASE_HOME}/stub3.log" "${CASE_HOME}/out3.log"
  rc=$?
  check_rc 0 "${rc}" "darwin/amd64 install exits 0"
  check_contains "${CASE_HOME}/out3.log" \
    "platform: darwin/amd64 (uname -s 'Darwin', uname -m 'x86_64')" \
    "Darwin maps to darwin"
  check_contains "${CASE_HOME}/out3.log" \
    "native macOS is not supported: factory's supervision (systemd user units, slot flocks, gVisor sandboxing) is linux-only — host-mode support is tracked in issue #713" \
    "darwin carries the #713 honesty line"

  # windows/amd64 — a windows-shell uname gets the contract's .exe pair
  # installed, but only with the WSL2 honesty line (#801); the re-render
  # loop is linux-only and must be skipped silently.
  install_stub_uname MINGW64_NT-10.0-22631 x86_64
  install_stub_curl "${tag}" "factory-${tag}-windows-amd64.tar.gz" good
  install_sh_run "${CASE_HOME}/stub4.log" "${CASE_HOME}/out4.log"
  rc=$?
  check_rc 0 "${rc}" "windows-shell uname still installs the .exe pair"
  check_contains "${CASE_HOME}/out4.log" "platform: windows/amd64" \
    "MINGW maps to windows/amd64"
  check_contains "${CASE_HOME}/out4.log" "this looks like a windows shell" \
    "the windows-shell note is printed"
  check_contains "${CASE_HOME}/out4.log" "installed ${install_dir}/factory.exe" \
    "the .exe name reaches the install dir"
  check_contains "${CASE_HOME}/out4.log" \
    "the supported route is WSL2: install a linux distro in WSL2 and run this installer inside it (issue #801)" \
    "windows carries the #801 WSL2 honesty line"
  check_not_contains "${CASE_HOME}/out4.log" "re-rendered" \
    "the windows route never runs the re-render loop"

  # i686 — a machine the contract does not cover dies before any download.
  install_stub_uname Linux i686
  install_stub_curl "${tag}" "factory-${tag}-linux-amd64.tar.gz" good
  install_sh_run "${CASE_HOME}/stub5.log" "${CASE_HOME}/out5.log"
  rc=$?
  check_rc_nonzero "${rc}" "an unsupported arch is a hard abort"
  check_contains "${CASE_HOME}/out5.log" \
    "no release asset for uname -m 'i686' — the release contract publishes amd64 and arm64 only" \
    "the i686 die names the contract's pairs"

  # SunOS — an unknown kernel dies with the platform posture in the message.
  install_stub_uname SunOS sparcv9
  install_stub_curl "${tag}" "factory-${tag}-linux-amd64.tar.gz" good
  install_sh_run "${CASE_HOME}/stub6.log" "${CASE_HOME}/out6.log"
  rc=$?
  check_rc_nonzero "${rc}" "an unknown kernel is a hard abort"
  check_contains "${CASE_HOME}/out6.log" "no release asset for uname -s 'SunOS'" \
    "the kernel die names uname -s"
  check_contains "${CASE_HOME}/out6.log" "supported: linux" \
    "the kernel die carries the platform posture"
  check_not_contains "${CASE_HOME}/out6.log" "installed " \
    "no binary was placed for an unsupported kernel"

  finish_case
}

case_install_sh_checksum_pass() {
  new_case
  local tag="v1.2.3"
  local asset="factory-${tag}-linux-amd64.tar.gz"
  local install_dir="${CASE_HOME}/.local/bin"
  install_stub_uname Linux x86_64

  # The pinned-version route (FACTORY_INSTALL_VERSION) with the install
  # dir already on PATH: the sum the installer verifies is the fixture's
  # real archive sum, then the seedless summary and the next-steps block
  # close out the run. PATH is extended first so the not-on-PATH warning
  # must stay absent.
  install_stub_curl "${tag}" "${asset}" good
  export PATH="${install_dir}:${CASE_BIN}:${PATH}"
  FACTORY_INSTALL_VERSION="${tag}" install_sh_run \
    "${CASE_HOME}/stub1.log" "${CASE_HOME}/out1.log"
  local rc=$?
  check_rc 0 "${rc}" "a pinned good install exits 0"
  check_contains "${CASE_HOME}/out1.log" \
    "downloading https://github.com/mlhamel/factory/releases/download/${tag}/SHA256SUMS" \
    "SHA256SUMS is fetched alongside the asset"
  check_contains "${CASE_HOME}/out1.log" "checksum verified for ${asset}" \
    "the real sum passes verification"
  check_not_contains "${CASE_HOME}/out1.log" "is not on PATH in this shell" \
    "an on-PATH install dir must not warn"
  check_mode 755 "${install_dir}/factory" \
    "the installed binary carries the 0755 stamp"
  check_contains "${CASE_HOME}/stub1.log" "factory respond restart" \
    "respond restart still runs with no seeds"
  check_contains "${CASE_HOME}/out1.log" \
    "no seeded repos — nothing to re-render (factory install seeds the first one); verify the install with: factory status" \
    "the seedless make-parity summary line"
  local version_out
  version_out="$("${install_dir}/factory" --version 2>&1)"
  if [ "${version_out}" = "factory version ${tag}" ]; then
    : "the installed binary stamps exactly one plain version line"
  else
    echo "  FAIL: --version must print 'factory version ${tag}' (got '${version_out}')" >&2
    CASE_FAILED=1
  fi

  # A pinned tag outside [A-Za-z0-9._-] is refused before any network.
  install_sh_run "${CASE_HOME}/stub2.log" "${CASE_HOME}/out2.log" \
    FACTORY_INSTALL_VERSION='bad@tag'
  rc=$?
  check_rc_nonzero "${rc}" "a malformed tag is refused"
  check_contains "${CASE_HOME}/out2.log" "refusing bad@tag: a release tag holds only [A-Za-z0-9._-]" \
    "the refusal names the tag charset"
  check_not_contains "${CASE_HOME}/out2.log" "downloading" \
    "the refusal precedes any network traffic"
  check_empty "${CASE_HOME}/stub2.log" \
    "the stub factory never ran for a refused tag"

  finish_case
}

case_install_sh_checksum_mismatch_abort() {
  new_case
  local tag="v8.8.8"
  local asset="factory-${tag}-linux-amd64.tar.gz"
  local install_dir="${CASE_HOME}/.local/bin"
  install_stub_uname Linux x86_64
  mkdir -p "${install_dir}"
  printf '#!/bin/sh\nprintf "old stand-in\\n"\n' > "${install_dir}/factory"
  cp "${install_dir}/factory" "${CASE_HOME}/old-factory"

  # A wrong-but-well-formed sum for the exact asset line aborts before
  # anything is placed: the pre-existing binary survives byte-identical,
  # mode intact, and no half-installed temp file is left behind.
  install_stub_curl "${tag}" "${asset}" bad
  FACTORY_INSTALL_VERSION="${tag}" install_sh_run \
    "${CASE_HOME}/stub1.log" "${CASE_HOME}/out1.log"
  local rc=$?
  check_rc_nonzero "${rc}" "a checksum mismatch aborts the install"
  check_contains "${CASE_HOME}/out1.log" "checksum mismatch for ${asset}" \
    "the mismatch names the asset"
  check_contains "${CASE_HOME}/out1.log" "install aborted, nothing was placed:" \
    "the abort promises an untouched filesystem"
  local wrong_sum real_sum
  wrong_sum="$(printf 'b%063d' 5)"
  real_sum="$(sha256sum "${CASE_HOME}/release-fixture/${asset}" | cut -d' ' -f1)"
  check_contains "${CASE_HOME}/out1.log" "expected ${wrong_sum}" \
    "the die carries the expected sum"
  check_contains "${CASE_HOME}/out1.log" "actual   ${real_sum}" \
    "the die carries the downloaded archive's real sum"
  check_not_contains "${CASE_HOME}/out1.log" "install.sh: installed" \
    "nothing reports as installed on a mismatch"
  if cmp -s "${CASE_HOME}/old-factory" "${install_dir}/factory"; then
    : "the pre-existing binary is byte-identical after the abort"
  else
    echo "  FAIL: the aborted install must leave the old binary intact" >&2
    CASE_FAILED=1
  fi
  local entries
  entries="$(find "${install_dir}" -mindepth 1 -maxdepth 1 | wc -l)"
  if [ "${entries}" -eq 1 ]; then
    : "no .factory.install.$$ temp is left in the install dir"
  else
    echo "  FAIL: the abort must leave exactly one entry in ${install_dir} (got ${entries})" >&2
    CASE_FAILED=1
  fi
  check_mode 644 "${install_dir}/factory" \
    "the stand-in's 0644 mode survived (the installer's own stamp is 0755)"

  # A SHA256SUMS without the asset's line at all is the second refusal
  # route: refuse what the checksum file does not list — never install
  # an unlistable asset, even when the archive itself is intact.
  install_stub_curl "${tag}" "${asset}" missing
  FACTORY_INSTALL_VERSION="${tag}" install_sh_run \
    "${CASE_HOME}/stub2.log" "${CASE_HOME}/out2.log"
  rc=$?
  check_rc_nonzero "${rc}" "an unlisted asset is refused"
  check_contains "${CASE_HOME}/out2.log" \
    "SHA256SUMS has no line for ${asset} — refusing to install an asset the checksum file does not list" \
    "the no-line die names the missing asset"
  if cmp -s "${CASE_HOME}/old-factory" "${install_dir}/factory"; then
    : "the no-line refusal also leaves the old binary intact"
  else
    echo "  FAIL: the no-line refusal must not touch the install dir" >&2
    CASE_FAILED=1
  fi

  finish_case
}

case_install_sh_upgrade_re_render() {
  new_case
  local tag="v2.1.0"
  local asset="factory-${tag}-linux-amd64.tar.gz"
  local install_dir="${CASE_HOME}/.local/bin"
  local seed_root="${CASE_HOME}/.local/share/factory/queue"
  local systemd_dir="${CASE_HOME}/.config/systemd/user"

  # Four seeded repos exercising every make-install branch, plus a plain
  # file in the seed root that the dir loop must not count:
  #   alpha  — full env file; the round-trip exports QUEUE_* (stamp and
  #            comment lines skipped, QUEUE_SANDBOX defaulted ''), execs
  #            the new binary's install, and the stamp is re-recorded
  #   beta   — dir without an EnvironmentFile (units never installed?)
  #   gamma  — env file with no QUEUE_REPO_DIR
  #   delta  — env file whose recorded checkout (outside the seed root,
  #            never created) is gone
  install_stub_uname Linux x86_64
  install_stub_curl "${tag}" "${asset}" good
  local delta_repo="${CASE_HOME}/repos/delta"
  mkdir -p "${seed_root}/alpha" "${seed_root}/beta" "${seed_root}/gamma" \
    "${seed_root}/delta" "${systemd_dir}"
  printf '# comment line\n\nFACTORY_BIN_STAMP=v0.0.1-old\nQUEUE_REPO_DIR=%s/alpha\nQUEUE_MODEL=stub-model\n' \
    "${seed_root}" > "${systemd_dir}/opencode-queue@alpha.env"
  printf 'QUEUE_MODEL=gamma-model\n' > "${systemd_dir}/opencode-queue@gamma.env"
  cp "${systemd_dir}/opencode-queue@gamma.env" "${CASE_HOME}/gamma.env.orig"
  printf 'QUEUE_REPO_DIR=%s\n' "${delta_repo}" > "${systemd_dir}/opencode-queue@delta.env"
  printf 'loose file\n' > "${seed_root}/loose.txt"

  FACTORY_INSTALL_VERSION="${tag}" install_sh_run \
    "${CASE_HOME}/stub1.log" "${CASE_HOME}/out1.log"
  local rc=$?
  check_rc 0 "${rc}" "the upgrade re-render exits 0"
  check_contains "${CASE_HOME}/out1.log" \
    "installed ${install_dir}/factory — factory version ${tag}" \
    "the new binary is installed and probes to the new stamp"
  check_contains "${CASE_HOME}/out1.log" "is not on PATH in this shell" \
    "an off-PATH install dir warns"

  # Alpha's round trip: exactly the QUEUE_* env the Makefile exports,
  # with QUEUE_SANDBOX defaulted to '' because the file never recorded
  # one.
  check_contains "${CASE_HOME}/stub1.log" "factory install" \
    "the new binary's install ran for alpha"
  check_contains "${CASE_HOME}/stub1.log" \
    "factory install env QUEUE_REPO_DIR=${seed_root}/alpha" \
    "QUEUE_REPO_DIR rode through the round-trip"
  check_contains "${CASE_HOME}/stub1.log" "factory install env QUEUE_MODEL=stub-model" \
    "a plain QUEUE_* key rode through the round-trip"
  check_contains "${CASE_HOME}/stub1.log" "factory install env QUEUE_SANDBOX=[]" \
    "a file without the key re-installs with QUEUE_SANDBOX='' (default, not unset)"
  check_not_contains "${CASE_HOME}/stub1.log" "QUEUE_SANDBOX=UNSET" \
    "the defaulting must export the key, not leave it unset"
  check_contains "${CASE_HOME}/stub1.log" "factory respond restart" \
    "respond restart ran before the loop"
  check_line_order "${CASE_HOME}/stub1.log" "factory respond restart" "factory install" \
    "respond restart precedes the re-render loop"

  # The re-recorded stamp: old stamp gone, new stamp recorded, comment
  # and QUEUE_* lines preserved — the #726 round-trip contract.
  if [ "$(grep -c '^FACTORY_BIN_STAMP=' "${systemd_dir}/opencode-queue@alpha.env")" -eq 1 ] \
    && grep -qF "FACTORY_BIN_STAMP=${tag}" "${systemd_dir}/opencode-queue@alpha.env"; then
    : "the env file carries exactly one new stamp"
  else
    echo "  FAIL: the env file must carry exactly one FACTORY_BIN_STAMP=${tag} for alpha" >&2
    CASE_FAILED=1
  fi
  check_not_contains "${systemd_dir}/opencode-queue@alpha.env" "v0.0.1-old" \
    "the old stamp is gone"
  check_contains "${systemd_dir}/opencode-queue@alpha.env" "# comment line" \
    "comments survive the rewrite"
  check_contains "${systemd_dir}/opencode-queue@alpha.env" "QUEUE_MODEL=stub-model" \
    "QUEUE_* lines survive the rewrite"

  # The skip branches, each with the Makefile's exact warn wording and a
  # skipped counter.
  check_contains "${CASE_HOME}/out1.log" \
    "queue: beta: no EnvironmentFile (units never installed?); skipping re-render" \
    "beta: the no-envfile skip branch"
  check_contains "${CASE_HOME}/out1.log" \
    "queue: gamma: EnvironmentFile records no QUEUE_REPO_DIR; skipping re-render" \
    "gamma: the no-QUEUE_REPO_DIR skip branch"
  check_contains "${CASE_HOME}/out1.log" \
    "queue: delta: recorded checkout ${delta_repo} is gone; skipping re-render" \
    "delta: the gone-checkout skip branch"
  if cmp -s "${CASE_HOME}/gamma.env.orig" "${systemd_dir}/opencode-queue@gamma.env"; then
    : "gamma's skip must not rewrite its env file"
  else
    echo "  FAIL: gamma's skip must leave the env file untouched" >&2
    CASE_FAILED=1
  fi

  # The success-branch summary: re-rendered line + upgrade note + the
  # skipped count line — and, with bad=0, no failed count line. The
  # loose seed-root file never entered the counts (4 seeds, not 6).
  check_contains "${CASE_HOME}/out1.log" \
    "re-rendered the drain, rollup and respond units of 1 seeded repo(s): alpha" \
    "the success summary totals one ok seed"
  check_contains "${CASE_HOME}/out1.log" \
    "upgrade note — units re-rendered for the new binary; verify the drainer with: factory status" \
    "the upgrade note verifies the drainer"
  check_contains "${CASE_HOME}/out1.log" \
    "3 of 4 seeded repo(s) skipped re-render — see the queue: lines above" \
    "the skipped count line prints in the success branch"
  check_not_contains "${CASE_HOME}/out1.log" "of 4 seeded repo(s) failed to re-render" \
    "with bad=0 no failed count line prints (make parity)"
  check_not_contains "${CASE_HOME}/out1.log" "no seeded repo" \
    "neither the seeds==0 nor the ok==0 line prints in the success branch"
  check_contains "${CASE_HOME}/out1.log" \
    "1. git: factory's queue clones repos with git (git --version to check)" \
    "next steps stay guided, not auto-installed"

  finish_case
}

run_case "install-sh-os-arch-mapping" case_install_sh_os_arch_mapping
run_case "install-sh-checksum-pass" case_install_sh_checksum_pass
run_case "install-sh-checksum-mismatch-abort" case_install_sh_checksum_mismatch_abort
run_case "install-sh-upgrade-re-render" case_install_sh_upgrade_re_render

echo "shell tests: ${PASS_COUNT} passed, ${FAIL_COUNT} failed, ${SKIP_COUNT} skipped"
if [ "${FAIL_COUNT}" -gt 0 ]; then
  printf 'failed cases: %s\n' "${FAILED[@]}" >&2
  exit 1
fi
exit 0
