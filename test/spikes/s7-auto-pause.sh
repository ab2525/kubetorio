#!/usr/bin/env bash
# Throwaway spike S7 (KUB-29): does the headless server process RCON commands
# and apply their Lua effects while auto-paused with no players?
#
# It starts a disposable Factorio 2.0.77 server with auto_pause=true and no
# players, then checks:
#   - whether the simulation advances while idle, and what game.tick_paused says;
#   - whether RCON commands run, advance ticks, run on_tick, and mutate state;
#   - whether /kt-hello answers while auto-paused;
#   - whether those mutations survive a save and restart;
#   - the same mutations under an explicit game.tick_paused = true;
#   - a control run with auto_pause=false.
#
# Requires Go and a Factorio 2.0.77 binary. Set FACTORIO_BIN if it is not in a
# standard location. Everything is created under a temporary directory and
# removed on exit. Nothing is added to the bridge's production packages.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
RCON_PASSWORD="${S7_RCON_PASSWORD:-kubetorio-s7}"
if [[ -n "${S7_RCON_ADDR:-}" ]]; then
  RCON_ADDR="$S7_RCON_ADDR"
elif command -v python3 >/dev/null 2>&1; then
  RCON_ADDR="127.0.0.1:$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')"
else
  RCON_ADDR="127.0.0.1:27019"
fi
HOST="${RCON_ADDR%:*}"
PORT="${RCON_ADDR##*:}"
if command -v python3 >/dev/null 2>&1; then
  GAME_PORT="$(python3 -c 'import socket; s=socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')"
else
  GAME_PORT=34197
fi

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
  echo "Set FACTORIO_BIN to a Factorio 2.0.77 binary." >&2
  exit 1
fi

TMP="$(mktemp -d "${TMPDIR:-/tmp}/kubetorio-s7.XXXXXX")"
GO_TMP=""
SERVER_PID=""
cleanup() {
  if [[ -n "$SERVER_PID" ]]; then
    kill "$SERVER_PID" >/dev/null 2>&1 || true
    wait "$SERVER_PID" 2>/dev/null || true
  fi
  if [[ -n "$GO_TMP" ]]; then
    rm -rf "$GO_TMP"
  fi
  rm -rf "$TMP"
}
trap cleanup EXIT

mkdir -p "$TMP/mods/s7probe" "$TMP/saves" "$TMP/write-data"

cat > "$TMP/mods/s7probe/info.json" <<'EOF'
{
  "name": "s7probe",
  "version": "0.0.1",
  "title": "S7 auto-pause probe",
  "author": "kubetorio",
  "factorio_version": "2.0",
  "dependencies": ["base >= 2.0"]
}
EOF

cat > "$TMP/mods/mod-list.json" <<'EOF'
{
  "mods": [
    {"name": "base", "enabled": true},
    {"name": "s7probe", "enabled": true},
    {"name": "kubetorio", "enabled": true}
  ]
}
EOF

cat > "$TMP/mods/s7probe/data.lua" <<'EOF'
local chest = table.deepcopy(data.raw["container"]["wooden-chest"])
chest.name = "s7-chest"
chest.minable = nil
data:extend({chest})
EOF

cat > "$TMP/mods/s7probe/control.lua" <<'EOF'
storage.probe = storage.probe or {on_tick_count = 0, rcon_mutations = 0}

script.on_event(defines.events.on_tick, function(event)
  storage.probe.on_tick_count = storage.probe.on_tick_count + 1
  storage.probe.last_on_tick = event.tick
end)

local function reply(value)
  rcon.print(helpers.table_to_json(value))
end

local function snapshot(tag)
  return {
    tag = tag,
    tick = game.tick,
    ticks_played = game.ticks_played,
    tick_paused = game.tick_paused,
    ticks_to_run = game.ticks_to_run,
    speed = game.speed,
    connected = #game.connected_players,
    players = #game.players,
    on_tick_count = storage.probe.on_tick_count,
    last_on_tick = storage.probe.last_on_tick,
    mutations = storage.probe.rcon_mutations,
    marker = storage.probe.marker,
    chests = game.surfaces["nauvis"].count_entities_filtered{name = "s7-chest"},
  }
end

local function guarded(tag, fn)
  return function(event)
    if event.player_index ~= nil then
      return
    end
    local ok, out = pcall(fn, event)
    if ok then
      reply(out)
    else
      reply({tag = tag, probe_error = tostring(out)})
    end
  end
end

commands.add_command("s7-status", "Report pause and tick state", guarded("status", function(event)
  return snapshot(event.parameter)
end))

commands.add_command("s7-mutate", "Apply a Lua effect", guarded("mutate", function()
  storage.probe.rcon_mutations = storage.probe.rcon_mutations + 1
  storage.probe.marker = "m" .. storage.probe.rcon_mutations .. "@tick" .. game.tick
  local n = storage.probe.rcon_mutations
  local entity = game.surfaces["nauvis"].create_entity{
    name = "s7-chest",
    position = {n * 2, 0},
    force = "player",
    create_build_effect_smoke = false,
  }
  local out = snapshot("mutate")
  out.created = entity ~= nil
  return out
end))

commands.add_command("s7-set-paused", "Set game.tick_paused", guarded("set-paused", function(event)
  game.tick_paused = event.parameter == "true"
  return snapshot("set-paused")
end))
EOF

# The real mod is loaded too, so the probe can call /kt-hello.
cp -R "$ROOT/mod/kubetorio" "$TMP/mods/kubetorio"

cat > "$TMP/config.ini" <<EOF
[path]
read-data=__PATH__system-read-data__
write-data=$TMP/write-data

[general]
locale=en
EOF

write_settings() {
  local auto_pause="$1" path="$2"
  cat > "$path" <<EOF
{
  "name": "kubetorio-s7-probe",
  "description": "Throwaway S7 auto-pause probe",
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
  "auto_pause": $auto_pause,
  "auto_pause_when_players_connect": false,
  "only_admins_can_pause_the_game": true,
  "autosave_only_on_server": true,
  "non_blocking_saving": false
}
EOF
}

start_server() {
  local settings="$1" log="$2"
  "$FACTORIO_BIN" -c "$TMP/config.ini" \
    --start-server "$TMP/saves/s7.zip" \
    --mod-directory "$TMP/mods" \
    --server-settings "$settings" \
    --port "$GAME_PORT" \
    --rcon-bind "$RCON_ADDR" \
    --rcon-password "$RCON_PASSWORD" >"$log" 2>&1 &
  SERVER_PID=$!
  for _ in $(seq 1 60); do
    if ! kill -0 "$SERVER_PID" 2>/dev/null; then
      echo "Factorio exited before RCON was ready:" >&2
      tail -n 40 "$log" >&2
      exit 1
    fi
    if (echo > "/dev/tcp/$HOST/$PORT") >/dev/null 2>&1; then
      return
    fi
    sleep 1
  done
  echo "Timed out waiting for RCON on $RCON_ADDR:" >&2
  tail -n 40 "$log" >&2
  exit 1
}

stop_server() {
  if [[ -n "$SERVER_PID" ]]; then
    kill "$SERVER_PID" >/dev/null 2>&1 || true
    wait "$SERVER_PID" 2>/dev/null || true
    SERVER_PID=""
  fi
}

# The probe imports bridge/internal/rcon, so its temporary package must live
# under bridge/. It is deleted when the script exits.
GO_TMP="$(mktemp -d "$ROOT/bridge/s7tmp.XXXXXX")"
cat > "$GO_TMP/main.go" <<'EOF'
// Throwaway S7 probe. Generated by test/spikes/s7-auto-pause.sh and deleted
// when the script exits.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/rcon"
)

type result struct {
	Command   string          `json:"command"`
	ElapsedMS int64           `json:"elapsed_ms"`
	Response  json.RawMessage `json:"response,omitempty"`
	Raw       string          `json:"raw,omitempty"`
	Error     string          `json:"error,omitempty"`
}

func main() {
	addr, password := os.Args[1], os.Args[2]
	client, err := rcon.Dial(addr, password, rcon.Options{Timeout: 5 * time.Second})
	if err != nil {
		fmt.Println("DIAL ERROR:", err)
		os.Exit(1)
	}
	defer client.Close()
	for _, arg := range os.Args[3:] {
		if len(arg) > 1 && arg[0] == '@' {
			seconds, _ := strconv.Atoi(arg[1:])
			time.Sleep(time.Duration(seconds) * time.Second)
			continue
		}
		start := time.Now()
		raw, err := client.Execute(arg)
		res := result{Command: arg, ElapsedMS: time.Since(start).Milliseconds()}
		if err != nil {
			res.Error = err.Error()
		} else if json.Valid([]byte(raw)) {
			res.Response = json.RawMessage(raw)
		} else {
			res.Raw = raw
		}
		line, _ := json.Marshal(res)
		fmt.Println(string(line))
	}
}
EOF
(
  cd "$ROOT/bridge"
  CGO_ENABLED=0 go build -o "$TMP/rcon" "./$(basename "$GO_TMP")"
)

echo "Factorio: $("$FACTORIO_BIN" --version 2>&1 | head -n 1)"
echo "RCON:     $RCON_ADDR"
echo

"$FACTORIO_BIN" -c "$TMP/config.ini" \
  --create "$TMP/saves/s7.zip" \
  --mod-directory "$TMP/mods" >"$TMP/create.log" 2>&1

write_settings true "$TMP/settings-auto-pause.json"
write_settings false "$TMP/settings-no-auto-pause.json"

BURST=""
for _ in $(seq 1 20); do
  BURST="$BURST /s7-mutate"
done

echo "=== Phase 1: auto_pause=true, no players ==="
start_server "$TMP/settings-auto-pause.json" "$TMP/server-auto.log"
# shellcheck disable=SC2086
"$TMP/rcon" "$RCON_ADDR" "$RCON_PASSWORD" \
  '/s7-status boot' '@5' '/s7-status idle5s' \
  '/s7-mutate' '@1' '/s7-mutate' '@1' '/s7-mutate' \
  '/s7-status after-mutate' \
  '/kt-hello' '/s7-status after-hello' \
  $BURST '/s7-status after-burst' \
  '/s7-set-paused true' '/s7-mutate' '@2' '/s7-status explicit-pause' \
  '/s7-set-paused false' '@2' '/s7-status after-unpause' \
  '/server-save' | tee "$TMP/phase1.jsonl"
stop_server

echo
echo "=== Phase 1b: restart on the saved map, still auto_pause=true ==="
start_server "$TMP/settings-auto-pause.json" "$TMP/server-restart.log"
"$TMP/rcon" "$RCON_ADDR" "$RCON_PASSWORD" \
  '/s7-status after-restart' | tee "$TMP/phase1-restart.jsonl"
stop_server

echo
echo "=== Phase 2: auto_pause=false control, no players ==="
start_server "$TMP/settings-no-auto-pause.json" "$TMP/server-control.log"
"$TMP/rcon" "$RCON_ADDR" "$RCON_PASSWORD" \
  '/s7-status free-0' '@2' '/s7-status free-2s' | tee "$TMP/phase2.jsonl"
stop_server

echo
python3 - "$TMP" <<'PY'
import json
import sys
from pathlib import Path

tmp = Path(sys.argv[1])

def load(name):
    return [json.loads(line) for line in (tmp / name).read_text().splitlines() if line.strip()]

def response(row):
    return row.get("response") or {}

def by_tag(rows, tag):
    for row in rows:
        if response(row).get("tag") == tag:
            return response(row)
    raise AssertionError(f"missing status tag {tag}")

phase1 = load("phase1.jsonl")
restart = load("phase1-restart.jsonl")
phase2 = load("phase2.jsonl")

boot = by_tag(phase1, "boot")
idle = by_tag(phase1, "idle5s")
assert boot["connected"] == 0 and idle["connected"] == 0
assert idle["tick_paused"] is False
assert idle["tick"] - boot["tick"] == 1, (boot, idle)
assert idle["ticks_played"] - boot["ticks_played"] == 1, (boot, idle)

mutates = [response(r) for r in phase1 if r["command"] == "/s7-mutate"]
assert len(mutates) == 24, len(mutates)  # 3 + 20 burst + 1 explicit pause
first_three = mutates[:3]
for previous, current in zip([idle] + first_three, first_three):
    assert current["created"] is True
    assert current["tick"] - previous["tick"] == 1, (previous, current)
    assert current["on_tick_count"] - previous["on_tick_count"] == 1
assert first_three[-1]["chests"] == 3

hello = [response(r) for r in phase1 if r["command"] == "/kt-hello"]
assert hello and hello[0].get("protocol_version") == "1.0", hello

burst = mutates[3:23]
assert burst[-1]["tick"] - burst[0]["tick"] == 19
assert burst[-1]["chests"] - first_three[-1]["chests"] == 20
assert by_tag(phase1, "after-burst")["chests"] == 23

# Explicit tick_paused: RCON still runs and mutates, but tick/on_tick freeze.
set_paused = [response(r) for r in phase1 if r["command"] == "/s7-set-paused true"][0]
paused_mutate = mutates[23]
paused_status = by_tag(phase1, "explicit-pause")
assert set_paused["tick_paused"] is True
assert paused_mutate["created"] is True
assert paused_mutate["tick"] == set_paused["tick"]
assert paused_mutate["on_tick_count"] == set_paused["on_tick_count"]
assert paused_mutate["chests"] == 24
assert paused_status["tick"] == set_paused["tick"]
assert paused_status["on_tick_count"] == set_paused["on_tick_count"]
assert paused_status["ticks_played"] > paused_status["tick"]

resumed = by_tag(phase1, "after-unpause")
assert resumed["tick_paused"] is False
assert resumed["tick"] - paused_status["tick"] == 1, (paused_status, resumed)

# The mutations made while auto-paused are real game state.
after_restart = by_tag(restart, "after-restart")
assert after_restart["chests"] == 24, after_restart
assert after_restart["mutations"] == 24, after_restart
assert after_restart["marker"] == paused_mutate["marker"], after_restart

free0 = by_tag(phase2, "free-0")
free2 = by_tag(phase2, "free-2s")
assert free0["tick_paused"] is False and free2["tick_paused"] is False
free_delta = free2["tick"] - free0["tick"]
assert free_delta > 30, (free0, free2)

latencies = [r["elapsed_ms"] for r in phase1 if "elapsed_ms" in r]
print("RESULT: PASS")
print(f"  auto-paused idle: tick advanced {idle['tick'] - boot['tick']} in 5s (one RCON command)")
print(f"  auto-paused RCON: {len(mutates)} mutations applied, "
      f"{burst[-1]['tick'] - burst[0]['tick']} ticks for 20 commands")
print(f"  RCON latency ms: min={min(latencies)} avg={sum(latencies)/len(latencies):.1f} max={max(latencies)}")
print(f"  explicit tick_paused: effects applied, tick/on_tick frozen at {paused_status['tick']}")
print(f"  save/restart: {after_restart['chests']} chests and marker {after_restart['marker']} survived")
print(f"  auto_pause=false control: {free_delta} ticks in 2s with no players")
PY