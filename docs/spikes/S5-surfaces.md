# S5 — surfaces, teleport, remote view and chunk charting

Date: 2026-12-04 · Ticket: KUB-27 · Factorio: **2.0.77** (build 84539)

## Question

Spec §4.1 and §7.2 assume one surface per kubecontext with lab tiles and
permanent daylight, teleport-based navigation, and a generate-then-chart step
before drawing. §12 M0 S5 asks whether the APIs behave that way, what an XL
16×16-chunk plot costs, and whether 2.0 remote view can look at another
context without teleporting.

## Method

The throwaway harness is `test/spikes/s5-surfaces/`:

- `mod/s5probe/` registers RCON-only `/s5-ping`, `/s5-players`, `/s5-run` and
  `/s5-result` commands;
- `rcon.py` is a small standard-library RCON client;
- `run.sh` boots the pinned `kubetorio-factorio:dev` image with a temporary
  mod directory, runs the probe, and checks the result. It does not touch the
  Kubetorio mod, the bridge or the deployment.

The server ran as `linux/amd64` under OrbStack on an Apple M3 Pro. Player,
screenshot, remote-view and chart-timing checks used the native 2.0.77 macOS
client connected to that server. The client had `s5probe` enabled. Server and
client were both 2.0.77; the client was on the Steam `2.0.77` beta branch.

Run the headless part with:

```sh
make image
test/spikes/s5-surfaces/run.sh
```

For the player/chart part, put `test/spikes/s5-surfaces/mod/s5probe` in the
client's `mods/` directory, enable it, connect to `127.0.0.1:34198`, and run
with `S5_WAIT_PLAYER=120`. The server's temporary settings disable user
verification and use an empty game password so a local client can join.

## Findings

### 1. Lab tiles and always-day work

`game.create_surface(name)` returns a surface on which both properties are
writable before any chunk is generated:

```lua
surface.generate_with_lab_tiles = true
surface.always_day = true
```

New chunks then use `lab-dark-1` tiles. With `always_day`, `darkness` is 0.
Two surfaces (`kt:s5-alpha`, `kt:s5-beta`) were created this way. The probe
also paints a distinct centre patch on each so a screenshot can identify the
current view.

One 2.0.77 quirk matters for layout: on a lab-tile surface a generation
request is expanded by three chunks on every side. A radius-0 request around
one chunk produced a 7×7 area; radius 4 produced 15×15. On a normal Nauvis
surface the same radius-0 request produced exactly one chunk. Treat the
observed lab expansion as a 2.0.77 behaviour and verify with
`is_chunk_generated` rather than assuming a request size.

For an exact 16×16-chunk plot (chunks −7..8 on both axes), the probe queues
four radius-4 requests centred on chunks (0,0), (1,0), (0,1) and (1,1), then
calls `force_generate_chunk_requests()` once. The union is exactly 256 chunks,
with no generated chunks outside the plot.

### 2. Teleport moves the character and switches the map view

`player.teleport({x = 5, y = 5}, surface)` returns `true`. The player's
`surface`, `position` and `character` all move to the target, and the
client view follows.

The probe took client screenshots through `game.take_screenshot` with
`by_player` after each teleport. The centre-patch colours changed with the
surface: the dark lab patch on `kt:s5-alpha` and the white lab patch on
`kt:s5-beta` produced different images (mean colours about RGB 33 and 143 in
the final run). `player.surface` changed from `kt:s5-alpha` to `kt:s5-beta`
between the two shots, so both the API state and the rendered view confirm
the map switch.

A fresh `--create` map joins a player into the freeplay cutscene
(`controller_type == defines.controllers.cutscene`). The probe calls
`player.exit_cutscene()` and, if needed, `player.create_character()` before
teleporting. That setup belongs to the throwaway harness, not to Kubetorio's
normal spawn path.

### 3. Remote view crosses surfaces, but is not a free navigation mode

`set_controller` accepts a remote surface and position:

```lua
player.set_controller({
  type = defines.controllers.remote,
  surface = alpha,
  position = {x = 40, y = 40},
})
```

This works while the character is on another surface. `player.surface` and
`player.position` become the remote target, `controller_type` becomes
`defines.controllers.remote` (7), and the character stays on its original
surface. The client view follows the remote controller, so 2.0 remote view
can look at another context without teleporting.

The exit path has a sharp edge: calling
`set_controller({type = defines.controllers.character, character = ...})`
while the remote controller is on a different surface errors with
"LuaEntity belongs to surface … but a LuaEntity belonging to surface … was
expected." The remote controller must first be moved back to the character's
surface, then the character controller can be restored. The probe does exactly
that and returns to the original surface.

**Recommendation:** do not use remote view for Kubetorio's primary context
switching. Teleport is the simpler mental model and keeps `player.surface`,
the character and the rendered view on one surface. If a read-only "peek"
feature is added later, remote view is viable, but the mod must:

- use `player.character.surface`, not `player.surface`, for the player's
  physical location while remote;
- track and restore the controller through the character's surface; and
- treat remote view as a separate camera mode, not as presence in a context.

### 4. Generation is blocking; charting is not

`surface.request_to_generate_chunks(position, radius)` only queues a request.
`surface.force_generate_chunk_requests()` blocks and generates all queued
chunks on that surface. `force.chart(surface, area)` queues chart work and
returns immediately; `force.is_chunk_charted(surface, chunk)` and the
`on_chunk_charted` event report completion.

Timings for the exact 256-chunk plot, measured with `game.create_profiler()`
in the probe (one client connected, 60 UPS):

| Step | Server-side time |
|---|---:|
| Four `request_to_generate_chunks` calls | about 1–3 ms |
| `force_generate_chunk_requests` | about 47–68 ms in repeat runs |
| `force.chart` call itself | about 0.02–0.04 ms |
| Chart completion (`on_chunk_charted`, 256 events) | 24 ticks ≈ 400 ms |

An earlier run while other probe containers were active took 149 ms for the
same generation, so the generation number is host-load dependent. The shape
is stable: generation is a blocking sub-100 ms operation in the quiet runs,
while chart completion is spread over ticks and must not be awaited in one
Lua call.

Charting also depends on a connected player. With no connected player on the
force, `force.chart` returned normally but `is_chunk_charted` stayed false for
all 256 chunks after another 128 ticks. With one connected player on the same
server, the same chart request completed and raised 256 `on_chunk_charted`
events in 24 ticks. This was reproduced on the probe server and on the dev
server.

### 5. The generate/chart rule is practical, not an API error

The spec says entities cannot be placed on ungenerated chunks and map tags
cannot be added to uncharted ones. The 2.0.77 calls do **not** raise:

- `surface.create_entity` on an ungenerated chunk returned a valid entity,
  but `is_chunk_generated` stayed false and the tile at the position was
  `out-of-map`;
- `force.add_chart_tag` on an uncharted chunk returned a `LuaCustomChartTag`
  and `find_chart_tags` found it, while `is_chunk_charted` stayed false.

So the failure mode is not an exception; it is a world object in an
ungenerated/out-of-map location and a chart tag that is not visible on a
charted map. The operational rule still holds: generate the zone and wait for
its chart before drawing entities or tags.

## Consequences

- `generate_with_lab_tiles` and `always_day` are confirmed for context
  surfaces. Account for the lab request expansion and verify generated chunks
  explicitly.
- `player.teleport` is the V1 context-switch primitive. Remote view is
  technically capable but stays out of V1 navigation.
- Generate once per zone with `request_to_generate_chunks` +
  `force_generate_chunk_requests`, not once per entity. On lab tiles use a
  request pattern that covers the zone and verify the exact chunks.
- Chart once per zone with `force.chart`, then wait for `on_chunk_charted` (or
  poll `is_chunk_charted`) before adding map tags. Do not assume the chart
  call is synchronous.
- Defer chart-dependent drawing while the force has no connected players;
  chart requests did not advance in that state on 2.0.77. Chart when a player
  joins, then draw.
- Budget: roughly 0.2–0.6 ms per lab chunk for blocking generation and
  ~1.6 ms per chunk of asynchronous chart time (24 ticks for 256 chunks).
  Re-measure on the CI host if these become gate thresholds.