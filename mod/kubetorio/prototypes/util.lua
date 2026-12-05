-- Shared helpers for Kubetorio's data-stage prototypes.
--
-- Every kt-* prototype is a clone of a vanilla prototype. Graphics are left as
-- references to __base__ (or another vanilla mod), never copied into this mod.

local util = {}

-- Remove the vanilla build/mine economy from a cloned prototype. No-result
-- mining is intentional: minable = { mining_time = ... } without result still
-- raises on_player_mined_entity, while minable = nil is unminable (spike S8).
function util.no_resources(prototype, mining_time)
  prototype.minable = { mining_time = mining_time or 0.5 }
  prototype.next_upgrade = nil
  prototype.fast_replaceable_group = nil
  prototype.placeable_by = nil
  prototype.circuit_connector = nil
  prototype.circuit_wire_max_distance = nil
  return prototype
end

function util.clone_entity(source_type, source_name, name, mining_time)
  local prototype = table.deepcopy(data.raw[source_type][source_name])
  prototype.name = name
  prototype.hidden = true
  return util.no_resources(prototype, mining_time)
end

function util.clone_tile(source_name, name)
  local prototype = table.deepcopy(data.raw.tile[source_name])
  prototype.name = name
  prototype.hidden = true
  return util.no_resources(prototype, 0.1)
end

-- Copy a still frame from a vanilla sprite/animation layer. The sprite sheet
-- itself stays at its __base__ path. frame_count/line_length are reset so only
-- the first frame is used; repeat_count belongs to animated layers.
function util.still(layer)
  local sprite = {}
  for _, key in ipairs({
    "filename",
    "priority",
    "flags",
    "width",
    "height",
    "size",
    "x",
    "y",
    "scale",
    "shift",
    "tint",
    "apply_runtime_tint",
    "blend_mode",
    "draw_as_shadow",
    "draw_as_glow",
  }) do
    if layer[key] ~= nil then
      sprite[key] = table.deepcopy(layer[key])
    end
  end
  sprite.frame_count = 1
  sprite.line_length = 1
  return sprite
end

function util.still_layers(layers, first, last)
  local sprites = {}
  for index = first or 1, last or #layers do
    sprites[#sprites + 1] = util.still(layers[index])
  end
  return sprites
end

return util
