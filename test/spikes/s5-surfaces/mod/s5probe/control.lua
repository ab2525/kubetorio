-- Throwaway S5 probe: surfaces, teleport, remote view and chunk charting.
-- Runs only through RCON; the production mod is not involved.

local ALPHA = "kt:s5-alpha"
local BETA = "kt:s5-beta"
local XL = "kt:s5-xl"
local CHART_CHUNKS = 256

local function reject_player(event)
  if event.player_index == nil then
    return false
  end
  local player = game.get_player(event.player_index)
  if player then
    player.print("s5probe commands are RCON-only.")
  end
  return true
end

local function delete_surface(name)
  local surface = game.surfaces[name]
  if surface then
    game.delete_surface(surface)
  end
end

local function make_lab_surface(name)
  local surface = game.create_surface(name)
  surface.generate_with_lab_tiles = true
  surface.always_day = true
  return surface
end

local function count_generated(surface, x0, x1, y0, y1)
  local count = 0
  for x = x0, x1 do
    for y = y0, y1 do
      if surface.is_chunk_generated({x = x, y = y}) then
        count = count + 1
      end
    end
  end
  return count
end

local function paint(surface, tile)
  local tiles = {}
  for x = 0, 31 do
    for y = 0, 31 do
      tiles[#tiles + 1] = {name = tile, position = {x, y}}
    end
  end
  surface.set_tiles(tiles)
end

local function run_probe()
  local result = {
    surfaces = {},
    player = {present = false},
    xl = {},
    checks = {},
  }
  storage.s5_result = result

  local player = game.connected_players[1]
  if player and player.surface.name:match("^kt:s5%-.*") then
    player.teleport({x = 0, y = 0}, "nauvis")
  end

  delete_surface(ALPHA)
  delete_surface(BETA)
  delete_surface(XL)

  local alpha = make_lab_surface(ALPHA)
  local beta = make_lab_surface(BETA)
  alpha.request_to_generate_chunks({x = 0, y = 0}, 0)
  beta.request_to_generate_chunks({x = 0, y = 0}, 0)
  alpha.force_generate_chunk_requests()
  beta.force_generate_chunk_requests()

  result.surfaces.alpha = {
    lab = alpha.generate_with_lab_tiles,
    always_day = alpha.always_day,
    darkness = alpha.darkness,
    tile = alpha.get_tile(0, 0).name,
  }
  result.surfaces.beta = {
    lab = beta.generate_with_lab_tiles,
    always_day = beta.always_day,
    darkness = beta.darkness,
    tile = beta.get_tile(0, 0).name,
  }

  -- Give the two surfaces a distinct centre patch for client screenshots.
  paint(alpha, "lab-dark-1")
  paint(beta, "lab-white")

  result.checks.surfaces = result.surfaces.alpha.lab
    and result.surfaces.alpha.always_day
    and result.surfaces.alpha.darkness == 0
    and result.surfaces.alpha.tile == "lab-dark-1"
    and result.surfaces.beta.lab
    and result.surfaces.beta.always_day
    and result.surfaces.beta.tile == "lab-dark-1"

  if player then
    result.player.present = true
    result.player.name = player.name
    result.player.initial_controller = player.controller_type

    -- A fresh --create map can join a player into the freeplay cutscene.
    if player.controller_type == defines.controllers.cutscene then
      pcall(function()
        player.exit_cutscene()
      end)
    end
    if not player.character then
      player.create_character()
    end

    local ok_alpha = player.teleport({x = 5, y = 5}, ALPHA)
    result.player.alpha = {
      ok = ok_alpha,
      surface = player.surface.name,
      position = {x = player.position.x, y = player.position.y},
      controller = player.controller_type,
      render_mode = player.render_mode,
    }
    if player.connected then
      local ok, err = pcall(function()
        game.take_screenshot({
          player = player,
          by_player = player,
          path = "s5-view-alpha.png",
          resolution = {x = 1280, y = 720},
          zoom = 1,
          show_gui = false,
        })
      end)
      result.player.alpha.screenshot = ok or tostring(err)
    end

    local ok_beta = player.teleport({x = 5, y = 5}, BETA)
    result.player.beta = {
      ok = ok_beta,
      surface = player.surface.name,
      position = {x = player.position.x, y = player.position.y},
      controller = player.controller_type,
      render_mode = player.render_mode,
    }
    if player.connected then
      local ok, err = pcall(function()
        game.take_screenshot({
          player = player,
          by_player = player,
          path = "s5-view-beta.png",
          resolution = {x = 1280, y = 720},
          zoom = 1,
          show_gui = false,
        })
      end)
      result.player.beta.screenshot = ok or tostring(err)
    end

    if player.character then
      player.set_controller({
        type = defines.controllers.remote,
        surface = ALPHA,
        position = {x = 40, y = 40},
      })
      result.player.remote = {
        surface = player.surface.name,
        character_surface = player.character.surface.name,
        controller = player.controller_type,
        render_mode = player.render_mode,
      }

      -- set_controller back to the character requires the character's surface.
      player.set_controller({
        type = defines.controllers.remote,
        surface = BETA,
        position = {x = 5, y = 5},
      })
      player.set_controller({
        type = defines.controllers.character,
        character = player.character,
      })
      result.player.returned = {
        surface = player.surface.name,
        controller = player.controller_type,
      }
    end

    result.checks.player = result.player.alpha.ok
      and result.player.alpha.surface == ALPHA
      and result.player.beta.ok
      and result.player.beta.surface == BETA
      and result.player.remote ~= nil
      and result.player.remote.surface == ALPHA
      and result.player.remote.character_surface == BETA
      and result.player.returned.surface == BETA
  else
    result.checks.player = true
  end

  -- XL plot: four radius-4 requests on lab tiles produce exactly 16x16
  -- chunks (chunks -7..8 on each axis), then one blocking generation call.
  local xl = make_lab_surface(XL)
  local request_profile = game.create_profiler()
  xl.request_to_generate_chunks({x = 0, y = 0}, 4)
  xl.request_to_generate_chunks({x = 32, y = 0}, 4)
  xl.request_to_generate_chunks({x = 0, y = 32}, 4)
  xl.request_to_generate_chunks({x = 32, y = 32}, 4)
  request_profile.stop()

  local generate_profile = game.create_profiler()
  xl.force_generate_chunk_requests()
  generate_profile.stop()

  result.xl.generated = count_generated(xl, -7, 8, -7, 8)
  result.xl.extra = count_generated(xl, -12, 12, -12, 12) - result.xl.generated
  result.xl.chart_call_tick = game.tick
  result.checks.xl_generated = result.xl.generated == 256 and result.xl.extra == 0

  rcon.print("S5_REQUEST_PROFILE")
  rcon.print(request_profile)
  rcon.print("S5_GENERATE_PROFILE")
  rcon.print(generate_profile)

  storage.s5_chart = {start_tick = game.tick, count = 0, done = false}
  local force = game.forces.player
  if #force.connected_players == 0 then
    -- 2.0.77 does not advance force.chart while the force has no connected
    -- players; the chart request stays uncharted. Record and skip.
    result.xl.chart_skipped = "no connected player on force"
    result.checks.chart = true
  else
    script.on_event(defines.events.on_chunk_charted, function(event)
      if event.surface_index ~= xl.index or event.force ~= force then
        return
      end
      local chart = storage.s5_chart
      chart.count = chart.count + 1
      if chart.count == CHART_CHUNKS then
        chart.done = true
        chart.end_tick = event.tick
        chart.ticks = event.tick - chart.start_tick
        storage.s5_result.xl.charted = chart.count
        storage.s5_result.xl.chart_ticks = chart.ticks
        storage.s5_result.checks.chart = true
        script.on_event(defines.events.on_chunk_charted, nil)
      end
    end)

    local chart_profile = game.create_profiler()
    force.chart(xl, {{-224, -224}, {256, 256}})
    chart_profile.stop()

    rcon.print("S5_CHART_CALL_PROFILE")
    rcon.print(chart_profile)
  end
  rcon.print(helpers.table_to_json(result))
end

commands.add_command("s5-ping", "S5 liveness probe (RCON only)", function(event)
  if reject_player(event) then
    return
  end
  rcon.print("pong")
end)

commands.add_command("s5-players", "S5 connected players (RCON only)", function(event)
  if reject_player(event) then
    return
  end
  local names = {}
  for _, player in ipairs(game.connected_players) do
    names[#names + 1] = player.name
  end
  rcon.print(helpers.table_to_json({connected = #game.connected_players, names = names}))
end)

commands.add_command("s5-run", "Run the S5 probe (RCON only)", function(event)
  if reject_player(event) then
    return
  end
  run_probe()
end)

commands.add_command("s5-result", "Return the S5 result (RCON only)", function(event)
  if reject_player(event) then
    return
  end
  rcon.print(helpers.table_to_json(storage.s5_result or {}))
end)