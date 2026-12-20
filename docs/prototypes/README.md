# Prototype catalog

KUB-36, spec §4.2, §7.1 and §12 M1. Every Kubetorio world object is a `kt-*`
prototype cloned from vanilla at data load time. No vanilla image is copied
into the mod: the clone keeps the `__base__` (or other vanilla mod) path, so
the client uses the graphics from its own installation.

The prototypes are cosmetic and script-created. They are hidden, have no
build item or recipe, need no power, fluid, ingredient or other resource, and
are minable with **no mining result**. The last point is deliberate:
`minable = { mining_time = ... }` raises `on_player_mined_entity` with an
empty buffer, while `minable = nil` would make the entity unminable (spike
S8). `kt-pod` uses the assembling-machine variant chosen by spike S4.

All listed prototypes are loaded and checked by
`test/e2e/kt-prototypes.sh` on the pinned Factorio 2.1.25 headless image.

## World overview

![Kubetorio prototype overview: district plot, border, node, workload line and warehouse strip](overview.png)

A namespace district plot with a hazard border, a Node Yard building, a
workload header with pods, the service hub, feed belt and endpoint inserters,
and a warehouse strip with the two chests and the PVC tank.

## District tiles

![Namespace district concrete and hazard border](district.png)

| Prototype | Vanilla source | Use |
|---|---|---|
| `kt-district-concrete` | `concrete` | Namespace plot floor; tinted at runtime by the bridge. |
| `kt-district-border` | `hazard-concrete-left` | Hazard-striped plot boundary. |
| `kt-district-border-right` | `hazard-concrete-right` | Opposite stripe direction for the other edges. |

The clones keep vanilla transitions and walking behavior but have no
`placeable_by` item, no `next_direction`, and no mining result.

## Node

![kt-node](node.png)

| Prototype | Type | Vanilla source | Notes |
|---|---|---|---|
| `kt-node` | `simple-entity-with-owner` | `oil-refinery` | 5×5 static Node Yard building. Condition lamps, capacity bars and cordon hazard tiles are added by later milestones. |

## Workload line

![Workload header, pods, service hub, belt and inserters](workload.png)

| Prototype | Type | Vanilla source | Notes |
|---|---|---|---|
| `kt-workload-header` | `simple-entity-with-owner` | `assembling-machine-1` | Static header at the start of an assembly line. |
| `kt-cronjob-header` | `simple-entity-with-owner` | `assembling-machine-1` | CronJob header; the bridge supplies the `clock` badge and schedule label. |
| `kt-pod` | `assembling-machine` | `assembling-machine-2` | Tier-2 alias kept for fixture compatibility. |
| `kt-pod-1` | `assembling-machine` | `assembling-machine-1` | Pod graphic tier 1 (CPU request up to one core). |
| `kt-pod-2` | `assembling-machine` | `assembling-machine-2` | Pod graphic tier 2 (over one, up to two cores). |
| `kt-pod-3` | `assembling-machine` | `assembling-machine-3` | Pod graphic tier 3 (over two cores). |
| `kt-job` | `assembling-machine` | `assembling-machine-1` | One-shot Job machine; bridge status drives completion. |
| `kt-service-hub` | `simple-entity-with-owner` | `roboport` | Static hub for a Service's feed belt. |
| `kt-belt` | `transport-belt` | `transport-belt` | Native belt animation; no underground/upgrade links. |
| `kt-inserter` | `inserter` | `inserter` | Native inserter animation with a void energy source. |

`kt-pod` uses the hidden recipe category `kt-pod` and the hidden recipe
`kt-pod-recipe`. The recipe has `ingredients = {}` and `results = {}`, and the
machine uses `fixed_recipe`, so it crafts continuously without input or
output. The native working animation needs no per-tick Lua. Later phases set
`disabled_by_script`, which freezes both the animation and
`crafting_progress`; the prototype test checks both behaviours.

The tiered `kt-pod-1`, `kt-pod-2` and `kt-pod-3` prototypes share that same
recipe and footprint. `internal/render` selects the tier from the pod's
effective CPU request; `kt-job` reuses the machinery for a one-shot Job. The
CronJob header uses `kt-cronjob-header` and carries the bridge-formatted
schedule and `clock` badge.

## Visual quick-reference

Start with the [five-page visual vocabulary PDF](../visual-vocabulary/kubetorio-visual-quick-reference.pdf)
when you need to read the M1 three-district fixture: district/hazard border,
Node Yard, workload header versus repeated pods, service hub, endpoint
inserters, feed/belt cue, warehouse objects and the fixture's basic badge
meanings. Page 5 is a closed-book self-check for a later KUB-43 retest.

The editable source, repository-local evidence images and regeneration notes
are in [visual-vocabulary/](../visual-vocabulary/). Regenerate with
`make visual-guide` (Python 3 + Pillow). The guide is learning material, not
an M1 gate sign-off.

## Warehouse strip

![ConfigMap chest, Secret chest and PVC tank](logistics.png)

| Prototype | Type | Vanilla source | Kubernetes meaning |
|---|---|---|---|
| `kt-chest-config` | `container` | `wooden-chest` | ConfigMap. Metadata only; the mod never fetches Secret data. |
| `kt-chest-secret` | `container` | `steel-chest` | Secret. |
| `kt-tank` | `storage-tank` | `storage-tank` | PersistentVolumeClaim; starts empty. |

## Cosmetic effects

| Prototype | Type | Use |
|---|---|---|
| `kt-cosmetic-fire` | `fire` | `CrashLoopBackOff` flame. It clones the vanilla fire animation with zero damage, no spread, smoke, burnt patches or pollution, and a long lifetime; the mod owns and removes it as the badge changes. |

## Badge sprites

![Kubetorio badge sprite sheet](badges.png)

All badges are 64×64 sprite prototypes with the `gui-icon` flag, scaled to
half size for world overlays. They reference base-game signal icons.

| Prototype | Icon | Intended state |
|---|---|---|
| `kt-badge-ready` | green check | Running, all containers ready. |
| `kt-badge-not-ready` | yellow signal | Running, not ready. |
| `kt-badge-pending` | clock | Pending, unscheduled / no node. |
| `kt-badge-waiting` | hourglass | Pending, pulling or creating. |
| `kt-badge-image-error` | exclamation mark | `ImagePullBackOff` / `ErrImagePull`. |
| `kt-badge-crash-loop` | fire | `CrashLoopBackOff`. |
| `kt-badge-clock` | clock | CronJob schedule header. |
| `kt-badge-terminating` | recycle | Terminating / deconstruction. |
| `kt-badge-succeeded` | green check | Succeeded. |
| `kt-badge-failed` | deny | Failed. |
| `kt-badge-disconnected` | no entry | Node NotReady / Unknown. |
| `kt-badge-container` | stack size | Container count marker. |
| `kt-badge-oom` | skull | OOMKilled (last termination). |
| `kt-badge-new-revision` | star | New-revision pod during a rollout; the mod also tints the machine. |

## Player tools (stubs)

| Prototype | Type | Notes |
|---|---|---|
| `kt-inspect-tool` | `selection-tool` | Hidden, spawnable, selects any entity. Area-selection behavior is M3. |
| `kt-context-terminal` | `shortcut` | `action = "lua"`, blue style, default key `ALT + K`; the matching custom input exists so M4 can bind the terminal. |

## Startup setting

`settings.lua` defines `kubetorio-protocol-version` as a startup
`string-setting` with default `1.0`. `control.lua` reports that value in
`/kt-hello`; the bridge accepts minor differences and refuses a different
major version. Use `major.minor` when overriding it. The setting is startup
scoped, so changing it requires a server restart.

## Regenerating the screenshots

The images were captured on 2026-12-05 with the pinned 2.1.25 headless
server and the matching Steam client. The scene is a lab-tile catalog surface
with one of each prototype, short text labels, and a separate badge-gallery
surface; each image was taken with `game.take_screenshot` from the connected
client (the headless test server cannot render). The catalog is documentation
evidence, not a runtime dependency.
