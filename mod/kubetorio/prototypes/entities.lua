-- Static and cosmetic kt-* entities. All are script-created by the render
-- path; none has an item recipe, a mining result, or a power/fluid/resource
-- input. Vanilla graphics are referenced from data.raw at load time.

local util = require("prototypes.util")

local entities = {}

-- Node: a large Node Yard building. Borrow the refinery's 5x5 shell; the
-- condition lamps and capacity bars are rendered by later milestones.
local refinery = data.raw["assembling-machine"]["oil-refinery"]
local node = util.clone_entity("simple-entity-with-owner", "simple-entity-with-owner", "kt-node", 1.0)
node.icon = "__base__/graphics/icons/oil-refinery.png"
node.collision_box = table.deepcopy(refinery.collision_box)
node.selection_box = table.deepcopy(refinery.selection_box)
node.picture = {
  layers = util.still_layers(refinery.graphics_set.animation.south.layers),
}
node.pictures = nil
entities[#entities + 1] = node

-- Pod: spike S4 chose an assembling machine with a void energy source and a
-- hidden, ingredient-free fixed recipe. The native working animation shows a
-- Running pod without per-tick Lua; disabled_by_script freezes other phases.
local pod = util.clone_entity("assembling-machine", "assembling-machine-2", "kt-pod", 0.5)
pod.icon = "__base__/graphics/icons/assembling-machine-2.png"
pod.crafting_categories = { "kt-pod" }
pod.crafting_speed = 1
pod.energy_source = { type = "void" }
pod.energy_usage = "100kW"
pod.fixed_recipe = "kt-pod-recipe"
pod.module_slots = 0
pod.allowed_effects = {}
pod.fluid_boxes = nil
pod.fluid_boxes_off_when_no_fluid_recipe = nil
pod.icons_positioning = nil
entities[#entities + 1] = pod

-- Workload header: static assembling-line header in front of the pod row.
local assembler1 = data.raw["assembling-machine"]["assembling-machine-1"]
local header = util.clone_entity("simple-entity-with-owner", "simple-entity-with-owner", "kt-workload-header", 0.5)
header.icon = "__base__/graphics/icons/assembling-machine-1.png"
header.collision_box = table.deepcopy(assembler1.collision_box)
header.selection_box = table.deepcopy(assembler1.selection_box)
header.picture = {
  layers = util.still_layers(assembler1.graphics_set.animation.layers),
}
header.pictures = nil
entities[#entities + 1] = header

-- Service hub: a static roboport-style hub for a service's feed belt.
local roboport = data.raw.roboport.roboport
local hub = util.clone_entity("simple-entity-with-owner", "simple-entity-with-owner", "kt-service-hub", 0.5)
hub.icon = "__base__/graphics/icons/roboport.png"
hub.collision_box = table.deepcopy(roboport.collision_box)
hub.selection_box = table.deepcopy(roboport.selection_box)
hub.picture = {
  layers = {
    util.still(roboport.base.layers[1]),
    util.still(roboport.base.layers[2]),
    util.still(roboport.base_animation),
  },
}
hub.pictures = nil
entities[#entities + 1] = hub

-- Logistics row. The belt and inserter keep their native animation; neither
-- needs electricity or an item to exist.
local belt = util.clone_entity("transport-belt", "transport-belt", "kt-belt", 0.1)
belt.icon = "__base__/graphics/icons/transport-belt.png"
belt.related_underground_belt = nil
entities[#entities + 1] = belt

local inserter = util.clone_entity("inserter", "inserter", "kt-inserter", 0.1)
inserter.icon = "__base__/graphics/icons/inserter.png"
inserter.energy_source = { type = "void" }
entities[#entities + 1] = inserter

-- Warehouse strip. ConfigMap is the wooden chest; Secret is the steel chest.
local config_chest = util.clone_entity("container", "wooden-chest", "kt-chest-config", 0.2)
config_chest.icon = "__base__/graphics/icons/wooden-chest.png"
entities[#entities + 1] = config_chest

local secret_chest = util.clone_entity("container", "steel-chest", "kt-chest-secret", 0.2)
secret_chest.icon = "__base__/graphics/icons/steel-chest.png"
entities[#entities + 1] = secret_chest

-- PVC storage tank. It starts empty; no fluid is required for it to exist.
local tank = util.clone_entity("storage-tank", "storage-tank", "kt-tank", 0.5)
tank.icon = "__base__/graphics/icons/storage-tank.png"
entities[#entities + 1] = tank

data:extend({
  {
    type = "recipe-category",
    name = "kt-pod",
  },
  {
    type = "recipe",
    name = "kt-pod-recipe",
    categories = { "kt-pod" },
    enabled = true,
    hidden = true,
    icon = "__base__/graphics/icons/assembling-machine-2.png",
    energy_required = 1,
    ingredients = {},
    results = {},
  },
})

data:extend(entities)
