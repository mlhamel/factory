#!/usr/bin/env bash
set -euo pipefail

# setup-wsl2.sh — one-command bootstrap for a fresh WSL2 distro (issue #806).
#
# Native Linux/macOS machines run ./setup.sh instead; this script is for the
# WSL2 distro, where three things differ (docs/bootstrap.md is the source of
# truth for every step; the rationale lives there, not here):
#
#   1. WSL2 detection           (kernel identity files mirror setup's #803
#                               probes; a native boot dies pointing at setup.sh)
#   2. distro prerequisites     (git, curl, ca-certificates, make via apt-get;
#                               git so the queue checkout's origin resolves)
#   3. systemd enablement       (WSL2 default-off: write-guard [boot] systemd=true
#                               into /etc/wsl.conf, then stop with the verbatim
#                               `wsl --shutdown` manual action while still unactive;
#                               resuming after the restart is a clean no-op)
#   4. pinned opencode CLI      (official V2 install script, versions.env pin;
#                               OPENCODE_VERSION=x.y.z overrides the pin; FORCE_OPENCODE=1
#                               reinstalls; SKIP_OPENCODE=1) + config symlink
#                               (opencode/install.sh)
#   5. pinned Go toolchain      (go/install.sh — the distro go fails go.mod's
#                               requirement; FORCE_GO=1 replaces an old pin; SKIP_GO=1)
#   6. factory CLI              (make install — the make targets prepend the
#                               pinned toolchain to PATH themselves)
#   7. gh + GitHub App auth     (apt/sources.sh + apt/install.sh — the Aptfile
#                               carries gh AND docker-ce, the #805 docker-ce-inside-
#                               distro route; opencode/gh-app.sh install wires the
#                               credential helper; a missing App/key stops with the
#                               auth manual action and the clock-skew hint)
#   8. queue clone/env          (no magic: the queue slug resolves the same way
#                               the drainer's env file does — QUEUE_REPO, or the
#                               invoking checkout's origin remote — and the knobs
#                               are echoed and exported for the setup pass below)
#   9. sandbox install          (docker/gvisor.sh provisions the pinned runsc
#                               runtime, then the #805 proof: `docker run
#                               --runtime=runsc --rm hello-world`. Proven → the
#                               gvisor posture; unproven → the declared docker-sandbox
#                               posture with a loud "gVisor unproven" note — the route
#                               verdict stays #805's deliverable. A daemon that cannot
#                               be verified stops the script loudly, never silently.)
#   10. final `factory setup`   (exercises #803's WSL2 checks; its exit-2 manual
#                               actions are relayed verbatim and stop the script;
#                               the #804 Task Scheduler keepalive is named below —
#                               printed, never executed, no flags invented)
#
# Idempotent: every stage is safe to re-run; resuming after a manual action
# skips what is already in place and re-stops only where Windows input is
# still missing. Windows-side steps are printed actions, never .ps1 files.

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# The "factory" sign: shared cosmetic header (banner.sh at the repo root).
# Renders on a TTY only, skipped under NO_COLOR so captured output stays
# plain; exported FACTORY_SIGN_SHOWN keeps the chained steps signless.
if [ -f "${DIR}/banner.sh" ]; then
  # shellcheck source=/dev/null
  . "${DIR}/banner.sh"
  show_banner
fi

# Version pins — centrally pinned in versions.env (see header there).
# shellcheck source=versions.env
. "${DIR}/versions.env"
OPENCODE_VERSION="${OPENCODE_VERSION:?versions.env did not set OPENCODE_VERSION}"
GO_VERSION="${GO_VERSION:?versions.env did not set GO_VERSION}"

# #803's probes read /proc and /run directly; the sandbox override exists
# so the shell suite can stand up a fixture host without touching this
# machine's own kernel metadata (same pattern as gvisor.sh's GVISOR_* knobs).
WSL_META_DIR="${WSL_META_DIR:-}"

echo "=== factory WSL2 bootstrap: ${DIR} ==="

# 1. WSL2 detection ----------------------------------------------------------
# Mirror setup's #803 identity probes: the kernel release strings name a WSL
# host ("microsoft" or "WSL", case-insensitive; see internal/queue/setup.go).
wsl_osrelease="/proc/sys/kernel/osrelease"
wsl_version="/proc/version"
wsl_systemd_dir="/run/systemd/system"
if [ -n "${WSL_META_DIR}" ]; then
  wsl_osrelease="${WSL_META_DIR}/osrelease"
  wsl_version="${WSL_META_DIR}/version"
  wsl_systemd_dir="${WSL_META_DIR}/systemd"
fi
wsl_osrel="$(cat "${wsl_osrelease}" 2>/dev/null || true)"
wsl_ver="$(cat "${wsl_version}" 2>/dev/null || true)"
# shellcheck disable=SC2001
if printf '%s\n%s' "${wsl_osrel}" "${wsl_ver}" | tr '[:upper:]' '[:lower:]' | grep -qE 'microsoft|wsl'; then
  echo "[wsl2] WSL2 distro detected (kernel: ${wsl_osrel:-unknown})"
else
  echo "[wsl2] this is not a WSL2 distro — ${DIR} is meant for the Linux side of a WSL2 host" >&2
  echo "[wsl2] native Linux/macOS machines: ./setup.sh" >&2
  exit 1
fi
systemd_running() { [ -d "${wsl_systemd_dir}" ]; }

# 2. distro prerequisites ----------------------------------------------------
if [ "${SKIP_PREREQ:-0}" = 1 ]; then
  echo "[prereqs] SKIP_PREREQ=1 — skipping apt-get"
else
  echo "[prereqs] installing git curl ca-certificates make (apt-get)..."
  DEBIAN_FRONTEND=noninteractive sudo apt-get update
  DEBIAN_FRONTEND=noninteractive sudo apt-get install -y git curl ca-certificates make
fi

# 3. systemd enablement ------------------------------------------------------
# Opt in via /etc/wsl.conf, then the VM must be restarted from Windows before
# anything downstream sees pid 1 change — hence this stop. WSL_CONF (sandbox
# override, same pattern as the GVISOR_* knobs) relocates the conf file for
# the shell suite; the default is the real path.
wsl_conf="${WSL_CONF:-/etc/wsl.conf}"
if systemd_running; then
  echo "[systemd] SKIP systemd is already init (${wsl_systemd_dir} exists)"
else
  echo "[systemd] systemd is not running — /etc/wsl.conf"
  if [ -f "${wsl_conf}" ] && grep -qsE '^[[:space:]]*systemd[[:space:]]*=[[:space:]]*true' "${wsl_conf}"; then
    echo "[systemd] /etc/wsl.conf already enables systemd — waiting on the restart"
  else
    wsl_conf_tmp="$(mktemp)"
    if [ -f "${wsl_conf}" ]; then
      cat "${wsl_conf}" > "${wsl_conf_tmp}" 2>/dev/null || {
        echo "[systemd] ERROR cannot read ${wsl_conf} — not overwriting it (sudo?)" >&2
        rm -f "${wsl_conf_tmp}"
        exit 1
      }
      printf '\n' >> "${wsl_conf_tmp}"
    fi
    printf '[boot]\nsystemd=true\n' >> "${wsl_conf_tmp}"
    sudo install -m 0644 "${wsl_conf_tmp}" "${wsl_conf}"
    rm -f "${wsl_conf_tmp}"
    echo "[systemd] enabled: [boot] systemd=true written to ${wsl_conf}"
  fi
  echo "=== MANUAL ACTION — systemd enablement (Windows side) ==="
  echo "  1. exit this distro, then run from Windows: wsl --shutdown"
  echo "  2. restart the distro and re-run setup-wsl2.sh — it resumes from"
  echo "     here (the same install.sh one-liner reaches this resume too:"
  echo "     it detects WSL2 and chains back into this script)"
  echo "  hint: a restarted distro's clock may drift: resync with hwclock -s (root) or by restarting the distro"
  exit 2
fi

# 4. pinned opencode CLI -----------------------------------------------------
if [ "${SKIP_OPENCODE:-0}" = 1 ]; then
  echo "[opencode] SKIP_OPENCODE=1 — skipping binary install"
else
  if command -v opencode >/dev/null 2>&1; then
    oc_bin="$(command -v opencode)"
    oc_ver="$(opencode --version 2>/dev/null | head -1 || true)"
    oc_installed_ver="$(printf '%s' "${oc_ver:-}" | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1 || true)"
    if [ "${oc_installed_ver}" = "${OPENCODE_VERSION}" ]; then
      echo "[opencode] SKIP ${oc_bin} (${oc_ver:-unknown}) already at the pin; FORCE_OPENCODE=1 to reinstall"
    elif [ "${FORCE_OPENCODE:-0}" = 1 ]; then
      echo "[opencode] FORCE_OPENCODE=1 — replacing ${oc_bin} (${oc_installed_ver:-unknown}) with pinned ${OPENCODE_VERSION}"
      curl -fsSL https://opencode.ai/v2/install | bash -s -- --version "${OPENCODE_VERSION}"
    else
      echo "[opencode] SKIP ${oc_bin} (${oc_ver:-unknown}) already installed" >&2
      echo "[opencode] NOTE installed ${oc_installed_ver:-unknown} differs from pinned ${OPENCODE_VERSION} — FORCE_OPENCODE=1 to align" >&2
    fi
  else
    echo "[opencode] running official V2 install script (pinned ${OPENCODE_VERSION})..."
    curl -fsSL https://opencode.ai/v2/install | bash -s -- --version "${OPENCODE_VERSION}"
    command -v opencode >/dev/null 2>&1 || {
      echo "[opencode] installed but not on PATH in this shell; re-run setup-wsl2.sh from a fresh shell" >&2
    }
  fi
fi

echo "[config] deploying opencode config (opencode/install.sh)..."
"${DIR}/opencode/install.sh"

# 5. pinned Go toolchain -----------------------------------------------------
if [ "${SKIP_GO:-0}" = 1 ]; then
  echo "[go] SKIP_GO=1 — skipping Go toolchain install"
else
  echo "[go] installing pinned toolchain go${GO_VERSION} (GO_PREFIX/GO_BIN_DIR overrides supported)..."
  "${DIR}/go/install.sh"
  if ! command -v go >/dev/null 2>&1 || ! go version 2>/dev/null | grep -qF "go${GO_VERSION}"; then
    echo "[go] go${GO_VERSION} did not resolve — retrying with FORCE_GO=1..."
    FORCE_GO=1 "${DIR}/go/install.sh"
  fi
  if ! command -v go >/dev/null 2>&1 || ! go version 2>/dev/null | grep -qF "go${GO_VERSION}"; then
    echo "[go] ERROR go${GO_VERSION} still not on PATH — export PATH=\"<install-prefix>/bin:\$PATH\" and re-run" >&2
    exit 1
  fi
fi

# 6. factory CLI -------------------------------------------------------------
# make prepends the pinned toolchain to PATH whenever the resolved go is
# older than go.mod's requirement — no hand-pinned env here.
echo "[factory] make install (factory CLI into ~/.local/bin)..."
make install
command -v factory >/dev/null 2>&1 || {
  echo "[factory] installed but not on PATH in this shell; export PATH=\"\$HOME/.local/bin:\$PATH\" and re-run" >&2
}

# 7. gh + GitHub App auth ----------------------------------------------------
# The Aptfile carries gh AND docker-ce (the #805 docker-ce-inside-distro
# route), so this install feeds the sandbox stage as well; apt/install.sh
# is itself idempotent, so "either missing" is the only check here.
if [ "${SKIP_PACKAGES:-0}" = 1 ]; then
  echo "[packages] SKIP_PACKAGES=1 — skipping the Aptfile install"
elif command -v gh >/dev/null 2>&1 && command -v docker >/dev/null 2>&1; then
  echo "[packages] SKIP gh and docker present"
else
  echo "[packages] configuring sources, installing the Aptfile (gh, docker-ce, ...)..."
  sudo "${DIR}/apt/sources.sh"
  sudo "${DIR}/apt/install.sh"
fi

echo "[gh-app] wiring the GitHub App credential helper (opencode/gh-app.sh install)..."
if "${DIR}/opencode/gh-app.sh" install; then
  echo "[gh-app] credential helper wired"
else
  echo "=== MANUAL ACTION — GitHub App auth (once, human step) ===" >&2
  echo "  create the GitHub App and its key on this machine, then re-run setup-wsl2.sh:" >&2
  echo "    steps: docs/github-app-opencode.md" >&2
  echo "    artifacts: <HOME>/.config/openhands/github-app.pem (mode 600) + github-app.conf (GITHUB_APP_ID=<integer>)" >&2
  echo "  hint: token minting rejects a skewed clock — resync the distro clock with hwclock -s (root) or by restarting the distro" >&2
  exit 2
fi

# 8. queue clone/env ---------------------------------------------------------
# Same resolution as the drainer's env file: QUEUE_REPO, else the invoking
# checkout's origin remote. Nothing is written here — the knobs are echoed
# and exported for the setup pass below; `factory install` renders the env
# file (docs/queue-drainer.md).
queue_slug="${QUEUE_REPO:-}"
if [ -z "${queue_slug}" ]; then
  remote_url="$(git -C "${DIR}" remote get-url origin 2>/dev/null || true)"
  # shellcheck disable=SC2001
  queue_slug="$(printf '%s' "${remote_url}" | sed -E 's#^https?://[^/]+/##; s#^git@[^:]+:##; s#\.git$##; s#/+$##')"
fi
if [ -z "${queue_slug}" ]; then
  echo "[queue] ERROR could not resolve the queue slug" >&2
  echo "[queue] set QUEUE_REPO=owner/repo and re-run setup-wsl2.sh (or re-run from the queue checkout itself)" >&2
  exit 1
fi
QUEUE_REPO="${queue_slug}"
QUEUE_REPO_DIR="${QUEUE_REPO_DIR:-${DIR}}"
export QUEUE_REPO QUEUE_REPO_DIR
echo "[queue] QUEUE_REPO=${QUEUE_REPO} QUEUE_REPO_DIR=${QUEUE_REPO_DIR}"

# 9. sandbox install ---------------------------------------------------------
# The #805 route (docker-ce inside the distro + runsc) provisioned by the
# repo's own installer, then the proof command verbatim.
if [ "${SKIP_SANDBOX:-0}" = 1 ]; then
  echo "[sandbox] SKIP_SANDBOX=1 — skipping gvisor provisioning and proof"
else
  echo "[sandbox] checking the docker daemon..."
  command -v docker >/dev/null 2>&1 || {
    echo "[sandbox] ERROR docker is not installed — the packages stage should have installed docker-ce; re-run setup-wsl2.sh" >&2
    exit 1
  }
  docker info >/dev/null 2>&1 || {
    echo "[sandbox] ERROR docker daemon not reachable (docker info failed) — cannot verify the sandbox here" >&2
    echo "[sandbox] start the daemon (systemd distro: sudo systemctl start docker; pre systemd: sudo service docker start) and re-run" >&2
    exit 1
  }
  echo "[sandbox] provisioning the pinned runsc runtime (docker/gvisor.sh)..."
  if "${DIR}/docker/gvisor.sh"; then
    echo "[sandbox] runsc runtime provisioned"
  else
    echo "[sandbox] WARNING gvisor provisioning failed — treating runsc as unproven" >&2
  fi
  echo "[sandbox] proving runsc: docker run --runtime=runsc --rm hello-world"
  if docker run --runtime=runsc --rm hello-world; then
    QUEUE_SANDBOX="gvisor"
    export QUEUE_SANDBOX
    echo "[sandbox] QUEUE_SANDBOX=${QUEUE_SANDBOX} — runsc proof passed"
  else
    # Never a silent downgrade: the daemon works, the runsc route does not
    # (yet). The script declares the docker-sandbox posture loudly — the
    # route/gVisor verdict stays #805's deliverable, and a host that must
    # not run without gVisor can stop here instead.
    QUEUE_SANDBOX="docker"
    export QUEUE_SANDBOX
    echo "[sandbox] QUEUE_SANDBOX=${QUEUE_SANDBOX} — WARNING gVisor unproven: the runsc probe failed" >&2
    echo "[sandbox] the container posture is docker-sandbox; the #805 route stays open (docker/gvisor.sh status re-checks)" >&2
  fi
fi

# 10. final `factory setup` pass ---------------------------------------------
# Exercises #803's WSL2 checks among setup's own; an exit 2 means setup
# named manual actions on stdout — relay and stop, never paper over.
echo "[setup] running the final factory setup pass..."
setup_rc=0
factory setup || setup_rc=$?
if [ "${setup_rc}" -ne 0 ]; then
  if [ "${setup_rc}" -eq 2 ]; then
    echo "=== factory setup named manual actions above (exit 2) — fix them, then re-run setup-wsl2.sh ===" >&2
  else
    echo "=== factory setup failed (exit ${setup_rc}) — see the output above, then re-run setup-wsl2.sh ===" >&2
  fi
  exit "${setup_rc}"
fi

echo "=== MANUAL ACTION — drain keepalive (Windows side, once) ==="
echo "  the WSL2 VM stops when the last Linux session closes, killing the drain timer; keep it alive:"
echo '    schtasks /create ... /tr "wsl.exe -d <DISTRO> -- <long-running hold>"  (runs at logon)'
echo "    plus the vmIdleTimeout knob in the Windows user's .wslconfig"
echo "  sketch only — verify on real WSL2 hardware (issue #804; factory setup will name this itself once that lands)"
echo "=== factory WSL2 bootstrap complete — next: factory install renders the drainer units (docs/queue-drainer.md) ==="
