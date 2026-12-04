#!/usr/bin/env bash
# Throwaway spike S2 (KUB-24): verify RCON-driven Lua state changes replicate
# to a real Factorio client with no desync.
#
# It starts a loopback server from the Steam client binary, connects the
# graphical client with --mp-connect, and drives create/remove/storage changes
# through RCON. The same probe mod runs on both peers and appends per-tick
# snapshots of the probe surface to script-output. The harness compares the
# two streams, checks the client stays connected, greps both logs for desync,
# and saves a client-side screenshot.
#
#   test/spikes/s2-replication/run.sh
#
# Set FACTORIO_BIN to override the client binary. The script refuses to start
# if another Factorio process is running and kills both of its own processes
# on exit.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
RCON_PASSWORD="${S2_RCON_PASSWORD:-kubetorio-s2}"
if command -v python3 >/dev/null 2>&1; then
  GAME_PORT="${S2_GAME_PORT:-$(python3 -c 'import socket; s=socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')}"
  RCON_PORT="${S2_RCON_PORT:-$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')}"
else
  GAME_PORT="${S2_GAME_PORT:-34202}"
  RCON_PORT="${S2_RCON_PORT:-27022}"
fi
RCON_ADDR="127.0.0.1:$RCON_PORT"
RCON_HOST="${RCON_ADDR%:*}"
RCON_PORT_ONLY="${RCON_ADDR##*:}"

if [[ -z "${FACTORIO_BIN:-}" ]]; then
  for candidate in \
    "$HOME/Library/Application Support/Steam/steamapps/common/Factorio/factorio.app/Contents/MacOS/factorio" \
    "/Applications/factorio.app/Contents/MacOS/factorio" \
    "$HOME/.factorio/bin/x64/factorio" \
    "/opt/factorio/bin/x64/factorio"; do
    if [[ -x "$candidate" ]]; then
      FACTORIO_BIN="$candidate"
      break
    fi
  done
fi
if [[ -z "${FACTORIO_BIN:-}" ]] && command -v factorio >/dev/null 2>&1; then
  FACTORIO_BIN="$(command -v factorio)"
fi
if [[ -z "${FACTORIO_BIN:-}" || ! -x "$FACTORIO_BIN" ]]; then
  echo "Set FACTORIO_BIN to a Factorio client binary with --mp-connect." >&2
  exit 1
fi
if ! "$FACTORIO_BIN" --help 2>&1 | grep -q -- '--mp-connect'; then
  echo "FACTORIO_BIN must be a graphical client build with --mp-connect." >&2
  exit 1
fi
if pgrep -x factorio >/dev/null 2>&1; then
  echo "Another Factorio process is running; stop it before running S2." >&2
  pgrep -fl factorio >&2 || true
  exit 1
fi

TMP="$(mktemp -d "${TMPDIR:-/tmp}/kubetorio-s2.XXXXXX")"
SERVER_PID=""
CLIENT_PID=""
cleanup() {
  if [[ -n "$CLIENT_PID" ]]; then
    kill "$CLIENT_PID" >/dev/null 2>&1 || true
    wait "$CLIENT_PID" 2>/dev/null || true
  fi
  if [[ -n "$SERVER_PID" ]]; then
    kill "$SERVER_PID" >/dev/null 2>&1 || true
    wait "$SERVER_PID" 2>/dev/null || true
  fi
  # The Steam build can relaunch through a trampoline process. The script
  # refused to start with a pre-existing Factorio, so anything left is ours.
  if pgrep -x factorio >/dev/null 2>&1; then
    pkill -x factorio >/dev/null 2>&1 || true
    sleep 1
  fi
  rm -rf "$TMP"
}
trap cleanup EXIT

VERSION="$("$FACTORIO_BIN" --version 2>&1 | head -n 1)"
echo "Factorio: $VERSION"
echo "Game:     127.0.0.1:$GAME_PORT"
echo "RCON:     $RCON_ADDR"

mkdir -p "$TMP/mods/s2probe" "$TMP/server-write" "$TMP/client-write"
cp "$DIR/mod/s2probe/info.json" "$DIR/mod/s2probe/control.lua" "$TMP/mods/s2probe/"

# The probe mod must declare the running major.minor (2.1.25 rejects a mod
# that says 2.0). The repo copy stays on the pinned 2.0 declaration; the
# throwaway copy is patched per run. Server and client share this one mod
# directory: 2.1 refuses to join when script checksums differ.
VERSION_MM="$(printf '%s' "$VERSION" | sed -E 's/.*Version: ([0-9]+\.[0-9]+).*/\1/')"
python3 - "$VERSION_MM" "$TMP/mods/s2probe/info.json" <<'PY'
import json
import sys

version = sys.argv[1]
path = sys.argv[2]
with open(path, encoding="utf-8") as handle:
    info = json.load(handle)
info["factorio_version"] = version
with open(path, "w", encoding="utf-8") as handle:
    json.dump(info, handle, indent=2)
    handle.write("\n")
PY

printf '427520\n' > "$TMP/steam_appid.txt"
cat > "$TMP/mods/mod-list.json" <<'EOF'
{
  "mods": [
    {"name": "base", "enabled": true},
    {"name": "s2probe", "enabled": true}
  ]
}
EOF

cat > "$TMP/server-settings.json" <<'EOF'
{
  "name": "kubetorio-s2-probe",
  "description": "Throwaway S2 replication probe",
  "tags": [],
  "max_players": 4,
  "visibility": {"public": false, "lan": false},
  "username": "",
  "password": "",
  "token": "",
  "game_password": "",
  "require_user_verification": false,
  "max_upload_in_kilobytes_per_second": 0,
  "max_upload_slots": 5,
  "minimum_latency_in_ticks": 0,
  "ignore_player_limit_for_returning_players": false,
  "allow_commands": "admins-only",
  "autosave_interval": 0,
  "autosave_slots": 1,
  "afk_autokick_interval": 0,
  "auto_pause": false,
  "only_admins_can_pause": true,
  "autosave_only_on_server": true,
  "non_blocking_saving": false,
  "minimum_segment_size": 25,
  "minimum_segment_size_peer_count": 20,
  "maximum_segment_size": 100,
  "maximum_segment_size_peer_count": 10
}
EOF

cat > "$TMP/server-config.ini" <<EOF
[path]
read-data=__PATH__system-read-data__
write-data=$TMP/server-write

[general]
locale=en
EOF

cat > "$TMP/client-config.ini" <<EOF
[path]
read-data=__PATH__system-read-data__
write-data=$TMP/client-write

[general]
locale=en

[graphics]
full-screen=false
window-size=1280x720
EOF

"$FACTORIO_BIN" -c "$TMP/server-config.ini" \
  --create "$TMP/s2.zip" \
  --mod-directory "$TMP/mods" >"$TMP/create.log" 2>&1

"$FACTORIO_BIN" -c "$TMP/server-config.ini" \
  --start-server "$TMP/s2.zip" \
  --mod-directory "$TMP/mods" \
  --server-settings "$TMP/server-settings.json" \
  --port "$GAME_PORT" \
  --rcon-bind "$RCON_ADDR" \
  --rcon-password "$RCON_PASSWORD" >"$TMP/server.log" 2>&1 &
SERVER_PID=$!

RCON=(python3 "$DIR/rcon.py")
rcon_cmd() {
  "${RCON[@]}" "$RCON_HOST" "$RCON_PORT_ONLY" "$RCON_PASSWORD" "$1"
}

if ! "${RCON[@]}" --wait 90 "$RCON_HOST" "$RCON_PORT_ONLY" "$RCON_PASSWORD" /s2-status >"$TMP/status.json" 2>"$TMP/status.err"; then
  echo "S2 server did not become ready; logs:" >&2
  cat "$TMP/status.err" >&2 || true
  tail -n 40 "$TMP/server.log" >&2 || true
  exit 1
fi

( cd "$TMP" && exec "$FACTORIO_BIN" -c "$TMP/client-config.ini" \
  --mp-connect "127.0.0.1:$GAME_PORT" \
  --mod-directory "$TMP/mods" >"$TMP/client.log" 2>&1 ) &
CLIENT_PID=$!

echo "Waiting for the client to join..."
joined=false
for _ in $(seq 1 120); do
  if ! kill -0 "$CLIENT_PID" 2>/dev/null; then
    echo "Client exited before joining:" >&2
    tail -n 40 "$TMP/client.log" >&2 || true
    exit 1
  fi
  status="$(rcon_cmd /s2-status)"
  if printf '%s' "$status" | python3 -c 'import json,sys; d=json.load(sys.stdin); raise SystemExit(0 if d.get("connected", 0) >= 1 else 1)' 2>/dev/null; then
    joined=true
    echo "Client joined: $status"
    break
  fi
  sleep 1
done
if [[ "$joined" != true ]]; then
  echo "Timed out waiting for the client to join." >&2
  tail -n 40 "$TMP/server.log" >&2 || true
  tail -n 40 "$TMP/client.log" >&2 || true
  exit 1
fi

rcon_cmd /s2-prepare > "$TMP/prepare.json"
cat "$TMP/prepare.json"
echo
sleep 2

# Baseline: no tracked entities.
rcon_cmd /s2-remove > "$TMP/baseline-remove.json"
sleep 1
rcon_cmd /s2-state > "$TMP/baseline.json"

# Phase 1: create entities over RCON.
rcon_cmd '/s2-create 12' > "$TMP/create.json"
sleep 2
rcon_cmd /s2-state > "$TMP/create-state.json"

# Phase 2: write storage over RCON.
rcon_cmd '/s2-storage hello' > "$TMP/storage.json"
sleep 1
rcon_cmd /s2-state > "$TMP/storage-state.json"

# Phase 3: remove entities over RCON.
rcon_cmd /s2-remove > "$TMP/remove.json"
sleep 2
rcon_cmd /s2-state > "$TMP/remove-state.json"

# Phase 4: churn create/remove/storage for 20 seconds, then leave a known
# final set in the world.
echo "Churning RCON changes for ${S2_CHURN_SECONDS:-20}s..."
end=$((SECONDS + ${S2_CHURN_SECONDS:-20}))
i=0
while [[ $SECONDS -lt $end ]]; do
  i=$((i + 1))
  rcon_cmd "/s2-create $(( (i % 12) + 1 ))" >/dev/null
  rcon_cmd "/s2-storage churn-$i" >/dev/null
  if (( i % 3 == 0 )); then
    rcon_cmd /s2-remove >/dev/null
  fi
  sleep 0.2
done
rcon_cmd '/s2-create 12' > "$TMP/final-create.json"
rcon_cmd '/s2-storage final' > "$TMP/final-storage.json"
sleep 3
rcon_cmd /s2-state > "$TMP/final.json"
rcon_cmd /s2-screenshot > "$TMP/screenshot.json"
sleep 1

# Confirm the client is still connected before stopping it.
rcon_cmd /s2-status > "$TMP/final-status.json"
cat "$TMP/final-status.json"
echo
# Let the client snapshot the final status tick before stopping it.
sleep 1

kill "$CLIENT_PID" >/dev/null 2>&1 || true
wait "$CLIENT_PID" 2>/dev/null || true
CLIENT_PID=""
kill "$SERVER_PID" >/dev/null 2>&1 || true
wait "$SERVER_PID" 2>/dev/null || true
SERVER_PID=""

if pgrep -x factorio >/dev/null 2>&1; then
  echo "warning: a Factorio process is still running after cleanup" >&2
  pgrep -fl factorio >&2 || true
fi

SERVER_JSONL="$TMP/server-write/script-output/s2.jsonl"
CLIENT_JSONL="$TMP/client-write/script-output/s2.jsonl"
if [[ ! -f "$SERVER_JSONL" ]]; then
  echo "missing server snapshot stream" >&2
  tail -n 40 "$TMP/server.log" >&2 || true
  exit 1
fi
if [[ ! -f "$CLIENT_JSONL" ]]; then
  echo "missing client snapshot stream" >&2
  echo "--- client write tree ---" >&2
  find "$TMP/client-write" -maxdepth 3 -type f | sort | head -50 >&2 || true
  tail -n 20 "$TMP/client.log" >&2 || true
  exit 1
fi

set +e
python3 "$DIR/analyze.py" "$SERVER_JSONL" "$CLIENT_JSONL" 12 > "$TMP/analysis.json" 2>"$TMP/analysis.err"
ANALYZE_RC=$?
set -e
cat "$TMP/analysis.json"
cat "$TMP/analysis.err" >&2

DESYNC=0
if grep -i 'desync' "$TMP/server.log" "$TMP/client.log" > "$TMP/desync.txt"; then
  DESYNC=1
fi
if [[ -s "$TMP/desync.txt" ]]; then
  echo "--- desync log matches ---"
  cat "$TMP/desync.txt"
fi
find "$TMP" -iname '*desync*' ! -name 'desync.txt' -print

SHOT=""
for candidate in \
  "$TMP/client-write/script-output/s2-view.png" \
  "$TMP/client-write/script-output/s2-server-view.png" \
  "$TMP/server-write/script-output/s2-view.png" \
  "$TMP/server-write/script-output/s2-server-view.png"; do
  if [[ -f "$candidate" ]]; then
    cp "$candidate" "$ROOT/docs/spikes/S2-replication.png"
    SHOT="$candidate"
    break
  fi
done
if [[ -n "$SHOT" ]]; then
  echo "Screenshot: $SHOT -> docs/spikes/S2-replication.png"
else
  echo "warning: no screenshot was produced" >&2
fi

echo "Server log tail:"
tail -n 5 "$TMP/server.log" || true
echo "Client log tail:"
tail -n 5 "$TMP/client.log" || true

if [[ $ANALYZE_RC -ne 0 ]]; then
  echo "S2 RESULT: FAIL (snapshot analysis)"
  exit "$ANALYZE_RC"
fi
if [[ $DESYNC -ne 0 ]]; then
  echo "S2 RESULT: FAIL (desync messages in logs)"
  exit 1
fi
if ! python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); raise SystemExit(0 if d.get("connected",0) >= 1 else 1)' "$TMP/final-status.json"; then
  echo "S2 RESULT: FAIL (client not connected at end)"
  exit 1
fi
echo "S2 RESULT: PASS"