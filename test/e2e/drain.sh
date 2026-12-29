#!/usr/bin/env bash
# drain.sh — full-drain e2e leg (#773): file a trivial `agent-ready` issue
# in the disposable repo and let the REAL drainer claim it, run the session
# in a gVisor sandbox on the pulled GHCR base image, and open the PR — the
# #724 manual verification, automated.
#
# Standalone leg (ordinary e2e runs — run.sh — never need docker/GHCR/ollama;
# runsc and ollama installs belong to the workflow, not to this script).
#
# Flow:
#   1. credentials: same FACTORY_E2E_* gate as run.sh, token mint via lib.sh
#   2. reset.sh — the disposable repo back to baseline (#771)
#   3. baseline tidy: create `agent-ready` if missing, close stray open issues
#   4. clone (credhelper clone, run.sh shape) + scaffold copy
#   5. pull the GHCR base image at the versions.env pin and retag it to the
#      local-only tag the sandbox preflight hard-checks (#719: fail fast when
#      the pull fails, with the documented reason)
#   6. file the `agent-ready` e2e issue, set the tidy EXIT trap
#   7. drain: `factory run` with QUEUE_SANDBOX=gvisor (stall detection on,
#      #760)
#   8. assert: an open PR whose body contains `Closes #<n>` and whose files
#      include e2e-ok.txt
#   9. tidy on exit: close the issue if still open, drop an orphaned
#      `agent-working` label (the drain never merges, so "Closes #<n>" only
#      closes on a human merge — the disposable repo starts each drain clean
#      instead of accumulating half-claimed issues)
#
# The PR itself is left open (the drain's tidy contract does not reap PRs;
# #773) — reset.sh does not delete them either.

set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "$here/lib.sh"
e2e_scrub_env

E2E_LEG="drain"

e2e_require_gh || e2e_die "drain: gh is not on PATH — this leg drives mlhamel/factory-e2e through gh (README 'Requirements')"
command -v docker >/dev/null 2>&1 || e2e_die "drain: docker is not on PATH — this leg runs the session under dockerd (install runsc first: sudo docker/gvisor.sh, #772)"
if [ "${FACTORY_E2E_RESET_OFFLINE:-}" = "1" ]; then
  e2e_die "drain: FACTORY_E2E_RESET_OFFLINE=1 makes no sense for the full-drain leg — it files real issues and runs real sessions"
fi

# Credential gate, run.sh shape: missing credentials abort BEFORE any leg
# touches the repo.
[ -n "${FACTORY_E2E_APP_ID:-}" ] ||
  e2e_die "no test-App id — export FACTORY_E2E_APP_ID=<the e2e test App's numeric id>
these FACTORY_E2E_* names exist ONLY for the e2e test App; never point them at production (README.md)"
if [ -z "${FACTORY_E2E_APP_KEY_FILE:-}" ] && [ -z "${FACTORY_E2E_APP_PRIVATE_KEY:-}" ]; then
  e2e_die "no test-App key — export FACTORY_E2E_APP_PRIVATE_KEY as the PEM text, or FACTORY_E2E_APP_KEY_FILE
as the path to one; these FACTORY_E2E_* names exist ONLY for the e2e test App (README.md)"
fi

e2e_ensure_work
export E2E_WORK
e2e_ensure_token
FACTORY_BIN=$(e2e_build_factory)
e2e_info "factory binary: $FACTORY_BIN"

# Git hygiene for every git call below (run.sh shape).
export GIT_TERMINAL_PROMPT=0
export GIT_ASKPASS=echo

# lib.sh scrubbed the ambient identity to keep it out of the harness's own
# gh calls (e2e_gh uses the pre-minted E2E_TOKEN_FILE). Re-export the
# explicit names AFTER that: the clone's gh-app-token (the host-side mint at
# docker/session-run.sh:235) and session-run.sh itself read exactly these.
export GITHUB_APP_ID="$FACTORY_E2E_APP_ID"
export GITHUB_APP_KEY_FILE="$FACTORY_E2E_APP_KEY_FILE"

# ------------------------------------------------------------- reset

e2e_info "resetting $FACTORY_E2E_REPO to baseline (reset.sh, #771)"
set +e
"$FACTORY_E2E_LIB_DIR/reset.sh"
RC=$?
set -e
[ "$RC" -eq 0 ] || e2e_fail "reset.sh exited $RC before the drain could start"

# ----------------------------------------------------- baseline tidy

# reset.sh deleted every non-default label (agent-ready included); the drain
# needs at least the ready label to file against. Recreate it only when
# missing.
label_names="$(e2e_label_names)"
if ! grep -Fxq 'agent-ready' <<<"$label_names"; then
  e2e_gh api -X POST "repos/$FACTORY_E2E_REPO/labels" \
    -f name='agent-ready' -f color='1d76db' \
    -f description='ready for the e2e drain leg to claim' >/dev/null
  e2e_info "recreated the agent-ready label"
fi

# Stray open issues would race the claim: one of them might be agent-ready.
for n in $(e2e_gh api "repos/$FACTORY_E2E_REPO/issues?state=open" --jq '.[] | select(.pull_request == null) | .number'); do
  e2e_gh api -X PATCH "repos/$FACTORY_E2E_REPO/issues/$n" \
    -f state='closed' -f state_reason='not_planned' >/dev/null
  e2e_info "tidy: closed stray open issue #$n"
done

# -------------------------------------------------------- clone+build

CLONE="$E2E_WORK/clone"
E2E_CRED_HELPER="$E2E_WORK/cred-helper"
e2e_write_credhelper "$E2E_CRED_HELPER" "$E2E_TOKEN_FILE"
git -c credential.helper= -c credential.helper="$E2E_CRED_HELPER" \
  clone "https://github.com/$FACTORY_E2E_REPO.git" "$CLONE" \
  >"$E2E_WORK/clone.out" 2>&1 ||
  e2e_die "clone of $FACTORY_E2E_REPO failed (see $E2E_WORK/clone.out)"
branch=$(e2e_default_branch)
e2e_info "clone ready (default branch: $branch)"

# The scaffold the session needs at QUEUE_REPO_DIR (untracked in the clone —
# never pushed; since #908 the #771 setup legs assert a three-file local
# dirt count, so the drain keeps its additions out of git status):
#   docker/session-run.sh + egress-proxy.py + egress-allow-hosts.txt — the
#     session script and its fence (fence is the default network mode)
#   versions.env — sandboxImagePin reads the versions.env beside the script
#   opencode/opencode.json + agent_sssm_instructions.md — the model/provider
#     config (copied verbatim; the local ollama daemon holds the cloud key)
#   opencode/bin/gh-app-token — the session mint (session-run.sh, salvage_push)
ROOT="$FACTORY_E2E_REPO_ROOT"
for f in docker/session-run.sh docker/egress-proxy.py docker/egress-allow-hosts.txt \
  versions.env opencode/opencode.json opencode/agent_sssm_instructions.md \
  opencode/bin/gh-app-token; do
  mkdir -p "$CLONE/$(dirname "$f")"
  cp -p "$ROOT/$f" "$CLONE/$f"
done
e2e_info "scaffold copied (7 files, untracked in the clone)"

# ----------------------------------------------------- image pull+retag

# The pin is exactly what the preflight resolves (versionsEnvOpenCodeRe over
# the versions.env beside the session script — the clone's copy). The sed
# script is single-quoted on purpose: it matches the literal
# ${OPENCODE_VERSION:-...} line, nothing expands here.
# shellcheck disable=SC2016
pin="$(sed -n 's/.*\${OPENCODE_VERSION:-\([^}"]*\)}.*/\1/p' "$CLONE/versions.env" | head -n1)"
[ -n "$pin" ] || e2e_die "no \${OPENCODE_VERSION:-x.y.z} default in $CLONE/versions.env (mirror of versionsEnvOpenCodeRe failed)"
e2e_info "image pin: $pin"

IMAGE="ghcr.io/mlhamel/factory-base:$pin"
# #719 the image must be pullable from the CI context: fail with the reason
# when it is not, instead of a half-sourced session minutes later.
set +e
docker pull "$IMAGE"
RC=$?
set -e
[ "$RC" -eq 0 ] ||
  e2e_die "docker pull $IMAGE failed (rc=$RC) — the GHCR base image (#719) must be public or pullable before this leg can run; the per-pass preflight self-pulls this tag"

# The sandbox preflight hard-checks the LOCAL layer tag (fix text: "run make
# docker-build… the local layer tag is not in any registry") — retag the
# pulled image so the check inspects the very object the session runs.
docker tag "$IMAGE" "factory-queue-base:$pin"
e2e_info "image ready: $IMAGE (also tagged factory-queue-base:$pin)"

# ------------------------------------------------------------- issue

stamp="$(date +%Y%m%d-%H%M%S)"
payload="$E2E_WORK/issue.json"
# single-quoted with '"$stamp"' on purpose: the JSON keeps its literal
# backticks (the issue body quotes them), nothing else expands here.
# shellcheck disable=SC2016
printf '%s' '{"title": "e2e drain '"$stamp"' (full-drain leg, mlhamel/factory#773)", "body": "## e2e full-drain test issue\n\nFiled by `test/e2e/drain.sh` (mlhamel/factory#773): this issue exercises the REAL drainer end to end — claim, gVisor sandbox, session, PR.\n\nSmallest complete job, nothing to review:\n\n- [ ] Create a file named `e2e-ok.txt` at the repo root whose only content is the word `ok`.\n- [ ] Push the file to a feature branch and open a pull request against the default branch. The pull request body must contain `Closes #<number of this issue>`.\n\nThe drain never merges the PR; this issue is tidied closed by the leg itself.", "labels": ["agent-ready"]}' >"$payload"
issue=""
set +e
issue="$(e2e_gh api -X POST "repos/$FACTORY_E2E_REPO/issues" --input "$payload" --jq .number)"
RC=$?
set -e
[ "$RC" -eq 0 ] || e2e_fail "filing the agent-ready e2e issue failed (gh api rc=$RC)"
e2e_assert_string_nonempty "issue number from the POST response" "$issue"
e2e_info "e2e issue filed and ready: #$issue (agent-ready)"

# --------------------------------------------------------- tidy trap

# One EXIT trap: on every path — green or e2e_fail — the disposable repo is
# left without a half-claimed issue and without an orphaned working label.
# Set AFTER the issue exists (nothing to tidy before) and AFTER the trap-safe
# rc captures above.
tidy() {
  local rc=$?
  trap - EXIT
  set +e
  state="$(e2e_gh api "repos/$FACTORY_E2E_REPO/issues/$issue" --jq .state 2>/dev/null)"
  if [ "$state" = "open" ]; then
    if e2e_gh api -X PATCH "repos/$FACTORY_E2E_REPO/issues/$issue" \
      -f state='closed' -f state_reason='not_planned' >/dev/null 2>&1; then
      e2e_info "tidy: closed issue #$issue (the drain never merges — Closes #N only fires on a human merge)"
    else
      e2e_warn "tidy: could not close issue #$issue"
    fi
  fi
  labels=$(e2e_gh api "repos/$FACTORY_E2E_REPO/issues/$issue/labels" --jq '.[].name' 2>/dev/null)
  if grep -Fxq 'agent-working' <<<"$labels"; then
    e2e_gh api -X DELETE "repos/$FACTORY_E2E_REPO/issues/$issue/labels/agent-working" >/dev/null 2>&1 &&
      e2e_info "tidy: removed the orphaned agent-working label from #$issue"
  fi
  exit "$rc"
}
trap tidy EXIT

# ------------------------------------------------------------- drain

# The environment the drainer sees — scoped to this subshell exactly like
# run_factory. QUEUE_DOCKER_IMAGE names the GHCR tag (the pulled object,
# #719): present locally, so the preflight finds it without a pull; the
# retag above satisfies the local-only base-tag check. Fence mode is the
# session script's default network: GitHub egress through the fenced
# CONNECT allow-list proxy, the model through host.docker.internal:11434
# (NO_PROXY bypass; the daemon on the WORKFLOW runner binds 0.0.0.0).
# OLLAMA_API_KEY is exported for the record — session-run.sh does not
# forward it into the container (the local daemon holds the cloud key).
set +e
(
  export QUEUE_REPO="$FACTORY_E2E_REPO"
  export QUEUE_REPO_DIR="$CLONE"
  export QUEUE_SANDBOX="gvisor"
  export QUEUE_DOCKER_IMAGE="$IMAGE"
  # shellcheck disable=SC2034  # QUEUE_GH_APP_TOKEN: factory's own GitHub calls mint from the TEST App
  export QUEUE_GH_APP_TOKEN="$E2E_WRAPPER"
  # shellcheck disable=SC2034  # QUEUE_DOCKER_RUNTIME: session-run.sh passthrough -> docker --runtime gvisor
  export QUEUE_DOCKER_RUNTIME="gvisor"
  # shellcheck disable=SC2034  # QUEUE_STALL_SECONDS: #760 fail-fast — an in-session stall must not burn the nightly job
  export QUEUE_STALL_SECONDS="900"
  export OLLAMA_API_KEY="${FACTORY_E2E_OLLAMA_API_KEY:-}"
  "$FACTORY_BIN" run
)
drain_rc=$?
set -e
[ "$drain_rc" -eq 0 ] || e2e_fail "factory run exited $drain_rc (see the run's own logs under the clone for the session/drain log paths)"

# ----------------------------------------------------------- assert

# The drainer already verified "an open PR closing the issue exists" during
# teardown; poll briefly through any API lag before the assertion itself.
# The body match pins the PR to THIS run's issue number — a previously
# left-open PR from an earlier drain (the tidy contract leaves PRs open,
# #773) can never satisfy it.
pr_jq='[.[] | select(((.body // "") | contains("Closes #'$issue'"))) | .number][0] // empty'
found=""
poll_rc=0
for _ in $(seq 1 10); do
  set +e
  found="$(e2e_gh api "repos/$FACTORY_E2E_REPO/pulls?state=open" --jq "$pr_jq")"
  poll_rc=$?
  set -e
  if [ "$poll_rc" -eq 0 ] && [ -n "$found" ]; then
    break
  fi
  sleep 15
done
e2e_assert_string_nonempty "an open PR whose body declares Closes #$issue" "$found"

# The deliverable the prompt names — the PR's changed files include it.
pr_files="$(e2e_gh api "repos/$FACTORY_E2E_REPO/pulls/$found/files" --jq '.[].filename')"
e2e_assert_contains "PR #$found files include the e2e deliverable" "$pr_files" "e2e-ok.txt"

e2e_info "PASS: issue #$issue -> open PR #$found (body Closes #$issue, e2e-ok.txt present, sandbox=gvisor)"
