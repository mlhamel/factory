#!/usr/bin/env bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# Case sources resolve at runtime (cases/ order = execution order,
# copied into the snapshot; shellcheck cannot follow them).
# shellcheck disable=SC1091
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
# exec a byte-identical snapshot first — a mktemp directory holding a copy
# of run.sh AND of the sourced cases/ — so bash never parses shifting bytes
# (issue #175: a mid-run edit of run.sh used to truncate the run to exit 0
# with no aggregate line; the snapshot covers the cases/ files the same way,
# issue #848). RUN_SH_SCRIPT carries the original path for ROOT below. Only
# the exec-ed snapshot removes itself on exit: the parent exports its path
# as RUN_SH_SNAPSHOT_PATH and $0 must match it byte-for-byte — any inherited
# RUN_SH_SNAPSHOT=1 without that match re-snapshots instead (issue #79).
# Case subshells replace the EXIT trap in new_case, and stray fires
# elsewhere only unlink the copy bash is already reading through an open fd.
if [ -n "${RUN_SH_SNAPSHOT:-}" ] &&
   [ -n "${RUN_SH_SNAPSHOT_PATH:-}" ] &&
   [ "$0" = "${RUN_SH_SNAPSHOT_PATH}" ]; then
  trap 'rm -rf -- "$(dirname -- "$0")"' EXIT
else
  run_sh_self="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)/$(basename -- "${BASH_SOURCE[0]}")"
  run_sh_snapdir="${TMPDIR:-/tmp}/opencode/run-sh"
  mkdir -p "${run_sh_snapdir}"
  run_sh_snap="$(mktemp -d "${run_sh_snapdir}/run-sh.XXXXXX")"
  cp -- "${run_sh_self}" "${run_sh_snap}/run.sh" ||
    { echo "snapshot: could not copy run.sh" >&2; exit 1; }
  cp -R -- "$(dirname -- "${run_sh_self}")/cases" "${run_sh_snap}/cases" ||
    { echo "snapshot: could not copy cases/" >&2; exit 1; }
  export RUN_SH_SNAPSHOT=1 RUN_SH_SCRIPT="${run_sh_self}" \
    RUN_SH_SNAPSHOT_PATH="${run_sh_snap}/run.sh"
  exec bash "${run_sh_snap}/run.sh" "$@"
fi

# The case sections live in test/shell/cases/<nn>-<subject>.sh, one file per
# subject banner (issue #848); the runner sources them in file-number order
# at the bottom, and sourcing order is execution order.

run_sh_script="${RUN_SH_SCRIPT:-${BASH_SOURCE[0]}}"
ROOT="$(cd "$(dirname "${run_sh_script}")/../.." && pwd)"
FILTER="${1:-}"
OPENCODE_PIN="$(. "${ROOT}/versions.env" >/dev/null 2>&1; printf '%s' "${OPENCODE_VERSION:-unknown}")"
# shellcheck disable=SC2034
GO_PIN="$(. "${ROOT}/versions.env" >/dev/null 2>&1; printf '%s' "${GO_VERSION:-unknown}")"
DIRECTOR_PIN="$(. "${ROOT}/versions.env" >/dev/null 2>&1; printf '%s' "${DIRECTOR_VERSION:-unknown}")"
CANVAS_PIN="$(. "${ROOT}/versions.env" >/dev/null 2>&1; printf '%s' "${AGENT_CANVAS_VERSION:-unknown}")"
# The image stamp payload ("<pin> <content-hash>", #1023) is seeded and
# asserted with the same helper sync.sh and docker/build.sh source —
# fixtures computed from the implementation cannot drift from it.
# shellcheck source=docker/image-hash.sh
. "${ROOT}/docker/image-hash.sh"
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
    QUEUE_REPO_DIR QUEUE_PROVIDER QUEUE_SANDBOX QUEUE_TIMEOUT_SECONDS DIRECTOR_CLEANUP_LEGACY TITLE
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
  # Deterministic file modes regardless of the host umask: fixtures
  # created by redirection (a 644 stand-in) and mode assertions inherit
  # the ambient umask otherwise.
  umask 022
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
  *raw.githubusercontent.com/colinsurprenant/director/main/install.sh*)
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
# case starts with images that match the pin — pin AND content (#1023) —
# and only the component the case deliberately drifts reports drift.
image_stamp_line() { # <dockerfile-rel> — the stamp line a layer carries
                     # when it sits at the pin with current content
  printf '%s\n' "${OPENCODE_PIN} $(image_input_hash "${ROOT}" "$1")"
}

seed_image_stamps() {
  local stamp_dir="${HOME}/.local/share/factory/docker"
  mkdir -p "${stamp_dir}"
  image_stamp_line docker/base.Dockerfile > "${stamp_dir}/base.stamp"
  image_stamp_line docker/projects/factory.Dockerfile > "${stamp_dir}/factory.stamp"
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
# same four substitutions the installer applies — @FACTORY_ROOT@
# replaced by the repo root, @SELF_BIN@ by the binary the unit runs
# (issue #255: the installing binary; the default here is
# ~/.local/bin/factory, where make install puts it; the first
# argument overrides for per-binary installs like build/factory),
# @STATE_ROOT@ by the per-repo state root, the rollup log's append
# target, and @INTERVAL_MIN@ by the instance's drain-pass cadence —
# the drain timer template carries it three times (a comment, its
# OnBootSec and its OnCalendar lines); the second argument sets it,
# defaulting to the cadence an install with no QUEUE_TIMER_INTERVAL
# knob yet resolves to — the repo factory.toml's timer_interval when
# the repo sets one, the built-in 1 otherwise (queue_default_interval
# below) — and the instance env file carries the
# QUEUE_REPO_DIR knob that the root came from. The slug is
# arbitrary — sync and status derive it from the staged unit's own
# name. SKIP_ROLLUP_UNITS=1 stages the pre-rollup history (#385): a
# pair-only install with no rollup units on disk.
# queue_default_interval prints the drain-pass cadence an install
# renders into the drain timer when the instance env file does not
# carry a QUEUE_TIMER_INTERVAL knob: the timer_interval key of the
# repo's factory.toml when it sets one, else the built-in 1 — the
# same file-vs-built-in order queue_interval_minutes applies once its
# env knob is out of the picture, legal-minute validation included
# (1-30 and dividing 60). Cases exercising the env path stage
# explicit intervals instead of leaning on this default, so the env
# knob's resolution stays pinned by those cases, not by the repo's
# own factory.toml.
queue_default_interval() {
  local raw=""
  raw="$(grep -m1 -E '^timer_interval[[:space:]]*=[[:space:]]*"?[0-9]+' "${ROOT}/factory.toml" 2>/dev/null | sed -E 's|^timer_interval[[:space:]]*=[[:space:]]*"?([0-9]+)"?.*$|\1|' || true)"
  case "${raw}" in
    ''|*[!0-9]*)
      printf '1\n'
      return 0
      ;;
    *)
      # Force base 10 so an 08-style leading zero is minutes, not octal
      # (queue_interval_minutes folds the same way).
      raw=$((10#${raw}))
      ;;
  esac
  if [ "${raw}" -ge 1 ] && [ "${raw}" -le 30 ] && [ $((60 % raw)) -eq 0 ]; then
    printf '%s\n' "${raw}"
  else
    printf '1\n'
  fi
}

QUEUE_SLUG="mlhamel--factory"

install_queue_units() {
  local self="${1:-${HOME}/.local/bin/factory}"
  local interval="${2:-}"
  if [ -z "${interval}" ]; then
    interval="$(queue_default_interval)"
  fi
  local dir="${CASE_HOME}/.config/systemd/user"
  mkdir -p "${dir}"
  sed -e "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" -e "s|@SELF_BIN@|${self//&/\\&}|g" "${ROOT}/internal/queue/setup/templates/opencode-queue@.service" > "${dir}/opencode-queue@${QUEUE_SLUG}.service"
  sed -e "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" -e "s|@SELF_BIN@|${self//&/\\&}|g" -e "s|@INTERVAL_MIN@|${interval//&/\\&}|g" "${ROOT}/internal/queue/setup/templates/opencode-queue@.timer" > "${dir}/opencode-queue@${QUEUE_SLUG}.timer"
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
  sed -e "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" -e "s|@SELF_BIN@|${self//&/\\&}|g" -e "s|@STATE_ROOT@|${state//&/\\&}|g" "${ROOT}/internal/queue/setup/templates/opencode-queue-rollup@.service" > "${dir}/opencode-queue-rollup@${QUEUE_SLUG}.service"
  sed "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" "${ROOT}/internal/queue/setup/templates/opencode-queue-rollup@.timer" > "${dir}/opencode-queue-rollup@${QUEUE_SLUG}.timer"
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


# --- cross-subject helpers (hoisted from case sections, issue #848) ---------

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

# Host App files the way the human sets them up: a throwaway RSA key at
# mode 600 + a conf with a numeric App ID. No env vars are set — the
# helper must resolve both from these files.
install_host_app_files() {
  mkdir -p "${CASE_HOME}/.config/openhands"
  openssl genrsa -out "${CASE_HOME}/.config/openhands/github-app.pem" 2048 2>/dev/null
  chmod 600 "${CASE_HOME}/.config/openhands/github-app.pem"
  printf 'GITHUB_APP_ID=123456\n' > "${CASE_HOME}/.config/openhands/github-app.conf"
}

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
# The payload runsc answers like the real binary on the --version flag
# (`runsc version release-<ver>` plus a spec line; any other argv —
# the positional `version` included — exits 128 with empty stdout,
# per #973); the shim is a token file. Bail out as skipped when the
# host tar cannot emit bzip2.
gvisor_fixture() {
  local ver="${1:-20261207.3}"
  local payload="${CASE_HOME}/fixture/payload"
  GVISOR_TEST_TARBALL="${CASE_HOME}/fixture/gvisor.tar.bz2"
  mkdir -p "${payload}"
  cat > "${payload}/runsc" <<GVRUNSC
#!/bin/sh
# #973: the fixture runsc keeps the real binary's argv contract —
# --version reports the release lines, every other argument — the
# positional \`version\` included — exits 128 with empty stdout.
if [ "\$1" = "--version" ]; then
  echo "runsc version release-${ver}"
  echo "spec: 1.2.1"
  exit 0
fi
echo "usage: runsc [flags]" >&2
exit 128
GVRUNSC
  chmod 0755 "${payload}/runsc"
  printf 'runsc-shim-token\n' > "${payload}/containerd-shim-runsc-v1"
  # The pinned release also ships a gvisor-bin/ directory of companion
  # binaries next to runsc; runsc cannot start containers without it
  # (the 2026-12-10 incident: an installer that dropped the dir left
  # `runsc --version` healthy while every sandboxed container 127'd). The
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
  # shellcheck disable=SC2034
  GV_TEST_VER="${ver}"
  # shellcheck disable=SC2034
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

# --- case files: sourced in census order; sourcing order = execution order ---

CASES_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/cases" && pwd)"
source "${CASES_DIR}/01-setup-ollama.sh"
source "${CASES_DIR}/02-setup-ollama-on-darwin.sh"
source "${CASES_DIR}/03-setup.sh"
source "${CASES_DIR}/04-setup-skip-guards.sh"
source "${CASES_DIR}/05-setup-git-hooks-prek-provisioning-wiring.sh"
source "${CASES_DIR}/06-setup-packages-step-on-darwin.sh"
source "${CASES_DIR}/07-go-install-setup-go-step.sh"
source "${CASES_DIR}/08-setup-director.sh"
source "${CASES_DIR}/09-setup-director-on-darwin.sh"
source "${CASES_DIR}/10-bin-oc-tokens.sh"
source "${CASES_DIR}/11-bin-oh-fix.sh"
source "${CASES_DIR}/12-openhands-openhands.sh"
source "${CASES_DIR}/13-banner.sh"
source "${CASES_DIR}/14-cmd-factory-go-sign-e2e.sh"
source "${CASES_DIR}/15-sync-cases-sync-make-sync.sh"
source "${CASES_DIR}/16-status.sh"
source "${CASES_DIR}/17-status-wsl2-posture-row.sh"
source "${CASES_DIR}/18-opencode-web.sh"
source "${CASES_DIR}/19-sync-web-ui.sh"
source "${CASES_DIR}/20-opencode-gh-app-host-helper-fallback.sh"
source "${CASES_DIR}/21-repo-hygiene-tracked-scripts-keep-their-executable-bit.sh"
source "${CASES_DIR}/22-test-e2e-scratch-root.sh"
source "${CASES_DIR}/23-test-e2e-wsl2-gates.sh"
source "${CASES_DIR}/24-test-e2e-wsl2-checkpoint-content.sh"
source "${CASES_DIR}/25-suite-header-self-snapshot-exec-issue-175.sh"
source "${CASES_DIR}/26-queue-drift-as-seen-by-sync-and-status.sh"
source "${CASES_DIR}/27-sync-gvisor-sync-s-check-gvisor-fix-gvisor-routing.sh"
source "${CASES_DIR}/28-queue-list-batched-graphql-timelines-447-500.sh"
source "${CASES_DIR}/29-docker-session-run-dry-run-mints-no-real-token.sh"
source "${CASES_DIR}/30-613-the-docker-mode-drainer-hands-the-script-its-own-stamp-and.sh"
source "${CASES_DIR}/31-docker-session-run-queue-docker-runtime-passthrough.sh"
source "${CASES_DIR}/32-egress-allow-list-as-config-defaults-live-in.sh"
source "${CASES_DIR}/33-docker-egress-fence-per-session-internal-net-allow-list.sh"
source "${CASES_DIR}/34-docker-build-make-docker-build-builds-the-session-images.sh"
source "${CASES_DIR}/35-setup-wsl2.sh"
source "${CASES_DIR}/36-opencode-bin-lint-renames-rename-residue-lint-issue-178.sh"
source "${CASES_DIR}/37-opencode-bin-lint-dockerfiles-dockerfile-hadolint-issue-594.sh"
source "${CASES_DIR}/38-opencode-bin-lint-workflows-actions-config-zizmor-issue-595.sh"
source "${CASES_DIR}/39-docker-gvisor.sh"
source "${CASES_DIR}/40-opencode-bin-lint-blockquotes-markdown-blockquote-continuation.sh"
source "${CASES_DIR}/41-opencode-bin-lint-hooks-prek-hooks-lint-issue-780.sh"
source "${CASES_DIR}/43-scripts-release-build.sh"
source "${CASES_DIR}/44-install.sh"
source "${CASES_DIR}/45-docker-provider-fence-issue-860.sh"
source "${CASES_DIR}/46-github-app-stage.sh"
source "${CASES_DIR}/47-docker-session-run-wip-salvage-teardown-issue-918.sh"
source "${CASES_DIR}/47-opencode-gh-app-shim-migration.sh"
source "${CASES_DIR}/48-docker-session-run-config-derivation-issue-945.sh"
source "${CASES_DIR}/49-docker-second-velocity-runtime-cargo-home-issue-1001.sh"
source "${CASES_DIR}/49-github-app-manifest-flow.sh"
source "${CASES_DIR}/50-demo-tape-guard-issue-1026.sh"
source "${CASES_DIR}/51-team-subissue-stub-boundary-issue-1133.sh"
source "${CASES_DIR}/52-opencode-bin-lint-secrets-gitleaks-issue-1166.sh"
source "${CASES_DIR}/53-opencode-bin-lint-docs-sync-issue-1173.sh"

echo "shell tests: ${PASS_COUNT} passed, ${FAIL_COUNT} failed, ${SKIP_COUNT} skipped"
if [ "${FAIL_COUNT}" -gt 0 ]; then
  printf 'failed cases: %s\n' "${FAILED[@]}" >&2
  exit 1
fi
exit 0
