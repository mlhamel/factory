#!/usr/bin/env bash
# banner.sh — the shared "factory" sign and ANSI palette for this repo.
#
# One cosmetic header for every user-facing command: convenience scripts
# (setup.sh, opencode/*.sh, apt/*.sh, opencode/bin/*) source this file and
# call show_banner(); openhands.sh sources it for the palette and its own
# sign; the Makefile's help target prints it by sourcing this file, and
# `make show-banner` runs it on demand.
#
# The gate keeps captured output plain: the sign renders only on an
# interactive TTY (never in pipes or tests) and is skipped entirely under
# NO_COLOR. Once rendered it exports FACTORY_SIGN_SHOWN, so a chained
# bootstrap (setup.sh -> install.sh -> ...) shows the sign exactly once.
# Sourcing is safe under `set -euo pipefail`: no shell options are changed,
# and the C_* palette is always defined (and exported) so callers expand it
# unconditionally and subshells inherit it.

if [[ -t 1 && -z "${NO_COLOR:-}" ]]; then
  export C_RESET=$'\033[0m'
  export C_OK=$'\033[38;5;46m'
  export C_WARN=$'\033[38;5;208m'
  export C_ERR=$'\033[38;5;196m'
  export C_STEP=$'\033[38;5;51m'
else
  export C_RESET="" C_OK="" C_WARN="" C_ERR="" C_STEP=""
fi

_banner_frame() {
  # $@: one 256-color code per letter (7). Prints the sign's 6 rows with
  # each letter tinted by its code.
  local row letter index color line=""
  for ((row = 0; row < 6; row++)); do
    for ((letter = 0; letter < 7; letter++)); do
      index=$((letter + 1))
      color="${!index}"
      line+="\033[38;5;${color}m${FACTORY_GLYPHS[$((letter * 6 + row))]}\033[0m"
    done
    printf '%b\n' "$line"
    line=""
  done
}

# The sign glyphs, column-major: FACTORY_GLYPHS[letter * 6 + row] holds the
# row of that letter, 6 rows for each of the 7 letters (f a c t o r y).
FACTORY_GLYPHS=(
  ' ███████╗' ' ██╔════╝' ' █████╗  ' ' ██╔══╝  ' ' ██║     ' ' ╚═╝     '
  ' █████╗ ' '██╔══██╗' '███████║' '██╔══██║' '██║  ██║' '╚═╝  ╚═╝'
  ' ██████╗ ' '██╔════╝ ' '██║      ' '██║      ' '╚██████╗ ' ' ╚═════╝ '
  '████████╗ ' '╚══██╔══╝ ' '   ██║    ' '   ██║    ' '   ██║    ' '   ╚═╝    '
  ' ██████╗ ' '██╔═══██╗' '██║   ██║' '██║   ██║' '╚██████╔╝' ' ╚═════╝ '
  '██████╗ ' '██╔══██╗' '██████╔╝' '██╔══██╗' '██║  ██║' '╚═╝  ╚═╝'
  '██╗   ██╗' '╚██╗ ██╔╝' ' ╚████╔╝ ' '  ╚██╔╝  ' '   ██║   ' '   ╚═╝   '
)

show_banner() {
  # Also skip when a parent of this invocation tree already showed the
  # sign (exported FACTORY_SIGN_SHOWN): chained scripts stay silent.
  if [[ "${FACTORY_SIGN_SHOWN:-0}" == "1" ]] \
    || [[ ! -t 1 ]] || [[ -n "${NO_COLOR:-}" ]]; then
    return 0
  fi
  local -a lit=(220 214 178 173 137 124 240) frame
  local i turn
  for ((turn = 0; turn < 7; turn++)); do
    frame=()
    for ((i = 0; i < 7; i++)); do
      if ((i < turn)); then
        frame+=("${lit[$i]}")
      else
        frame+=(238)
      fi
    done
    _banner_frame "${frame[@]}"
    printf '\033[6A'
    sleep 0.07 2>/dev/null || true
  done
  _banner_frame "${lit[@]}"
  printf '\033[90m· agent canvas ·\033[0m\n\n'
  export FACTORY_SIGN_SHOWN=1
}

if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
  show_banner
fi
