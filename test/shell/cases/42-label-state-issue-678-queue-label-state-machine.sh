# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- label-state (issue #678: queue label state machine) --------------------
#
# opencode/bin/enforce-label-state takes the event context from env only, so
# a case passes LS_* per invocation and asserts on the gh calls recorded in
# $STUB_LOG. Issues and PRs share one script path (the issues API mutates
# both), so the cases exercise one; the handoff workflow mirrors all three
# actions on both triggers. Removals are blind and idempotent by design:
# absent labels surface as HTTP 404 and are tolerated.
#
# The workflow's own env mapping is asserted too: LS_NUMBER must read the
# number from both payload shapes. github.event.number only exists on
# pull_request payloads, so the bare mapping made every issues-event run
# fail the script's required-number guard and the machine never fired on
# issues (41/41 failed workflow runs) — asserted on the repo workflow and
# on the template that `factory setup` distributes, which must stay in sync.

# stub_gh_label_state — gh records every call to $STUB_LOG and succeeds;
# STUB_GH_LS_DELETE_CODE / STUB_GH_LS_POST_CODE (must be exported) turn the
# matching call into an "HTTP <code>" failure.
stub_gh_label_state() {
  cat > "${CASE_BIN}/gh" <<'GH_EOF'
#!/bin/sh
echo "gh $*" >> "$STUB_LOG"
case "$*" in
  *"-X DELETE"*)
    if [ -n "${STUB_GH_LS_DELETE_CODE:-}" ]; then
      echo "gh: stubbed failure (HTTP ${STUB_GH_LS_DELETE_CODE})" >&2
      exit 1
    fi
    ;;
  *"-X POST"*)
    if [ -n "${STUB_GH_LS_POST_CODE:-}" ]; then
      echo "gh: stubbed failure (HTTP ${STUB_GH_LS_POST_CODE})" >&2
      exit 1
    fi
    ;;
esac
exit 0
GH_EOF
  chmod +x "${CASE_BIN}/gh"
}

# run_enforce OUT ERR ACTION [LABEL] [NUMBER] [STATE] — normalize one event.
# #664 is the drifted issue that motivated #678, so it stands in as the
# number and every call passes it explicitly. STATE is the LS_STATE env value:
# "" (the default) is what a stale workflow passes — the pre-#764, state-blind
# shape — and every pre-existing case runs that path; explicit closed rows are
# new-with-#764.
run_enforce() {
  local out="$1" err="$2" action="$3" label="${4:-}" number="${5-}" state="${6-}"
  LS_EVENT_ACTION="$action" LS_LABEL="$label" LS_NUMBER="$number" LS_STATE="$state" \
    GITHUB_REPOSITORY="mlhamel/factory" GH_TOKEN="stub" \
    bash "${ROOT}/opencode/bin/enforce-label-state" \
    > "${CASE_HOME}/${out}" 2> "${CASE_HOME}/${err}"
}

case_label_state_labeled_last_set_wins() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled agent-ready 664
  local rc=$?
  check_rc 0 "${rc}" "labeled agent-ready exits 0"
  local l
  for l in needs-triage agent-working agent-blocked agent-done needs-human; do
    check_contains "${CASE_HOME}/stub.log" \
      "-X DELETE repos/mlhamel/factory/issues/664/labels/${l}" \
      "agent-ready removes ${l}"
  done
  check_not_contains "${CASE_HOME}/stub.log" "labels/agent-ready" \
    "agent-ready itself stays"
  check_not_contains "${CASE_HOME}/stub.log" "-f labels[]=" "no label is added"
  check_contains "${CASE_HOME}/out.log" "removed needs-triage" \
    "each removal is reported"
  finish_case
}

case_label_state_labeled_needs_human() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled needs-human 664
  local rc=$?
  check_rc 0 "${rc}" "labeled needs-human exits 0"
  local l
  for l in needs-triage agent-ready agent-blocked agent-done; do
    check_contains "${CASE_HOME}/stub.log" "labels/${l}" \
      "needs-human removes ${l}"
  done
  check_not_contains "${CASE_HOME}/stub.log" "labels/agent-working" \
    "decision 1: agent-working stays beside needs-human"
  check_not_contains "${CASE_HOME}/stub.log" "labels/needs-human" \
    "needs-human itself stays"
  finish_case
}

# agent-blocked joins the machine (#899): setting it evicts every other
# state label — the park is mutually exclusive with agent-ready and the
# rest, last set wins.
case_label_state_labeled_agent_blocked() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled agent-blocked 664
  local rc=$?
  check_rc 0 "${rc}" "labeled agent-blocked exits 0"
  local l
  for l in needs-triage agent-ready agent-working agent-done needs-human; do
    check_contains "${CASE_HOME}/stub.log" \
      "-X DELETE repos/mlhamel/factory/issues/664/labels/${l}" \
      "agent-blocked removes ${l}"
  done
  local n
  n="$(grep -c -- '-X DELETE' "${CASE_HOME}/stub.log")"
  if [ "${n}" -eq 5 ]; then
    :
  else
    echo "  FAIL: expected the 5 other state labels removed, got ${n} DELETEs" >&2
    CASE_FAILED=1
  fi
  check_not_contains "${CASE_HOME}/stub.log" "labels/agent-blocked" \
    "agent-blocked itself stays"
  check_not_contains "${CASE_HOME}/stub.log" "-f labels[]=" \
    "no label is added"
  check_contains "${CASE_HOME}/out.log" "removed agent-ready" \
    "each removal is reported"
  finish_case
}

case_label_state_labeled_non_state() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled "priority:high" 664
  local rc=$?
  check_rc 0 "${rc}" "a non-state label exits 0"
  check_empty "${CASE_HOME}/stub.log" "non-state labels make no API call"
  check_contains "${CASE_HOME}/out.log" "not a state label" \
    "the no-op is reported"
  finish_case
}

case_label_state_removal_404_idempotent() {
  new_case
  stub_gh_label_state
  export STUB_GH_LS_DELETE_CODE=404
  run_enforce out.log err.log labeled agent-working 664
  local rc=$?
  check_rc 0 "${rc}" "removing an absent label does not fail the run"
  local n
  n="$(grep -c -- '-X DELETE' "${CASE_HOME}/stub.log")"
  if [ "${n}" -eq 5 ]; then
    :
  else
    echo "  FAIL: expected 5 blind DELETEs, got ${n}" >&2
    CASE_FAILED=1
  fi
  local l
  for l in needs-triage agent-ready agent-blocked agent-done needs-human; do
    check_contains "${CASE_HOME}/out.log" "not set: ${l} (nothing to remove)" \
      "absent ${l} is reported, not an error"
  done
  check_empty "${CASE_HOME}/err.log" "nothing lands on stderr"
  finish_case
}

case_label_state_removal_api_fail() {
  new_case
  stub_gh_label_state
  export STUB_GH_LS_DELETE_CODE=500
  run_enforce out.log err.log labeled agent-done 664
  local rc=$?
  check_rc_nonzero "${rc}" "a non-404 failure fails the run"
  check_contains "${CASE_HOME}/err.log" \
    "removing 'needs-triage' from mlhamel/factory#664 failed" \
    "the failure names the step"
  local n
  n="$(grep -c -- '-X DELETE' "${CASE_HOME}/stub.log")"
  if [ "${n}" -eq 1 ]; then
    :
  else
    echo "  FAIL: run stops at the first failing removal, got ${n} DELETEs" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_label_state_closed_keeps_done() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log closed "" 664
  local rc=$?
  check_rc 0 "${rc}" "closed exits 0"
  local l
  for l in needs-triage agent-ready agent-working agent-blocked needs-human; do
    check_contains "${CASE_HOME}/stub.log" "labels/${l}" \
      "closed strips ${l}"
  done
  check_not_contains "${CASE_HOME}/stub.log" "labels/agent-done" \
    "closed keeps agent-done as provenance"
  check_not_contains "${CASE_HOME}/stub.log" "-f labels[]=" \
    "closed adds nothing"
  finish_case
}

# The issue-#764 rows: a labeled event landing on an already-closed object
# (#721's shape — a relabel after the close) runs the closed-state rule
# instead of the live one. Removals only — the machine never mints
# agent-done on the relabel.
case_label_state_closed_labeled_active() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled "priority:high" 664 closed
  local rc=$?
  check_rc 0 "${rc}" "a non-state label is a no-op on a closed object too"
  check_empty "${CASE_HOME}/stub.log" "the no-op still makes no API call"
  run_enforce out2.log err2.log labeled agent-working 664 closed
  rc=$?
  check_rc 0 "${rc}" "a labeled active state on a closed object exits 0"
  local l
  for l in needs-triage agent-ready agent-working agent-blocked needs-human; do
    check_contains "${CASE_HOME}/stub.log" \
      "-X DELETE repos/mlhamel/factory/issues/664/labels/${l}" \
      "closed strips ${l} — the just-set label goes out with the actives"
  done
  local n
  n="$(grep -c -- '-X DELETE' "${CASE_HOME}/stub.log")"
  if [ "${n}" -eq 5 ]; then
    :
  else
    echo "  FAIL: expected the 5 non-kept labels removed, got ${n} DELETEs" >&2
    CASE_FAILED=1
  fi
  check_not_contains "${CASE_HOME}/stub.log" "-f labels[]=" \
    "removals only: agent-done is not minted on a closed object"
  finish_case
}

# Labeled agent-done on a closed object: the label just set is the one the
# closed rule keeps, so only the five others go; removals only, nothing added.
case_label_state_closed_labeled_agent_done() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled agent-done 664 closed
  local rc=$?
  check_rc 0 "${rc}" "labeled agent-done on a closed object exits 0"
  local l
  for l in needs-triage agent-ready agent-working agent-blocked needs-human; do
    check_contains "${CASE_HOME}/stub.log" \
      "-X DELETE repos/mlhamel/factory/issues/664/labels/${l}" \
      "closed strips ${l}"
  done
  check_not_contains "${CASE_HOME}/stub.log" "labels/agent-done" \
    "the label just set survives: agent-done stays as provenance"
  check_not_contains "${CASE_HOME}/stub.log" "-f labels[]=" \
    "removals only: closed adds nothing"
  local n
  n="$(grep -c -- '-X DELETE' "${CASE_HOME}/stub.log")"
  if [ "${n}" -eq 5 ]; then
    :
  else
    echo "  FAIL: expected exactly 5 DELETEs, got ${n}" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_label_state_closed_labeled_needs_human() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled needs-human 664 closed
  local rc=$?
  check_rc 0 "${rc}" "a labeled needs-human on a closed object exits 0"
  local l
  for l in needs-triage agent-ready agent-working agent-blocked needs-human; do
    check_contains "${CASE_HOME}/stub.log" "labels/${l}" \
      "closed strips ${l}"
  done
  check_not_contains "${CASE_HOME}/stub.log" "labels/agent-done" \
    "agent-done stays as provenance, never removed"
  check_not_contains "${CASE_HOME}/stub.log" "-f labels[]=" \
    "closed adds nothing"
  finish_case
}

# Reflection-on-#764 rows: the two actives the cases above do not cover.
# Same removals-only code path, but the closed×labeled table rows stay
# fully under test — every active state label lands in the override.
case_label_state_closed_labeled_agent_ready() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled agent-ready 664 closed
  local rc=$?
  check_rc 0 "${rc}" "labeled agent-ready on a closed object exits 0"
  local l
  for l in needs-triage agent-ready agent-working agent-blocked needs-human; do
    check_contains "${CASE_HOME}/stub.log" \
      "-X DELETE repos/mlhamel/factory/issues/664/labels/${l}" \
      "closed strips ${l} — the just-set label goes out with the actives"
  done
  local n
  n="$(grep -c -- '-X DELETE' "${CASE_HOME}/stub.log")"
  if [ "${n}" -eq 5 ]; then
    :
  else
    echo "  FAIL: expected the 5 non-kept labels removed, got ${n} DELETEs" >&2
    CASE_FAILED=1
  fi
  check_not_contains "${CASE_HOME}/stub.log" "-f labels[]=" \
    "removals only: agent-done is not minted on a closed object"
  finish_case
}

case_label_state_closed_labeled_needs_triage() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled needs-triage 664 closed
  local rc=$?
  check_rc 0 "${rc}" "labeled needs-triage on a closed object exits 0"
  local l
  for l in needs-triage agent-ready agent-working agent-blocked needs-human; do
    check_contains "${CASE_HOME}/stub.log" \
      "-X DELETE repos/mlhamel/factory/issues/664/labels/${l}" \
      "closed strips ${l} — needs-triage is an active like the others"
  done
  local n
  n="$(grep -c -- '-X DELETE' "${CASE_HOME}/stub.log")"
  if [ "${n}" -eq 5 ]; then
    :
  else
    echo "  FAIL: expected the 5 non-kept labels removed, got ${n} DELETEs" >&2
    CASE_FAILED=1
  fi
  check_not_contains "${CASE_HOME}/stub.log" "-f labels[]=" \
    "removals only: agent-done is not minted on a closed object"
  finish_case
}

# LS_STATE itself: garbage is a usage error, and the explicit open value
# keeps the live rules — the open-object rows do not change with #764.
case_label_state_state_input() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log labeled agent-working 664 nonsense
  local rc=$?
  check_rc 2 "${rc}" "an unknown state is a usage error"
  check_contains "${CASE_HOME}/err.log" \
    "LS_STATE must be open or closed, got 'nonsense'" \
    "the error names the bad input"
  check_empty "${CASE_HOME}/stub.log" "nothing is removed on a bad input"
  run_enforce out2.log err2.log labeled needs-human 664 open
  rc=$?
  check_rc 0 "${rc}" "an explicit open state runs the live rules"
  check_not_contains "${CASE_HOME}/stub.log" "labels/agent-working" \
    "decision 1 survives on an open object: agent-working stays"
  check_contains "${CASE_HOME}/stub.log" "labels/agent-done" \
    "the open rules remove agent-done beside the others"
  finish_case
}

case_label_state_reopened_needs_triage() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log reopened "" 664
  local rc=$?
  check_rc 0 "${rc}" "reopened exits 0"
  local l
  for l in agent-ready agent-working agent-blocked agent-done needs-human; do
    check_contains "${CASE_HOME}/stub.log" \
      "-X DELETE repos/mlhamel/factory/issues/664/labels/${l}" \
      "reopened removes ${l}"
  done
  local n
  n="$(grep -c -- '-X DELETE' "${CASE_HOME}/stub.log")"
  if [ "${n}" -eq 5 ]; then
    :
  else
    echo "  FAIL: reopen evicts the other five state labels, got ${n} DELETEs" >&2
    CASE_FAILED=1
  fi
  check_contains "${CASE_HOME}/stub.log" "-f labels[]=needs-triage" \
    "decision 2: reopen sets needs-triage"
  check_contains "${CASE_HOME}/out.log" "set needs-triage" \
    "the add is reported"
  finish_case
}

# Reflection-on-#764 rows: the `closed`/`reopened` actions keep their own
# rules with a SET LS_STATE too — the state is validated up front, but
# only the `labeled` branch consults it, so a set value changes nothing.
case_label_state_closed_action_state_set() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log closed "" 664 closed
  local rc=$?
  check_rc 0 "${rc}" "closed with LS_STATE=closed runs the closed rule"
  local l
  for l in needs-triage agent-ready agent-working agent-blocked needs-human; do
    check_contains "${CASE_HOME}/stub.log" "labels/${l}" \
      "closed strips ${l} with the state set too"
  done
  check_not_contains "${CASE_HOME}/stub.log" "labels/agent-done" \
    "agent-done stays as provenance"
  check_not_contains "${CASE_HOME}/stub.log" "-f labels[]=" \
    "closed adds nothing"
  finish_case
}

case_label_state_reopened_state_set() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log reopened "" 664 open
  local rc=$?
  check_rc 0 "${rc}" "reopened with LS_STATE=open exits 0"
  local l
  for l in agent-ready agent-working agent-blocked agent-done needs-human; do
    check_contains "${CASE_HOME}/stub.log" \
      "-X DELETE repos/mlhamel/factory/issues/664/labels/${l}" \
      "reopened removes ${l} with the state set too"
  done
  local n
  n="$(grep -c -- '-X DELETE' "${CASE_HOME}/stub.log")"
  if [ "${n}" -eq 5 ]; then
    :
  else
    echo "  FAIL: reopen evicts the other five state labels, got ${n} DELETEs" >&2
    CASE_FAILED=1
  fi
  check_contains "${CASE_HOME}/stub.log" "-f labels[]=needs-triage" \
    "decision 2: reopen sets needs-triage"
  check_contains "${CASE_HOME}/out.log" "set needs-triage" \
    "the add is reported"
  finish_case
}

case_label_state_reopen_add_conflict() {
  new_case
  stub_gh_label_state
  export STUB_GH_LS_POST_CODE=422
  run_enforce out.log err.log reopened "" 664
  local rc=$?
  check_rc 0 "${rc}" "needs-triage already present is tolerated"
  check_contains "${CASE_HOME}/out.log" "already set: needs-triage" \
    "the 422 is reported as already set"
  check_contains "${CASE_HOME}/err.log" "gh: stubbed failure (HTTP 422)" \
    "the API body is echoed to stderr so a missing-label 422 is diagnosable"
  finish_case
}

case_label_state_noop_and_bad_input() {
  new_case
  stub_gh_label_state
  run_enforce out.log err.log unlabeled agent-ready 664
  local rc=$?
  check_rc 0 "${rc}" "unlabeled is a no-op"
  check_empty "${CASE_HOME}/stub.log" "no-op makes no API call"
  check_contains "${CASE_HOME}/out.log" "not state-changing" \
    "the no-op is reported"
  run_enforce out2.log err2.log labeled agent-working ""
  rc=$?
  check_rc_nonzero "${rc}" "a missing number fails"
  check_contains "${CASE_HOME}/err2.log" "LS_NUMBER is required" \
    "the error names the missing input"
  run_enforce out3.log err3.log closed "" notanumber
  rc=$?
  check_rc_nonzero "${rc}" "a non-numeric number fails"
  check_contains "${CASE_HOME}/err3.log" "must be a number" \
    "the error names the bad input"
  LS_EVENT_ACTION=labeled LS_LABEL=agent-ready LS_NUMBER=664 \
    GITHUB_REPOSITORY="mlhamel/factory" GH_TOKEN="stub" \
    bash "${ROOT}/opencode/bin/enforce-label-state" extra-arg \
    > "${CASE_HOME}/out4.log" 2> "${CASE_HOME}/err4.log"
  rc=$?
  check_rc 2 "${rc}" "a positional argument is a usage error"
  check_contains "${CASE_HOME}/err4.log" "usage: enforce-label-state" \
    "the usage line names the env contract"
  finish_case
}

case_label_state_workflow_number_mapping() {
  new_case
  local wf
  for wf in "${ROOT}/.github/workflows/label-state.yml" \
    "${ROOT}/internal/queue/templates/label-state.yml"; do
    # shellcheck disable=SC2016  # GitHub expression literal, ${...} must not expand here
    check_contains "${wf}" \
      'LS_NUMBER: ${{ github.event.issue.number || github.event.pull_request.number }}' \
      "${wf##*/}: LS_NUMBER reads the number from both payload shapes"
    # shellcheck disable=SC2016  # GitHub expression literal, ${...} must not expand here
    check_not_contains "${wf}" \
      'LS_NUMBER: ${{ github.event.number }}' \
      "${wf##*/}: the bare github.event.number mapping is gone"
  done
  cmp -s "${ROOT}/.github/workflows/label-state.yml" \
    "${ROOT}/internal/queue/templates/label-state.yml" || {
    echo "  FAIL: workflow and embedded template have drifted apart" >&2
    CASE_FAILED=1
  }
  finish_case
}

run_case "label-state-labeled-last-set-wins" case_label_state_labeled_last_set_wins
run_case "label-state-labeled-needs-human" case_label_state_labeled_needs_human
run_case "label-state-labeled-agent-blocked" case_label_state_labeled_agent_blocked
run_case "label-state-labeled-non-state" case_label_state_labeled_non_state
run_case "label-state-removal-404" case_label_state_removal_404_idempotent
run_case "label-state-removal-api-fail" case_label_state_removal_api_fail
run_case "label-state-closed-keeps-done" case_label_state_closed_keeps_done
run_case "label-state-closed-labeled-active" case_label_state_closed_labeled_active
run_case "label-state-closed-labeled-agent-done" case_label_state_closed_labeled_agent_done
run_case "label-state-closed-labeled-needs-human" case_label_state_closed_labeled_needs_human
run_case "label-state-closed-labeled-agent-ready" case_label_state_closed_labeled_agent_ready
run_case "label-state-closed-labeled-needs-triage" case_label_state_closed_labeled_needs_triage
run_case "label-state-state-input" case_label_state_state_input
run_case "label-state-closed-action-state-set" case_label_state_closed_action_state_set
run_case "label-state-reopened-state-set" case_label_state_reopened_state_set
run_case "label-state-reopened" case_label_state_reopened_needs_triage
run_case "label-state-reopen-422" case_label_state_reopen_add_conflict
run_case "label-state-noop-and-bad-input" case_label_state_noop_and_bad_input
run_case "label-state-workflow-number-mapping" case_label_state_workflow_number_mapping
