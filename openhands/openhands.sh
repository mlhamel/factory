#!/usr/bin/env bash
# openhands.sh -- One-command, fully automatic OpenHands Agent Canvas setup.
#
# Usage:
#   ./openhands.sh [up|down|status|restart|migrate-state|migrate-workspace|help]
#
# `up` (the default) brings up a fully configured Canvas:
#   1. Identity: builds a thin image whose openhands account matches the
#      invoking non-root host user's UID/GID. No recursive project ACLs.
#   2. Config: writes the container opencode config (Ollama provider ->
#      host.docker.internal:11434, GLM cloud models pinned) if missing.
#   3. Container: starts the pinned agent-canvas image (versions.env)
#      (detached), with the projects dir, the state volume and a
#      persistent opencode dir (the binary survives restarts).
#   4. Config install: copies the config, the global AGENTS.md rules and
#      the skills into the container (`mkdir -p` + `docker cp` + `chown`;
#      a bind-mount of the file into `.config` makes that directory
#      non-writable for uid 10001 and agent-canvas refuses to start).
#   5. Profiles: seeds four opencode agent profiles into the container
#      (build, ask, plan, review), each pinning its ACP session mode —
#      profiles already present are kept, so edits made in the UI survive.
#   6. Binary: installs the pinned opencode (versions.env) via the official
#      v2 installer, replacing any stale 1.x binary; one-time cost (the
#      install lands in the persistent dir).
#   7. Health: waits for the Canvas UI to answer, then prints a summary.
#   8. GitHub App (optional): with ~/.config/openhands/github-app.pem and
#      the App ID (github-app.conf), the key is bind-mounted read-only,
#      the gh-app-token helper is staged in the persistent opencode bin
#      dir and pinned as the container's git credential helper — the
#      Canvas agent then pushes and opens multi-repo PRs as the App's
#      ephemeral installation. Without the key: skipped with a notice.
#
# The agent picker in each conversation is the ACP session-mode switch
# the Canvas UI lacks: opencode-ask reads and answers without editing,
# opencode-plan prepares a plan, opencode-build does the integrated work
# and opencode-review reviews the diff. All of them run the ACP agent with
# the `ollama/glm-5.3-flash:cloud` model via the host Ollama gateway — no
# manual UI step needed.
#
# Requirements: docker (daemon running), curl, setfacl/getfacl (acl package).
# Everything the script creates lives under ~/.local/share/openhands
# (binary + config) and in the docker volume openhands-state (Canvas state).
# To force a fresh opencode install, delete ~/.local/share/openhands/opencode
# and run `./openhands.sh up` again.

set -euo pipefail

log() { printf '%s\n' "openhands: $*"; }
die() { printf '%s\n' "openhands: ERREUR: $*" >&2; exit 1; }

CONTAINER_NAME="openhands-canvas"
PORT="8000"
PROJECTS_PATH="$HOME/src/github.com/mlhamel"
OPENHANDS_DATA="$HOME/.local/share/openhands"
OPENCODE_DIR="$OPENHANDS_DATA/opencode"
CONFIG_FILE="$OPENHANDS_DATA/opencode-container.jsonc"
STATE_VOLUME="openhands-state"
CANVAS_URL="http://localhost:${PORT}/canvas"
CANVAS_USER="$(id -u)"
CANVAS_GROUP="$(id -g)"

# Agent profiles live in the openhands-state volume. Canvas has no ACP
# session-mode picker in the UI, so each opencode profile pins its mode
# and doubles as the mode selector in the conversation's agent picker.
ACP_PROFILE_DIR="/home/openhands/.openhands/agent-profiles"
ACP_LEGACY_PROFILE="opencode-acp.json"
ACP_MODES="build ask plan review"

# Repo tree adjacent to this script: the global rules (AGENTS.md), the
# skills and the mode agents (Ask/Plan/Build/Review) they contain are
# synced into the container config too, so the ACP agent plans like a
# host agent does. Absent when the script runs as a standalone copy
# (~/bin): the sync is then skipped with a warning.
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(dirname "$SCRIPT_DIR")"

# Version pins (opencode 2.x, agent-canvas, Director) come from the central
# versions.env at the repo root. A standalone copy of this script (~/bin)
# has no repo: paste versions.env beside it (or at the parent dir's level
# for a repo copy) or export the pins, else `up` aborts. The sourcing uses
# self-protecting defaults, so an explicit env override always wins over
# the file.
require_versions() {
  if [ -n "${_OPENHANDS_PINS_LOADED:-}" ]; then
    return 0
  fi
  VERSIONS_FILE="$SCRIPT_DIR/versions.env"
  if [ ! -f "$VERSIONS_FILE" ]; then
    VERSIONS_FILE="$REPO_ROOT/versions.env"
  fi
  if [ -f "$VERSIONS_FILE" ]; then
    # shellcheck source=../versions.env
    . "$VERSIONS_FILE"
  fi
  [ -n "${OPENCODE_VERSION:-}" ] \
    || die "pins introuvables: versions.env absent (${SCRIPT_DIR} et ${REPO_ROOT}) et OPENCODE_VERSION non exportée — colle versions.env à côté de openhands.sh ou exporte OPENCODE_VERSION/AGENT_CANVAS_VERSION"
  [ -n "${AGENT_CANVAS_VERSION:-}" ] \
    || die "pin AGENT_CANVAS_VERSION manquant — fournis versions.env à côté du script (ou à la racine du dépôt) ou exporte la variable"
  IMAGE="ghcr.io/openhands/agent-canvas:${AGENT_CANVAS_VERSION}"
  _OPENHANDS_PINS_LOADED=1
}
HOST_AGENTS="$REPO_ROOT/opencode/AGENTS.md"
HOST_AGENTS_DIR="$REPO_ROOT/opencode/agents"
HOST_SKILLS="$REPO_ROOT/opencode/skills"

# Optional GitHub App wiring: with the App's private key
# (~/.config/openhands/github-app.pem) and the App ID (github-app.conf
# next to it), the Canvas agent authenticates as that App's ephemeral
# installation — the key is bind-mounted read-only and the gh-app-token
# helper (bin/gh-app-token, next to this script) is wired as the git
# credential helper inside the container.
GH_APP_CONF_DIR="${HOME}/.config/openhands"
GH_APP_KEY_FILE="${GH_APP_CONF_DIR}/github-app.pem"
GH_APP_CONF_FILE="${GH_APP_CONF_DIR}/github-app.conf"
GH_APP_KEY_MOUNT="/run/openhands-github-app.pem"
GH_APP_HELPER_HOST="${SCRIPT_DIR}/bin/gh-app-token"
GH_APP_HELPER_TARGET="/home/openhands/.opencode/bin/gh-app-token"
GH_APP_ENABLED=0
GH_APP_ID=""

need_cmd() {
  command -v "$1" >/dev/null 2>&1 || die "commande introuvable: $1"
}

docker_ok() {
  docker info >/dev/null 2>&1 || die "le daemon Docker ne répond pas (docker info a échoué). Démarre Docker puis relance."
}

require_host_identity() {
  [[ "$CANVAS_USER" =~ ^[1-9][0-9]*$ && "$CANVAS_GROUP" =~ ^[1-9][0-9]*$ ]] \
    || die "lance ce script avec l'utilisateur hôte non-root, sans sudo"
}

ensure_host_image() {
  require_versions
  require_host_identity
  [ -f "$SCRIPT_DIR/Dockerfile" ] && [ -f "$SCRIPT_DIR/migrate-ownership.sh" ] \
    || die "Dockerfile et migrate-ownership.sh requis à côté du script"
  local base_image="ghcr.io/openhands/agent-canvas:${AGENT_CANVAS_VERSION}"
  IMAGE="factory/agent-canvas:${AGENT_CANVAS_VERSION}-uid${CANVAS_USER}-gid${CANVAS_GROUP}"
  docker build --build-arg "BASE_IMAGE=$base_image" \
    --build-arg "HOST_UID=$CANVAS_USER" --build-arg "HOST_GID=$CANVAS_GROUP" \
    -t "$IMAGE" -f "$SCRIPT_DIR/Dockerfile" "$SCRIPT_DIR"
  log "Identité hôte: ${CANVAS_USER}:${CANVAS_GROUP} ($IMAGE)"
}

storage_args() {
  STORAGE_ARGS=(--mount "type=volume,src=$STATE_VOLUME,dst=/state"
    --mount "type=bind,src=$OPENCODE_DIR,dst=/opencode")
}

ensure_storage() {
  mkdir -p "$OPENCODE_DIR"
  storage_args
  docker run --rm --network none --user root --entrypoint bash \
    "${STORAGE_ARGS[@]}" "$IMAGE" -euc '
      for dir in /state /opencode; do
        contents="$(find "$dir" -mindepth 1 -maxdepth 1 -print -quit)"
        if [ -z "$contents" ]; then
          chown "$1:$2" "$dir"
        fi
        legacy="$(find "$dir" -xdev \( -uid 10001 ! -uid "$1" -o -gid 10001 ! -gid "$2" \) -print -quit)"
        if [ -n "$legacy" ]; then
          printf "Migration requise: %s\n" "$dir" >&2
          exit 1
        fi
      done
    ' _ "$CANVAS_USER" "$CANVAS_GROUP" \
    || die "ancien état détecté: lance $0 migrate-state (sauvegarde avant migration)"
  docker run --rm --network none --user "${CANVAS_USER}:${CANVAS_GROUP}" \
    --entrypoint sh "${STORAGE_ARGS[@]}" "$IMAGE" -c \
    'test -w /state && test -w /opencode' \
    || die "état persistant non inscriptible: lance $0 migrate-state (sauvegarde avant migration)"
}

cmd_migrate_state() {
  require_host_identity
  docker_ok
  ensure_host_image
  mkdir -p "$OPENCODE_DIR"
  storage_args
  if container_exists; then docker stop "$CONTAINER_NAME" >/dev/null; fi
  local backup
  backup="$(umask 077; mkdir -p "$OPENHANDS_DATA/backups"; mktemp -d "$OPENHANDS_DATA/backups/identity-XXXXXXXX")"
  log "Sauvegarde privée: $backup"
  (
    umask 077
    docker run --rm --network none --user root --entrypoint tar \
      "${STORAGE_ARGS[@]}" "$IMAGE" --acls --xattrs -C /state -cpf - . > "$backup/state.tar"
    docker run --rm --network none --user root --entrypoint tar \
      "${STORAGE_ARGS[@]}" "$IMAGE" --acls --xattrs -C /opencode -cpf - . > "$backup/opencode.tar"
  )
  docker run --rm --network none --user root --entrypoint bash \
    "${STORAGE_ARGS[@]}" \
    --mount "type=bind,src=$SCRIPT_DIR/migrate-ownership.sh,dst=/migrate-ownership.sh,readonly" \
    "$IMAGE" /migrate-ownership.sh "$CANVAS_USER" "$CANVAS_GROUP" /state /opencode
  ensure_storage
  log "Migration terminée; sauvegarde conservée dans $backup. Relance: $0 restart"
}

cmd_migrate_workspace() {
  require_host_identity
  local dry_run=() target real
  if [ "${1:-}" = "--dry-run" ]; then dry_run=(--dry-run); shift; fi
  [ "$#" -gt 0 ] || die "usage: $0 migrate-workspace [--dry-run] <repo>..."
  local targets=() allowed
  allowed="$(realpath -e "$PROJECTS_PATH")"
  for target in "$@"; do
    real="$(realpath -e "$target")"
    case "$real" in "$allowed"/*) ;; *) die "cible refusée: $real";; esac
    [ -e "$real/.git" ] || die "dépôt Git requis: $real"
    targets+=("$real")
  done
  sudo bash "$SCRIPT_DIR/migrate-ownership.sh" "${dry_run[@]}" \
    "$CANVAS_USER" "$CANVAS_GROUP" "${targets[@]}"
}

# The embedded config uses the opencode v2 schema (`providers` / `package`
# / `settings`), matching the opencode 2.x binary pinned in versions.env
# (the v1 schema of opencode 1.19.x used `provider` / `npm` / `options`).
# Every model still carries BOTH `limit.context` and `limit.output`: a
# model relying on provider defaults gets a truncated session, so both
# floors stay at 64k for the Canvas profiles.
write_config() {
  cat <<'EOF'
{
  "$schema": "https://opencode.ai/config.json",
  "compaction": {
    "auto": true,
    "keep": { "tokens": 16384 },
    "buffer": "25%"
  },
  "providers": {
    "ollama": {
      "package": "@ai-sdk/openai-compatible",
      "name": "Ollama",
      "settings": {
        "baseURL": "http://host.docker.internal:11434/v1"
      },
      "models": {
        "glm-5.3-flash:cloud": { "name": "GLM 5.3 Flash (cloud)", "limit": { "context": 65536, "output": 65536 } },
        "glm-5.3:cloud": { "limit": { "context": 65536, "output": 65536 } },
        "glm-5.2:cloud": { "limit": { "context": 65536, "output": 65536 } },
        "inkling-2-small:cloud": { "limit": { "context": 65536, "output": 65536 } },
        "gemma4:cloud": { "limit": { "context": 65536, "output": 65536 } },
        "kimi-k2.7-code:cloud": { "limit": { "context": 65536, "output": 65536 } },
        "qwen3:4b": { "limit": { "context": 65536, "output": 65536 } },
        "gemma4:26b": { "limit": { "context": 65536, "output": 65536 } },
        "llama3:latest": { "limit": { "context": 65536, "output": 65536 } }
      }
    }
  }
}
EOF
}

ensure_config() {
  mkdir -p "$OPENHANDS_DATA"
  local tmp="$OPENHANDS_DATA/opencode-container.jsonc.tmp"
  write_config > "$tmp"
  if [ -f "$CONFIG_FILE" ] && cmp -s "$CONFIG_FILE" "$tmp"; then
    rm -f "$tmp"
    log "Config à jour: $CONFIG_FILE"
    return 0
  fi
  mv "$tmp" "$CONFIG_FILE"
  log "Config: régénérée $CONFIG_FILE (contenu embarqué modifié)"
}

# Optional GitHub App wiring, skipped with a notice when the key is
# absent. When the key IS present everything is validated: owner-only access
# (the die message names the fix), github-app.conf with an integer
# GITHUB_APP_ID, and a read-only ACL for the canvas user so docker can
# bind-mount the key. The helper is staged in the persistent opencode
# bin dir (bind-mounted at /home/openhands/.opencode). The App ID is
# parsed with sed, never sourced: the conf file is not trusted shell.
validate_github_app_key() {
  local mode
  mode="$(stat -c '%a' "$GH_APP_KEY_FILE")"
  if [ "$(stat -c '%u' "$GH_APP_KEY_FILE")" != "$(id -u)" ]; then
    die "GitHub App: la clé $GH_APP_KEY_FILE doit appartenir à l'utilisateur courant"
  fi
  if [[ "$mode" != "600" && "$mode" != "640" ]] \
    || ! getfacl -cpn "$GH_APP_KEY_FILE" | awk -F: '
      /^$/ { next }
      $1 == "user" && $2 == "" && $3 == "rw-" { owner++; next }
      $1 == "user" && $2 == "10001" && $3 ~ /^r--([[:space:]]|$)/ { next }
      $0 == "group::---" { group++; next }
      $0 == "other::---" { other++; next }
      $0 == "mask::r--" || $0 == "mask::---" { next }
      { bad = 1 }
      END { exit (bad || owner != 1 || group != 1 || other != 1) }
    '; then
    die "GitHub App: la clé $GH_APP_KEY_FILE doit être privée (mode 600; actuellement ${mode}). Corrige avec: setfacl -b $GH_APP_KEY_FILE && chmod 600 $GH_APP_KEY_FILE"
  fi
}

ensure_github_app() {
  if [ ! -f "$GH_APP_KEY_FILE" ]; then
    log "GitHub App: clé absente ($GH_APP_KEY_FILE) — non branchée (optionnel, voir openhands/README.md)"
    return 0
  fi
  if [ ! -f "$GH_APP_HELPER_HOST" ]; then
    log "Attention: helper GitHub App introuvable ($GH_APP_HELPER_HOST) — non branché (non bloquant)"
    return 0
  fi
  validate_github_app_key
  if [ ! -f "$GH_APP_CONF_FILE" ]; then
    die "GitHub App: clé présente mais $GH_APP_CONF_FILE introuvable. Écris-y GITHUB_APP_ID=<entier> (voir openhands/README.md)"
  fi
  GH_APP_ID="$(sed -n 's/^GITHUB_APP_ID=//p' "$GH_APP_CONF_FILE" | head -n1 | tr -d "\"'[:space:]}")"
  if [[ ! "$GH_APP_ID" =~ ^[0-9]+$ ]]; then
    die "GitHub App: GITHUB_APP_ID entier introuvable dans $GH_APP_CONF_FILE"
  fi
  if getfacl -cpn "$GH_APP_KEY_FILE" | grep -q '^user:10001:'; then
    setfacl -x u:10001 "$GH_APP_KEY_FILE"
  fi
  mkdir -p "$OPENCODE_DIR/bin"
  cp "$GH_APP_HELPER_HOST" "$OPENCODE_DIR/bin/gh-app-token"
  chmod 755 "$OPENCODE_DIR/bin/gh-app-token"
  GH_APP_ENABLED=1
  log "GitHub App: branchée (App ID ${GH_APP_ID}, clé montée en lecture seule, helper gh-app-token installé)"
}

container_exists() { docker ps -a --format '{{.Names}}' | grep -qx "$CONTAINER_NAME"; }
container_running() { docker ps --format '{{.Names}}' | grep -qx "$CONTAINER_NAME"; }

start_container() {
  if container_exists; then
    local existing
    existing="$(docker inspect -f '{{.Config.Image}} {{.Config.User}}' "$CONTAINER_NAME")"
    [ "$existing" = "$IMAGE ${CANVAS_USER}:${CANVAS_GROUP}" ] \
      || die "identité/image du conteneur incompatible: lance $0 migrate-state puis $0 restart"
  fi
  if container_exists && [ "${GH_APP_ENABLED}" = 1 ]; then
    local key_source
    key_source="$(docker inspect -f "{{range .Mounts}}{{if eq .Destination \"$GH_APP_KEY_MOUNT\"}}{{if not .RW}}{{.Source}}{{end}}{{end}}{{end}}" "$CONTAINER_NAME")"
    [ "$key_source" = "$GH_APP_KEY_FILE" ] \
      || die "GitHub App: montage de clé incompatible dans le conteneur existant. Relance: $0 restart (état persistant conservé)"
  fi
  if container_running; then
    log "Conteneur déjà en cours: $CONTAINER_NAME"
    return 0
  fi
  if container_exists; then
    log "Redémarre le conteneur arrêté: $CONTAINER_NAME"
    docker start "$CONTAINER_NAME"
    return 0
  fi
  log "Démarre le conteneur: $CONTAINER_NAME ($IMAGE)"
  local -a gh_args=()
  if [ "${GH_APP_ENABLED}" = 1 ]; then
    gh_args=(-e "GITHUB_APP_ID=${GH_APP_ID}" -e "GITHUB_APP_KEY_FILE=${GH_APP_KEY_MOUNT}" -v "${GH_APP_KEY_FILE}:${GH_APP_KEY_MOUNT}:ro")
  fi
  docker run -d --name "$CONTAINER_NAME" \
    --user "${CANVAS_USER}:${CANVAS_GROUP}" \
    -p "127.0.0.1:${PORT}:8000" \
    -e AGENT_CANVAS_ALLOW_LAN_SESSION_KEY=true \
    --add-host host.docker.internal:host-gateway \
    -v "${STATE_VOLUME}:/home/openhands/.openhands" \
    -v "${PROJECTS_PATH}:/projects" \
    -v "${OPENCODE_DIR}:/home/openhands/.opencode" \
    "${gh_args[@]}" \
    "$IMAGE"
}

# Copy the opencode config into the container and give it to uid 10001.
# Deliberately NOT a bind-mount: mounting the file into `.config` makes
# that directory non-writable for the container user and agent-canvas
# refuses to start ("Browser config directory is not writable"). The copy
# is re-applied on every `up`, so a recreated container always gets the
# current config, and the image's `.config/opencode/` (node_modules and
# friends) stays intact. `mkdir -p` first: a fresh container has no
# `.config/opencode/` yet (opencode creates it on first run), and `docker
# cp` fails when the destination directory does not exist.
#
# When the repo tree is adjacent to this script (normal checkout), the
# global AGENTS.md, the skills and the mode agents are synced the same
# way: opencode loads its global instructions from
# `.config/opencode/AGENTS.md`, discovers skills in
# `.config/opencode/skills/` and the mode agents (Ask/Plan/Build/Review)
# in `.config/opencode/agents/`. The trees are wiped before each copy so
# deletions/renames on the host side propagate (docker cp would only
# merge). A standalone copy of this script (~/bin) has no repo to read
# from: both are skipped with a warning instead of failing.
install_config() {
  log "Config: copie dans le conteneur…"
  docker exec "$CONTAINER_NAME" mkdir -p /home/openhands/.config/opencode
  docker cp "${CONFIG_FILE}" "${CONTAINER_NAME}:/home/openhands/.config/opencode/opencode.jsonc"
  docker exec --user root "${CONTAINER_NAME}" chown "${CANVAS_USER}:${CANVAS_GROUP}" /home/openhands/.config/opencode/opencode.jsonc
  if [ -f "$HOST_AGENTS" ] && [ -d "$HOST_SKILLS" ]; then
    log "Config: copie des règles globales (AGENTS.md), des skills et des agents de mode…"
    docker cp "${HOST_AGENTS}" "${CONTAINER_NAME}:/home/openhands/.config/opencode/AGENTS.md"
    docker exec --user root "${CONTAINER_NAME}" chown "${CANVAS_USER}:${CANVAS_GROUP}" /home/openhands/.config/opencode/AGENTS.md
    docker exec --user root "$CONTAINER_NAME" rm -rf /home/openhands/.config/opencode/skills
    docker cp "${HOST_SKILLS}" "${CONTAINER_NAME}:/home/openhands/.config/opencode/skills"
    docker exec --user root "$CONTAINER_NAME" chown -R "${CANVAS_USER}:${CANVAS_GROUP}" /home/openhands/.config/opencode/skills
    if [ -d "$HOST_AGENTS_DIR" ]; then
      docker exec --user root "$CONTAINER_NAME" rm -rf /home/openhands/.config/opencode/agents
      docker cp "${HOST_AGENTS_DIR}" "${CONTAINER_NAME}:/home/openhands/.config/opencode/agents"
      docker exec --user root "$CONTAINER_NAME" chown -R "${CANVAS_USER}:${CANVAS_GROUP}" /home/openhands/.config/opencode/agents
    fi
  else
    log "Config: AGENTS.md/skills introuvables à côté du script — non copiés (copie standalone du script)."
  fi
  log "Config installée dans le conteneur."
}

# Pin the gh-app-token helper as the container's git credential helper
# (git runs `/home/openhands/.opencode/bin/gh-app-token credential get`
# on push/pull). Re-applied on every `up`: idempotent, and a recreated
# container is re-wired automatically.
wire_gh_app_container() {
  [ "${GH_APP_ENABLED}" = 1 ] || return 0
  docker exec --user "${CANVAS_USER}:${CANVAS_GROUP}" "$CONTAINER_NAME" \
    git config --global credential.helper "${GH_APP_HELPER_TARGET} credential"
  log "GitHub App: credential helper git configuré (${GH_APP_HELPER_TARGET})"
}

# Seed the four per-mode opencode agent profiles into the container.
# Canvas has no ACP session-mode picker in its UI; the SDK derives the
# session mode from the selected agent profile (`acp_session_mode`), so
# one profile per mode turns the mode into a pick in the agent picker.
# Per-name rule, evaluated at each `up`: present in the volume -> left
# untouched (edits made in the UI survive); absent -> (re)written from
# the canonical definitions. The legacy generic `opencode-acp` preset
# (no pinned mode) is removed at each `up`, best-effort: a failed removal
# logs a warning instead of aborting `up`. Profiles
# are written to the host staging dir first
# (~/.local/share/openhands/agent-profiles/) — a wiped volume is
# repopulated from there on the next `up` — then `docker cp`-ed one by
# one (`mkdir -p` first: a fresh container has no `agent-profiles/` yet
# and `docker cp` fails into a missing destination directory).
acp_profile_id() {
  case "$1" in
    build) echo "5b1d0c3a-9e24-4f77-b2d6-8a41c5e93f10" ;;
    ask) echo "7d94e2b1-3a68-4c15-9f8b-0e57a6d2c481" ;;
    plan) echo "2c8f6a94-71d3-4b2e-8d50-93b4e1f7a2c0" ;;
    review) echo "4e7a2b8f-0d51-49c3-a6b9-1f28c4d5e736" ;;
    *) die "mode ACP inconnu: $1" ;;
  esac
}

write_acp_profile() {
  local mode="$1" file="$2" id
  id="$(acp_profile_id "$mode")"
  cat > "$file" <<EOF
{
  "schema_version": 4,
  "agent_kind": "acp",
  "id": "$id",
  "name": "opencode-$mode",
  "revision": 1,
  "mcp_server_refs": null,
  "secret_refs": null,
  "integration_refs": null,
  "sandbox": null,
  "acp_server": "custom",
  "acp_model": "ollama/glm-5.3-flash:cloud",
  "acp_effort": null,
  "acp_session_mode": "$mode",
  "acp_prompt_timeout": 1800.0,
  "acp_startup_timeout": 90.0,
  "acp_command": "/home/openhands/.opencode/bin/opencode acp",
  "acp_args": null
}
EOF
}

seed_profiles() {
  local staging="$OPENHANDS_DATA/agent-profiles"
  local mode file
  mkdir -p "$staging"
  docker exec "$CONTAINER_NAME" mkdir -p "$ACP_PROFILE_DIR"
  for mode in $ACP_MODES; do
    if docker exec "$CONTAINER_NAME" test -f "$ACP_PROFILE_DIR/opencode-${mode}.json" 2>/dev/null; then
      log "Profil: opencode-${mode} déjà présent — conservé (modifiable dans l'UI)"
      continue
    fi
    file="$staging/opencode-${mode}.json"
    write_acp_profile "$mode" "$file"
    docker cp "$file" "$CONTAINER_NAME:$ACP_PROFILE_DIR/opencode-${mode}.json"
    docker exec --user root "$CONTAINER_NAME" chown "${CANVAS_USER}:${CANVAS_GROUP}" "$ACP_PROFILE_DIR/opencode-${mode}.json"
    log "Profil: opencode-${mode} écrit dans le conteneur (mode ACP: ${mode})"
  done
  docker exec --user root "$CONTAINER_NAME" rm -f "$ACP_PROFILE_DIR/$ACP_LEGACY_PROFILE" 2>/dev/null \
    || log "Attention: retrait du preset ${ACP_LEGACY_PROFILE%.json} impossible (non bloquant)"
}

wait_ui() {
  log "Attente de l'interface (${CANVAS_URL})…"
  local deadline=$((SECONDS + 90))
  while ((SECONDS < deadline)); do
    if [ "$(docker inspect -f '{{.State.Running}}' "$CONTAINER_NAME")" != "true" ]; then
      container_failure "le conteneur s'est arrêté pendant le démarrage"
    fi
    if curl -fsS --max-time 2 -o /dev/null "$CANVAS_URL" 2>/dev/null; then
      log "Interface joignable."
      return 0
    fi
    sleep 2
  done
  container_failure "l'interface ne répond pas après environ 90 s"
}

container_failure() {
  docker inspect -f 'openhands: état={{.State.Status}} exit={{.State.ExitCode}} OOM={{.State.OOMKilled}}' "$CONTAINER_NAME" >&2 || true
  docker logs --tail 30 "$CONTAINER_NAME" >&2 || true
  die "$1. Voir: docker logs $CONTAINER_NAME"
}

opencode_semver() {
  printf '%s' "${1:-}" | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -n 1 || true
}

# The pinned 2.x binary is the only accepted state in the container: an
# exact version match is kept, anything else (missing, older 2.x, stale
# 1.x) triggers a reinstall via the official v2 installer, and a leftover
# 1.x after that is a hard failure.
ensure_opencode() {
  require_versions
  local oc_bin="/home/openhands/.opencode/bin/opencode"
  mkdir -p "$OPENCODE_DIR/bin"
  local v=""
  if docker exec "$CONTAINER_NAME" test -x "$oc_bin" 2>/dev/null; then
    v="$(docker exec "$CONTAINER_NAME" "$oc_bin" --version 2>/dev/null || true)"
  fi
  if [ "$(opencode_semver "$v")" = "$OPENCODE_VERSION" ]; then
    log "opencode ${OPENCODE_VERSION} déjà installé dans le conteneur — conservé"
    return 0
  fi
  if [ -n "$v" ]; then
    log "opencode ${v} != version épinglée ${OPENCODE_VERSION} — réinstallation (remplace tout binaire 1.x restant)…"
  else
    log "opencode absent — installation de ${OPENCODE_VERSION} dans le conteneur (persistée dans $OPENCODE_DIR)…"
  fi
  docker exec "$CONTAINER_NAME" sh -c "curl -fsSL https://opencode.ai/v2/install | bash -s -- --version '${OPENCODE_VERSION}'"
  local got
  got="$(opencode_semver "$(docker exec "$CONTAINER_NAME" "$oc_bin" --version 2>/dev/null || true)")"
  if [ -z "$got" ]; then
    die "opencode ${OPENCODE_VERSION} attendu, 'opencode --version' ne répond pas dans le conteneur"
  fi
  case "$got" in
    1.*) die "opencode ${got} (1.x) encore présent après l'installation de ${OPENCODE_VERSION} — supprime $OPENCODE_DIR puis relance: $0 up" ;;
  esac
  if [ "$got" != "$OPENCODE_VERSION" ]; then
    die "opencode ${OPENCODE_VERSION} attendu, le conteneur rapporte ${got}"
  fi
  log "opencode installé: ${got}"
}

show_summary() {
  echo
  log "Canvas: $CANVAS_URL"
  log "Conteneur: $CONTAINER_NAME ($(docker inspect -f '{{.State.Status}}' "$CONTAINER_NAME" 2>/dev/null || echo '?'))"
  if docker exec "$CONTAINER_NAME" test -x /home/openhands/.opencode/bin/opencode 2>/dev/null; then
    log "opencode: $(docker exec "$CONTAINER_NAME" /home/openhands/.opencode/bin/opencode --version 2>/dev/null)"
  fi
  log "Config: $CONFIG_FILE -> /home/openhands/.config/opencode/opencode.jsonc (copiée à chaque up, Ollama -> host.docker.internal:11434, GLM épinglés)"
  if [ -f "$HOST_AGENTS" ] && [ -d "$HOST_SKILLS" ] && [ -d "$HOST_AGENTS_DIR" ]; then
    log "Règles: $HOST_AGENTS + $HOST_SKILLS + $HOST_AGENTS_DIR -> /home/openhands/.config/opencode/ (recopiées à chaque up — l'agent ACP suit les règles globales, les skills et les 4 modes)"
  else
    log "Règles: AGENTS.md/skills introuvables à côté du script — non copiés (copie standalone du script)"
  fi
  echo
  log "Profils: opencode-build/ask/plan/review épinglés par mode ACP -> $ACP_PROFILE_DIR (écrits s'ils manquent, conservés sinon; le preset générique opencode-acp est retiré)"
  if [ "${GH_APP_ENABLED}" = 1 ]; then
    log "GitHub App: branchée (App ID ${GH_APP_ID}) — clé en lecture seule -> $GH_APP_KEY_MOUNT, helper gh-app-token à $GH_APP_HELPER_TARGET, credential helper git configuré"
  else
    log "GitHub App: non branchée (optionnel) — pose la clé + l'App ID (voir openhands/README.md) puis relance down && up"
  fi
}

cmd_up() {
  require_versions
  require_host_identity
  need_cmd docker
  need_cmd curl
  need_cmd setfacl
  need_cmd getfacl
  docker_ok
  [ -d "$PROJECTS_PATH" ] || die "dossier projets introuvable: $PROJECTS_PATH"
  ensure_host_image
  ensure_storage
  ensure_config
  ensure_github_app
  start_container
  wait_ui
  install_config
  wire_gh_app_container
  seed_profiles
  ensure_opencode
  show_summary
}

cmd_down() {
  if container_exists; then
    log "Arrêt + suppression du conteneur $CONTAINER_NAME (le volume d'état et les fichiers persistants sont conservés)…"
    docker stop "$CONTAINER_NAME" >/dev/null 2>&1 || true
    docker rm "$CONTAINER_NAME" >/dev/null 2>&1 || true
    log "Conteneur supprimé. Relance avec: $0 up"
  else
    log "Aucun conteneur $CONTAINER_NAME."
  fi
}

cmd_status() {
  if [ -f "$GH_APP_KEY_FILE" ]; then
    log "GitHub App: clé présente ($GH_APP_KEY_FILE)"
  else
    log "GitHub App: clé absente ($GH_APP_KEY_FILE) — non branchée (optionnel)"
  fi
  if container_running; then
    log "Conteneur: $CONTAINER_NAME en cours"
  elif container_exists; then
    log "Conteneur: $CONTAINER_NAME arrêté"
    log "Vérifications internes indisponibles tant que le conteneur est arrêté (pas nécessairement absentes)."
    docker inspect -f 'openhands: état={{.State.Status}} exit={{.State.ExitCode}} OOM={{.State.OOMKilled}}' "$CONTAINER_NAME"
    log "Diagnostic: docker logs $CONTAINER_NAME"
    return 0
  else
    log "Conteneur: $CONTAINER_NAME absent"
    return 0
  fi
  if curl -fsS -o /dev/null "$CANVAS_URL" 2>/dev/null; then
    log "Interface: joignable ($CANVAS_URL)"
  else
    log "Interface: ne répond pas ($CANVAS_URL)"
  fi
  if docker exec "$CONTAINER_NAME" test -x /home/openhands/.opencode/bin/opencode 2>/dev/null; then
    log "opencode: $(docker exec "$CONTAINER_NAME" /home/openhands/.opencode/bin/opencode --version 2>/dev/null)"
  else
    log "opencode: absent dans le conteneur"
  fi
  if docker exec "$CONTAINER_NAME" test -f /home/openhands/.config/opencode/opencode.jsonc 2>/dev/null; then
    log "Config: présente dans le conteneur"
  else
    log "Config: absente dans le conteneur"
  fi
  if docker exec "$CONTAINER_NAME" test -f /home/openhands/.config/opencode/AGENTS.md 2>/dev/null; then
    log "Règles globales: AGENTS.md présent dans le conteneur"
  else
    log "Règles globales: AGENTS.md absent dans le conteneur"
  fi
  if docker exec "$CONTAINER_NAME" test -d /home/openhands/.config/opencode/skills 2>/dev/null; then
    log "Règles globales: skills présentes dans le conteneur"
  else
    log "Règles globales: skills absentes dans le conteneur"
  fi
  if [ -d "$HOST_AGENTS_DIR" ]; then
    if docker exec "$CONTAINER_NAME" test -d /home/openhands/.config/opencode/agents 2>/dev/null; then
      log "Règles globales: agents de mode présents dans le conteneur"
    else
      log "Règles globales: agents de mode absents dans le conteneur"
    fi
  fi
  if docker exec "$CONTAINER_NAME" test -f "$ACP_PROFILE_DIR/opencode-build.json" 2>/dev/null; then
    log "Profils agents: opencode (4 modes) présents dans le conteneur"
  else
    log "Profils agents: opencode absents dans le conteneur (relance: $0 up)"
  fi
  if docker exec "$CONTAINER_NAME" test -x /home/openhands/.opencode/bin/gh-app-token 2>/dev/null; then
    log "GitHub App: helper gh-app-token présent dans le conteneur"
  else
    log "GitHub App: helper gh-app-token absent dans le conteneur (relance: $0 up)"
  fi
}

usage() {
  sed -n '2,46p' "$0"
}

main() {
  local cmd="${1:-up}"
  case "$cmd" in
    up) cmd_up ;;
    down) cmd_down ;;
    status) cmd_status ;;
    restart) cmd_down; cmd_up ;;
    migrate-state) cmd_migrate_state ;;
    migrate-workspace) shift; cmd_migrate_workspace "$@" ;;
    help|--help|-h) usage ;;
    *) die "commande inconnue: $cmd (up|down|status|restart|migrate-state|migrate-workspace|help)" ;;
  esac
}

if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
  main "$@"
fi
