# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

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
run_case "sync-images-dockerfile-change-rebuilds-at-pin" case_sync_images_dockerfile_change_rebuilds_at_pin
run_case "sync-images-base-dockerfile-change-rebuilds-at-pin" case_sync_images_base_dockerfile_change_rebuilds_at_pin
run_case "sync-images-never-built-converges" case_sync_images_never_built_converges
run_case "sync-images-legacy-stamp-drifts" case_sync_images_legacy_stamp_drifts
run_case "sync-images-helper-missing-falls-back" case_sync_images_helper_missing_falls_back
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
run_case "sync-queue-timer-interval-default-heals" case_sync_queue_timer_interval_default_heals
run_case "sync-queue-timer-interval-env-heals" case_sync_queue_timer_interval_env_heals
run_case "sync-queue-timer-interval-env-aligned" case_sync_queue_timer_interval_env_aligned
run_case "sync-queue-timer-interval-invalid-env-falls-back" case_sync_queue_timer_interval_invalid_env_falls_back
run_case "sync-queue-rollup-down" case_sync_queue_rollup_down
run_case "sync-queue-rollup-diverged" case_sync_queue_rollup_diverged
run_case "sync-queue-rollup-absent" case_sync_queue_rollup_absent
run_case "sync-queue-tokens-down" case_sync_queue_tokens_down
run_case "sync-queue-tokens-diverged" case_sync_queue_tokens_diverged
run_case "sync-queue-tokens-absent" case_sync_queue_tokens_absent
run_case "status-queue-active" case_status_queue_active
run_case "status-queue-absent" case_status_queue_absent
run_case "status-queue-skips" case_status_queue_skips
run_case "queue-list-graphql-timelines" case_queue_list_graphql_timelines
