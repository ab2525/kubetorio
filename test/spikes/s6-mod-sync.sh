#!/usr/bin/env bash
# Throwaway spike S6 (KUB-28): private-mod join and mod sync.
#
# It uses the native Steam client on macOS, as S2/S5/S8/S9 did:
#   * a loopback server runs from the same binary with --start-server;
#   * a real graphical client joins it with --mp-connect;
#   * the join-time sync machinery is also exercised headlessly with
#     --sync-mods, which is the same mod-sync code path without needing GUI
#     accessibility automation.
#
# The probe mod `s6private` is not on the mod portal. The script checks, with
# a real client, that:
#   1. a client without the mod is refused with ModsMismatch;
#   2. sync cannot download the private mod and leaves it disabled;
#   3. a locally copied zip of the server's exact version is enabled by sync;
#   4. a client with that zip enabled joins the server.
#
# The client's real mod folder is backed up and restored on exit. Set
# S6_CLIENT_MODS to use another folder, or S6_SKIP_GUI=1 to skip the two
# graphical-client phases. The script refuses to start if a Factorio process
# is already running.
set -euo pipefail

RCON_PASSWORD="${S6_RCON_PASSWORD:-kubetorio-s6}"
MOD_NAME="s6private"
MOD_VERSION="0.0.1"
CLIENT_MODS="${S6_CLIENT_MODS:-$HOME/Library/Application Support/factorio/mods}"

if [[ -z "${FACTORIO_BIN:-}" ]]; then
  for candidate in \
    "$HOME/Library/Application Support/Steam/steamapps/common/Factorio/factorio.app/Contents/MacOS/factorio" \
    "/Applications/factorio.app/Contents/MacOS/factorio" \
    "$HOME/.factorio/bin/x64/factorio" \
    "/opt/factorio/bin/x64/factorio"; do
    if [[ -x "$candidate" ]]; then FACTORIO_BIN="$candidate"; break; fi
  done
fi
if [[ -z "${FACTORIO_BIN:-}" ]] && command -v factorio >/dev/null 2>&1; then
  FACTORIO_BIN="$(command -v factorio)"
fi
if [[ -z "${FACTORIO_BIN:-}" || ! -x "$FACTORIO_BIN" ]]; then
  echo "Set FACTORIO_BIN to a graphical Factorio client binary." >&2
  exit 1
fi
if ! "$FACTORIO_BIN" --help 2>&1 | grep -q -- '--mp-connect'; then
  echo "FACTORIO_BIN must be a client build with --mp-connect." >&2
  exit 1
fi
if pgrep -x factorio >/dev/null 2>&1; then
  echo "Another Factorio process is running; stop it before running S6." >&2
  pgrep -fl factorio >&2 || true
  exit 1
fi

TMP="$(mktemp -d "${TMPDIR:-/tmp}/kubetorio-s6.XXXXXX")"
SERVER_PID=""
CLIENT_PID=""
CLIENT_MODS_EXISTED=0
if [[ -d "$CLIENT_MODS" ]]; then
  CLIENT_MODS_EXISTED=1
  cp -a "$CLIENT_MODS" "$TMP/client-mods-original"
fi
restore_client_mods() {
  if [[ "$CLIENT_MODS_EXISTED" == 1 ]]; then
    rm -rf "$CLIENT_MODS"
    cp -a "$TMP/client-mods-original" "$CLIENT_MODS"
  else
    rm -rf "$CLIENT_MODS"
  fi
}
cleanup() {
  if [[ -n "$CLIENT_PID" ]]; then
    kill "$CLIENT_PID" >/dev/null 2>&1 || true
    wait "$CLIENT_PID" 2>/dev/null || true
  fi
  if [[ -n "$SERVER_PID" ]]; then
    kill "$SERVER_PID" >/dev/null 2>&1 || true
    wait "$SERVER_PID" 2>/dev/null || true
  fi
  restore_client_mods
  rm -rf "$TMP"
}
trap cleanup EXIT

VERSION="$("$FACTORIO_BIN" --version 2>&1 | head -n 1)"
VERSION_MM="$(printf '%s' "$VERSION" | sed -E 's/.*Version: ([0-9]+\.[0-9]+).*/\1/')"
echo "Factorio: $VERSION"
echo "Client mods: $CLIENT_MODS"

if command -v python3 >/dev/null 2>&1; then
  GAME_PORT="${S6_GAME_PORT:-$(python3 -c 'import socket; s=socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')}"
  RCON_PORT="${S6_RCON_PORT:-$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')}"
else
  GAME_PORT="${S6_GAME_PORT:-34204}"
  RCON_PORT="${S6_RCON_PORT:-27024}"
fi
RCON_ADDR="127.0.0.1:$RCON_PORT"

mkdir -p "$TMP/server-mods/$MOD_NAME" "$TMP/client-write" "$TMP/sync-write"
cat > "$TMP/server-mods/$MOD_NAME/info.json" <<EOF
{
  "name": "$MOD_NAME",
  "version": "$MOD_VERSION",
  "title": "S6 private mod-sync probe",
  "author": "kubetorio",
  "factorio_version": "$VERSION_MM",
  "dependencies": ["base >= $VERSION_MM"]
}
EOF
cat > "$TMP/server-mods/$MOD_NAME/data.lua" <<'LUA'
-- Intentionally empty: the probe only needs a valid private mod.
LUA
cat > "$TMP/server-mods/mod-list.json" <<EOF
{"mods":[{"name":"base","enabled":true},{"name":"$MOD_NAME","enabled":true}]}
EOF

write_base_mod_list() {
  local dir="$1"
  mkdir -p "$dir"
  rm -f "$dir/${MOD_NAME}_"*.zip
  printf '{"mods":[{"name":"base","enabled":true}]}\n' > "$dir/mod-list.json"
}

reset_client_mods() {
  if [[ "$CLIENT_MODS_EXISTED" == 1 ]]; then
    rm -rf "$CLIENT_MODS"
    cp -a "$TMP/client-mods-original" "$CLIENT_MODS"
  else
    mkdir -p "$CLIENT_MODS"
  fi
  write_base_mod_list "$CLIENT_MODS"
}

make_zip() {
  local dest="$1"
  rm -rf "$TMP/zipbuild"
  mkdir -p "$TMP/zipbuild/$MOD_NAME"
  cp "$TMP/server-mods/$MOD_NAME/info.json" "$TMP/server-mods/$MOD_NAME/data.lua" "$TMP/zipbuild/$MOD_NAME/"
  (cd "$TMP/zipbuild" && zip -qr "$dest" "$MOD_NAME")
}

cat > "$TMP/server-settings.json" <<'EOF'
{
  "name": "kubetorio-s6-probe",
  "description": "Throwaway S6 private-mod sync probe",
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
cat > "$TMP/sync-config.ini" <<EOF
[path]
read-data=__PATH__system-read-data__
write-data=$TMP/sync-write

[general]
locale=en
EOF
printf '427520\n' > "$TMP/steam_appid.txt"

"$FACTORIO_BIN" -c "$TMP/server-config.ini" \
  --create "$TMP/s6.zip" --mod-directory "$TMP/server-mods" >"$TMP/create.log" 2>&1

start_server() {
  "$FACTORIO_BIN" -c "$TMP/server-config.ini" \
    --start-server "$TMP/s6.zip" \
    --mod-directory "$TMP/server-mods" \
    --server-settings "$TMP/server-settings.json" \
    --port "$GAME_PORT" \
    --rcon-bind "$RCON_ADDR" \
    --rcon-password "$RCON_PASSWORD" >"$TMP/server.log" 2>&1 &
  SERVER_PID=$!
  for _ in $(seq 1 60); do
    if ! kill -0 "$SERVER_PID" 2>/dev/null; then
      echo "Server exited before RCON was ready:" >&2
      tail -n 40 "$TMP/server.log" >&2
      exit 1
    fi
    if (echo > "/dev/tcp/${RCON_ADDR%:*}/${RCON_ADDR##*:}") >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  echo "Timed out waiting for the server:" >&2
  tail -n 40 "$TMP/server.log" >&2
  exit 1
}

start_client() {
  local log="$1"
  (cd "$TMP" && exec "$FACTORIO_BIN" -c "$TMP/client-config.ini" \
    --mp-connect "127.0.0.1:$GAME_PORT" \
    --mod-directory "$CLIENT_MODS" >"$log" 2>&1) &
  CLIENT_PID=$!
}

stop_client() {
  if [[ -n "$CLIENT_PID" ]]; then
    kill "$CLIENT_PID" >/dev/null 2>&1 || true
    wait "$CLIENT_PID" 2>/dev/null || true
    CLIENT_PID=""
  fi
}

wait_log() {
  local file="$1" pattern="$2" seconds="$3"
  for _ in $(seq 1 "$seconds"); do
    if grep -q "$pattern" "$file" 2>/dev/null; then return 0; fi
    sleep 1
  done
  return 1
}

run_sync_mods() {
  local mod_dir="$1" log="$2"
  rm -rf "$TMP/sync-write"
  mkdir -p "$TMP/sync-write"
  (cd "$TMP" && "$FACTORIO_BIN" -c "$TMP/sync-config.ini" \
    --mod-directory "$mod_dir" --sync-mods "$TMP/s6.zip" >"$log" 2>&1)
}

mod_state() {
  python3 - "$1" "$2" <<'PY'
import json, sys
with open(sys.argv[1], encoding="utf-8") as handle:
    data = json.load(handle)
for mod in data.get("mods", []):
    if mod.get("name") == sys.argv[2]:
        print("enabled=%s version=%s" % (mod.get("enabled"), mod.get("version", "<none>")))
        break
else:
    print("missing")
PY
}

reset_client_mods
make_zip "$TMP/s6private.zip"

if [[ "${S6_SKIP_GUI:-0}" != 1 ]]; then
  # Phase 1: a real client without the private mod cannot join.
  start_server
  start_client "$TMP/client-missing.log"
  if ! wait_log "$TMP/server.log" "ModsMismatch" 90; then
    echo "FAIL: the server did not report a mod mismatch for a client without the private mod" >&2
    exit 1
  fi
  echo "PASS missing private mod: server refused the client with ModsMismatch"
  stop_client
else
  start_server
fi

# Phase 2: headless mod sync cannot download a private mod from the portal.
mkdir -p "$TMP/sync-empty"
write_base_mod_list "$TMP/sync-empty"
run_sync_mods "$TMP/sync-empty" "$TMP/sync-empty.log"
grep -q "Downloading https://mods.factorio.com/api/mods" "$TMP/sync-empty.log"
grep -q "Mods synced" "$TMP/sync-empty.log"
[[ "$(mod_state "$TMP/sync-empty/mod-list.json" "$MOD_NAME")" == "enabled=False version=$MOD_VERSION" ]]
[[ -z "$(find "$TMP/sync-empty" -maxdepth 1 -name "${MOD_NAME}_*.zip" -print -quit)" ]]
echo "PASS private sync: no portal download; $MOD_NAME left disabled at the server version"

# Phase 3: with the zip copied locally, sync enables the private mod.
mkdir -p "$TMP/sync-with-zip"
write_base_mod_list "$TMP/sync-with-zip"
cp "$TMP/s6private.zip" "$TMP/sync-with-zip/${MOD_NAME}_${MOD_VERSION}.zip"
run_sync_mods "$TMP/sync-with-zip" "$TMP/sync-with-zip.log"
grep -q "Mods synced" "$TMP/sync-with-zip.log"
[[ "$(mod_state "$TMP/sync-with-zip/mod-list.json" "$MOD_NAME")" == "enabled=True version=$MOD_VERSION" ]]
echo "PASS local sync: copied zip enabled at version $MOD_VERSION"

if [[ "${S6_SKIP_GUI:-0}" != 1 ]]; then
  # Phase 4: the real client joins with the copied, enabled private mod.
  reset_client_mods
  cp "$TMP/s6private.zip" "$CLIENT_MODS/${MOD_NAME}_${MOD_VERSION}.zip"
  run_sync_mods "$CLIENT_MODS" "$TMP/sync-client.log"
  [[ "$(mod_state "$CLIENT_MODS/mod-list.json" "$MOD_NAME")" == "enabled=True version=$MOD_VERSION" ]]
  : > "$TMP/server.log"
  start_client "$TMP/client-join.log"
  if ! wait_log "$TMP/server.log" "PlayerJoinGame" 90; then
    echo "FAIL: the client with the private mod did not join" >&2
    tail -n 30 "$TMP/server.log" >&2
    tail -n 30 "$TMP/client-join.log" >&2
    exit 1
  fi
  grep -q "Loading mod $MOD_NAME $MOD_VERSION" "$TMP/client-join.log"
  echo "PASS private join: real client joined with $MOD_NAME $MOD_VERSION enabled"
  stop_client
fi

kill "$SERVER_PID" >/dev/null 2>&1 || true
wait "$SERVER_PID" 2>/dev/null || true
SERVER_PID=""
echo "S6 RESULT: PASS"
