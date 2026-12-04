# S8 — Mined-entity events and same-tick replacement

Date: 2026-12-04 · Ticket: KUB-30 · Factorio: **2.0.77** (build 84539,
mac-arm64 client and headless server, Steam build)

## Question

Spec §12 M0 S8, §6.5 and §7.2: do `on_player_mined_entity`, `on_entity_died`
and `on_marked_for_deconstruction` fire for `kt-*` prototypes that yield no
mining result, and can the mined/dead/marked entity be replaced by a
"terminating" placeholder in the same tick? Verify the event names against
the 2.0 API and drive it headless where possible.

## Answer

**Yes, provided the prototype is minable with no result.** The correct
`kt-*` recipe is:

```lua
minable = {mining_time = 0.5 }  -- no result, no results
```

With that prototype:

- `on_player_mined_entity` fires, its `buffer` is empty, and no
  `on_player_mined_item` fires. No item reaches the player or the ground.
- `on_entity_died` fires with empty `loot`.
- `on_marked_for_deconstruction` fires.
- A placeholder created with `surface.create_entity` at the same position
  inside `on_player_mined_entity` or `on_entity_died` exists immediately and
  survives after the handler, in the same tick.

**`minable = nil` is not equivalent and must not be used.** It makes the
entity impossible to mine and impossible to mark for deconstruction, so the
mining and deconstruction events never fire. S4's candidate set
`asm.minable = nil`; that was harmless for its UPS measurement but would break
the entire destroy path if copied into the production `kt-pod`.

## API names and semantics (2.0.77)

Checked against https://lua-api.factorio.com/2.0.77/events.html,
https://lua-api.factorio.com/2.0.77/classes/LuaPlayer.html,
https://lua-api.factorio.com/2.0.77/classes/LuaEntity.html and
https://lua-api.factorio.com/2.0.77/types/MinableProperties.html.

| API | 2.0.77 meaning used here |
|---|---|
| `on_player_mined_entity` | Valid. Fires "just before the entity is destroyed"; `entity` is still valid in the handler, `buffer` is the temporary mining-result inventory and is empty for a no-result prototype. |
| `on_entity_died` | Valid. Fires on `entity.die()`; `loot` is the death inventory and is empty for the no-result clone. Does not fire `on_player_mined_entity`. |
| `on_marked_for_deconstruction` | Valid. Raised by `order_deconstruction` when the entity is successfully marked. |
| `on_player_mined_item` | Valid, but only for actual item results. A no-result prototype does not raise it. |
| `script_raised_destroy` | Valid. `LuaEntity.mine{}` raises this, **not** `on_player_mined_entity`. |
| `LuaPlayer.mine_entity(entity, force?)` | Valid. Mines as the player/character. It needs a character; on a 2.0.77 headless server there is no player at all. |
| `LuaEntity.mine{...}` | Valid, but raises only `script_raised_destroy` (with `raise_destroyed`), so it cannot exercise the player-mined path. |
| `MinableProperties` | `mining_time` is required. `result`/`results` are optional. The docs say: "If you want the entity to not be minable, don't specify the minable properties, if you want it to be minable with no result item, don't specify the result at all." |

## Probe

`test/spikes/s8-mining.sh` builds a temporary `s8probe` mod with five clones
of `assembling-machine-2`:

| Prototype | `minable` |
|---|---|
| `kt-probe-noresult` | `{mining_time = 0.5}` |
| `kt-probe-emptyresults` | `{mining_time = 0.5, results = {}}` |
| `kt-probe-nil` | `nil` |
| `kt-probe-result` | `{mining_time = 0.5, result = "iron-plate", count = 1}` (control) |
| `kt-probe-terminating` | `nil` (placeholder) |

The script starts a loopback headless server, connects a local client with
`--mp-connect`, waits until the client's character exists, and calls
`/s8-run` over RCON. The server-side suite runs the checks below in one tick
and returns JSON. A loopback client is required because the 2.0.77 headless
binary has no `--test-scenario` (the 2.1 headless-with-a-player flag), a
headless server has no `LuaPlayer`, and `player.mine_entity` needs a
character. `LuaEntity.mine` is not a substitute: it does not raise
`on_player_mined_entity`.

Run it with a 2.0.77 client binary:

```sh
FACTORIO_BIN=/path/to/factorio test/spikes/s8-mining.sh
```

Result on 2026-12-04: **81/81 checks passed**.

### Prototype matrix

| Check | no result | empty `results` | `minable = nil` | result control |
|---|---|---|---|---|
| `player.mine_entity` succeeds | yes | yes | **no** | yes |
| `on_player_mined_entity` | fires | fires | **does not fire** | fires |
| `buffer` | empty | empty | n/a | `iron-platex1` |
| `on_player_mined_item` | does not fire | does not fire | n/a | fires |
| item in player/ground | none | none | n/a | player gains 1 |
| `order_deconstruction` | marks | not tested | **returns false, no mark** | not tested |
| `on_marked_for_deconstruction` | fires | not tested | **does not fire** | not tested |
| `entity.die()` | fires `on_entity_died`, empty loot | not tested | fires, empty loot | not tested |

`player.mine_entity(entity, true)` also failed on the `minable = nil`
prototype, so the `force` argument does not bypass `minable`.

### Same-tick replacement

| Handler | Direct `create_entity` at same position | `destroy()` then create |
|---|---|---|
| `on_player_mined_entity` | succeeds while the mined entity is still valid; placeholder exists after the handler and on later ticks | also succeeds |
| `on_entity_died` | succeeds; placeholder exists after the handler | also succeeds |
| `on_marked_for_deconstruction` | succeeds but **coexists with the still-marked original** | replaces the original; no `on_cancelled_deconstruction` was raised by the destroy |

All replacements happened on the event's tick (`game.tick` unchanged). The
entity's `position` and `force` must be captured before `destroy()`, because
the LuaEntity becomes invalid immediately.

## Consequences

- Production `kt-*` prototypes must use `minable = {mining_time = ... }` with
  no `result`/`results`. Do not copy S4's `minable = nil`.
- In `on_player_mined_entity`, capture `entity.position` and `entity.force`,
  then create the terminating placeholder directly in the handler. No
  `destroy()` is needed: the engine removes the mined entity after the event
  and the placeholder survives. The event's `buffer` is empty, and
  `on_player_mined_item` must not be used as a trigger for no-result entities.
- In `on_entity_died`, the same direct create works for the force-delete
  path. `loot` is empty for the no-result clone.
- In `on_marked_for_deconstruction`, the entity remains in the world. If the
  mod wants a placeholder instead of the normal deconstruction mark, it must
  `destroy()` the entity first and then create the placeholder in the same
  handler. If the §4.3 "deconstruction-marked overlay" is used instead, leave
  the entity marked and do not replace it.
- Player-driven mining cannot be exercised on a 2.0.77 headless server
  without a connected player. The spike script uses a loopback client; a
  future move to 2.1+ could use `--test-scenario` for a fully headless run.