# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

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
