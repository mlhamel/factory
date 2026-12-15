#!/usr/bin/env bash
# wsl2.sh — WSL2 e2e leg skeleton (#822): bootstrap this distro with
# setup-wsl2.sh (#806), run `factory setup` under the e2e test-App env, and
# hand one full-drain pass to drain.sh (#773) — the prod-shaped WSL2 pipeline.
#
# Standalone opt-in leg: run.sh's default pass never calls this script, and
# direct invocations exit 0 with a notice unless FACTORY_E2E_WSL2=1 — the
# default e2e run never needs this leg, and a curious manual run on a real
# WSL2 distro must not kick off a bootstrap/drain on its own.
#
# Gate order (every miss exits 0 except the credentials die, and no skip is
# ever a "was proven" green — nothing asserts, nothing summarizes):
#   1. WSL2 guard — the host's kernel metadata must name WSL ("microsoft" or
#      "wsl", case-insensitive), reading the same probes as setup's #803
#      detection (/proc/sys/kernel/osrelease + /proc/version). WSL_META_DIR
#      overrides those paths (the #806 fixture knob) so the shell suite can
#      stand up a fixture host; anything else is one explicit skip naming
#      both enable paths (test/e2e/README.md "The WSL2 leg").
#   2. opt-in — even on a real WSL2 distro, nothing runs without
#      FACTORY_E2E_WSL2=1.
#   3. credentials — the run.sh/drain.sh FACTORY_E2E_* gate.
#
# Flow: guard → opt-in → credentials → workdir + test-App token → credhelper
# clone of the disposable repo (run.sh shape) → setup-wsl2.sh bootstrap (#806,
# idempotent; its stage-10 `factory setup` targets the disposable repo too) →
# the leg's own `factory setup` pass (asserted: exit 0 or 2, report header) →
# three INERT checkpoint slots → one drain.sh pass.
#
# The checkpoint assertions (#803 setup rows, #804 boundary, #805 posture)
# and the recorded CI/manual run + gVisor verdict are deliberately NOT here:
# the sibling split owns them (#823, #824).
#
# Nothing gates on gh/Go/docker before the bootstrap: on a fresh distro the
# #806 bootstrap installs all of them (the token mint uses the
# gh-app-token/openssl wrapper, the clone is plain git — the leg runs from
# the factory checkout, whose clone already required git) and drain.sh
# re-gates at its own start.

set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "$here/lib.sh"
e2e_scrub_env

E2E_LEG="wsl2"

# ---------------------------------------------------------------- guard

# Mirror setup's #803 identity probes (setup-wsl2.sh's own stage 1): both
# files read, misses empty, "microsoft" or "wsl" as a case-insensitive
# substring in either — WSL1 and WSL2 alike.
wsl_meta_dir="${WSL_META_DIR:-}"
if [ -n "${wsl_meta_dir}" ]; then
  wsl_osrelease="${wsl_meta_dir}/osrelease"
  wsl_version="${wsl_meta_dir}/version"
else
  wsl_osrelease="/proc/sys/kernel/osrelease"
  wsl_version="/proc/version"
fi
wsl_osrel="$(cat "${wsl_osrelease}" 2>/dev/null || true)"
wsl_ver="$(cat "${wsl_version}" 2>/dev/null || true)"
if ! printf '%s\n%s' "${wsl_osrel}" "${wsl_ver}" | tr '[:upper:]' '[:lower:]' | grep -qE 'microsoft|wsl'; then
  e2e_info "wsl2: SKIP — this host is not a WSL2 distro (kernel release: ${wsl_osrel:-none}); nothing ran, not a failure"
  e2e_info "wsl2: the leg is opt-in and never part of the default e2e pass; enable paths (test/e2e/README.md):"
  e2e_info "wsl2:   1. windows-latest GitHub Actions runner — 'wsl --install' plus the default distro, then this leg inside it"
  e2e_info "wsl2:   2. a physical Windows box — enable WSL2 manually, then this leg inside the distro"
  exit 0
fi

# --------------------------------------------------------------- opt-in

if [ "${FACTORY_E2E_WSL2:-}" != "1" ]; then
  e2e_info "wsl2: WSL2 host detected but the leg is opt-in — export FACTORY_E2E_WSL2=1 to run the real bootstrap + setup + drain (test/e2e/README.md); nothing ran"
  exit 0
fi

# ----------------------------------------------------------- credentials

# run.sh/drain.sh shape: missing credentials abort BEFORE anything touches
# the repo — with the export instructions, never a half-run.
[ -n "${FACTORY_E2E_APP_ID:-}" ] ||
  e2e_die "no test-App id — export FACTORY_E2E_APP_ID=<the e2e test App's numeric id>
these FACTORY_E2E_* names exist ONLY for the e2e test App; never point them at production (README.md)"
if [ -z "${FACTORY_E2E_APP_KEY_FILE:-}" ] && [ -z "${FACTORY_E2E_APP_PRIVATE_KEY:-}" ]; then
  e2e_die "no test-App key — export FACTORY_E2E_APP_PRIVATE_KEY as the PEM text, or FACTORY_E2E_APP_KEY_FILE=/path/to/key (mode 600)
these FACTORY_E2E_* names exist ONLY for the e2e test App; never point them at production (README.md)"
fi
if [ "${FACTORY_E2E_RESET_OFFLINE:-}" = "1" ]; then
  e2e_die "wsl2: FACTORY_E2E_RESET_OFFLINE=1 makes no sense for the WSL2 leg — it runs the real bootstrap and the real drain"
fi

e2e_ensure_work
export E2E_WORK
mkdir -p "$E2E_WORK/legs"
e2e_ensure_token

# Git hygiene for every git call below (run.sh shape).
export GIT_TERMINAL_PROMPT=0
export GIT_ASKPASS=echo

# ------------------------------------------------------------ clone

# The disposable repo checked out under the leg's own workdir: QUEUE_REPO_DIR
# for both setup passes (the leg's own and #806's stage 10). This clone is
# the setup passes' base only — the drain step is a separate drain.sh process
# that resets the repo itself and mints its own scratch + clone (the leg
# unsets E2E_WORK at that boundary; see the drain section). Credhelper
# clone, run.sh shape — plain git, no gh needed yet (the bootstrap installs
# it).
E2E_CLONE=$E2E_WORK/clone
E2E_CRED_HELPER=$E2E_WORK/cred-helper
e2e_write_credhelper "$E2E_CRED_HELPER" "$E2E_TOKEN_FILE"
git -c credential.helper= -c credential.helper="$E2E_CRED_HELPER" \
  clone "https://github.com/$FACTORY_E2E_REPO.git" "$E2E_CLONE" \
  >"$E2E_WORK/legs/wsl2-clone.out" 2>&1
e2e_info "wsl2: disposable clone ready at $E2E_CLONE"

# --------------------------------------------------------- bootstrap

# The env #806's stage-10 `factory setup` sees: the disposable repo on every
# edge (QUEUE_* env wins over any distro env file), the test-App key for
# setup's own GitHub calls, empty sandbox. Scoped exports on purpose —
# drain.sh re-scrubs ambient GITHUB_*/GH_*/QUEUE_* at its own start.
export QUEUE_REPO="$FACTORY_E2E_REPO"
export QUEUE_SANDBOX=
export QUEUE_GH_APP_TOKEN="$E2E_WRAPPER"
export GITHUB_APP_ID="$FACTORY_E2E_APP_ID"
export GITHUB_APP_KEY_FILE="$E2E_KEY_FILE"

e2e_info "wsl2: bootstrap: running setup-wsl2.sh (#806; idempotent) — installs gh/Go/docker/runsc inside this distro, then factory setup"
set +e
"$FACTORY_E2E_REPO_ROOT/setup-wsl2.sh" >"$E2E_WORK/legs/wsl2-bootstrap.out" 2>&1
boot_rc=$?
set -e
if [ "$boot_rc" -ne 0 ]; then
  if [ "$boot_rc" -eq 2 ]; then
    e2e_fail "setup-wsl2.sh relayed manual actions (exit 2) — fix them and re-run the leg (log: $E2E_WORK/legs/wsl2-bootstrap.out)"
  fi
  e2e_fail "setup-wsl2.sh exited $boot_rc (log: $E2E_WORK/legs/wsl2-bootstrap.out)"
fi
e2e_info "wsl2: bootstrap done (log: $E2E_WORK/legs/wsl2-bootstrap.out)"

# Now the distro has the pinned Go toolchain; the factory binary resolves.
FACTORY_BIN=$(e2e_build_factory)
e2e_info "factory binary: $FACTORY_BIN"

# ------------------------------------------------- factory setup pass

# The leg's own setup pass under the e2e env (run_factory shape): exercises
# setup's #803 WSL2 checks against the disposable clone, captured for the
# #823 sibling's assertions. Exit 2 = setup named manual actions — the same
# contract run.sh's fac-fresh leg asserts against.
e2e_info "wsl2: running factory setup (e2e env; QUEUE_REPO=$FACTORY_E2E_REPO)"
setup_log=$E2E_WORK/legs/wsl2-setup.out
set +e
(
  # shellcheck disable=SC2030
  export QUEUE_REPO="$FACTORY_E2E_REPO"
  # shellcheck disable=SC2030
  export QUEUE_REPO_DIR="$E2E_CLONE"
  # shellcheck disable=SC2030
  export QUEUE_SANDBOX=
  # shellcheck disable=SC2030
  export QUEUE_GH_APP_TOKEN="$E2E_WRAPPER"
  # shellcheck disable=SC2030
  export GITHUB_APP_KEY_FILE="$E2E_KEY_FILE"
  "$FACTORY_BIN" setup
) >"$setup_log" 2>&1
setup_rc=$?
set -e
case "$setup_rc" in
  0|2) ;;
  *) e2e_fail "factory setup exited $setup_rc (log: $setup_log)" ;;
esac
e2e_assert_file_contains "setup report header present" "$setup_log" 'queue: setup report'
e2e_info "wsl2: factory setup pass done (exit $setup_rc; log: $setup_log)"

# ------------------------------------------ #823 pipeline checkpoints

# The sibling split's content, replacing the #822 skeleton's inert slots:
# the setup-log checkpoints (#803 rows, manual-actions consistency, the
# #804 keepalive boundary) run right after the setup pass — fail fast,
# before any drain work — while the drain-log checkpoints (#805 posture)
# run after the drain below: this pass exports QUEUE_SANDBOX= (empty) and
# only the drain child (drain.sh sets QUEUE_SANDBOX=gvisor) says the
# sandbox posture. A missing or lying checkpoint dies the leg here. The
# keepalive assertion is unconditional by design — on a green host,
# today's setup prints "remaining manual actions: none", so the leg reads
# honestly red until #804's keepalive naming lands.
e2e_info "wsl2: asserting #823 setup checkpoints (#803 rows, manual-actions consistency, #804 keepalive boundary)"
e2e_wsl2_check_setup "$setup_log"

# --------------------------------------------------------------- drain

# Hand one full-drain pass to drain.sh (#773): it gates gh/docker itself,
# resets the disposable repo, files the agent-ready issue and runs the real
# drainer. The wsl2 leg adds only the WSL2 provenance — no reimplementation.
#
# drain.sh runs on its OWN scratch dir: it re-derives every workdir-scoped
# path (scratch root via e2e_ensure_work, token cache + wrapper via
# e2e_ensure_token, cred helper and the $E2E_WORK/clone in its clone step)
# and then clones $FACTORY_E2E_REPO into $E2E_WORK/clone — an inherited
# E2E_WORK would make that clone target the directory this leg already
# populated for its setup pass ("already exists and is not an empty
# directory"). Unset the workdir-scoped inherited state in the child —
# run.sh:73's same precedent (offline.sh picks its own scratch dir) — plus
# FACTORY_E2E_TOKEN_CACHE (e2e_ensure_token exports it pointing into the
# leg's workdir, and e2e_scrub_env strips only GITHUB_*/GH_*/QUEUE_*).
# The cred pointer FACTORY_E2E_APP_KEY_FILE stays inherited on purpose:
# e2e_stage_key re-stages whatever it names into the child's fresh workdir.
# The leg's own workdir keeps its setup/bootstrap logs below.
e2e_info "wsl2: running one full-drain pass (drain.sh #773; its own gates apply)"
drain_log="$E2E_WORK/legs/wsl2-drain.out"
set +e
(
  unset E2E_WORK FACTORY_E2E_TOKEN_CACHE
  "$FACTORY_E2E_LIB_DIR/drain.sh"
) >"$drain_log" 2>&1
drain_rc=$?
set -e
[ "$drain_rc" -eq 0 ] || e2e_fail "drain.sh exited $drain_rc (log: $drain_log)"
e2e_assert_file_contains "drain leg reached its reset" "$drain_log" "resetting $FACTORY_E2E_REPO to baseline"

e2e_info "wsl2: asserting #823 drain checkpoint (#805 sandbox posture loud)"
e2e_wsl2_check_drain "$drain_log"

e2e_info "wsl2: leg finished (bootstrap → factory setup → one drain pass); full logs under $E2E_WORK/legs"
e2e_info "wsl2: the recorded run + gVisor verdict are deliberately not proven here — #824 owns them"
