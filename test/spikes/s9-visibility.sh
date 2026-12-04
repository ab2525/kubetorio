#!/usr/bin/env bash
# Throwaway spike S9 (KUB-31): does bridge-written game state reach every peer
# and the save, even when a GUI is opened for only one player?
#
# It starts a loopback server from the Steam client binary, connects the
# graphical client with --mp-connect, and tries a second loopback client (a
# second macOS GUI instance is expected to fail). The probe mod runs on every
# peer and writes its own script-output receipts for three data classes:
#   - a world label (LuaRendering text and a chart tag);
#   - a gui.data-style payload put in a text-box of a GUI created for one
#     selected player only;
#   - log lines sent with game.print and log().
#
# Per-peer files show what the peer received and can read. The server save is
# then decompressed and searched for every payload, the server is restarted
# from that save, the exact map archive served to the rejoining peer is
# captured and searched, and the client reconnects. The script prints a
# summary and leaves no Factorio process behind.
#
#   test/spikes/s9-visibility.sh
#
# Set FACTORIO_BIN to override the client binary. The script refuses to start
# if another Factorio process is running. FACTORIO_BIN must be a graphical
# client with --mp-connect; the project's pinned 2.0.77 headless image cannot
# provide the peer-side observation. On 2026-12-04 the only installed client
# was 2.1.25, so the run uses it and carries the S2 version caveat.
set -euo pipefail

RCON_PASSWORD="${S9_RCON_PASSWORD:-kubetorio-s9}"
if command -v python3 >/dev/null 2>&1; then
  GAME_PORT="${S9_GAME_PORT:-$(python3 -c 'import socket; s=socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')}"
  RCON_PORT="${S9_RCON_PORT:-$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')}"
else
  GAME_PORT="${S9_GAME_PORT:-34203}"
  RCON_PORT="${S9_RCON_PORT:-27023}"
fi
RCON_ADDR="127.0.0.1:$RCON_PORT"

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
  echo "Set FACTORIO_BIN to a graphical Factorio client with --mp-connect." >&2
  exit 1
fi
if ! "$FACTORIO_BIN" --help 2>&1 | grep -q -- '--mp-connect'; then
  echo "FACTORIO_BIN must be a graphical client build with --mp-connect." >&2
  exit 1
fi
if pgrep -x factorio >/dev/null 2>&1; then
  echo "Another Factorio process is running; stop it before running S9." >&2
  pgrep -fl factorio >&2 || true
  exit 1
fi

TMP="$(mktemp -d "${TMPDIR:-/tmp}/kubetorio-s9.XXXXXX")"
SERVER_PID=""
CLIENT1_PID=""
CLIENT2_PID=""
SERVE_WATCH_PID=""
cleanup() {
  for pid in "$SERVE_WATCH_PID" "$CLIENT2_PID" "$CLIENT1_PID" "$SERVER_PID"; do
    if [[ -n "$pid" ]]; then
      kill "$pid" >/dev/null 2>&1 || true
      wait "$pid" 2>/dev/null || true
    fi
  done
  # The Steam build can leave a trampoline/log-upload process. The script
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
if [[ "$VERSION" != *"2.0.77"* ]]; then
  echo "warning: the project pin is 2.0.77; this run uses the installed client (see the S2 caveat)" >&2
fi
echo "Game:     127.0.0.1:$GAME_PORT"
echo "RCON:     $RCON_ADDR"

mkdir -p "$TMP/mods/s9probe" "$TMP/server-write/saves" "$TMP/client1-write" "$TMP/client2-write"
printf '427520\n' > "$TMP/steam_appid.txt"

cat > "$TMP/mods/s9probe/info.json" <<'EOF'
{
  "name": "s9probe",
  "version": "0.0.1",
  "title": "S9 read-visibility probe",
  "author": "kubetorio",
  "factorio_version": "2.0",
  "dependencies": ["base >= 2.0"]
}
EOF
# 2.1 clients reject a 2.0 declaration; the repo stays on the 2.0 pin.
VERSION_MM="$(printf '%s' "$VERSION" | sed -E 's/.*Version: ([0-9]+\.[0-9]+).*/\1/')"
python3 - "$VERSION_MM" "$TMP/mods/s9probe/info.json" <<'PY'
import json, sys
path = sys.argv[2]
with open(path, encoding="utf-8") as handle:
    info = json.load(handle)
info["factorio_version"] = sys.argv[1]
with open(path, "w", encoding="utf-8") as handle:
    json.dump(info, handle, indent=2)
    handle.write("\n")
PY

cat > "$TMP/mods/mod-list.json" <<'EOF'
{
  "mods": [
    {"name": "base", "enabled": true},
    {"name": "s9probe", "enabled": true}
  ]
}
EOF

cat > "$TMP/mods/s9probe/control.lua" <<'LUA'
-- Throwaway S9 probe (KUB-31). The same file runs on server and clients.
local LABEL = "S9-LABEL-SECRET-7f3a9c"
local GUI_PREFIX = "S9-GUI-SECRET-a17b9c"
local CHAT = "S9-CHAT-SECRET-c044"
local FILELOG = "S9-FILELOG-SECRET-e221"
local PODLOG = "S9-POD-LOG-SECRET-51d0"

local write_file = (helpers and helpers.write_file) or game.write_file

local function record(kind, data)
  data = data or {}
  data.kind = kind
  data.tick = game.tick
  data.multiplayer = game.is_multiplayer()
  data.player_count = #game.players
  data.connected_count = #game.connected_players
  write_file("s9-events.jsonl", helpers.table_to_json(data) .. "\n", true)
end

local function gui_for(player)
  local root = player.gui.screen["s9_gui_payload"]
  if not root or not root.valid then
    return {exists = false}
  end
  local box = root["payload"]
  return {
    exists = true,
    visible = root.visible,
    caption = root.caption,
    text = box and box.valid and box.text or nil,
  }
end

local function players_state()
  local out = {}
  for _, player in pairs(game.players) do
    out[#out + 1] = {
      index = player.index,
      name = player.name,
      connected = player.connected,
      gui = gui_for(player),
    }
  end
  return out
end

local function rendering_state()
  local out = {}
  for _, obj in pairs(rendering.get_all_objects(script.mod_name)) do
    if obj.valid then
      local entry = {id = obj.id, type = obj.type, visible = obj.visible}
      if obj.type == "text" then
        entry.text = obj.text
      end
      local ok, players = pcall(function() return obj.players end)
      if ok then entry.players = players end
      local ok_force, forces = pcall(function() return obj.forces end)
      if ok_force then entry.forces = forces end
      out[#out + 1] = entry
    end
  end
  return out
end

local function chart_tags()
  local out = {}
  local surface = game.surfaces["s9-probe"]
  if not surface then return out end
  for _, tag in pairs(game.forces.player.find_chart_tags(surface)) do
    out[#out + 1] = {text = tag.text, position = tag.position}
  end
  return out
end

local function snapshot()
  return {
    tick = game.tick,
    players = players_state(),
    rendering = rendering_state(),
    chart_tags = chart_tags(),
  }
end

script.on_event(defines.events.on_tick, function()
  if game.tick % 30 == 0 then
    write_file("s9-peer.jsonl", helpers.table_to_json(snapshot()) .. "\n", true)
  end
end)

local function reject_player(event)
  if event.player_index == nil then return false end
  local player = game.get_player(event.player_index)
  if player then player.print("s9probe commands are RCON-only") end
  return true
end

local function reply(value)
  rcon.print(helpers.table_to_json(value))
end

local function ensure_surface()
  local surface = game.surfaces["s9-probe"]
  if not surface then
    surface = game.create_surface("s9-probe")
    surface.generate_with_lab_tiles = true
    surface.always_day = true
    surface.request_to_generate_chunks({x = 0, y = 0}, 2)
    surface.force_generate_chunk_requests()
  end
  return surface
end

local function prepare_players()
  local surface = ensure_surface()
  game.forces.player.chart(surface, {{-64, -64}, {64, 64}})
  for _, player in pairs(game.players) do
    if player.controller_type == defines.controllers.cutscene then
      pcall(function() player.exit_cutscene() end)
    end
    if not player.character then
      pcall(function() player.create_character() end)
    end
    pcall(function() player.teleport({x = 5, y = 5}, surface) end)
  end
end

commands.add_command("s9-prepare", "Prepare probe surface and players", function(event)
  if reject_player(event) then return end
  prepare_players()
  reply({ok = true, tick = game.tick, players = players_state()})
end)

commands.add_command("s9-label", "Create a world label", function(event)
  if reject_player(event) then return end
  local surface = ensure_surface()
  prepare_players()
  for _, ent in pairs(surface.find_entities_filtered{name = "wooden-chest"}) do
    ent.destroy()
  end
  local ent = surface.create_entity{
    name = "wooden-chest",
    position = {x = 0, y = 0},
    force = "player",
    create_build_effect_smoke = false,
  }
  local obj = rendering.draw_text{
    text = LABEL,
    surface = surface,
    target = ent,
    target_offset = {0, -1.5},
    color = {1, 1, 1},
    scale = 1.5,
    alignment = "center",
  }
  local tag = game.forces.player.add_chart_tag(surface, {
    position = {x = 2, y = 0},
    text = LABEL,
  })
  record("label", {
    label = LABEL,
    render_id = obj.id,
    chart_tag = tag ~= nil and tag.valid,
  })
  reply({ok = true, label = LABEL, render_id = obj.id, chart_tag = tag ~= nil and tag.valid})
end)

commands.add_command("s9-gui", "Open a GUI payload for one player", function(event)
  if reject_player(event) then return end
  local target_text, extra = (event.parameter or ""):match("^(%S+)%s*(.*)$")
  local target = tonumber(target_text) or 1
  local payload = GUI_PREFIX .. ":" .. PODLOG .. ":" .. (extra ~= "" and extra or "pod=demo/nginx-7d9f logs")
  -- This receipt is written on every peer before the target-only GUI is
  -- created. It proves the command payload arrived even where no GUI opens.
  record("gui_receipt", {target = target, payload = payload})
  local player = game.get_player(target)
  local created = false
  if player then
    local old = player.gui.screen["s9_gui_payload"]
    if old then old.destroy() end
    local frame = player.gui.screen.add{
      type = "frame",
      name = "s9_gui_payload",
      direction = "vertical",
      caption = "S9 inspect (opened for one player only)",
    }
    frame.add{type = "label", name = "kind", caption = "Pod logs"}
    frame.add{type = "text-box", name = "payload", text = payload}
    frame.force_auto_center()
    created = true
  end
  record("gui_created", {target = target, created = created, gui_players = players_state()})
  reply({ok = true, target = target, created = created, players = players_state()})
end)

commands.add_command("s9-log", "Send chat and file log lines", function(event)
  if reject_player(event) then return end
  record("log_receipt", {chat = CHAT, filelog = FILELOG, podlog = PODLOG})
  game.print(CHAT)
  log(FILELOG)
  reply({ok = true, chat = CHAT, filelog = FILELOG})
end)

commands.add_command("s9-dump", "Dump peer-visible probe state", function(event)
  if reject_player(event) then return end
  reply(snapshot())
end)

commands.add_command("s9-status", "Report peer status", function(event)
  if reject_player(event) then return end
  reply({
    tick = game.tick,
    connected = #game.connected_players,
    players = #game.players,
    surface = game.surfaces["s9-probe"] ~= nil,
    rendering = #rendering.get_all_objects(script.mod_name),
  })
end)
LUA

cat > "$TMP/server-settings.json" <<'EOF'
{
  "name": "kubetorio-s9-probe",
  "description": "Throwaway S9 read-visibility probe",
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

cat > "$TMP/client1-config.ini" <<EOF
[path]
read-data=__PATH__system-read-data__
write-data=$TMP/client1-write

[general]
locale=en

[graphics]
full-screen=false
window-size=1280x720
EOF

cat > "$TMP/client2-config.ini" <<EOF
[path]
read-data=__PATH__system-read-data__
write-data=$TMP/client2-write

[general]
locale=en

[graphics]
full-screen=false
window-size=1280x720
EOF

# Small standard-library Source RCON client, embedded so this stays one file.
cat > "$TMP/rcon.py" <<'PY'
import socket, struct, sys, time

def packet(pid, ptype, body):
    payload = struct.pack("<ii", pid, ptype) + body.encode("utf-8") + b"\0\0"
    return struct.pack("<i", len(payload)) + payload

def read_exact(sock, n):
    data = b""
    while len(data) < n:
        chunk = sock.recv(n - len(data))
        if not chunk:
            raise EOFError("connection closed")
        data += chunk
    return data

def read_packet(sock):
    (length,) = struct.unpack("<i", read_exact(sock, 4))
    payload = read_exact(sock, length)
    pid, ptype = struct.unpack("<ii", payload[:8])
    return pid, ptype, payload[8:-2].decode("utf-8", "replace")

def command(host, port, password, body, timeout=10):
    with socket.create_connection((host, port), timeout=timeout) as sock:
        sock.settimeout(timeout)
        sock.sendall(packet(1, 3, password))
        while True:
            pid, ptype, _ = read_packet(sock)
            if pid == -1:
                raise RuntimeError("RCON authentication failed")
            if ptype == 2:
                break
        sock.sendall(packet(2, 2, body))
        while True:
            pid, ptype, reply = read_packet(sock)
            if pid == 2 and ptype == 0:
                return reply

def main():
    args = sys.argv[1:]
    wait = 0.0
    if args and args[0] == "--wait":
        wait = float(args[1])
        args = args[2:]
    host, port, password, body = args[0], int(args[1]), args[2], args[3]
    deadline = time.monotonic() + wait
    while True:
        try:
            reply = command(host, port, password, body)
            break
        except (OSError, EOFError):
            if time.monotonic() >= deadline:
                raise
            time.sleep(0.5)
    sys.stdout.write(reply)
    if reply and not reply.endswith("\n"):
        sys.stdout.write("\n")

main()
PY

rcon_cmd() {
  python3 "$TMP/rcon.py" 127.0.0.1 "$RCON_PORT" "$RCON_PASSWORD" "$1"
}

start_server() {
  "$FACTORIO_BIN" -c "$TMP/server-config.ini" \
    --start-server "$TMP/s9.zip" \
    --mod-directory "$TMP/mods" \
    --server-settings "$TMP/server-settings.json" \
    --port "$GAME_PORT" \
    --rcon-bind "$RCON_ADDR" \
    --rcon-password "$RCON_PASSWORD" >>"$1" 2>&1 &
  SERVER_PID=$!
  if ! python3 "$TMP/rcon.py" --wait 90 127.0.0.1 "$RCON_PORT" "$RCON_PASSWORD" /s9-status >"$TMP/status.json" 2>"$TMP/status.err"; then
    echo "S9 server did not become ready:" >&2
    cat "$TMP/status.err" >&2 || true
    tail -n 40 "$1" >&2 || true
    return 1
  fi
}

start_client() {
  local config="$1" log="$2"
  ( cd "$TMP" && exec "$FACTORIO_BIN" -c "$config" \
    --mp-connect "127.0.0.1:$GAME_PORT" \
    --mod-directory "$TMP/mods" >"$log" 2>&1 ) &
  echo $!
}

wait_connected() {
  local want="$1" timeout="$2" status
  for _ in $(seq 1 "$timeout"); do
    status="$(rcon_cmd /s9-status 2>/dev/null || true)"
    if printf '%s' "$status" | python3 -c 'import json,sys; d=json.load(sys.stdin); raise SystemExit(0 if d.get("connected",0) >= int(sys.argv[1]) else 1)' "$want" 2>/dev/null; then
      printf '%s' "$status"
      return 0
    fi
    sleep 1
  done
  return 1
}

wait_client_receipts() {
  for _ in $(seq 1 40); do
    if grep -q "S9-GUI-SECRET-a17b9c" "$TMP/client1-write/script-output/s9-events.jsonl" 2>/dev/null \
      && grep -q "S9-LABEL-SECRET-7f3a9c" "$TMP/client1-write/script-output/s9-peer.jsonl" 2>/dev/null; then
      return 0
    fi
    sleep 0.5
  done
  return 1
}

"$FACTORIO_BIN" -c "$TMP/server-config.ini" \
  --create "$TMP/s9.zip" \
  --mod-directory "$TMP/mods" >"$TMP/create.log" 2>&1

start_server "$TMP/server.log"

CLIENT1_PID="$(start_client "$TMP/client1-config.ini" "$TMP/client1.log")"
CLIENT1_JOINED=0
if STATUS="$(wait_connected 1 120)"; then
  CLIENT1_JOINED=1
  echo "client 1 joined: $STATUS"
else
  echo "client 1 did not join" >&2
  tail -n 30 "$TMP/client1.log" >&2 || true
fi

LABEL_JSON=""
GUI_JSON=""
LOG_JSON=""
if [[ "$CLIENT1_JOINED" == 1 ]]; then
  rcon_cmd /s9-prepare >"$TMP/prepare.json"
  LABEL_JSON="$(rcon_cmd /s9-label)"
  GUI_JSON="$(rcon_cmd '/s9-gui 1')"
  LOG_JSON="$(rcon_cmd '/s9-log')"
  sleep 3
  # RCON is replicated input; wait for the client's own files. Re-issue once
  # if the first observation window was too short.
  if ! wait_client_receipts; then
    echo "client receipts not seen; re-issuing probe commands once" >&2
    LABEL_JSON="$(rcon_cmd /s9-label)"
    GUI_JSON="$(rcon_cmd '/s9-gui 1')"
    LOG_JSON="$(rcon_cmd '/s9-log')"
    sleep 3
    wait_client_receipts || echo "warning: client receipt files are still incomplete" >&2
  fi
  rcon_cmd /s9-dump >"$TMP/server-dump.json"
  rcon_cmd /s9-status >"$TMP/final-status.json"
  echo "server label: $LABEL_JSON"
  echo "single-player GUI: $GUI_JSON"
  echo "log lines: $LOG_JSON"

  rcon_cmd /server-save >"$TMP/server-save.txt"
  sleep 2
  cp "$TMP/s9.zip" "$TMP/save-copy.zip"
fi

# Stop both peers, then reload the save to prove the data is in saved state.
for name in CLIENT2 CLIENT1 SERVER; do
  pid_var="${name}_PID"
  pid="${!pid_var}"
  if [[ -n "$pid" ]]; then
    kill "$pid" >/dev/null 2>&1 || true
    wait "$pid" 2>/dev/null || true
    printf -v "$pid_var" '%s' ''
  fi
done

RESTART_DUMP=""
REJOINED=0
if [[ "$CLIENT1_JOINED" == 1 && -f "$TMP/save-copy.zip" ]]; then
  start_server "$TMP/server-restart.log"
  rcon_cmd /s9-dump >"$TMP/restart-dump.json"
  RESTART_DUMP="$(cat "$TMP/restart-dump.json")"
  echo "after restart: $RESTART_DUMP"
  # The server deletes the transient map archive after serving it. Catch the
  # exact archive downloaded by the rejoining peer while it exists.
  (
    end=$((SECONDS + 150))
    while [[ $SECONDS -lt $end ]]; do
      for candidate in "$TMP"/server-write/temp/mp-save-*.zip; do
        if [[ -f "$candidate" ]]; then
          if cp "$candidate" "$TMP/served-map.zip" 2>/dev/null \
            && python3 - "$TMP/served-map.zip" <<'PY' 2>/dev/null
import sys, zipfile
try:
    with zipfile.ZipFile(sys.argv[1]) as archive:
        bad = archive.testzip()
    raise SystemExit(0 if bad is None else 1)
except zipfile.BadZipFile:
    raise SystemExit(1)
PY
          then
            exit 0
          fi
          rm -f "$TMP/served-map.zip"
        fi
      done
      sleep 0.1
    done
    exit 1
  ) &
  SERVE_WATCH_PID=$!
  CLIENT1_PID="$(start_client "$TMP/client1-config.ini" "$TMP/client1-rejoin.log")"
  if STATUS_REJOIN="$(wait_connected 1 120)"; then
    REJOINED=1
    sleep 3
    rcon_cmd /s9-dump >"$TMP/rejoin-dump.json"
    echo "client rejoined: $STATUS_REJOIN"
  else
    echo "client did not rejoin" >&2
    tail -n 30 "$TMP/client1-rejoin.log" >&2 || true
  fi
  if [[ -n "$SERVE_WATCH_PID" ]]; then
    kill "$SERVE_WATCH_PID" >/dev/null 2>&1 || true
    wait "$SERVE_WATCH_PID" 2>/dev/null || true
    SERVE_WATCH_PID=""
  fi
fi

# Only after the single-client observations and save/rejoin checks, attempt a
# second graphical client. On macOS/Steam the second GUI is expected to fail;
# attempting it earlier would disturb the clean single-client run.
CLIENT2_ATTEMPTED=0
CLIENT2_JOINED=0
if [[ "$REJOINED" == 1 ]]; then
  CLIENT2_ATTEMPTED=1
  CLIENT2_PID="$(start_client "$TMP/client2-config.ini" "$TMP/client2.log")"
  if STATUS2="$(wait_connected 2 25)"; then
    CLIENT2_JOINED=1
    echo "client 2 joined: $STATUS2"
    rcon_cmd /s9-label >/dev/null
    rcon_cmd '/s9-gui 1' >/dev/null
    rcon_cmd /s9-log >/dev/null
    sleep 5
  else
    echo "client 2 did not join (expected on a single-GUI-instance host)"
    tail -n 12 "$TMP/client2.log" >&2 || true
  fi
  kill "$CLIENT2_PID" >/dev/null 2>&1 || true
  wait "$CLIENT2_PID" 2>/dev/null || true
  CLIENT2_PID=""
fi

# Copy per-peer evidence before cleanup; only summary output is kept.
for name in server-write client1-write client2-write; do
  mkdir -p "$TMP/evidence/$name"
  for file in s9-events.jsonl s9-peer.jsonl; do
    if [[ -f "$TMP/$name/script-output/$file" ]]; then
      cp "$TMP/$name/script-output/$file" "$TMP/evidence/$name/$file"
    fi
  done
done
for log in server.log client1.log client2.log server-restart.log client1-rejoin.log; do
  if [[ -f "$TMP/$log" ]]; then cp "$TMP/$log" "$TMP/evidence/$log"; fi
done

if ! python3 - "$TMP" "$CLIENT1_JOINED" "$CLIENT2_ATTEMPTED" "$CLIENT2_JOINED" "$REJOINED" "$VERSION" <<'PY'
import glob, json, os, re, sys, zipfile, zlib

tmp = sys.argv[1]
client1_joined = sys.argv[2] == "1"
client2_attempted = sys.argv[3] == "1"
client2_joined = sys.argv[4] == "1"
rejoined = sys.argv[5] == "1"
version = sys.argv[6]

LABEL = "S9-LABEL-SECRET-7f3a9c"
GUI = "S9-GUI-SECRET-a17b9c"
PODLOG = "S9-POD-LOG-SECRET-51d0"
CHAT = "S9-CHAT-SECRET-c044"
FILELOG = "S9-FILELOG-SECRET-e221"
TOKENS = {"label": LABEL, "gui": GUI, "pod_log": PODLOG, "chat": CHAT, "file_log": FILELOG}

def load_jsonl(path):
    rows = []
    if not os.path.isfile(path):
        return rows
    with open(path, encoding="utf-8") as handle:
        for line in handle:
            line = line.strip()
            if line:
                try:
                    rows.append(json.loads(line))
                except json.JSONDecodeError:
                    pass
    return rows

def read_json(path):
    if not os.path.isfile(path):
        return {}
    with open(path, encoding="utf-8") as handle:
        try:
            return json.load(handle)
        except json.JSONDecodeError:
            return {}

events = {}
peers = {}
for name in ("server-write", "client1-write", "client2-write"):
    events[name] = load_jsonl(os.path.join(tmp, "evidence", name, "s9-events.jsonl"))
    peers[name] = load_jsonl(os.path.join(tmp, "evidence", name, "s9-peer.jsonl"))

def receipts(name, kind):
    return [row for row in events[name] if row.get("kind") == kind]

def state_has(name, predicate):
    return any(predicate(row) for row in peers[name])

def has_label(row):
    return any(obj.get("text") == LABEL for obj in row.get("rendering", []))

def has_chart_label(row):
    return any(tag.get("text") == LABEL for tag in row.get("chart_tags", []))

def has_gui_payload(row):
    return any(
        p.get("gui", {}).get("exists")
        and GUI in (p.get("gui", {}).get("text") or "")
        and PODLOG in (p.get("gui", {}).get("text") or "")
        for p in row.get("players", [])
    )

def scan_save(path):
    hits = {key: [] for key in TOKENS}
    members = []
    if not os.path.isfile(path):
        return hits, members
    try:
        with zipfile.ZipFile(path) as archive:
            for member in archive.namelist():
                if not re.search(r"/level\.dat[^/]*$", member):
                    continue
                data = archive.read(member)
                try:
                    data = zlib.decompress(data)
                except zlib.error:
                    pass
                members.append(member)
                for key, token in TOKENS.items():
                    if token.encode("utf-8") in data:
                        hits[key].append(member)
    except (OSError, zipfile.BadZipFile):
        pass
    return hits, members

# Factorio 2.x saves are level.datN zlib streams, so a raw strings(1) pass
# misses everything. Search both the server save and the map served to the
# rejoining peer (captured while it was being downloaded).
save_hits, save_members = scan_save(os.path.join(tmp, "save-copy.zip"))
served_hits = {key: [] for key in TOKENS}
serve_files = [os.path.join(tmp, "served-map.zip")]
serve_files += glob.glob(os.path.join(tmp, "server-write", "temp", "**", "*.zip"), recursive=True)
for save_file in serve_files:
    hits, _ = scan_save(save_file)
    for key in TOKENS:
        if hits[key]:
            served_hits[key].append(os.path.relpath(save_file, tmp))

server_dump = read_json(os.path.join(tmp, "server-dump.json"))
restart_dump = read_json(os.path.join(tmp, "restart-dump.json"))

checks = {}
def check(name, ok, detail):
    checks[name] = {"ok": bool(ok), "detail": detail}

for peer in ("server-write", "client1-write"):
    check(f"{peer}: label receipt", bool(receipts(peer, "label")), "command receipt")
    check(f"{peer}: gui receipt", bool(receipts(peer, "gui_receipt")), "payload in RCON command")
    check(f"{peer}: log receipt", bool(receipts(peer, "log_receipt")), "log command receipt")
    check(f"{peer}: rendering label visible", state_has(peer, has_label), "LuaRendering text")
    check(f"{peer}: chart label visible", state_has(peer, has_chart_label), "chart tag text")
    check(f"{peer}: target GUI payload readable", state_has(peer, has_gui_payload), "player.gui.screen text-box")

check("server: label state", has_label(server_dump), "s9-dump")
check("server: gui state", has_gui_payload(server_dump), "s9-dump")
check("save: label", bool(save_hits["label"]), save_hits["label"])
check("save: gui payload", bool(save_hits["gui"]), save_hits["gui"])
check("save: pod log line", bool(save_hits["pod_log"]), save_hits["pod_log"])
check("save: game.print line", bool(save_hits["chat"]), save_hits["chat"])
check("served map: label", bool(served_hits["label"]), served_hits["label"])
check("served map: gui payload", bool(served_hits["gui"]), served_hits["gui"])
check("served map: pod log line", bool(served_hits["pod_log"]), served_hits["pod_log"])
check("served map: game.print line", bool(served_hits["chat"]), served_hits["chat"])

# log() writes a diagnostic file, not game state. It runs on each peer because
# the command is replicated, but it must not be in the save; player-visible
# log lines use game.print and gui.data instead.
client_file_log = False
for log_name in ("client1.log", "client1-rejoin.log"):
    log_path = os.path.join(tmp, "evidence", log_name)
    if os.path.isfile(log_path):
        with open(log_path, encoding="utf-8", errors="replace") as handle:
            if FILELOG in handle.read():
                client_file_log = True
check("client: log() executed on peer", client_file_log, "client factorio log")
check("save: log() diagnostic is not game state", not save_hits["file_log"], "expected absent")

check("restart: label restored", has_label(restart_dump), "s9-dump after restart")
check("restart: gui payload restored", has_gui_payload(restart_dump), "s9-dump after restart")
if rejoined:
    check("rejoin: label visible", state_has("client1-write", has_label), "client snapshot")
    check("rejoin: gui payload readable", state_has("client1-write", has_gui_payload), "client snapshot")

if client2_joined:
    check("client2: label visible", state_has("client2-write", has_label), "client snapshot")
    check("client2: gui receipt", bool(receipts("client2-write", "gui_receipt")), "payload in RCON command")

passed = sum(1 for item in checks.values() if item["ok"])
failed = sum(1 for item in checks.values() if not item["ok"])
for name, item in checks.items():
    print(f"{'PASS' if item['ok'] else 'FAIL'} {name}: {item['detail']}")

summary = {
    "version": version,
    "client1_joined": client1_joined,
    "client2_attempted": client2_attempted,
    "client2_joined": client2_joined,
    "client_rejoined_after_save": rejoined,
    "save_level_members": save_members,
    "save_hits": save_hits,
    "served_map_hits": served_hits,
    "checks": checks,
    "passed": passed,
    "failed": failed,
}
print(json.dumps(summary, indent=2, sort_keys=True))
print(f"S9_SUMMARY passed={passed} failed={failed}")

# The spike's core evidence is per-peer receipt and save visibility. A missing
# second GUI is expected on this host and is recorded, not treated as failure.
required = [client1_joined, rejoined, all(item["ok"] for item in checks.values())]
sys.exit(0 if all(required) else 1)
PY
then
  echo "S9 RESULT: FAIL" >&2
  exit 1
fi

echo "S9 RESULT: PASS"