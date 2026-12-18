# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- docker/session-run.sh: WIP teardown salvage (#918) ---
# Known-untested (awkward to stage; acceptable per #918 review, follow-up
# territory): the checkout -b fallback on a rerun where the WIP branch
# already exists, and detached-HEAD branch naming in the unpushed path.

# salvage_install_shims — case-local docker and git shims for the real
# (non-dry) session-run path. Unlike run.sh's pure-fake stub_git, the git
# shim passes every non-push invocation through to the REAL git binary
# (captured at install time, before the shim shadows it on CASE_BIN) so
# the salvage operates on a true clone: status, checkout, add and commit
# all must land. `git push` is intercepted — tests never touch the
# network — and the one-shot env plus full argv are recorded, which also
# proves the push went through the image's credential-helper contract
# (#244). The docker shim stands in for the container: `docker run`
# optionally dirties the mounted clone (the timeout kill scenario,
# STUB_DOCKER_RUN_RC=124) or commits in-session work on the clone's
# branch, then exits with a controllable rc. Everything else is argv-logged
# and exits 0.
salvage_install_shims() {
  # Fixtures (session_run_fix_repo/session_run_env) are reused from case
  # 29; run.sh sources every case file unconditionally — only run_case
  # execution is filtered — so census order 29 < 47 matters.
  local real_git
  real_git="$(command -v git)"
  if [ -z "${real_git}" ]; then
    salvage_fail "salvage test: git not found"
    return 1
  fi
  mkdir -p "${CASE_BIN}"
  cat > "${CASE_BIN}/docker" <<SALVAGE_DOCKER_EOF
#!/bin/bash
printf '%s\n' "docker \$*" >> "\${STUB_LOG}"
case "\${1:-} \${2:-}" in
  "run "*)
    if [ -n "\${STUB_DOCKER_RUN_DIRTY:-}" ]; then
      printf 'salvage me\n' > "\${STUB_DOCKER_RUN_DIRTY}/uncommitted.txt"
    fi
    if [ -n "\${STUB_DOCKER_RUN_COMMIT:-}" ]; then
      git -C "\${STUB_DOCKER_RUN_COMMIT}" \
        -c user.name=inner-session -c user.email=inner@example.invalid \
        commit -q --allow-empty -m "in-session work"
    fi
    exit "\${STUB_DOCKER_RUN_RC:-0}"
    ;;
esac
exit 0
SALVAGE_DOCKER_EOF
  cat > "${CASE_BIN}/git" <<SALVAGE_GIT_EOF
#!/bin/sh
is_push=0
for a in "\$@"; do
  [ "\$a" = push ] && is_push=1
done
if [ "\$is_push" = 1 ]; then
  printf '%s\n' "git-push \$* helper=\${GITHUB_APP_ID:-UNSET}" >> "\${STUB_LOG}"
  exit "\${STUB_GIT_PUSH_RC:-0}"
fi
printf '%s\n' "git \$*" >> "\${STUB_LOG}"
exec ${real_git} "\$@"
SALVAGE_GIT_EOF
  chmod +x "${CASE_BIN}/docker" "${CASE_BIN}/git"
}

# salvage_fail DESC — record an assertion failure (the harness counts the
# case via finish_case's exit on CASE_FAILED).
salvage_fail() {
  echo "  FAIL: $1" >&2
  CASE_FAILED=1
}

# case_docker_session_run_wip_salvage_dirty_tree — the timeout-kill
# teardown: the container dies on SIGTERM (rc 124) with an untracked file
# in the mounted clone. The salvage must commit that work as one WIP
# commit on agent/wip-salvage-<issue>-<stamp> under the bot identity,
# push it through the one-shot credential helper, leave the tree clean,
# and keep the session's rc intact. The checkout's gh-app-token canary
# from the fixture must stay uninvoked: the push helper chain belongs to
# the script's one-shot -c helper, not a staged token (#891).
case_docker_session_run_wip_salvage_dirty_tree() {
  new_case
  local repo rc clone stamp
  stamp=20261218-142035
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  export QUEUE_DOCKER_STAMP="${stamp}"
  export QUEUE_DOCKER_NETWORK=bridge
  clone="${CASE_HOME}/worktrees/docker-918-${stamp}"
  salvage_install_shims
  export STUB_DOCKER_RUN_DIRTY="${clone}"
  STUB_DOCKER_RUN_RC=124
  export STUB_DOCKER_RUN_RC
  rc=0
  bash "${ROOT}/docker/session-run.sh" 918 --prompt "dies on timeout" \
    > "${CASE_HOME}/dirty.out" 2> "${CASE_HOME}/dirty.err" || rc=$?
  check_rc 124 "${rc}" "the salvage preserves the session's rc 124"
  check_contains "${CASE_HOME}/dirty.out" "WIP salvage pushed" \
    "a successful salvage is announced on stdout"
  check_contains "${STUB_LOG}" \
    "push origin HEAD:refs/heads/agent/wip-salvage-918-${stamp}" \
    "the WIP branch is pushed plainly"
  check_not_contains "${STUB_LOG}" " --force" \
    "nothing force-shaped rides the push argv"
  check_contains "${STUB_LOG}" "helper=999998" \
    "the push rides the one-shot app id"
  check_contains "${STUB_LOG}" "openhands/bin/gh-app-token credential" \
    "the push pins the gh-app-token credential helper"
  "${CASE_BIN}/git" -C "${clone}" log --format=%s -1 > "${CASE_HOME}/subject.txt" 2>/dev/null
  check_contains "${CASE_HOME}/subject.txt" "WIP: salvage for issue 918 (${stamp})" \
    "the salvage commit carries the WIP message"
  "${CASE_BIN}/git" -C "${clone}" log --format=%ae -1 > "${CASE_HOME}/author.txt" 2>/dev/null
  check_contains "${CASE_HOME}/author.txt" "session-run@example.invalid" \
    "the salvage commits under the repo's bot identity"
  "${CASE_BIN}/git" -C "${clone}" ls-tree -r --name-only HEAD > "${CASE_HOME}/tree.txt" 2>/dev/null
  check_contains "${CASE_HOME}/tree.txt" "uncommitted.txt" \
    "the uncommitted work is inside the WIP commit"
  "${CASE_BIN}/git" -C "${clone}" rev-parse --verify -q "refs/heads/agent/wip-salvage-918-${stamp}" >/dev/null 2>&1 \
    || salvage_fail "the WIP branch exists locally after the salvage"
  "${CASE_BIN}/git" -C "${clone}" status --porcelain > "${CASE_HOME}/status.txt" 2>/dev/null
  check_empty "${CASE_HOME}/status.txt" \
    "the clone tree is clean after the salvage"
  check_not_contains "${STUB_LOG}" "checkout-helper" \
    "the fixture's checkout helper stays uninvoked"
  finish_case
}

# case_docker_session_run_wip_salvage_clean_clone — the idempotent no-op:
# the session exits 0 with a fully pushed, clean clone, so the salvage
# must not create a branch, not commit, and not push anything.
case_docker_session_run_wip_salvage_clean_clone() {
  new_case
  local repo rc clone stamp
  stamp=20261218-142035
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  export QUEUE_DOCKER_STAMP="${stamp}"
  export QUEUE_DOCKER_NETWORK=bridge
  clone="${CASE_HOME}/worktrees/docker-918-${stamp}"
  salvage_install_shims
  rc=0
  bash "${ROOT}/docker/session-run.sh" 918 --prompt "clean exit" \
    > "${CASE_HOME}/clean.out" 2> "${CASE_HOME}/clean.err" || rc=$?
  check_rc 0 "${rc}" "a clean session exits 0"
  check_contains "${CASE_HOME}/clean.out" "nothing to salvage" \
    "a clean clone is a salvage no-op"
  check_not_contains "${STUB_LOG}" "git-push" \
    "a clean clone pushes nothing"
  "${CASE_BIN}/git" -C "${clone}" rev-list --count HEAD > "${CASE_HOME}/commits.txt" 2>/dev/null
  [ "$(cat "${CASE_HOME}/commits.txt" 2>/dev/null)" = 1 ] \
    || salvage_fail "a clean clone commits nothing (count $(cat "${CASE_HOME}/commits.txt" 2>/dev/null || true))"
  "${CASE_BIN}/git" -C "${repo}" rev-list --count HEAD > "${CASE_HOME}/repo-commits.txt" 2>/dev/null
  [ "$(cat "${CASE_HOME}/repo-commits.txt" 2>/dev/null)" = 1 ] \
    || salvage_fail "the fixture repo is untouched (count $(cat "${CASE_HOME}/repo-commits.txt" 2>/dev/null || true))"
  "${CASE_BIN}/git" -C "${clone}" rev-parse -q --verify "refs/heads/agent/wip-salvage-918-${stamp}" >/dev/null 2>&1 \
    && salvage_fail "no WIP branch is left behind on a clean clone"
  check_not_contains "${STUB_LOG}" "checkout-helper" \
    "the fixture's checkout helper stays uninvoked"
  finish_case
}

# case_docker_session_run_wip_salvage_unpushed_branch — the clean tree
# with committed in-session work (an agent that committed but the
# container ended before pushing): the current branch is pushed as-is —
# never re-committed as WIP, never force-pushed.
case_docker_session_run_wip_salvage_unpushed_branch() {
  new_case
  local repo rc clone stamp
  stamp=20261218-142035
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  export QUEUE_DOCKER_STAMP="${stamp}"
  export QUEUE_DOCKER_NETWORK=bridge
  clone="${CASE_HOME}/worktrees/docker-918-${stamp}"
  salvage_install_shims
  # Clone HEAD follows the repo's; pin main so the pushed ref is
  # deterministic regardless of the host's init.defaultBranch.
  "${CASE_BIN}/git" -C "${repo}" symbolic-ref HEAD refs/heads/main
  export STUB_DOCKER_RUN_COMMIT="${clone}"
  rc=0
  bash "${ROOT}/docker/session-run.sh" 918 --prompt "committed but unpushed" \
    > "${CASE_HOME}/unpushed.out" 2> "${CASE_HOME}/unpushed.err" || rc=$?
  check_rc 0 "${rc}" "an unpushed session exits 0"
  check_contains "${STUB_LOG}" "push origin HEAD:refs/heads/main" \
    "the unpushed branch is pushed as-is"
  check_not_contains "${STUB_LOG}" " --force" \
    "nothing force-shaped rides the push argv"
  check_contains "${STUB_LOG}" "openhands/bin/gh-app-token credential" \
    "the push pins the gh-app-token credential helper"
  check_contains "${STUB_LOG}" "helper=999998" \
    "the push rides the one-shot app id"
  check_not_contains "${STUB_LOG}" "agent/wip-salvage-918-${stamp}" \
    "the unpushed branch is never re-pushed as a WIP branch"
  "${CASE_BIN}/git" -C "${clone}" log --format=%s -1 > "${CASE_HOME}/subject.txt" 2>/dev/null
  check_contains "${CASE_HOME}/subject.txt" "in-session work" \
    "HEAD is the in-session commit, not a WIP commit"
  check_contains "${CASE_HOME}/unpushed.out" "WIP salvage pushed main" \
    "the salvage announces the pushed branch"
  check_not_contains "${STUB_LOG}" "checkout-helper" \
    "the fixture's checkout helper stays uninvoked"
  finish_case
}

# case_docker_session_run_wip_salvage_push_fails — the most likely real
# salvage failure (App tokenizing the push fails: app not installed,
# API unreachable): the WIP commit still lands locally (commit precedes
# push), the failure is a stderr WARN, nothing is announced as pushed,
# and the session's rc still stands.
case_docker_session_run_wip_salvage_push_fails() {
  new_case
  local repo rc clone stamp
  stamp=20261218-142035
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  export QUEUE_DOCKER_STAMP="${stamp}"
  export QUEUE_DOCKER_NETWORK=bridge
  clone="${CASE_HOME}/worktrees/docker-918-${stamp}"
  salvage_install_shims
  export STUB_DOCKER_RUN_DIRTY="${clone}"
  export STUB_DOCKER_RUN_RC=124
  export STUB_GIT_PUSH_RC=1
  rc=0
  bash "${ROOT}/docker/session-run.sh" 918 --prompt "push fails" \
    > "${CASE_HOME}/pushfail.out" 2> "${CASE_HOME}/pushfail.err" || rc=$?
  check_rc 124 "${rc}" "the salvage preserves the session's rc 124"
  check_contains "${CASE_HOME}/pushfail.err" \
    "WARN WIP salvage: push agent/wip-salvage-918-${stamp} failed" \
    "a failed salvage push is a stderr WARN"
  check_not_contains "${CASE_HOME}/pushfail.out" "WIP salvage pushed" \
    "a failed push is never announced as pushed"
  "${CASE_BIN}/git" -C "${clone}" rev-parse --verify -q "refs/heads/agent/wip-salvage-918-${stamp}" >/dev/null 2>&1 \
    || salvage_fail "the WIP branch still exists locally after a failed push"
  "${CASE_BIN}/git" -C "${clone}" ls-tree -r --name-only HEAD > "${CASE_HOME}/tree.txt" 2>/dev/null
  check_contains "${CASE_HOME}/tree.txt" "uncommitted.txt" \
    "the salvaged work is still committed in the failed-salvage clone"
  "${CASE_BIN}/git" -C "${clone}" status --porcelain > "${CASE_HOME}/status.txt" 2>/dev/null
  check_empty "${CASE_HOME}/status.txt" \
    "the clone tree is clean even though the push failed"
  finish_case
}

run_case "docker-session-run-wip-salvage-dirty-tree" case_docker_session_run_wip_salvage_dirty_tree
run_case "docker-session-run-wip-salvage-clean-clone" case_docker_session_run_wip_salvage_clean_clone
run_case "docker-session-run-wip-salvage-unpushed-branch" case_docker_session_run_wip_salvage_unpushed_branch
run_case "docker-session-run-wip-salvage-push-fails" case_docker_session_run_wip_salvage_push_fails
