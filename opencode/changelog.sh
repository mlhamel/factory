#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C

# changelog.sh — the changelog fragment folder (towncrier-style).
#
# CHANGELOG.md is never edited by hand: every change adds one fragment in
# changelog.d/ and `changelog.sh aggregate` (make changelog) folds the
# fragments in and deletes them, so parallel PRs stop fighting over the
# same file.
#
# Usage:
#   changelog.sh aggregate    # fold changelog.d/ fragments into CHANGELOG.md
#
# A fragment is named `YYYY-MM-DD-<commithash>.md`; its content is the
# entry block exactly as it should appear in CHANGELOG.md, starting with
# ``- `<hash>` — ``. Fragments group by the date part of their filename:
# a missing `## YYYY-MM-DD` section is created (sections stay
# newest-first), an existing section receives the entries at its top.
# Within one section the new entries are ordered newest commit first
# (`git show -s --format=%ct` of the referenced hash); fragment names
# whose hash does not resolve fold last, ordered by filename. Every line
# already in CHANGELOG.md stays byte-for-byte where it was — nothing
# outside the insertions is rewritten or re-sorted. A fold that inserted
# at least one fragment reflows the result with prettier --write (the
# .prettierrc style: 80-column proseWrap); when prettier is not on PATH
# the fold still succeeds but prints a warning, and a failing prettier
# aborts with a non-zero exit. With no fragments the command is a no-op
# (exit 0); a fragment with a malformed filename, or a body that does
# not start with ``- `<hash>` — `` for the filename's own hash, aborts
# the fold with a non-zero exit. A fragment whose filename hash is not
# reachable from origin/master or HEAD (typically a rebase after the
# fragment was minted) still folds, but with one warning printed to
# stderr per stale fragment.

die() {
  echo "changelog.sh: $*" >&2
  exit 1
}

cmd="${1:-}"
if [ -z "${cmd}" ] || [ "${cmd}" = "-h" ] || [ "${cmd}" = "--help" ]; then
  sed -n '7,34p' "$0"
  exit 0
fi
[ "${cmd}" = "aggregate" ] || die "unknown subcommand: ${cmd} (try changelog.sh aggregate)"
[ -z "${2:-}" ] || die "aggregate takes no arguments"

root="$(git rev-parse --show-toplevel 2>/dev/null || pwd)"
frag_dir="${root}/changelog.d"
changelog="${root}/CHANGELOG.md"
[ -f "${changelog}" ] || die "no CHANGELOG.md at ${root}"

FRAG_NAME_RE='^([0-9]{4}-[0-9]{2}-[0-9]{2})-([0-9a-fA-F]{7,40})\.md$'
SENTINEL_TS=999999999999999
TAB=$'\t'

# A fragment names the commit it describes; a rebase (or amend) after the
# fragment was minted rewrites that commit and the name goes stale. The
# fold stamps the hash anyway — a hard failure would block the whole
# changelog on one stale file — and warns once per stale fragment instead.
warn_stale_hashes() {
  local f base hash t ok targets=()
  if git rev-parse --verify --quiet 'origin/master^{commit}' >/dev/null 2>&1; then
    targets+=(origin/master)
  fi
  if git rev-parse --verify --quiet 'HEAD^{commit}' >/dev/null 2>&1; then
    targets+=(HEAD)
  fi
  [ "${#targets[@]}" -gt 0 ] || return 0
  for f in "$@"; do
    [ -f "${f}" ] || continue
    base="$(basename -- "${f}")"
    hash="${base:11}"
    hash="${hash%.md}"
    ok=0
    if git rev-parse --verify --quiet "${hash}^{commit}" >/dev/null 2>&1; then
      for t in "${targets[@]}"; do
        if git merge-base --is-ancestor "${hash}^{commit}" "${t}" >/dev/null 2>&1; then
          ok=1
          break
        fi
      done
    fi
    if [ "${ok}" -eq 0 ]; then
      echo "changelog.sh: warning: fragment ${base} references ${hash}, which is not reachable from ${targets[*]} — a rebase or amend after the fragment was minted? re-mint the fragment (new filename and lead) and amend the branch tip" >&2
    fi
  done
}

# --- collect fragments -------------------------------------------------------

shopt -s nullglob
frag_files=("${frag_dir}"/*)
shopt -u nullglob
if [ "${#frag_files[@]}" -eq 0 ]; then
  echo "changelog: no fragments in changelog.d/ — nothing to fold"
  exit 0
fi

declare -A BY_DATE=()
f_count=0
for f in "${frag_files[@]}"; do
  [ -f "${f}" ] || continue
  base="$(basename -- "${f}")"
  [[ "${base}" =~ ${FRAG_NAME_RE} ]] || die "malformed fragment name: ${base} (want YYYY-MM-DD-<commithash>.md)"
  f_count=$((f_count + 1))
  date="${BASH_REMATCH[1]}"
  if [ -v "BY_DATE[${date}]" ]; then
    BY_DATE["${date}"]="${BY_DATE["${date}"]}
${f}"
  else
    BY_DATE["${date}"]="${f}"
  fi
done
if [ "${f_count}" -eq 0 ]; then
  echo "changelog: no fragments in changelog.d/ — nothing to fold"
  exit 0
fi
warn_stale_hashes "${frag_files[@]}"

# --- parse CHANGELOG.md ------------------------------------------------------

mapfile -t lines < "${changelog}"
had_nl=0
if [ -s "${changelog}" ]; then
  if [ -z "$(tail -c 1 -- "${changelog}")" ]; then had_nl=1; fi
fi

declare -a headings=() sect_date=()
declare -A SECT_BY_DATE=()
for i in "${!lines[@]}"; do
  if [[ "${lines[i]}" =~ ^##\ ([0-9]{4}-[0-9]{2}-[0-9]{2})$ ]]; then
    headings+=("${i}")
    sect_date+=("${BASH_REMATCH[1]}")
    SECT_BY_DATE["${BASH_REMATCH[1]}"]=$(( ${#headings[@]} - 1 ))
  fi
done

# new_dates: fragment dates with no section, descending; IS_MERGED: dates
# that land in an existing section
declare -a new_dates=()
declare -A IS_MERGED=()
sorted_dates="$(printf '%s\n' "${!BY_DATE[@]}" | sort -r)"
for d in ${sorted_dates}; do
  if [ -v "SECT_BY_DATE[${d}]" ]; then
    IS_MERGED["${d}"]=1
  else
    new_dates+=("${d}")
  fi
done

# --- fold --------------------------------------------------------------------

out=()
if [ "${#headings[@]}" -gt 0 ]; then first_h="${headings[0]}"; else first_h=${#lines[@]}; fi
for ((i = 0; i < first_h; i++)); do out+=("${lines[i]}"); done

emit_entries() { # $@: fragment paths for one date, already ordered
  local f base fl
  for f in "$@"; do
    mapfile -t fl < "${f}"
    base="$(basename -- "${f}")"
    while [ "${#fl[@]}" -gt 0 ] && [ -z "${fl[0]}" ]; do fl=("${fl[@]:1}"); done
    while [ "${#fl[@]}" -gt 0 ] && [ -z "${fl[${#fl[@]}-1]}" ]; do fl=("${fl[@]:0:${#fl[@]}-1}"); done
    [ "${#fl[@]}" -gt 0 ] || die "empty fragment: ${base}"
    local hash="${base:11}"
    hash="${hash%.md}"
    [[ "${fl[0]}" == "- \`${hash}\` — "* ]] \
      || die "fragment ${base} must start with '- \`${hash}\` — '"
    out+=("${fl[@]}" "")
  done
}

emit_new_section() { # $1: date, rest: ordered fragment paths
  local d="${1}"
  shift
  # keep a blank line between whatever precedes the new heading and the
  # heading itself — covers the append-after-last-section seam (a file
  # ending on an entry line) and a preamble without its own trailing
  # blank; a blank already in place is left alone
  if ((${#out[@]} > 0)) && [ -n "${out[${#out[@]} - 1]}" ]; then
    out+=("")
  fi
  out+=("## ${d}" "")
  emit_entries "$@"
}

order_fragments() { # $@: fragment paths for one date (names pre-validated)
  # known commit ts first, newest first (name breaks ties); unresolved
  # hashes last, filename order — deterministic either way
  local f base hash ts known="" unknown=""
  for f in "$@"; do
    base="$(basename -- "${f}")"
    [[ "${base}" =~ ${FRAG_NAME_RE} ]]
    hash="${BASH_REMATCH[2]}"
    if ts="$(git -C "${root}" show -s --format=%ct "${hash}" 2>/dev/null)" && [[ "${ts}" =~ ^[0-9]+$ ]]; then
      known+="${ts}${TAB}${base}${TAB}${f}"$'\n'
    else
      unknown+="${SENTINEL_TS}${TAB}${base}${TAB}${f}"$'\n'
    fi
  done
  {
    if [ -n "${known}" ]; then printf '%s' "${known}" | sort -t"${TAB}" -k1,1nr -k2,2; fi
    if [ -n "${unknown}" ]; then printf '%s' "${unknown}" | sort -t"${TAB}" -k1,1nr -k2,2; fi
  } | cut -f3-
}

merge_into_section() { # $1: heading line idx, $2: body end idx, rest: ordered paths
  local h="${1}" body_end="${2}"
  shift 2
  # insertion point: the first body line that starts an entry ("- "…);
  # with no entries, after the leading blank lines
  local pos="${body_end}" k
  for ((k = h + 1; k < body_end; k++)); do
    if [[ "${lines[k]}" == "- "* ]]; then pos="${k}"; break; fi
  done
  if [ "${pos}" = "${body_end}" ]; then
    pos=$((h + 1))
    while [ "${pos}" -lt "${body_end}" ] && [ -z "${lines[pos]}" ]; do pos=$((pos + 1)); done
  fi
  for ((k = h + 1; k < pos; k++)); do out+=("${lines[k]}"); done
  if [ "${pos}" = "$((h + 1))" ] && [ "${pos}" -lt "${body_end}" ] && [[ "${lines[pos]}" == "- "* ]]; then
    out+=("")
  fi
  emit_entries "$@"
  for ((k = pos; k < body_end; k++)); do out+=("${lines[k]}"); done
}

declare -A EMITTED=()
n_sect=${#headings[@]}
for ((s = 0; s < n_sect; s++)); do
  h="${headings[s]}"
  d="${sect_date[s]}"
  # new sections newer than this one go above its heading, newest first
  for nd in "${new_dates[@]}"; do
    if [ -v "EMITTED[${nd}]" ]; then continue; fi
    if [[ "${nd}" > "${d}" ]]; then
      mapfile -t fs <<< "${BY_DATE[${nd}]}"
      sorted_fs="$(order_fragments "${fs[@]}")"
      mapfile -t fs <<< "${sorted_fs}"
      emit_new_section "${nd}" "${fs[@]}"
      EMITTED["${nd}"]=1
    fi
  done
  body_end=$((s + 1 < n_sect ? headings[s + 1] : ${#lines[@]}))
  if [ -v "IS_MERGED[${d}]" ]; then
    mapfile -t fs <<< "${BY_DATE[${d}]}"
    sorted_fs="$(order_fragments "${fs[@]}")"
    mapfile -t ofs <<< "${sorted_fs}"
    out+=("${lines[h]}")
    merge_into_section "${h}" "${body_end}" "${ofs[@]}"
    EMITTED["${d}"]=1
  else
    out+=("${lines[h]}")
    for ((k = h + 1; k < body_end; k++)); do out+=("${lines[k]}"); done
  fi
done
# sections older than every existing one append at the end, newest first
for nd in "${new_dates[@]}"; do
  if [ -v "EMITTED[${nd}]" ]; then continue; fi
  mapfile -t fs <<< "${BY_DATE[${nd}]}"
  sorted_fs="$(order_fragments "${fs[@]}")"
  mapfile -t fs <<< "${sorted_fs}"
  emit_new_section "${nd}" "${fs[@]}"
  EMITTED["${nd}"]=1
done

# --- atomic write, then fold the fragments off -------------------------------

tmp="$(mktemp "${changelog}.tmp.XXXXXX")"
if [ "${#out[@]}" -gt 0 ]; then
  if [ "${had_nl}" -eq 1 ]; then
    printf '%s\n' "${out[@]}" > "${tmp}"
  else
    ( IFS=$'\n'; printf '%s' "${out[*]}" > "${tmp}" )
  fi
else
  : > "${tmp}"
fi
mv -f -- "${tmp}" "${changelog}"
removed=0
for f in "${frag_files[@]}"; do
  [ -f "${f}" ] || continue
  rm -f -- "${f}"
  removed=$((removed + 1))
done
echo "changelog: folded ${removed} fragment(s) into CHANGELOG.md"

if [ "${removed}" -gt 0 ]; then
  if command -v prettier > /dev/null 2>&1; then
    if ! prettier --write "${changelog}"; then
      die "prettier --write failed; CHANGELOG.md is folded but not reflowed"
    fi
  else
    echo \
      "changelog: WARNING: prettier not on PATH; CHANGELOG.md was folded but not reflowed" \
      >&2
  fi
fi
