# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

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
