#!/usr/bin/env bash
# reset.sh — return mlhamel/factory-e2e to its pre-setup baseline so the
# e2e legs always start from a known state (#771).
#
# Semantics (the #771 deliverable):
#   1. Name guard FIRST — reads the repo's full_name via the API and
#      refuses unless it is literally "mlhamel/factory-e2e". There is
#      NO override flag, ever: a repo that answers with some other
#      identity (or an API that answers wrongly) must die here and
#      delete nothing.
#   2. Deletes every label outside GitHub's default set and every file
#      `factory setup` seeds, via plain REST calls. No git client, no
#      force-push — the default-branch ref is never moved.
#   3. Verifies the result (only default labels remain, seeded paths
#      404) and exits 0 only when the repo is genuinely at baseline.
#
# Shared plumbing comes from lib.sh: e2e_gh speaks to GitHub with the
# one minted test-App installation token. With FACTORY_E2E_RESET_OFFLINE=1
# the token call is skipped (offline.sh drives a stubbed `gh` through
# this same script to prove the guard rails offline).

set -euo pipefail

# shellcheck source=lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
e2e_scrub_env

e2e_require_gh || e2e_die "reset: gh is not on PATH — install the GitHub CLI (see test/e2e/README.md)"

# Offline mode keeps a dummy token (the stubbed `gh` never checks it);
# online mode mints once, cached ≤30 min, 0600.
e2e_ensure_token

e2e_info "reset: wiping $FACTORY_E2E_REPO back to its pre-setup baseline"

# ---- 1. name guard --------------------------------------------------
full_name=$(e2e_gh api "repos/$FACTORY_E2E_REPO" --jq .full_name) || {
  e2e_die "reset: cannot reach $FACTORY_E2E_REPO with the GitHub App token — is the e2e test App installed on it? (the name guard has no override)"
}
[ "$full_name" = "$FACTORY_E2E_REPO" ] || {
  e2e_die "reset: refusing — repos/$FACTORY_E2E_REPO reports full_name \"$full_name\", expected \"$FACTORY_E2E_REPO\"; the name guard is unconditional by design"
}

# ---- 2. default branch ----------------------------------------------
branch=$(e2e_default_branch)
[ -n "$branch" ] || e2e_die "reset: $FACTORY_E2E_REPO reports no default_branch — nothing to resolve contents against"
e2e_info "reset: default branch is $branch"

# ---- 3. labels: validate every delete candidate BEFORE deleting ------
# Two passes on the same listing: first validation of every candidate
# name (URL-safety — names go into path segments unencoded), then the
# deletion pass. A bad name must abort before ANY destructive call.
# if-form bodies throughout: a while hands its last executed body
# status to the loop itself, so a bare `[ test ] && continue` on the
# final label would make the loop return 1 and kill this script under
# `set -e`.
labels=$(e2e_label_names) || e2e_die "reset: cannot list labels on $FACTORY_E2E_REPO"
while IFS= read -r name; do
  if [ -z "$name" ]; then continue; fi
  if e2e_label_is_default "$name"; then continue; fi
  if ! e2e_label_is_url_safe "$name"; then
    e2e_die "reset: refusing — label \"$name\" is not URL-safe and will not be used unencoded in a path; delete it by hand once, then re-run reset"
  fi
done <<EOF
$labels
EOF
deleted=0
while IFS= read -r name; do
  if [ -z "$name" ]; then continue; fi
  if ! e2e_label_is_default "$name"; then
    e2e_gh api -X DELETE "repos/$FACTORY_E2E_REPO/labels/$name"
    deleted=$((deleted + 1))
  fi
done <<EOF
$labels
EOF
e2e_info "reset: deleted $deleted non-default label(s)"

# ---- 4. seeded files: DELETE via the Contents API, tolerate already-gone
# GETs the blob sha first; 404 means the file is already absent and is
# not an error. The DELETE carries the required commit message plus the
# sha and the branch — never a force-push of anything.
# shellcheck disable=SC2086  # deliberate word split over the seeded-file list
for rel in $FACTORY_E2E_SEEDED_FILES; do
  sha=""
  if out=$(e2e_gh api "repos/$FACTORY_E2E_REPO/contents/$rel?ref=$branch" --jq .sha 2>&1); then
    sha=$out
  else
    case $out in
      *"404"*) : ;;
      *) printf '%s\n' "$out" >&2; e2e_die "reset: GET $rel on $branch failed" ;;
    esac
  fi
  [ -n "$sha" ] || { e2e_info "reset: $rel already absent from $branch"; continue; }
  e2e_gh api -X DELETE "repos/$FACTORY_E2E_REPO/contents/$rel" \
    -f message="factory-e2e reset: delete seeded file $rel" \
    -f sha="$sha" -f branch="$branch"
  e2e_info "reset: deleted $rel from $branch"
done

# ---- 5. verify --------------------------------------------------------
# Only default labels may remain, and every seeded path must 404.
while IFS= read -r name; do
  if [ -z "$name" ]; then continue; fi
  if ! e2e_label_is_default "$name"; then
    e2e_die "reset: verify failed — label \"$name\" still present after reset"
  fi
done <<EOF
$(e2e_label_names)
EOF
# shellcheck disable=SC2086  # deliberate word split over the seeded-file list
for rel in $FACTORY_E2E_SEEDED_FILES; do
  if out=$(e2e_gh api "repos/$FACTORY_E2E_REPO/contents/$rel?ref=$branch" --jq .sha 2>&1); then
    e2e_die "reset: verify failed — $rel is still on $branch"
  fi
  case $out in
    *"404"*) : ;;
    *) printf '%s\n' "$out" >&2; e2e_die "reset: verify GET $rel failed" ;;
  esac
done

e2e_info "reset: $FACTORY_E2E_REPO verified back to baseline (default labels only, seeded files gone)"
