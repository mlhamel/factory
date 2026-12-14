#!/usr/bin/env bash
# stub-gh.sh — stateful offline `gh` stand-in for the factory e2e reset
# guard test (#771). offline.sh copies this file to a stub dir as `gh`
# and puts that dir first on PATH, so reset.sh runs with no network and
# no credentials. Every invocation is appended to E2E_STUB_LOG; every
# destructive (-X DELETE) invocation is additionally appended to
# E2E_STUB_DELETE_LOG — the offline cases prove the name guard and the
# validate-before-delete order by counting those lines.
#
# Mutable state lives in E2E_STUB_STATE, populated per case by
# offline.sh:
#   full_name        the repo full_name the stub reports (the case's
#                    wrong/empty/correct value)
#   default_branch   ditto
#   labels           newline-separated label names; DELETE removes
#   files            lines of "<path> <sha>" for existing contents
#
# Only the endpoint shapes reset.sh uses are understood; anything else
# answers like GitHub's not-found, so an escaping or unexpected call is
# loud, not silently swallowed.
set -euo pipefail

STATE="${E2E_STUB_STATE:?E2E_STUB_STATE is required}"
LOG="${E2E_STUB_LOG:?E2E_STUB_LOG is required}"
DLOG="${E2E_STUB_DELETE_LOG:?E2E_STUB_DELETE_LOG is required}"
REPO="mlhamel/factory-e2e"

printf '%s\n' "$*" >>"$LOG"

method=GET
path=
jq_value=
params=()
i=1 # skip $0 — the loop below must walk only the real arguments
while [ "$i" -le "$#" ]; do # i is 1-based: the last arg is $#
  case "${!i}" in
    -X|--method)
      method="${*:$((i + 1)):1}"
      i=$((i + 2))
      ;;
    -f|-F|--field)
      params+=("${*:$((i + 1)):1}")
      i=$((i + 2))
      ;;
    --jq)
      jq_value="${*:$((i + 1)):1}"
      i=$((i + 2))
      ;;
    -*)
      i=$((i + 1)) # --paginate and friends: ignored
      ;;
    *)
      if [ -z "$path" ]; then
        # `gh api <path> …`: the subcommand word itself is not the
        # path — only the first positional after it is.
        if [ "${!i}" != "api" ]; then
          path="${!i}"
        fi
      fi
      i=$((i + 1))
      ;;
  esac
done

case "$method" in
  *DELETE*) printf '%s\n' "$*" >>"$DLOG" ;;
esac

path=${path%%\?*} # drop the ?ref= query stub-side
path=${path#/}

param() { # $1 = key; prints the matching -f key=value or nothing
  local kv
  for kv in "${params[@]:-}"; do
    case $kv in
      "$1="*) printf '%s\n' "${kv#*=}" ;;
    esac
  done | head -n1
}

not_found() {
  printf 'gh: Not Found (HTTP 404)\n' >&2
  exit 1
}

if [ "$path" = "repos/$REPO" ]; then
  case "$jq_value" in
    .full_name)
      cat "$STATE/full_name"
      exit 0
      ;;
    .default_branch)
      cat "$STATE/default_branch"
      exit 0
      ;;
    *)
      not_found
      ;;
  esac
fi

if [ "$path" = "repos/$REPO/labels" ]; then
  if [ "$method" != "GET" ]; then
    not_found
  fi
  case "$jq_value" in
    '.[].name')
      cat "$STATE/labels"
      exit 0
      ;;
    *)
      not_found
      ;;
  esac
fi

if [[ "$path" == "repos/$REPO/labels/"* ]]; then
  if [ "$method" != "DELETE" ]; then
    not_found
  fi
  name=${path#"repos/$REPO/labels/"}
  [ -n "$name" ] || not_found
  tmp=$STATE/labels.tmp.$$
  grep -vFx -- "$name" "$STATE/labels" >"$tmp" || :
  mv -f "$tmp" "$STATE/labels"
  exit 0
fi

if [[ "$path" == "repos/$REPO/contents/"* ]]; then
  rel=${path#"repos/$REPO/contents/"}
  [ -n "$rel" ] || not_found
  sha=$(awk -v p="$rel" '$1 == p { print $2; exit }' "$STATE/files")
  case "$method" in
    GET)
      if [ -z "$sha" ]; then
        not_found
      fi
      case "$jq_value" in
        .sha)
          printf '%s\n' "$sha"
          ;;
        *)
          printf '{"sha":"%s"}\n' "$sha"
          ;;
      esac
      exit 0
      ;;
    DELETE)
      if [ -z "$sha" ]; then
        not_found # deleting a file that is not on the branch
      fi
      want=$(param sha)
      [ "$want" = "$sha" ] || {
        printf 'stub: sha mismatch for %s (on branch %s, payload %s)\n' "$rel" "$sha" "$want" >&2
        exit 1
      }
      branch=$(param branch)
      wantbranch=$(cat "$STATE/default_branch")
      [ "$branch" = "$wantbranch" ] || {
        printf 'stub: branch mismatch for %s (%s != %s)\n' "$rel" "$branch" "$wantbranch" >&2
        exit 1
      }
      tmp=$STATE/files.tmp.$$
      awk -v p="$rel" '$1 != p' "$STATE/files" >"$tmp"
      mv -f "$tmp" "$STATE/files"
      exit 0
      ;;
    *)
      not_found
      ;;
  esac
fi

not_found
