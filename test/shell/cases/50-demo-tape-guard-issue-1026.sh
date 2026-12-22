# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- the #1026 demo-tape guard: scene order and required literals -------------
#
# test/e2e/demo.tape renders the demo GIF (#1012) and has told the
# manifest-first first-run story from fresh state since #1025.
# demo_tape_guard pins that shape:
#
#   * five ascending `# scene N` markers — the scene skeleton;
#   * every required outcome literal present on an executable Wait* line,
#     inside its own scene:
#       scene 1  no credentials yet / only select repositories /
#                never All repositories / owner may have to approve
#       scene 2  code=democode-1 / Consent granted / converted: 201 /
#                recorded: id 771
#       scene 3  credentials verified / setup ready /
#                queue: setup report / units: action required /
#                queue: setup action required
#       scene 4  the recorded pair does not mint
#       scene 5  Enter to skip / claude-sonnet-4-5 / input hidden /
#                key: configured
#   * `setup ready` on >=2 Wait lines: the fresh setup plus the
#     idempotent re-run — the credential-reuse leg;
#   * the pre-#1025 mint from pre-existing credentials gone for good:
#     no `token --repo` and no `token cached for` anywhere — checked
#     tape-wide, so the mint cannot come back as any scene;
#   * repository guidance negated everywhere: every line mentioning
#     `All repositories` must carry the `never` — only select
#     repositories, never All repositories.
#
# The case runs the guard on the committed tape (must pass) and on drift
# fixtures (each must fail): the pre-#1025 mint-as-scene-1 shape, the
# mint reattached ahead of scene 1, the committed tape with any one
# required literal deleted (one variant per literal), and the guidance
# with its `never` swapped off. The negative side is the point: the
# check fails exactly when the tape drifts back.
#
# Scene 2's mode-600 recording lives in the python one-liner, not a
# Wait, and stays out of the guard: the required literals are the
# Wait-anchored outcomes.
#
# Negative legs capture the guard's stderr into a file and assert the
# expected FAIL line inside it: the suite log stays quiet and each
# drift is pinned to the reason it must be rejected.

demo_tape_guard() {
  # demo_tape_guard TAPE SPEC — exit 0 when TAPE tells the #1025
  # manifest-first story; non-zero with one FAIL line per drift on
  # stderr. SPEC holds the required anchors as `<scene>|<literal>` pairs.
  local tape="$1" spec="$2" bad=0 sc anchor start end ln
  local eof=$(( $(wc -l < "${tape}") + 1 ))
  local s1 s2 s3 s4 s5
  s1="$(grep -nF -- '# scene 1 ' "${tape}" | head -n 1 | cut -d: -f1)"
  s2="$(grep -nF -- '# scene 2 ' "${tape}" | head -n 1 | cut -d: -f1)"
  s3="$(grep -nF -- '# scene 3 ' "${tape}" | head -n 1 | cut -d: -f1)"
  s4="$(grep -nF -- '# scene 4 ' "${tape}" | head -n 1 | cut -d: -f1)"
  s5="$(grep -nF -- '# scene 5 ' "${tape}" | head -n 1 | cut -d: -f1)"

  # --- the scene skeleton ------------------------------------------------------
  if [ -n "${s1}" ] && [ -n "${s2}" ] && [ -n "${s3}" ] && [ -n "${s4}" ] \
    && [ -n "${s5}" ] && [ "${s1}" -lt "${s2}" ] && [ "${s2}" -lt "${s3}" ] \
    && [ "${s3}" -lt "${s4}" ] && [ "${s4}" -lt "${s5}" ]; then
    :
  else
    echo "  FAIL: tape-guard scene skeleton (want five ascending '# scene N' markers, got ${s1:-none} ${s2:-none} ${s3:-none} ${s4:-none} ${s5:-none})" >&2
    bad=1
  fi

  # --- the pre-#1025 mint stays gone, wherever it resurfaces -------------------
  for needle in 'token --repo' 'token cached for'; do
    ln="$(grep -nF -- "${needle}" "${tape}" | head -n 1 | cut -d: -f1)"
    if [ -n "${ln}" ]; then
      echo "  FAIL: tape-guard mint return ('${needle}' on line ${ln} — the pre-#1025 credential mint is back)" >&2
      bad=1
    fi
  done

  # --- repository guidance: only select repositories, never All ----------------
  ln="$(grep -F -- 'All repositories' "${tape}" | grep -vcF -- 'never All repositories' || true)"
  if [ "${ln:-0}" -gt 0 ]; then
    echo "  FAIL: tape-guard repository guidance (${ln} line(s) instruct 'All repositories' without the 'never' negation)" >&2
    bad=1
  fi

  # --- required anchors, bound to their scenes ---------------------------------
  while IFS='|' read -r sc anchor; do
    ln="$(awk -v pat="${anchor}" '/^[Ww]ait/ && index($0, pat) { print FNR; exit }' "${tape}")"
    case "${sc}" in
      1) start="${s1:-0}" end="${s2:-$eof}" ;;
      2) start="${s2:-0}" end="${s3:-$eof}" ;;
      3) start="${s3:-0}" end="${s4:-$eof}" ;;
      4) start="${s4:-0}" end="${s5:-$eof}" ;;
      *) start="${s5:-0}" end="${eof}" ;;
    esac
    if [ -z "${ln}" ] || [ "${ln}" -le "${start}" ] || [ "${ln}" -ge "${end}" ]; then
      echo "  FAIL: tape-guard required anchor ('${anchor}' as the scene ${sc} Wait, lines $(( start + 1 ))-$(( end - 1 )), got ${ln:-none})" >&2
      bad=1
    fi
  done < "${spec}"

  # --- the credential-reuse leg: setup ready twice (fresh + idempotent) --------
  ln="$(awk -v pat='setup ready' '/^[Ww]ait/ && index($0, pat) { n++ } END { print n + 0 }' "${tape}")"
  if [ "${ln:-0}" -lt 2 ]; then
    echo "  FAIL: tape-guard credential reuse (want >=2 'setup ready' Waits: fresh setup + the idempotent re-run, got ${ln:-0})" >&2
    bad=1
  fi

  return "${bad}"
}

case_demo_tape_guard_issue_1026() {
  new_case
  local real spec variant errv rc sc anchor
  real="${ROOT}/test/e2e/demo.tape"
  spec="${CASE_HOME}/required.spec"
  cat > "${spec}" <<'SPEC'
1|no credentials yet
1|only select repositories
1|never All repositories
1|owner may have to approve
2|code=democode-1
2|Consent granted
2|converted: 201
2|recorded: id 771
3|credentials verified
3|setup ready
3|queue: setup report
3|units: action required
3|queue: setup action required
4|the recorded pair does not mint
5|Enter to skip
5|claude-sonnet-4-5
5|input hidden
5|key: configured
SPEC

  # The committed tape must pass: right scenes, right anchors, no mint.
  demo_tape_guard "${real}" "${spec}"; rc=$?
  check_rc 0 "${rc}" "committed demo.tape: manifest-first story in scene order"

  # The pre-#1025 shape — mint from pre-existing credentials as the
  # opening scene — must fail.
  cat > "${CASE_HOME}/mint-first.tape" <<'EOF'
# scene 1 — the pre-#1025 opening: mint from the pre-existing credentials
Type "DEMO_VERBOSE=1 $QUEUE_GH_APP_TOKEN token --repo $DEMO_REPO"
Wait+Screen@15s /token cached for 30 min/
Type "$FACTORY_BIN setup --check"
Wait+Screen@15s /action required/
Type "$FACTORY_BIN setup"
Wait+Screen@15s /setup ready/
EOF
  demo_tape_guard "${CASE_HOME}/mint-first.tape" "${spec}" \
    2> "${CASE_HOME}/mint-first.err"; rc=$?
  check_rc_nonzero "${rc}" "pre-#1025 mint-as-scene-1 tape: guard must fail"
  check_contains "${CASE_HOME}/mint-first.err" "mint return" \
    "pre-#1025 tape: guard names the mint as the reason"

  # The mint reattached anywhere (here: ahead of scene 1) must fail too.
  # Quoted heredoc: the two mint lines must stay byte-literal tape text.
  {
    cat <<'EOF'
# regression bait: the pre-#1025 mint ceremony, ahead of scene 1
Type "DEMO_VERBOSE=1 $QUEUE_GH_APP_TOKEN token --repo $DEMO_REPO"
Wait+Screen@15s /token cached for 30 min/
EOF
    cat "${real}"
  } > "${CASE_HOME}/mint-reattached.tape"
  demo_tape_guard "${CASE_HOME}/mint-reattached.tape" "${spec}" \
    2> "${CASE_HOME}/mint-reattached.err"; rc=$?
  check_rc_nonzero "${rc}" "mint reattached ahead of scene 1: guard must fail"
  check_contains "${CASE_HOME}/mint-reattached.err" "mint return" \
    "reattached mint: guard names the mint as the reason"

  # Dropping any one required literal must fail — one variant per literal.
  # SC2094: the loop feeds ${spec}; the guard's stderr is captured to ${errv}.
  # Different files — the warning can't see through the call boundary.
  # shellcheck disable=SC2094
  while IFS='|' read -r sc anchor; do
    variant="${CASE_HOME}/variant.tape"
    errv="${CASE_HOME}/variant.err"
    grep -vF -- "${anchor}" "${real}" > "${variant}" || true
    demo_tape_guard "${variant}" "${spec}" 2> "${errv}"; rc=$?
    check_rc_nonzero "${rc}" "dropping '${anchor}' from the tape: guard must fail"
    check_contains "${errv}" "required anchor ('${anchor}'" \
      "dropping '${anchor}': guard names the missing anchor"
  done < "${spec}"

  # The guidance losing its 'never' negation must fail.
  sed 's/never All repositories/All repositories/g' "${real}" > "${CASE_HOME}/all-repos.tape"
  demo_tape_guard "${CASE_HOME}/all-repos.tape" "${spec}" \
    2> "${CASE_HOME}/all-repos.err"; rc=$?
  check_rc_nonzero "${rc}" "non-negated 'All repositories' guidance: guard must fail"
  check_contains "${CASE_HOME}/all-repos.err" "repository guidance" \
    "non-negated guidance: guard names the lost 'never'"
}

run_case "demo-tape-guard" case_demo_tape_guard_issue_1026
