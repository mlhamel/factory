#!/usr/bin/env bash
# offline.sh — prove reset.sh's guard rails with no network and no
# credentials (#771). It drives test/e2e/reset.sh with a PATH-stubbed
# `gh` (test/e2e/stub-gh.sh): every invocation is logged, every
# destructive call is separately logged, and the stub's mutable state —
# labels and seeded files — is asserted unchanged wherever a case dies.
#
# Cases (each in a fresh stub state):
#   1. wrong full_name      — guard refuses, nothing destructive runs
#   2. empty full_name      — ditto (malformed identity)
#   3. happy path           — deletes exactly 1 non-default label and
#                             all 5 seeded files, keeps 2 defaults
#                             (incl. the multi-word "good first issue"),
#                             verifies, exits 0
#   4. unsafe label name    — a label with a space aborts BEFORE any
#                             delete pass (validate-all-then-delete)
#
# Standalone executable and a run.sh leg: exits non-zero on the first
# failing case, prints `e2e: offline: <pass>/<total> cases passed`.

set -euo pipefail -o errtrace

# shellcheck source=lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
e2e_scrub_env

# Per-run scratch under the harness root: stub binary, per-case stub
# states and logs. The run leaves them in place for diagnosis (a CI
# box is discarded whole) — e2e_mktemp_workdir makes the root first if
# the host lacks it (#790).
E2E_WORK=$(e2e_mktemp_workdir factory-e2e-offline-XXXXXX)
chmod 700 "$E2E_WORK"

OFFLINE_CASE='?'
PASS=0
TOTAL=0

offline_finish() {
  local rc=$?
  if [ "$rc" -ne 0 ]; then
    printf 'e2e: FAIL (offline: %s)\n' "$OFFLINE_CASE" >&2
  fi
  printf 'e2e: offline: %s/%s cases passed\n' "$PASS" "$TOTAL"
}
trap offline_finish EXIT

# Install the stub `gh` once; every case points env at its own state dir.
STUB_BIN=$E2E_WORK/stub-bin
mkdir -p "$STUB_BIN"
cp "$FACTORY_E2E_LIB_DIR/stub-gh.sh" "$STUB_BIN/gh"
chmod 700 "$STUB_BIN/gh"

begin_case() { # $1 = case label
  TOTAL=$((TOTAL + 1))
  OFFLINE_CASE=$1
  E2E_LEG="offline:$1"
  mkdir -p "$E2E_WORK/$1"
}

# Populate the stub state dir: $2 full_name, $3 default_branch,
# $4 label names (newline list), $5 files ("path sha" lines).
stub_state() {
  local dir=$E2E_WORK/$1
  printf '%s' "$2" >"$dir/full_name"
  printf '%s' "$3" >"$dir/default_branch"
  printf '%s' "$4" >"$dir/labels"
  printf '%s' "$5" >"$dir/files"
  : >"$dir/log"
  : >"$dir/dlog"
  STUB_DIR=$dir
}

# Run reset.sh with the stub `gh` first on PATH and the case's state,
# capturing both streams. Failing reset is data, not a script failure —
# the caller reads the status.
run_reset() {
  (
    export PATH="$STUB_BIN:$PATH"
    export FACTORY_E2E_RESET_OFFLINE=1
    export E2E_STUB_STATE="$STUB_DIR"
    export E2E_STUB_LOG="$STUB_DIR/log"
    export E2E_STUB_DELETE_LOG="$STUB_DIR/dlog"
    "$FACTORY_E2E_LIB_DIR/reset.sh"
  ) >"$STUB_DIR/out.log" 2>&1
}

destructive_calls() { # prints how many DELETE lines the stub logged
  grep -c . "$STUB_DIR/dlog" || true
}

reset_status() { # resets the case: run + capture status
  local status
  set +e
  run_reset
  status=$?
  set -e
  printf '%s' "$status"
}

# ---- case 1: guard refuses a repo that lies about its identity ------
case_guard_wrong() {
  begin_case 'guard-wrong-full_name'
  # State a destructive script WOULD have wiped: proof the guard fires
  # before anything touches the repo.
  stub_state "$OFFLINE_CASE" mlhamel/factory main \
    'bug
good first issue
agent-ready
' \
    'AGENTS.md sha-agents-1
'
  status=$(reset_status)
  e2e_assert_eq "reset.sh exit on wrong full_name" "$status" 1
  e2e_assert_eq "destructive calls on wrong full_name" "$(destructive_calls)" 0
  e2e_assert_eq "stub calls before the guard aborts" "$(grep -c . "$STUB_DIR/log" || true)" 1
  e2e_assert_eq "labels untouched" "$(cat "$STUB_DIR/labels")" "$(printf 'bug\ngood first issue\nagent-ready\n')"
  e2e_assert_eq "files untouched" "$(cat "$STUB_DIR/files")" 'AGENTS.md sha-agents-1'
  grep -qF 'refusing' "$STUB_DIR/out.log" || e2e_fail "reset output never explains the refusal"
}

# ---- case 2: guard refuses an empty/malformed identity ---------------
case_guard_empty() {
  begin_case 'guard-empty-full_name'
  stub_state "$OFFLINE_CASE" '' main \
    'agent-ready
' \
    'factory.toml sha-toml-1
'
  status=$(reset_status)
  e2e_assert_eq "reset.sh exit on empty full_name" "$status" 1
  e2e_assert_eq "destructive calls on empty full_name" "$(destructive_calls)" 0
  e2e_assert_eq "labels untouched" "$(cat "$STUB_DIR/labels")" 'agent-ready'
  e2e_assert_eq "files untouched" "$(cat "$STUB_DIR/files")" 'factory.toml sha-toml-1'
}

# ---- case 3: happy reset — exact destructive set, defaults kept ------
case_reset_happy() {
  begin_case 'reset-happy'
  # Two defaults (one multi-word — the exact-match trap) plus the one
  # seeded label; all five seeded files present.
  stub_state "$OFFLINE_CASE" mlhamel/factory-e2e main \
    'bug
good first issue
agent-ready
' \
    'AGENTS.md sha-agents-1
factory.toml sha-toml-1
.github/ISSUE_TEMPLATE/agent-task.md sha-template-1
.github/workflows/label-state.yml sha-workflow-1
opencode/bin/enforce-label-state sha-enforce-1
'
  status=$(reset_status)
  e2e_assert_eq "reset.sh exits 0 on a clean reset" "$status" 0
  e2e_assert_eq "1 label DELETE + 5 contents DELETEs" "$(destructive_calls)" 6
  e2e_assert_eq "only one label DELETE" "$(grep -c 'repos/mlhamel/factory-e2e/labels/' "$STUB_DIR/dlog" || true)" 1
  grep -qF 'labels/agent-ready' "$STUB_DIR/dlog" || e2e_fail "the label DELETE is not agent-ready"
  if grep -qE 'labels/(bug|good first issue)$' "$STUB_DIR/dlog"; then
    e2e_fail "a default label was deleted: $(cat "$STUB_DIR/dlog")"
  fi
  e2e_assert_eq "all five seeded files deleted" "$(grep -c 'contents/' "$STUB_DIR/dlog" || true)" 5
  if [ "$(grep -c 'branch=main' "$STUB_DIR/dlog" || true)" -lt 5 ]; then
    e2e_fail "contents DELETEs must carry the default branch: $(cat "$STUB_DIR/dlog")"
  fi
  e2e_assert_eq "defaults survive, seeded label gone" "$(cat "$STUB_DIR/labels")" "$(printf 'bug\ngood first issue\n')"
  e2e_assert_eq "seeded files all gone" "$(cat "$STUB_DIR/files")" ""
  grep -qF 'deleted 1 non-default label(s)' "$STUB_DIR/out.log" || e2e_fail "reset never reports the label count"
  grep -qF 'verified back to baseline' "$STUB_DIR/out.log" || e2e_fail "reset never verifies"
}

# ---- case 4: unsafe label name aborts before any delete --------------
case_guard_unsafe_label() {
  begin_case 'guard-unsafe-label'
  stub_state "$OFFLINE_CASE" mlhamel/factory-e2e main \
    'bug
agent ready
agent-ready
' \
    'AGENTS.md sha-agents-1
'
  status=$(reset_status)
  e2e_assert_eq "reset.sh exit on an unsafe label name" "$status" 1
  e2e_assert_eq "nothing deleted before validation completes" "$(destructive_calls)" 0
  e2e_assert_eq "labels untouched" "$(cat "$STUB_DIR/labels")" "$(printf 'bug\nagent ready\nagent-ready\n')"
  e2e_assert_eq "files untouched" "$(cat "$STUB_DIR/files")" 'AGENTS.md sha-agents-1'
  grep -qF 'not URL-safe' "$STUB_DIR/out.log" || e2e_fail "reset output never names the unsafe label rule"
  # agent-ready is URL-safe and would be first in the delete pass —
  # its survival proves validation happens for ALL labels up front.
  grep -qF 'agent-ready' "$STUB_DIR/labels" || e2e_fail "agent-ready should not have been deleted yet"
}

case_guard_wrong
PASS=$((PASS + 1))
case_reset_happy
PASS=$((PASS + 1))
case_guard_empty
PASS=$((PASS + 1))
case_guard_unsafe_label
PASS=$((PASS + 1))

printf 'e2e: offline: all %s cases green\n' "$TOTAL"
