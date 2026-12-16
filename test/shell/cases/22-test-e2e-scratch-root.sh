# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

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
