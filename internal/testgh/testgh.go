package testgh

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const GhStubBody = `if [ "$1" = "--version" ]; then
  echo "gh version ${GH_STUB_VERSION:-2.104.0} (2026-02-14)"
  exit 0
fi
if [ -n "$GH_STUB_LOG" ]; then echo "gh $*" >> "$GH_STUB_LOG"; fi

if [ "$1" = "label" ]; then
  # #1066 provenance engine: the repo-level inventory and the mint.
  # The inventory answers [] unless a test seeds the full list via
  # GH_STUB_LABEL_LIST_JSON (a JSON array of {"name":…}); minting
  # succeeds silently — the drainer's engine is add-only, so an
  # already-minted label is not an error lane here. Unknown label
  # subcommands fall off this arm and share the generic end.
  case "${2:-}" in
    list)   printf '%s' "${GH_STUB_LABEL_LIST_JSON:-[]}" ;;
    create) : ;;
  esac
  exit 0
fi

# #1066 provenance splices: the drainer reads the single-PR REST body
# (gh api repos/<repo>/pulls/<n> --jq .body) and writes it back with
# api … -X PATCH --input <payload>. The GET answers the body-<n> fixture
# when one is seeded — the same seeding the --json body readers use,
# since the REST response carries the same "body" key — and an empty
# body otherwise (an empty body becomes the block alone, never a
# warning lane); the PATCH persists silently. The URL must END in the
# number so the listings (/reviews, /comments, and any query) keep
# their own arms below — grep -Eq anchors the match at the tail.
if [ "$1" = "api" ] && printf '%s' "${2:-}" | grep -Eq '/pulls/[0-9]+$'; then
  n="$(printf '%s' "${2:-}" | sed -E 's#.*/pulls/([0-9]+)$#\1#')"
  if [ "${3:-}" = "-X" ] && [ "${4:-}" = "PATCH" ]; then
    exit 0
  fi
  prog=""
  prev=""
  for a in "$@"; do
    case "$prev" in
      --jq) prog="$a" ;;
    esac
    prev="$a"
  done
  if [ -n "${GH_STUB_DATA:-}" ] && [ -f "${GH_STUB_DATA:?}/body-$n" ]; then
    jq -r "${prog:-.}" "${GH_STUB_DATA:?}/body-$n" 2>/dev/null || true
  else
    printf '%s\n' "${GH_STUB_PR_BODY:-}"
  fi
  exit 0
fi

# #504: before replaying canned graphql fixtures the stub parses the
# document the way GitHub would — brace/paren/bracket balance
# (string-aware), the {/query parse minimum and a 500000-node traversal
# estimate — and refuses what GitHub would refuse, mirroring the
# GH_STUB_GQL_RC loud-degrade path. Reason text is one awk line; a
# clean document prints nothing (empty output plus exit 0).
gql_validate() {
  gql_reason="$(printf '%s' "$1" | awk '
{ q = q $0 "\n" }
END {
  sp = 0
  prod = 1
  budget = 0
  stash = 0
  have = 0
  nsp = 0
  tok = ""
  seen = 0
  expect = ""
  st = 0
  err = ""
  n = length(q)
  i = 1
  while (i <= n && err == "") {
    c = substr(q, i, 1)
    if (st == 1) {
      if (c == "\\") { i = i + 2; continue }
      if (c == "\n") { err = "unterminated string literal"; break }
      if (c == "\"") { st = 0 }
      i++
      continue
    }
    if (st == 2) {
      if (c == "\"" && substr(q, i, 3) == "\"\"\"") { st = 0; i = i + 3 } else { i++ }
      continue
    }
    if (st == 3) {
      if (c == "\n") { st = 0 }
      i++
      continue
    }
    if (c ~ /^[A-Za-z0-9_]$/) { tok = tok c; i++; continue }
    if (tok != "") {
      if (tok ~ /^[0-9]+$/) {
        if (expect == "digits" && sp > 0 && chs[sp] == "(") { wins[sp] = tok + 0 }
        expect = ""
      } else if (tok == "first" || tok == "last") {
        expect = "colon"
      } else {
        expect = ""
        have = 0
      }
      if (!seen) {
        seen = 1
        if (tok != "query" && tok != "mutation" && tok != "subscription") {
          err = "the first token must be { or query/mutation/subscription (got " tok ")"
          break
        }
      }
      if (tok == "nodes") { nsp = 1 } else if (nsp) { nsp = 0 }
      tok = ""
    }
    if (c == " " || c == "\t" || c == "\n" || c == "\r" || c == ",") { i++; continue }
    if (c == "#") { st = 3; i++; continue }
    if (c == "\"") {
      if (substr(q, i, 3) == "\"\"\"") { st = 2; i = i + 3; continue }
      st = 1
      i++
      continue
    }
    if (!seen) {
      if (c != "{") {
        err = "the first token must be { or query/mutation/subscription (got " c ")"
        break
      }
      seen = 1
    }
    if (expect == "colon") {
      if (c == ":") { expect = "digits" } else { expect = "" }
    }
    if (nsp && c != "{") { nsp = 0 }
    if (c == "{") {
      if (nsp) {
        budget = budget + prod
        nsp = 0
        if (budget > 500000) {
          err = "the estimated node count exceeds the 500000 budget"
          break
        }
      }
      sp++
      chs[sp] = "{"
      fac = 1
      if (have) { fac = stash; have = 0 }
      wins[sp] = fac
      prod = prod * fac
    } else if (c == "}") {
      if (sp < 1 || chs[sp] != "{") {
        err = "unbalanced or mismatched closing brace"
        break
      }
      prod = prod / wins[sp]
      sp--
    } else if (c == "(") {
      have = 0
      nsp = 0
      sp++
      chs[sp] = "("
      wins[sp] = 1
    } else if (c == ")") {
      if (sp < 1 || chs[sp] != "(") {
        err = "unbalanced or mismatched closing paren"
        break
      }
      stash = wins[sp]
      have = 1
      sp--
    } else if (c == "[") {
      nsp = 0
      sp++
      chs[sp] = "["
    } else if (c == "]") {
      if (sp < 1 || chs[sp] != "[") {
        err = "unbalanced or mismatched closing bracket"
        break
      }
      sp--
    } else {
      nsp = 0
    }
    i++
  }
  if (err == "") {
    if (st == 1 || st == 2) {
      err = "unterminated string literal"
    } else if (sp > 0) {
      err = "unclosed " chs[sp] " before end of document"
    } else if (!seen) {
      err = "the document is empty"
    }
  }
  if (err != "") {
    print err
    exit 1
  }
}')"
  if [ "$?" -ne 0 ] || [ -n "$gql_reason" ]; then
    printf 'gh: graphql query rejected: %s\n' "${gql_reason:-validator failure}" >&2
    return 4
  fi
  return 0
}
if [ "$1" = "issue" ] && [ "$2" = "artifact" ]; then
  if [ -n "$GH_STUB_ARTIFACT_OUT" ]; then echo "$GH_STUB_ARTIFACT_OUT"; fi
  exit ${GH_STUB_ARTIFACT_RC:-0}
fi
if [ "$1" = "repo" ]; then
  if [ "${GH_STUB_REPO_RC:-0}" != "0" ]; then
    printf 'gh: Could not resolve to a Repository with the name\n' >&2
    exit "$GH_STUB_REPO_RC"
  fi
  printf '%s\n' "${GH_STUB_REPO_VIEW-}"
  exit 0
fi
if [ "$1" = "secret" ]; then
  if [ "${GH_STUB_SECRET_RC:-0}" != "0" ]; then
    printf 'gh: the server refused the secret set\n' >&2
    exit "$GH_STUB_SECRET_RC"
  fi
  exit 0
fi
if [ "$1" = "variable" ]; then
  if [ "${GH_STUB_VARIABLE_RC:-0}" != "0" ]; then
    printf 'gh: the server refused the variable set\n' >&2
    exit "$GH_STUB_VARIABLE_RC"
  fi
  exit 0
fi
if [ "$1" = "pr" ]; then
  fields=""
  prog=""
  prev=""
  for a in "$@"; do
    case "$prev" in
      --json) fields="$a" ;;
      --jq) prog="$a" ;;
    esac
    prev="$a"
  done
  case "${fields:-}" in
    number,state*)
      # #907 label reconcile: the state-all PR listing — the same
      # contract as the issue arm above; no existing pr-list consumer
      # reads the state field, so an unset var ([]) breaks nothing.
      if [ "${GH_STUB_RECON_PRS_RC:-0}" != "0" ]; then
        printf 'gh: API rate limit exceeded for installation\n' >&2
        exit "$GH_STUB_RECON_PRS_RC"
      fi
      printf '%s\n' "${GH_STUB_RECON_PRS:-[]}"
      exit 0
      ;;
    body,url)
      # #884: the drain's post-run body,url lookup can be exercised
      # through its real --jq program: GH_STUB_QUEUE_PR_BODYROWS carries
      # newline-separated {"body":…,"url":…} objects and -s rebuilds the
      # array shape of a gh pr list emit. Opt-in — unset keeps the
      # GH_STUB_PR_URL shortcut carrying every existing fixture.
      # #1064: an opt-in mid-pass scan failure — the session ran, the
      # outcome never got decided — exercises the scan-error artifact
      # attach; the row shortcut stays opt-in too, so the knob sits
      # ahead of it.
      if [ "${GH_STUB_PR_SCAN_RC:-0}" != "0" ]; then
        printf 'gh: API rate limit exceeded for installation\n' >&2
        exit "$GH_STUB_PR_SCAN_RC"
      fi
      if [ -n "${GH_STUB_QUEUE_PR_BODYROWS:-}" ] && [ -n "$prog" ]; then
        printf '%s\n' "$GH_STUB_QUEUE_PR_BODYROWS" | jq -rs "$prog" 2>/dev/null || printf '0\n'
        exit 0
      fi
      printf '%s\n' "${GH_STUB_PR_URL:-}"
      exit 0
      ;;
    number,headRefName*)
      printf '%s\n' "${GH_STUB_QUEUE_PRS:-}"
      exit 0
      ;;
    number,headRefOid)
      # gcConflictsClaims' truth source: one "pr list --json
      # number,headRefOid" row set, verbatim JSON in the var.
      if [ -n "$GH_STUB_QUEUE_PR_HEADS_LOG" ]; then
        echo "pr list $*" >> "$GH_STUB_QUEUE_PR_HEADS_LOG"
      fi
      if [ "${GH_STUB_QUEUE_PR_HEADS_RC:-0}" != "0" ]; then
        printf 'gh: the open-PR list read failed\n' >&2
        exit "$GH_STUB_QUEUE_PR_HEADS_RC"
      fi
      printf '%s\n' "${GH_STUB_QUEUE_PR_HEADS:-}"
      exit 0
      ;;
    mergeStateStatus*)
      if [ "${GH_STUB_MERGE_STATE_RC:-0}" != "0" ]; then
        # A failing read (#1017): the merge-state view dies loudly —
        # stderr matches the rate-limit dialect the live gh API
        # reports — instead of serving a quiet empty body.
        printf 'gh: API rate limit exceeded for installation\n' >&2
        exit "$GH_STUB_MERGE_STATE_RC"
      fi
      head="${GH_STUB_PR_SHA:-}"
      state="${GH_STUB_MERGE_STATE:-}"
      # The seq index file below is per-data-dir shared state: package
      # tests using a merge-state sequence must not run t.Parallel().
      if [ -n "${GH_STUB_MERGE_STATE_SEQ:-}" ] && [ -n "$GH_STUB_DATA" ]; then
        idx="${GH_STUB_DATA}/merge-seq.idx"
        consumed=0
        [ -f "$idx" ] && read -r consumed < "$idx"
        item="$(printf '%s\n' "$GH_STUB_MERGE_STATE_SEQ" | sed -n "$((consumed + 1))p")"
        if [ -n "$item" ]; then
          echo $((consumed + 1)) > "$idx"
          state="${item%%:*}"
          head="${item#*:}"
        fi
      fi
      printf '%s\t%s\n' "$state" "$head"
      exit 0
      ;;
    number)
      printf '%s\n' "${GH_STUB_PR_NUMBERS:-}"
      exit 0
      ;;
    number,author)
      if [ -n "${GH_STUB_QUEUE_PR_AUTHORS:-}" ]; then
        printf '%s\n' "$GH_STUB_QUEUE_PR_AUTHORS"
      elif [ -n "${GH_STUB_PR_NUMBERS:-}" ]; then
        # Legacy fixtures seed plain PR numbers (the listing's only
        # author gate used to be server-side, so the stub ignored it);
        # render them as bot-authored rows so those tests keep their
        # meaning under the Go-side filter.
        printf '%s\n' "$GH_STUB_PR_NUMBERS" | sed "s|$|\t${GH_STUB_PR_BOT_USER:-mlhamel-factory-agent[bot]}|"
      fi
      exit 0
      ;;
    comments)
      printf '%s\n' "${GH_STUB_PR_LAST_COMMENT:-}"
      exit 0
      ;;
    headRefName*)
      printf '%s\n' "${GH_STUB_PR_HEAD-agent-42}"
      exit 0
      ;;
    body*)
      if [ -n "$prog" ]; then
        printf '%s' "${GH_STUB_PR_BODY-Closes #42.}" | jq -Rs '{body: .}' | jq "$prog" 2>/dev/null || printf '0\n'
      else
        printf '%s' "${GH_STUB_PR_BODY-Closes #42.}"
      fi
      exit 0
      ;;
  esac
  search=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --search) search="$2"; break ;;
      *) shift ;;
    esac
  done
  n="$(printf '%s\n' "$search" | sed -E 's/.*#([0-9]+).*/\1/')"
  cat "${GH_STUB_DATA:?}/pr-$n" 2>/dev/null
  exit 0
fi
if [ "$1" = "api" ]; then
  case "$2" in
    graphql)
      # The list path's batched timeline query (#447, #500) and the reap
      # pass's batched claim lookup (#501) share the same -f query=…
      # shape: one -f blob carrying an i<N>: issue(number: N) alias per
      # issue, per-fixture 'label timestamp' lines in gqltimeline-<N>,
      # one JSON pull-request object per line in gqlpr-<N> for the done
      # rows' linked-PR windows (folded under "prs" → "nodes[].subject"
      # when the fixture exists), and — when the query carries
      # comments(last: — one raw comment node from gqlcomment-<N>.
      q=""
      prev=""
      for a in "$@"; do
        # The queue hands over one -f query=… blob (#504): only a
        # query=… value following -f is the document — a trailing
        # -f variables=… or another field must not shadow it.
        case "$prev" in
          -f) case "$a" in query=*) q="${a#query=}" ;; esac ;;
        esac
        prev="$a"
      done
      # #499 knobs: GH_STUB_GQL_ERRORS prints an errors[]-only body
      # (HTTP 200, message JSON-escaped), GH_STUB_GQL_RC≠0 fails the gh
      # call outright — either way the queue must degrade loudly, not
      # silently blank. #504: the extract→validate step runs first, so a
      # malformed document is refused outright (exit 4) even when the
      # knobs are armed.
      if ! gql_validate "$q"; then
        exit 4
      fi
      if [ -n "${GH_STUB_GQL_ERRORS:-}" ]; then
        msg="$(printf '%s\n' "$GH_STUB_GQL_ERRORS" | sed 's/\\/\\\\/g')"
        msg="$(printf '%s\n' "$msg" | sed 's/"/\\"/g')"
        printf '{"errors":[{"message":"%s"}]}\n' "$msg"
        exit 0
      fi
      if [ "${GH_STUB_GQL_RC:-0}" != "0" ]; then
        printf 'gh: the server refused the batched graphql query\n' >&2
        exit "$GH_STUB_GQL_RC"
      fi
      if printf '%s' "$q" | grep -q 'pullRequests('; then
        # The status overview query: the whole snapshot is one fixture.
        # Checked before the subIssues arm — #1134 enriches the
        # trackers alias with subIssues fields, so the snapshot query
        # also contains 'subIssues(' and must not fall into the tree
        # fixture path.
        cat "${GH_STUB_DATA:?}/status-gql.json" 2>/dev/null
        exit 0
      fi
      if printf '%s' "$q" | grep -q 'subIssues('; then
        # #618 show --tree: the wave queries carry an i<N>:
        # issue(number: N) alias per issue plus one level of
        # subIssues(first: — gqltree-<N> is the complete alias value
        # (number, title, state, body, createdAt, labels nodes and the
        # subIssues page with totalCount and node objects). A missing
        # fixture omits the alias, which the tree fetch degrades loudly
        # on — the not-found case. No timeline/pr/comment folding here:
        # the tree query selects none of those fields.
        items=""
        sep=""
        for num in $(printf '%s\n' "$q" | grep -oE 'issue\(number: [0-9]+' | grep -oE '[0-9]+'); do
          fixture="${GH_STUB_DATA:?}/gqltree-$num"
          if [ -f "$fixture" ]; then
            items="$items$sep\"i$num\":$(cat "$fixture")"
            sep=","
          fi
        done
        printf '{"data":{"repository":{%s}}}\n' "$items"
        exit 0
      fi
      if printf '%s' "$q" | grep -qE 'issue\(number: [0-9]+\) \{ state \}'; then
        # #815 blocker-state scan: one i<N>/p<N> alias pair per cited
        # issue or pull request — the number resolves on at most one
        # side (a missing state-<n> means it resolves as neither), so
        # GitHub answers per-alias NOT_FOUND errors[] and gh exits
        # non-zero with the partial document on stdout. The stub
        # imitates that shape faithfully: state-<n> (OPEN/CLOSED/MERGED)
        # drives the resolving i<N> state with p<N> NOT_FOUND, a
        # missing state-<n> is both aliases null with both NOT_FOUNDs.
        # The walk treats an unresolved state as open — fail closed —
        # and must not take the gh exit for a failed scan.
        items=""
        errs=""
        sep=""
        esep=""
        # The dedupe is awk, not sort: the test harness PATH
        # (<TempDir>/stubs) mirrors only sed/cat/jq/sleep/mkdir/grep/awk
        # (stubPath) — sort is not on the stub's PATH, and the numbers
        # loop silently answers an empty document there.
        nums="$(printf '%s\n' "$q" | grep -oE 'issue\(number: [0-9]+\) \{ state \}' | grep -oE '[0-9]+' | awk '!seen[$0]++')"
        for num in $nums; do
          ierr="{\"type\":\"NOT_FOUND\",\"path\":[\"repository\",\"i$num\"],\"message\":\"Could not resolve to an Issue with the number of $num.\"}"
          perr="{\"type\":\"NOT_FOUND\",\"path\":[\"repository\",\"p$num\"],\"message\":\"Could not resolve to a PullRequest with the number of $num.\"}"
          if [ -f "${GH_STUB_DATA:?}/state-$num" ]; then
            # GitHub emits the state as a JSON string; the fixture file
            # carries the bare token (OPEN/CLOSED/MERGED).
            items="$items$sep\"i$num\":{\"state\":\"$(cat "${GH_STUB_DATA:?}/state-$num")\"},\"p$num\":null"
            errs="$errs$esep$perr"
          else
            items="$items$sep\"i$num\":null,\"p$num\":null"
            errs="$errs$esep$ierr,$perr"
          fi
          sep=","
          esep=","
        done
        printf '{"data":{"repository":{%s}},"errors":[%s]}\n' "$items" "$errs"
        exit 1
      fi
      if printf '%s' "$q" | grep -q 'issue(number:'; then
        # #447 folds gqltimeline-<N> 'label timestamp' lines into the
        # labeled nodes. #503: when the query also selects
        # crossReferenced (show's per-issue snapshot), gqlpr-<N> lines
        # 'flag url state [createdAt [mergedAt]]' — flag willclose|nowill
        # — fold into cross nodes willCloseTarget source. #500: when the
        # query also selects CONNECTED_EVENT (the batched list), the
        # same gqlpr-<N> lines are read as one pull-request object per
        # line, wrapped under "prs" subject nodes.
        cross=false
        if printf '%s' "$q" | grep -q 'CrossReferencedEvent'; then
          cross=true
        fi
        prs=false
        if printf '%s' "$q" | grep -q 'CONNECTED_EVENT'; then
          prs=true
        fi
        items=""
        sep=""
        want_comments=false
        if printf '%s' "$q" | grep -q 'comments(last:'; then
          want_comments=true
        fi
        for num in $(printf '%s\n' "$q" | grep -oE 'issue\(number: [0-9]+' | grep -oE '[0-9]+'); do
          events="${GH_STUB_DATA:?}/gqltimeline-$num"
          nodes=""
          nsep=""
          if [ -f "$events" ]; then
            while IFS= read -r ev; do
              [ -n "$ev" ] || continue
              nodes="$nodes$nsep{\"createdAt\":\"${ev#* }\",\"label\":{\"name\":\"${ev%% *}\"}}"
              nsep=","
            done < "$events"
          fi
          item="\"i$num\":{\"labeled\":{\"nodes\":[$nodes]}"
          if [ "$prs" = true ]; then
            prnodes=""
            psep=""
            if [ -f "${GH_STUB_DATA:?}/gqlpr-$num" ]; then
              while IFS= read -r line; do
                [ -n "$line" ] || continue
                prnodes="$prnodes$psep{\"subject\":$line}"
                psep=","
              done < "${GH_STUB_DATA:?}/gqlpr-$num"
            fi
            item="$item,\"prs\":{\"nodes\":[$prnodes]}"
          fi
          if [ "$want_comments" = true ] && [ -f "${GH_STUB_DATA:?}/gqlcomment-$num" ]; then
            item="$item,\"comments\":{\"nodes\":[$(cat "${GH_STUB_DATA:?}/gqlcomment-$num")]}"
          fi
          if [ "$cross" = true ]; then
            cr="${GH_STUB_DATA:?}/gqlpr-$num"
            cnodes=""
            csep=""
            if [ -f "$cr" ]; then
              while IFS= read -r pr; do
                [ -n "$pr" ] || continue
                set -- $pr
                flag="$1"; url="$2"; state="$3"; createdAt="${4:-}"; mergedAt="${5:-}"
                if [ "$flag" = "willclose" ]; then wt="true"; else wt="false"; fi
                cnodes="$cnodes$csep{\"willCloseTarget\":$wt,\"source\":{\"url\":\"$url\",\"state\":\"$state\",\"createdAt\":\"$createdAt\",\"mergedAt\":\"$mergedAt\"}}"
                csep=","
              done < "$cr"
            fi
            item="$item,\"cross\":{\"nodes\":[$cnodes]}"
          fi
          items="$items$sep$item}"
          sep=","
        done
        printf '{"data":{"repository":{%s}}}\n' "$items"
        exit 0
      fi
      if printf '%s' "$q" | grep -q 'pullRequest(number:'; then
        # One pull request's review inputs (#502): reviews, review
        # threads and conversation comments in a single round-trip. A
        # raw reviewgql-<n> fixture wins; otherwise the graphql
        # response is synthesized from the REST-shaped reviews-<n> /
        # prcomments-<n> / issuecomments-<n> fixtures so tests seeding
        # those flow through the one-query path unchanged.
        n="$(printf '%s\n' "$q" | grep -oE 'pullRequest\(number: [0-9]+' | grep -oE '[0-9]+')"
        if [ -f "${GH_STUB_DATA:?}/reviewgql-$n" ]; then
          cat "${GH_STUB_DATA:?}/reviewgql-$n"
          exit 0
        fi
        d="${GH_STUB_DATA:?}"
        rv='[]'; rc='[]'; cv='[]'
        if [ -f "$d/reviews-$n" ]; then
          rv="$(jq -c '[.[] | {databaseId:.id, submittedAt:.submitted_at, body:.body, author:{login:.user.login}}]' "$d/reviews-$n" 2>/dev/null || true)"
          [ -n "$rv" ] || rv='[]'
        fi
        if [ -f "$d/prcomments-$n" ]; then
          rc="$(jq -c '[.[] | {databaseId:.id, createdAt:.created_at, body:.body, path:.path, line:.line, originalLine:.original_line, author:{login:.user.login}}]' "$d/prcomments-$n" 2>/dev/null || true)"
          [ -n "$rc" ] || rc='[]'
        fi
        if [ -f "$d/issuecomments-$n" ]; then
          cv="$(jq -c '[.[] | {databaseId:.id, createdAt:.created_at, body:.body, author:{login:.user.login}}]' "$d/issuecomments-$n" 2>/dev/null || true)"
          [ -n "$cv" ] || cv='[]'
        fi
        jq -n --argjson rv "$rv" --argjson rc "$rc" --argjson cv "$cv" \
          '{data:{repository:{pullRequest:{reviews:{nodes:$rv},reviewThreads:{nodes:($rc | map({comments:{nodes:[.]}}))},comments:{nodes:$cv}}}}}'
        exit 0
      fi
      # #862: the drain pass's pickup scan fetches agent-ready and
      # agent-blocked rows in one graphql call under ready:/blocked:
      # aliases — two issues( fields in one document; #1041 adds the
      # tracked: alias (rows-tracker) for the walk-side tracker skip
      # and #1106 the gated: alias (rows-gated) for the walk-side
      # verification-gate skip.
      # All collections synthesize from the rows-* fixtures with the
      # claimed filter and body-<n> folding the single-collection path
      # below applies; a missing rows file is an empty collection. The
      # status query leaves on its pullRequests( gate above and the
      # blocker-state scan matches issue(number: like the fold, so only
      # the pickup query gets here — gated on the field count (grep
      # -o), since a single-line document makes grep -c count lines,
      # not fields. The counter is a second grep -c, not grep | wc -l:
      # the harness PATH (stubPath) carries no wc, and a failed command
      # substitution would silently drop the branch into the
      # single-collection tail below (the sort-absence lesson from the
      # blocker scan, one tool over).
      if [ "$(printf '%s' "$q" | grep -o 'issues(' | grep -c .)" -ge 2 ]; then
        out='{"data":{"repository":{'
        sep=""
        for rowf in rows-agent-ready rows-agent-blocked rows-tracker rows-gated; do
          case "$rowf" in
            rows-agent-ready) coll="ready" ;;
            rows-agent-blocked) coll="blocked" ;;
            rows-tracker) coll="tracked" ;;
            rows-gated) coll="gated" ;;
          esac
          src="${GH_STUB_DATA:?}/$rowf"
          nodes=""
          if [ -f "$src" ]; then
            if [ -n "${GH_STUB_CLAIMED:-}" ] && [ -f "$GH_STUB_CLAIMED" ]; then
              grep -Fxv -f "$GH_STUB_CLAIMED" "$src" > "$src.gql" 2>/dev/null || true
              src="$src.gql"
            fi
            sep2=""
            while IFS= read -r num; do
              [ -n "$num" ] || continue
              node="{\"number\":$num}"
              bfile="${GH_STUB_DATA:?}/body-$num"
              if [ -f "$bfile" ]; then
                obj="$(jq -c --arg num "$num" 'if (type == "object") and (.body? | type == "string") then {number: ($num|tonumber), body: .body} else empty end' "$bfile" 2>/dev/null)"
                if [ -z "$obj" ]; then
                  obj="$(jq -Rs -c --arg num "$num" '{number: ($num|tonumber), body: .}' "$bfile" 2>/dev/null)"
                fi
                [ -n "$obj" ] && node="$obj"
              fi
              nodes="$nodes$sep2$node"
              sep2=","
            done < "$src"
          fi
          out="$out$sep\"$coll\":{\"nodes\":[$nodes]}"
          sep=","
        done
        out="$out}}}"
        prog=""
        prev=""
        for a in "$@"; do
          case "$prev" in
            --jq) prog="$a" ;;
          esac
          prev="$a"
        done
        printf '%s' "$out" | jq "${prog:-.}" 2>/dev/null || true
        exit 0
      fi
      src="${GH_STUB_DATA:?}/rows-agent-ready"
      if [ -n "${GH_STUB_CLAIMED:-}" ] && [ -f "$GH_STUB_CLAIMED" ]; then
        grep -Fxv -f "$GH_STUB_CLAIMED" "$src" > "$src.gql" 2>/dev/null || true
        src="$src.gql"
      fi
      nodes=""
      sep=""
      while IFS= read -r num; do
        [ -n "$num" ] || continue
        # #815: the pickup scan selects number body — carry the body
        # from body-<n>: a fixture parseable as an object with a string
        # body contributes that body verbatim; anything else (raw
        # markdown, empty file) is string-encoded as-is. Missing fixture
        # keeps the bare number node (blockers parse from no body).
        node="{\"number\":$num}"
        bfile="${GH_STUB_DATA:?}/body-$num"
        if [ -f "$bfile" ]; then
          obj="$(jq -c --arg num "$num" 'if (type == "object") and (.body? | type == "string") then {number: ($num|tonumber), body: .body} else empty end' "$bfile" 2>/dev/null)"
          if [ -z "$obj" ]; then
            obj="$(jq -Rs -c --arg num "$num" '{number: ($num|tonumber), body: .}' "$bfile" 2>/dev/null)"
          fi
          [ -n "$obj" ] && node="$obj"
        fi
        nodes="$nodes$sep$node"
        sep=","
      done < "$src"
      prog=""
      prev=""
      for a in "$@"; do
        case "$prev" in
          --jq) prog="$a" ;;
        esac
        prev="$a"
      done
      printf '{"data":{"repository":{"issues":{"nodes":[%s]}}}}' "$nodes" | jq "${prog:-.}" 2>/dev/null || true
      exit 0
      ;;
    */events)
      n="$(printf '%s\n' "$2" | sed -E 's/.*issues\/([0-9]+)\/events/\1/')"
      prog=""
      prev=""
      for a in "$@"; do
        case "$prev" in
          --jq) prog="$a" ;;
        esac
        prev="$a"
      done
      jq "${prog}" "${GH_STUB_DATA:?}/events-$n" 2>/dev/null || true
      exit 0
      ;;
    *commits/*/check-runs)
      if [ "${GH_STUB_CHECK_RUNS_RC:-0}" != "0" ]; then
        # A failing read (#1017): the check-runs list dies loudly —
        # stderr matches the rate-limit dialect the live gh API
        # reports — instead of serving a quiet empty body.
        printf 'gh: API rate limit exceeded for installation\n' >&2
        exit "$GH_STUB_CHECK_RUNS_RC"
      fi
      printf '%s\n' "${GH_STUB_CHECK_RUNS:-}"
      exit 0
      ;;
    */pulls/*/reviews | */pulls/*/comments | */issues/*/comments | */issues/*/comments?*)
      # GH_STUB_COMMENTS_RC is the rate-limit lever on every listing
      # read of this family (#1133: the team walk's comment-ledger
      # read is a fail-safe boundary — an unread ledger must speak
      # and skip, never expand). Unset keeps every existing behavior.
      if [ "${GH_STUB_COMMENTS_RC:-0}" != "0" ]; then
        printf 'gh: API rate limit exceeded for installation\n' >&2
        exit "$GH_STUB_COMMENTS_RC"
      fi
      # Pagination rides the query: page 1 keeps the base fixture the
      # single-page readers seeded; a later page serves
      # <name>-page<N> when one is seeded and [] when not — the
      # multi-page read's stop lane. The last alternative's ? is a
      # glob one-any-char (dash reads \? as the same thing, not a
      # literal ?): it bites only when a query rides the URL; the
      # bare listing stays on the arm above.
      n="$(printf '%s\n' "$2" | sed -E 's#.*/pulls/([0-9]+)/reviews#reviews-\1#; s#.*/pulls/([0-9]+)/comments#prcomments-\1#; s#.*/issues/([0-9]+)/comments.*#issuecomments-\1#')"
      # The page rides the query, extracted in sed: dash's parser
      # chokes on an unmatched & inside a case pattern, so the [?&]
      # guard lives only in this sed program (per_page=100 alone
      # stays unmatched — the guard wants ? or & right before
      # page=) and an empty result means page 1.
      page="$(printf '%s\n' "$2" | sed -En 's#.*[?&]page=([0-9]+).*#\1#p')"
      case "$page" in '') page=1 ;; esac
      f="${GH_STUB_DATA:?}/${n}"
      if [ "$page" -gt 1 ]; then
        if [ -f "${GH_STUB_DATA:?}/${n}-page$page" ]; then
          f="${GH_STUB_DATA:?}/${n}-page$page"
        else
          printf '[]\n'
          exit 0
        fi
      fi
      prog=""
      prev=""
      for a in "$@"; do
        case "$prev" in
          --jq) prog="$a" ;;
        esac
        prev="$a"
      done
      jq -r "${prog}" "$f" 2>/dev/null || true
      exit 0
      ;;
  esac
  case "$2" in
    */timeline)
      n="$(printf '%s\n' "$2" | sed -E 's/.*issues\/([0-9]+)\/timeline.*/\1/')"
      cat "${GH_STUB_DATA:?}/timeline-$n" 2>/dev/null
      ;;
    */contents/.github/workflows/triage.yml)
      if [ "$3" = "-X" ]; then
        if [ "${GH_STUB_PUT_RC:-0}" != "0" ]; then
          printf 'gh api: the server refused the PUT\n' >&2
          exit "$GH_STUB_PUT_RC"
        fi
        printf '%s\n' '{"content":{"sha":"new-sha"}}'
        exit 0
      fi
      if [ -n "${GH_STUB_CONTENT_JSON:-}" ]; then
        printf '%s\n' "$GH_STUB_CONTENT_JSON"
        exit 0
      fi
      printf 'gh api: GET /contents/.github/workflows/triage.yml: 404 Not Found\n' >&2
      exit 1
      ;;
    *sub_issues*)
      n="$(printf '%s\n' "$2" | sed -E 's#.*/issues/([0-9]+).*#\1#')"
      # #1133: gh api POSTs the sub-issue create contract when the
      # invocation carries an --input file — that is what the team
      # expansion files. One seeded created-issue object answers
      # each POST, in order, from the subissue-create-<parent>
      # fixture; a ride-along index file counts the calls, and the
      # POST's --input payload is seeded beside it so tests can
      # assert on the created body. GH_STUB_SUBISSUE_CREATE_RC is
      # the create failure lever, with the rate-limit phrasing so
      # the walk's refuse-and-retry lane is exercised; the GET legs
      # below keep GH_STUB_SUBISSUES_RC. The reconcile attach's
      # -F sub_issue_id POST keeps its pre-#1133 fall-through serving
      # (gate_test.go drives it) — only --input takes the create leg.
      inputf=""
      prev=""
      for a in "$@"; do
        case "$prev" in
          --input) inputf="$a" ;;
        esac
        prev="$a"
      done
      if [ -n "$inputf" ]; then
        if [ "${GH_STUB_SUBISSUE_CREATE_RC:-0}" != "0" ]; then
          printf 'gh: API rate limit exceeded for installation\n' >&2
          exit "$GH_STUB_SUBISSUE_CREATE_RC"
        fi
        cf="${GH_STUB_DATA:?}/subissue-create-$n"
        if [ ! -f "$cf" ]; then
          printf 'gh: API error: POST sub_issues: no subissue-create-%s fixture\n' "$n" >&2
          exit 1
        fi
        idxf="${GH_STUB_DATA:?}/subissue-create-$n-idx"
        idx=0
        if [ -f "$idxf" ]; then
          idx="$(cat "$idxf")"
        fi
        c="$(jq -c ".[$idx]" "$cf" 2>/dev/null || true)"
        if [ -z "$c" ] || [ "$c" = "null" ]; then
          printf 'gh: API error: POST sub_issues: subissue-create-%s has no entry %s\n' "$n" "$idx" >&2
          exit 1
        fi
        printf '%s\n' "$((idx + 1))" > "$idxf"
        if [ -n "$inputf" ] && [ -f "$inputf" ]; then
          cat "$inputf" > "${GH_STUB_DATA:?}/subissue-create-payload-$n-$idx"
        fi
        printf '%s\n' "$c"
        exit 0
      fi
      # GH_STUB_SUBISSUES_RC is the rate-limit lever, with gh's own
      # phrasing, so the reconcile read's stop lane is exercised.
      if [ "${GH_STUB_SUBISSUES_RC:-0}" != "0" ]; then
        printf 'gh: API rate limit exceeded for installation\n' >&2
        exit "$GH_STUB_SUBISSUES_RC"
      fi
      # Pagination rides the query: page 1 keeps the base fixture, a
      # later page serves subissues-<n>-page<N> when one is seeded
      # and [] when not — the multi-page read's stop lane.
      page="$(printf '%s\n' "$2" | sed -En 's#.*[?&]page=([0-9]+).*#\1#p')"
      case "$page" in '') page=1 ;; esac
      if [ "$page" -gt 1 ]; then
        f="${GH_STUB_DATA:?}/subissues-$n-page$page"
      else
        f="${GH_STUB_DATA:?}/subissues-$n"
      fi
      if [ -f "$f" ]; then
        cat "$f"
      else
        printf '[]\n'
      fi
      ;;
    */issues/comments/*/reactions*)
      # #984: the answer-reaction contract — the GET lists the
      # comment's reactions filtered to content=+1 (fixture
      # reaction-<id>, [] when none is seeded), the POST (--method
      # POST -f content=+1) adds one. GH_STUB_REACT_RC is the
      # failure lever, refusing the POST with gh's own phrasing so
      # the resume flow's log-and-continue lane is exercised.
      id="$(printf '%s\n' "$2" | sed -E 's#.*/issues/comments/([0-9]+)/reactions.*#\1#')"
      prev=""
      method="GET"
      for a in "$@"; do
        case "$prev" in
          --method) method="$a" ;;
        esac
        prev="$a"
      done
      if [ "$method" = "POST" ]; then
        if [ "${GH_STUB_REACT_RC:-0}" != "0" ]; then
          printf 'gh: API rate limit exceeded for installation\n' >&2
          exit "$GH_STUB_REACT_RC"
        fi
        printf '%s\n' '{"id":991,"user":{"login":"mlhamel-factory-agent"},"content":"+1"}'
        exit 0
      fi
      f="${GH_STUB_DATA:?}/reaction-$id"
      if [ -f "$f" ]; then
        cat "$f"
      else
        printf '[]\n'
      fi
      ;;
    */issues/comments/*)
      # GET reads the fixture's body; --method PATCH -f body=… persists
      # it back — the claim-comment updater's whole REST contract.
      id="$(printf '%s\n' "$2" | sed -E 's#.*/issues/comments/([0-9]+)$#\1#')"
      f="${GH_STUB_DATA:?}/claimcomment-$id"
      prev=""
      method="GET"
      for a in "$@"; do
        case "$prev" in
          --method) method="$a" ;;
        esac
        prev="$a"
      done
      if [ "$method" = "PATCH" ]; then
        pb=""
        prev=""
        for a in "$@"; do
          case "$prev" in
            -f) case "$a" in body=*) pb="${a#body=}" ;; esac ;;
          esac
          prev="$a"
        done
        jq -cn --arg b "$pb" '{body: $b}' > "$f"
        exit 0
      fi
      prog=""
      for a in "$@"; do
        case "$prev" in
          --jq) prog="$a" ;;
        esac
        prev="$a"
      done
      jq -r "${prog}" "$f" 2>/dev/null
      exit 0
      ;;
    *)
      prog=""
      prev=""
      for a in "$@"; do
        case "$prev" in
          --jq) prog="$a" ;;
        esac
        prev="$a"
      done
      n="$(printf '%s\n' "$2" | sed -E 's#.*/issues/([0-9]+).*#\1#')"
      jq -r "${prog}" "${GH_STUB_DATA:?}/id-$n" 2>/dev/null
      ;;
  esac
  exit 0
fi
if [ "$1" = "issue" ] && [ "${2:-}" = "comment" ]; then
  # The capture path (#656) needs the URL the real gh prints at claim
  # time; the default carries a deterministic comment ID so tests can
  # seed claimcomment-<id> fixtures to match.
  n="${3:-}"
  # #1040: the comment-failure lever on the reconcile speech — unset
  # keeps every existing comment behavior, a nonzero value speaks gh's
  # generic failure and the caller's failure lane exercises.
  if [ "${GH_STUB_COMMENT_RC:-0}" != "0" ]; then
    printf 'gh: comment failed for issue %s\n' "$n" >&2
    exit "$GH_STUB_COMMENT_RC"
  fi
  if [ -n "${GH_STUB_COMMENT_URL:-}" ]; then
    printf '%s\n' "$GH_STUB_COMMENT_URL"
  else
    printf 'https://github.com/mlhamel/factory/issues/%s#issuecomment-901%s\n' "$n" "$n"
  fi
  exit 0
fi
if [ "$1" = "issue" ] && [ "${2:-}" = "view" ]; then
  n="$3"
  fields=""
  prog=""
  prev=""
  for a in "$@"; do
    case "$prev" in
      --json) fields="$a" ;;
      --jq) prog="$a" ;;
    esac
    prev="$a"
  done
  if [ "${fields:-}" = "comments" ] && [ "$n" = "777" ]; then
    printf 'not-a-number\n'
    exit 0
  fi
  if [ -n "$prog" ]; then
    if [ "$fields" = "comments" ]; then
      jq "$prog" "${GH_STUB_DATA:?}/comments-$n" 2>/dev/null || printf '%s\n' -1
    elif [ "$fields" = "body" ]; then
      jq -Rs '{body: .}' "${GH_STUB_DATA:?}/${fields%%,*}-$n" 2>/dev/null | jq "$prog" 2>/dev/null || true
    else
      jq "$prog" "${GH_STUB_DATA:?}/${fields%%,*}-$n" 2>/dev/null || true
    fi
    exit 0
  fi
  [ -f "${GH_STUB_DATA:?}/view-$n" ] || exit 1
  cat "${GH_STUB_DATA:?}/view-$n"
  exit 0
fi
if [ "$1" = "issue" ] && [ "${2:-}" = "edit" ]; then
  n="${3:-}"
  # #907 label reconcile: the relabel-failure lever, opt-in via the RC
  # var — unset keeps every existing edit behavior. RC 403 speaks gh's
  # rate-limit phrasing (the reconciler's stop-cleanly lane); any other
  # nonzero value a generic failure (the skip-and-continue lane).
  if [ "${GH_STUB_RECON_EDIT_RC:-0}" != "0" ]; then
    if [ "$GH_STUB_RECON_EDIT_RC" = "403" ]; then
      printf 'gh: API rate limit exceeded for issue %s\n' "$n" >&2
    else
      printf 'gh: the label edit for issue %s failed\n' "$n" >&2
    fi
    exit "$GH_STUB_RECON_EDIT_RC"
  fi
  if [ -n "${GH_STUB_CLAIMED:-}" ]; then
    prev=""
    for a in "$@"; do
      if [ "$prev" = "--add-label" ] && [ "$a" = "agent-working" ]; then
        printf '%s\n' "$n" >> "$GH_STUB_CLAIMED"
      fi
      prev="$a"
    done
  fi
  # Transactional relabel, opt-in via the presence of labels-<n> (#325):
  # like real gh, a --remove-label naming a label the issue does not
  # carry aborts the whole edit before anything changes; otherwise the
  # removals and adds are applied and persisted so later view calls (the
  # jq "[.labels[].name]" branch) see the new state.
  removes=""
  adds=""
  prev=""
  for a in "$@"; do
    case "$prev" in
      --remove-label) removes="$removes $a" ;;
      --add-label) adds="$adds $a" ;;
    esac
    prev="$a"
  done
  if { [ -n "$removes" ] || [ -n "$adds" ]; } && [ -f "${GH_STUB_DATA:?}/labels-$n" ]; then
    file="${GH_STUB_DATA:?}/labels-$n"
    jq . "$file" >/dev/null 2>&1 || exit 1
    for r in $removes; do
      if ! jq --arg l "$r" 'any(.labels[]; .name == $l)' "$file" >/dev/null 2>&1; then
        printf 'gh: label %s is not on issue %s\n' "$r" "$n" >&2
        exit 1
      fi
    done
    kept=""
    for l in $(jq -r '.labels[].name' "$file" 2>/dev/null); do
      hit=""
      for r in $removes; do
        [ "$l" = "$r" ] && hit=1
      done
      dup=""
      for k in $kept; do
        [ "$l" = "$k" ] && dup=1
      done
      if [ -z "$hit" ] && [ -z "$dup" ]; then
        kept="$kept $l"
      fi
    done
    for add in $adds; do
      dup=""
      for k in $kept; do
        [ "$add" = "$k" ] && dup=1
      done
      if [ -z "$dup" ]; then
        kept="$kept $add"
      fi
    done
    items=""
    sep=""
    for l in $kept; do
      items="$items$sep{\"name\":\"$l\"}"
      sep=","
    done
    printf '{"labels":[%s]}' "$items" > "$file"
  fi
  # #1040 parent completion: the staged body-file edit persists like the
  # real gh — raw into body-<n>, jq-encoded into view-<n> — so a later
  # reconcile pass reads the flipped boxes and the flip counts as the
  # body's fresh state. Opt-in via the persist lever: default off keeps
  # every existing edit behavior — the flip and resume tests own their
  # body-<n> fixtures, and an unconditional write would clobber them.
  if [ "${GH_STUB_BODY_PERSIST:-0}" = "1" ]; then
    prev=""
    for a in "$@"; do
      if [ "$prev" = "--body-file" ]; then
        cat "$a" > "${GH_STUB_DATA:?}/body-$n"
        jq -Rs '{body: .}' "$a" > "${GH_STUB_DATA:?}/view-$n"
      fi
      prev="$a"
    done
  fi
  exit 0
fi
# #1040 parent lifecycle: the close and reopen arms record their effect —
# the static RECON_ISSUES listing never folds a mutation in, so tests
# assert through the marker files. The RC lever is the close-failure
# lane (403 speaks gh's rate-limit phrasing, like the edit arm above).
if [ "$1" = "issue" ] && [ "${2:-}" = "close" ]; then
  n="${3:-}"
  if [ "${GH_STUB_ISSUE_CLOSE_RC:-0}" != "0" ]; then
    if [ "$GH_STUB_ISSUE_CLOSE_RC" = "403" ]; then
      printf 'gh: API rate limit exceeded for issue %s\n' "$n" >&2
    else
      printf 'gh: the issue close for issue %s failed\n' "$n" >&2
    fi
    exit "$GH_STUB_ISSUE_CLOSE_RC"
  fi
  printf '%s\n' "$n" >> "${GH_STUB_DATA:?}/issue-closes"
  exit 0
fi
if [ "$1" = "issue" ] && [ "${2:-}" = "reopen" ]; then
  n="${3:-}"
  printf '%s\n' "$n" >> "${GH_STUB_DATA:?}/issue-reopens"
  exit 0
fi
if [ "$1" = "search" ] && [ "$2" = "issues" ]; then
  case "$*" in
    *created:*) printf '%s\n' "${GH_STUB_SEARCH_CREATED:-0}" ;;
    *closed:*) printf '%s\n' "${GH_STUB_SEARCH_CLOSED:-0}" ;;
    *state:open*) printf '%s\n' "${GH_STUB_SEARCH_OPEN:-0}" ;;
  esac
  exit 0
fi
if [ "$1" = "issue" ] && [ "$2" = "create" ]; then
  printf '%s\n' "${GH_STUB_TRIAGE_CREATE:-}"
  exit 0
fi
if [ "$1" = "issue" ] && [ "$2" = "list" ]; then
  case "$*" in
    *number,state,title,labels,body*)
      # #907 label reconcile: the state-all issue listing. Literal JSON
      # array in the var, verbatim; unset is an empty repo — the legacy
      # arms below serve their own field sets, so [] cannot shadow an
      # existing consumer. The RC knob is the rate-limit lever, with
      # gh's own phrasing, so the caller's rate-limit lane is exercised.
      if [ "${GH_STUB_RECON_ISSUES_RC:-0}" != "0" ]; then
        printf 'gh: API rate limit exceeded for installation\n' >&2
        exit "$GH_STUB_RECON_ISSUES_RC"
      fi
      printf '%s\n' "${GH_STUB_RECON_ISSUES:-[]}"
      exit 0
      ;;
    *--search*)
      printf '%s\n' "${GH_STUB_TRIAGE_DIGEST:-}"
      exit 0
      ;;
    *--jq*) ;;
    *number,title,labels,body*)
      claimed=""
      if [ -n "${GH_STUB_CLAIMED:-}" ] && [ -f "$GH_STUB_CLAIMED" ]; then
        claimed="$GH_STUB_CLAIMED"
      fi
      for f in "${GH_STUB_DATA:?}"/rows-*; do
        [ -f "$f" ] || continue
        label="${f##*/rows-}"
        while IFS= read -r row; do
          [ -n "$row" ] || continue
          if [ -n "$claimed" ] && grep -Fxq "$row" "$claimed"; then
            continue
          fi
          num="${row%% *}"; num="${num#\#}"
          if [ "$num" = "$row" ]; then
            title="$row"
          else
            title="${row#* }"
          fi
          body=""
          if [ -f "${GH_STUB_DATA:?}/body-$num" ]; then
            body="$(cat "${GH_STUB_DATA:?}/body-$num")"
          fi
          jq -cn --arg n "$num" --arg t "$title" --arg l "$label" --arg b "$body" \
            '{number: ($n | tonumber), title: $t, labels: [{name: $l}], body: $b}'
        done < "$f"
      done | jq -s '.'
      exit 0
      ;;
    *--json*)
      cat "${GH_STUB_DATA:?}/triage-pile.json" 2>/dev/null
      exit 0
      ;;
  esac
fi
label=""; jq=""
while [ $# -gt 0 ]; do
  case "$1" in
    --label)
      if [ -n "$label" ]; then label="$label+$2"; else label="$2"; fi
      shift 2
      ;;
    --jq) jq="$2"; shift 2 ;;
    *) shift ;;
  esac
done
if [ "$jq" = "length" ]; then
  cat "${GH_STUB_DATA:?}/count-$label" 2>/dev/null
  exit 0
fi
if [ "$jq" = ".[].number" ]; then
  cat "${GH_STUB_DATA:?}/numbers-$label" 2>/dev/null
  exit 0
fi
if [ -n "$label" ] && [ -n "$jq" ]; then
  if [ -n "${GH_STUB_CLAIMED:-}" ] && [ -f "$GH_STUB_CLAIMED" ]; then
    grep -Fxv -f "$GH_STUB_CLAIMED" "${GH_STUB_DATA:?}/rows-$label" 2>/dev/null || true
    exit 0
  fi
  cat "${GH_STUB_DATA:?}/rows-$label" 2>/dev/null
  exit 0
fi
exit 0`

func StubBin(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func StubGh(t *testing.T, dir string) {
	t.Helper()
	StubBin(t, dir, "opencode", "exit 0")
	StubBin(t, dir, "gh", GhStubBody)
}

func StubOpencode(t *testing.T, dir string) {
	t.Helper()
	StubBin(t, dir, "opencode",
		`if [ -n "$STUB_OPENCODE_LOG" ]; then echo "opencode $*" >> "$STUB_OPENCODE_LOG"; fi
if [ -n "$STUB_OPENCODE_ECHO" ]; then echo "$STUB_OPENCODE_ECHO"; fi
if [ -n "$STUB_OPENCODE_SLEEP" ]; then sleep "$STUB_OPENCODE_SLEEP" >/dev/null 2>&1; fi
exit ${STUB_OPENCODE_RC:-0}`)
}

func GhData(t *testing.T) string {
	t.Helper()
	data := t.TempDir()
	t.Setenv("GH_STUB_DATA", data)
	return data
}

const labelsFixtureShape = `{"labels":[{"name":…}]}`

// The labels-<n> fixture contract, stated once where fixtures are
// written: the issue-view stub feeds a labels-<n> file to the caller's
// --jq program, so the file must carry gh's `issue view` response
// shape — the root must be an object and "labels" an array, the check
// #403 specifies. The canonical file carries gh's exact shape,
// e.g. `{"labels":[{"name":"agent-done"}]}` (an empty array for an
// unlabeled issue); anything else — a bare array, null, or a missing
// "labels" key — breaks silently downstream (RelabelIssue saw empty
// labels in #325), so the shape is validated at write time and the
// offending file is named.
func validateLabelsFixture(name, content string) error {
	hint := "labels-<n> fixtures must carry gh's view shape " + labelsFixtureShape
	var root map[string]json.RawMessage
	if err := json.Unmarshal([]byte(content), &root); err != nil {
		return fmt.Errorf("%s: %s; the root is not an object (%v)", name, hint, err)
	}
	raw, ok := root["labels"]
	if !ok || string(raw) == "null" {
		return fmt.Errorf("%s: %s; \"labels\" is missing or null", name, hint)
	}
	var labels []json.RawMessage
	if err := json.Unmarshal(raw, &labels); err != nil {
		return fmt.Errorf("%s: %s; \"labels\" is not an array (%v)", name, hint, err)
	}
	return nil
}

func WriteStubData(t *testing.T, dir, name, content string) {
	t.Helper()
	if strings.HasPrefix(name, "labels-") {
		if err := validateLabelsFixture(name, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
