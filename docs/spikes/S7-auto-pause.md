# S7 — RCON while auto-paused with no players

Date: 2026-12-02 · Ticket: KUB-29 · Factorio: **2.0.77** (build 84539,
mac-arm64 Steam build, used as a local headless server)

## Question

Does the headless server process RCON commands, and apply their Lua effects,
while auto-paused with no players (spec §12 M0 S7)? Does the world go stale
when empty, and what should M6 idle behavior be (§11 `auto_pause`, §12 M6)?

## Answer

**RCON works while auto-paused, and the Lua effects are real game state. The
world does not go stale.** Keep `auto_pause=true` so an empty server sleeps,
keep reconciling while empty, and resync on the first join as a safety net.

On 2.0.77, "auto-paused with no players" is not `game.tick_paused`. With
`auto_pause=true` and zero players the server reports `tick_paused=false` and
`speed=1`, but the simulation does not advance between RCON commands. Each
RCON command runs exactly one simulation tick, including one `on_tick` call.
Commands still execute immediately, mutate `storage`, create entities and
answer `rcon.print`; the mutations survive a save and restart. An explicit
`game.tick_paused=true` also runs RCON commands and applies their effects,
but freezes `game.tick` and `on_tick` completely.

## API note

`game.paused` does not exist in 2.0.77. The pause state is
`game.tick_paused` (read/write). `game.ticks_played` advances even during an
explicit pause, but during auto-pause with no players it freezes along with
`game.tick` until an RCON command arrives. Do not use `game.tick_paused` to
detect an empty server; use `game.connected_players` or the
`player.join`/`player.leave` events.

## Probe

`test/spikes/s7-auto-pause.sh` creates a temporary `s7probe` mod (plus the
real `kubetorio` mod), a disposable save and user-data directory, and a
loopback-only headless server on a free port. It builds a temporary Go RCON
runner under `bridge/` so it uses `internal/rcon`, then removes everything.

Run it with:

```sh
FACTORIO_BIN=/path/to/factorio test/spikes/s7-auto-pause.sh
```

The probe has three phases:

1. `auto_pause=true`, no players: sample idle ticks, apply mutations, call
   `/kt-hello`, run a 20-command burst, set `game.tick_paused=true`, mutate
   again, then save.
2. Restart on the saved map with `auto_pause=true` and check that the
   mutations are still there.
3. `auto_pause=false`, no players: measure the free-running tick rate as a
   control.

## Results

### Auto-paused, no players (`auto_pause=true`)

| Observation | Value |
|---|---|
| `game.tick_paused` while idle | `false` |
| `game.tick` / `ticks_played` over 5 s idle | 0 → 1 (the status command itself) |
| `on_tick` calls over 5 s idle | 1 (the status command itself) |
| Ticks per RCON command | exactly 1 |
| `on_tick` calls per RCON command | exactly 1 |
| RCON round trip, 35 commands | min 12 ms, avg 15.7 ms, max 20 ms |
| `/kt-hello` | answered `protocol_version` `1.0` |
| 20-command mutation burst | 19 tick advances, 20 entities created |

The mutations were storage writes and `surface.create_entity` calls. Every
one applied immediately and was visible to the next RCON command.

### Explicit pause (`game.tick_paused=true`, still no players)

| Observation | Value |
|---|---|
| RCON command executed | yes |
| Lua mutation applied | yes (entity created, storage written) |
| `game.tick` / `on_tick` during 2 s idle | frozen at 29 |
| `game.ticks_played` during the same 2 s | 29 → 31 |

Setting `game.tick_paused=false` again returned the empty server to the
auto-pause pattern: one tick per RCON command, no free-running simulation.

### Persistence

After `/server-save`, a full server restart on the same save, still with
`auto_pause=true`, reported all 24 chests and the last storage marker
(`m24@tick29`) created while auto-paused. The effects are part of the map,
not a transient Lua-side illusion.

### Control (`auto_pause=false`, no players)

The same empty server free-ran at 121 ticks in 2 s (about 60 UPS), with
`tick_paused=false`. Auto-pause, not the absence of players, is what stops
the simulation.

## Decision

- **Setting.** `deploy/compose/server-settings.json` uses `auto_pause=true`
  (the Factorio default), `auto_pause_when_players_connect=false` and
  `only_admins_can_pause_the_game=true`. An empty server then sleeps between
  bridge commands instead of simulating at 60 UPS. RCON is not affected, so
  the bridge handshake and reconciliation work while empty.
- **The world does not go stale when empty.** `/kt-apply`, `/kt-poll` and
  `/kt-hello` all run while auto-paused, and their effects persist. M6 does
  not need a skip-rendering mode for correctness.
- **M6 idle behavior.** Keep normal reconciliation/rendering while empty, so
  a joining player sees a current world immediately. On the first
  `player.join` after an empty period, run a mark-and-sweep resync
  (`resync.begin`/`resync.end`) as a safety net: it covers bridge downtime or
  reconnects while nobody was watching and guarantees the first view is
  consistent. If M6 later skips nonessential rendering while empty for
  efficiency, that first-join resync becomes required rather than optional.
- **No wall-clock assumptions in `game.tick`.** While auto-paused, `game.tick`
  and `ticks_played` advance once per RCON command and `on_tick` runs once per
  command, not at 60 Hz. TTLs, debounces and timeouts that must track real
  time belong in the bridge's wall clock; mod logic driven by `game.tick`
  must tolerate the empty-server rate.

## Limits

- No graphical client was connected. The join transition itself, replication
  to a joining client, and the `player.join` event path are covered by S2/S6
  and the M6 implementation. Persistence was verified by saving and
  restarting the headless server, which is the state a joining client
  downloads.
- Measurements are from one local 2.0.77 headless server. S1 owns the full
  RCON size/throughput envelope.