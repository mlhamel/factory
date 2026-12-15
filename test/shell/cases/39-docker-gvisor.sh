# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- docker/gvisor.sh --------------------------------------------------------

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
