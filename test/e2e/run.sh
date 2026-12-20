#!/usr/bin/env bash
# run.sh — THE one command of the #771 e2e harness: prove `factory
# setup` end to end against the disposable repo mlhamel/factory-e2e.
#
#   test/e2e/run.sh                 # reset + legs + one summary line
#
# Legs, in order (details in README.md):
#   offline-guard    reset.sh's guard rails via stub gh, no credentials
#   credentials      test-App gate: one 0600-cached installation token
#                    is minted for the whole run and reused
#   build            resolve the factory binary (make build unless
#                    FACTORY_E2E_FACTORY_BIN is set)
#   reset            real reset.sh wipes the repo to its baseline
#   clone            harness clones the repo through a throwaway
#                    credential helper — the token never lands in a
#                    URL, argv or git config
#   fac-check-fresh  leg 1 — `setup --check` on the bare clone: exit 2,
#                    the scaffolds' absent rows + the #908 reconciler
#                    line, checkout untouched
#   fac-fresh        leg 2 — fresh setup: exit 0, `setup ready`, the 3
#                    scaffolds written locally, labels created remotely
#                    (#908: no push step exists any more)
#   fac-rerun        leg 3 — idempotent re-run: exit 0, `setup ready`
#   fac-check-clean  leg 4 — `setup --check`: exit 0, clean report,
#                    checkout untouched (scaffolds stay local dirt —
#                    #908: there is no push step to hand the files to)
#   neg-app-id       negative leg (a) — a bogus App id is a pair that
#                    cannot mint: setup stops classified (exit 2, "the
#                    recorded pair does not mint") and changes nothing
#
# Non-zero on the first failing leg; each leg's full output is kept
# under the run's /tmp/opencode work dir. The real-repo legs perform
# real GitHub traffic with the TEST App against the disposable repo —
# never with production credentials (README.md).

set -euo pipefail -o errtrace

# shellcheck source=lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
e2e_scrub_env

# One work dir for the whole run: key, token, wrapper, clone and
# per-leg logs live here.
e2e_ensure_work
export E2E_WORK # reset.sh re-ensures the token in its own process

RUN_CASE='?'
PASS=0
TOTAL=0

run_finish() {
  local rc=$?
  if [ "$rc" -ne 0 ]; then
    printf 'e2e: FAIL (run: %s)\n' "$RUN_CASE" >&2
  fi
  printf 'e2e: run: %s/%s legs passed\n' "$PASS" "$TOTAL"
}
trap run_finish EXIT

begin_leg() { # $1 = leg label
  TOTAL=$((TOTAL + 1))
  RUN_CASE=$1
  E2E_LEG="run:$1"
  mkdir -p "$E2E_WORK/legs"
}

# ------------------------------------------------------------- offline

# 1. reset.sh's guard rails, no credentials and no network.
begin_leg 'offline-guard'
(
  unset E2E_WORK # offline.sh picks its own scratch dir
  "$FACTORY_E2E_LIB_DIR/offline.sh"
) >"$E2E_WORK/legs/offline-guard.out" 2>&1
e2e_assert_file_contains "offline guard passed all cases" \
  "$E2E_WORK/legs/offline-guard.out" '4/4 cases passed'
e2e_info "offline reset guard: green"
PASS=$((PASS + 1))

# ------------------------------------------------------- credentials

# 2. credential gate. Missing credentials abort the run BEFORE any leg
# touches the repo — with the export instructions, never a half-run.
begin_leg 'credentials'
[ -n "${FACTORY_E2E_APP_ID:-}" ] ||
  e2e_die "no test-App id — export FACTORY_E2E_APP_ID=<the e2e test App's numeric id>
these FACTORY_E2E_* names exist ONLY for the e2e test App; never point them at production (README.md)"
if [ -z "${FACTORY_E2E_APP_KEY_FILE:-}" ] && [ -z "${FACTORY_E2E_APP_PRIVATE_KEY:-}" ]; then
  e2e_die "no test-App key — export FACTORY_E2E_APP_PRIVATE_KEY as the PEM text, or FACTORY_E2E_APP_KEY_FILE=/path/to/key (mode 600)
these FACTORY_E2E_* names exist ONLY for the e2e test App; never point them at production (README.md)"
fi
e2e_require_gh ||
  e2e_die "gh is not on PATH — the GitHub CLI (>= 2.103.0) is a factory prerequisite"
e2e_ensure_token # stages the key, writes the wrapper, mints once
e2e_info "test-App identity ready (one token mint, cached for the run)"
PASS=$((PASS + 1))

# 3. resolve the factory binary.
begin_leg 'build'
FACTORY_BIN=$(e2e_build_factory)
e2e_info "factory binary: $FACTORY_BIN"
PASS=$((PASS + 1))

# 4. real reset to a known baseline (repo-wide deletes, verified).
begin_leg 'reset'
set +e
"$FACTORY_E2E_LIB_DIR/reset.sh" >"$E2E_WORK/legs/reset.out" 2>&1
reset_rc=$?
set -e
e2e_assert_rc "real reset.sh exit" "$reset_rc" 0
reset_deletes=$(grep -c 'deleted ' "$E2E_WORK/legs/reset.out" || true)
e2e_info "repo reset to baseline ($reset_deletes deletes)"
PASS=$((PASS + 1))

# Git hygiene for every git call below: no prompts, no ambient
# credential store, no asking anything.
export GIT_TERMINAL_PROMPT=0
export GIT_ASKPASS=echo

# 5. harness clone.
begin_leg 'clone'
E2E_CLONE=$E2E_WORK/clone
E2E_CRED_HELPER=$E2E_WORK/cred-helper
e2e_write_credhelper "$E2E_CRED_HELPER" "$E2E_TOKEN_FILE"
git -c credential.helper= -c credential.helper="$E2E_CRED_HELPER" \
  clone "https://github.com/$FACTORY_E2E_REPO.git" "$E2E_CLONE" \
  >"$E2E_WORK/legs/clone.out" 2>&1
branch=$(e2e_default_branch)
e2e_info "clone ready (default branch: $branch)"
PASS=$((PASS + 1))

# run_factory: the environment factory sees. QUEUE_* is fully ours —
# the ambient ones were scrubbed at startup — so a stale drainer env
# can never leak into the run. GITHUB_APP_ID + GITHUB_APP_KEY_FILE
# are the exact pair the github-app stage resolves (the id from env
# first — appCredentialsResolve; the key the staged 0600 file whose
# name setup.go's appKeyPath reads); QUEUE_GH_APP_TOKEN points at the
# harness's token wrapper so every factory GitHub call mints from the
# TEST App.
run_factory() { # $@ = factory setup arguments
  local log=$E2E_WORK/legs/$RUN_CASE.out
  : >"$log"
  set +e
  # The QUEUE_* exports are scoped to this subshell on purpose: factory
  # must see the env for exactly this one invocation and nothing may
  # leak into the harness process between legs.
  (
    # shellcheck disable=SC2030
    export QUEUE_REPO="$FACTORY_E2E_REPO"
    # shellcheck disable=SC2030
    export QUEUE_REPO_DIR="$E2E_CLONE"
    # shellcheck disable=SC2030
    export QUEUE_SANDBOX=
    # shellcheck disable=SC2030
    export QUEUE_GH_APP_TOKEN="$E2E_WRAPPER"
    # shellcheck disable=SC2030
    export GITHUB_APP_ID="${FACTORY_E2E_APP_ID:-}"
    # shellcheck disable=SC2030
    export GITHUB_APP_KEY_FILE="$E2E_KEY_FILE"
    "$FACTORY_BIN" setup "$@"
  ) >"$log" 2>&1
  FACTORY_RC=$?
  set -e
  E2E_LOG=$log
}

# ---------------------------------------------------------- real legs

# 6. leg 1 — --check on the bare clone. The repo carries none of the
# scaffolds (#908: and no label-state files — setup distributes no
# per-repo label-state files at all), so the check must demand the full
# setup run, not claim readiness. The units row's state follows the
# host's UnitDir, so the action count is not pinned — the individually
# absent rows are this leg's proof.
begin_leg 'fac-check-fresh'
run_factory --check
e2e_assert_rc "check exit on a bare clone (2 = action required)" "$FACTORY_RC" 2
e2e_assert_file_contains "report header present" "$E2E_LOG" 'queue: setup report'
e2e_assert_file_contains "the github-app stage verified the pair" "$E2E_LOG" \
  'github-app: credentials verified'
e2e_assert_file_contains "labels reported absent (--check)" "$E2E_LOG" \
  'factory setup would create them (--check)'
e2e_assert_file_contains "tooling boundary reported absent (--check)" "$E2E_LOG" \
  'agents: absent — factory setup would add the tooling boundary to AGENTS.md (--check)'
e2e_assert_file_contains "issue template reported absent (--check)" "$E2E_LOG" \
  'template: absent — factory setup would create .github/ISSUE_TEMPLATE/agent-task.md (--check)'
e2e_assert_file_contains "config reported absent (--check)" "$E2E_LOG" \
  'config: absent (factory.toml) — factory setup would scaffold it (--check)'
e2e_assert_file_contains "the row is the #908 reconciler surface" "$E2E_LOG" \
  "label-state: reconciled by the drainer pass on $FACTORY_E2E_REPO — no per-repo files required"
e2e_assert_file_contains "migration would clear the stale workflow (#909)" "$E2E_LOG" \
  'label-state migration: would remove .github/workflows/label-state.yml — safe to commit: removal (--check)'
e2e_assert_file_contains "migration would clear the stale script (#909)" "$E2E_LOG" \
  'label-state migration: would remove opencode/bin/enforce-label-state — safe to commit: removal (--check)'
e2e_assert_no_file_contains "no push step exists any more (#908)" "$E2E_LOG" 'push:'
e2e_assert_eq "check wrote nothing to the clone" \
  "$(git -C "$E2E_CLONE" status --porcelain -uall | wc -l)" 0
e2e_info "fac-check-fresh: bare clone --check lists the absent rows, exit 2, checkout untouched"
PASS=$((PASS + 1))

# 7. leg 2 — fresh setup: the full pass, no push step any more (#908).
# Everything it does is local scaffolding, remote label creates and the
# #909 label-state migration deleting the repo's stale tracked pair, so
# the pass has nothing left to hand off and ends ready.
begin_leg 'fac-fresh'
run_factory
e2e_assert_rc "fresh setup exit (0 = nothing left to do)" "$FACTORY_RC" 0
e2e_assert_file_contains "report header present" "$E2E_LOG" 'queue: setup report'
e2e_assert_file_contains "the github-app stage verified the pair" "$E2E_LOG" \
  'github-app: credentials verified'
e2e_assert_file_contains "labels were created" "$E2E_LOG" '  labels: created'
e2e_assert_file_contains "the row is the #908 reconciler surface" "$E2E_LOG" \
  "label-state: reconciled by the drainer pass on $FACTORY_E2E_REPO — no per-repo files required"
e2e_assert_file_contains "no open actions — setup ready" "$E2E_LOG" 'queue: setup ready'
e2e_assert_no_file_contains "no push step exists any more (#908)" "$E2E_LOG" 'push:'
e2e_assert_file_contains "migration cleared the stale workflow (#909)" "$E2E_LOG" \
  'label-state migration: removed .github/workflows/label-state.yml — safe to commit: removal'
e2e_assert_file_contains "migration cleared the stale script (#909)" "$E2E_LOG" \
  'label-state migration: removed opencode/bin/enforce-label-state — safe to commit: removal'
e2e_assert_eq "clone dirt is the 3 scaffolds plus the 2 migrated deletions (#909)" \
  "$(git -C "$E2E_CLONE" status --porcelain -uall | wc -l)" 5
e2e_info "fac-fresh: exit 0 ready, scaffolds written locally, labels created remotely"
PASS=$((PASS + 1))

# 8. leg 3 — idempotent re-run: same input, everything in place, exit 0.
begin_leg 'fac-rerun'
run_factory
e2e_assert_rc "re-run setup exit" "$FACTORY_RC" 0
e2e_assert_file_contains "re-run reports ready" "$E2E_LOG" 'queue: setup ready'
e2e_assert_file_contains "the full label set is already present" "$E2E_LOG" \
  'labels: all 6 already present'
e2e_assert_file_contains "the row is the #908 reconciler surface" "$E2E_LOG" \
  "label-state: reconciled by the drainer pass on $FACTORY_E2E_REPO — no per-repo files required"
e2e_assert_no_file_contains "no push step exists any more (#908)" "$E2E_LOG" 'push:'
e2e_assert_no_file_contains "rerun: migration stays silent (idempotent #909)" "$E2E_LOG" \
  'label-state migration:'
e2e_info "fac-rerun: idempotent re-run, exit 0, setup ready"
PASS=$((PASS + 1))

# 9. leg 4 — --check on a settled repo: exit 0, clean report, and the
# checkout exactly untouched — the scaffolds from leg 2 stay uncommitted
# local dirt because there is no push step to hand them to (#908), and
# the 2 label-state deletions from leg 2's migration (#909) stay
# unstaged: check removes nothing, and both paths are already absent, so
# the migration stage stays silent (idempotent).
begin_leg 'fac-check-clean'
run_factory --check
e2e_assert_rc "clean check exit" "$FACTORY_RC" 0
e2e_assert_file_contains "clean check reports ready" "$E2E_LOG" 'queue: setup ready'
e2e_assert_file_contains "no remaining manual actions" "$E2E_LOG" 'queue: remaining manual actions: none'
e2e_assert_no_file_contains "no push step exists any more (#908)" "$E2E_LOG" 'push:'
e2e_assert_no_file_contains "check-clean: migration stays silent (idempotent #909)" "$E2E_LOG" \
  'label-state migration:'
e2e_assert_eq "check leaves the checkout untouched (3 scaffolds + 2 deletions stay dirt)" \
  "$(git -C "$E2E_CLONE" status --porcelain | wc -l)" 5
e2e_info "--check on a settled repo: exit 0, clean report, checkout untouched"
PASS=$((PASS + 1))

# 10. negative leg (a) — a bogus App id. The leg hands setup exactly
# the pair factory's github-app stage resolves (GITHUB_APP_ID + the
# staged key; the stage's wrapper probes see only that pair), and
# every wrapper mint goes through a fresh empty token-cache path, so
# no real cached token can ever be served and the bogus id's JWT is
# rejected. The harness FACTORY_E2E_* identity stays real — the
# preflight above keeps passing; only what factory resolves is bogus.
# The stage stops with its classified pair-die and nothing may change.
begin_leg 'neg-app-id'
before_labels=$(e2e_label_count)
set +e
(
  export FACTORY_E2E_TOKEN_CACHE="$E2E_WORK/legs/neg-app-id-token" # fresh: nothing can serve the real cached token
  # shellcheck disable=SC2031
  export GITHUB_APP_ID=999999999 # bogus: the pair factory resolves cannot mint
  # shellcheck disable=SC2031
  export GITHUB_APP_KEY_FILE="$E2E_KEY_FILE" # staged key: the stop is purely the unmintable id
  # QUEUE_* is subshell-scoped like run_factory above: the leg's env must
  # reach only this factory invocation, never the harness process.
  # shellcheck disable=SC2031
  export QUEUE_REPO="$FACTORY_E2E_REPO"
  # shellcheck disable=SC2031
  export QUEUE_REPO_DIR="$E2E_CLONE"
  # shellcheck disable=SC2031
  export QUEUE_SANDBOX=
  # shellcheck disable=SC2031
  export QUEUE_GH_APP_TOKEN="$E2E_WRAPPER"
  "$FACTORY_BIN" setup
) >"$E2E_WORK/legs/neg-app-id.out" 2>&1
FACTORY_RC=$?
set -e
E2E_LOG=$E2E_WORK/legs/neg-app-id.out
e2e_assert_rc "setup exit with a bogus App id (classified stop)" "$FACTORY_RC" 2
e2e_assert_file_contains "the stage pins the unmintable pair" "$E2E_LOG" \
  'github-app: the recorded pair does not mint'
e2e_assert_eq "no label was touched" "$(e2e_label_count)" "$before_labels"
e2e_info "negative leg (a): bogus App id stops classified (exit 2), nothing changed"
PASS=$((PASS + 1))
