-- Player tools. The inspect selection tool and context terminal shortcut are
-- stubs in M1: their prototypes exist so later milestones can bind behavior
-- without adding new item/shortcut types.

local inspect_tool = table.deepcopy(data.raw["selection-tool"]["selection-tool"])
inspect_tool.name = "kt-inspect-tool"
inspect_tool.icon = "__base__/graphics/icons/blueprint.png"
inspect_tool.hidden = true
inspect_tool.flags = { "not-stackable", "spawnable" }
inspect_tool.stack_size = 1
inspect_tool.select = {
  border_color = { r = 0.2, g = 0.8, b = 1.0 },
  mode = { "any-entity" },
  cursor_box_type = "entity",
}
inspect_tool.alt_select = {
  border_color = { r = 1.0, g = 0.8, b = 0.2 },
  mode = { "any-entity" },
  cursor_box_type = "entity",
}

data:extend({
  {
    type = "custom-input",
    name = "kt-context-terminal",
    key_sequence = "ALT + K",
    consuming = "none",
  },
  {
    type = "shortcut",
    name = "kt-context-terminal",
    action = "lua",
    associated_control_input = "kt-context-terminal",
    localised_name = { "shortcut.kt-context-terminal" },
    icon = "__base__/graphics/icons/shortcut-toolbar/mip/alt-mode-x56.png",
    icon_size = 56,
    small_icon = "__base__/graphics/icons/shortcut-toolbar/mip/alt-mode-x24.png",
    small_icon_size = 24,
    style = "blue",
  },
  inspect_tool,
})
