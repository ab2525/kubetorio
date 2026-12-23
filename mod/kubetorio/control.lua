-- Kubetorio control stage. M1 applies the surface, context-state, zone,
-- entity, link, alert and resync op slice, and exposes the result through
-- /kt-dump. Intent op handlers arrive with later milestone tickets. All
-- state belongs in storage and is rebuilt on_load.

-- Protocol version is major.minor, set at startup in settings.lua. The
-- bridge refuses a major mismatch and tolerates minor differences.
local protocol_setting = settings.startup["kubetorio-protocol-version"]
local PROTOCOL_VERSION = protocol_setting and protocol_setting.value or "1.0"
local PROTOCOL_MAJOR = tonumber(PROTOCOL_VERSION:match("^(%d+)")) or 1

local LAB_TILE = "lab-dark-1"
local DISTRICT_TILE = "kt-district-concrete"
local DISTRICT_BORDER_LEFT = "kt-district-border"
local DISTRICT_BORDER_RIGHT = "kt-district-border-right"
local PLAZA_RECT = { x = -32, y = -32, w = 64, h = 64 }
local PLAZA_TARGET = { x = 0, y = -2 }

-- /kt-dump pages are deliberately bounded so a reply stays well below the
-- bridge's 1 MiB RCON packet limit while remaining useful for fixtures.
local DUMP_PAGE_SIZE = 100

-- Alert TTLs are expressed in seconds by the protocol. The mod uses game
-- ticks for expiry; the bridge owns wall-clock scheduling (spec section 12
-- M6). One second is 60 ticks at the normal simulation rate.
local TICKS_PER_SECOND = 60
local ALERT_CLEANUP_INTERVAL = 30

-- belt.load draws at most this many items per belt: four slots on each of
-- the two lanes, the same as a full vanilla belt tile.
local BELT_ITEM_CAP = 8
local BELT_ITEM_INTERVAL = 2

-- Zone captions. Factorio cannot measure text, so these are upper bounds in
-- tiles per character at scale 1, taken from the default 14 px font (one em is
-- 14/32 tile). Raise them if a caption ever draws wider than its zone.
local CAPTION_DEFAULT_SIZE = 5
local CAPTION_CHAR_WIDTH = 0.31
local CAPTION_WIDE_CHAR_WIDTH = 0.44
local CAPTION_COLOR = { r = 1, g = 1, b = 1, a = 1 }

-- Link style names are intentionally open: an unknown style keeps the
-- caller's string for the oracle but renders with the default line. This
-- keeps new bridge-side styles from breaking an older mod.
local DEFAULT_LINK_STYLE = "default"
local LINK_STYLES = {
  [DEFAULT_LINK_STYLE] = { color = { r = 0.75, g = 0.75, b = 0.75, a = 0.85 }, width = 2 },
  network = { color = { r = 0.25, g = 0.7, b = 1.0, a = 0.9 }, width = 2 },
  service = { color = { r = 0.35, g = 1.0, b = 0.55, a = 0.9 }, width = 2 },
  storage = { color = { r = 1.0, g = 0.75, b = 0.25, a = 0.9 }, width = 2 },
  warning = { color = { r = 1.0, g = 0.6, b = 0.15, a = 0.95 }, width = 3 },
  danger = {
    color = { r = 1.0, g = 0.2, b = 0.2, a = 0.95 },
    width = 3,
    gap_length = 0.5,
    dash_length = 0.5,
  },
}

local PLAYER_BUILD_MESSAGE = "Kubetorio: player-built entities are removed; only recognized kt-* ghosts may be placed."

-- Pod status badges are semantic strings from the bridge. The mod owns the
-- sprite/effect each one produces; the bridge never names a Factorio sprite.
local BADGE_SPRITES = {
  ["ready"] = "kt-badge-ready",
  ["not-ready"] = "kt-badge-not-ready",
  ["pending"] = "kt-badge-pending",
  ["waiting"] = "kt-badge-waiting",
  ["image-error"] = "kt-badge-image-error",
  ["crash-loop"] = "kt-badge-crash-loop",
  ["terminating"] = "kt-badge-terminating",
  ["succeeded"] = "kt-badge-succeeded",
  ["failed"] = "kt-badge-failed",
  ["disconnected"] = "kt-badge-disconnected",
  ["clock"] = "kt-badge-clock",
  ["oom"] = "kt-badge-oom",
  ["new-revision"] = "kt-badge-new-revision",
  ["container"] = "kt-badge-container",
  -- Factory floor items.
  ["blocked"] = "kt-badge-disconnected",
  ["needs-person"] = "kt-badge-image-error",
}

local IDLE_BADGES = {
  ["not-ready"] = true,
  ["pending"] = true,
  ["waiting"] = true,
  ["image-error"] = true,
  ["crash-loop"] = true,
}

-- entity-ghost rejects script-only prototypes with no build item, so ghost
-- the vanilla assembler that supplied each kt pod tier's graphics.
local GHOST_INNER_NAMES = {
  ["kt-pod"] = "assembling-machine-2",
  ["kt-pod-1"] = "assembling-machine-1",
  ["kt-pod-2"] = "assembling-machine-2",
  ["kt-pod-3"] = "assembling-machine-3",
  ["kt-job"] = "assembling-machine-1",
}

-- Rollout tint: new-revision pods are washed with this colour so a rolling
-- workload visibly turns over from left to right.
local NEW_REVISION_TINT = { r = 0.2, g = 0.8, b = 1.0, a = 0.28 }

local entity_appearance_dump

-- helpers.table_to_json renders an empty Lua table as {}, so the oracle uses
-- a small JSON writer with explicit array and null markers. That keeps empty
-- entity, zone and badge collections stable as [] for the Go parser.
local json_array_marker = { __kt_json_array = true }
local json_null_marker = { __kt_json_null = true }
local JSON_NULL = setmetatable({}, json_null_marker)

local function json_array(values)
  local result = {}
  if values ~= nil then
    for _, value in ipairs(values) do
      result[#result + 1] = value
    end
  end
  return setmetatable(result, json_array_marker)
end

local json_escapes = {
  ['"'] = '\\"',
  ["\\"] = "\\\\",
  ["\b"] = "\\b",
  ["\f"] = "\\f",
  ["\n"] = "\\n",
  ["\r"] = "\\r",
  ["\t"] = "\\t",
}

local function json_quote(value)
  return '"' .. value:gsub('[%z\1-\31\\"]', function(char)
    return json_escapes[char] or string.format("\\u%04x", string.byte(char))
  end) .. '"'
end

local function json_encode(value)
  local kind = type(value)
  if kind == "nil" then
    return "null"
  elseif kind == "boolean" then
    return value and "true" or "false"
  elseif kind == "number" then
    if value ~= value or value == math.huge or value == -math.huge then
      return "null"
    end
    -- 17 significant digits round-trip a Lua double without losing the
    -- position/tint precision fixtures may rely on.
    return string.format("%.17g", value)
  elseif kind == "string" then
    return json_quote(value)
  elseif kind ~= "table" then
    error("unsupported JSON value type " .. kind)
  end

  local metatable = getmetatable(value)
  if metatable == json_null_marker then
    return "null"
  elseif metatable == json_array_marker then
    local parts = {}
    for _, item in ipairs(value) do
      parts[#parts + 1] = json_encode(item)
    end
    return "[" .. table.concat(parts, ",") .. "]"
  end

  local keys = {}
  for key in pairs(value) do
    if type(key) ~= "string" then
      error("JSON object keys must be strings")
    end
    keys[#keys + 1] = key
  end
  table.sort(keys)

  local parts = {}
  for _, key in ipairs(keys) do
    parts[#parts + 1] = json_quote(key) .. ":" .. json_encode(value[key])
  end
  return "{" .. table.concat(parts, ",") .. "}"
end

local function ensure_storage()
  if storage.protocol_version == nil then
    storage.protocol_version = 1
  end
  storage.generation = storage.generation or {}
  storage.entities = storage.entities or {}
  storage.by_unit = storage.by_unit or {}
  storage.zones = storage.zones or {}
  storage.pending = storage.pending or {}
  storage.outbox = storage.outbox or {}
  storage.surfaces = storage.surfaces or {}
  storage.links = storage.links or {}
  storage.alerts = storage.alerts or {}
  storage.registrations = storage.registrations or {}
  storage.belt_loads = storage.belt_loads or {}
  if storage.frozen == nil then
    storage.frozen = false
  end
end

script.on_init(ensure_storage)
script.on_configuration_changed(ensure_storage)

-- Only events that originate in the game enter the outbox. Deterministic
-- event handlers run on every peer, so every peer appends the same event to
-- its own storage copy; /kt-poll drains each copy in the same command.
local function enqueue_event(event)
  ensure_storage()
  storage.outbox[#storage.outbox + 1] = event
end

local function enqueue_player_join(player_name)
  if type(player_name) ~= "string" or player_name == "" then
    return
  end
  enqueue_event({ event = "player.join", player = player_name })
end

local function enqueue_player_leave(player_name)
  if type(player_name) ~= "string" or player_name == "" then
    return
  end
  enqueue_event({ event = "player.leave", player = player_name })
end

local function handle_player_joined(event)
  local player = game.get_player(event.player_index)
  if player ~= nil then
    enqueue_player_join(player.name)
  end
end

local function handle_player_left(event)
  local player = game.get_player(event.player_index)
  if player ~= nil then
    enqueue_player_leave(player.name)
  end
end

script.on_event(defines.events.on_player_joined_game, handle_player_joined)
script.on_event(defines.events.on_player_left_game, handle_player_left)

local function generation_map()
  local generations = {}
  for context, generation in pairs(storage.generation or {}) do
    generations[context] = generation
  end
  return generations
end

-- Every Kubetorio command is RCON-only: reject callers with a player_index.
local function reject_player(event)
  if event.player_index == nil then
    return false
  end
  local player = game.get_player(event.player_index)
  if player then
    player.print("Kubetorio commands are RCON-only.")
  end
  return true
end

local function sorted_keys(map)
  local keys = {}
  for key in pairs(map) do
    keys[#keys + 1] = key
  end
  table.sort(keys)
  return keys
end

local function tracked_entity_keys(entity_map)
  local keys = {}
  for key, record in pairs(entity_map) do
    local entity = record.entity
    if entity ~= nil and entity.valid then
      keys[#keys + 1] = key
    end
  end
  table.sort(keys)
  return keys
end

local function table_count(map)
  local count = 0
  for _ in pairs(map) do
    count = count + 1
  end
  return count
end

local function storage_summary(context)
  local by_unit = 0
  for _, ref in pairs(storage.by_unit) do
    if ref.ctx == context then
      by_unit = by_unit + 1
    end
  end

  local pending = 0
  for _, intent in pairs(storage.pending) do
    if intent.ctx == context then
      pending = pending + 1
    end
  end

  return {
    protocol_version = storage.protocol_version,
    entities = table_count(storage.entities[context] or {}),
    by_unit = by_unit,
    zones = table_count(storage.zones[context] or {}),
    pending = pending,
    outbox = #storage.outbox,
    surfaces = table_count(storage.surfaces),
    links = table_count(storage.links[context] or {}),
    alerts = table_count(storage.alerts[context] or {}),
    frozen = storage.frozen == true,
  }
end

-- Names of the items drawn on a belt, or nil for any other prototype.
local function belt_items_dump(record)
  if record.entity.name ~= "kt-belt" then
    return nil
  end
  local names = {}
  local cargo = storage.belt_loads[record.entity.unit_number]
  for _, item in ipairs(cargo ~= nil and cargo.items or {}) do
    if item.sprite.valid then
      names[#names + 1] = item.name
    end
  end
  return json_array(names)
end

local function entity_dump(key, record)
  local entity = record.entity
  if entity == nil or not entity.valid then
    return nil
  end

  local appearance = entity_appearance_dump(record)
  return {
    key = key,
    proto = record.proto or entity.name,
    entity_name = entity.name,
    unit_number = record.unit_number or entity.unit_number,
    position = { x = entity.position.x, y = entity.position.y },
    status = record.status or "",
    badges = json_array(record.badges),
    gen = record.gen,
    label = record.label,
    dir = record.dir,
    tags = record.tags,
    tint = appearance.tint,
    appearance = appearance,
    items = belt_items_dump(record),
  }
end

local function finite_number(value)
  return type(value) == "number"
    and value == value
    and value ~= math.huge
    and value ~= -math.huge
end

local function require_ctx(op)
  local ctx = op.ctx
  if type(ctx) ~= "string" or ctx == "" then
    error("op requires a non-empty ctx")
  end
  return ctx
end

local function string_field(value, fallback, name)
  if value == nil then
    return fallback
  end
  if type(value) ~= "string" then
    error(name .. " must be a string")
  end
  return value
end

local function normalise_rect(raw)
  if type(raw) ~= "table" then
    error("zone.upsert requires rect")
  end
  for _, key in ipairs({ "x", "y", "w", "h" }) do
    if not finite_number(raw[key]) then
      error("rect." .. key .. " must be a finite number")
    end
  end
  if raw.w <= 0 or raw.h <= 0 then
    error("rect.w and rect.h must be positive")
  end
  return { x = raw.x, y = raw.y, w = raw.w, h = raw.h }
end

local function copy_rect(rect)
  return { x = rect.x, y = rect.y, w = rect.w, h = rect.h }
end

local function same_rect(a, b)
  return a ~= nil and b ~= nil
    and a.x == b.x and a.y == b.y
    and a.w == b.w and a.h == b.h
end

local function normalise_tint(raw)
  if raw == nil then
    return nil
  end
  if type(raw) ~= "table" then
    error("tint must be a table")
  end
  local tint = {}
  for _, key in ipairs({ "r", "g", "b", "a" }) do
    local value = raw[key]
    if value ~= nil and not finite_number(value) then
      error("tint." .. key .. " must be a finite number")
    end
    tint[key] = value
  end
  tint.r = tint.r or 1
  tint.g = tint.g or 1
  tint.b = tint.b or 1
  tint.a = tint.a or 1
  return tint
end

local function string_array(raw, name)
  if raw == nil then
    return {}
  end
  if type(raw) ~= "table" then
    error(name .. " must be an array")
  end
  local result = {}
  for index, value in ipairs(raw) do
    if type(value) ~= "string" then
      error(name .. "[" .. index .. "] must be a string")
    end
    result[#result + 1] = value
  end
  return result
end

local function non_empty_string(value, name)
  if type(value) ~= "string" or value == "" then
    error(name .. " must be a non-empty string")
  end
  return value
end

local function normalise_position(raw, name)
  if type(raw) ~= "table" then
    error(name .. " must be a position")
  end
  if not finite_number(raw.x) or not finite_number(raw.y) then
    error(name .. ".x and " .. name .. ".y must be finite numbers")
  end
  return { x = raw.x, y = raw.y }
end

local function normalise_direction(raw)
  if raw == nil then
    return 0
  end
  if type(raw) ~= "number" or raw ~= math.floor(raw) or raw < 0 or raw > 15 then
    error("dir must be an integer in 0..15")
  end
  return raw
end

local function normalise_tags(raw)
  if raw == nil then
    return {}
  end
  if type(raw) ~= "table" then
    error("tags must be a map")
  end
  local tags = {}
  for key, value in pairs(raw) do
    if type(key) ~= "string" or type(value) ~= "string" then
      error("tags must be a map of strings")
    end
    tags[key] = value
  end
  return tags
end

local function entity_prototype(name)
  if type(name) ~= "string" or name == "" then
    return nil
  end
  local ok, prototype = pcall(function()
    return prototypes.entity[name]
  end)
  if ok then
    return prototype
  end
  return nil
end

local function recognised_kt_proto(name)
  return type(name) == "string"
    and name:match("^kt%-") ~= nil
    and entity_prototype(name) ~= nil
end

-- Transport belts only exist on tile centres: create_entity with
-- snap_to_grid=false returns nil at any other position. Snap belt positions to
-- the tile centre the engine would choose anyway, then keep exact placement
-- for the other prototypes.
local function placement_position(proto, position)
  local prototype = entity_prototype(proto)
  if prototype ~= nil and prototype.type == "transport-belt" then
    return {
      x = math.floor(position.x) + 0.5,
      y = math.floor(position.y) + 0.5,
    }
  end
  return position
end

local function tracked_entity(ctx, key)
  local entity_map = storage.entities[ctx]
  local record = entity_map ~= nil and entity_map[key] or nil
  if record == nil then
    return nil, nil
  end
  local entity = record.entity
  if entity == nil or not entity.valid then
    return record, nil
  end
  return record, entity
end

-- Rect coordinates are top-left plus size. Tile bounds are inclusive;
-- chunk bounds are the chunks those tiles occupy.
local function tile_bounds(rect)
  local x0 = math.floor(rect.x)
  local y0 = math.floor(rect.y)
  local x1 = math.ceil(rect.x + rect.w) - 1
  local y1 = math.ceil(rect.y + rect.h) - 1
  return x0, y0, x1, y1
end

local function chunk_bounds(rect)
  local x0, y0, x1, y1 = tile_bounds(rect)
  return math.floor(x0 / 32), math.floor(y0 / 32),
    math.floor(x1 / 32), math.floor(y1 / 32)
end

local function chunk_status(surface, rect)
  local force = game.forces.player
  local cx0, cy0, cx1, cy1 = chunk_bounds(rect)
  local total = 0
  local generated = 0
  local charted = 0
  for cx = cx0, cx1 do
    for cy = cy0, cy1 do
      total = total + 1
      local chunk = { x = cx, y = cy }
      if surface.is_chunk_generated(chunk) then
        generated = generated + 1
      end
      if force ~= nil and force.is_chunk_charted(surface, chunk) then
        charted = charted + 1
      end
    end
  end
  return { total = total, generated = generated, charted = charted }
end

local function missing_chunks(surface, rect)
  local cx0, cy0, cx1, cy1 = chunk_bounds(rect)
  local missing = {}
  for cx = cx0, cx1 do
    for cy = cy0, cy1 do
      if not surface.is_chunk_generated({ x = cx, y = cy }) then
        missing[#missing + 1] = { x = cx, y = cy }
      end
    end
  end
  return missing
end

-- Lab-tile generation expands requests by three chunks on every side (S5).
-- Pick a radius that covers the rect, then verify the exact chunk set and
-- fill any misses. The same routine is used once for a plaza and once per
-- zone, never once per tile.
local function generate_chunks(surface, rect)
  local cx0, cy0, cx1, cy1 = chunk_bounds(rect)
  local width = cx1 - cx0 + 1
  local height = cy1 - cy0 + 1
  local radius = math.max(0, math.ceil((math.max(width, height) - 7) / 2))
  local center_x = math.floor((cx0 + cx1) / 2)
  local center_y = math.floor((cy0 + cy1) / 2)

  surface.request_to_generate_chunks({ x = center_x * 32, y = center_y * 32 }, radius)
  surface.force_generate_chunk_requests()

  for _ = 1, 4 do
    local missing = missing_chunks(surface, rect)
    if #missing == 0 then
      return chunk_status(surface, rect).generated
    end
    for _, chunk in ipairs(missing) do
      surface.request_to_generate_chunks({ x = chunk.x * 32, y = chunk.y * 32 }, 0)
    end
    surface.force_generate_chunk_requests()
  end

  local remaining = #missing_chunks(surface, rect)
  if remaining > 0 then
    error("could not generate " .. remaining .. " zone chunks")
  end
  return chunk_status(surface, rect).generated
end

local function chart_rect(surface, rect)
  local x0, y0, x1, y1 = tile_bounds(rect)
  local force = game.forces.player
  if force == nil then
    error("player force is missing")
  end
  force.chart(surface, { { x0, y0 }, { x1 + 1, y1 + 1 } })
end

-- Entities cannot be created on ungenerated chunks. Zones normally cover
-- them already; this is only a fallback for fixtures that place an entity
-- before (or outside) a zone.
local function ensure_position_chunk(surface, position)
  local chunk = {
    x = math.floor(position.x / 32),
    y = math.floor(position.y / 32),
  }
  if surface.is_chunk_generated(chunk) then
    return
  end
  local rect = { x = chunk.x * 32, y = chunk.y * 32, w = 32, h = 32 }
  generate_chunks(surface, rect)
  chart_rect(surface, rect)
end

local function paint_rect(surface, rect, clear)
  local x0, y0, x1, y1 = tile_bounds(rect)
  local tiles = {}
  for x = x0, x1 do
    for y = y0, y1 do
      local name = LAB_TILE
      if not clear then
        if x == x0 or y == y0 then
          name = DISTRICT_BORDER_LEFT
        elseif x == x1 or y == y1 then
          name = DISTRICT_BORDER_RIGHT
        else
          name = DISTRICT_TILE
        end
      end
      tiles[#tiles + 1] = { name = name, position = { x = x, y = y } }
    end
  end
  if #tiles > 0 then
    surface.set_tiles(tiles)
  end
  return #tiles
end

local function render_object(id)
  if id == nil then
    return nil
  end
  local object = rendering.get_object_by_id(id)
  if object ~= nil and object.valid then
    return object
  end
  return nil
end

local function destroy_render(id)
  local object = render_object(id)
  if object ~= nil then
    object.destroy()
  end
end

local function update_text_object(surface, id, text, target, color, scale, vertical_alignment)
  local object = render_object(id)
  if object == nil then
    object = rendering.draw_text({
      text = text,
      surface = surface,
      target = target,
      color = color,
      scale = scale,
      alignment = "center",
      vertical_alignment = vertical_alignment,
    })
    return object.id
  end

  object.text = text
  object.target = target
  object.color = color
  object.scale = scale
  return id
end

local function plaza_text(ctx, record)
  local lines = { record.label ~= nil and record.label ~= "" and record.label or ctx }
  local state = record.state
  if state ~= nil then
    lines[#lines + 1] = state.server_version ~= "" and state.server_version or "unknown version"
    lines[#lines + 1] = (state.mode ~= "" and state.mode or "observe")
      .. " | " .. (state.connected and "connected" or "disconnected")
    if not state.connected then
      lines[#lines + 1] = "INTENTS FROZEN"
    end
  end
  return table.concat(lines, "\n")
end

local function update_plaza(ctx, surface, record)
  local state = record.state
  local color = { r = 0.45, g = 0.85, b = 1.0, a = 1 }
  if state ~= nil and not state.connected then
    color = { r = 1.0, g = 0.35, b = 0.25, a = 1 }
  end
  local text = plaza_text(ctx, record)
  record.plaza_text = text
  record.plaza_render_id = update_text_object(
    surface,
    record.plaza_render_id,
    text,
    PLAZA_TARGET,
    color,
    1.25
  )
end

local function surface_record(ctx, label)
  local record = storage.surfaces[ctx]
  if record == nil then
    record = {
      ctx = ctx,
      name = "kt:" .. ctx,
      label = label ~= nil and label or ctx,
      generation_calls = 0,
      chart_calls = 0,
      generated_chunks = 0,
      chart_requested = false,
      world_initialized = false,
    }
    storage.surfaces[ctx] = record
  elseif label ~= nil then
    record.label = label
  end
  return record
end

-- Creates or adopts the context surface and reconciles its settings, enemies
-- and plaza. This is expensive, so per-item ops use context_surface instead.
local function ensure_surface(ctx, label)
  local record = surface_record(ctx, label)
  local surface = game.surfaces[record.name]
  if surface == nil then
    surface = game.create_surface(record.name)
  end

  local settings = surface.map_gen_settings
  settings.no_enemies_mode = true
  settings.peaceful_mode = true
  settings.autoplace_controls = settings.autoplace_controls or {}
  settings.autoplace_controls["enemy-base"] = { frequency = 0, size = 0, richness = 0 }
  surface.map_gen_settings = settings
  surface.generate_with_lab_tiles = true
  surface.always_day = true
  surface.peaceful_mode = true

  if not record.world_initialized or record.surface_index ~= surface.index then
    record.generated_chunks = generate_chunks(surface, PLAZA_RECT)
    record.generation_calls = (record.generation_calls or 0) + 1
    chart_rect(surface, PLAZA_RECT)
    record.chart_calls = (record.chart_calls or 0) + 1
    record.chart_requested = true
    record.world_initialized = true
  end
  record.surface_index = surface.index

  -- Map-gen settings only affect new chunks. Remove any pre-existing enemies
  -- when adopting a surface as well.
  if surface.count_entities_filtered({ force = "enemy" }) > 0 then
    for _, entity in ipairs(surface.find_entities_filtered({ force = "enemy" })) do
      if entity.valid then
        entity.destroy()
      end
    end
  end

  update_plaza(ctx, surface, record)
  return surface, record
end

-- The surface for a per-item op. Only the first op for a surface pays for
-- ensure_surface; later drift is reconciled by surface.ensure and ctx.state.
local function context_surface(ctx)
  local record = storage.surfaces[ctx]
  if record ~= nil and record.world_initialized then
    local surface = game.surfaces[record.name]
    if surface ~= nil and record.surface_index == surface.index then
      return surface
    end
  end
  return (ensure_surface(ctx, nil))
end

local function any_context_disconnected()
  for _, record in pairs(storage.surfaces) do
    if record.state ~= nil and record.state.connected == false then
      return true
    end
  end
  return false
end

local function context_state_dump(ctx, record)
  if record == nil or record.state == nil then
    return JSON_NULL
  end
  return {
    ctx = ctx,
    connected = record.state.connected == true,
    server_version = record.state.server_version or "",
    mode = record.state.mode or "",
    frozen = record.state.frozen == true,
  }
end

local function plaza_dump(record)
  if record == nil or record.plaza_text == nil then
    return JSON_NULL
  end
  local object = render_object(record.plaza_render_id)
  return {
    text = record.plaza_text,
    render_id = record.plaza_render_id or JSON_NULL,
    valid = object ~= nil,
    visible = object ~= nil,
  }
end

local function surface_dump(ctx)
  local record = storage.surfaces[ctx]
  if record == nil then
    return JSON_NULL
  end

  local result = {
    ctx = ctx,
    name = record.name,
    surface = record.name,
    label = record.label or "",
    exists = game.surfaces[record.name] ~= nil,
    generation_calls = record.generation_calls or 0,
    chart_calls = record.chart_calls or 0,
    chart_requested = record.chart_requested == true,
    world_initialized = record.world_initialized == true,
    state = context_state_dump(ctx, record),
    plaza = plaza_dump(record),
  }

  local surface = game.surfaces[record.name]
  if surface == nil then
    return result
  end

  local settings = surface.map_gen_settings
  local enemy_count = surface.count_entities_filtered({ force = "enemy" })
  local plot = surface.count_tiles_filtered({ name = DISTRICT_TILE })
  local border_left = surface.count_tiles_filtered({ name = DISTRICT_BORDER_LEFT })
  local border_right = surface.count_tiles_filtered({ name = DISTRICT_BORDER_RIGHT })
  local plaza_chunks = chunk_status(surface, PLAZA_RECT)

  result.lab_tiles = surface.generate_with_lab_tiles == true
  result.always_day = surface.always_day == true
  result.darkness = surface.darkness
  result.peaceful_mode = surface.peaceful_mode == true
  result.no_enemies_mode = settings.no_enemies_mode == true
  result.enemy_count = enemy_count
  result.no_enemies = result.no_enemies_mode and enemy_count == 0
  result.generated_chunks = record.generated_chunks or plaza_chunks.generated
  result.chunks_generated = plaza_chunks.generated
  result.chunks_charted = plaza_chunks.charted
  result.chunks_total = plaza_chunks.total
  result.plaza_chunks = plaza_chunks
  result.chunks = {
    total = plaza_chunks.total,
    generated = plaza_chunks.generated,
    charted = plaza_chunks.charted,
    generation_calls = record.generation_calls or 0,
    chart_calls = record.chart_calls or 0,
    chart_requested = record.chart_requested == true,
  }
  result.tile_counts = {
    lab = surface.count_tiles_filtered({ name = LAB_TILE }),
    district = plot + border_left + border_right,
    plot = plot,
    border = border_left + border_right,
    border_left = border_left,
    border_right = border_right,
  }
  result.chart_tags = #(game.forces.player.find_chart_tags(surface))
  return result
end

local function zone_dump(ctx, id, zone)
  local rect = zone.rect or {}
  local x = tonumber(rect.x) or 0
  local y = tonumber(rect.y) or 0
  local w = tonumber(rect.w) or 0
  local h = tonumber(rect.h) or 0
  local kind = zone.kind or "zone"
  local surface = game.surfaces["kt:" .. ctx]

  local tiles = JSON_NULL
  if surface ~= nil then
    local sample_rect = zone.painted_rect or { x = x, y = y, w = w, h = h }
    local x0, y0, x1, y1 = tile_bounds(sample_rect)
    local center_x = math.floor((x0 + x1) / 2)
    local center_y = math.floor((y0 + y1) / 2)
    tiles = {
      painted = zone.painted_rect ~= nil,
      paint_calls = zone.paint_calls or 0,
      plot = DISTRICT_TILE,
      border = DISTRICT_BORDER_LEFT,
      corner = surface.get_tile(x0, y0).name,
      inside = surface.get_tile(x0 + 1, y0 + 1).name,
      center = surface.get_tile(center_x, center_y).name,
    }
  end

  local nameplate = JSON_NULL
  local nameplate_object = render_object(zone.nameplate_render_id)
  if zone.nameplate_render_id ~= nil or zone.nameplate_text ~= nil then
    nameplate = {
      text = zone.nameplate_text or "",
      render_id = zone.nameplate_render_id or JSON_NULL,
      valid = nameplate_object ~= nil,
      target = zone.nameplate_target or JSON_NULL,
    }
  end

  -- Left out, not null, for a zone without a caption.
  local caption = nil
  if zone.caption_render_id ~= nil then
    local object = render_object(zone.caption_render_id)
    caption = {
      text = object ~= nil and object.text or "",
      size = object ~= nil and object.scale or 0,
      render_id = zone.caption_render_id,
      valid = object ~= nil,
      target = zone.caption_target,
    }
  end

  local map_tag = JSON_NULL
  local tag = zone.map_tag
  if tag ~= nil and tag.valid then
    local position = tag.position
    map_tag = {
      text = tag.text,
      tag_number = tag.tag_number,
      valid = true,
      position = { x = position.x, y = position.y },
    }
  elseif zone.map_tag_text ~= nil then
    map_tag = {
      text = zone.map_tag_text,
      valid = false,
      position = zone.map_tag_position or JSON_NULL,
    }
  end

  local chunk_rect = zone.charted_rect or zone.prepared_rect or { x = x, y = y, w = w, h = h }
  local chunks = { total = 0, generated = 0, charted = 0 }
  if surface ~= nil then
    chunks = chunk_status(surface, chunk_rect)
  end
  chunks.prepared = zone.prepared_rect ~= nil
  chunks.chart_requested = zone.chart_requested == true
  chunks.generation_calls = zone.generation_calls or 0
  chunks.chart_calls = zone.chart_calls or 0

  return {
    id = id,
    key = id,
    kind = kind,
    proto = kind,
    surface = "kt:" .. ctx,
    rect = {
      x = x,
      y = y,
      w = w,
      h = h,
    },
    position = { x = x, y = y },
    label = zone.label or "",
    status = zone.status or "present",
    badges = json_array(zone.badges),
    gen = zone.gen,
    flags = json_array(zone.flags),
    tint = zone.tint,
    render_ids = zone.render_ids or JSON_NULL,
    tiles = tiles,
    nameplate = nameplate,
    caption = caption,
    map_tag = map_tag,
    chunks = chunks,
  }
end

local link_dump
local alert_dump
local expire_alerts

local function build_dump(context, cursor_argument)
  if context == nil or context == "" then
    error("usage: /kt-dump <ctx> [cursor]")
  end

  local cursor = 0
  if cursor_argument ~= nil then
    if not cursor_argument:match("^%d+$") then
      error("cursor must be a non-negative integer")
    end
    cursor = tonumber(cursor_argument)
  end

  expire_alerts()

  local entity_map = storage.entities[context] or {}
  local zone_map = storage.zones[context] or {}
  local link_map = storage.links[context] or {}
  local alert_map = storage.alerts[context] or {}
  local entity_keys = tracked_entity_keys(entity_map)
  local zone_keys = sorted_keys(zone_map)
  local link_keys = sorted_keys(link_map)
  local alert_keys = sorted_keys(alert_map)
  local entity_count = #entity_keys
  local zone_count = #zone_keys
  local link_count = #link_keys
  local total = entity_count + zone_count + link_count + #alert_keys

  -- A stale cursor past the end is a valid empty page, not a server error.
  local last = math.min(cursor + DUMP_PAGE_SIZE, total)
  local entities = {}
  local zones = {}
  local links = {}
  local alerts = {}

  for index = cursor + 1, last do
    if index <= entity_count then
      local key = entity_keys[index]
      local record = entity_dump(key, entity_map[key])
      if record ~= nil then
        entities[#entities + 1] = record
      end
    elseif index <= entity_count + zone_count then
      local id = zone_keys[index - entity_count]
      zones[#zones + 1] = zone_dump(context, id, zone_map[id])
    elseif index <= entity_count + zone_count + link_count then
      local id = link_keys[index - entity_count - zone_count]
      links[#links + 1] = link_dump(id, link_map[id])
    else
      local key = alert_keys[index - entity_count - zone_count - link_count]
      alerts[#alerts + 1] = alert_dump(key, alert_map[key])
    end
  end

  local next_cursor = nil
  if last < total then
    next_cursor = last
  end

  return {
    ctx = context,
    generation = storage.generation[context] or 0,
    frozen = storage.frozen == true,
    surface = surface_dump(context),
    ctx_state = context_state_dump(context, storage.surfaces[context]),
    entities = json_array(entities),
    zones = json_array(zones),
    links = json_array(links),
    alerts = json_array(alerts),
    storage = storage_summary(context),
    cursor = cursor,
    next_cursor = next_cursor or JSON_NULL,
    total = total,
    done = next_cursor == nil,
  }
end

local function paint_zone(surface, zone)
  if zone.painted_rect ~= nil and same_rect(zone.painted_rect, zone.rect) then
    return
  end
  if zone.painted_rect ~= nil then
    paint_rect(surface, zone.painted_rect, true)
  end
  paint_rect(surface, zone.rect, false)
  zone.painted_rect = copy_rect(zone.rect)
  zone.paint_calls = (zone.paint_calls or 0) + 1
end

local function prepare_zone_chunks(surface, zone)
  if zone.prepared_rect == nil or not same_rect(zone.prepared_rect, zone.rect) then
    zone.generated_chunks = generate_chunks(surface, zone.rect)
    zone.generation_calls = (zone.generation_calls or 0) + 1
    zone.prepared_rect = copy_rect(zone.rect)
  end

  if zone.charted_rect == nil or not same_rect(zone.charted_rect, zone.rect) then
    chart_rect(surface, zone.rect)
    zone.chart_calls = (zone.chart_calls or 0) + 1
    zone.chart_requested = true
    zone.charted_rect = copy_rect(zone.rect)
  end
end

local function update_zone_nameplate(surface, zone)
  local label = zone.label ~= nil and zone.label ~= "" and zone.label or zone.id
  local target = {
    x = zone.rect.x + zone.rect.w / 2,
    y = zone.rect.y - 0.5,
  }
  local color = zone.tint or { r = 1, g = 1, b = 1, a = 1 }
  zone.nameplate_text = label
  zone.nameplate_target = target
  zone.nameplate_render_id = update_text_object(
    surface,
    zone.nameplate_render_id,
    label,
    target,
    color,
    1.0
  )
  zone.render_ids = zone.render_ids or {}
  zone.render_ids.nameplate = zone.nameplate_render_id
end

-- Cut text so it draws no wider than max_width tiles, on whole UTF-8
-- characters, ending in an ellipsis when anything was dropped.
local function fit_caption(text, size, max_width)
  local wide = CAPTION_WIDE_CHAR_WIDTH * size
  local width = 0
  local keep = 0 -- bytes that still leave room for the ellipsis
  for start, char in text:gmatch("()([%z\1-\127\194-\244][\128-\191]*)") do
    local is_wide = #char > 1 or char:find("[mwMW@]") ~= nil
    width = width + (is_wide and wide or CAPTION_CHAR_WIDTH * size)
    if width > max_width then
      return wide <= max_width and text:sub(1, keep) .. "…" or ""
    end
    if width + wide <= max_width then
      keep = start + #char - 1
    end
  end
  return text
end

-- The caption sits above the nameplate and stays within the zone's own width,
-- so it cannot reach a neighbour.
local function update_zone_caption(surface, zone, caption, size)
  if caption == "" then
    destroy_render(zone.caption_render_id)
    zone.caption_render_id = nil
    zone.caption_target = nil
    return
  end
  zone.caption_target = {
    x = zone.rect.x + zone.rect.w / 2,
    y = zone.rect.y - 1,
  }
  zone.caption_render_id = update_text_object(
    surface,
    zone.caption_render_id,
    fit_caption(caption, size, zone.rect.w),
    zone.caption_target,
    CAPTION_COLOR,
    size,
    "bottom"
  )
end

local function update_zone_map_tag(surface, zone)
  local label = zone.label ~= nil and zone.label ~= "" and zone.label or zone.id
  local position = {
    x = zone.rect.x + zone.rect.w / 2,
    y = zone.rect.y + zone.rect.h / 2,
  }
  local force = game.forces.player
  if force == nil then
    error("player force is missing")
  end

  local tag = zone.map_tag
  if tag ~= nil and not tag.valid then
    tag = nil
    zone.map_tag = nil
  end
  if tag ~= nil then
    tag.text = label
    tag.position = position
  else
    tag = force.add_chart_tag(surface, { position = position, text = label })
    zone.map_tag = tag
  end
  zone.map_tag_text = label
  zone.map_tag_position = position
  zone.render_ids = zone.render_ids or {}
  zone.render_ids.map_tag = tag ~= nil and tag.valid and tag.tag_number or nil
end

local function remove_zone(ctx, id)
  local zone_map = storage.zones[ctx]
  if zone_map == nil then
    return
  end
  local zone = zone_map[id]
  if zone == nil then
    return
  end

  local surface = game.surfaces["kt:" .. ctx]
  if surface ~= nil and zone.painted_rect ~= nil then
    paint_rect(surface, zone.painted_rect, true)
  end
  destroy_render(zone.nameplate_render_id)
  destroy_render(zone.caption_render_id)
  if zone.map_tag ~= nil and zone.map_tag.valid then
    zone.map_tag.destroy()
  end
  zone_map[id] = nil
end

local function handle_surface_ensure(op)
  local ctx = require_ctx(op)
  local label = string_field(op.label, nil, "label")
  ensure_surface(ctx, label)
  return true
end

local function handle_ctx_state(op)
  local ctx = require_ctx(op)
  if type(op.connected) ~= "boolean" then
    error("ctx.state requires a boolean connected")
  end
  local server_version = string_field(op.server_version, "", "server_version")
  local mode = string_field(op.mode, "", "mode")
  local surface, record = ensure_surface(ctx, nil)

  record.state = {
    connected = op.connected,
    server_version = server_version,
    mode = mode,
    frozen = not op.connected,
  }
  storage.frozen = any_context_disconnected()
  update_plaza(ctx, surface, record)
  return true
end

local function handle_zone_upsert(op)
  local ctx = require_ctx(op)
  if type(op.id) ~= "string" or op.id == "" then
    error("zone.upsert requires a non-empty id")
  end
  local kind = string_field(op.kind, "zone", "kind")
  local rect = normalise_rect(op.rect)
  local label = string_field(op.label, "", "label")
  local tint = normalise_tint(op.tint)
  local flags = string_array(op.flags, "flags")
  local caption = string_field(op.caption, "", "caption")
  local caption_size = op.caption_size
  if caption_size == nil then
    caption_size = CAPTION_DEFAULT_SIZE
  end
  if not finite_number(caption_size) or caption_size <= 0 then
    error("caption_size must be a positive number")
  end

  local surface = context_surface(ctx)
  local zone_map = storage.zones[ctx]
  if zone_map == nil then
    zone_map = {}
    storage.zones[ctx] = zone_map
  end

  local zone = zone_map[op.id]
  if zone == nil then
    zone = {
      id = op.id,
      status = "present",
      badges = {},
    }
    zone_map[op.id] = zone
  end

  zone.kind = kind
  zone.rect = rect
  zone.label = label
  zone.tint = tint
  zone.flags = flags
  zone.gen = storage.generation[ctx] or 0

  prepare_zone_chunks(surface, zone)
  paint_zone(surface, zone)
  update_zone_nameplate(surface, zone)
  update_zone_caption(surface, zone, caption, caption_size)
  update_zone_map_tag(surface, zone)
  return true
end

local function handle_zone_remove(op)
  local ctx = require_ctx(op)
  if type(op.id) ~= "string" or op.id == "" then
    error("zone.remove requires a non-empty id")
  end
  remove_zone(ctx, op.id)
  return true
end

local function badge_set(badges)
  local set = {}
  for _, badge in ipairs(badges or {}) do
    set[badge] = true
  end
  return set
end

local function badge_sprite_name(badge)
  if BADGE_SPRITES[badge] ~= nil then
    return BADGE_SPRITES[badge]
  end
  if badge:match("^containers%-%d+$") then
    return "kt-badge-container"
  end
  return nil
end

local function restart_count_from_badges(badges)
  local count = 0
  for _, badge in ipairs(badges or {}) do
    local value = badge:match("^restarts%-(%d+)$")
    if value ~= nil then
      count = tonumber(value) or 0
    end
  end
  return count
end

local function valid_visual_entity(entity)
  return entity ~= nil and entity.valid
end

-- clear_entity_appearance removes only the cosmetic objects owned by the
-- appearance layer. The record's one-off effect counters live in
-- effect_state and survive a redraw, so a moving pod cannot explode twice
-- for the same OOM observation.
local function clear_entity_appearance(record)
  if record == nil then
    return
  end
  local appearance = record.appearance
  if appearance ~= nil then
    for _, id in ipairs(appearance.badge_render_ids or {}) do
      destroy_render(id)
    end
    destroy_render(appearance.tint_render_id)
    destroy_render(appearance.dark_render_id)
    destroy_render(appearance.restart_render_id)
    if valid_visual_entity(appearance.ghost_entity) then
      appearance.ghost_entity.destroy()
    end
    if valid_visual_entity(appearance.fire_entity) then
      appearance.fire_entity.destroy()
    end
    record.appearance = nil
  end
  if valid_visual_entity(record.entity) then
    pcall(function()
      record.entity.disabled_by_script = false
    end)
  end
end

local function draw_pod_tint(entity, tint)
  if not valid_visual_entity(entity) then
    return nil
  end
  local ok, object = pcall(function()
    return rendering.draw_rectangle({
      surface = entity.surface,
      left_top = { entity = entity, offset = { -1.5, -1.5 } },
      right_bottom = { entity = entity, offset = { 1.5, 1.5 } },
      color = tint,
      filled = true,
    })
  end)
  if ok and object ~= nil then
    return object.id
  end
  return nil
end

local function create_appearance_entity(entity, name, inner_name)
  if not valid_visual_entity(entity) then
    return nil
  end
  local params = {
    name = name,
    position = entity.position,
    force = entity.force,
    raise_built = false,
    create_build_effect_smoke = false,
  }
  if inner_name ~= nil then
    params.inner_name = inner_name
  end
  local ok, created = pcall(function()
    return entity.surface.create_entity(params)
  end)
  if not ok then
    return nil
  end
  return created
end

-- apply_entity_appearance derives the visual state from the semantic
-- status/badges supplied by the bridge. It is deliberately idempotent: the
-- same state leaves the existing render objects alone so /kt-dump stays
-- byte-stable across repeated identical upserts.
local function apply_entity_appearance(ctx, key, record)
  local entity = record.entity
  if not valid_visual_entity(entity) then
    return
  end

  local badges = record.badges or {}
  local set = badge_set(badges)
  local signature = table.concat({
    record.proto or "",
    record.status or "",
    table.concat(badges, "\0"),
    string.format("%.3f,%.3f", entity.position.x, entity.position.y),
  }, "|")
  if record.appearance ~= nil and record.appearance.signature == signature then
    return
  end

  clear_entity_appearance(record)
  record.effect_state = record.effect_state or { explosions = 0 }

  local appearance = {
    signature = signature,
    badge_sprites = {},
    badge_render_ids = {},
    explosions = record.effect_state.explosions or 0,
  }
  record.appearance = appearance

  local machine = entity.type == "assembling-machine"
  local mode = "idle"
  if not machine then
    mode = "static"
  elseif record.status == "succeeded" or record.status == "failed" then
    mode = "dark"
  elseif record.status == "running" then
    mode = "working"
    for badge in pairs(IDLE_BADGES) do
      if set[badge] then
        mode = "idle"
        break
      end
    end
  end
  appearance.mode = mode

  if machine then
    pcall(function()
      entity.disabled_by_script = mode ~= "working"
    end)
  end

  if mode == "dark" then
    appearance.dark_render_id = draw_pod_tint(entity, { r = 0, g = 0, b = 0, a = 0.45 })
  end

  if set["new-revision"] then
    appearance.tint = NEW_REVISION_TINT
    appearance.tint_render_id = draw_pod_tint(entity, NEW_REVISION_TINT)
  end

  if set["pending"] and GHOST_INNER_NAMES[record.proto] ~= nil then
    local ghost = create_appearance_entity(entity, "entity-ghost", GHOST_INNER_NAMES[record.proto])
    if ghost ~= nil then
      pcall(function()
        ghost.destructible = false
        ghost.minable_flag = false
      end)
      appearance.ghost_entity = ghost
    end
  end

  if set["crash-loop"] then
    appearance.fire_entity = create_appearance_entity(entity, "kt-cosmetic-fire")
  end

  if set["terminating"] then
    -- Render-only mark. Ordering real deconstruction would let construction
    -- robots remove a pod that Kubernetes still has.
    appearance.deconstructing = true
  end

  local visual_badges = {}
  for _, badge in ipairs(badges) do
    -- OOM is a one-off effect (not a permanent icon), restart counts are
    -- text, and new-revision is the tint above.
    if badge ~= "oom" and badge ~= "new-revision" and not badge:match("^restarts%-%d+$") then
      local sprite = badge_sprite_name(badge)
      if sprite ~= nil then
        visual_badges[#visual_badges + 1] = sprite
      end
    end
  end

  local count = #visual_badges
  for index, sprite in ipairs(visual_badges) do
    local x = (index - (count + 1) / 2) * 0.6
    local ok, object = pcall(function()
      return rendering.draw_sprite({
        sprite = sprite,
        surface = entity.surface,
        target = { entity = entity, offset = { x, -1.5 } },
        x_scale = 0.5,
        y_scale = 0.5,
      })
    end)
    if ok and object ~= nil then
      appearance.badge_render_ids[#appearance.badge_render_ids + 1] = object.id
      appearance.badge_sprites[#appearance.badge_sprites + 1] = sprite
    end
  end

  local restarts = restart_count_from_badges(badges)
  if set["crash-loop"] or set["oom"] then
    appearance.restart_count = restarts
    local ok, object = pcall(function()
      return rendering.draw_text({
        text = "restarts: " .. tostring(restarts),
        surface = entity.surface,
        target = { entity = entity, offset = { 0, -2.15 } },
        color = { r = 1.0, g = 0.55, b = 0.2, a = 1 },
        scale = 0.8,
        alignment = "center",
      })
    end)
    if ok and object ~= nil then
      appearance.restart_render_id = object.id
    end
  end

  if set["oom"] then
    local token = tostring(restarts)
    if record.effect_state.oom_token ~= token then
      local explosion = create_appearance_entity(entity, "big-explosion")
      if explosion ~= nil then
        record.effect_state.explosions = (record.effect_state.explosions or 0) + 1
        record.effect_state.explosion_until = game.tick + 90
        record.effect_state.oom_token = token
      end
    end
  else
    record.effect_state.oom_token = nil
  end
  appearance.explosions = record.effect_state.explosions or 0
end

entity_appearance_dump = function(record)
  local appearance = record.appearance or {}
  local entity = record.entity
  local entity_valid = valid_visual_entity(entity)
  local ghost_valid = valid_visual_entity(appearance.ghost_entity)
  local fire_valid = valid_visual_entity(appearance.fire_entity)
  local deconstructing = appearance.deconstructing == true
  local native_status = JSON_NULL
  local disabled_by_script = false
  if entity_valid then
    native_status = entity.status
    disabled_by_script = entity.disabled_by_script == true
  end

  local effect_state = record.effect_state or {}
  local explosion_until = effect_state.explosion_until
  local explosion = explosion_until ~= nil and game.tick < explosion_until

  return {
    mode = appearance.mode or "idle",
    working = appearance.mode == "working",
    ghost = ghost_valid,
    tinted = appearance.tint ~= nil,
    tint = appearance.tint or JSON_NULL,
    deconstructing = deconstructing,
    fire = fire_valid,
    explosion = explosion,
    explosions = effect_state.explosions or 0,
    restart_count = appearance.restart_count or 0,
    badge_sprites = json_array(appearance.badge_sprites),
    native_status = native_status,
    disabled_by_script = disabled_by_script,
    render_ids = {
      badges = json_array(appearance.badge_render_ids),
      tint = appearance.tint_render_id or JSON_NULL,
      dark = appearance.dark_render_id or JSON_NULL,
      restart = appearance.restart_render_id or JSON_NULL,
      ghost = ghost_valid,
      fire = fire_valid,
    },
  }
end

local function clear_unit_tracking(record)
  if record == nil then
    return
  end
  if record.unit_number ~= nil then
    storage.by_unit[record.unit_number] = nil
    -- The item sprites target the belt, so the engine removes them with it.
    storage.belt_loads[record.unit_number] = nil
  end
end

local function detach_entity_record(ctx, key, record)
  local entity_map = storage.entities[ctx]
  if entity_map ~= nil and entity_map[key] == record then
    entity_map[key] = nil
  end
  clear_unit_tracking(record)
  if record.registration_number ~= nil then
    storage.registrations[record.registration_number] = nil
  end
end

local function register_tracked_entity(ctx, key, record)
  local entity = record.entity
  local registration, useful_id = script.register_on_object_destroyed(entity)
  record.registration_number = registration
  record.unit_number = entity.unit_number or useful_id
  if record.unit_number ~= nil then
    storage.by_unit[record.unit_number] = { ctx = ctx, key = key }
  end
  storage.registrations[registration] = { ctx = ctx, key = key }
end

-- Seed data or old saves may carry an entity without the registration and
-- unit-number fields. Rehydrate both when such a record is next touched.
local function ensure_entity_tracking(ctx, key, record)
  local entity = record.entity
  if entity == nil or not entity.valid then
    return
  end
  if record.unit_number == nil then
    record.unit_number = entity.unit_number
  end
  if record.unit_number ~= nil and storage.by_unit[record.unit_number] == nil then
    storage.by_unit[record.unit_number] = { ctx = ctx, key = key }
  end
  if record.registration_number == nil then
    local registration, useful_id = script.register_on_object_destroyed(entity)
    record.registration_number = registration
    if record.unit_number == nil then
      record.unit_number = useful_id
      if record.unit_number ~= nil then
        storage.by_unit[record.unit_number] = { ctx = ctx, key = key }
      end
    end
    storage.registrations[registration] = { ctx = ctx, key = key }
  end
end

local function destroy_entity_record(ctx, key)
  local entity_map = storage.entities[ctx]
  if entity_map == nil then
    return nil
  end
  local record = entity_map[key]
  if record == nil then
    return nil
  end

  detach_entity_record(ctx, key, record)
  clear_entity_appearance(record)
  local entity = record.entity
  local position = nil
  if entity ~= nil and entity.valid then
    position = { x = entity.position.x, y = entity.position.y }
    if record.unit_number == nil then
      record.unit_number = entity.unit_number
      if record.unit_number ~= nil then
        storage.by_unit[record.unit_number] = nil
      end
    end
    entity.destroy()
  end
  return position
end

-- Alerts are keyed by the involved entity key, so a repeated alert replaces
-- the same map marker instead of stacking duplicates.
local function alert_colour(severity)
  if severity == "critical" or severity == "danger" then
    return { r = 1.0, g = 0.2, b = 0.2, a = 1 }
  elseif severity == "warning" then
    return { r = 1.0, g = 0.75, b = 0.2, a = 1 }
  end
  return { r = 0.45, g = 0.8, b = 1.0, a = 1 }
end

local function remove_alert_visual(ctx, key, alert)
  destroy_render(alert.render_id)

  local icon = { type = "virtual", name = "signal-exclamation-mark" }
  local _, entity = tracked_entity(ctx, key)
  for _, player in pairs(game.connected_players) do
    pcall(function()
      local filter = {
        type = defines.alert_type.custom,
        icon = icon,
        message = alert.text,
      }
      if entity ~= nil then
        filter.entity = entity
      end
      player.remove_alert(filter)
    end)
  end
end

local function clear_alert(ctx, key)
  local alert_map = storage.alerts[ctx]
  if alert_map == nil then
    return
  end
  local alert = alert_map[key]
  if alert == nil then
    return
  end
  alert_map[key] = nil
  remove_alert_visual(ctx, key, alert)
end

local function clear_alerts_for_entity(ctx, key)
  clear_alert(ctx, key)
end

expire_alerts = function()
  local now = game.tick
  for ctx, alert_map in pairs(storage.alerts) do
    for key, alert in pairs(alert_map) do
      if alert.expires_tick ~= nil and alert.expires_tick <= now then
        clear_alert(ctx, key)
      end
    end
  end
end

local function link_style(style)
  return LINK_STYLES[style] or LINK_STYLES[DEFAULT_LINK_STYLE]
end

local function update_link_render(surface, link, from_entity, to_entity)
  local style = link_style(link.style)
  local object = render_object(link.render_id)
  if object ~= nil then
    object.from = from_entity
    object.to = to_entity
    object.color = style.color
    object.width = style.width
    object.gap_length = style.gap_length or 0
    object.dash_length = style.dash_length or 0
    return object.id
  end

  object = rendering.draw_line({
    surface = surface,
    from = from_entity,
    to = to_entity,
    color = style.color,
    width = style.width,
    gap_length = style.gap_length or 0,
    dash_length = style.dash_length or 0,
  })
  return object.id
end

-- Belt items are sprites, not item stacks: players and inserters cannot take
-- them, they do not flow onto the next belt and nothing can spill. Each item
-- keeps its slot and slides along the belt at the vanilla belt speed.
local function belt_item_offset(direction, index)
  local slot = math.floor((index - 1) / 2) / 4
  local along = (slot + game.tick / 32) % 1 - 0.5
  local across = index % 2 == 1 and -0.23 or 0.23
  if direction == defines.direction.east then
    return { along, across }
  elseif direction == defines.direction.south then
    return { -across, along }
  elseif direction == defines.direction.west then
    return { -along, -across }
  end
  return { across, -along }
end

local function set_belt_items(record, names)
  local entity = record.entity
  local cargo = storage.belt_loads[record.unit_number]
  local current = {}
  for index, item in ipairs(cargo ~= nil and cargo.items or {}) do
    current[index] = item.name
  end
  if table.concat(current, "\0") == table.concat(names, "\0") then
    return
  end

  for _, item in ipairs(cargo ~= nil and cargo.items or {}) do
    if item.sprite.valid then
      item.sprite.destroy()
    end
  end
  local items = {}
  for index, name in ipairs(names) do
    items[index] = {
      name = name,
      sprite = rendering.draw_sprite({
        sprite = "item/" .. name,
        surface = entity.surface,
        target = { entity = entity, offset = belt_item_offset(entity.direction, index) },
        x_scale = 0.5,
        y_scale = 0.5,
        render_layer = "item",
      }),
    }
  end
  storage.belt_loads[record.unit_number] = #items > 0 and { entity = entity, items = items } or nil
end

local function move_belt_items()
  for _, cargo in pairs(storage.belt_loads or {}) do
    if cargo.entity.valid then
      local direction = cargo.entity.direction
      for index, item in ipairs(cargo.items) do
        if item.sprite.valid then
          item.sprite.target = { entity = cargo.entity, offset = belt_item_offset(direction, index) }
        end
      end
    end
  end
end

local function handle_belt_load(op)
  local ctx = require_ctx(op)
  local key = non_empty_string(op.key, "key")
  local names = string_array(op.items, "items")
  local record, entity = tracked_entity(ctx, key)
  if entity == nil then
    error("belt.load for untracked entity " .. key)
  end
  if entity.name ~= "kt-belt" then
    error("belt.load target is not a kt-belt: " .. key)
  end
  for _, name in ipairs(names) do
    if prototypes.item[name] == nil then
      error("belt.load has unknown item " .. name)
    end
  end

  local requested = #names
  for index = requested, BELT_ITEM_CAP + 1, -1 do
    names[index] = nil
  end
  ensure_entity_tracking(ctx, key, record)
  set_belt_items(record, names)
  if requested > BELT_ITEM_CAP then
    -- The capped load is already drawn; the error only reports the excess.
    error("belt.load for " .. key .. " wants " .. requested
      .. " items; showing the cap of " .. BELT_ITEM_CAP)
  end
  return true
end

local function handle_ent_upsert(op)
  local ctx = require_ctx(op)
  local key = non_empty_string(op.key, "key")
  local proto = non_empty_string(op.proto, "proto")
  if not recognised_kt_proto(proto) then
    error("unknown kt-* prototype " .. proto)
  end
  local position = placement_position(proto, normalise_position(op.pos, "pos"))
  local direction = normalise_direction(op.dir)
  local label = string_field(op.label, "", "label")
  local status = string_field(op.status, "", "status")
  local badges = string_array(op.badges, "badges")
  local tags = normalise_tags(op.tags)

  local surface = context_surface(ctx)
  ensure_position_chunk(surface, position)

  local entity_map = storage.entities[ctx]
  if entity_map == nil then
    entity_map = {}
    storage.entities[ctx] = entity_map
  end

  local record = entity_map[key]
  local entity = record ~= nil and record.entity or nil
  local generation = storage.generation[ctx] or 0

  local update_in_place = record ~= nil and entity ~= nil and entity.valid and record.proto == proto
  if update_in_place then
    ensure_entity_tracking(ctx, key, record)
    if entity.supports_direction then
      entity.direction = direction
    end
    local current = entity.position
    if current.x ~= position.x or current.y ~= position.y then
      if entity.type == "transport-belt" then
        -- Belts cannot be teleported, so replace the entity below.
        update_in_place = false
      elseif not entity.teleport(position) then
        error("could not move " .. key)
      end
    end
  end

  if update_in_place then
    record.label = label
    record.status = status
    record.badges = badges
    record.tags = tags
    record.dir = direction
    record.gen = generation
  else
    local cargo = nil
    if record ~= nil then
      cargo = storage.belt_loads[record.unit_number]
      destroy_entity_record(ctx, key)
    end

    entity = surface.create_entity({
      name = proto,
      position = position,
      direction = direction,
      force = "player",
      snap_to_grid = false,
      raise_built = false,
      create_build_effect_smoke = false,
    })
    if entity == nil then
      error("could not create " .. proto .. " for " .. key)
    end

    record = {
      entity = entity,
      proto = proto,
      label = label,
      status = status,
      badges = badges,
      tags = tags,
      dir = direction,
      gen = generation,
    }
    entity_map[key] = record
    register_tracked_entity(ctx, key, record)
    if cargo ~= nil and proto == "kt-belt" then
      -- A moved belt is a new entity; its load rides along.
      local names = {}
      for index, item in ipairs(cargo.items) do
        names[index] = item.name
      end
      set_belt_items(record, names)
    end
  end
  apply_entity_appearance(ctx, key, record)
  return true
end

local function handle_ent_status(op)
  local ctx = require_ctx(op)
  local key = non_empty_string(op.key, "key")
  local status = string_field(op.status, "", "status")
  local badges = string_array(op.badges, "badges")

  local entity_map = storage.entities[ctx]
  local record = entity_map ~= nil and entity_map[key] or nil
  if record == nil then
    error("ent.status for untracked entity " .. key)
  end
  ensure_entity_tracking(ctx, key, record)
  record.status = status
  record.badges = badges
  record.gen = storage.generation[ctx] or 0
  apply_entity_appearance(ctx, key, record)
  return true
end

local function handle_ent_remove(op)
  local ctx = require_ctx(op)
  local key = non_empty_string(op.key, "key")
  local effect = string_field(op.effect, "", "effect")

  local entity_map = storage.entities[ctx]
  if entity_map ~= nil and entity_map[key] ~= nil then
    clear_alerts_for_entity(ctx, key)
  end
  local position = destroy_entity_record(ctx, key)
  clear_alerts_for_entity(ctx, key)
  if position == nil or effect == "" or effect == "none" then
    return true
  end

  -- The effect is cosmetic: a bad name must not turn a successful removal
  -- into a failed op. Valid explosion/smoke-style prototypes are created at
  -- the old entity position.
  local surface = game.surfaces["kt:" .. ctx]
  if surface ~= nil and entity_prototype(effect) ~= nil then
    pcall(function()
      surface.create_entity({
        name = effect,
        position = position,
        force = "player",
      })
    end)
  end
  return true
end

local function handle_link_upsert(op)
  local ctx = require_ctx(op)
  local id = non_empty_string(op.id, "id")
  local from = non_empty_string(op.from, "from")
  local to = non_empty_string(op.to, "to")
  local style = string_field(op.style, DEFAULT_LINK_STYLE, "style")
  if style == "" then
    style = DEFAULT_LINK_STYLE
  end

  local _, from_entity = tracked_entity(ctx, from)
  local _, to_entity = tracked_entity(ctx, to)
  if from_entity == nil then
    error("link.upsert source is not tracked: " .. from)
  end
  if to_entity == nil then
    error("link.upsert target is not tracked: " .. to)
  end

  local surface = context_surface(ctx)
  local link_map = storage.links[ctx]
  if link_map == nil then
    link_map = {}
    storage.links[ctx] = link_map
  end

  local link = link_map[id]
  if link == nil then
    link = { ctx = ctx, id = id }
    link_map[id] = link
  end
  link.from = from
  link.to = to
  link.style = style
  link.from_position = { x = from_entity.position.x, y = from_entity.position.y }
  link.to_position = { x = to_entity.position.x, y = to_entity.position.y }
  link.render_id = update_link_render(surface, link, from_entity, to_entity)
  return true
end

local function handle_link_remove(op)
  local ctx = require_ctx(op)
  local id = non_empty_string(op.id, "id")
  local link_map = storage.links[ctx]
  if link_map == nil then
    return true
  end
  local link = link_map[id]
  if link == nil then
    return true
  end
  link_map[id] = nil
  destroy_render(link.render_id)
  return true
end

alert_dump = function(key, alert)
  local _, entity = tracked_entity(alert.ctx, key)
  local position = alert.position
  if entity ~= nil then
    position = { x = entity.position.x, y = entity.position.y }
  end
  return {
    id = key,
    key = key,
    severity = alert.severity,
    text = alert.text,
    ttl = alert.ttl,
    created_tick = alert.created_tick,
    expires_tick = alert.expires_tick,
    position = position or JSON_NULL,
  }
end

link_dump = function(id, link)
  local object = render_object(link.render_id)
  local _, from_entity = tracked_entity(link.ctx, link.from)
  local _, to_entity = tracked_entity(link.ctx, link.to)
  local from_position = link.from_position
  local to_position = link.to_position
  if from_entity ~= nil then
    from_position = { x = from_entity.position.x, y = from_entity.position.y }
  end
  if to_entity ~= nil then
    to_position = { x = to_entity.position.x, y = to_entity.position.y }
  end
  return {
    id = id,
    key = id,
    from = link.from,
    to = link.to,
    style = link.style,
    render_id = link.render_id or JSON_NULL,
    valid = object ~= nil,
    from_position = from_position or JSON_NULL,
    to_position = to_position or JSON_NULL,
  }
end

local function handle_alert(op)
  local ctx = require_ctx(op)
  local key = non_empty_string(op.key, "key")
  local severity = string_field(op.severity, "info", "severity")
  local text = non_empty_string(op.text, "text")
  if type(op.ttl) ~= "number" or op.ttl ~= math.floor(op.ttl) or op.ttl < 0 then
    error("alert ttl must be a non-negative integer")
  end
  local ttl = op.ttl

  local _, entity = tracked_entity(ctx, key)
  if entity == nil then
    error("alert for untracked entity " .. key)
  end

  local alert_map = storage.alerts[ctx]
  if alert_map == nil then
    alert_map = {}
    storage.alerts[ctx] = alert_map
  end

  local existing = alert_map[key]
  if existing ~= nil
    and existing.severity == severity
    and existing.text == text
    and existing.ttl == ttl
    and existing.expires_tick ~= nil
    and existing.expires_tick > game.tick
    and render_object(existing.render_id) ~= nil
  then
    return true
  end

  clear_alert(ctx, key)
  if ttl == 0 then
    return true
  end

  local now = game.tick
  local expires_tick = now + ttl * TICKS_PER_SECOND
  local alert = {
    ctx = ctx,
    key = key,
    severity = severity,
    text = text,
    ttl = ttl,
    created_tick = now,
    expires_tick = expires_tick,
    position = { x = entity.position.x, y = entity.position.y },
  }
  alert_map[key] = alert

  local object = rendering.draw_text({
    text = text,
    surface = entity.surface,
    target = entity,
    color = alert_colour(severity),
    scale = 0.9,
    alignment = "center",
    time_to_live = ttl * TICKS_PER_SECOND,
  })
  alert.render_id = object.id

  for _, player in pairs(game.connected_players) do
    pcall(function()
      player.add_custom_alert(
        entity,
        { type = "virtual", name = "signal-exclamation-mark" },
        text,
        true
      )
    end)
  end
  return true
end

local function process_player_build(entity, player)
  if entity ~= nil and entity.valid
    and entity.name == "entity-ghost"
    and recognised_kt_proto(entity.ghost_name)
  then
    return true, nil
  end

  if entity ~= nil and entity.valid then
    entity.destroy()
  end
  if player ~= nil then
    player.print(PLAYER_BUILD_MESSAGE)
  end
  return false, PLAYER_BUILD_MESSAGE
end

local function handle_player_built(event)
  process_player_build(event.entity, game.get_player(event.player_index))
end

local function handle_object_destroyed(event)
  ensure_storage()
  local registration = storage.registrations[event.registration_number]
  if registration ~= nil then
    storage.registrations[event.registration_number] = nil
  end

  local ref = registration or storage.by_unit[event.useful_id]
  if ref == nil then
    return
  end

  local entity_map = storage.entities[ref.ctx]
  local record = entity_map ~= nil and entity_map[ref.key] or nil
  if record == nil then
    return
  end
  if record.registration_number ~= event.registration_number
    and record.unit_number ~= event.useful_id
  then
    return
  end

  entity_map[ref.key] = nil
  clear_entity_appearance(record)
  clear_unit_tracking(record)
  if event.useful_id ~= nil then
    storage.by_unit[event.useful_id] = nil
  end
  if record.registration_number ~= nil then
    storage.registrations[record.registration_number] = nil
  end
  clear_alerts_for_entity(ref.ctx, ref.key)
end

script.on_event(defines.events.on_built_entity, handle_player_built)
script.on_event(defines.events.on_object_destroyed, handle_object_destroyed)
script.on_nth_tick(ALERT_CLEANUP_INTERVAL, expire_alerts)
script.on_nth_tick(BELT_ITEM_INTERVAL, move_belt_items)

local function normalise_generation(raw, name)
  if type(raw) ~= "number" or raw ~= math.floor(raw) or raw < 0 then
    error(name .. " must be a non-negative integer")
  end
  return raw
end

-- resync.begin starts a mark-and-sweep generation for one context. The
-- bridge supplies a monotonically increasing generation, so re-delivery of
-- the same begin is idempotent. A missing or zero generation falls back to
-- incrementing the mod's counter, which also lets a bare begin bump it.
local function handle_resync_begin(op)
  local ctx = require_ctx(op)
  local current = storage.generation[ctx] or 0
  if op.generation == nil then
    storage.generation[ctx] = current + 1
    return true
  end

  local requested = normalise_generation(op.generation, "generation")
  if requested == 0 then
    storage.generation[ctx] = current + 1
    return true
  end
  if requested < current then
    error("resync.begin generation " .. requested
      .. " is older than current generation " .. current)
  end
  storage.generation[ctx] = requested
  return true
end

-- resync.end sweeps everything the current generation did not touch. Entity
-- and zone upserts stamp their record with the generation, so the bridge
-- only has to re-send the desired set between begin and end. A stale end for
-- another generation is rejected rather than deleting the wrong world.
local function handle_resync_end(op)
  local ctx = require_ctx(op)
  local generation = storage.generation[ctx] or 0
  if op.generation ~= nil then
    local requested = normalise_generation(op.generation, "generation")
    if requested ~= 0 and requested ~= generation then
      error("resync.end generation " .. requested
        .. " does not match current generation " .. generation)
    end
  end

  local entity_map = storage.entities[ctx]
  if entity_map ~= nil then
    for key, record in pairs(entity_map) do
      if (record.gen or 0) ~= generation then
        clear_alerts_for_entity(ctx, key)
        destroy_entity_record(ctx, key)
      end
    end
  end

  local zone_map = storage.zones[ctx]
  if zone_map ~= nil then
    for id, zone in pairs(zone_map) do
      if (zone.gen or 0) ~= generation then
        remove_zone(ctx, id)
      end
    end
  end
  return true
end

local op_handlers = {
  ["surface.ensure"] = handle_surface_ensure,
  ["ctx.state"] = handle_ctx_state,
  ["zone.upsert"] = handle_zone_upsert,
  ["zone.remove"] = handle_zone_remove,
  ["ent.upsert"] = handle_ent_upsert,
  ["ent.status"] = handle_ent_status,
  ["ent.remove"] = handle_ent_remove,
  ["belt.load"] = handle_belt_load,
  ["link.upsert"] = handle_link_upsert,
  ["link.remove"] = handle_link_remove,
  ["alert"] = handle_alert,
  ["resync.begin"] = handle_resync_begin,
  ["resync.end"] = handle_resync_end,
}

local function apply_op(op)
  if type(op) ~= "table" then
    error("op must be an object")
  end
  local name = op.op
  if type(name) ~= "string" or name == "" then
    error("op is missing its discriminator")
  end
  local handler = op_handlers[name]
  if handler == nil then
    error("unknown op \"" .. name .. "\"")
  end
  return handler(op)
end

commands.add_command("kt-apply", "Apply a protocol envelope (RCON only)", function(event)
  if reject_player(event) then
    return
  end

  local ok, reply = pcall(function()
    ensure_storage()
    local parameter = (event.parameter or ""):match("^%s*(.-)%s*$")
    if parameter == "" then
      error("usage: /kt-apply <payload>")
    end

    local decoded = helpers.decode_string(parameter)
    if decoded == nil then
      error("payload is not zlib/base64")
    end
    local envelope = helpers.json_to_table(decoded)
    if type(envelope) ~= "table" then
      error("payload is not a JSON envelope")
    end

    local seq = tonumber(envelope.seq) or 0
    if envelope.v ~= PROTOCOL_MAJOR then
      return {
        seq = seq,
        applied = 0,
        errors = json_array({
          { op = 0, message = "protocol version mismatch: mod speaks "
            .. PROTOCOL_MAJOR .. ", payload has " .. tostring(envelope.v) },
        }),
      }
    end
    if type(envelope.ops) ~= "table" then
      return {
        seq = seq,
        applied = 0,
        errors = json_array({ { op = 0, message = "envelope ops must be an array" } }),
      }
    end

    local applied = 0
    local errors = {}
    for index, op in ipairs(envelope.ops) do
      local op_ok, err = pcall(apply_op, op)
      if op_ok then
        applied = applied + 1
      else
        errors[#errors + 1] = { op = index, message = tostring(err) }
      end
    end

    return {
      seq = seq,
      applied = applied,
      errors = json_array(errors),
    }
  end)

  if not ok then
    reply = {
      seq = 0,
      applied = 0,
      errors = json_array({ { op = 0, message = tostring(reply) } }),
    }
  end
  rcon.print(json_encode(reply))
end)

commands.add_command("kt-hello", "Return mod and protocol versions (RCON only)", function(event)
  if reject_player(event) then
    return
  end
  ensure_storage()
  rcon.print(helpers.table_to_json({
    mod = script.mod_name,
    mod_version = script.active_mods[script.mod_name],
    protocol_version = PROTOCOL_VERSION,
    generations = generation_map(),
  }))
end)

commands.add_command("kt-poll", "Return and clear queued game events (RCON only)", function(event)
  if reject_player(event) then
    return
  end

  local ok, payload = pcall(function()
    ensure_storage()
    return json_encode(json_array(storage.outbox))
  end)
  if not ok then
    rcon.print(json_encode({ error = tostring(payload) }))
    return
  end

  storage.outbox = {}
  rcon.print(payload)
end)

commands.add_command("kt-dump", "Dump one context's tracked entities and zones (RCON only)", function(event)
  if reject_player(event) then
    return
  end

  local ok, payload = pcall(function()
    ensure_storage()
    local args = {}
    for token in string.gmatch(event.parameter or "", "%S+") do
      args[#args + 1] = token
    end
    if #args < 1 or #args > 2 then
      error("usage: /kt-dump <ctx> [cursor]")
    end
    return json_encode(build_dump(args[1], args[2]))
  end)

  if ok then
    rcon.print(payload)
  else
    rcon.print(json_encode({ error = tostring(payload) }))
  end
end)