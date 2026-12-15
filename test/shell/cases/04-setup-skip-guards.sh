# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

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
