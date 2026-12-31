# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- cmd/factory Go sign e2e --------------------------------------------------
#
# The banner * cases drive banner.sh; these drive the Go binary's
# (internal/banner) sign through the real cmd/factory build so the
# showSign(os.Stdout) + topUsage wiring in main.go's bare-invocation branch
# cannot drift silently. The gate's Go unit tests stub isTTY; here the real
# terminal probe runs under script(1) (see require_ptty) or with stdout
# piped, so only genuine TTY/NO_COLOR behavior passes. The pty shapes the
# assertable bytes: script merges stdout+stderr, so a stderr-only claim
# (unknown verb) redirects stderr into a file inside the pty, and every
# byte-compare strips the pty's CR line endings first (verified matrix from
# the #202/#215 sessions: 7 ESC-bearing lines, 18 hits of `38;5;2..`, usage
# right after the tagline). Embedding CASE_HOME paths inside the `script -c`
# strings is safe because CASE_HOME is a bare mktemp path: no spaces,
# metacharacters or quotes. The ESC/palette counts double as a regression
# lock on the #202 steampunk palette: they break the moment a glyph color
# code changes.

require_gobuild() {
  # The cases build ./cmd/factory like the Makefile does. No go toolchain
  # at all means the cases skip instead of failing spuriously; a present
  # but broken toolchain still fails the build loudly (a wrong version
  # against go.mod is a real failure, not a missing prerequisite).
  if [ -x /usr/local/go/bin/go ] || command -v go >/dev/null 2>&1; then
    return 0
  fi
  echo "SKIP: no go toolchain; factory-sign cases require building cmd/factory"
  return 125
}

build_factory() {
  # Builds ./cmd/factory like the Makefile's build rule; the subshell is
  # the last command, so the build's exit status is the function's —
  # callers must check_rc it immediately.
  local go out="$1"
  if [ -x /usr/local/go/bin/go ]; then
    go=/usr/local/go/bin/go
  else
    go="$(command -v go)"
  fi
  ( cd "${ROOT}" && CGO_ENABLED=0 "${go}" build -trimpath -o "${out}" ./cmd/factory )
}

check_zero_esc() {
  local file="$1" desc="$2" count
  count="$(grep -c "$(printf '\033')" "${file}")"
  if [ "${count}" -eq 0 ]; then
    return 0
  fi
  echo "  FAIL: ${desc} (want zero ANSI escapes, got ${count} lines)" >&2
  CASE_FAILED=1
}

check_count() {
  local file="$1" re="$2" options="$3" want="$4" desc="$5" got
  if [ "${options}" = "-o" ]; then
    got="$(grep -oE -- "${re}" "${file}" | awk '{ n += 1 } END { print n + 0 }')"
  else
    got="$(grep -cE -- "${re}" "${file}")"
  fi
  if [ "${got}" = "${want}" ]; then
    return 0
  fi
  echo "  FAIL: ${desc} (want ${want}, got ${got})" >&2
  CASE_FAILED=1
}

case_factory_sign_plain() {
  new_case
  require_gobuild
  build_factory "${CASE_HOME}/factory"
  check_rc 0 "$?" "cmd/factory builds"
  # Bare invocation with stdout captured: the sign is suppressed and stdout
  # carries exactly the plain topUsage text — byte-identical to `factory -h`.
  "${CASE_HOME}/factory" > "${CASE_HOME}/bare.out" 2> "${CASE_HOME}/bare.err"
  check_rc 2 "$?" "bare invocation exits 2 with stdout captured"
  check_empty "${CASE_HOME}/bare.err" "bare invocation writes nothing to stderr"
  check_not_contains "${CASE_HOME}/bare.out" "agent canvas" "captured bare invocation renders no sign"
  "${CASE_HOME}/factory" -h > "${CASE_HOME}/help.out" 2> "${CASE_HOME}/help.err"
  check_rc 0 "$?" "-h exits 0 with stdout captured"
  if cmp -s "${CASE_HOME}/bare.out" "${CASE_HOME}/help.out"; then
    :
  else
    echo "  FAIL: captured bare output is not the plain topUsage (-h) text" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_factory_sign_pty() {
  new_case
  require_ptty
  require_gobuild
  build_factory "${CASE_HOME}/factory"
  check_rc 0 "$?" "cmd/factory builds"
  # Bare invocation on a real pty: terminal probe runs for true, so the
  # 6 glyph rows plus the tagline carry their sign escapes and the
  # grouped #697 help follows — group labels and command names in the
  # Heading role, the flags tail and pointer lines dim, usage and
  # description plain behind the plain first usage line, and the
  # process keeps its routing exit 2. The color-positive runs strip the
  # invoking session's NO_COLOR (the #1143 pty_render contract: the
  # render must hold independently of the driving shell's environment;
  # the NO_COLOR contract runs below set their own value inline).
  env -u NO_COLOR script -qec "\"${CASE_HOME}/factory\"" /dev/null > "${CASE_HOME}/bare.raw"
  check_rc 2 "$?" "bare invocation exits 2 on a pty"
  tr -d '\r' < "${CASE_HOME}/bare.raw" > "${CASE_HOME}/bare.log"
  check_contains "${CASE_HOME}/bare.log" "agent canvas" "the sign renders on a pty"
  check_line_order "${CASE_HOME}/bare.log" "agent canvas" "usage: factory {setup|triage|changelog}" "plain usage follows the tagline"
  # #202/#697 verification matrix: 13 ESC-bearing lines — the sign's
  # 6 glyph rows + tagline (the tagline's 90m carries no 38;5) plus the
  # help's 6 colored lines (flags tail, 3 group rows, 2 pointers), all
  # 12 38;5 lines; 47 hits of 38;5;2.. (the warm 2xx codes: sign's
  # f/a/y at 18 — 3 per row x 6 rows — plus the help's 29 spans: 1 flag
  # tail + 26 command/label tokens across the 3 group rows + 2 pointer
  # lines).
  check_count "${CASE_HOME}/bare.log" "$(printf '\033')" "" 13 "6 glyph rows + tagline + 6 help lines carry escapes"
  check_count "${CASE_HOME}/bare.log" '38;5;' "" 12 "exactly the 6 glyph rows and 6 help lines use the 38;5 palette"
  check_count "${CASE_HOME}/bare.log" '38;5;2..' "-o" 47 "warm codes hit 18 times in the sign, 29 in the help"
  # `factory -h` on a pty is colored now: the grouped help with its
  # Heading/Dim spans — usage line and description plain, groups in
  # daily/manual/admin order, the per-command pointer present — and
  # exit 0, still without the sign.
  env -u NO_COLOR script -qec "\"${CASE_HOME}/factory\" -h" /dev/null > "${CASE_HOME}/help.raw"
  check_rc 0 "$?" "-h exits 0 on a pty"
  tr -d '\r' < "${CASE_HOME}/help.raw" > "${CASE_HOME}/help.log"
  check_contains "${CASE_HOME}/help.log" "usage: factory {setup|triage|changelog}" "-h prints the usage"
  check_count "${CASE_HOME}/help.log" "$(printf '\033')" "" 6 "help on a pty carries exactly its 6 colored lines"
  check_count "${CASE_HOME}/help.log" '38;5;2..' "-o" 29 "help tokens wear 29 warm-code spans"
  check_line_order "${CASE_HOME}/help.log" "daily:" "manual:" "admin:" "groups render in daily/manual/admin order"
  check_contains "${CASE_HOME}/help.log" "try 'factory <command> --help'" "-h points at the per-command help"
  # NO_COLOR=1 on a pty: the gate closes for both the sign and the
  # help — bare is the sign-suppressed plain topUsage and NO_COLOR -h
  # the same help, the two byte-identical once the pty CRs are stripped.
  script -qec "NO_COLOR=1 \"${CASE_HOME}/factory\"" /dev/null > "${CASE_HOME}/nocolor.raw"
  check_rc 2 "$?" "NO_COLOR=1 bare invocation exits 2 on a pty"
  tr -d '\r' < "${CASE_HOME}/nocolor.raw" > "${CASE_HOME}/nocolor.log"
  check_zero_esc "${CASE_HOME}/nocolor.log" "NO_COLOR suppresses sign and help color on a pty"
  script -qec "NO_COLOR=1 \"${CASE_HOME}/factory\" -h" /dev/null > "${CASE_HOME}/nc-help.raw"
  check_rc 0 "$?" "NO_COLOR=1 -h exits 0 on a pty"
  tr -d '\r' < "${CASE_HOME}/nc-help.raw" > "${CASE_HOME}/nc-help.log"
  check_zero_esc "${CASE_HOME}/nc-help.log" "NO_COLOR -h on a pty stays plain"
  if cmp -s "${CASE_HOME}/nocolor.log" "${CASE_HOME}/nc-help.log"; then
    :
  else
    echo "  FAIL: NO_COLOR bare output is not the plain topUsage (-h) text" >&2
    CASE_FAILED=1
  fi
  # Unknown verb: usage lands on stderr (redirected out of the pty so it is
  # assertable); stdout stays empty — a wrongly rendered sign would show.
  env -u NO_COLOR script -qec "\"${CASE_HOME}/factory\" bogus 2>\"${CASE_HOME}/bogus.err\"" /dev/null > "${CASE_HOME}/bogus.raw"
  check_rc 2 "$?" "unknown verb exits 2 on a pty"
  check_empty "${CASE_HOME}/bogus.raw" "unknown verb renders nothing on pty stdout"
  check_contains "${CASE_HOME}/bogus.err" "usage: factory {setup|triage|changelog}" "unknown verb prints usage on stderr"
  check_not_contains "${CASE_HOME}/bogus.err" "agent canvas" "no sign on stderr"
  finish_case
}
