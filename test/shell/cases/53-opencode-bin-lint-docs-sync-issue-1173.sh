# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034
# shellcheck disable=SC1091
# Case 53 — opencode/bin/lint-docs-sync (issue #1173): the agent-docs sync
# lint keeps opencode/README.md's architecture tree and the token-optimization
# routing table in sync with opencode/agents/. Contract: every tracked agent
# file is listed in the tree (no stale rows), every `model:` frontmatter pin
# is routed in the §5 table (no stale references), findings on stdout, the
# summary on stderr; exit 0 clean, 1 drift, 2 on bad usage or a structural
# docs break. Every case drives the real lint against a fixture repo; the
# drift cases plant exactly the two fault classes the TODO/issue surface.

# docs_sync_fixture ROOT TREE_OK TABLE_OK GIT_OK — a minimal docs layout:
# two tracked agent files (ask.md, build.md), each pinning a model; the
# README tree lists build.md iff TREE_OK; the routing table routes
# build-model iff TABLE_OK. The gaps are independent, so each fault class
# can be asserted in isolation.
docs_sync_fixture() {
  local root="$1" tree_ok="$2" table_ok="$3" git_ok="${4:-1}"
  mkdir -p "${root}/opencode/agents" \
    "${root}/opencode/skills/token-optimization"
  cat > "${root}/opencode/agents/ask.md" <<'MD'
---
model: ollama/ask-model:local
---

Ask agent.
MD
  cat > "${root}/opencode/agents/build.md" <<'MD'
---
model: ollama/build-model:local
---

Build agent.
MD
  {
    printf 'opencode/\n'
    printf '├── agents/                    # agents\n'
    printf '│   ├── ask.md                 #   ask agent\n'
    if [ "${tree_ok}" -eq 1 ]; then
      printf '│   └── build.md               #   build agent\n'
    fi
  } > "${root}/opencode/README.md"
  {
    printf '## 5. Model routing\n\n'
    printf '| Model | Where |\n'
    printf '| --- | --- |\n'
    # shellcheck disable=SC2016  # literal markdown table row; the backticks
    # are code spans and must not expand here
    printf '| `ollama/ask-model:local` | `agents/ask.md` |\n'
    if [ "${table_ok}" -eq 1 ]; then
      # shellcheck disable=SC2016  # literal markdown table row, same as above
      printf '| `ollama/build-model:local` | `agents/build.md` |\n'
    fi
  } > "${root}/opencode/skills/token-optimization/SKILL.md"
  if [ "${git_ok}" -eq 1 ]; then
    git -C "${root}" init -q -b main
    git -C "${root}" add -A
  fi
}

case_docs_sync_clean_passes() {
  new_case
  local root="${CASE_HOME}/repo"
  docs_sync_fixture "${root}" 1 1 1
  # shellcheck disable=SC2153  # ROOT is exported by test/shell/run.sh, not
  # visible to per-file shellcheck
  ( cd "${root}" && "${ROOT}/opencode/bin/lint-docs-sync" . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "synced docs exit 0"
  check_empty "${CASE_HOME}/out.log" "synced docs print no findings"
  check_empty "${CASE_HOME}/err.log" "synced docs print no summary"
  # Outside a git repo the walk switches from git ls-files to find; a
  # fixture with no .git must reach the same clean verdict.
  local nogit="${CASE_HOME}/nogit"
  docs_sync_fixture "${nogit}" 1 1 0
  ( cd "${nogit}" && "${ROOT}/opencode/bin/lint-docs-sync" . ) \
    > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  local rc2=$?
  check_rc 0 "${rc2}" "clean verdict holds outside a git repo"
  check_empty "${CASE_HOME}/out2.log" "no findings outside a git repo"
  check_empty "${CASE_HOME}/err2.log" "no summary outside a git repo"
  finish_case
}

case_docs_sync_drift_fails() {
  new_case
  local root="${CASE_HOME}/repo"
  # Both gaps at once: the seeded shape of the live drift the issue cites.
  docs_sync_fixture "${root}" 0 0 1
  ( cd "${root}" && "${ROOT}/opencode/bin/lint-docs-sync" . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 1 "${rc}" "seeded drift exits 1"
  check_contains "${CASE_HOME}/out.log" \
    "opencode/agents/build.md: not listed in the opencode/README.md tree" \
    "the omitted tree row is reported"
  check_contains "${CASE_HOME}/out.log" \
    "pins ollama/build-model:local, which the" \
    "the unrouted model pin is reported"
  check_contains "${CASE_HOME}/err.log" "issue #1173" \
    "the summary names the remediation target"
  finish_case
}

case_docs_sync_tree_gap_only() {
  new_case
  local root="${CASE_HOME}/repo"
  docs_sync_fixture "${root}" 0 1 1
  ( cd "${root}" && "${ROOT}/opencode/bin/lint-docs-sync" . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 1 "${rc}" "a tree gap alone exits 1"
  check_contains "${CASE_HOME}/out.log" \
    "not listed in the opencode/README.md tree" \
    "the omitted tree row is reported"
  check_not_contains "${CASE_HOME}/out.log" "never routes" \
    "a routed model must not raise routing findings"
  finish_case
}

case_docs_sync_table_gap_only() {
  new_case
  local root="${CASE_HOME}/repo"
  docs_sync_fixture "${root}" 1 0 1
  ( cd "${root}" && "${ROOT}/opencode/bin/lint-docs-sync" . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 1 "${rc}" "a routing gap alone exits 1"
  check_contains "${CASE_HOME}/out.log" \
    "never routes" \
    "the unrouted model pin is reported"
  check_not_contains "${CASE_HOME}/out.log" "not listed" \
    "a listed agent must not raise tree findings"
  finish_case
}

case_docs_sync_stale_tree_row() {
  new_case
  local root="${CASE_HOME}/repo"
  docs_sync_fixture "${root}" 1 1 1
  # A tree row for an agent file that does not exist: the stale half of
  # the tree contract (guards the comm direction in the stale check).
  printf '│   └── dead.md\n' >> "${root}/opencode/README.md"
  ( cd "${root}" && "${ROOT}/opencode/bin/lint-docs-sync" . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 1 "${rc}" "a stale tree row exits 1"
  check_contains "${CASE_HOME}/out.log" \
    "tree lists opencode/agents/dead.md but no such tracked agent file exists" \
    "the stale tree row is reported"
  finish_case
}

case_docs_sync_stale_routing_ref() {
  new_case
  local root="${CASE_HOME}/repo"
  docs_sync_fixture "${root}" 1 1 1
  # A Where-column reference to an agent file that does not exist: the
  # stale half of the routing contract, resolved against opencode/.
  # shellcheck disable=SC2016  # literal markdown table row; the backticks
  # are code spans and must not expand here
  printf '| `ollama/gone:1` | `agents/gone.md` |\n' \
    >> "${root}/opencode/skills/token-optimization/SKILL.md"
  ( cd "${root}" && "${ROOT}/opencode/bin/lint-docs-sync" . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 1 "${rc}" "a stale routing reference exits 1"
  check_contains "${CASE_HOME}/out.log" \
    "routing table references agents/gone.md but no such agent file exists" \
    "the stale reference is reported"
  finish_case
}

case_docs_sync_untracked_ignored() {
  new_case
  local root="${CASE_HOME}/repo"
  docs_sync_fixture "${root}" 1 1 1
  # An untracked scratch agent created after the add: the tracked-only
  # walk must not raise findings for it (untracked scratch stays out).
  printf -- '---\nmodel: ollama/scratch:1\n---\nscratch agent.\n' \
    > "${root}/opencode/agents/scratch.md"
  cat > "${root}/opencode/README.md.mdtmp" <<'MD'
opencode/
├── agents/                    # agents
│   ├── ask.md
│   └── build.md
MD
  mv "${root}/opencode/README.md.mdtmp" "${root}/opencode/README.md"
  ( cd "${root}" && "${ROOT}/opencode/bin/lint-docs-sync" . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "untracked agent files stay out"
  check_empty "${CASE_HOME}/out.log" "no findings for untracked files"
  check_empty "${CASE_HOME}/err.log" "no summary for untracked files"
  finish_case
}

case_docs_sync_usage_and_structure() {
  new_case
  # --help prints the usage line and exits 0.
  "${ROOT}/opencode/bin/lint-docs-sync" --help \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "--help exits 0"
  check_contains "${CASE_HOME}/err.log" "usage: lint-docs-sync" \
    "--help prints the usage line"
  # More than one argument is a usage error.
  "${ROOT}/opencode/bin/lint-docs-sync" . extra \
    > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  local rc2=$?
  check_rc 2 "${rc2}" "a second argument is a usage error"
  check_contains "${CASE_HOME}/err2.log" "usage: lint-docs-sync" \
    "the usage error prints the usage line"
  # A complete docs layout without opencode/agents/ is exit 2, not clean.
  local root="${CASE_HOME}/nolayout"
  mkdir -p "${root}/opencode/skills/token-optimization"
  printf 'opencode/\n' > "${root}/opencode/README.md"
  printf '## 5. Model routing\n\n| Model | Where |\n| --- | --- |\n' \
    > "${root}/opencode/skills/token-optimization/SKILL.md"
  ( cd "${root}" && "${ROOT}/opencode/bin/lint-docs-sync" . ) \
    > "${CASE_HOME}/out3.log" 2> "${CASE_HOME}/err3.log"
  local rc3=$?
  check_rc 2 "${rc3}" "a missing agents directory is a hard error"
  check_contains "${CASE_HOME}/err3.log" "no opencode/agents/" \
    "the hard error names the missing layout part"
  check_empty "${CASE_HOME}/out3.log" "hard errors stay off stdout"
  # A SKILL.md without the routing heading cannot be graded: exit 2.
  local headless="${CASE_HOME}/headless"
  docs_sync_fixture "${headless}" 1 1 1
  sed -i '/Model routing/d' \
    "${headless}/opencode/skills/token-optimization/SKILL.md"
  ( cd "${headless}" && "${ROOT}/opencode/bin/lint-docs-sync" . ) \
    > "${CASE_HOME}/out4.log" 2> "${CASE_HOME}/err4.log"
  local rc4=$?
  check_rc 2 "${rc4}" "a missing routing heading is a hard error"
  check_contains "${CASE_HOME}/err4.log" "no Model routing heading" \
    "the hard error names the missing heading"
  check_empty "${CASE_HOME}/out4.log" "hard errors stay off stdout"
  finish_case
}

run_case "docs-sync-clean-passes" case_docs_sync_clean_passes
run_case "docs-sync-drift-fails" case_docs_sync_drift_fails
run_case "docs-sync-tree-gap-only" case_docs_sync_tree_gap_only
run_case "docs-sync-table-gap-only" case_docs_sync_table_gap_only
run_case "docs-sync-stale-tree-row" case_docs_sync_stale_tree_row
run_case "docs-sync-stale-routing-ref" case_docs_sync_stale_routing_ref
run_case "docs-sync-untracked-ignored" case_docs_sync_untracked_ignored
run_case "docs-sync-usage-and-structure" case_docs_sync_usage_and_structure
