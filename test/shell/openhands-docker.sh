#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
source "$ROOT/openhands/openhands.sh"
ensure_host_image
scratch="$(mktemp -d)"
cleanup() {
  docker run --rm --network none --user root --entrypoint rm \
    --mount "type=bind,src=$scratch,dst=/fixture" "$IMAGE" -rf /fixture/legacy /fixture/outside /fixture/state /fixture/opencode
  rm -rf -- "$scratch"
}
trap cleanup EXIT
chmod 755 "$scratch"

git init -q "$scratch/repo"
git -C "$scratch/repo" config user.name "Ownership test"
git -C "$scratch/repo" config user.email "ownership@example.invalid"
docker run --rm --network none --entrypoint bash \
  --mount "type=bind,src=$scratch/repo,dst=/repo" "$IMAGE" -euc '
    test "$(id -u)" = "$1"
    test "$(id -g)" = "$2"
    test "$(id -un)" = openhands
    test -w "$HOME" && test -w "$HOME/.config"
    cd /repo
    printf "container\n" > created.txt
    git add created.txt
    git commit -qm "container write"
    git config ownership.test container
  ' _ "$CANVAS_USER" "$CANVAS_GROUP"
test "$(stat -c %u "$scratch/repo/.git/config")" = "$CANVAS_USER"
test "$(stat -c %g "$scratch/repo/.git/config")" = "$CANVAS_GROUP"
git -C "$scratch/repo" config ownership.test host
printf 'host\n' >> "$scratch/repo/created.txt"
git -C "$scratch/repo" add created.txt
git -C "$scratch/repo" commit -qm 'host write'
docker run --rm --network none --entrypoint bash \
  --mount "type=bind,src=$scratch/repo,dst=/repo" "$IMAGE" -euc '
    cd /repo
    test "$(git config ownership.test)" = host
    git reset --mixed HEAD
    test -z "$(git status --porcelain)"
  '
test -z "$(find "$scratch/repo" \( ! -uid "$CANVAS_USER" -o ! -gid "$CANVAS_GROUP" \) -print -quit)"
printf 'PASS: host/container Git writes retain host UID/GID without safe.directory\n'

docker run --rm --network none --user root --entrypoint bash \
  --mount "type=bind,src=$scratch,dst=/fixture" "$IMAGE" -euc '
    mkdir -p /fixture/legacy/.git /fixture/outside
    printf "preserve\n" > /fixture/legacy/.git/config
    printf "#!/bin/sh\n" > /fixture/legacy/run.sh
    chmod 751 /fixture/legacy/run.sh
    printf "outside\n" > /fixture/outside/untouched
    chown -R 10001:10001 /fixture/legacy /fixture/outside
    ln -s /fixture/outside /fixture/legacy/escape
    touch /fixture/legacy/other-owner
    chown 22222:33333 /fixture/legacy/other-owner
  '
before="$(sha256sum "$scratch/legacy/.git/config")"
docker run --rm --network none --user root --entrypoint bash \
  --mount "type=bind,src=$scratch,dst=/fixture" \
  --mount "type=bind,src=$ROOT/openhands/migrate-ownership.sh,dst=/migrate.sh,readonly" \
  "$IMAGE" /migrate.sh --dry-run "$CANVAS_USER" "$CANVAS_GROUP" /fixture/legacy
test "$(stat -c %u "$scratch/legacy/.git/config")" = 10001
docker run --rm --network none --user root --entrypoint bash \
  --mount "type=bind,src=$scratch,dst=/fixture" \
  --mount "type=bind,src=$ROOT/openhands/migrate-ownership.sh,dst=/migrate.sh,readonly" \
  "$IMAGE" /migrate.sh "$CANVAS_USER" "$CANVAS_GROUP" /fixture/legacy
test "$(stat -c %u "$scratch/legacy/.git/config")" = "$CANVAS_USER"
test "$(stat -c %g "$scratch/legacy/.git/config")" = "$CANVAS_GROUP"
test "$(stat -c %a "$scratch/legacy/run.sh")" = 751
test "$(stat -c %u "$scratch/outside/untouched")" = 10001
test "$(stat -c %u "$scratch/legacy/other-owner")" = 22222
test "$(stat -c %g "$scratch/legacy/other-owner")" = 33333
test "$before" = "$(sha256sum "$scratch/legacy/.git/config")"
printf 'PASS: legacy migration preserves contents, modes, symlink targets and unrelated owners\n'

docker run --rm --network none --user root --entrypoint bash \
  --mount "type=bind,src=$scratch,dst=/fixture" "$IMAGE" -euc '
    mkdir -p /fixture/state /fixture/opencode
    printf "saved profile\n" > /fixture/state/profile.json
    chown -R 10001:10001 /fixture/state /fixture/opencode
    chmod 700 /fixture/state
  '
(
  STATE_VOLUME="factory-identity-test-unused"
  OPENCODE_DIR="$scratch/opencode"
  OPENHANDS_DATA="$scratch/data"
  storage_args() {
    STORAGE_ARGS=(--mount "type=bind,src=$scratch/state,dst=/state"
      --mount "type=bind,src=$scratch/opencode,dst=/opencode")
  }
  container_exists() { return 1; }
  if (ensure_storage); then printf 'FAIL: legacy state accepted\n' >&2; exit 1; fi
  cmd_migrate_state
  ensure_storage
  test "$(stat -c %u "$scratch/state/profile.json")" = "$CANVAS_USER"
  test "$(stat -c %a "$scratch/state")" = 700
  for backup in "$scratch"/data/backups/identity-*; do
    test "$(stat -c %a "$backup")" = 700
    test "$(stat -c %a "$backup/state.tar")" = 600
    tar -tf "$backup/state.tar" > "$scratch/backup-files"
    grep -qF profile.json "$scratch/backup-files"
  done
)
printf 'PASS: legacy state requires backup, migrates safely and remains reusable\n'
