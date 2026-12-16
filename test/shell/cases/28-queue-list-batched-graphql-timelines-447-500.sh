# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- queue list batched graphql timelines (#447, #500) --------------------------
# The list path fetches each shown human/ready issue's label timeline and each
# done issue's linked pull request with ONE `gh api graphql` call carrying an
# i<N>: issue(number: N) alias per issue, instead of per-row `gh api
# .../timeline --paginate` and `gh pr list --search "Closes #N"` calls. The
# case replays all call shapes against the very GhStubBody the Go tests embed
# (#324: stubbed here, also tested there), asserting the per-issue envelope
# and that the claim-flow issues(labels:) query still falls through the
# dispatch.

case_queue_list_graphql_timelines() {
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
  : > "${CASE_HOME}/stub-data/gqltimeline-43"
  printf 'needs-human 2026-11-28T18:00:00Z\nneeds-human 2026-11-29T23:05:00Z\n' > "${CASE_HOME}/stub-data/gqltimeline-44"
  printf 'agent-ready 2026-12-06T22:10:00Z\n' > "${CASE_HOME}/stub-data/gqltimeline-45"
  printf '{"url":"https://github.com/mlhamel/factory/pull/99","state":"MERGED","createdAt":"2026-11-30T14:30:00Z","mergedAt":"2026-12-01T09:00:01Z"}\n' > "${CASE_HOME}/stub-data/gqlpr-42"
  printf '45\n' > "${CASE_HOME}/stub-data/rows-agent-ready"
  export GH_STUB_DATA="${CASE_HOME}/stub-data"
  export GH_STUB_LOG="${CASE_HOME}/gh-stub.log"

  timeline_query='query{repository(owner:"mlhamel/factory",name:"factory"){i43: issue(number: 43) { labeled: timelineItems(last: 50, itemTypes: [LABELED_EVENT]) { nodes { ... on LabeledEvent { createdAt label { name } } } } }, i44: issue(number: 44) { labeled: timelineItems(last: 50, itemTypes: [LABELED_EVENT]) { nodes { ... on LabeledEvent { createdAt label { name } } } } }, i45: issue(number: 45) { labeled: timelineItems(last: 50, itemTypes: [LABELED_EVENT]) { nodes { ... on LabeledEvent { createdAt label { name } } } } } }}'
  gh api graphql -f "query=${timeline_query}" > "${CASE_HOME}/gql-timelines.json"
  local rc=$?
  check_rc 0 "${rc}" "the graphql stub replays the batched timeline query"
  check_contains "${CASE_HOME}/gql-timelines.json" '"i43":{"labeled":{"nodes":[]}}' "i43 with no fixture events folds to an empty nodes array"
  check_contains "${CASE_HOME}/gql-timelines.json" '"i44":{"labeled":{"nodes":[{"createdAt":"2026-11-28T18:00:00Z","label":{"name":"needs-human"}},{"createdAt":"2026-11-29T23:05:00Z","label":{"name":"needs-human"}}]}}' "i44 folds both fixture events oldest-first"
  check_contains "${CASE_HOME}/gql-timelines.json" '"i45":{"labeled":{"nodes":[{"createdAt":"2026-12-06T22:10:00Z","label":{"name":"agent-ready"}}]}}' "i45 folds its one agent-ready event"
  check_contains "${GH_STUB_LOG}" "gh api graphql" "the stub log records the graphql call"
  check_not_contains "${GH_STUB_LOG}" "/timeline" "no per-row REST timeline call is left in the shape"

  done_query='query{repository(owner:"mlhamel/factory",name:"factory"){i42: issue(number: 42) { prs: timelineItems(last: 50, itemTypes: [CONNECTED_EVENT]) { nodes { ... on ConnectedEvent { subject { ... on PullRequest { url state createdAt mergedAt } } } } } } }}'
  gh api graphql -f "query=${done_query}" > "${CASE_HOME}/gql-prs.json"
  check_rc 0 "$?" "the graphql stub replays the batched linked-PR query"
  check_contains "${CASE_HOME}/gql-prs.json" '"i42":{"labeled":{"nodes":[]},"prs":{"nodes":[{"subject":{"url":"https://github.com/mlhamel/factory/pull/99","state":"MERGED","createdAt":"2026-11-30T14:30:00Z","mergedAt":"2026-12-01T09:00:01Z"}}]}}' "the gqlpr fixture folds under the done issue's prs.subject nodes"

  claim_out="$(gh api graphql -f query='{ repository(owner: "mlhamel/factory", name: "factory") { issues(labels: ["agent-ready"], states: [OPEN], first: 100, orderBy: { field: CREATED_AT, direction: ASC }) { nodes { number } } } }' --jq '.data.repository.issues.nodes[0].number // empty')"
  printf '%s\n' "${claim_out}" > "${CASE_HOME}/claim.out"
  check_contains "${CASE_HOME}/claim.out" "45" "the claim-flow issues(labels:) call still falls through the graphql dispatch"

  # #504: the stub refuses a GitHub-rejected document instead of replaying
  # a fixture — the #496 truncation class exits 4 with the reject line.
  gh api graphql -f query="${timeline_query%%nodes*}" > "${CASE_HOME}/gql-truncated.out" 2> "${CASE_HOME}/gql-truncated.err"
  check_rc_nonzero "$?" "a truncated graphql document is refused, not replayed"
  check_contains "${CASE_HOME}/gql-truncated.err" "gh: graphql query rejected: " "the refusal names the validation reason on stderr"
  finish_case
}
