# env.sh — rebuild the deterministic demo sandbox for ../demo.tape
# (issue #869). Source this file, then run the taped legs from the same
# shell (the tape's first line sources it; see ../README.md):
#
#   cd test/e2e && vhs demo.tape     # re-renders the committed GIF
#
# Per render it guarantees:
#   - a wiped sandbox at /tmp/factory-demo — the old one is moved to
#     /tmp/opencode/trash/, never rm'd
#   - a bare local origin plus a clean clone that still shows the real
#     repo URL; git's url.insteadOf rewrites the transport to the bare
#     origin, so `git push` in ../demo/bin/push-seeds is a real push
#     that never leaves the machine
#   - a fresh demo GitHub App key pair (openssl, 0600) for genuine
#     RS256 JWT minting in ../demo/bin/gh-app-token; the key and every
#     cached token die with the sandbox, nothing here is a credential
#   - ../demo/api-server.py on an ephemeral 127.0.0.1 port — sibling
#     pidfile /tmp/factory-demo-api.pid (killed if stale) and portfile
#     /tmp/factory-demo-api.port — mirroring the harness's local
#     GITHUB_API stub server
#   - the QUEUE_* export block of test/e2e/run.sh's run_factory, so
#     taped `factory setup` legs exercise the master-shipped paths
#
# Re-sourcing inside the same tape shell is a no-op (DEMO_ACTIVE).
# shellcheck shell=bash

demo_banner() { printf 'demo: %s\n' "$*"; }
demo_die() {
  printf 'demo: ERROR: %s\n' "$*" >&2
  return 1
}

DEMO_ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
DEMO_CHECKOUT=$(cd -- "$DEMO_ROOT/../../.." && pwd -P)
DEMO_REPO=mlhamel/factory-e2e
DEMO_REPO_URL=https://github.com/mlhamel/factory.git
DEMO_BRANCH=main
DEMO_APP_ID=771
DEMO_SANDBOX=/tmp/factory-demo
DEMO_CLONE=$DEMO_SANDBOX/repo
DEMO_ORIGIN=$DEMO_SANDBOX/origin.git
DEMO_HOME=$DEMO_SANDBOX/home
DEMO_APP_KEY=$DEMO_SANDBOX/demo-app-key.pem
DEMO_APP_PUB=$DEMO_SANDBOX/demo-app.pub.pem
DEMO_GITCONF=$DEMO_HOME/gitconfig
DEMO_API_PID=/tmp/factory-demo-api.pid
DEMO_API_PORT=/tmp/factory-demo-api.port
DEMO_LOG=$DEMO_SANDBOX/tools.log

export FACTORY_BIN=$DEMO_CHECKOUT/build/factory
if [ ! -x "$FACTORY_BIN" ]; then
  demo_die "$FACTORY_BIN missing — run 'make build' first" || return 1
fi

if [ "${DEMO_ACTIVE:-}" = "1" ]; then
  demo_banner "environment already active — left untouched"
  return 0
fi

# A stale demo api server (previous render, or its 600 s self-exit
# still pending) must not outlive this one.
if [ -s "$DEMO_API_PID" ]; then
  demo_stale=$(cat "$DEMO_API_PID")
  if kill -0 "$demo_stale" 2>/dev/null; then
    kill "$demo_stale" 2>/dev/null
  fi
  demo_n=0
  while kill -0 "$demo_stale" 2>/dev/null && [ "$demo_n" -lt 10 ]; do
    sleep 0.2
    demo_n=$((demo_n + 1))
  done
fi
unset demo_stale demo_n

# Truncate the sibling state files: the fresh server rewrites both once
# its port is known, and a stale port must never be read as live.
: >"$DEMO_API_PID"
: >"$DEMO_API_PORT"

# Wipe: the previous sandbox moves aside (trash, not rm).
mkdir -p /tmp/opencode/trash
if [ -d "$DEMO_SANDBOX" ]; then
  mv "$DEMO_SANDBOX" "/tmp/opencode/trash/factory-demo-$(date +%s%N)" ||
    { demo_die "cannot move $DEMO_SANDBOX into the trash"; return 1; }
fi
mkdir -p "$DEMO_HOME" "$DEMO_SANDBOX/gh-state" "$DEMO_SANDBOX/token-cache"

# Pinned environment: every byte the terminal shows is a function of
# the repo + these pins, not of the render machine.
export HOME=$DEMO_HOME
export GIT_CONFIG_GLOBAL=$DEMO_GITCONF
export GIT_CONFIG_NOSYSTEM=1
export XDG_CONFIG_HOME=$DEMO_HOME/.config XDG_CACHE_HOME=$DEMO_HOME/.cache
export XDG_STATE_HOME=$DEMO_HOME/.state XDG_DATA_HOME=$DEMO_HOME/.data
mkdir -p "$XDG_CONFIG_HOME" "$XDG_CACHE_HOME" "$XDG_STATE_HOME" "$XDG_DATA_HOME"
export TZ=UTC LC_ALL=C LANG=C

# Pinned git identity; the [url] block is what lets the clone keep
# showing the real repo URL while every transport resolves locally.
cat >"$DEMO_GITCONF" <<'EOF'
[user]
	name = factory-e2e-harness
	email = e2e@factory.invalid
[init]
	defaultBranch = main
[commit]
	gpgsign = false
[core]
	pager = cat
	autocrlf = false
[push]
	default = simple
[gc]
	auto = 0
EOF
printf '[url "file://%s"]\n\tinsteadOf = %s\n' \
  "${DEMO_ORIGIN%.git}" "${DEMO_REPO_URL%.git}" >>"$DEMO_GITCONF"

# Demo App key pair — RS256 minting input, regenerated each render.
( umask 077 && openssl genrsa -out "$DEMO_APP_KEY" 2048 ) >>"$DEMO_LOG" 2>&1 ||
  { demo_die "openssl genrsa failed (see $DEMO_LOG)"; return 1; }
openssl rsa -in "$DEMO_APP_KEY" -pubout -out "$DEMO_APP_PUB" >>"$DEMO_LOG" 2>&1 ||
  { demo_die "openssl pubout failed (see $DEMO_LOG)"; return 1; }

# Bare origin + clean clone. The baseline commit is empty and dated, so
# the seed commit pushed later by ../demo/bin/push-seeds lands at the
# same SHA on every render.
git init --bare --initial-branch=main "$DEMO_ORIGIN" >>"$DEMO_LOG" 2>&1 ||
  { demo_die "git init --bare failed (see $DEMO_LOG)"; return 1; }
git clone --quiet "$DEMO_REPO_URL" "$DEMO_CLONE" >>"$DEMO_LOG" 2>&1 ||
  { demo_die "git clone failed (see $DEMO_LOG)"; return 1; }
GIT_AUTHOR_DATE=2026-01-01T00:00:00+00:00 \
GIT_COMMITTER_DATE=2026-01-01T00:00:00+00:00 \
  git -C "$DEMO_CLONE" commit --allow-empty -q -m 'factory demo: baseline' ||
  { demo_die "baseline commit failed"; return 1; }
git -C "$DEMO_CLONE" push -q origin "HEAD:refs/heads/$DEMO_BRANCH" >>"$DEMO_LOG" 2>&1 ||
  { demo_die "baseline push failed (see $DEMO_LOG)"; return 1; }

# Boot the demo API server on an ephemeral port and wait for it to
# report both the port and a matching sandbox (/ping guard).
python3 "$DEMO_ROOT/api-server.py" "$DEMO_SANDBOX" "$DEMO_ORIGIN" 0 \
  >>"$DEMO_SANDBOX/api.out" 2>&1 &
demo_n=0
while [ ! -s "$DEMO_API_PORT" ] && [ "$demo_n" -lt 50 ]; do
  sleep 0.1
  demo_n=$((demo_n + 1))
done
if [ ! -s "$DEMO_API_PORT" ]; then
  demo_die "api stub did not report its port (see $DEMO_SANDBOX/api.out)"
  return 1
fi
DEMO_API_PORT_VAL=$(cat "$DEMO_API_PORT")
export DEMO_API_URL=http://127.0.0.1:$DEMO_API_PORT_VAL
demo_ping=
demo_n=0
while [ "$demo_n" -lt 50 ]; do
  demo_ping=$(curl -fsS --max-time 2 "$DEMO_API_URL/ping" 2>/dev/null)
  demo_n=$((demo_n + 1))
  case "$demo_ping" in *"$DEMO_SANDBOX"*) break ;; esac
  sleep 0.1
done
case "$demo_ping" in
  *"$DEMO_SANDBOX"*) ;;
  *) demo_die "api stub did not come up (see $DEMO_SANDBOX/api.out)"; return 1 ;;
esac
unset demo_ping demo_n

# The harness export block (test/e2e/run.sh run_factory), plus the demo
# knobs: PATH finds ../demo/bin first (factory probes `gh --version`
# there and LookPath's `opencode` — the stub answers both) and the
# freshly built ./build/factory; prompts default off, scene 3
# re-enables them per leg.
export DEMO_ACTIVE=1
export DEMO_ROOT DEMO_SANDBOX DEMO_CLONE DEMO_ORIGIN
export DEMO_REPO DEMO_REPO_URL DEMO_BRANCH DEMO_APP_ID
export DEMO_APP_KEY DEMO_APP_PUB
export QUEUE_REPO=$DEMO_REPO
export QUEUE_REPO_DIR=$DEMO_CLONE
export QUEUE_SANDBOX=
export QUEUE_GH_APP_TOKEN=$DEMO_ROOT/bin/gh-app-token
export GITHUB_APP_ID=$DEMO_APP_ID
export GITHUB_APP_KEY_FILE=$DEMO_APP_KEY
export GITHUB_API=$DEMO_API_URL
export FACTORY_SETUP_NO_PROMPTS=1
unset GITHUB_TOKEN GH_TOKEN GH_ENTERPRISE_TOKEN GH_API
export PATH=$DEMO_ROOT/bin:$DEMO_CHECKOUT/build:$PATH

# Checkout-executable bits, in case the working tree was written fresh.
chmod 0755 "$DEMO_ROOT/bin/gh-app-token" "$DEMO_ROOT/bin/gh" \
  "$DEMO_ROOT/bin/push-seeds" "$DEMO_ROOT/bin/opencode" \
  "$DEMO_ROOT/bin/systemctl" 2>/dev/null || true

demo_banner "sandbox rebuilt at $DEMO_SANDBOX"
demo_banner "origin + clone ready (transport local via url.insteadOf)"
demo_banner "api stub at $DEMO_API_URL (pid $(cat "$DEMO_API_PID"), up to 600 s)"
return 0
