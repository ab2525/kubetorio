-- Namespace district tiles: concrete plot plus a hazard-striped border.
-- Both are cloned from vanilla terrain and keep vanilla graphics by path.

local util = require("prototypes.util")

local plot = util.clone_tile("concrete", "kt-district-concrete")
plot.map_color = { r = 0.24, g = 0.26, b = 0.30 }

local border = util.clone_tile("hazard-concrete-left", "kt-district-border")
border.next_direction = nil
border.transition_merges_with_tile = "kt-district-concrete"

local border_right = util.clone_tile("hazard-concrete-right", "kt-district-border-right")
border_right.next_direction = nil
border_right.transition_merges_with_tile = "kt-district-concrete"

data:extend({ plot, border, border_right })
