# S4 — Pod prototype: assembling machine vs `simple-entity-with-owner`

Date: 2026-12-02 · Ticket: KUB-26 · Factorio: **2.0.77** (build 84539,
mac-arm64 native headless server on an Apple M3 Pro, 18 GB RAM, no client)

## Question

Spec §7.1 proposes two pod prototypes and asks M0 to pick one:

- **(a)** an assembling machine with a void energy source and a hidden,
  ingredient-free recipe, so the working animation runs natively;
- **(b)** `simple-entity-with-owner` with one graphic variation per state.

Place 5,000 of each on a headless server, measure UPS, and prefer (a) if it
works (§12 M0 S4). The budget in §10 is **55+ UPS with 5,000 pod entities and
one client**.

## Answer

**Use (a). It works.** All 5,000 machines report `entity_status.working` and
`is_crafting()`, their `crafting_progress` advances, and the native working
animation therefore runs without any per-tick Lua. `disabled_by_script` stops
the animation and freezes progress, which covers the non-running phases in
§4.3. At 5,000 entities the live headless server holds the 60 UPS cap for both
candidates; the update-only benchmark leaves (a) with roughly 3,600 UPS of
headroom versus 60 required.

(b) is marginally cheaper to update and its variations work, but it is static:
state changes need Lua and it has no native working animation. The spec says to
prefer (a), and the cost difference is irrelevant at the 55 UPS budget.

## Candidates

`test/spikes/s4-pod-prototype.sh` builds a temporary `s4probe` mod with both
prototypes. Neither is added to `mod/kubetorio`; the production prototype is
implemented by the pod-rendering ticket.

### (a) `s4-pod-assembler`

Cloned from `assembling-machine-2` with the relevant changes:

```lua
asm.minable = nil
asm.fixed_recipe = "s4-pod-recipe"
asm.crafting_categories = {"s4-pod"}
asm.crafting_speed = 1
asm.energy_source = {type = "void"}
asm.energy_usage = "100kW"
asm.module_slots = 0
asm.allowed_effects = {}
asm.fluid_boxes = nil
asm.circuit_connector = nil
```

The recipe is hidden, enabled, has `ingredients = {}`, `results = {}` and
`energy_required = 1`. The machine therefore crafts forever with no input,
output or power network, and `fixed_recipe` keeps players from changing it.
`disabled_by_script = true` puts it in `entity_status.disabled_by_script` and
freezes `crafting_progress`; setting it back to `false` resumes crafting.

### (b) `s4-pod-simple`

Cloned from `simple-entity-with-owner`, with the assembling-machine-2 body and
shadow borrowed as still sprites, a 3×3 collision box, and five `pictures`
variations: running (untinted), pending (yellow), error (red), succeeded (dark
green) and failed (dark red). `random_variation_on_create = false`; the probe
sets `graphics_variation` explicitly. All five variations were instantiated
(1,000 entities each).

## Method

The probe uses a temporary mod, save and user-data directory and a loopback-only
headless server with `auto_pause = false` and autosave off. It:

1. generates a fixed chunk area around the origin;
2. places 5,000 entities on a 4-tile grid (100 × 50), each variant in a fresh
   map state, and verifies the engine state;
3. measures live UPS as `game.tick` delta over a 30 s wall-clock sample;
4. saves the map and runs `factorio --benchmark` for 6,000 ticks × 5 runs,
   reporting the median update time and the uncapped updates per second.

The empty map is the baseline. The benchmark is update-only: it has no client,
no rendering and no network replication, so it measures simulation headroom,
not the full §10 budget.

Run it with:

```sh
FACTORIO_BIN=/path/to/factorio test/spikes/s4-pod-prototype.sh
```

## Results

### Live headless server (30 s sample, no client)

| Map state | Entities | Ticks | Seconds | UPS |
|---|---:|---:|---:|---:|
| empty baseline | 0 | 1801 | 30.02 | 60.00 |
| (b) simple-entity-with-owner | 5,000 | 1800 | 30.00 | 59.99 |
| (a) assembling machine | 5,000 | 1801 | 30.02 | 60.00 |

All three sit at the 60 UPS server cap. For (a), all 5,000 machines were
`working` and `is_crafting()`, `crafting_progress` advanced, and disabling them
froze progress (`freeze_ok=true`).

### Update throughput (`--benchmark`, 6,000 ticks × 5)

| Map state | Run times (ms) | Median (ms) | ms/tick | Max UPS |
|---|---|---:|---:|---:|
| empty baseline | 1186.787, 1195.563, 1207.050, 1256.367, 1256.176 | 1207.050 | 0.201 | 4,971 |
| (b) simple-entity-with-owner | 1126.227, 1161.445, 1129.201, 1107.249, 1173.542 | 1129.201 | 0.188 | 5,313 |
| (a) assembling machine | 1949.987, 1720.281, 1671.510, 1666.121, 1668.817 | 1671.510 | 0.279 | 3,590 |

"Max UPS" is the uncapped benchmark rate, not the live server rate. (a) costs
about 0.08 ms/tick more than (b) at 5,000 entities, but a 60 UPS server has a
16.67 ms/tick budget, so both have orders-of-magnitude headroom.

## Consequences

- The production pod prototype should clone an assembling machine with a void
  energy source and a hidden, ingredient-free fixed recipe. The graphics tier
  (assembler 1/2/3) and phase handling are the pod-rendering ticket's scope.
- The native working animation covers "Running, all containers ready". Other
  phases need `disabled_by_script` plus the badges/overlays in §4.3; an
  assembling machine has no `graphics_variation`, so phase art is not a
  prototype variation. The per-state badge/tint mechanism is not decided here.
- These are headless, zero-client numbers on the local Mac. The one-client
  replication cost is S2's question and the full 55 UPS budget is enforced in
  M6 on the pinned Linux image.