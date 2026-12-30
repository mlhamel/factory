#!/usr/bin/env bash
# session-run.sh — run one queue job in a per-session Docker container
# (issue #240 prototype).
#
# Mirrors internal/queue/env.go + sessionRun: per-session worktree/clone under
# <root>/worktrees, log at <root>/logs/issue-<n>-<stamp>.log, bot git identity,
# GitHub App token plumbing, then `opencode run --standalone --auto --archived
# --title T -m M -- <prompt>` with stdout/stderr into the log file, teardown
# by container --rm.
#
#   docker/session-run.sh 240 [--prompt TEXT | --prompt-file PATH]
#                             [--image TAG] [--network fence|bridge|host]
#                             [--dry-run]
#
# Env: QUEUE_REPO, QUEUE_REPO_DIR, QUEUE_LOG_DIR, QUEUE_WORKTREE_DIR,
#      QUEUE_GH_APP_ID, QUEUE_MODEL, QUEUE_TIMEOUT_SECONDS,
#      QUEUE_DOCKER_CPUS, QUEUE_DOCKER_MEMORY, QUEUE_DOCKER_PIDS,
#      QUEUE_DOCKER_IMAGE, QUEUE_DOCKER_NETWORK
#
# fence is the default network mode: a per-session `docker network create
# --internal` bridge (dockerd drops everything not routed to the fence's
# gateway) plus a host-side CONNECT allow-list proxy (docker/egress-proxy.py,
# EGRESS_ALLOW_HOSTS below) that the container reaches through HTTPS_PROXY.
# bridge|host are the loud, explicit, unfenced override modes.
set -euo pipefail

script_dir="$(cd "$(dirname "$0")" && pwd)"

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
secs="${QUEUE_TIMEOUT_SECONDS:-3600}"
cpus="${QUEUE_DOCKER_CPUS:-4}"
memory="${QUEUE_DOCKER_MEMORY:-8g}"
pids="${QUEUE_DOCKER_PIDS:-512}"
# versions.env is the single source of truth for the two derivations
# here (#644, #1097): the default image tag follows OPENCODE_VERSION
# and — #1097 — the session model follows MODEL_DEFAULT (the Go side
# embeds the same pin via pins.go, so what a keyless session bills and
# labels as is one shared truth). --image and QUEUE_DOCKER_IMAGE stay
# the explicit overrides with the precedence below; QUEUE_MODEL does
# the same for the model. Sourced in a subshell, so versions.env's
# exports stay local — nothing pollutes the launcher's environment.
if ! versions_out="$(. "${script_dir}/../versions.env" >/dev/null 2>&1 && printf '%s\n%s' "${OPENCODE_VERSION:-}" "${MODEL_DEFAULT:-}")"; then
  echo "session-run: could not read versions.env from ${script_dir}/../versions.env" >&2
  exit 1
fi
oc_version="$(printf '%s' "${versions_out}" | sed -n '1p')"
default_model="$(printf '%s' "${versions_out}" | sed -n '2p')"
if [ -z "${oc_version}" ] || [ -z "${default_model}" ]; then
  echo "session-run: missing OPENCODE_VERSION or MODEL_DEFAULT pin in versions.env" >&2
  exit 1
fi
model="${QUEUE_MODEL:-${default_model}}"
image="${image:-${QUEUE_DOCKER_IMAGE:-factory-queue-factory:${oc_version}}}"
netmode="${netmode:-${QUEUE_DOCKER_NETWORK:-fence}}"
# QUEUE_DOCKER_RUNTIME (#597): optional docker --runtime passthrough.
# Unset keeps the daemon default; a set value rides the run line.
runtime="${QUEUE_DOCKER_RUNTIME:-}"
case "$netmode" in
  fence|bridge|host) ;;
  *) echo "unsupported network mode: $netmode (fence|bridge|host)" >&2; exit 2 ;;
esac
case "$netmode" in
  bridge|host)
    echo "queue-docker: WARN network=$netmode override: session container is UNFENCED (full egress, no allow-list; fence is the default)" >&2 ;;
esac

# Provider-scoped sandbox fencing (#860): a selected provider routes its
# API key into the container and — fence mode only — opens exactly that
# provider's API host in the egress allow-list. The mapping here mirrors
# providerEnvKeys/providerEgressHosts in internal/queue/keys.go, kept in
# lockstep by the Go test TestProviderSandboxMappingLockstep. Ollama
# adds no host: its API is the local model gateway (host.docker.internal),
# which is exempt from the proxy (NO_PROXY) — its traffic never consults
# the allow-list, so no fence host exists for it. Unknown values abort
# (fail-closed) — resolveProviderKey rejects them upstream, so this
# guards the manual path. An unset provider keeps the pre-#860 behavior:
# no key carve, no extra host.
provider_key_var=""
provider_egress_host=""
provider=""
if [ -n "${QUEUE_PROVIDER:-}" ]; then
  provider="${QUEUE_PROVIDER,,}"
  case "$provider" in
    anthropic)
      provider_key_var="ANTHROPIC_API_KEY"
      provider_egress_host="api.anthropic.com"
      ;;
    openai)
      provider_key_var="OPENAI_API_KEY"
      provider_egress_host="api.openai.com"
      ;;
    ollama)
      provider_key_var="OLLAMA_API_KEY"
      provider_egress_host=""
      ;;
    *)
      echo "queue-docker: unknown provider '$QUEUE_PROVIDER'; aborting (fail-closed)" >&2
      exit 3
      ;;
  esac
fi

# #1239: the opt-in advisor mirrors the worker carve for its egress
# host only. No advisor key is touched here — the advisor credential is
# validated at dispatch and stays on the launcher env; the consult
# engine consumes it (#1240). An unset advisor adds no host and no env
# entry: the default pass is byte-identical. Unknown values abort
# (fail-closed), same posture as the worker arm.
advisor=""
advisor_egress_host=""
if [ -n "${QUEUE_ADVISOR:-}" ]; then
  advisor="${QUEUE_ADVISOR,,}"
  case "$advisor" in
    anthropic)
      advisor_egress_host="api.anthropic.com"
      ;;
    openai)
      advisor_egress_host="api.openai.com"
      ;;
    ollama)
      advisor_egress_host=""
      ;;
    *)
      echo "queue-docker: unknown advisor '$QUEUE_ADVISOR'; aborting (fail-closed)" >&2
      exit 3
      ;;
  esac
fi

# Egress fence allow-list (#612, #649): defaults live in the data file
# beside this script — one exact hostname per line, '#' comments and
# blank lines ignored — so the shared list is config, not code;
# docs/queue-docker.md "Egress fence" carries the rationale per host.
# Per-repo extras ride factory.toml egress_allow_hosts via
# QUEUE_EGRESS_ALLOW_HOSTS (csv): additive only, the defaults can
# never be revoked. A missing or host-less data file aborts
# (fail-closed) — fence mode only: the bridge|host overrides are
# unfenced by declaration and never reach for the list.
EGRESS_ALLOW_HOSTS=()
if [ "$netmode" = "fence" ]; then
  _egress_list="$script_dir/egress-allow-hosts.txt"
  if [ ! -f "$_egress_list" ]; then
    echo "queue-docker: $_egress_list missing; aborting (fail-closed)" >&2
    exit 3
  fi
  while IFS= read -r _egress_line || [ -n "$_egress_line" ]; do
    _egress_line="${_egress_line%%#*}"
    _egress_line="${_egress_line#"${_egress_line%%[![:space:]]*}"}"
    _egress_line="${_egress_line%"${_egress_line##*[![:space:]]}"}"
    if [ -n "$_egress_line" ]; then
      EGRESS_ALLOW_HOSTS+=("$_egress_line")
    fi
  done < "$_egress_list"
  if [ "${#EGRESS_ALLOW_HOSTS[@]}" -eq 0 ]; then
    echo "queue-docker: $_egress_list has no allow-listed host; aborting (fail-closed)" >&2
    exit 3
  fi
  if [ -n "${QUEUE_EGRESS_ALLOW_HOSTS:-}" ]; then
    IFS=',' read -r -a _egress_extras <<<"$QUEUE_EGRESS_ALLOW_HOSTS" || true
    if [ "${#_egress_extras[@]}" -gt 0 ]; then
      for _egress_extra in "${_egress_extras[@]}"; do
        _egress_extra="${_egress_extra#"${_egress_extra%%[![:space:]]*}"}"
        _egress_extra="${_egress_extra%"${_egress_extra##*[![:space:]]}"}"
        if [ -n "$_egress_extra" ]; then
          EGRESS_ALLOW_HOSTS+=("$_egress_extra")
        fi
      done
    fi
  fi
  # #860: the selected provider's API host joins the effective
  # allow-list — additive, after the defaults and extras, so the
  # fence line reads defaults, extras, provider host.
  if [ -n "$provider_egress_host" ]; then
    EGRESS_ALLOW_HOSTS+=("$provider_egress_host")
  fi
  # #1239: the advisor's API host joins on top of the worker carve —
  # additive, skipped when it is the worker's host already (no
  # duplicate entry) or empty (ollama, whose local gateway is exempt
  # via NO_PROXY and never reaches the allow-list).
  if [ -n "$advisor_egress_host" ] && [ "$advisor_egress_host" != "$provider_egress_host" ]; then
    EGRESS_ALLOW_HOSTS+=("$advisor_egress_host")
  fi
fi
run_network="$netmode"

if [ -n "$prompt_file" ]; then
  [ ! -f "$prompt_file" ] && { echo "no prompt file: $prompt_file" >&2; exit 2; }
  prompt="$(cat "$prompt_file")"
fi
[ -n "$prompt" ] || { echo "no prompt: pass --prompt or --prompt-file" >&2; exit 2; }

for tool in docker git; do
  command -v "$tool" >/dev/null || { echo "missing tool: $tool" >&2; exit 3; }
done
[ -d "$repo_dir/.git" ] || { echo "repo checkout missing: $repo_dir" >&2; exit 3; }

stamp="${QUEUE_DOCKER_STAMP:-$(date +%Y%m%d%H%M%S)}"
dir="$worktree_dir/docker-$issue-$stamp"
title="queue #$issue (docker proto)"

# One EXIT trap for the whole session: tear down the egress fence if one
# was provisioned, then always point at the clone kept for salvage.
# #891: no minted token file here — the token never exists on the host;
# the container mints its own inside the session (see inner_cmd).
fence_net=""
fence_proxy_pid=""
fence_port_file=""
fence_pid_file=""
# shellcheck disable=SC2329  # invoked via the EXIT trap; shellcheck misses the link when the script ends with exit
cleanup() {
  if [ -n "$fence_proxy_pid" ]; then
    kill "$fence_proxy_pid" 2>/dev/null || true
    wait "$fence_proxy_pid" 2>/dev/null || true
  fi
  [ -z "$fence_port_file" ] || rm -f "$fence_port_file"
  [ -z "$fence_pid_file" ] || rm -f "$fence_pid_file"
  if [ -n "$fence_net" ]; then
    docker network rm "$fence_net" >/dev/null 2>&1 || true
  fi
  echo "session dir kept for salvage: $dir (delete when done)" >&2
}

# salvage_wip DIR — teardown salvage (#918). A session that dies on its
# timeout or exits non-zero can leave uncommitted work in the mounted
# clone. Best-effort on the way out: a dirty tree becomes one WIP commit
# on agent/wip-salvage-<issue>-<stamp> — the clone's user config already
# carries the bot identity — pushed with the image's one-shot credential
# helper (a fresh App token mint per salvage, no staged token file); a
# clean tree with unpushed commits gets its current branch pushed as-is,
# never re-committed and never force-pushed. A clean, fully pushed clone
# is a no-op. Every step is guarded so the salvage never masks the
# session's own exit code: failures are WARNs and the caller's rc stands.
salvage_wip() {
  local clone="$1"
  local branch="agent/wip-salvage-$issue-$stamp"
  local status unpushed head_branch
  if [ ! -d "$clone/.git" ]; then
    echo "queue-docker: WARN WIP salvage: no clone at $clone" >&2
    return 0
  fi
  status="$(git -C "$clone" status --porcelain 2>/dev/null)" || status=""
  if [ -n "$status" ]; then
    if git -C "$clone" checkout -b "$branch" || git -C "$clone" checkout "$branch"; then
      if git -C "$clone" add -A && git -C "$clone" commit -m "WIP: salvage for issue $issue ($stamp)"; then
        if salvage_push "$clone" "$branch"; then
          echo "queue-docker: WIP salvage pushed $branch"
        else
          echo "queue-docker: WARN WIP salvage: push $branch failed" >&2
        fi
      else
        echo "queue-docker: WARN WIP salvage: commit failed" >&2
      fi
    else
      echo "queue-docker: WARN WIP salvage: could not check out $branch" >&2
    fi
    return 0
  fi
  unpushed="$(git -C "$clone" rev-list --count HEAD --not --remotes 2>/dev/null)" || unpushed=0
  case "$unpushed" in ''|*[!0-9]*) unpushed=0 ;; esac
  if [ "$unpushed" -gt 0 ]; then
    head_branch="$(git -C "$clone" rev-parse --abbrev-ref HEAD 2>/dev/null)" || head_branch=""
    if [ -z "$head_branch" ] || [ "$head_branch" = "HEAD" ]; then
      head_branch="$branch"
    fi
    if salvage_push "$clone" "$head_branch"; then
      echo "queue-docker: WIP salvage pushed $head_branch"
    else
      echo "queue-docker: WARN WIP salvage: push $head_branch failed" >&2
    fi
  else
    echo "queue-docker: WIP salvage: clean clone, nothing to salvage"
  fi
}

# salvage_push CLONE BRANCH — one-shot push through the App credential
# helper chain (a cleared default helper first, then the repo's
# gh-app-token credential mode — the same contract the container's baked
# helper serves). App id and key ride the env; nothing is tokenized here.
salvage_push() {
  GITHUB_APP_ID="$app_id" GITHUB_APP_KEY_FILE="$key_file" \
    git -C "$1" \
      -c "credential.helper=" \
      -c "credential.helper=$script_dir/../opencode/bin/gh-app-token credential" \
      push origin "HEAD:refs/heads/$2"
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
# #945: what reaches the session config is only what is committed on the
# queue's default branch — the drainer carves slot worktrees from
# refs/remotes/origin/<default> (internal/queue/run.go, addWorktreeForClaim)
# — so an uncommitted or unmerged config remedy never lands in the
# container; land it on the default branch first.
base_cfg="$repo_dir/opencode/opencode.json"
dot_cfg="$repo_dir/.opencode/opencode.json"
# #945 (fail-closed derivation): dot-dir repos (e.g. mlhamel/second-velocity)
# keep their opencode config under .opencode/; the pre-#945 derivation
# probed only the non-dot path and failed open — a configless repo launched
# with no provider mapping at all, and models.dev has no ollama entry, so
# opencode run died in provider.no-route within seconds. Neither path
# present aborts before the fence or any container starts, naming both
# probed paths; the non-dot dir wins when both exist.
if [ -f "$base_cfg" ]; then
  repo_cfg="$base_cfg"
elif [ -f "$dot_cfg" ]; then
  repo_cfg="$dot_cfg"
else
  echo "queue-docker: no vendored opencode config in $repo_dir (probed opencode/opencode.json, .opencode/opencode.json); refusing a session without a provider mapping (fail-closed, #945)" >&2
  exit 3
fi
case "$netmode" in
  host) cp "$repo_cfg" "$cfg/opencode.json" ;;
  fence|bridge) sed -e "s/localhost:11434/host.docker.internal:11434/g" \
                -e "s/127\.0\.0\.1:11434/host.docker.internal:11434/g" \
                                                              "$repo_cfg" > "$cfg/opencode.json" ;;
esac
instr="$repo_dir/opencode/agent_sssm_instructions.md"
if [ ! -f "$instr" ] && [ -f "$repo_dir/.opencode/agent_sssm_instructions.md" ]; then
  instr="$repo_dir/.opencode/agent_sssm_instructions.md"
fi
if [ -f "$instr" ]; then
  cp "$instr" "$cfg/agent_sssm_instructions.md"
  sed -i "s#~/.config/opencode/agent_sssm_instructions.md#/workspace/.oc-xdg/opencode/agent_sssm_instructions.md#g" "$cfg/opencode.json"
fi

conf="${GITHUB_APP_CONF:-$HOME/.config/openhands/github-app.conf}"
app_id="${QUEUE_GH_APP_ID:-${GITHUB_APP_ID:-}}"
if [ -z "$app_id" ] && [ -f "$conf" ]; then
  app_id="$(sed -n 's/^GITHUB_APP_ID=//p' "$conf" | head -n1 | tr -d "\"'[:space:]")"
fi
[ -n "$app_id" ] || { echo "GITHUB_APP_ID not set and no $conf" >&2; exit 3; }
key_file="${GITHUB_APP_KEY_FILE:-$HOME/.config/openhands/github-app.pem}"
[ -f "$key_file" ] || { echo "GitHub App key missing: $key_file" >&2; exit 3; }

# #891: the host mints no token any more. The key rides in ro-mounted at
# /secrets/github-app.pem, the app id via env, and the container mints its
# own session token with the image's baked helper — see inner_cmd. No
# token file is created, mounted or trapped on the host; dry run and real
# runs now differ only in whether the container actually starts.

# Egress fence (#612): fence mode provisions a per-session
# `docker network create --internal` bridge — dockerd drops everything the
# session sends toward the internet, so default-deny is a property of the
# network itself — and starts a host-side CONNECT allow-list proxy bound to
# the fence gateway IP. The proxy is the only route out of the fence and
# tunnels exactly the hosts named in EGRESS_ALLOW_HOSTS; clients that
# ignore the proxy env are dropped at the network layer. Fail-closed: any
# fence failure aborts before a run happens in a silently-open network; the
# EXIT trap removes network and proxy on every exit path.
fence_gw=""
fence_port=""
if [ "$netmode" = fence ]; then
  command -v python3 >/dev/null 2>&1 \
    || { echo "queue-docker: fence mode needs python3 on the host" >&2; exit 3; }
  fence_net="factory-fence-$issue-$stamp"
  if ! docker network create --internal "$fence_net" >/dev/null; then
    echo "queue-docker: fence network create failed; aborting" >&2
    exit 3
  fi
  fence_gw="$(docker network inspect -f '{{range .IPAM.Config}}{{.Gateway}}{{end}}' "$fence_net")"
  if [ -z "$fence_gw" ]; then
    echo "queue-docker: fence network $fence_net has no gateway; aborting" >&2
    exit 3
  fi
  fence_port_file="$(mktemp "${XDG_RUNTIME_DIR:-/tmp}/factory-fence-port.XXXXXXXX")"
  python3 "$script_dir/egress-proxy.py" \
    --bind "$fence_gw" --port-file "$fence_port_file" \
    --allow "${EGRESS_ALLOW_HOSTS[@]}" \
    2>>"$logfile" &
  fence_proxy_pid="$!"
  fence_pid_file="${logfile%.log}.fence.pid"
  printf '%s\n' "$fence_proxy_pid" > "$fence_pid_file"
  for _ in $(seq 1 50); do
    if [ -s "$fence_port_file" ]; then
      fence_port="$(cat "$fence_port_file")"
      break
    fi
    if ! kill -0 "$fence_proxy_pid" 2>/dev/null; then
      break
    fi
    sleep 0.2
  done
  if [ -z "$fence_port" ]; then
    echo "queue-docker: fence proxy failed to start; aborting (fail-closed)" >&2
    exit 3
  fi
  run_network="$fence_net"
  echo "queue-docker: fence $fence_net gw=$fence_gw proxy=:$fence_port allow=$(IFS=,; echo "${EGRESS_ALLOW_HOSTS[*]}")" >&2
fi

docker_args=(
  --rm
  --name "factory-queue-$issue-$stamp"
  --user "$(id -u):$(id -g)"
  --network "$run_network"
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
  -e REPO_SLUG="$repo"
  -e TITLE="$title"
  -e MODEL="$model"
  -e PROMPT="$prompt"
  -e SESSION_TIMEOUT="$secs"
)
if [ "$netmode" = fence ]; then
  docker_args+=(--add-host "host.docker.internal:$fence_gw")
  docker_args+=(-e "HTTPS_PROXY=http://host.docker.internal:$fence_port")
  docker_args+=(-e "https_proxy=http://host.docker.internal:$fence_port")
  docker_args+=(-e "NO_PROXY=host.docker.internal,localhost,127.0.0.1")
  docker_args+=(-e "no_proxy=host.docker.internal,localhost,127.0.0.1")
elif [ "$netmode" = bridge ]; then
  docker_args+=(--add-host host.docker.internal:host-gateway)
fi
if [ -n "$runtime" ]; then
  docker_args+=(--runtime "$runtime")
fi

# #860: the provider key rides into the container under its standard env
# var, name-only — docker resolves the value from this script's env (the
# launcher sets it after resolveProviderKey), so the value never lands
# in argv, the dry-run echo or a log. Exactly the selected provider: the
# container env stays this fixed whitelist and no other provider's key
# is carved. A keyless optional carrier (ollama on a local model) carves
# nothing.
if [ -n "$provider_key_var" ]; then
  provider_key_val="${!provider_key_var-}"
  if [ -n "$provider_key_val" ]; then
    docker_args+=(-e "$provider_key_var")
  else
    # Belt-and-braces for the manual path: the launcher's
    # resolveProviderKey already fails closed before this script runs,
    # so a missing key here is a drifted invocation. Ollama mirrors
    # resolveProviderKey's carve-out — its key is optional for
    # non-:cloud models (local server), required for :cloud ones.
    case "$provider_key_var:$model" in
      OLLAMA_API_KEY:*:cloud)
        echo "queue-docker: ollama model '$model' needs OLLAMA_API_KEY in the environment; aborting (fail-closed)" >&2
        exit 3
        ;;
      OLLAMA_API_KEY:*) ;;
      *)
        echo "queue-docker: provider '$provider' has no $provider_key_var in the environment; aborting (fail-closed)" >&2
        exit 3
        ;;
    esac
  fi
fi

# #1239: the advisor reference rides into the container name-paired —
# provider name and model id, both non-secret. The advisor key is NOT
# carved: it stays on the launcher env (validated at dispatch, #1239)
# until the consult engine decides its consumption (#1240) — least
# exposure while nothing in the container reads it.
if [ -n "$advisor" ]; then
  docker_args+=(-e "QUEUE_ADVISOR=$advisor")
  if [ -n "${QUEUE_ADVISOR_MODEL:-}" ]; then
    docker_args+=(-e "QUEUE_ADVISOR_MODEL=$QUEUE_ADVISOR_MODEL")
  fi
fi

echo "queue-docker: container factory-queue-$issue-$stamp ($cpus cpus, $memory, net=$run_network)"
echo "queue-docker: log $logfile"

# single-quoted on purpose: the variables expand inside the container shell, not here
# shellcheck disable=SC2016
# #891: the container mints its own session token with the image's baked
# helper — the key arrives ro-mounted at /secrets/github-app.pem and the
# app id via env, so no host pre-mint and no /secrets/gh-token file exists.
# A failed mint leaves GH_TOKEN unset (gh CLI unauthenticated; git push
# still mints via the baked credential helper) — same fallback as before.
inner_cmd='if token="$(/usr/local/bin/gh-app-token token --repo "${REPO_SLUG}" 2>/dev/null)" && [ -n "$token" ]; then
  export GH_TOKEN="$token"
else
  echo "queue-docker: WARN gh token mint failed; gh CLI will be unauthenticated (git push still mints via credential helper)" >&2
fi
unset token
exec timeout "${SESSION_TIMEOUT}s" opencode run --standalone --auto --archived --format json --title "${TITLE}" -m "${MODEL}" -- "${PROMPT}" > /logs/session.log 2>&1'

if [ "$dry_run" = 1 ]; then
  printf 'docker run'
  for a in "${docker_args[@]}"; do
    case "$a" in
      GITHUB_APP_ID=*) a="GITHUB_APP_ID=<redacted>" ;;
      PROMPT=*) a="PROMPT=<redacted len=${#prompt}>" ;;
      # Belt-and-braces: the #860 carve is name-only, so no provider key
      # value can reach argv; this keeps a future value-form off the
      # dry-run output too.
      *_API_KEY=*) a="${a%%=*}=<redacted>" ;;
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
salvage_wip "$dir"
exit "$rc"
