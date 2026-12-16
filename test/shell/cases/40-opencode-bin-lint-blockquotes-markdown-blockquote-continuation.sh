# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- opencode/bin/lint-blockquotes: markdown blockquote-continuation
# lint (issue #663) -------------------------------------------------------

# Scratch-repo recipe for the lint-blockquotes cases: script copied beside
# a minimal tracked tree so a case can never touch the live tree.
blockquotes_lint_fixture() {
  local root="$1"
  mkdir -p "${root}/docs"
  printf 'A plain paragraph wraps here and the\ncontinuation leads with a word.\n' \
    > "${root}/docs/plain.md"
  # shellcheck disable=SC2153
  cp "${ROOT}/opencode/bin/lint-blockquotes" "${root}/"
  git -C "${root}" init -q -b main
  git -C "${root}" add -A
}

case_blockquotes_lint_clean() {
  new_case
  local root="${CASE_HOME}/repo"
  blockquotes_lint_fixture "${root}"
  cat > "${root}/docs/kitchen.md" <<'EOF'
Intro prose ends without a quote.

> An intentional blockquote stands alone.

> Two quote lines continue
> the quotation as one block.

## a heading is followed by
> a deliberate quote under the heading

- a bullet item is followed by
> a deliberate quote beside the item

1. an ordered item is followed by
> a deliberate quote beside it too

| a | table |
> a deliberate quote under the row

[ref]: https://example.com
> a deliberate quote under the refdef

***

> a deliberate quote after the break

    > >=5-point moves here are indented code

```
>=5-point moves inside a fence are code
```
EOF
  ( cd "${root}" && ./lint-blockquotes . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "clean markdown exits 0"
  check_empty "${CASE_HOME}/out.log" "clean markdown prints no hits"
  check_empty "${CASE_HOME}/err.log" "clean markdown prints no summary"
  finish_case
}

case_blockquotes_lint_continuation() {
  new_case
  local root="${CASE_HOME}/repo"
  blockquotes_lint_fixture "${root}"
  printf 'The step change is real: the regime shifts\n>=5-point moves in the metric.\n' \
    > "${root}/docs/rule.md"
  git -C "${root}" add -A
  ( cd "${root}" && ./lint-blockquotes . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc_nonzero "${rc}" "a prose wrap into a quote continuation fails"
  check_contains "${CASE_HOME}/out.log" "docs/rule.md:2: >=5-point moves" \
    "hit is reported as path:line with the quoted text"
  check_not_contains "${CASE_HOME}/out.log" "docs/plain.md" \
    "the clean tracked page stays unflagged"
  check_contains "${CASE_HOME}/err.log" "blockquote-continuation hit(s) found" \
    "summary names the residue"
  finish_case
}

case_blockquotes_lint_untracked() {
  new_case
  local root="${CASE_HOME}/repo"
  blockquotes_lint_fixture "${root}"
  printf 'tracked prose ends\n>a quoted-continuation line\n' \
    > "${root}/docs/tracked.md"
  git -C "${root}" add -A
  ( cd "${root}" && ./lint-blockquotes . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc_nonzero "${rc}" "the tracked finding fails the lint"
  check_contains "${CASE_HOME}/out.log" "docs/tracked.md:2:" \
    "tracked markdown is scanned"
  printf '^an untracked quote-continuation\n' > "${root}/scratch.md"
  ( cd "${root}" && ./lint-blockquotes . ) \
    > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  local rc2=$?
  check_rc_nonzero "${rc2}" "untracked files cannot turn the lint green"
  check_not_contains "${CASE_HOME}/out2.log" "scratch.md" \
    "untracked markdown stays out of the scan"
  check_contains "${CASE_HOME}/out2.log" "docs/tracked.md:2:" \
    "the tracked hit is still reported with untracked files present"
  finish_case
}

case_blockquotes_lint_usage() {
  new_case
  local root="${CASE_HOME}/repo"
  blockquotes_lint_fixture "${root}"
  ( cd "${root}" && ./lint-blockquotes --bogus ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "a bad flag exits 2"
  check_contains "${CASE_HOME}/err.log" "usage: lint-blockquotes [dir]" \
    "the usage line is printed on a bad flag"
  check_empty "${CASE_HOME}/out.log" "nothing on stdout for bad usage"
  ( cd "${root}" && ./lint-blockquotes missing-dir ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  rc=$?
  check_rc 2 "${rc}" "a missing directory exits 2"
  ( cd "${root}" && ./lint-blockquotes --help ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  rc=$?
  check_rc 0 "${rc}" "--help exits 0"
  check_contains "${CASE_HOME}/err.log" "usage: lint-blockquotes [dir]" \
    "the usage line is printed for --help"
  finish_case
}

run_case "blockquotes-lint-clean" case_blockquotes_lint_clean
run_case "blockquotes-lint-continuation" case_blockquotes_lint_continuation
run_case "blockquotes-lint-untracked" case_blockquotes_lint_untracked
run_case "blockquotes-lint-usage" case_blockquotes_lint_usage
