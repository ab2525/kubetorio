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