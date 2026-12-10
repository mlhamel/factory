#!/usr/bin/env bash
# session-run.sh — run one factory queue job in a per-session Docker container
# (issue #240 prototype).
#
# Mirrors internal/queue/env.go + sessionRun: per-session worktree/clone under
# <root>/worktrees, log at <root>/logs/issue-<n>-<stamp>.log, bot git identity,
# GitHub App token plumbing, then `opencode run --standalone --auto --archived
# --title T -m M -- <prompt>` with stdout/stderr into the log file, teardown
# by container --rm.
#
#   docker/session-run.sh 240 [--prompt TEXT | --prompt-file PATH]
#                             [--image TAG] [--network bridge|host] [--dry-run]
#
# Env: QUEUE_REPO, QUEUE_REPO_DIR, QUEUE_LOG_DIR, QUEUE_WORKTREE_DIR,
#      QUEUE_GH_APP_ID, QUEUE_MODEL, QUEUE_TIMEOUT_SECONDS,
#      QUEUE_DOCKER_CPUS, QUEUE_DOCKER_MEMORY, QUEUE_DOCKER_PIDS,
#      QUEUE_DOCKER_IMAGE, QUEUE_DOCKER_NETWORK
set -euo pipefail

usage() {
  echo "usage: $0 ISSUE-NUMBER [--prompt TEXT | --prompt-file PATH] [--image TAG] [--network MODE] [--dry-run]" >&2
  exit 2
}

issue=""
prompt=""
prompt_file=""
image=""
netmode=""
dry_run=0
while [ $# -gt 0 ]; do
  case "$1" in
    --prompt) [ $# -ge 2 ] || usage; prompt="$2"; shift 2 ;;
    --prompt-file) [ $# -ge 2 ] || usage; prompt_file="$2"; shift 2 ;;
    --image) [ $# -ge 2 ] || usage; image="$2"; shift 2 ;;
    --network) [ $# -ge 2 ] || usage; netmode="$2"; shift 2 ;;
    --dry-run) dry_run=1; shift ;;
    -h|--help) usage ;;
    *) if [ -z "$issue" ]; then issue="$1"; shift; else usage; fi ;;
  esac
done
case "$issue" in ''|*[!0-9]*) usage ;; esac

repo="${QUEUE_REPO:-mlhamel/factory}"
repo_dir="${QUEUE_REPO_DIR:-$HOME/src/github.com/mlhamel/factory}"
root="${FACTORY_QUEUE_ROOT:-$HOME/.local/share/factory/queue/${repo//\//-}}"
worktree_dir="${QUEUE_WORKTREE_DIR:-$root/worktrees}"
log_dir="${QUEUE_LOG_DIR:-$root/logs}"
model="${QUEUE_MODEL:-ollama/glm-5.3-flash:cloud}"
secs="${QUEUE_TIMEOUT_SECONDS:-3600}"
cpus="${QUEUE_DOCKER_CPUS:-4}"
memory="${QUEUE_DOCKER_MEMORY:-8g}"
pids="${QUEUE_DOCKER_PIDS:-512}"
image="${image:-${QUEUE_DOCKER_IMAGE:-factory-queue-factory:2.4.5}}"
netmode="${netmode:-${QUEUE_DOCKER_NETWORK:-bridge}}"
case "$netmode" in
  bridge|host) ;;
  *) echo "unsupported network mode: $netmode (bridge|host)" >&2; exit 2 ;;
esac

if [ -n "$prompt_file" ]; then
  [ ! -f "$prompt_file" ] && { echo "no prompt file: $prompt_file" >&2; exit 2; }
  prompt="$(cat "$prompt_file")"
fi
[ -n "$prompt" ] || { echo "no prompt: pass --prompt or --prompt-file" >&2; exit 2; }

for tool in docker git; do
  command -v "$tool" >/dev/null || { echo "missing tool: $tool" >&2; exit 3; }
done
[ -d "$repo_dir/.git" ] || { echo "repo checkout missing: $repo_dir" >&2; exit 3; }
[ -x "$repo_dir/openhands/bin/gh-app-token" ] || { echo "gh-app-token missing in $repo_dir" >&2; exit 3; }

stamp="${QUEUE_DOCKER_STAMP:-$(date +%Y%m%d%H%M%S)}"
dir="$worktree_dir/docker-$issue-$stamp"
title="queue #$issue (docker proto)"

# One EXIT trap for the whole session: clear the minted token file if one
# exists, then always point at the clone kept for salvage. Installed
# before any token is minted so there is no window where a 0600 token
# file outlives the session.
gh_token_file=""
# shellcheck disable=SC2329  # invoked via the EXIT trap; shellcheck misses the link when the script ends with exit
cleanup() {
  if [ -n "$gh_token_file" ] && [ -f "$gh_token_file" ]; then
    : > "$gh_token_file"
    rm -f "$gh_token_file"
  fi
  echo "session dir kept for salvage: $dir (delete when done)" >&2
}

echo "queue-docker: session dir $dir"
git clone --quiet "$repo_dir" "$dir"
trap cleanup EXIT

origin="$(git -C "$repo_dir" config --get remote.origin.url || true)"
case "$origin" in
  https://github.com/*) ;;
  git@github.com:*) origin="https://github.com/${origin#git@github.com:}" ;;
  '') origin="https://github.com/$repo.git" ;;
  *) echo "unsupported origin URL: $origin (push needs HTTPS + App credential helper)" >&2; exit 3 ;;
esac
git -C "$dir" remote set-url origin "$origin"
echo ".oc-xdg/" >> "$dir/.git/info/exclude"

name="$(git -C "$repo_dir" config user.name || echo 'mlhamel-openhands-agent[bot]')"
email="$(git -C "$repo_dir" config user.email || echo 'mlhamel-openhands-agent[bot]@users.noreply.github.com')"
git -C "$dir" config user.name "$name"
git -C "$dir" config user.email "$email"

mkdir -p "$log_dir"
logfile="$log_dir/${QUEUE_DOCKER_LOG_NAME:-issue-$issue-$stamp.log}"
: > "$logfile"
chmod 644 "$logfile"

cfg="$dir/.oc-xdg/opencode"
mkdir -p "$cfg"
base_cfg="$repo_dir/opencode/opencode.json"
if [ -f "$base_cfg" ]; then
  case "$netmode" in
    host) cp "$base_cfg" "$cfg/opencode.json" ;;
    bridge) sed -e "s/localhost:11434/host.docker.internal:11434/g" \
                -e "s/127\.0\.0\.1:11434/host.docker.internal:11434/g" \
                                                              "$base_cfg" > "$cfg/opencode.json" ;;
  esac
  instr="$repo_dir/opencode/agent_sssm_instructions.md"
  if [ -f "$instr" ]; then
    cp "$instr" "$cfg/agent_sssm_instructions.md"
    sed -i "s#~/.config/opencode/agent_sssm_instructions.md#/workspace/.oc-xdg/opencode/agent_sssm_instructions.md#g" "$cfg/opencode.json"
  fi
fi

conf="${GITHUB_APP_CONF:-$HOME/.config/openhands/github-app.conf}"
app_id="${QUEUE_GH_APP_ID:-${GITHUB_APP_ID:-}}"
if [ -z "$app_id" ] && [ -f "$conf" ]; then
  app_id="$(sed -n 's/^GITHUB_APP_ID=//p' "$conf" | head -n1 | tr -d "\"'[:space:]")"
fi
[ -n "$app_id" ] || { echo "GITHUB_APP_ID not set and no $conf" >&2; exit 3; }
key_file="${GITHUB_APP_KEY_FILE:-$HOME/.config/openhands/github-app.pem}"
[ -f "$key_file" ] || { echo "GitHub App key missing: $key_file" >&2; exit 3; }

if [ "$dry_run" = 1 ]; then
  # Dry run mints no real token (#246): the placeholder keeps the printed
  # /secrets/gh-token ro-mount identical without burning a token mint.
  token_dir="${XDG_RUNTIME_DIR:-/tmp}"
  gh_token_file="$(umask 077 && mktemp "$token_dir/factory-gh-token-dryrun.XXXXXXXX")"
  printf '%s' '<dry-run placeholder: not a real GitHub App token>' > "$gh_token_file"
  chmod 600 "$gh_token_file"
  echo "queue-docker: dry-run — gh token NOT minted; placeholder $gh_token_file"
else
  if token="$("$repo_dir/openhands/bin/gh-app-token" token --repo "$repo" 2>/dev/null)"; then
    echo "queue-docker: gh token minted ok (${#token} chars)"
    token_dir="${XDG_RUNTIME_DIR:-/tmp}"
    if [ -z "${XDG_RUNTIME_DIR:-}" ]; then
      echo "queue-docker: WARN XDG_RUNTIME_DIR unset; token file falls back to $token_dir (still mode 0600)" >&2
    fi
    gh_token_file="$(umask 077 && mktemp "$token_dir/factory-gh-token.XXXXXXXX")"
    printf '%s' "$token" > "$gh_token_file"
    chmod 600 "$gh_token_file"
    unset token
  else
    echo "queue-docker: WARN gh token mint failed; gh CLI will be unauthenticated (git push still mints via credential helper)" >&2
  fi
fi

docker_args=(
  --rm
  --name "factory-queue-$issue-$stamp"
  --user "$(id -u):$(id -g)"
  --network "$netmode"
  --cpus "$cpus"
  --memory "$memory"
  --pids-limit "$pids"
  --cap-drop ALL
  --security-opt no-new-privileges
  --read-only
  --tmpfs "/tmp:rw,exec,size=2g,mode=1777"
  --tmpfs "/home/agent:rw,exec,size=1g,mode=1777"
  --tmpfs /run
  -v "$dir:/workspace"
  -v "$dir/.oc-xdg:/workspace/.oc-xdg:ro"
  -v "$logfile:/logs/session.log"
  -v "$key_file:/secrets/github-app.pem:ro"
  -w /workspace
  -e XDG_CONFIG_HOME=/workspace/.oc-xdg
  -e GITHUB_APP_ID="$app_id"
  -e GITHUB_APP_KEY_FILE=/secrets/github-app.pem
  -e TITLE="$title"
  -e MODEL="$model"
  -e PROMPT="$prompt"
  -e SESSION_TIMEOUT="$secs"
)
if [ -n "$gh_token_file" ]; then
  docker_args+=(-v "$gh_token_file:/secrets/gh-token:ro")
fi
if [ "$netmode" = bridge ]; then
  docker_args+=(--add-host host.docker.internal:host-gateway)
fi

echo "queue-docker: container factory-queue-$issue-$stamp ($cpus cpus, $memory, net=$netmode)"
echo "queue-docker: log $logfile"

# single-quoted on purpose: the variables expand inside the container shell, not here
# shellcheck disable=SC2016
inner_cmd='export GH_TOKEN="$(cat /secrets/gh-token 2>/dev/null || true)"; exec timeout "${SESSION_TIMEOUT}s" opencode run --standalone --auto --archived --format json --title "${TITLE}" -m "${MODEL}" -- "${PROMPT}" > /logs/session.log 2>&1'

if [ "$dry_run" = 1 ]; then
  printf 'docker run'
  for a in "${docker_args[@]}"; do
    case "$a" in
      GITHUB_APP_ID=*) a="GITHUB_APP_ID=<redacted>" ;;
      PROMPT=*) a="PROMPT=<redacted len=${#prompt}>" ;;
    esac
    printf ' %q' "$a"
  done
  printf '\n'
  printf 'bash -c: %q\n' "$inner_cmd"
  exit 0
fi

rc=0
start=$SECONDS
docker run "${docker_args[@]}" "$image" bash -c "$inner_cmd" || rc=$?
elapsed=$(( SECONDS - start ))

echo "queue-docker: session exited rc=$rc after ${elapsed}s — log: $logfile"
exit "$rc"
