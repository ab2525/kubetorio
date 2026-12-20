#!/usr/bin/env bash
# Load the production mod in the pinned headless server and assert every
# kt-* prototype from KUB-36 exists, is script-placeable, has no mining result
# and no build item. The pod is checked for native crafting from its void
# energy source and for the disabled_by_script freeze used by later phases.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
IMAGE="${KUBETORIO_FACTORIO_IMAGE:-kubetorio-factorio:dev}"
MOD_VERSION="$(awk -F'"' '/"version"[[:space:]]*:/ {print $4; exit}' "$ROOT/mod/kubetorio/info.json")"
MOD_ZIP="${KUBETORIO_MOD_ZIP:-$ROOT/dist/kubetorio_${MOD_VERSION}.zip}"

if [ ! -f "$MOD_ZIP" ]; then
  echo "mod zip not found: $MOD_ZIP (run make mod-zip)" >&2
  exit 1
fi

TMP="$(mktemp -d "${TMPDIR:-/tmp}/kubetorio-prototypes.XXXXXX")"
cleanup() {
  rm -rf "$TMP"
}
trap cleanup EXIT

mkdir -p "$TMP/mods/kt-prototype-test/scenarios/prototypes" "$TMP/home"
cp "$MOD_ZIP" "$TMP/mods/"

cat > "$TMP/mods/kt-prototype-test/info.json" <<'EOF'
{
  "name": "kt-prototype-test",
  "version": "0.0.1",
  "title": "Kubetorio prototype check",
  "author": "kubetorio",
  "factorio_version": "2.1",
  "dependencies": ["base >= 2.1", "kubetorio >= 0.0.1"]
}
EOF

cat > "$TMP/mods/mod-list.json" <<'EOF'
{"mods":[
  {"name":"base","enabled":true},
  {"name":"kubetorio","enabled":true},
  {"name":"kt-prototype-test","enabled":true},
  {"name":"elevated-rails","enabled":false},
  {"name":"quality","enabled":false},
  {"name":"recycler","enabled":false},
  {"name":"space-age","enabled":false}
]}
EOF

cat > "$TMP/config.ini" <<'EOF'
[path]
read-data=/opt/factorio/data
write-data=/work/home
EOF

cat > "$TMP/mods/kt-prototype-test/scenarios/prototypes/control.lua" <<'EOF'
local failures = {}
local pod
local observed_progress

local function check(condition, message)
  if not condition then
    failures[#failures + 1] = message
    print("KT_PROTO_FAIL " .. message)
  end
end

local function mineable_without_products(prototype, name)
  local mineable = prototype.mineable_properties
  check(mineable ~= nil, name .. " must be minable, not minable=nil")
  if mineable then
    local products = mineable.products or {}
    check(#products == 0, name .. " must have no mining product")
  end
end

local function no_place_item(prototype, name)
  local items = prototype.items_to_place_this
  check(items == nil or #items == 0, name .. " must not need a build item")
end

script.on_init(function()
  local ok, err = pcall(function()
    check(settings.startup["kubetorio-protocol-version"].value == "1.0",
      "protocol startup setting default")

    local entities = {
      { name = "kt-node", kind = "simple-entity-with-owner" },
      { name = "kt-pod", kind = "assembling-machine" },
      { name = "kt-pod-1", kind = "assembling-machine" },
      { name = "kt-pod-2", kind = "assembling-machine" },
      { name = "kt-pod-3", kind = "assembling-machine" },
      { name = "kt-job", kind = "assembling-machine" },
      { name = "kt-workload-header", kind = "simple-entity-with-owner" },
      { name = "kt-cronjob-header", kind = "simple-entity-with-owner" },
      { name = "kt-service-hub", kind = "simple-entity-with-owner" },
      { name = "kt-belt", kind = "transport-belt" },
      { name = "kt-inserter", kind = "inserter" },
      { name = "kt-chest-config", kind = "container" },
      { name = "kt-chest-secret", kind = "container" },
      { name = "kt-tank", kind = "storage-tank" },
    }
    local surface = game.surfaces.nauvis
    surface.request_to_generate_chunks({ 0, 0 }, 4)
    surface.force_generate_chunk_requests()

    for index, spec in ipairs(entities) do
      local prototype = prototypes.entity[spec.name]
      check(prototype ~= nil, spec.name .. " entity prototype exists")
      if prototype then
        check(prototype.type == spec.kind,
          spec.name .. " has type " .. spec.kind .. ", got " .. prototype.type)
        mineable_without_products(prototype, spec.name)
        no_place_item(prototype, spec.name)

        local entity = surface.create_entity({
          name = spec.name,
          position = { (index - 5) * 6, 0 },
          force = "player",
        })
        check(entity ~= nil and entity.valid, spec.name .. " can be created by script")
        if spec.name == "kt-pod" then
          pod = entity
        end
      end
    end

    for _, name in ipairs({ "kt-district-concrete", "kt-district-border", "kt-district-border-right" }) do
      local prototype = prototypes.tile[name]
      check(prototype ~= nil, name .. " tile prototype exists")
      if prototype then
        mineable_without_products(prototype, name)
      end
    end

    surface.set_tiles({
      { name = "kt-district-concrete", position = { 0, 4 } },
      { name = "kt-district-border", position = { 1, 4 } },
      { name = "kt-district-border-right", position = { 2, 4 } },
    })
    check(surface.get_tile(0, 4).name == "kt-district-concrete", "district concrete places")
    check(surface.get_tile(1, 4).name == "kt-district-border", "district border places")
    check(surface.get_tile(2, 4).name == "kt-district-border-right", "district border-right places")

    for _, name in ipairs({
      "kt-badge-ready",
      "kt-badge-not-ready",
      "kt-badge-pending",
      "kt-badge-waiting",
      "kt-badge-image-error",
      "kt-badge-crash-loop",
      "kt-badge-clock",
      "kt-badge-terminating",
      "kt-badge-succeeded",
      "kt-badge-failed",
      "kt-badge-disconnected",
      "kt-badge-container",
      "kt-badge-oom",
      "kt-badge-new-revision",
    }) do
      local draw_ok, sprite = pcall(function()
        return rendering.draw_sprite({
          sprite = name,
          surface = game.surfaces.nauvis,
          target = { 0, 0 },
          x_scale = 0.1,
          y_scale = 0.1,
        })
      end)
      check(draw_ok and sprite ~= nil and sprite.valid, name .. " is a valid sprite")
      if draw_ok and sprite ~= nil and sprite.valid then
        sprite.destroy()
      end
    end

    check(prototypes.item["kt-inspect-tool"] ~= nil, "kt-inspect-tool item exists")
    check(prototypes.shortcut["kt-context-terminal"] ~= nil,
      "kt-context-terminal shortcut exists")

    local fire = prototypes.entity["kt-cosmetic-fire"]
    check(fire ~= nil and fire.type == "fire", "kt-cosmetic-fire is a fire prototype")
    local fire_entity = surface.create_entity({
      name = "kt-cosmetic-fire",
      position = { 0, 8 },
      force = "player",
    })
    check(fire_entity ~= nil and fire_entity.valid, "kt-cosmetic-fire can be created by script")
    if fire_entity ~= nil and fire_entity.valid then
      fire_entity.destroy()
    end

    local recipe = prototypes.recipe["kt-pod-recipe"]
    check(recipe ~= nil, "kt-pod-recipe exists")
    if recipe then
      check(#recipe.ingredients == 0, "pod recipe has no ingredients")
      check(#recipe.products == 0, "pod recipe has no products")
    end
    check(pod ~= nil and pod.valid, "pod entity created")
  end)
  if not ok then
    print("KT_PROTO_ERROR " .. tostring(err))
    script.finish_test(false)
  end
end)

script.on_event(defines.events.on_tick, function(event)
  if event.tick == 10 then
    check(pod ~= nil and pod.valid, "pod survives to tick 10")
    if pod ~= nil and pod.valid then
      check(pod.is_crafting(), "pod natively crafts its fixed recipe")
      check(pod.status == defines.entity_status.working, "pod status is working")
      observed_progress = pod.crafting_progress
    end
  elseif event.tick == 20 then
    if pod ~= nil and pod.valid then
      check(pod.crafting_progress ~= observed_progress, "pod crafting_progress advances")
      pod.disabled_by_script = true
      observed_progress = pod.crafting_progress
    end
  elseif event.tick == 30 then
    if pod ~= nil and pod.valid then
      check(pod.crafting_progress == observed_progress,
        "disabled_by_script freezes pod crafting_progress")
      pod.disabled_by_script = false
    end
  elseif event.tick == 40 then
    if #failures == 0 then
      print("KT_PROTO_OK 14 entities, 3 tiles, 14 badges, cosmetic fire, tools, setting and pod animation")
    else
      print("KT_PROTO_FAILED " .. #failures .. " check(s)")
    end
    script.finish_test(#failures == 0)
  end
end)
EOF

set +e
output="$(docker run --rm --platform linux/amd64 \
  -v "$TMP:/work" \
  --entrypoint /opt/factorio/bin/x64/factorio \
  "$IMAGE" \
  --config /work/config.ini \
  --mod-directory /work/mods \
  --test-scenario kt-prototype-test/prototypes \
  --test-ticks 120 2>&1)"
status=$?
set -e

printf '%s\n' "$output"

if [ "$status" -ne 0 ]; then
  echo "prototype test exited $status" >&2
  exit "$status"
fi
if ! printf '%s\n' "$output" | grep -q 'KT_PROTO_OK'; then
  echo "prototype test did not report success" >&2
  exit 1
fi

echo "kt-prototypes OK"
