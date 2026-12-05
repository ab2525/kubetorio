-- Kubetorio control stage. M0 registers the RCON-only /kt-hello handshake;
-- M1 adds the storage oracle /kt-dump. World op handlers arrive with later
-- milestone tickets. All state belongs in storage and is rebuilt on_load.

-- Protocol version is major.minor, set at startup in settings.lua. The
-- bridge refuses a major mismatch and tolerates minor differences.
local protocol_setting = settings.startup["kubetorio-protocol-version"]
local PROTOCOL_VERSION = protocol_setting and protocol_setting.value or "1.0"

-- /kt-dump pages are deliberately bounded so a reply stays well below the
-- bridge's 1 MiB RCON packet limit while remaining useful for fixtures.
local DUMP_PAGE_SIZE = 100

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
    frozen = storage.frozen == true,
  }
end

local function entity_dump(key, record)
  local entity = record.entity
  if entity == nil or not entity.valid then
    return nil
  end

  return {
    key = key,
    proto = record.proto or entity.name,
    position = { x = entity.position.x, y = entity.position.y },
    status = record.status or "",
    badges = json_array(record.badges),
    gen = record.gen,
    label = record.label,
    dir = record.dir,
    tags = record.tags,
  }
end

local function zone_dump(id, zone)
  local rect = zone.rect or {}
  local x = tonumber(rect.x) or 0
  local y = tonumber(rect.y) or 0
  local kind = zone.kind or "zone"

  return {
    id = id,
    key = id,
    kind = kind,
    proto = kind,
    rect = {
      x = x,
      y = y,
      w = tonumber(rect.w) or 0,
      h = tonumber(rect.h) or 0,
    },
    position = { x = x, y = y },
    label = zone.label or "",
    status = zone.status or "present",
    badges = json_array(zone.badges),
    gen = zone.gen,
    flags = json_array(zone.flags),
    tint = zone.tint,
  }
end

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

  local entity_map = storage.entities[context] or {}
  local zone_map = storage.zones[context] or {}
  local entity_keys = tracked_entity_keys(entity_map)
  local zone_keys = sorted_keys(zone_map)
  local total = #entity_keys + #zone_keys

  -- A stale cursor past the end is a valid empty page, not a server error.
  local last = math.min(cursor + DUMP_PAGE_SIZE, total)
  local entities = {}
  local zones = {}

  for index = cursor + 1, last do
    if index <= #entity_keys then
      local key = entity_keys[index]
      local record = entity_dump(key, entity_map[key])
      if record ~= nil then
        entities[#entities + 1] = record
      end
    else
      local id = zone_keys[index - #entity_keys]
      zones[#zones + 1] = zone_dump(id, zone_map[id])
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
    entities = json_array(entities),
    zones = json_array(zones),
    storage = storage_summary(context),
    cursor = cursor,
    next_cursor = next_cursor or JSON_NULL,
    total = total,
    done = next_cursor == nil,
  }
end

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