#!/usr/bin/env bash
# Throwaway spike S4 (KUB-26): compare the two pod prototype candidates with
# 5,000 entities each on a headless Factorio 2.0.77 server.
#
#   (a) assembling machine with a void energy source and a hidden
#       ingredient-free fixed recipe, so the working animation runs natively;
#   (b) simple-entity-with-owner with five graphic variations.
#
# For each candidate the script places 5,000 entities, checks the engine state
# (working/crafting for (a), graphics variations for (b)), measures live UPS
# from game.tick over wall-clock time, saves the map, and measures maximum
# update throughput with --benchmark. It prints the numbers used in
# docs/spikes/S4-pod-prototype.md.
#
# Requires Go and a Factorio 2.0.77 binary. Set FACTORIO_BIN if it is not in a
# standard location. The script creates a temporary mod, save and user-data
# directory, starts a loopback-only headless server, runs the probe, benchmarks
# the saved maps, and removes everything it created.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
source "$ROOT/test/spikes/lib/factorio-native-lock.sh"
factorio_native_lock_acquire
factorio_native_require_idle "S4"
RCON_PASSWORD="${S4_RCON_PASSWORD:-kubetorio-s4}"
if [[ -n "${S4_RCON_ADDR:-}" ]]; then
  RCON_ADDR="$S4_RCON_ADDR"
elif command -v python3 >/dev/null 2>&1; then
  # Other spikes and the dev stack use 27015/27016; take a free port.
  RCON_ADDR="127.0.0.1:$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')"
else
  RCON_ADDR="127.0.0.1:27018"
fi
MEASURE_SECONDS="${S4_MEASURE_SECONDS:-30}"
BENCH_TICKS="${S4_BENCH_TICKS:-6000}"
BENCH_RUNS="${S4_BENCH_RUNS:-5}"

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

TMP="$(mktemp -d "${TMPDIR:-/tmp}/kubetorio-s4.XXXXXX")"
GO_TMP=""
SERVER_PID=""
cleanup() {
  factorio_native_stop_group "$SERVER_PID"
  if [[ -n "$GO_TMP" ]]; then
    rm -rf "$GO_TMP"
  fi
  factorio_native_lock_release
  rm -rf "$TMP"
}
trap cleanup EXIT

echo "Factorio: $("$FACTORIO_BIN" --version 2>&1 | head -n 1)"
echo "RCON:     $RCON_ADDR"
echo "Entities: 5000 per candidate; live sample ${MEASURE_SECONDS}s"

mkdir -p "$TMP/mods/s4probe" "$TMP/saves" "$TMP/write-data"

cat > "$TMP/mods/s4probe/info.json" <<'EOF'
{
  "name": "s4probe",
  "version": "0.0.1",
  "title": "S4 pod prototype probe",
  "author": "kubetorio",
  "factorio_version": "2.0",
  "dependencies": ["base >= 2.0"]
}
EOF

cat > "$TMP/mods/mod-list.json" <<'EOF'
{
  "mods": [
    {"name": "base", "enabled": true},
    {"name": "s4probe", "enabled": true}
  ]
}
EOF

cat > "$TMP/mods/s4probe/data.lua" <<'EOF'
-- Candidate (a): assembling machine that always crafts a hidden,
-- ingredient-free recipe from a void energy source.
local asm = table.deepcopy(data.raw["assembling-machine"]["assembling-machine-2"])
asm.name = "s4-pod-assembler"
asm.hidden = true
asm.minable = nil
asm.fixed_recipe = "s4-pod-recipe"
asm.crafting_categories = {"s4-pod"}
asm.crafting_speed = 1
asm.energy_source = {type = "void"}
asm.energy_usage = "100kW"
asm.module_slots = 0
asm.allowed_effects = {}
asm.next_upgrade = nil
asm.fast_replaceable_group = nil
asm.fluid_boxes = nil
asm.circuit_connector = nil
asm.circuit_wire_max_distance = nil

data:extend({
  {
    type = "recipe-category",
    name = "s4-pod",
  },
  {
    type = "recipe",
    name = "s4-pod-recipe",
    category = "s4-pod",
    enabled = true,
    hidden = true,
    icon = "__base__/graphics/icons/assembling-machine-2.png",
    energy_required = 1,
    ingredients = {},
    results = {},
  },
  asm,
})

-- Candidate (b): static simple-entity-with-owner with one variation per
-- state. Borrow the assembler body/shadow sprites and tint per state.
local simple = table.deepcopy(data.raw["simple-entity-with-owner"]["simple-entity-with-owner"])
simple.name = "s4-pod-simple"
simple.hidden = true
simple.minable = nil
simple.collision_box = {{-1.2, -1.2}, {1.2, 1.2}}
simple.selection_box = {{-1.5, -1.5}, {1.5, 1.5}}
simple.random_variation_on_create = false

local layers = data.raw["assembling-machine"]["assembling-machine-2"].graphics_set.animation.layers
local function still(layer, tint)
  return {
    filename = layer.filename,
    priority = layer.priority,
    width = layer.width,
    height = layer.height,
    shift = layer.shift,
    scale = layer.scale,
    tint = tint,
    draw_as_shadow = layer.draw_as_shadow,
  }
end
local function variant(tint)
  return {layers = {still(layers[1], tint), still(layers[2], nil)}}
end
simple.picture = nil
simple.pictures = {
  variant(nil),                    -- running
  variant({1, 0.85, 0.2}),         -- pending
  variant({1, 0.35, 0.35}),        -- error
  variant({0.35, 0.7, 0.35}),      -- succeeded
  variant({0.45, 0.25, 0.25}),     -- failed
}
data:extend({simple})
EOF

cat > "$TMP/mods/s4probe/control.lua" <<'EOF'
local NAMES = {assembler = "s4-pod-assembler", simple = "s4-pod-simple"}
local GRID_W = 100
local SPACING = 4
local VARIATIONS = 5

local function reply(value)
  rcon.print(helpers.table_to_json(value))
end

local function prepare()
  local surface = game.surfaces["nauvis"]
  surface.request_to_generate_chunks({0, 0}, 12)
  surface.force_generate_chunk_requests()
end

commands.add_command("s4-prepare", "Generate the probe area", function(event)
  if event.player_index ~= nil then
    return
  end
  prepare()
  reply({prepared = true})
end)

commands.add_command("s4-tick", "Return the current tick", function(event)
  if event.player_index ~= nil then
    return
  end
  reply({tick = game.tick, ticks_played = game.ticks_played})
end)

commands.add_command("s4-place", "Place S4 candidate entities", function(event)
  if event.player_index ~= nil then
    return
  end
  local variant, count = event.parameter:match("^(%S+)%s+(%d+)$")
  count = tonumber(count)
  local name = NAMES[variant]
  if not name or not count then
    reply({error = "usage: /s4-place assembler|simple COUNT"})
    return
  end
  prepare()
  local surface = game.surfaces["nauvis"]
  local created = 0
  for i = 0, count - 1 do
    local x = (i % GRID_W) * SPACING - (GRID_W * SPACING) / 2
    local y = math.floor(i / GRID_W) * SPACING - 100
    local entity = surface.create_entity{
      name = name,
      position = {x, y},
      force = "player",
      create_build_effect_smoke = false,
    }
    if entity then
      created = created + 1
      if variant == "simple" then
        entity.graphics_variation = (i % VARIATIONS) + 1
      end
    end
  end
  reply({variant = variant, requested = count, created = created})
end)

commands.add_command("s4-stats", "Report S4 candidate state", function(event)
  if event.player_index ~= nil then
    return
  end
  local surface = game.surfaces["nauvis"]
  local out = {tick = game.tick, counts = {}}
  for variant, name in pairs(NAMES) do
    out.counts[variant] = surface.count_entities_filtered{name = name}
  end

  local status_counts = {}
  local working, crafting, progress = 0, 0, 0
  for _, entity in pairs(surface.find_entities_filtered{name = NAMES.assembler}) do
    local status = tostring(entity.status)
    status_counts[status] = (status_counts[status] or 0) + 1
    if entity.status == defines.entity_status.working then
      working = working + 1
    end
    if entity.is_crafting() then
      crafting = crafting + 1
    end
    progress = progress + entity.crafting_progress
  end
  out.assembler = {
    status = status_counts,
    working = working,
    crafting = crafting,
    progress_sum = progress,
  }

  local variations = {}
  for _, entity in pairs(surface.find_entities_filtered{name = NAMES.simple}) do
    local variation = tostring(entity.graphics_variation)
    variations[variation] = (variations[variation] or 0) + 1
  end
  out.simple = {variations = variations}
  reply(out)
end)

commands.add_command("s4-set-active", "Enable or disable S4 assemblers", function(event)
  if event.player_index ~= nil then
    return
  end
  local enabled = event.parameter == "true"
  local surface = game.surfaces["nauvis"]
  local changed = 0
  for _, entity in pairs(surface.find_entities_filtered{name = NAMES.assembler}) do
    entity.disabled_by_script = not enabled
    changed = changed + 1
  end
  reply({enabled = enabled, changed = changed})
end)

commands.add_command("s4-clear", "Destroy S4 candidate entities", function(event)
  if event.player_index ~= nil then
    return
  end
  local surface = game.surfaces["nauvis"]
  local destroyed = 0
  for _, name in pairs(NAMES) do
    for _, entity in pairs(surface.find_entities_filtered{name = name}) do
      entity.destroy()
      destroyed = destroyed + 1
    end
  end
  reply({destroyed = destroyed})
end)
EOF

cat > "$TMP/config.ini" <<EOF
[path]
read-data=__PATH__system-read-data__
write-data=$TMP/write-data

[general]
locale=en
EOF

cat > "$TMP/server-settings.json" <<'EOF'
{
  "name": "kubetorio-s4-probe",
  "description": "Throwaway S4 pod prototype probe",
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

"$FACTORIO_BIN" -c "$TMP/config.ini" \
  --create "$TMP/saves/s4.zip" \
  --mod-directory "$TMP/mods" >"$TMP/create.log" 2>&1

set -m
"$FACTORIO_BIN" -c "$TMP/config.ini" \
  --start-server "$TMP/saves/s4.zip" \
  --mod-directory "$TMP/mods" \
  --server-settings "$TMP/server-settings.json" \
  --rcon-bind "$RCON_ADDR" \
  --rcon-password "$RCON_PASSWORD" >"$TMP/server.log" 2>&1 &
SERVER_PID=$!
set +m

HOST="${RCON_ADDR%:*}"
PORT="${RCON_ADDR##*:}"
ready=false
for _ in $(seq 1 60); do
  if ! kill -0 "$SERVER_PID" 2>/dev/null; then
    echo "Factorio exited before RCON was ready:" >&2
    tail -n 40 "$TMP/server.log" >&2
    exit 1
  fi
  if (echo > "/dev/tcp/$HOST/$PORT") >/dev/null 2>&1; then
    ready=true
    break
  fi
  sleep 1
done
if [[ "$ready" != true ]]; then
  echo "Timed out waiting for RCON on $RCON_ADDR:" >&2
  tail -n 40 "$TMP/server.log" >&2
  exit 1
fi

# The probe imports bridge/internal/rcon, so its temporary package must live
# under bridge/. Nothing here is part of the bridge build after cleanup.
GO_TMP="$(mktemp -d "$ROOT/bridge/s4tmp.XXXXXX")"
cat > "$GO_TMP/main.go" <<'EOF'
// Throwaway S4 probe. It is generated by test/spikes/s4-pod-prototype.sh and
// deleted when the script exits.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/rcon"
)

const count = 5000

type tickReply struct {
	Tick        int `json:"tick"`
	TicksPlayed int `json:"ticks_played"`
}

type placeReply struct {
	Variant   string `json:"variant"`
	Requested int    `json:"requested"`
	Created   int    `json:"created"`
	Error     string `json:"error"`
}

type statsReply struct {
	Tick   int            `json:"tick"`
	Counts map[string]int `json:"counts"`
	Assembler struct {
		Status      map[string]int `json:"status"`
		Working     int            `json:"working"`
		Crafting    int            `json:"crafting"`
		ProgressSum float64       `json:"progress_sum"`
	} `json:"assembler"`
	Simple struct {
		Variations map[string]int `json:"variations"`
	} `json:"simple"`
}

type result struct {
	Mode       string
	UPS        float64
	Ticks      int
	Seconds    float64
	Placed     int
	Working    int
	Crafting   int
	Progress   float64
	Variations map[string]int
	FreezeOK   bool
}

func main() {
	addr := os.Getenv("S4_RCON_ADDR")
	password := os.Getenv("S4_RCON_PASSWORD")
	saveDir := os.Getenv("S4_SAVE_DIR")
	measureSeconds := 30 * time.Second
	if raw := os.Getenv("S4_MEASURE_SECONDS"); raw != "" {
		if seconds, err := strconv.Atoi(raw); err == nil && seconds > 0 {
			measureSeconds = time.Duration(seconds) * time.Second
		}
	}

	var client *rcon.Client
	var err error
	deadline := time.Now().Add(60 * time.Second)
	for {
		client, err = rcon.Dial(addr, password, rcon.Options{Timeout: 60 * time.Second})
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			fmt.Println("RCON dial:", err)
			os.Exit(1)
		}
		time.Sleep(500 * time.Millisecond)
	}
	defer client.Close()

	exec := func(command string) string {
		out, err := client.Execute(command)
		if err != nil {
			fmt.Printf("%s: %v\n", command, err)
			os.Exit(1)
		}
		return out
	}
	clear := func() {
		var reply map[string]int
		if err := json.Unmarshal([]byte(exec("/s4-clear")), &reply); err != nil {
			fmt.Println("s4-clear:", err)
			os.Exit(1)
		}
	}
	prepare := func() {
		var reply map[string]bool
		if err := json.Unmarshal([]byte(exec("/s4-prepare")), &reply); err != nil || !reply["prepared"] {
			fmt.Println("s4-prepare failed:", reply, err)
			os.Exit(1)
		}
	}
	stats := func() statsReply {
		var reply statsReply
		if err := json.Unmarshal([]byte(exec("/s4-stats")), &reply); err != nil {
			fmt.Println("s4-stats:", err)
			os.Exit(1)
		}
		return reply
	}
	tick := func() tickReply {
		var reply tickReply
		if err := json.Unmarshal([]byte(exec("/s4-tick")), &reply); err != nil {
			fmt.Println("s4-tick:", err)
			os.Exit(1)
		}
		return reply
	}
	save := func(mode string) {
		path := saveDir + "/s4.zip"
		before, _ := os.Stat(path)
		exec("/server-save")

		// /server-save returns before the write finishes. Wait for the file to
		// be replaced and its size to stay stable before copying it.
		deadline := time.Now().Add(60 * time.Second)
		var lastSize int64 = -1
		stable := 0
		for time.Now().Before(deadline) {
			time.Sleep(200 * time.Millisecond)
			info, err := os.Stat(path)
			if err != nil {
				continue
			}
			if before != nil && info.ModTime().Equal(before.ModTime()) {
				continue
			}
			if info.Size() == lastSize {
				stable++
			} else {
				stable = 0
				lastSize = info.Size()
			}
			if stable >= 3 {
				break
			}
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			fmt.Println("read save:", err)
			os.Exit(1)
		}
		if err := os.WriteFile(saveDir+"/"+mode+".zip", raw, 0o644); err != nil {
			fmt.Println("copy save:", err)
			os.Exit(1)
		}
	}

	modes := []struct {
		name    string
		variant string
	}{
		{name: "empty"},
		{name: "simple", variant: "simple"},
		{name: "assembler", variant: "assembler"},
	}

	for _, mode := range modes {
		clear()
		prepare()
		placed := 0
		if mode.variant != "" {
			var reply placeReply
			if err := json.Unmarshal([]byte(exec(fmt.Sprintf("/s4-place %s %d", mode.variant, count))), &reply); err != nil {
				fmt.Println("s4-place:", err)
				os.Exit(1)
			}
			if reply.Error != "" || reply.Created != count {
				fmt.Printf("placement failed: %+v\n", reply)
				os.Exit(1)
			}
			placed = reply.Created
		}

		time.Sleep(3 * time.Second)
		before := stats()
		t0Reply := tick()
		start := time.Now()
		time.Sleep(measureSeconds)
		t1Reply := tick()
		elapsed := time.Since(start).Seconds()
		after := stats()

		res := result{
			Mode:       mode.name,
			UPS:        float64(t1Reply.Tick-t0Reply.Tick) / elapsed,
			Ticks:      t1Reply.Tick - t0Reply.Tick,
			Seconds:    elapsed,
			Placed:     placed,
			Working:    before.Assembler.Working,
			Crafting:   before.Assembler.Crafting,
			Progress:   after.Assembler.ProgressSum - before.Assembler.ProgressSum,
			Variations: before.Simple.Variations,
		}

		switch mode.variant {
		case "assembler":
			if before.Counts["assembler"] != count || before.Assembler.Working != count || before.Assembler.Crafting != count {
				fmt.Printf("assembler is not natively crafting: %+v\n", before)
				os.Exit(1)
			}
			if before.Assembler.ProgressSum == after.Assembler.ProgressSum {
				fmt.Println("assembler crafting_progress did not advance")
				os.Exit(1)
			}

			// Non-running pod states need the native animation to stop.
			exec("/s4-set-active false")
			time.Sleep(time.Second)
			frozenBefore := stats()
			time.Sleep(time.Second)
			frozenAfter := stats()
			if frozenBefore.Assembler.Working != 0 || frozenBefore.Assembler.ProgressSum != frozenAfter.Assembler.ProgressSum {
				fmt.Printf("disabled assemblers still animate: before=%+v after=%+v\n", frozenBefore.Assembler, frozenAfter.Assembler)
				os.Exit(1)
			}
			res.FreezeOK = true
			exec("/s4-set-active true")
		case "simple":
			if before.Counts["simple"] != count {
				fmt.Printf("simple entity count = %d, want %d\n", before.Counts["simple"], count)
				os.Exit(1)
			}
			total := 0
			for _, n := range before.Simple.Variations {
				total += n
			}
			if total != count || len(before.Simple.Variations) != 5 {
				fmt.Printf("simple graphics variations = %+v, want 5 variations across %d\n", before.Simple.Variations, count)
				os.Exit(1)
			}
		}

		save(mode.name)
		fmt.Printf("S4_RESULT mode=%s ups=%.2f ticks=%d seconds=%.2f placed=%d working=%d crafting=%d progress_delta=%.3f freeze_ok=%v variations=%v\n",
			res.Mode, res.UPS, res.Ticks, res.Seconds, res.Placed, res.Working, res.Crafting, res.Progress, res.FreezeOK, res.Variations)
	}
}
EOF

RUN_FLAGS=()
if [[ "$(uname -s)" == "Darwin" ]]; then
  # Go 1.21's linker output needs external linking on macOS 25; -s -w keeps
  # the temporary binary loadable. Linux uses the default go run path.
  RUN_FLAGS+=("-ldflags=-linkmode=external -s -w")
fi
(
  cd "$ROOT/bridge"
  S4_RCON_ADDR="$RCON_ADDR" S4_RCON_PASSWORD="$RCON_PASSWORD" \
    S4_SAVE_DIR="$TMP/saves" S4_MEASURE_SECONDS="$MEASURE_SECONDS" \
    go run "${RUN_FLAGS[@]}" "./$(basename "$GO_TMP")"
)

factorio_native_stop_group "$SERVER_PID"
SERVER_PID=""

run_benchmark() {
  local mode="$1"
  local output times runs_csv median max_ups
  output="$("$FACTORIO_BIN" -c "$TMP/config.ini" \
    --benchmark "$TMP/saves/$mode.zip" \
    --benchmark-ticks "$BENCH_TICKS" \
    --benchmark-runs "$BENCH_RUNS" \
    --benchmark-sanitize \
    --mod-directory "$TMP/mods" 2>&1)"
  times="$(printf '%s\n' "$output" | awk '/Performed [0-9]+ updates in/ {print $(NF-1)}')"
  if [[ -z "$times" ]]; then
    echo "benchmark $mode produced no timings:" >&2
    printf '%s\n' "$output" >&2
    exit 1
  fi
  runs_csv="$(printf '%s\n' "$times" | tr '\n' ',' | sed 's/,$//')"
  median="$(printf '%s\n' "$times" | sort -n | awk '{a[NR]=$1} END {
    if (NR % 2) print a[(NR + 1) / 2]
    else printf "%.3f", (a[NR/2] + a[NR/2 + 1]) / 2
  }')"
  max_ups="$(awk -v ticks="$BENCH_TICKS" -v ms="$median" 'BEGIN {printf "%.0f", ticks * 1000 / ms}')"
  printf 'S4_BENCH mode=%s runs_ms=%s median_ms=%s max_ups=%s\n' \
    "$mode" "$runs_csv" "$median" "$max_ups"
}

run_benchmark empty
run_benchmark assembler
run_benchmark simple

echo "S4_RESULT benchmark complete"