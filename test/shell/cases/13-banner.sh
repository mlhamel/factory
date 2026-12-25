# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- banner.sh --------------------------------------------------------------

# require_ptty — the sign's animation and once-per-run guard only run on an
# interactive TTY; hosts without script(1) (used to fake one) skip instead
# of failing spuriously (rc 125, caught by run_case).
require_ptty() {
  if command -v script >/dev/null 2>&1; then
    return 0
  fi
  echo "SKIP: script(1) not installed; banner TTY cases require it"
  return 125
}

# pty_render — the TTY rendering asserts below must hold independently of the
# invoking session's environment (issue #1143): banner's palette gate is
# NO_COLOR-unset, so a driving shell that exports NO_COLOR=1 suppresses the
# sign by design and turns the render asserts red for reasons the tree under
# test does not own. The strip belongs here, not to session-shape discipline.
# The NO_COLOR contract cases set their own value inline and stay untouched.
pty_render() {
  env -u NO_COLOR script "$@"
}

case_banner_nontty_silent() {
  new_case
  # Direct execution in a pipe: captured output must stay plain, exit 0.
  ./banner.sh > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "banner.sh exits 0 in a pipe"
  check_empty "${CASE_HOME}/out.log" "banner.sh prints nothing when stdout is not a TTY"
  # Sourcing must be safe under the suite's strict options and expose the
  # palette + hook even when the sign is off (standalone-copy fallback
  # depends on both).
  bash -c 'set -euo pipefail; . ./banner.sh; printf "%s" "${C_OK}"' \
    > "${CASE_HOME}/sourced.log" 2>&1
  check_rc 0 "$?" "sourcing banner.sh is safe under set -euo pipefail"
  bash -c '. ./banner.sh; type show_banner >/dev/null 2>&1 && printf ok' \
    > "${CASE_HOME}/hook.log" 2>&1
  check_rc 0 "$?" "sourcing banner.sh defines show_banner"
  check_contains "${CASE_HOME}/hook.log" "ok" "show_banner is callable after sourcing"
  finish_case
}

case_banner_tty_renders() {
  new_case
  require_ptty
  # On a fake TTY the animated sign renders, then settles (the tail of the
  # animation keeps the last frame rows, so the tagline proves we got past
  # the early frames rather than a half-drawn one). The render itself must
  # not inherit the caller's NO_COLOR (issue #1143): pty_render strips it.
  pty_render -qec './banner.sh' /dev/null > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "banner.sh exits 0 on a TTY"
  check_contains "${CASE_HOME}/out.log" "agent canvas" "the sign renders on a TTY"
  # NO_COLOR kills it entirely, even on a TTY. Banner's own exit status is
  # captured before the pipe's tr rewrites (or hides) it.
  script -qec 'NO_COLOR=1 ./banner.sh' /dev/null > "${CASE_HOME}/nocolor.raw.log"
  check_rc 0 "$?" "NO_COLOR run exits 0"
  tr -d '\r' < "${CASE_HOME}/nocolor.raw.log" > "${CASE_HOME}/nocolor.log"
  check_empty "${CASE_HOME}/nocolor.log" "NO_COLOR suppresses the sign on a TTY"
  finish_case
}

case_banner_steampunk_palette() {
  new_case
  require_ptty
  # Palette audit of the animated render: the lit letters use only warm
  # steampunk metal codes (gold..iron grey) and the old rainbow trio —
  # green 46, cyan 51, magenta 201 — is gone.
  pty_render -qec './banner.sh' /dev/null > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "banner.sh exits 0 on a TTY"
  local codes c
  codes="$(grep -oE '38;5;[0-9]+' "${CASE_HOME}/out.log" | cut -d ';' -f3 | sort -u | tr '\n' ' ')"
  for c in 46 51 201; do
    case " ${codes} " in
      *" ${c} "*)
        echo "  FAIL: sign still uses banned rainbow code ${c}" >&2
        CASE_FAILED=1
        ;;
    esac
  done
  # Every letter still lights up — all seven steampunk codes plus the unlit
  # grey 238 must appear across the animation.
  for c in 220 214 178 173 137 124 240 238; do
    case " ${codes} " in
      *" ${c} "*) ;;
      *)
        echo "  FAIL: sign never lights steampunk code ${c}" >&2
        CASE_FAILED=1
        ;;
    esac
  done
  finish_case
}

case_banner_guard_shows_once() {
  new_case
  require_ptty
  # Chained scripts share the exported FACTORY_SIGN_SHOWN flag: a child
  # that banners after its parent stays silent, so a full bootstrap shows
  # the sign exactly once per invocation tree.
  pty_render -qec "bash -c '. ./banner.sh; show_banner; bash -c \". ./banner.sh; show_banner; echo child-done\"; echo parent-done'" /dev/null \
    > "${CASE_HOME}/chain.log" 2>&1
  check_rc 0 "$?" "chained banners exit 0"
  local count
  count="$(grep -cF 'agent canvas' "${CASE_HOME}/chain.log")"
  if [ "${count}" -ne 1 ]; then
    echo "  FAIL: chained scripts print the sign exactly once (got ${count})" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_banner_make_help() {
  new_case
  require_ptty
  # `make help` is not script-backed: the Makefile prints the sign itself.
  # The strip keeps the assert independent of the caller's NO_COLOR.
  pty_render -qec 'make help' /dev/null > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "make help exits 0 on a TTY"
  local count
  count="$(grep -cF 'agent canvas' "${CASE_HOME}/out.log")"
  if [ "${count}" -ne 1 ]; then
    echo "  FAIL: make help prints the sign exactly once (got ${count})" >&2
    CASE_FAILED=1
  fi
  finish_case
}
