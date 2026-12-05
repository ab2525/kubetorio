-- Throwaway S2 probe (KUB-24): does RCON-driven Lua state replicate to a
-- connected client without desync?
--
-- The same mod runs on the server and on the client. Both peers append a
-- per-tick snapshot of the probe surface to s2.jsonl in their own
-- script-output directory. The harness compares the two streams; the
-- write-data directory identifies the peer, so no runtime side detection is
-- needed (2.1 also rejects any server/client script difference). The server
-- exposes RCON commands that create/remove entities and write storage; the
-- command counter and storage marker in each snapshot show whether those
-- commands also ran on the client.

local SURFACE = "s2-probe"
local TRACK = { "wooden-chest", "iron-chest", "steel-chest" }
local SCREENSHOT_AT = 12

local screenshot_taken = false

local function ensure_surface()
  local surface = game.surfaces[SURFACE]
  if not surface then
    surface = game.create_surface(SURFACE)
    surface.generate_with_lab_tiles = true
    surface.always_day = true
    surface.request_to_generate_chunks({ x = 0, y = 0 }, 2)
    surface.force_generate_chunk_requests()
  end
  return surface
end

local function tracked_entities()
  local surface = game.surfaces[SURFACE]
  if not surface then
    return {}
  end
  local out = {}
  for _, entity in pairs(surface.find_entities_filtered { name = TRACK }) do
    out[#out + 1] = {
      unit = entity.unit_number,
      name = entity.name,
      x = entity.position.x,
      y = entity.position.y,
      health = entity.health,
      direction = entity.direction,
    }
  end
  table.sort(out, function(a, b)
    return (a.unit or 0) < (b.unit or 0)
  end)
  return out
end

local function snapshot()
  return {
    tick = game.tick,
    entities = tracked_entities(),
    storage_marker = storage.s2_marker,
    storage_counter = storage.s2_counter,
    commands_seen = storage.s2_commands,
    rcon_print_ok = storage.s2_rcon_print_ok,
    screenshot = screenshot_taken,
  }
end

local function write_snapshot()
  helpers.write_file("s2.jsonl", helpers.table_to_json(snapshot()) .. "\n", true)
end

local function reply(payload)
  -- On a client rcon.print may be unavailable; the server reply is the one
  -- the harness reads, so a client-side failure must not abort a command.
  local ok = pcall(function()
    rcon.print(helpers.table_to_json(payload))
  end)
  storage.s2_rcon_print_ok = ok
end

local function reject_player(event)
  if event.player_index == nil then
    -- RCON invocation. If RCON commands are replicated as input actions,
    -- this counter advances on every peer; if they are server-only, it
    -- stays at zero on the client.
    storage.s2_commands = (storage.s2_commands or 0) + 1
    return false
  end
  local player = game.get_player(event.player_index)
  if player then
    player.print("s2probe commands are RCON-only.")
  end
  return true
end

script.on_init(function()
  ensure_surface()
end)

script.on_event(defines.events.on_tick, function()
  write_snapshot()

  -- Client-side proof of what the client actually renders after the RCON
  -- create phase. game.player is nil on a multiplayer client, so use the
  -- first player; on the server the same call is a harmless fallback.
  if not screenshot_taken and #tracked_entities() >= SCREENSHOT_AT then
    local player = game.players[1]
    if player then
      local ok = pcall(function()
        game.take_screenshot {
          player = player,
          by_player = player,
          path = "s2-view.png",
          resolution = { x = 1280, y = 720 },
          zoom = 1,
          show_gui = false,
        }
      end)
      screenshot_taken = ok
    end
  end
end)

commands.add_command("s2-status", "S2 liveness/status (RCON only)", function(event)
  if reject_player(event) then
    return
  end
  reply({
    tick = game.tick,
    connected = #game.connected_players,
    players = #game.players,
    surface = game.surfaces[SURFACE] ~= nil,
    entities = #tracked_entities(),
    storage_marker = storage.s2_marker,
    storage_counter = storage.s2_counter,
  })
end)

commands.add_command("s2-prepare", "S2 surface + player setup (RCON only)", function(event)
  if reject_player(event) then
    return
  end
  local surface = ensure_surface()
  surface.request_to_generate_chunks({ x = 0, y = 0 }, 2)
  surface.force_generate_chunk_requests()

  -- Start the command-replication counter from a known point after the
  -- client has joined.
  storage.s2_commands = 0

  local prepared = {}
  for _, player in pairs(game.players) do
    if player.controller_type == defines.controllers.cutscene then
      pcall(function()
        player.exit_cutscene()
      end)
    end
    if not player.character then
      pcall(function()
        player.create_character()
      end)
    end
    local ok = player.teleport({ x = 5, y = 5 }, surface)
    prepared[#prepared + 1] = {
      name = player.name,
      teleport = ok,
      surface = player.surface.name,
      character = player.character ~= nil,
    }
  end
  reply({ tick = game.tick, prepared = prepared })
end)

commands.add_command("s2-create", "S2 create N chests (RCON only)", function(event)
  if reject_player(event) then
    return
  end
  local surface = ensure_surface()
  local count = tonumber(event.parameter) or 12

  -- Idempotent: clear the tracked set first, then create a deterministic
  -- grid. If the command ever ran on both peers this would still converge to
  -- the same set rather than producing duplicates.
  for _, entity in pairs(surface.find_entities_filtered { name = TRACK }) do
    entity.destroy()
  end

  local created = 0
  for i = 1, count do
    local name = TRACK[((i - 1) % #TRACK) + 1]
    local x = ((i - 1) % 6) * 2 - 5
    local y = math.floor((i - 1) / 6) * 2 - 3
    local entity = surface.create_entity {
      name = name,
      position = { x = x, y = y },
      force = "player",
      create_build_effect_smoke = false,
    }
    if entity then
      created = created + 1
    end
  end
  reply({ tick = game.tick, requested = count, created = created, entities = #tracked_entities() })
end)

commands.add_command("s2-remove", "S2 remove all tracked chests (RCON only)", function(event)
  if reject_player(event) then
    return
  end
  local surface = ensure_surface()
  local removed = 0
  for _, entity in pairs(surface.find_entities_filtered { name = TRACK }) do
    if entity.destroy() then
      removed = removed + 1
    end
  end
  reply({ tick = game.tick, removed = removed, entities = #tracked_entities() })
end)

commands.add_command("s2-storage", "S2 write storage marker/counter (RCON only)", function(event)
  if reject_player(event) then
    return
  end
  storage.s2_marker = event.parameter or ""
  storage.s2_counter = (storage.s2_counter or 0) + 1
  reply({
    tick = game.tick,
    storage_marker = storage.s2_marker,
    storage_counter = storage.s2_counter,
  })
end)

commands.add_command("s2-state", "S2 full snapshot (RCON only)", function(event)
  if reject_player(event) then
    return
  end
  local snap = snapshot()
  snap.connected = #game.connected_players
  reply(snap)
end)

commands.add_command("s2-screenshot", "S2 server-side player screenshot (RCON only)", function(event)
  if reject_player(event) then
    return
  end
  local player = game.connected_players[1]
  if not player then
    reply({ ok = false, error = "no connected player" })
    return
  end
  local ok, err = pcall(function()
    game.take_screenshot {
      player = player,
      by_player = player,
      path = "s2-server-view.png",
      resolution = { x = 1280, y = 720 },
      zoom = 1,
      show_gui = false,
    }
  end)
  reply({ ok = ok, error = err and tostring(err) or nil, tick = game.tick })
end)