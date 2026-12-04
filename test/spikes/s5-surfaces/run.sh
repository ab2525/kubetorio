#!/usr/bin/env bash
# S5 throwaway probe: surfaces, teleport/remote view, chunk generation + chart.
# Boots the pinned headless image with a temporary probe mod. Not part of CI.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
IMAGE="${KUBETORIO_FACTORIO_IMAGE:-kubetorio-factorio:dev}"
RCON_PASSWORD="${KUBETORIO_RCON_PASSWORD:-kubetorio}"
RCON_PORT="${S5_RCON_PORT:-27019}"
GAME_PORT="${S5_GAME_PORT:-34198}"
WAIT_PLAYER="${S5_WAIT_PLAYER:-0}"
CONTAINER="kubetorio-s5-$$"
TMP="$(mktemp -d)"

cleanup() {
  docker rm -f "$CONTAINER" >/dev/null 2>&1 || true
  rm -rf "$TMP"
}
trap cleanup EXIT

mkdir -p "$TMP/mods/s5probe"
cp "$DIR/mod/s5probe/info.json" "$DIR/mod/s5probe/control.lua" "$TMP/mods/s5probe/"
cat >"$TMP/mods/mod-list.json" <<'JSON'
{
  "mods": [
    { "name": "base", "enabled": true },
    { "name": "s5probe", "enabled": true },
    { "name": "elevated-rails", "enabled": false },
    { "name": "quality", "enabled": false },
    { "name": "space-age", "enabled": false }
  ]
}
JSON

python3 - "$ROOT/deploy/compose/server-settings.json" >"$TMP/server-settings.json" <<'PY'
import json
import sys

with open(sys.argv[1]) as f:
    settings = json.load(f)
settings["require_user_verification"] = False
settings["game_password"] = ""
settings["auto_pause"] = False
json.dump(settings, sys.stdout)
PY

RCON=(python3 "$DIR/rcon.py")
rcon_cmd() {
  "${RCON[@]}" 127.0.0.1 "$RCON_PORT" "$RCON_PASSWORD" "$1"
}

docker run -d --name "$CONTAINER" --platform linux/amd64 \
  -e RCON_BIND=0.0.0.0:27015 \
  -p "127.0.0.1:$RCON_PORT:27015" \
  -p "127.0.0.1:$GAME_PORT:34197/udp" \
  -v "$TMP/mods:/opt/factorio/mods:ro" \
  -v "$TMP/server-settings.json:/opt/factorio/server-settings.json:ro" \
  "$IMAGE" >/dev/null

if ! "${RCON[@]}" --wait 90 127.0.0.1 "$RCON_PORT" "$RCON_PASSWORD" /s5-ping >"$TMP/ping.out" 2>"$TMP/ping.err"; then
  echo "S5 server did not become ready; logs:" >&2
  cat "$TMP/ping.err" >&2 || true
  docker logs --tail 50 "$CONTAINER" >&2 || true
  exit 1
fi

if [ "$WAIT_PLAYER" -gt 0 ]; then
  echo "Waiting up to ${WAIT_PLAYER}s for a client on 127.0.0.1:$GAME_PORT ..."
  echo "The client needs $DIR/mod/s5probe copied into its mods directory and enabled."
  deadline=$((SECONDS + WAIT_PLAYER))
  while [ "$SECONDS" -lt "$deadline" ]; do
    players="$(rcon_cmd /s5-players)"
    if printf '%s' "$players" | python3 -c 'import json,sys; raise SystemExit(0 if json.load(sys.stdin)["connected"] else 1)'; then
      echo "Player connected: $players"
      break
    fi
    sleep 1
  done
fi

rcon_cmd /s5-run >"$TMP/run.out"
cat "$TMP/run.out"

deadline=$((SECONDS + 15))
while [ "$SECONDS" -lt "$deadline" ]; do
  rcon_cmd /s5-result >"$TMP/result.json"
  if grep -q '"chart_ticks"' "$TMP/result.json" || grep -q '"chart_skipped"' "$TMP/result.json"; then
    break
  fi
  sleep 0.2
done

python3 - "$TMP/result.json" <<'PY'
import json
import sys

with open(sys.argv[1]) as f:
    result = json.load(f)

checks = result.get("checks", {})
failed = [name for name, ok in checks.items() if not ok]
if failed:
    raise SystemExit("S5 checks failed: " + ", ".join(failed))
if not result.get("xl", {}).get("chart_ticks") and not result.get("xl", {}).get("chart_skipped"):
    raise SystemExit("S5 chart did not finish")
if result.get("player", {}).get("present") and not result.get("xl", {}).get("chart_ticks"):
    raise SystemExit("S5 chart did not finish with a connected player")

print(json.dumps(result, indent=2, sort_keys=True))
player = result.get("player", {})
if player.get("present"):
    print("S5 OK: surfaces, player teleport/map view, remote view, 16x16 generation and chart")
else:
    print("S5 OK: surfaces and 16x16 generation; chart skipped (no connected player)")
PY