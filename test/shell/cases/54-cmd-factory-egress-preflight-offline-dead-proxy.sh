# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- factory egress (#1227): the host-side egress preflight -----------------
#
# The shell cases drive the real `factory egress` binary in shapes that
# need no live egress (the AGENTS test contract — the Go suite stubs the
# seam, and here the network is refused by construction):
#   dead proxy: HTTPS_PROXY pinned to a port nothing listens on and the
#   runner's own proxy env scrubbed, so every one of the five probes
#   fails to connect instantly — verdict offline, exit 2, in text and
#   --json alike, and no probe lingers past its 4s budget.
#   bogus args: `egress: unknown argument` plus the usage line on
#   stderr, exit 1 — the same rejection every dispatched verb carries.

egress_require_gobuild() {
  # Builds ./cmd/factory like the Makefile does (46-github-app mold):
  # no toolchain at all means the cases skip instead of failing
  # spuriously; a present-but-broken toolchain still fails loudly.
  if [ -x /usr/local/go/bin/go ] || command -v go >/dev/null 2>&1; then
    return 0
  fi
  echo "SKIP: no go toolchain; egress cases require building cmd/factory"
  return 125
}

egress_build_factory() {
  local go out="$1"
  if [ -x /usr/local/go/bin/go ]; then
    go=/usr/local/go/bin/go
  else
    go="$(command -v go)"
  fi
  ( cd "${ROOT}" && CGO_ENABLED=0 "${go}" build -trimpath -o "${out}" ./cmd/factory )
}

case_cmd_factory_egress_offline_dead_proxy() {
  # Propagate the 125 skip: `|| return 0` would count a go-less box as
  # a zero-assertion PASS; the house mold records the SKIP instead
  # (46-github-app-stage.sh's `app_require_gobuild || return $?`).
  egress_require_gobuild || return $?
  new_case
  egress_build_factory "${CASE_BIN}/factory"
  check_rc 0 "$?" "cmd/factory builds"
  # Refuse every probe by construction: a proxy port nothing listens
  # on (127.0.0.1:1 refuses instantly; no probe can outlive its 4s
  # budget). Scrub the box's own proxy env first so only this dead
  # proxy is in play, and NO_PROXY must not exempt the hosts.
  unset HTTP_PROXY HTTPS_PROXY http_proxy https_proxy \
    ALL_PROXY all_proxy NO_PROXY no_proxy || true
  export HTTPS_PROXY="http://127.0.0.1:1"
  local rc
  rc=0
  "${CASE_BIN}/factory" egress \
    > "${CASE_HOME}/text.out" 2> "${CASE_HOME}/text.err" || rc=$?
  check_rc 2 "${rc}" "every probe refused renders the offline verdict (exit 2)"
  check_contains "${CASE_HOME}/text.out" \
    "verdict: offline (exit 2)" "the text report names the offline verdict"
  check_contains "${CASE_HOME}/text.out" \
    "control error" "the offline footer groups the refused control probes"
  check_contains "${CASE_HOME}/text.err" \
    "offline" "the verdict error rides stderr like every verb's die"
  rc=0
  "${CASE_BIN}/factory" egress --json \
    > "${CASE_HOME}/json.out" 2> "${CASE_HOME}/json.err" || rc=$?
  check_rc 2 "${rc}" "--json keeps the offline exit code"
  check_contains "${CASE_HOME}/json.out" \
    '"verdict": "offline"' "the JSON report carries the offline verdict"
  check_contains "${CASE_HOME}/json.out" \
    '"exit_code": 2' "the JSON report carries the documented exit code"
  if command -v python3 >/dev/null 2>&1; then
    python3 - "${CASE_HOME}/json.out" <<'EGRESS_JSON_EOF'
import json, sys
with open(sys.argv[1]) as fh:
    report = json.load(fh)
assert report["verdict"] == "offline", report["verdict"]
assert report["exit_code"] == 2, report["exit_code"]
assert len(report["hosts"]) == 5, len(report["hosts"])
assert {h["status"] for h in report["hosts"]} == {"error"}, report["hosts"]
EGRESS_JSON_EOF
    check_rc 0 "$?" "the JSON report parses with exactly five error rows"
  else
    echo "SKIP: no python3; the egress JSON parse case needs it"
    return 125
  fi
  # Bogus args: the usage line and exit 1 — --json is the only argument.
  rc=0
  "${CASE_BIN}/factory" egress bogus-extra-arg \
    > "${CASE_HOME}/arg.out" 2> "${CASE_HOME}/arg.err" || rc=$?
  check_rc 1 "${rc}" "unknown egress argument exits 1 like every verb"
  check_contains "${CASE_HOME}/arg.err" \
    'egress: unknown argument "bogus-extra-arg"' "the rejection names the argument"
  check_contains "${CASE_HOME}/arg.err" \
    "usage: factory egress" "the rejection carries the egress usage line"
  finish_case
}

run_case "cmd-factory-egress-offline-dead-proxy" case_cmd_factory_egress_offline_dead_proxy
