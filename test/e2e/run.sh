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
#   fac-fresh        leg 1 — fresh setup: exit 2, exactly one action
#                    row (push), the 5 seeded files written locally
#   fac-check-stale  negative leg (b) — `setup --check` while the
#                    workflows are unpushed: exit 2, stale finding
#   push-seeds       harness commits + pushes the 5 seeded files
#                    (setup never pushes workflow files — GH006)
#   fac-rerun        leg 2 — idempotent re-run: exit 0, `setup ready`
#   fac-check-clean  leg 3 — `setup --check`: exit 0, clean report,
#                    checkout untouched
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

# 6. leg 1 — fresh setup: exit 2, exactly one action row (push),
# files written locally, nothing pushed.
begin_leg 'fac-fresh'
run_factory
e2e_assert_rc "fresh setup exit (2 = action required)" "$FACTORY_RC" 2
e2e_assert_file_contains "report header present" "$E2E_LOG" 'queue: setup report'
e2e_assert_file_contains "the github-app stage verified the pair" "$E2E_LOG" \
  'github-app: credentials verified'
e2e_assert_file_contains "labels were created" "$E2E_LOG" '  labels: created'
e2e_assert_file_contains "push row is the one action" "$E2E_LOG" \
  "  push: action required — written locally, not yet pushed to $FACTORY_E2E_REPO@$branch (.github/workflows/label-state.yml, opencode/bin/enforce-label-state)"
e2e_assert_file_contains "action tail lists the push fix" "$E2E_LOG" '  - push: '
e2e_assert_file_contains "action tail counts one" "$E2E_LOG" 'queue: setup action required (1)'
e2e_assert_eq "clone is dirty with exactly the five seed files" \
  "$(git -C "$E2E_CLONE" status --porcelain -uall | wc -l)" 5
e2e_info "fresh setup: exit 2 with the single push action, files written locally"
PASS=$((PASS + 1))

# 7. negative leg (b) — --check while the workflows are still unpushed:
# the report must flag the stale artifact, not claim readiness.
begin_leg 'fac-check-stale'
run_factory --check
e2e_assert_rc "check exit while the workflow is unpushed" "$FACTORY_RC" 2
e2e_assert_file_contains "check names the unpushed state" "$E2E_LOG" \
  "written locally, not yet pushed to $FACTORY_E2E_REPO@$branch"
e2e_info "negative leg (b): --check flags the stale workflow, exit 2"
PASS=$((PASS + 1))

# 8. the harness pushes what setup only writes (GH006).
begin_leg 'push-seeds'
# shellcheck disable=SC2086  # deliberate word split over the seeded-file list
for f in $FACTORY_E2E_SEEDED_FILES; do
  [ -s "$E2E_CLONE/$f" ] || e2e_fail "seed file missing/empty in the clone: $f"
done
git -C "$E2E_CLONE" add -A
git -C "$E2E_CLONE" -c user.name='factory-e2e-harness' -c user.email='e2e@factory.invalid' \
  commit -m 'factory setup: seed the e2e baseline' \
  >"$E2E_WORK/legs/push-seeds.out" 2>&1
git -C "$E2E_CLONE" -c credential.helper= -c credential.helper="$E2E_CRED_HELPER" \
  push origin "$branch" >>"$E2E_WORK/legs/push-seeds.out" 2>&1
e2e_assert_eq "remote $branch sha matches the pushed clone" \
  "$(e2e_branch_sha "$branch")" "$(git -C "$E2E_CLONE" rev-parse HEAD)"
e2e_info "five seed files pushed to $branch"
PASS=$((PASS + 1))

# 9. leg 2 — idempotent re-run: same input, exit 0, nothing to do.
begin_leg 'fac-rerun'
run_factory
e2e_assert_rc "re-run setup exit" "$FACTORY_RC" 0
e2e_assert_file_contains "re-run reports ready" "$E2E_LOG" 'queue: setup ready'
e2e_assert_file_contains "push row is verified on the re-run" "$E2E_LOG" '  push: ✓'
e2e_info "idempotent re-run: exit 0, setup ready"
PASS=$((PASS + 1))

# 10. leg 3 — --check on a settled repo: exit 0, clean report, and the
# checkout exactly untouched.
begin_leg 'fac-check-clean'
run_factory --check
e2e_assert_rc "clean check exit" "$FACTORY_RC" 0
e2e_assert_file_contains "clean check reports ready" "$E2E_LOG" 'queue: setup ready'
e2e_assert_file_contains "no remaining manual actions" "$E2E_LOG" 'queue: remaining manual actions: none'
e2e_assert_file_contains "push row is verified in --check" "$E2E_LOG" '  push: ✓'
e2e_assert_eq "check leaves the checkout untouched" \
  "$(git -C "$E2E_CLONE" status --porcelain | wc -l)" 0
e2e_info "--check on a settled repo: exit 0, clean report, checkout untouched"
PASS=$((PASS + 1))

# 11. negative leg (a) — a bogus App id. The leg hands setup exactly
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
