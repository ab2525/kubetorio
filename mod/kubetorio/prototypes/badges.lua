-- Badge sprites used by the render and inspect milestones. Each badge is a
-- sprite prototype backed by a vanilla icon path; no image assets are
-- redistributed with the mod.

local badges = {
  ["kt-badge-ready"] = "__base__/graphics/icons/signal/signal-checked-green.png",
  ["kt-badge-not-ready"] = "__base__/graphics/icons/signal/signal_yellow.png",
  ["kt-badge-pending"] = "__base__/graphics/icons/signal/signal-clock.png",
  ["kt-badge-waiting"] = "__base__/graphics/icons/signal/signal-hourglass.png",
  ["kt-badge-image-error"] = "__base__/graphics/icons/signal/signal-exclamation-mark.png",
  ["kt-badge-crash-loop"] = "__base__/graphics/icons/signal/signal-fire.png",
  ["kt-badge-clock"] = "__base__/graphics/icons/signal/signal-clock.png",
  ["kt-badge-terminating"] = "__base__/graphics/icons/signal/signal-recycle.png",
  ["kt-badge-succeeded"] = "__base__/graphics/icons/signal/signal-checked-green.png",
  ["kt-badge-failed"] = "__base__/graphics/icons/signal/signal-deny.png",
  ["kt-badge-disconnected"] = "__base__/graphics/icons/signal/signal-no-entry.png",
  ["kt-badge-container"] = "__base__/graphics/icons/signal/signal-stack-size.png",
  ["kt-badge-oom"] = "__base__/graphics/icons/signal/signal-skull.png",
  ["kt-badge-new-revision"] = "__base__/graphics/icons/signal/signal-star.png",
}

local sprites = {}
local names = {}
for name in pairs(badges) do
  names[#names + 1] = name
end
table.sort(names)
for _, name in ipairs(names) do
  sprites[#sprites + 1] = {
    type = "sprite",
    name = name,
    filename = badges[name],
    size = 64,
    scale = 0.5,
    flags = { "gui-icon" },
  }
end

data:extend(sprites)
