-- Kubetorio control stage. M0 registers the RCON-only /kt-hello handshake;
-- world commands, events and GUIs arrive with later milestone tickets.
-- All state belongs in storage and is rebuilt on_load.

-- Protocol version is major.minor, set at startup in settings.lua. The
-- bridge refuses a major mismatch and tolerates minor differences.
local protocol_setting = settings.startup["kubetorio-protocol-version"]
local PROTOCOL_VERSION = protocol_setting and protocol_setting.value or "1.0"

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

commands.add_command("kt-hello", "Return mod and protocol versions (RCON only)", function(event)
  if reject_player(event) then
    return
  end
  rcon.print(helpers.table_to_json({
    mod = script.mod_name,
    mod_version = script.active_mods[script.mod_name],
    protocol_version = PROTOCOL_VERSION,
    generations = generation_map(),
  }))
end)
