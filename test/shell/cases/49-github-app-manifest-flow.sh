# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- the #1011 GitHub App manifest flow on the demo API stub -----------------
#
# test/e2e/demo/api-server.py stands in for the github.com side of
# `factory setup` pairing: GET/POST /settings/apps/new (the manifest
# form plus the consent wall) and POST /app-manifests/<code>/conversions
# (the single-use registration-code swap). The real binary cannot drive
# those moves itself — its conversions POST targets the hardwired
# setupAPIBase (https://api.github.com, setup_githubapp.go) — so this
# case walks factory's exact HTTP walk with curl as the surrogate
# consumer. POSTing the manifest IS the consent stand-in; the pinned
# 302 carries code + the echoed state in the shape factory's callback
# compare accepts.
#
# The converted pair is then consumed the way factory consumes it: the
# pair id/bot-user land in the github-app.conf lines factory reads
# (GITHUB_APP_ID / QUEUE_BOT_USER, the appConfRecordLine KEY=VALUE
# idiom), the converted PEM becomes GITHUB_APP_KEY_FILE, and the demo
# gh-app-token wrapper mints a live RS256 JWT from exactly that
# recorded key — the stub's jwt_ok verifies it against the demo pub
# key, so "the converted credentials are literal" is a crypto
# assertion, not a string compare. The /app App-identity reads use the
# same mint (an installation token is a different bearer and the stub
# 401s it, like real GitHub).
#
# Two full pairing runs land on one App: a fresh registration code
# each time, the same converted pair on record every run, and a burned
# code swapped twice is a loud 410 — a replayed pairing can never mint
# a second App. The existing legs keep answering through the same
# server: /ping, the labels list, the installation-token mint.

demo_require_tools() {
  # The case drives the pair ceremony (openssl), the surrogate walk
  # (curl) and JSON assertions (python3); without them it skips instead
  # of failing spuriously.
  if command -v openssl >/dev/null 2>&1 \
    && command -v curl >/dev/null 2>&1 \
    && command -v python3 >/dev/null 2>&1; then
    return 0
  fi
  echo "SKIP: openssl/curl/python3 all required; the manifest-flow case drives the demo stub pair ceremony"
  return 125
}

# check_eq want got desc — run.sh has no equality check (46 inlines its
# count check the same way).
check_eq() {
  local want="$1" got="$2" desc="$3"
  if [ "${want}" = "${got}" ]; then
    return 0
  fi
  echo "  FAIL: ${desc} (want '${want}', got '${got}')" >&2
  CASE_FAILED=1
}

# demo_mint_jwt <key> <iss> <out> — the gh-app-token wrapper's exact
# openssl RS256 mint shape, for the App-identity reads the stub's
# /app routes JWT-gate (iss must be the App id as a string, the
# signature must open under the demo pub key).
demo_mint_jwt() {
  local key="$1" iss="$2" out="$3" now header payload body sig
  now=$(date +%s)
  header=$(printf '{"alg":"RS256","typ":"JWT"}' |
    openssl base64 -A | tr '+/' '-_' | tr -d '=\n')
  payload=$(printf '{"iat":%s,"exp":%s,"iss":"%s"}' \
    "$((now - 60))" "$((now + 540))" "${iss}" |
    openssl base64 -A | tr '+/' '-_' | tr -d '=\n')
  body="${header}.${payload}"
  sig=$(printf '%s' "${body}" |
    openssl dgst -sha256 -sign "${key}" -binary |
    openssl base64 -A | tr '+/' '-_' | tr -d '=\n')
  printf '%s.%s\n' "${body}" "${sig}" > "${out}"
}

# surrogate_record <conv.json> — the record side a consumer performs
# after the conversion step: the App id + bot user into the conf file
# factory reads (GITHUB_APP_CONF's default path) and the converted PEM
# onto the key file GITHUB_APP_KEY_FILE names. Idempotent — run 2
# re-records the same pair, and the case proves both files unchanged.
surrogate_record() {
  local conf_dir="${HOME}/.config/openhands"
  mkdir -p "${conf_dir}"
  chmod 700 "${conf_dir}"
  printf 'GITHUB_APP_ID=771\nQUEUE_BOT_USER=mlhamel-factory-agent[bot]\n' \
    > "${conf_dir}/github-app.conf"
  chmod 600 "${conf_dir}/github-app.conf"
  python3 -c 'import json, sys
src, dst = sys.argv[1], sys.argv[2]
with open(dst, "w", encoding="utf-8") as f:
    f.write(json.load(open(src, encoding="utf-8"))["pem"])' \
    "$1" "${GITHUB_APP_KEY_FILE}"
}

case_demo_app_manifest_flow() {
  demo_require_tools || return $?
  new_case
  # Same scrub as the 46 shapes: drop any live session pair before this
  # case pins the stub's own (new_case's unset list does not cover
  # GITHUB_* / DEMO_*).
  unset GITHUB_API GITHUB_APP_ID GITHUB_APP_KEY_FILE GITHUB_APP_CONF \
    QUEUE_BOT_USER DEMO_API_URL DEMO_TOKEN_CACHE
  local rc status loc loc2 tok tok2 out gh_bearer
  DEMO_API_CASE_PID=""

  # The sandboxed pair — regenerated per render exactly like env.sh
  # does; the pub half is what the stub's jwt_ok verifies against, so
  # "the converted key mints verified JWTs" is a real crypto assertion.
  ( umask 077 && openssl genrsa -out "${CASE_HOME}/demo-app-key.pem" 2048 ) >/dev/null 2>&1
  openssl rsa -in "${CASE_HOME}/demo-app-key.pem" -pubout \
    -out "${CASE_HOME}/demo-app.pub.pem" >/dev/null 2>&1
  chmod 600 "${CASE_HOME}/demo-app-key.pem"
  check_mode 600 "${CASE_HOME}/demo-app-key.pem" "the recorded key sits 0600"
  # jwt_ok stamps signatures into $SANDBOX/gh-state — its dir must exist.
  mkdir -p "${CASE_HOME}/gh-state" "${CASE_HOME}/origin"

  # The demo API stub on an ephemeral port; the pid/port files land in
  # the case home via the #1011 env overrides (never /tmp as a side
  # effect), the self-exit stays armed as a backstop behind the trap.
  DEMO_API_PID="${CASE_HOME}/demo-api.pid" \
    DEMO_API_PORT="${CASE_HOME}/demo-api.port" \
    python3 "${ROOT}/test/e2e/demo/api-server.py" \
      "${CASE_HOME}" "${CASE_HOME}/origin" 0 \
    > "${CASE_HOME}/demo-api.out" 2>&1 &
  DEMO_API_CASE_PID=$!
  # Chain onto new_case's EXIT trap; capture the entering status before
  # the kill so the keep-or-discard decision runs on the case's own rc.
  # shellcheck disable=SC2154  # st is assigned inside the trap string
  trap 'st=$?; kill "${DEMO_API_CASE_PID}" 2>/dev/null; case_sandbox_cleanup "${st}"' EXIT

  # Boot poll: the port file is the server's own "I am listening" mark.
  local tries
  for tries in 1 2 3 4 5 6 7 8 9 10 11 12; do
    [ -s "${CASE_HOME}/demo-api.port" ] && break
    sleep 0.25
  done
  if [ ! -s "${CASE_HOME}/demo-api.port" ]; then
    echo "  FAIL: the demo API stub never came up (demo-api.out: $(head -n 2 "${CASE_HOME}/demo-api.out" 2>/dev/null))" >&2
    CASE_FAILED=1
    finish_case
  fi
  local url
  url="http://127.0.0.1:$(cat "${CASE_HOME}/demo-api.port")"

  export GITHUB_API="${url}" DEMO_API_URL="${url}" \
    GITHUB_APP_ID=771 GITHUB_APP_KEY_FILE="${CASE_HOME}/demo-app-key.pem"
  cp "${ROOT}/test/e2e/demo/bin/gh-app-token" "${CASE_BIN}/gh-app-token"

  # factory's manifest (appDeriveName("mlhamel/factory-e2e") and the
  # callback shape appRootPage hands the browser) — POSTed urlencoded to
  # the state-carrying target, exactly the form's single move.
  local manifest_nonce=demo0123456789abcdef
  local manifest='{"name":"mlhamel-factory-agent","url":"https://github.com/apps/mlhamel-factory-agent","redirect_url":"http://127.0.0.1:41765/app-manifest","default_events":["push","issues"],"default_permissions":["issues:write"]}'

  # --- existing-leg guard: the /ping leg answers through the extended server ---
  out="${CASE_HOME}/ping.json"
  status=$(curl -sS --max-time 5 -o "${out}" -w '%{http_code}' "${url}/ping")
  check_eq 200 "${status}" "the /ping leg answers through the extended server"
  check_contains "${out}" '"sandbox"' "the /ping body keeps its sandbox shape"

  # --- pairing run 1 ------------------------------------------------------
  # GET the form: the state rides into the form action for the POST.
  out="${CASE_HOME}/form1.html"
  status=$(curl -sS --max-time 5 -o "${out}" -w '%{http_code}' \
    "${url}/settings/apps/new?state=${manifest_nonce}")
  check_eq 200 "${status}" "the pairing form answers 200"
  check_contains "${out}" 'action="/settings/apps/new?state=demo0123456789abcdef"' \
    "the form echoes the pairing state into its action"

  # POST the manifest == the consent stand-in; the 302 must land
  # code=...&state=... on the manifest's redirect_url, state echoed.
  status=$(curl -sS --max-time 5 -o "${CASE_HOME}/consent1.html" -D "${CASE_HOME}/h1" \
    -w '%{http_code}' -X POST \
    --data-urlencode "manifest=${manifest}" \
    "${url}/settings/apps/new?state=${manifest_nonce}")
  check_eq 302 "${status}" "the manifest POST is the consent stand-in's redirect"
  loc="$(sed -n 's/^[Ll]ocation: //p' "${CASE_HOME}/h1" | tr -d '\r')"
  check_eq "http://127.0.0.1:41765/app-manifest?code=democode-1&state=${manifest_nonce}" \
    "${loc}" "the 302 lands the code plus the echoed state on the callback"
  check_contains "${CASE_HOME}/consent1.html" "Consent granted" \
    "the consent stand-in names itself as the consent step"
  check_contains "${CASE_HOME}/consent1.html" "mlhamel/factory-e2e" \
    "the consent stand-in names the one installed repository"

  # Convert the code — factory's appConvertManifest swap: one
  # unauthenticated POST, exactly 201 back.
  status=$(curl -sS --max-time 5 -o "${CASE_HOME}/conv1.json" -w '%{http_code}' \
    -X POST -H 'Accept: application/vnd.github+json' -d '{}' \
    "${url}/app-manifests/democode-1/conversions")
  check_eq 201 "${status}" "the conversion answers 201"

  # The converted pair is the demo's recorded pair: id 771, the derived
  # slug, and the PRIVATE KEY byte-identical to the recorded key file —
  # not a canned string the JWT wall would reject.
  python3 - "${CASE_HOME}/conv1.json" "${CASE_HOME}/demo-app-key.pem" <<'PY_EOF'
import json, sys
conv = json.load(open(sys.argv[1], encoding="utf-8"))
key = open(sys.argv[2], encoding="utf-8").read()
ok = (conv.get("id") == 771
      and conv.get("slug") == "mlhamel-factory-agent"
      and conv.get("pem") == key
      and "BEGIN" in conv.get("pem", ""))
print("converted pair matches the recorded pair" if ok
      else "CONVERSION MISMATCH id=%r slug=%r pem-eq=%s"
           % (conv.get("id"), conv.get("slug"), conv.get("pem") == key))
sys.exit(0 if ok else 1)
PY_EOF
  rc=$?
  check_rc 0 "${rc}" "the conversion carries id 771, the derived slug, the live PEM"

  # Record the pair where the real consumer reads it, then consume it:
  # mint through the demo wrapper (a live RS256 JWT from the converted
  # key — the stub's jwt_ok verifies it) and assert the demo token.
  surrogate_record "${CASE_HOME}/conv1.json"
  rc=$?
  check_rc 0 "${rc}" "the surrogate records id+bot-user+key where factory reads them"
  check_mode 600 "${HOME}/.config/openhands/github-app.conf" "the recorded conf sits 0600"
  check_contains "${HOME}/.config/openhands/github-app.conf" "GITHUB_APP_ID=771" \
    "the conf names the App id"
  check_contains "${HOME}/.config/openhands/github-app.conf" \
    "QUEUE_BOT_USER=mlhamel-factory-agent[bot]" "the conf names the derived bot user"
  cp "${HOME}/.config/openhands/github-app.conf" "${CASE_HOME}/conf.run1"
  cp "${GITHUB_APP_KEY_FILE}" "${CASE_HOME}/key.run1"

  DEMO_TOKEN_CACHE="${CASE_HOME}/cache-run1" \
    tok="$(gh-app-token token --repo mlhamel/factory-e2e)" && rc=0 || rc=$?
  check_rc 0 "${rc}" "the recorded pair mints through the real wrapper walk"
  check_eq "ghs_demo7710DEMOINSTALLATIONTOKEN0notacredential" "${tok}" \
    "the mint walk lands the demo's installation token"

  # The label-CRUD leg keeps answering through the same boot: a create
  # with the installation token lands 201, and the list carries the row.
  status=$(curl -sS --max-time 5 -o "${CASE_HOME}/label-create.json" -w '%{http_code}' \
    -X POST -H "Authorization: token ${tok}" \
    -H 'Accept: application/vnd.github+json' \
    -d '{"name":"factory-manifest-flow-agent","color":"2266cc"}' \
    "${url}/repos/mlhamel/factory-e2e/labels")
  check_eq 201 "${status}" "the label-create leg answers 201"
  check_contains "${CASE_HOME}/label-create.json" \
    '"name": "factory-manifest-flow-agent"' "the created label echoes its name"
  out="${CASE_HOME}/labels.json"
  status=$(curl -sS --max-time 5 -o "${out}" -w '%{http_code}' \
    -H "Authorization: token ${tok}" "${url}/repos/mlhamel/factory-e2e/labels")
  check_eq 200 "${status}" "the labels-list leg keeps answering"
  check_contains "${out}" '"name": "factory-manifest-flow-agent"' \
    "the labels list carries the created label"

  # App-identity reads: the converted key mints a verified App JWT (an
  # installation token is a different bearer and would 401 here), and
  # the identity is the pinned one — exactly one selected repository.
  demo_mint_jwt "${GITHUB_APP_KEY_FILE}" 771 "${CASE_HOME}/jwt.app"
  rc=$?
  check_rc 0 "${rc}" "the converted key mints an App JWT the openssl way"
  gh_bearer="Authorization: Bearer $(cat "${CASE_HOME}/jwt.app")"
  out="${CASE_HOME}/app.json"
  status=$(curl -sS --max-time 5 -o "${out}" -w '%{http_code}' \
    -H "${gh_bearer}" "${url}/app")
  check_eq 200 "${status}" "the App JWT opens the /app identity"
  check_contains "${out}" '"slug": "mlhamel-factory-agent"' \
    "the App identity carries the derived slug"
  check_contains "${out}" '"id": 771' "the App identity carries the pinned id"
  out="${CASE_HOME}/repos.json"
  status=$(curl -sS --max-time 5 -o "${out}" -w '%{http_code}' \
    -H "${gh_bearer}" "${url}/app/installations/771/repositories")
  check_eq 200 "${status}" "the installation read answers the App JWT"
  check_contains "${out}" '"total_count": 1' \
    "the installation proves exactly one repository"
  check_contains "${out}" '"repository_selection": "selected"' \
    "the installation is a select-repositories install"
  check_contains "${out}" '"full_name": "mlhamel/factory-e2e"' \
    "the one repository is the demo repository"
  out="$(grep -c '"full_name": "mlhamel/factory-e2e"' "${CASE_HOME}/repos.json")"
  check_eq 1 "${out}" "the repository list carries the repo exactly once"

  # The walls: a burned code is a loud 410, a never-issued code a 404,
  # and the App-identity/token-mint routes reject a wrong bearer.
  status=$(curl -sS --max-time 5 -o "${CASE_HOME}/replay.out" -w '%{http_code}' \
    -X POST -H 'Accept: application/vnd.github+json' -d '{}' \
    "${url}/app-manifests/democode-1/conversions")
  check_eq 410 "${status}" "a replayed code is a loud 410, never a second App"
  check_contains "${CASE_HOME}/replay.out" "single-use" "the 410 explains itself"
  status=$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' \
    -X POST -d '{}' "${url}/app-manifests/democode-99/conversions")
  check_eq 404 "${status}" "a never-issued code is a 404"
  # A wrong-App JWT (iss 999, signed with the same key) is a 401 wall.
  demo_mint_jwt "${GITHUB_APP_KEY_FILE}" 999 "${CASE_HOME}/jwt.bogus"
  status=$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' \
    -H "Authorization: Bearer $(cat "${CASE_HOME}/jwt.bogus")" "${url}/app")
  check_eq 401 "${status}" "a wrong-App JWT cannot read the App identity"
  status=$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' \
    -H "Authorization: Bearer bogus" "${url}/app")
  check_eq 401 "${status}" "a plain bogus bearer still hits the JWT wall"

  # --- pairing run 2: same form, fresh code, same pair --------------------
  status=$(curl -sS --max-time 5 -o "${CASE_HOME}/consent2.html" -D "${CASE_HOME}/h2" \
    -w '%{http_code}' -X POST \
    --data-urlencode "manifest=${manifest}" \
    "${url}/settings/apps/new?state=${manifest_nonce}")
  check_eq 302 "${status}" "the second pairing POST is again the consent redirect"
  loc2="$(sed -n 's/^[Ll]ocation: //p' "${CASE_HOME}/h2" | tr -d '\r')"
  check_eq "http://127.0.0.1:41765/app-manifest?code=democode-2&state=${manifest_nonce}" \
    "${loc2}" "the second run lands a FRESH code with the same echoed state"
  status=$(curl -sS --max-time 5 -o "${CASE_HOME}/conv2.json" -w '%{http_code}' \
    -X POST -H 'Accept: application/vnd.github+json' -d '{}' \
    "${url}/app-manifests/democode-2/conversions")
  check_eq 201 "${status}" "the second conversion answers 201"
  cmp -s "${CASE_HOME}/conv1.json" "${CASE_HOME}/conv2.json" && rc=0 || rc=$?
  check_rc 0 "${rc}" "the second pairing lands the byte-identical recorded pair (no second App)"

  surrogate_record "${CASE_HOME}/conv2.json"
  cmp -s "${CASE_HOME}/conf.run1" "${HOME}/.config/openhands/github-app.conf" && rc=0 || rc=$?
  check_rc 0 "${rc}" "run 2 re-records the same conf (id, bot user unchanged)"
  cmp -s "${CASE_HOME}/key.run1" "${GITHUB_APP_KEY_FILE}" && rc=0 || rc=$?
  check_rc 0 "${rc}" "run 2 re-records the same key file byte-identically"

  DEMO_TOKEN_CACHE="${CASE_HOME}/cache-run2" \
    tok2="$(gh-app-token token --repo mlhamel/factory-e2e)" && rc=0 || rc=$?
  check_rc 0 "${rc}" "the pair on record still mints after the second run"
  check_eq "${tok}" "${tok2}" "the second run's token is the same token"

  # The installation stays singular after both runs.
  out="${CASE_HOME}/repos2.json"
  status=$(curl -sS --max-time 5 -o "${out}" -w '%{http_code}' \
    -H "${gh_bearer}" "${url}/app/installations/771/repositories")
  check_eq 200 "${status}" "the installation read answers after run 2"
  check_contains "${out}" '"total_count": 1' \
    "still exactly one repository after the second pairing"

  # Existing leg through the same boot, after all the manifest traffic:
  # the installation-token mint still runs on the JWT wall's shape (a
  # good App JWT mints; a bogus bearer cannot).
  out="${CASE_HOME}/mint.json"
  status=$(curl -sS --max-time 5 -o "${out}" -w '%{http_code}' \
    -X POST -d '{}' -H "${gh_bearer}" \
    "${url}/app/installations/771/access_tokens")
  check_eq 201 "${status}" "the installation-token mint leg keeps answering"
  check_contains "${out}" "ghs_demo7710DEMOINSTALLATIONTOKEN0notacredential" \
    "the mint leg still issues the demo token"
  status=$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' \
    -X POST -d '{}' -H "Authorization: Bearer bogus" \
    "${url}/app/installations/771/access_tokens")
  check_eq 401 "${status}" "the mint leg keeps its JWT wall"

  finish_case
}

run_case "demo-app-manifest-flow" case_demo_app_manifest_flow
