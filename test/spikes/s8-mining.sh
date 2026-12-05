#!/usr/bin/env bash
# Throwaway spike S8 (KUB-30): verify mined-entity events and same-tick
# replacement for kt-* prototypes with no mining result on Factorio 2.0.77.
#
# The probe creates a temporary s8probe mod, starts a loopback headless
# server, connects a local 2.0.77 client with --mp-connect, and runs the test
# suite over RCON. A client is needed because player.mine_entity requires a
# player character and a 2.0.77 headless server has no players; 2.0.77 also
# has no --test-scenario (the 2.1 headless-with-a-player flag). The server is
# still headless and every assertion runs server-side over RCON.
#
# It checks, for kt-* prototypes with minable = {mining_time = ...} and no
# result:
#   - on_player_mined_entity fires, its buffer is empty, and
#     on_player_mined_item does not fire;
#   - on_entity_died fires with empty loot;
#   - on_marked_for_deconstruction fires;
#   - a "terminating" placeholder can be created at the same position in the
#     same tick from each handler;
#   - minable = nil can neither be mined nor marked for deconstruction, so it
#     is not a valid kt-* prototype setting.
#
# Requires Go, python3 (for free ports) and a Factorio 2.0.77 client binary
# with --mp-connect. Set FACTORIO_BIN if it is not in a standard location.
#
#   FACTORIO_BIN=/path/to/factorio test/spikes/s8-mining.sh
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
source "$ROOT/test/spikes/lib/factorio-native-lock.sh"
factorio_native_lock_acquire

RCON_PASSWORD="${S8_RCON_PASSWORD:-kubetorio-s8}"
if command -v python3 >/dev/null 2>&1; then
  GAME_PORT="${S8_GAME_PORT:-$(python3 -c 'import socket; s=socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')}"
  RCON_PORT="${S8_RCON_PORT:-$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')}"
else
  GAME_PORT="${S8_GAME_PORT:-34201}"
  RCON_PORT="${S8_RCON_PORT:-27021}"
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
  echo "Set FACTORIO_BIN to a Factorio 2.0.77 client binary." >&2
  exit 1
fi
factorio_native_require_idle "S8"
if ! "$FACTORIO_BIN" --help 2>&1 | grep -q -- '--mp-connect'; then
  echo "FACTORIO_BIN must be a client build with --mp-connect (the headless server binary is not enough)." >&2
  exit 1
fi

TMP="$(mktemp -d "${TMPDIR:-/tmp}/kubetorio-s8.XXXXXX")"
SERVER_PID=""
CLIENT_PID=""
GO_TMP=""
cleanup() {
  factorio_native_stop_group "$CLIENT_PID"
  factorio_native_stop_group "$SERVER_PID"
  if [[ -n "$GO_TMP" ]]; then
    rm -rf "$GO_TMP"
  fi
  factorio_native_lock_release
  rm -rf "$TMP"
}
trap cleanup EXIT

VERSION="$("$FACTORIO_BIN" --version 2>&1 | head -n 1)"
echo "Factorio: $VERSION"
if [[ "$VERSION" != *"2.0.77"* ]]; then
  echo "warning: this spike was verified on 2.0.77" >&2
fi
echo "Game:     127.0.0.1:$GAME_PORT"
echo "RCON:     $RCON_ADDR"

mkdir -p "$TMP/mods/s8probe" "$TMP/server-write" "$TMP/client-write"
printf '427520\n' > "$TMP/steam_appid.txt"

cat > "$TMP/mods/s8probe/info.json" <<'EOF'
{
  "name": "s8probe",
  "version": "0.0.1",
  "title": "S8 mining event probe",
  "author": "kubetorio",
  "factorio_version": "2.0",
  "dependencies": ["base >= 2.0"]
}
EOF

cat > "$TMP/mods/mod-list.json" <<'EOF'
{
  "mods": [
    {"name": "base", "enabled": true},
    {"name": "s8probe", "enabled": true}
  ]
}
EOF

cat > "$TMP/mods/s8probe/data.lua" <<'LUA'
local function probe(name, minable)
  local e = table.deepcopy(data.raw["assembling-machine"]["assembling-machine-2"])
  e.name = name
  e.hidden = true
  e.minable = minable
  e.fixed_recipe = nil
  e.crafting_categories = {"crafting"}
  e.energy_source = {type = "void"}
  e.energy_usage = "1kW"
  e.module_slots = 0
  e.allowed_effects = {}
  e.next_upgrade = nil
  e.fast_replaceable_group = nil
  e.fluid_boxes = nil
  e.circuit_connector = nil
  e.circuit_wire_max_distance = nil
  return e
end

data:extend({
  probe("kt-probe-noresult", {mining_time = 0.5}),
  probe("kt-probe-emptyresults", {mining_time = 0.5, results = {}}),
  probe("kt-probe-nil", nil),
  probe("kt-probe-result", {mining_time = 0.5, result = "iron-plate", count = 1}),
  probe("kt-probe-terminating", nil),
})
LUA

cat > "$TMP/mods/s8probe/control.lua" <<'LUA'
local SURFACE = nil
local player = nil
local trace = {}
local checks = {}
local mining_replace = "none"
local death_replace = "none"
local mark_replace = "none"

local function inv_contents(inv)
  if not inv then return "<nil>" end
  local t = {}
  for i = 1, #inv do
    local s = inv[i]
    if s.valid_for_read then t[#t+1] = s.name .. "x" .. s.count end
  end
  return table.concat(t, ",")
end

local function add(kind, t)
  t.kind = kind
  t.tick = game.tick
  trace[#trace+1] = t
end

local function check(name, ok, detail)
  checks[#checks+1] = {name=name, ok=ok and true or false, detail=detail}
end

local function create_placeholder_at(pos, force)
  return SURFACE.create_entity{
    name = "kt-probe-terminating",
    position = pos,
    force = force,
    create_build_effect_smoke = false,
  }
end

local function safe(fn)
  return function(e)
    local ok, err = pcall(fn, e)
    if not ok then add("handler_error", {error = tostring(err)}) end
  end
end

script.on_event(defines.events.on_player_mined_entity, safe(function(e)
  local ent = e.entity
  local pos = {ent.position.x, ent.position.y}
  local force = ent.force
  local rec = {
    entity = ent.name,
    valid = ent.valid,
    pos = pos,
    player_index = e.player_index,
    buffer_empty = e.buffer.is_empty(),
    buffer = inv_contents(e.buffer),
    replace_mode = mining_replace,
  }
  if mining_replace == "create" then
    local ph = create_placeholder_at(pos, force)
    rec.direct_create_ok = ph ~= nil
    rec.direct_placeholder_valid = ph ~= nil and ph.valid
  elseif mining_replace == "destroy_create" then
    rec.destroy_ok = ent.destroy()
    local ph = create_placeholder_at(pos, force)
    rec.direct_create_ok = ph ~= nil
    rec.direct_placeholder_valid = ph ~= nil and ph.valid
  end
  add("on_player_mined_entity", rec)
end))

script.on_event(defines.events.on_player_mined_item, safe(function(e)
  add("on_player_mined_item", {item = e.item_stack.name, count = e.item_stack.count, player_index = e.player_index})
end))

script.on_event(defines.events.on_entity_died, safe(function(e)
  local ent = e.entity
  local pos = {ent.position.x, ent.position.y}
  local force = ent.force
  local rec = {
    entity = ent.name,
    valid = ent.valid,
    pos = pos,
    loot = inv_contents(e.loot),
    cause = e.cause and e.cause.name or nil,
    force = e.force and e.force.name or nil,
    replace_mode = death_replace,
  }
  if death_replace == "create" then
    local ph = create_placeholder_at(pos, force)
    rec.direct_create_ok = ph ~= nil
    rec.direct_placeholder_valid = ph ~= nil and ph.valid
  elseif death_replace == "destroy_create" then
    rec.destroy_ok = ent.destroy()
    local ph = create_placeholder_at(pos, force)
    rec.direct_create_ok = ph ~= nil
    rec.direct_placeholder_valid = ph ~= nil and ph.valid
  end
  add("on_entity_died", rec)
end))

script.on_event(defines.events.on_marked_for_deconstruction, safe(function(e)
  local ent = e.entity
  local pos = {ent.position.x, ent.position.y}
  local force = ent.force
  local rec = {
    entity = ent.name,
    valid = ent.valid,
    pos = pos,
    player_index = e.player_index,
    replace_mode = mark_replace,
  }
  if mark_replace == "create" then
    local ph = create_placeholder_at(pos, force)
    rec.direct_create_ok = ph ~= nil
    rec.direct_placeholder_valid = ph ~= nil and ph.valid
  elseif mark_replace == "destroy_create" then
    rec.destroy_ok = ent.destroy()
    local ph = create_placeholder_at(pos, force)
    rec.direct_create_ok = ph ~= nil
    rec.direct_placeholder_valid = ph ~= nil and ph.valid
  end
  add("on_marked_for_deconstruction", rec)
end))

script.on_event(defines.events.on_cancelled_deconstruction, safe(function(e)
  add("on_cancelled_deconstruction", {entity = e.entity.name, valid = e.entity.valid, player_index = e.player_index})
end))

script.on_event(defines.events.script_raised_destroy, safe(function(e)
  add("script_raised_destroy", {entity = e.entity.name, valid = e.entity.valid})
end))

local function trace_since(i, kind)
  local out = {}
  for j = i + 1, #trace do
    if not kind or trace[j].kind == kind then out[#out+1] = trace[j] end
  end
  return out
end

local function place(name, x)
  local ent = SURFACE.create_entity{
    name = name,
    position = {x, 0},
    force = "player",
    create_build_effect_smoke = false,
  }
  assert(ent, "failed to place " .. name)
  ent.disabled_by_script = true
  player.teleport({x - 3, 0})
  return ent
end

local function ground_items()
  return SURFACE.count_entities_filtered{name = "item-on-ground", area = {{0, -10}, {200, 10}}}
end

local function placeholders(x)
  return SURFACE.count_entities_filtered{name = "kt-probe-terminating", position = {x, 0}}
end

local tests = {}
local function test(name, fn) tests[#tests+1] = {name=name, fn=fn} end

test("noresult_mine", function()
  local before = #trace
  local iron_before = player.get_main_inventory().get_item_count("iron-plate")
  local ground_before = ground_items()
  local ent = place("kt-probe-noresult", 10)
  local tick_before = game.tick
  local ok = player.mine_entity(ent)
  local mined = trace_since(before, "on_player_mined_entity")
  local items = trace_since(before, "on_player_mined_item")
  check("mine_entity returns true", ok == true, tostring(ok))
  check("entity destroyed", ent.valid == false, tostring(ent.valid))
  check("on_player_mined_entity fired once", #mined == 1, "count="..#mined)
  if #mined == 1 then
    local r = mined[1]
    check("event name is kt-probe-noresult", r.entity == "kt-probe-noresult", r.entity)
    check("event player_index", r.player_index == player.index, tostring(r.player_index))
    check("event buffer empty", r.buffer_empty == true and r.buffer == "", tostring(r.buffer_empty).." "..r.buffer)
    check("event entity valid during handler", r.valid == true, tostring(r.valid))
    check("event same tick", r.tick == tick_before, tostring(r.tick).." vs "..tostring(tick_before))
  end
  check("no on_player_mined_item", #items == 0, "count="..#items)
  check("no item in player inventory", player.get_main_inventory().get_item_count("iron-plate") == iron_before, tostring(player.get_main_inventory().get_item_count("iron-plate")))
  check("no item on ground", ground_items() == ground_before, tostring(ground_items()))
end)

test("emptyresults_mine", function()
  local before = #trace
  local ent = place("kt-probe-emptyresults", 20)
  local ok = player.mine_entity(ent)
  local mined = trace_since(before, "on_player_mined_entity")
  local items = trace_since(before, "on_player_mined_item")
  check("empty results mine returns true", ok == true, tostring(ok))
  check("empty results mined event fired", #mined == 1, "count="..#mined)
  if #mined == 1 then
    check("empty results buffer empty", mined[1].buffer_empty == true and mined[1].buffer == "", tostring(mined[1].buffer_empty).." "..mined[1].buffer)
  end
  check("empty results no mined_item", #items == 0, "count="..#items)
end)

test("noresult_mine_replace_create", function()
  local before = #trace
  local ent = place("kt-probe-noresult", 30)
  mining_replace = "create"
  local tick_before = game.tick
  local ok = player.mine_entity(ent)
  mining_replace = "none"
  local mined = trace_since(before, "on_player_mined_entity")
  check("mine_entity returns true", ok == true, tostring(ok))
  check("event fired", #mined == 1, "count="..#mined)
  if #mined == 1 then
    check("direct create succeeds while mined entity exists", mined[1].direct_create_ok == true, tostring(mined[1].direct_create_ok))
  end
  check("placeholder exists after mining", placeholders(30) == 1, tostring(placeholders(30)))
  check("same tick", game.tick == tick_before, tostring(game.tick))
end)

test("noresult_mine_replace_destroy_create", function()
  local before = #trace
  local ent = place("kt-probe-noresult", 50)
  mining_replace = "destroy_create"
  local tick_before = game.tick
  local ok = player.mine_entity(ent)
  mining_replace = "none"
  local mined = trace_since(before, "on_player_mined_entity")
  check("mine_entity returns true", ok == true, tostring(ok))
  check("event fired", #mined == 1, "count="..#mined)
  if #mined == 1 then
    local r = mined[1]
    check("destroy in handler succeeds", r.destroy_ok == true, tostring(r.destroy_ok))
    check("create after destroy succeeds", r.direct_create_ok == true, tostring(r.direct_create_ok))
    check("placeholder valid in handler", r.direct_placeholder_valid == true, tostring(r.direct_placeholder_valid))
  end
  check("placeholder exists after mining", placeholders(50) == 1, tostring(placeholders(50)))
  check("mined entity invalid", ent.valid == false, tostring(ent.valid))
  check("same tick", game.tick == tick_before, tostring(game.tick))
end)

test("nil_mine_and_mark", function()
  local before = #trace
  local ent = place("kt-probe-nil", 70)
  local ok = player.mine_entity(ent)
  local mined = trace_since(before, "on_player_mined_entity")
  check("minable=nil cannot be mined", ok == false, tostring(ok))
  check("minable=nil still valid after mine attempt", ent.valid == true, tostring(ent.valid))
  check("minable=nil no mined event", #mined == 0, "count="..#mined)
  local force_ok = player.mine_entity(ent, true)
  local force_mined = trace_since(before, "on_player_mined_entity")
  check("minable=nil force mine returns false", force_ok == false, tostring(force_ok))
  check("minable=nil force mine no event", #force_mined == 0, "count="..#force_mined)
  local marked = ent.order_deconstruction("player", player)
  local marks = trace_since(before, "on_marked_for_deconstruction")
  check("minable=nil order_deconstruction returns false", marked == false, tostring(marked))
  check("minable=nil not marked", ent.valid and ent.to_be_deconstructed() == false, tostring(ent.valid and ent.to_be_deconstructed()))
  check("minable=nil mark event not fired", #marks == 0, "count="..#marks)
end)

test("noresult_mark_only", function()
  local before = #trace
  local ent = place("kt-probe-noresult", 80)
  local marked = ent.order_deconstruction("player", player)
  local marks = trace_since(before, "on_marked_for_deconstruction")
  check("no-result order_deconstruction returns true", marked == true, tostring(marked))
  check("no-result to_be_deconstructed", ent.valid and ent.to_be_deconstructed() == true, tostring(ent.valid and ent.to_be_deconstructed()))
  check("no-result mark event fired", #marks == 1, "count="..#marks)
  if #marks == 1 then
    check("no-result mark event player_index", marks[1].player_index == player.index, tostring(marks[1].player_index))
    check("no-result mark event same tick", marks[1].tick == game.tick, tostring(marks[1].tick))
  end
  ent.cancel_deconstruction("player")
end)

test("noresult_mark_replace_create", function()
  local before = #trace
  local ent = place("kt-probe-noresult", 85)
  mark_replace = "create"
  local marked = ent.order_deconstruction("player", player)
  mark_replace = "none"
  local marks = trace_since(before, "on_marked_for_deconstruction")
  check("mark order returns true", marked == true, tostring(marked))
  check("mark event fired", #marks == 1, "count="..#marks)
  if #marks == 1 then
    check("direct create in mark handler", marks[1].direct_create_ok == true, tostring(marks[1].direct_create_ok))
  end
  check("placeholder coexists with marked entity", placeholders(85) == 1, tostring(placeholders(85)))
  check("marked original still valid", ent.valid == true, tostring(ent.valid))
  if ent.valid then ent.destroy() end
end)

test("noresult_mark_replace", function()
  local before = #trace
  local ent = place("kt-probe-noresult", 90)
  mark_replace = "destroy_create"
  local tick_before = game.tick
  local marked = ent.order_deconstruction("player", player)
  mark_replace = "none"
  local marks = trace_since(before, "on_marked_for_deconstruction")
  check("order_deconstruction return", marked == true, tostring(marked))
  check("mark event fired", #marks == 1, "count="..#marks)
  if #marks == 1 then
    local r = marks[1]
    check("destroy in mark handler", r.destroy_ok == true, tostring(r.destroy_ok))
    check("create in mark handler", r.direct_create_ok == true, tostring(r.direct_create_ok))
  end
  check("placeholder exists same tick", placeholders(90) == 1, tostring(placeholders(90)))
  check("original invalid", ent.valid == false, tostring(ent.valid))
  check("same tick", game.tick == tick_before, tostring(game.tick))
end)

test("noresult_die_replace_create", function()
  local before = #trace
  local ent = place("kt-probe-noresult", 100)
  death_replace = "create"
  local ok = ent.die("player")
  death_replace = "none"
  local died = trace_since(before, "on_entity_died")
  check("die returns true", ok == true, tostring(ok))
  check("death event fired", #died == 1, "count="..#died)
  if #died == 1 then
    check("direct create in death handler", died[1].direct_create_ok == true, tostring(died[1].direct_create_ok))
    check("death loot empty", died[1].loot == "", died[1].loot)
  end
  check("placeholder exists after death", placeholders(100) == 1, tostring(placeholders(100)))
end)

test("noresult_die_replace", function()
  local before = #trace
  local ent = place("kt-probe-noresult", 110)
  death_replace = "destroy_create"
  local tick_before = game.tick
  local ok = ent.die("player")
  death_replace = "none"
  local died = trace_since(before, "on_entity_died")
  local mined = trace_since(before, "on_player_mined_entity")
  check("die returns true", ok == true, tostring(ok))
  check("on_entity_died fired once", #died == 1, "count="..#died)
  check("no mined event on death", #mined == 0, "count="..#mined)
  if #died == 1 then
    local r = died[1]
    check("death loot empty", r.loot == "", r.loot)
    check("death entity valid during handler", r.valid == true, tostring(r.valid))
    check("destroy in death handler", r.destroy_ok == true, tostring(r.destroy_ok))
    check("create in death handler", r.direct_create_ok == true, tostring(r.direct_create_ok))
    check("death same tick", r.tick == tick_before, tostring(r.tick))
  end
  check("placeholder exists after death", placeholders(110) == 1, tostring(placeholders(110)))
end)

test("nil_die", function()
  local before = #trace
  local ent = place("kt-probe-nil", 130)
  local ok = ent.die("player")
  local died = trace_since(before, "on_entity_died")
  check("minable=nil die returns true", ok == true, tostring(ok))
  check("minable=nil death event fired", #died == 1, "count="..#died)
  if #died == 1 then
    check("minable=nil death loot empty", died[1].loot == "", died[1].loot)
  end
  check("minable=nil dead entity invalid", ent.valid == false, tostring(ent.valid))
end)

test("noresult_lua_entity_mine", function()
  local before = #trace
  local ent = place("kt-probe-noresult", 170)
  local ok = ent.mine()
  local mined = trace_since(before, "on_player_mined_entity")
  local raised = trace_since(before, "script_raised_destroy")
  check("LuaEntity.mine returns true", ok == true, tostring(ok))
  check("LuaEntity.mine destroys entity", ent.valid == false, tostring(ent.valid))
  check("LuaEntity.mine no player-mined event", #mined == 0, "count="..#mined)
  check("LuaEntity.mine raises script_raised_destroy", #raised == 1, "count="..#raised)
end)

test("result_mine_control", function()
  local before = #trace
  local inv = player.get_main_inventory()
  local iron_before = inv.get_item_count("iron-plate")
  local ent = place("kt-probe-result", 150)
  local ok = player.mine_entity(ent)
  local mined = trace_since(before, "on_player_mined_entity")
  local items = trace_since(before, "on_player_mined_item")
  check("control mine returns true", ok == true, tostring(ok))
  check("control mined event fired", #mined == 1, "count="..#mined)
  if #mined == 1 then
    check("control buffer has iron-plate", mined[1].buffer == "iron-platex1", mined[1].buffer)
  end
  check("control mined_item event fired", #items == 1, "count="..#items)
  if #items == 1 then
    check("control mined_item is iron-plate", items[1].item == "iron-plate" and items[1].count == 1, items[1].item.."x"..tostring(items[1].count))
  end
  check("control inventory gained iron-plate", inv.get_item_count("iron-plate") == iron_before + 1, tostring(inv.get_item_count("iron-plate")))
end)


local function run_all()
  trace = {}
  checks = {}
  mining_replace = "none"
  death_replace = "none"
  mark_replace = "none"
  player = game.players[1]
  if not player then return {error = "no player"} end
  SURFACE = player.surface
  SURFACE.request_to_generate_chunks({0, 0}, 4)
  SURFACE.force_generate_chunk_requests()
  for _, ent in pairs(SURFACE.find_entities_filtered{area = {{-5, -10}, {200, 10}}}) do
    if ent.name ~= "character" then ent.destroy() end
  end
  for _, t in ipairs(tests) do
    local ok, err = pcall(t.fn)
    if not ok then check(t.name .. " (lua error)", false, tostring(err)) end
  end
  local passed, failed = 0, 0
  for _, c in ipairs(checks) do
    if c.ok then passed = passed + 1 else failed = failed + 1 end
  end
  return {summary = {passed = passed, failed = failed, checks = #checks}, checks = checks, trace = trace}
end

commands.add_command("s8-run", "Run the S8 probe suite", function(event)
  if event.player_index ~= nil then return end
  rcon.print(helpers.table_to_json(run_all()))
end)

commands.add_command("s8-status", "Report players", function(event)
  if event.player_index ~= nil then return end
  local names = {}
  for i, p in pairs(game.players) do names[#names+1] = i .. ":" .. p.name .. ":" .. tostring(p.connected) end
  local p = game.players[1]
  rcon.print(helpers.table_to_json({
    players = #game.players,
    connected = #game.connected_players,
    names = names,
    tick = game.tick,
    character = p ~= nil and p.character ~= nil,
    controller = p and tostring(p.controller_type) or "nil",
    inventory = p ~= nil and p.get_main_inventory() ~= nil,
  }))
end)
LUA

cat > "$TMP/server-settings.json" <<'EOF'
{
  "name": "kubetorio-s8-probe",
  "description": "Throwaway S8 mining event probe",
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
window-size=800x600
EOF

"$FACTORIO_BIN" -c "$TMP/server-config.ini" \
  --create "$TMP/s8.zip" \
  --mod-directory "$TMP/mods" >"$TMP/create.log" 2>&1

set -m
"$FACTORIO_BIN" -c "$TMP/server-config.ini" \
  --start-server "$TMP/s8.zip" \
  --mod-directory "$TMP/mods" \
  --server-settings "$TMP/server-settings.json" \
  --port "$GAME_PORT" \
  --rcon-bind "$RCON_ADDR" \
  --rcon-password "$RCON_PASSWORD" >"$TMP/server.log" 2>&1 &
SERVER_PID=$!
set +m

HOST="${RCON_ADDR%:*}"
PORT="${RCON_ADDR##*:}"
ready=false
for _ in $(seq 1 60); do
  if ! kill -0 "$SERVER_PID" 2>/dev/null; then
    echo "Factorio server exited before RCON was ready:" >&2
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

# The client supplies the player/character that player.mine_entity needs.
# steam_appid.txt keeps the Steam build from relaunching through Steam.
set -m
( cd "$TMP" && exec "$FACTORIO_BIN" -c "$TMP/client-config.ini" \
  --mp-connect "127.0.0.1:$GAME_PORT" \
  --mod-directory "$TMP/mods" >"$TMP/client.log" 2>&1 ) &
CLIENT_PID=$!
set +m

# The probe imports bridge/internal/rcon, so its temporary package must live
# under bridge/. Nothing here is part of the bridge build after cleanup.
GO_TMP="$(mktemp -d "$ROOT/bridge/s8tmp.XXXXXX")"
cat > "$GO_TMP/main.go" <<'EOF'
// Throwaway S8 probe. It is generated by test/spikes/s8-mining.sh and deleted
// when the script exits.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/rcon"
)

type status struct {
	Players    int    `json:"players"`
	Connected  int    `json:"connected"`
	Character  bool   `json:"character"`
	Inventory  bool   `json:"inventory"`
	Controller string `json:"controller"`
	Tick       int    `json:"tick"`
}

type result struct {
	Summary struct {
		Passed int `json:"passed"`
		Failed int `json:"failed"`
		Checks int `json:"checks"`
	} `json:"summary"`
	Checks []struct {
		Name   string `json:"name"`
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	} `json:"checks"`
}

func main() {
	addr := os.Getenv("S8_RCON_ADDR")
	password := os.Getenv("S8_RCON_PASSWORD")

	var client *rcon.Client
	var err error
	dialDeadline := time.Now().Add(60 * time.Second)
	for {
		client, err = rcon.Dial(addr, password, rcon.Options{Timeout: 120 * time.Second})
		if err == nil {
			break
		}
		if time.Now().After(dialDeadline) {
			fmt.Println("RCON dial:", err)
			os.Exit(1)
		}
		time.Sleep(500 * time.Millisecond)
	}
	defer client.Close()

	// The client connects before its character exists. Wait for a live
	// character and inventory, otherwise mine_entity has no manual miner.
	readyDeadline := time.Now().Add(120 * time.Second)
	for {
		out, err := client.Execute("/s8-status")
		if err != nil {
			fmt.Println("s8-status:", err)
			os.Exit(1)
		}
		var st status
		if err := json.Unmarshal([]byte(out), &st); err == nil && st.Character && st.Inventory {
			fmt.Printf("player ready: tick=%d controller=%s\n", st.Tick, st.Controller)
			break
		}
		if time.Now().After(readyDeadline) {
			fmt.Println("timed out waiting for a player character; last status:", out)
			os.Exit(2)
		}
		time.Sleep(time.Second)
	}

	out, err := client.Execute("/s8-run")
	if err != nil {
		fmt.Println("s8-run:", err)
		os.Exit(1)
	}
	var res result
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		fmt.Println("decode s8-run reply:", err)
		fmt.Println(out)
		os.Exit(1)
	}
	for _, check := range res.Checks {
		state := "PASS"
		if !check.OK {
			state = "FAIL"
		}
		fmt.Printf("%s %s: %s\n", state, check.Name, check.Detail)
	}
	fmt.Printf("S8_SUMMARY passed=%d failed=%d checks=%d\n",
		res.Summary.Passed, res.Summary.Failed, res.Summary.Checks)
	if res.Summary.Failed != 0 {
		os.Exit(3)
	}
}
EOF

RUN_FLAGS=()
if [[ "$(uname -s)" == "Darwin" ]]; then
  # Go 1.21's linker output needs external linking on macOS 25; -s -w keeps
  # the temporary binary loadable. Linux uses the default go run path.
  RUN_FLAGS+=("-ldflags=-linkmode=external -s -w")
fi
set +e
(
  cd "$ROOT/bridge"
  S8_RCON_ADDR="$RCON_ADDR" S8_RCON_PASSWORD="$RCON_PASSWORD" \
    go run "${RUN_FLAGS[@]}" "./$(basename "$GO_TMP")"
)
PROBE_RC=$?
set -e
if [[ $PROBE_RC -ne 0 ]]; then
  echo "probe failed (rc=$PROBE_RC); server log:" >&2
  tail -n 30 "$TMP/server.log" >&2
  echo "client log:" >&2
  tail -n 30 "$TMP/client.log" >&2
  exit "$PROBE_RC"
fi

echo "S8 RESULT: PASS"