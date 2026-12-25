# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- team sub-issue create stub boundary (#1133) ------------------------------
# The expansion files one sub-issue per slice with ONE `gh api
# repos/.../issues/<parent>/sub_issues --input <payload>` call per child. The
# case replays the GhStubBody the Go tests embed (#324: stubbed here, also
# tested there), asserting the create contract end to end: a seeded
# created-issue array answers the POSTs in order, the request payload is
# captured beside the stub data, an exhausted fixture refuses loudly, the
# missing-fixture and rate-limit legs speak gh's own phrasing, and the GET
# listing legs (fixture, empty default, failure lever) stay intact.

case_team_subissue_stub_boundary() {
  new_case
  awk '
    !started && /^const GhStubBody = `/ { sub(/^const GhStubBody = `/,""); started=1 }
    started {
      line=$0
      sub(/`$/, "", line)
      print line
      if (line != $0) exit
    }
  ' "${ROOT}/internal/testgh/testgh.go" > "${CASE_HOME}/gh-stub-body.sh"
  { printf '#!/bin/sh\n'; cat "${CASE_HOME}/gh-stub-body.sh"; } > "${CASE_BIN}/gh"
  chmod +x "${CASE_BIN}/gh"
  mkdir -p "${CASE_HOME}/stub-data"
  export GH_STUB_DATA="${CASE_HOME}/stub-data"
  export GH_STUB_LOG="${CASE_HOME}/gh-stub.log"

  # --- GET listing legs ---------------------------------------------------
  # A created listing is served verbatim.
  printf '[{"number":11,"state":"OPEN","labels":[{"name":"needs-triage"}]},{"number":12,"state":"CLOSED","labels":[]}]\n' \
    > "${GH_STUB_DATA}/subissues-42"
  gh api 'repos/mlhamel/factory/issues/42/sub_issues?per_page=100&page=1' > "${CASE_HOME}/subissues.json"
  check_rc 0 "$?" "the sub-issue listing GET replays its fixture"
  check_contains "${CASE_HOME}/subissues.json" '"number":11,"state":"OPEN"' "the listing fixture is served verbatim"

  # A parent with no fixture serves an empty listing, not an error — the
  # expansion's guard read must stay silent for a fresh parent.
  gh api 'repos/mlhamel/factory/issues/51/sub_issues?per_page=100&page=1' > "${CASE_HOME}/subissues-empty.json"
  check_rc 0 "$?" "a parent with no sub-issue fixture serves an empty listing"
  check_contains "${CASE_HOME}/subissues-empty.json" '[]' "the empty listing is the [] default"

  # The rate-limit lever refuses the GET with gh's own phrasing.
  GH_STUB_SUBISSUES_RC=1 gh api 'repos/mlhamel/factory/issues/42/sub_issues?per_page=100&page=1' \
    > "${CASE_HOME}/subissues-fail.out" 2> "${CASE_HOME}/subissues-fail.err"
  check_rc_nonzero "$?" "the listing failure lever refuses the GET"
  check_contains "${CASE_HOME}/subissues-fail.err" "gh: API rate limit exceeded" "the GET refusal speaks gh's rate-limit phrasing"

  # --- POST create legs ---------------------------------------------------
  printf '[{"number":11,"url":"https://github.com/mlhamel/factory/issues/11"},{"number":12,"url":"https://github.com/mlhamel/factory/issues/12"}]\n' \
    > "${GH_STUB_DATA}/subissue-create-42"
  # shellcheck disable=SC2016  # payload is single quotes on purpose: backticks stay literal
  printf '{"title":"team slice s1: Front","body":"## Context\\n\\nTeam slice `s1` of the validated team plan recorded on #42.","labels":["needs-triage"]}\n' \
    > "${CASE_HOME}/payload-s1.json"
  # shellcheck disable=SC2016  # payload is single quotes on purpose: backticks stay literal
  printf '{"title":"team slice s2: Back","body":"## Context\\n\\nTeam slice `s2`. - Blocked by #11 (slice `s1` lands first — team plan DAG.)","labels":["needs-triage"]}\n' \
    > "${CASE_HOME}/payload-s2.json"

  gh api repos/mlhamel/factory/issues/42/sub_issues --input "${CASE_HOME}/payload-s1.json" > "${CASE_HOME}/create-s1.json"
  check_rc 0 "$?" "the sub-issue POST answers with the first created issue"
  check_contains "${CASE_HOME}/create-s1.json" '"number":11' "the first POST mints #11"
  check_contains "${GH_STUB_DATA}/subissue-create-payload-42-0" '"title":"team slice s1: Front"' "the s1 request payload is captured"

  gh api repos/mlhamel/factory/issues/42/sub_issues --input "${CASE_HOME}/payload-s2.json" > "${CASE_HOME}/create-s2.json"
  check_rc 0 "$?" "the second sub-issue POST answers with the next created issue"
  check_contains "${CASE_HOME}/create-s2.json" '"number":12' "the second POST mints #12"
  check_contains "${GH_STUB_DATA}/subissue-create-payload-42-1" '"title":"team slice s2: Back"' "the s2 request payload is captured"

  # A third POST rides past the fixture: two slices filed, the array is
  # exhausted — the refusal names the parent and the index.
  gh api repos/mlhamel/factory/issues/42/sub_issues --input "${CASE_HOME}/payload-s1.json" \
    > "${CASE_HOME}/create-exhausted.out" 2> "${CASE_HOME}/create-exhausted.err"
  check_rc_nonzero "$?" "an exhausted create fixture refuses further POSTs"
  check_contains "${CASE_HOME}/create-exhausted.err" "gh: API error: POST sub_issues: subissue-create-42 has no entry 2" "the exhausted fixture refusal names the index"

  # A parent with no create fixture refuses loudly too — the walk's
  # mid-expand error lane, never a silent nothing.
  gh api repos/mlhamel/factory/issues/51/sub_issues --input "${CASE_HOME}/payload-s1.json" \
    > "${CASE_HOME}/create-missing.out" 2> "${CASE_HOME}/create-missing.err"
  check_rc_nonzero "$?" "a POST with no create fixture is refused"
  check_contains "${CASE_HOME}/create-missing.err" "gh: API error: POST sub_issues: no subissue-create-51 fixture" "the missing-fixture refusal names the parent"

  # The create failure lever refuses with gh's own phrasing, so the
  # walk's refuse-and-retry lane is exercisable in Go tests.
  GH_STUB_SUBISSUE_CREATE_RC=1 gh api repos/mlhamel/factory/issues/42/sub_issues --input "${CASE_HOME}/payload-s1.json" \
    > "${CASE_HOME}/create-fail.out" 2> "${CASE_HOME}/create-fail.err"
  check_rc_nonzero "$?" "the create failure lever refuses the POST"
  check_contains "${CASE_HOME}/create-fail.err" "gh: API rate limit exceeded" "the POST refusal speaks gh's rate-limit phrasing"

  # The whole boundary is in the stub log: GETs and POSTs on the
  # parent's sub_issues endpoint, nothing else.
  check_contains "${GH_STUB_LOG}" "gh api repos/mlhamel/factory/issues/42/sub_issues" "the stub log records the sub_issues calls"

  finish_case
}

run_case "team-subissue-stub-boundary" case_team_subissue_stub_boundary
