# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- repo hygiene: tracked scripts keep their executable bit ----------------

case_exec_bits() {
  new_case
  # The web UI merges PRs through GitHub API commits, which cannot record
  # file modes: status.sh, opencode/gh-app.sh and openhands/bin/gh-app-token
  # were all committed at 100644 and broke their make rules on fresh clones.
  # Rules: every tracked script (first line is a shebang) must agree with
  # the worktree — executable in git iff executable on disk; scripts
  # outside test/ and eval/ may be invoked directly (make rules and
  # setup.sh run scripts straight from the repo) and must be tracked
  # 100755. 26 tracked scripts today; the floor catches
  # a silently broken discovery rather than passing vacuously.
  local f first mode ux gx found=0
  while IFS= read -r f; do
    [ -n "${f}" ] || continue
    IFS= read -r first < "${ROOT}/${f}" || true
    case "${first}" in '#!'*) ;; *) continue ;; esac
    found=$((found + 1))
    mode="$(git -C "${ROOT}" ls-files -s -- "${f}" | awk '{print $1}')"
    if [ -z "${mode}" ]; then
      echo "  FAIL: ${f}: shebang script is not tracked by git" >&2
      CASE_FAILED=1
      continue
    fi
    ux=0; [ -x "${ROOT}/${f}" ] && ux=1
    gx=0; [ "${mode}" = "100755" ] && gx=1
    if [ "${ux}" -ne "${gx}" ]; then
      if [ "${ux}" -eq 1 ]; then
        echo "  FAIL: ${f}: +x on disk but git tracks ${mode} — the next PR strips it again (git add the file)" >&2
      else
        echo "  FAIL: ${f}: git tracks ${mode} but the file lost +x on disk — chmod +x" >&2
      fi
      CASE_FAILED=1
    fi
    case "${f}" in
      test/*|eval/*) ;;
      *)
        if [ "${gx}" -eq 0 ]; then
          echo "  FAIL: ${f}: tracked ${mode} — scripts outside test/ and eval/ are invoked directly and must be 100755" >&2
          CASE_FAILED=1
        fi
        ;;
    esac
  done < <(git -C "${ROOT}" grep -I -l -- '^#!')
  if [ "${found}" -lt 20 ]; then
    echo "  FAIL: exec-bit scan found only ${found} tracked scripts — discovery looks broken" >&2
    CASE_FAILED=1
  fi
  finish_case
}
