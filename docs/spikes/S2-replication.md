# S2 — RCON-driven changes replicate without desync

Date: 2026-12-04 · Ticket: KUB-24 · Factorio: **2.1.25** (build 88022,
mac-arm64 Steam client and loopback server)

## Question

Spec §3 and §12 M0 S2: with a real licensed client connected, do Lua state
changes driven through RCON (create/remove entities, write `storage`)
replicate to the client with no desync? The transport design assumes RCON
commands are replicated to all peers as input actions.

## Answer

**Yes. RCON commands are executed on every peer as input actions, and the
resulting state stays identical with no desync.**

The probe did not merely observe that server-created entities eventually
appear on the client. It showed that the client *runs the command handler
itself*:

- a counter incremented inside every RCON command handler advanced to the
  same value on both peers (148 at the last common tick);
- `storage` values written inside an RCON command appeared in the client's
  own `storage` (`s2_marker = "final"`, `s2_counter = 60` on both peers);
- entity sets matched **at the same tick**, not a few ticks later: 2,010
  common ticks, zero mismatches at lag 0, while a one-tick lag already
  produced 80 mismatches;
- no `desync` line appeared in either log, no desync report was written,
  and the client stayed connected for the whole run.

So the spec's assumption holds: applying ops from an RCON command is safe
because the command runs deterministically on the server and on every
client.

## Version caveat (closed by KUB-138)

The project pin at the time of this run was 2.0.x, and S5/S8 used the Steam
2.0.x beta branch. By the time S2 ran, Steam had auto-updated the installed
client to 2.1.25 (build 88022). Client and server versions must match, and the
2.0.x beta could not be selected non-interactively (Steam's opt-in UI needs
accessibility automation, which is unavailable here). This run therefore used
the installed 2.1.25 Steam client for both peers: the server is the same
binary started with `--start-server`, as in S8, and the client connects with
`--mp-connect`.

The result is engine-level replication behaviour, not a 2.1-only feature.
KUB-138 moved the product pin to 2.1.25, so this run is now on the pin and the
old re-run caveat is closed.

## Method

The throwaway harness is `test/spikes/s2-replication/`:

- `mod/s2probe/` runs identically on both peers. It appends a per-tick
  snapshot of a lab-tile probe surface to `s2.jsonl` in each peer's own
  `script-output`: tracked entities (unit number, name, position, health,
  direction), `storage` marker/counter, a command counter, and a screenshot
  flag. The write-data directory identifies the peer; the mod needs no
  runtime side detection, and 2.1 rejects any server/client script
  difference.
- `rcon.py` is a small standard-library RCON client.
- `run.sh` creates a temporary map, starts the loopback server, connects the
  graphical client, and drives these RCON commands:
  - `s2-prepare` — create/generate the probe surface, exit the freeplay
    cutscene, ensure a character, teleport the player to the surface;
  - `s2-create N` — replace the tracked set with a deterministic grid of
    N chests;
  - `s2-remove` — destroy the tracked set;
  - `s2-storage VALUE` — set `storage.s2_marker` and increment
    `storage.s2_counter`;
  - `s2-state` / `s2-status` / `s2-screenshot` — snapshots and a
    server-requested player screenshot.
- `analyze.py` compares the two snapshot streams tick by tick, including a
  lag sweep, and checks the command/storage counters.

The run used a 20-second churn phase (about five RCON commands per second:
create, storage, and every third iteration remove), then left a known set
of 12 chests. The client also took its own screenshot when it saw 12
tracked entities: `docs/spikes/S2-replication.png`.

Run it with:

```sh
test/spikes/s2-replication/run.sh
```

The script waits on the shared native-Factorio lock
(`test/spikes/lib/factorio-native-lock.sh`) when another native spike is
running. It refuses to start if a Factorio process exists outside that lock,
and on exit it signals only its own server/client process groups, never a
host-wide `pkill factorio`.

## Findings

### 1. RCON commands execute on the client, not just on the server

Every RCON command handler increments `storage.s2_commands`. `s2-prepare`
resets it after the client has joined, so the counter covers only commands
issued while both peers are in the game. At the last common tick:

| Peer | Commands seen | Storage marker | Storage counter |
|---|---:|---|---:|
| server | 148 | `final` | 60 |
| client | 148 | `final` | 60 |

`storage` is per-peer Lua state; it is not replicated by the engine. The
client's copy can only have changed if the command handler ran there too.
This is the direct evidence for input-action replication.

`rcon.print` is callable on the client while the replicated command runs
(`rcon_print_ok = true` on both peers), so a normal `rcon.print` reply in a
command handler does not error on the client. Only the server's reply is
returned to the RCON caller.

### 2. Entity changes are tick-aligned, not eventually patched

Both peers snapshotted the tracked entities every tick. Comparing the
client's tick T with the server's tick T:

| Lag (client T vs server T−lag) | Ticks compared | Mismatched entity sets |
|---|---:|---:|
| 0 | 2,010 | 0 |
| 1 | 2,010 | 80 |
| 2 | 2,010 | 160 |
| 3 | 2,010 | 240 |

The zero-lag match covers the create phase, the remove phase, and the
20-second churn. If RCON commands were server-only state patches, the
client would apply them when the network update arrived and a non-zero lag
would fit better. Instead the client simulates the command on the same
tick as the server.

The final stable window (121 ticks after the last change) also had zero
mismatches, and both peers ended with the same 12 chests.

### 3. No desync

- `grep -i desync` over the server and client logs: no matches.
- No `desync-report*` file was produced.
- The client remained connected (`connected = 1` in the final RCON
  status) and kept writing snapshots through the last tick.
- The client-side screenshot shows the 12 RCON-created chests on the probe
  surface, so the replicated state is what the client renders.

## Consequences

- **The transport assumption is confirmed.** `/kt-apply` ops applied inside
  an RCON command handler run on every peer and are safe with respect to
  multiplayer determinism. The bridge does not need a separate
  state-replication mechanism for command-driven changes.
- **Command handlers must be deterministic.** They run on the server and on
  every client. They must not read server-only state, use unsynchronized
  randomness, or otherwise branch by peer. Keep all world mutation for an
  op inside the replicated command (or in deterministic events), not in a
  server-only `on_tick` side path.
- **Storage written inside a replicated command converges.** The outbound
  queue design (enqueue in deterministic events, drain in `/kt-poll`) is
  consistent with this: the drain command runs on every peer, so every
  peer's queue is drained identically. Storage written *outside* a
  replicated command would not reach clients; do not use it for state that
  must match.
- **`rcon.print` is safe in command handlers.** It works on the client
  during command execution; the RCON caller still receives only the
  server's reply. Guarding it with `pcall` is unnecessary but harmless.
- **Version caveat closed.** KUB-138 moved the pin to 2.1.25, the version
  used here. Re-run this harness when the pin moves again; the old 2.0.x
  re-run caveat is closed.