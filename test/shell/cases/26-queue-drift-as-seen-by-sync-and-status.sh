# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- queue drift as seen by sync.sh and status.sh ---------------------

case_sync_queue_absent() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync succeeds when the drainer is not installed"
  check_contains "${CASE_HOME}/out.log" "[queue] SKIP not installed — skipping (run: factory install)" "an uninstalled drainer is skipped, not drift"
  check_not_contains "${STUB_LOG}" "restart opencode-queue" "no timer is touched"
  finish_case
}

case_sync_queue_unit_outdated() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  printf '# hand-edited\n' >> "${CASE_HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.timer"
  export STUB_DOCKER_PS_A="openhands-canvas"
  export STUB_SYSTEMCTL_DRAIN_STATE_FILE="${CASE_HOME}/drain-active"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync refreshes an outdated drainer unit"
  check_contains "${CASE_HOME}/out.log" "[queue] drift: opencode-queue@${QUEUE_SLUG}.timer differs from the repo template" "the outdated timer is reported"
  check_contains "${STUB_LOG}" "systemctl --user daemon-reload" "systemd is reloaded"
  check_contains "${STUB_LOG}" "systemctl --user restart opencode-queue@${QUEUE_SLUG}.timer" "the timer is restarted"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_queue_down() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  export STUB_DOCKER_PS_A="openhands-canvas"
  export STUB_SYSTEMCTL_DRAIN_TIMER=inactive
  export STUB_SYSTEMCTL_DRAIN_STATE_FILE="${CASE_HOME}/drain-active"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync restarts a drainer timer that is down"
  check_contains "${CASE_HOME}/out.log" "[queue] drift: opencode-queue@${QUEUE_SLUG}.timer not running" "the down timer is reported"
  check_contains "${STUB_LOG}" "systemctl --user restart opencode-queue@${QUEUE_SLUG}.timer" "the timer is restarted"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_queue_check_drift() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  export STUB_DOCKER_PS_A="openhands-canvas"
  export STUB_SYSTEMCTL_DRAIN_TIMER=inactive
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "--check exits non-zero on drainer drift"
  check_contains "${CASE_HOME}/out.log" "[queue] drift: opencode-queue@${QUEUE_SLUG}.timer not running" "the drift is reported"
  check_not_contains "${STUB_LOG}" "restart opencode-queue" "a --check run fixes nothing"
  finish_case
}

case_sync_queue_skips() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  export STUB_DOCKER_PS_A="openhands-canvas"
  SKIP_QUEUE=1 bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_QUEUE=1 exits 0"
  check_contains "${CASE_HOME}/out.log" "[queue] SKIP_QUEUE=1" "skip message"
  finish_case
}

case_sync_queue_unit_aligned() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  # A healthy install resolves BOTH placeholders (issue #255: the unit
  # runs the installing binary) — like a real `factory install
  # build/factory`. The check must stay quiet about it: with only
  # @FACTORY_ROOT@ substituted it flagged exactly this unit as drift
  # and fix-mode rewrote it borked (issue #350).
  install_queue_units "${ROOT}/build/factory"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a healthy per-binary install is aligned"
  check_not_contains "${CASE_HOME}/out.log" "differs from the repo template" "a fully rendered unit is not reported as drift"
  check_contains "${CASE_HOME}/out.log" "[queue] aligned: timer active" "the drainer reports aligned"
  finish_case
}

case_sync_queue_heals_borked() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  # What fix-mode sync used to write: only @FACTORY_ROOT@ substituted,
  # ExecStart left raw (issue #350) — systemd rejects the unit with
  # status=203/EXEC.
  sed "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" "${ROOT}/internal/queue/templates/opencode-queue@.service" > "${CASE_HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.service"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync heals the borked unit"
  check_contains "${CASE_HOME}/out.log" "[queue] drift: opencode-queue@${QUEUE_SLUG}.service differs from the repo template" "the borked unit is reported in fix mode"
  local unit="${CASE_HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.service"
  check_contains "${unit}" "ExecStart=${HOME}/.local/bin/factory spawn" "the borked ExecStart is healed to the canonical binary"
  check_not_contains "${unit}" "@SELF_BIN@" "no raw placeholder survives the heal"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out2.log" 2>&1
  local rc2=$?
  check_rc 0 "${rc2}" "the healed unit reaches a stable fixpoint"
  check_not_contains "${CASE_HOME}/out2.log" "differs from the repo template" "the next pass does not flag the healed unit again"
  finish_case
}

case_sync_queue_heals_borked_respond() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  # The responder picked up the same partially substituted unit
  # (issue #350: raw @SELF_BIN@ in ExecStart → status=203/EXEC); this
  # is its first test coverage.
  sed "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" "${ROOT}/internal/queue/templates/opencode-queue-respond@.service" > "${CASE_HOME}/.config/systemd/user/opencode-queue-respond@${QUEUE_SLUG}.service"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync heals the borked responder unit"
  check_contains "${CASE_HOME}/out.log" "[queue-respond] drift: opencode-queue-respond@${QUEUE_SLUG}.service differs from the repo template" "the borked responder unit is reported"
  local unit="${CASE_HOME}/.config/systemd/user/opencode-queue-respond@${QUEUE_SLUG}.service"
  check_contains "${unit}" "ExecStart=${HOME}/.local/bin/factory respond --watch" "the borked ExecStart is healed to the canonical binary"
  check_not_contains "${unit}" "@SELF_BIN@" "no raw placeholder survives the heal"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out2.log" 2>&1
  local rc2=$?
  check_rc 0 "${rc2}" "the healed responder unit reaches a stable fixpoint"
  check_not_contains "${CASE_HOME}/out2.log" "differs from the repo template" "the next pass does not flag the healed responder again"
  finish_case
}

case_sync_queue_timer_interval_default_heals() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  # What the pre-render sync used to write for the drain timer: the
  # cadence placeholder left raw in
  # all three of its template sites — systemd keeps such a unit
  # refused (Timer unit lacks value setting), so the drainer never
  # fires. With neither env nor file knob set the heal must resolve
  # to the built-in 1.
  local timer="${CASE_HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.timer"
  cp "${ROOT}/internal/queue/templates/opencode-queue@.timer" "${timer}"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync heals the raw-cadence timer"
  check_contains "${CASE_HOME}/out.log" "[queue] drift: opencode-queue@${QUEUE_SLUG}.timer differs from the repo template" "the raw-cadence timer is reported in fix mode"
  check_contains "${timer}" "OnCalendar=*:0/1" "the default cadence lands in OnCalendar"
  check_contains "${timer}" "OnBootSec=1min" "the default cadence lands in OnBootSec"
  check_not_contains "${timer}" "@INTERVAL_MIN@" "no raw cadence placeholder survives the heal"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out2.log" 2>&1
  local rc2=$?
  check_rc 0 "${rc2}" "the healed default-cadence timer reaches a stable fixpoint"
  check_not_contains "${CASE_HOME}/out2.log" "differs from the repo template" "the next pass does not flag the healed timer again"
  finish_case
}

case_sync_queue_timer_interval_env_heals() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  local timer="${CASE_HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.timer"
  cp "${ROOT}/internal/queue/templates/opencode-queue@.timer" "${timer}"
  # The instance env file is where an operator sets the cadence: the
  # heal must read the same knob the installer reads and render 15.
  printf 'QUEUE_TIMER_INTERVAL=15\n' >> "${CASE_HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.env"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync heals the raw-cadence timer to the env cadence"
  check_contains "${timer}" "OnCalendar=*:0/15" "the env cadence lands in OnCalendar"
  check_contains "${timer}" "OnBootSec=15min" "the env cadence lands in OnBootSec"
  check_not_contains "${timer}" "@INTERVAL_MIN@" "no raw cadence placeholder survives the heal"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out2.log" 2>&1
  local rc2=$?
  check_rc 0 "${rc2}" "the healed env-cadence timer reaches a stable fixpoint"
  check_not_contains "${CASE_HOME}/out2.log" "differs from the repo template" "the next pass does not flag the healed timer again"
  finish_case
}

case_sync_queue_timer_interval_env_aligned() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  # An operator set the cadence on the instance env file and re-ran
  # `factory install`: the timer is staged with 15 the way the
  # installer rendered it. The check must resolve the same knob —
  # reading only the default flagged exactly this aligned unit as
  # drift and fix-mode rewrote it back to *:0/1.
  install_queue_units "${HOME}/.local/bin/factory" 15
  printf 'QUEUE_TIMER_INTERVAL=15\n' >> "${CASE_HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.env"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "an env-cadence install is aligned"
  check_not_contains "${CASE_HOME}/out.log" "differs from the repo template" "the aligned env-cadence timer is not reported as drift"
  check_contains "${CASE_HOME}/out.log" "[queue] aligned: timer active" "the drainer reports aligned"
  finish_case
}

case_sync_queue_timer_interval_invalid_env_falls_back() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  local timer="${CASE_HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.timer"
  cp "${ROOT}/internal/queue/templates/opencode-queue@.timer" "${timer}"
  # 7 is a whole minute the 60-minute grid never reaches: the Go
  # installer folds it to the default, never a fatal — so must the
  # heal, or a garbage knob could brick the timer all over again.
  printf 'QUEUE_TIMER_INTERVAL=7\n' >> "${CASE_HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.env"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync heals the raw-cadence timer despite a bad env knob"
  check_contains "${timer}" "OnCalendar=*:0/1" "the bad knob folds to the built-in 1"
  check_not_contains "${timer}" "*:0/7" "the invalid cadence never lands in the unit"
  check_not_contains "${timer}" "@INTERVAL_MIN@" "no raw cadence placeholder survives the heal"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out2.log" 2>&1
  local rc2=$?
  check_rc 0 "${rc2}" "the folded timer reaches a stable fixpoint"
  check_not_contains "${CASE_HOME}/out2.log" "differs from the repo template" "the next pass does not flag the folded timer again"
  finish_case
}

case_sync_queue_rollup_down() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  export STUB_DOCKER_PS_A="openhands-canvas"
  export STUB_SYSTEMCTL_ROLLUP_TIMER=inactive
  export STUB_SYSTEMCTL_ROLLUP_STATE_FILE="${CASE_HOME}/rollup-active"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync restarts a rollup timer that is down"
  check_contains "${CASE_HOME}/out.log" "[queue] drift: opencode-queue-rollup@${QUEUE_SLUG}.timer not running" "the down rollup timer is reported"
  check_contains "${STUB_LOG}" "systemctl --user restart opencode-queue-rollup@${QUEUE_SLUG}.timer" "the rollup timer is restarted"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_queue_rollup_diverged() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  printf '# hand-edited\n' >> "${CASE_HOME}/.config/systemd/user/opencode-queue-rollup@${QUEUE_SLUG}.service"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "--check exits non-zero on rollup drift"
  check_contains "${CASE_HOME}/out.log" "[queue] drift: opencode-queue-rollup@${QUEUE_SLUG}.service differs from the repo template" "the diverged rollup unit is reported"
  check_not_contains "${STUB_LOG}" "restart opencode-queue" "a --check run fixes nothing"
  finish_case
}

case_sync_queue_rollup_absent() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  # A pre-rollup install (issue #385): the drainer pair is current,
  # the rollup pair was never written. Absence is not drift — sync
  # stays refresh-only — so the check stays green and only prints the
  # re-run hint.
  SKIP_ROLLUP_UNITS=1 install_queue_units
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "an install without rollup units is not drift"
  check_contains "${CASE_HOME}/out.log" "[queue] rollup: not installed — re-run: factory install for the weekly spend report" "the missing rollup pair prints its re-run hint"
  check_not_contains "${CASE_HOME}/out.log" "differs from the repo template" "nothing else is flagged"
  finish_case
}

case_sync_queue_tokens_down() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  export STUB_DOCKER_PS_A="openhands-canvas"
  export STUB_SYSTEMCTL_TOKENS_TIMER=inactive
  export STUB_SYSTEMCTL_TOKENS_STATE_FILE="${CASE_HOME}/tokens-active"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync restarts a tokens timer that is down"
  check_contains "${CASE_HOME}/out.log" "[queue] drift: opencode-queue-tokens@${QUEUE_SLUG}.timer not running" "the down tokens timer is reported"
  check_contains "${STUB_LOG}" "systemctl --user restart opencode-queue-tokens@${QUEUE_SLUG}.timer" "the tokens timer is restarted"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_queue_tokens_diverged() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_queue_units
  printf '# hand-edited\n' >> "${CASE_HOME}/.config/systemd/user/opencode-queue-tokens@${QUEUE_SLUG}.service"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "--check exits non-zero on tokens drift"
  check_contains "${CASE_HOME}/out.log" "[queue] drift: opencode-queue-tokens@${QUEUE_SLUG}.service differs from the repo template" "the diverged tokens unit is reported"
  check_not_contains "${STUB_LOG}" "restart opencode-queue" "a --check run fixes nothing"
  finish_case
}

case_sync_queue_tokens_absent() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  # A pre-tokens install (issue #1201): the drainer pair and the rollup
  # pair are current, the tokens pair was never written. Absence is not
  # drift — sync stays refresh-only — so the check stays green and only
  # prints the re-run hint.
  SKIP_TOKENS_UNITS=1 install_queue_units
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "an install without tokens units is not drift"
  check_contains "${CASE_HOME}/out.log" "[queue] tokens: not installed — re-run: factory install for the weekly token report" "the missing tokens pair prints its re-run hint"
  check_not_contains "${CASE_HOME}/out.log" "differs from the repo template" "nothing else is flagged"
  finish_case
}
