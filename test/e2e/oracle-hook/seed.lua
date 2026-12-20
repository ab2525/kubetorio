-- Test-only hook for the Go /kt-dump oracle harness. The harness appends this
-- file to a temporary extraction of the production mod, so the seed command
-- runs in kubetorio's own storage context. It is never shipped in the mod zip.
-- The Go test sends deterministic seed data over RCON, then reads the same
-- data back through /kt-dump.

commands.add_command("kt-oracle-seed", "Seed storage for the /kt-dump test", function(event)
  if event.player_index ~= nil then
    return
  end

  local ok, err = pcall(function()
    local data = helpers.json_to_table(event.parameter or "")
    if type(data) ~= "table" then
      error("seed payload is not valid JSON")
    end
    local context = data.ctx
    if type(context) ~= "string" or context == "" then
      error("seed payload requires ctx")
    end

    storage.generation = storage.generation or {}
    storage.entities = storage.entities or {}
    storage.by_unit = storage.by_unit or {}
    storage.zones = storage.zones or {}
    storage.pending = storage.pending or {}
    storage.outbox = storage.outbox or {}

    local old_entities = storage.entities[context] or {}
    for _, record in pairs(old_entities) do
      if record.entity ~= nil and record.entity.valid then
        record.entity.destroy()
      end
    end

    local surface = game.surfaces.nauvis
    if surface == nil then
      error("nauvis surface is missing")
    end
    surface.request_to_generate_chunks({ x = 0, y = 0 }, 4)
    surface.force_generate_chunk_requests()

    storage.generation[context] = data.generation or 0
    storage.entities[context] = {}
    storage.zones[context] = {}
    storage.by_unit = {}
    storage.pending = {}
    storage.outbox = data.outbox or {}
    storage.frozen = data.frozen == true

    local entity_count = 0
    for _, expected in ipairs(data.entities or {}) do
      local entity = surface.create_entity({
        name = expected.proto,
        position = { x = expected.position.x, y = expected.position.y },
        force = "player",
      })
      if entity == nil then
        error("could not create " .. expected.proto .. " for " .. expected.key)
      end

      storage.entities[context][expected.key] = {
        entity = entity,
        proto = expected.proto,
        status = expected.status,
        badges = expected.badges or {},
        gen = expected.gen,
        label = expected.label,
        dir = expected.dir,
        tags = expected.tags,
      }
      storage.by_unit[entity.unit_number] = { ctx = context, key = expected.key }
      entity_count = entity_count + 1
    end

    local zone_count = 0
    for _, expected in ipairs(data.zones or {}) do
      storage.zones[context][expected.id] = {
        rect = expected.rect,
        label = expected.label,
        kind = expected.kind,
        status = expected.status,
        badges = expected.badges or {},
        gen = expected.gen,
        flags = expected.flags or {},
        tint = expected.tint,
      }
      zone_count = zone_count + 1
    end

    local pending_count = 0
    for _, expected in ipairs(data.pending or {}) do
      storage.pending[expected.id] = {
        ctx = context,
        key = expected.key,
        player = expected.player,
        tick = expected.tick,
      }
      pending_count = pending_count + 1
    end

    rcon.print(helpers.table_to_json({
      ok = true,
      entities = entity_count,
      zones = zone_count,
      pending = pending_count,
      outbox = #storage.outbox,
      by_unit = table_size(storage.by_unit),
      generation = storage.generation[context],
      frozen = storage.frozen,
    }))
  end)

  if not ok then
    rcon.print(helpers.table_to_json({ ok = false, error = tostring(err) }))
  end
end)

commands.add_command("kt-oracle-entity-destroy", "Destroy a tracked entity to exercise on_object_destroyed", function(event)
  if event.player_index ~= nil then
    return
  end
  local ok, err = pcall(function()
    local data = helpers.json_to_table(event.parameter or "")
    if type(data) ~= "table" then
      error("payload is not valid JSON")
    end
    local context = data.ctx
    local key = data.key
    local entity_map = storage.entities[context]
    local record = entity_map ~= nil and entity_map[key] or nil
    if record == nil or record.entity == nil or not record.entity.valid then
      error("tracked entity is missing")
    end
    local appearance = record.appearance
    local fire = appearance ~= nil and appearance.fire_entity or nil
    local ghost = appearance ~= nil and appearance.ghost_entity or nil
    record.entity.destroy()
    rcon.print(helpers.table_to_json({
      ok = true,
      appearance_cleared = record.appearance == nil,
      fire_valid = fire ~= nil and fire.valid,
      ghost_valid = ghost ~= nil and ghost.valid,
    }))
  end)
  if not ok then
    rcon.print(helpers.table_to_json({ ok = false, error = tostring(err) }))
  end
end)


commands.add_command("kt-oracle-cosmetic-count", "Count cosmetic effect entities near a position", function(event)
  if event.player_index ~= nil then
    return
  end
  local ok, err = pcall(function()
    local data = helpers.json_to_table(event.parameter or "")
    if type(data) ~= "table" then
      error("payload is not valid JSON")
    end
    local surface = game.surfaces["kt:" .. tostring(data.ctx)]
    if surface == nil then
      error("context surface is missing")
    end
    local x = tonumber(data.x) or 0
    local y = tonumber(data.y) or 0
    local radius = tonumber(data.radius) or 2
    local area = { { x - radius, y - radius }, { x + radius, y + radius } }
    rcon.print(helpers.table_to_json({
      ok = true,
      fire = surface.count_entities_filtered({ name = "kt-cosmetic-fire", area = area }),
      ghosts = surface.count_entities_filtered({ name = "entity-ghost", area = area }),
    }))
  end)
  if not ok then
    rcon.print(helpers.table_to_json({ ok = false, error = tostring(err) }))
  end
end)

-- Exercise the production player-build rule with a synthetic player object
-- so the test can assert both removal and the emitted message headlessly.
commands.add_command("kt-oracle-player-build", "Simulate a player-built entity", function(event)
  if event.player_index ~= nil then
    return
  end
  local ok, result = pcall(function()
    local data = helpers.json_to_table(event.parameter or "")
    if type(data) ~= "table" then
      error("payload is not valid JSON")
    end
    local context = data.ctx or "build-test"
    local proto = data.proto
    if type(proto) ~= "string" or proto == "" then
      error("proto is required")
    end
    local surface = ensure_surface(context, nil)
    local position = { x = tonumber(data.x) or 4.5, y = tonumber(data.y) or -2.5 }
    if data.fake_ghost == true then
      -- The current kt-* prototypes deliberately have no build item, so a
      -- real ghost of one cannot be created. A minimal ghost-shaped object
      -- exercises the recognition rule without changing those prototypes.
      local ghost = { valid = true, name = "entity-ghost", ghost_name = proto }
      local messages = {}
      local player = {
        print = function(message)
          messages[#messages + 1] = tostring(message)
        end,
      }
      local kept, message = process_player_build(ghost, player)
      return {
        ok = true,
        kept = kept,
        valid = ghost.valid,
        message = message,
        messages = json_array(messages),
      }
    end
    local entity
    if data.ghost == true then
      entity = surface.create_entity({
        name = "entity-ghost",
        inner_name = proto,
        position = position,
        force = "player",
      })
    else
      entity = surface.create_entity({
        name = proto,
        position = position,
        force = "player",
        snap_to_grid = false,
      })
    end
    if entity == nil then
      error("could not create test entity")
    end

    local messages = {}
    local player = {
      print = function(message)
        messages[#messages + 1] = tostring(message)
      end,
    }
    local kept, message = process_player_build(entity, player)
    return {
      ok = true,
      kept = kept,
      valid = entity.valid,
      message = message,
      messages = json_array(messages),
    }
  end)
  if not ok then
    rcon.print(json_encode({ ok = false, error = tostring(result) }))
    return
  end
  rcon.print(json_encode(result))
end)

-- Simulate a player join/leave without a connected client. It calls the
-- same local enqueue functions as the real on_player_* handlers, so the
-- headless test can verify the production outbox path and /kt-poll drain.
commands.add_command("kt-oracle-player-event", "Simulate player.join/player.leave for the outbox test", function(event)
  if event.player_index ~= nil then
    return
  end

  local ok, err = pcall(function()
    local data = helpers.json_to_table(event.parameter or "")
    if type(data) ~= "table" then
      error("event payload is not valid JSON")
    end
    if data.event == "player.join" then
      enqueue_player_join(data.player)
    elseif data.event == "player.leave" then
      enqueue_player_leave(data.player)
    else
      error("event must be player.join or player.leave")
    end
    rcon.print(helpers.table_to_json({ ok = true, outbox = #storage.outbox }))
  end)

  if not ok then
    rcon.print(helpers.table_to_json({ ok = false, error = tostring(err) }))
  end
end)
