#!/usr/bin/env bash
set -euo pipefail

dry_run=0
if [ "${1:-}" = "--dry-run" ]; then dry_run=1; shift; fi
uid="${1:?host uid required}" gid="${2:?host gid required}"
shift 2
[[ "$uid" =~ ^[1-9][0-9]*$ && "$gid" =~ ^[1-9][0-9]*$ ]] || exit 1
[ "$#" -gt 0 ] || exit 1

for root in "$@"; do
  [ -d "$root" ] && [ ! -L "$root" ] || exit 1
  printf 'Ownership scan: %s\n' "$root"
  device="$(stat -c %d -- "$root")"
  find -P "$root" -xdev \( -uid 10001 -o -gid 10001 \) -print0 |
    while IFS= read -r -d '' entry; do
      [ "$(stat -c %d -- "$entry")" = "$device" ] || continue
      if [ "$dry_run" = 1 ]; then
        printf 'legacy %s\n' "$entry"
      else
        chown -h --from=10001 "$uid" -- "$entry"
        chown -h --from=:10001 ":$gid" -- "$entry"
      fi
    done
  find -P "$root" -xdev ! -uid "$uid" ! -uid 10001 -printf 'unchanged owner %U:%G %p\n'
done
