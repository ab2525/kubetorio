# S9 — Read visibility is shared

Date: 2026-12-04 · Ticket: KUB-31 · Factorio: **2.1.25** (build 88022,
mac-arm64 Steam client; loopback server from the same binary)

## Question

Spec §9 and §12 M0 S9: with peers connected, does data the bridge sends into
the game reach every peer and land in the save? The three cases are world
labels, a GUI payload opened for one player only, and log lines. The security
posture is designed as if this were true; the spike checks that assumption.

## Answer

**Yes for game state, with one API distinction.** On the tested build:

- a bridge-style label (`LuaRendering` text plus a chart tag) was created by
  an RCON command, appeared in the server's and client's own state, survived
  save/restart, and was present in both the server save and the exact map
  archive served to the rejoining client;
- a `gui.data`-style payload placed in a text-box of a GUI created only for
  player 1 was readable on the client, was present in the server save and the
  served map, and was still in the player's GUI after a server restart, before
  that player reconnected. Opening the GUI for one player does not make the
  payload private;
- a `game.print` log line and a pod-log line inside the one-player GUI were in
  the save and the served map;
- `log(FILELOG)` was different: it ran on the client and wrote the client's
  `factorio-current.log`, but it did **not** enter the save. `log()` is a
  diagnostic file API, not a game-state channel.

The design consequence is unchanged: **per-player visibility of a widget is
not a security boundary.** Treat every bridge-to-mod payload as readable by
all players and as persistent in saves/autosaves. Per-player RBAC applies to
writes only.

### What could not be shown

A second graphical client could not be kept as a stable second peer. The
script attempted a second `--mp-connect` process with its own write-data
directory after the single-client observations. The server never reported
two connected players; on the final run the second process ended with
`Connection refused`, and earlier exploratory attempts on this Mac crashed in
the Steam integration. This matches the ticket's constraint that only one
Factorio GUI instance can run at a time.

So the evidence compares the server peer with one client peer, and uses the
save path for the non-target-peer question:

- the client's own files prove it received the RCON payloads and held the
  resulting label/GUI state;
- the exact `mp-save-*.zip` archive the server served to the rejoining peer
  was captured while it existed and contains all four game-state tokens;
- after a server restart, the client rejoined and read the same label and
  GUI payload again.

What was **not** directly observed is a second, non-target player's live
screen or Lua view of another player's GUI. The save evidence covers the
security-relevant part: a joining client downloads that full state. The
script records the second-client attempt rather than treating it as a
fake success.

## Version caveat (closed by KUB-138)

The project pin at the time of this run was **2.0.x**, but Steam had
auto-updated the only installed client to **2.1.25**, and the 2.0.x beta
could not be selected non-interactively. This is the same constraint
recorded for S2. The probe patches the throwaway mod's `factorio_version` to
the running major.minor and ran the 2.1.25 client as the server and graphical
peer. The 2.1 client also rejects a mod declaring 2.0, so the script patches
only its temporary copy. KUB-138 moved the product pin and mod declaration to
2.1, so the run is now on the pin and the old re-run caveat is closed.

## Method

The throwaway harness is `test/spikes/s9-visibility.sh` (one file, standard
library Python for RCON and save inspection). It waits on the shared
native-Factorio lock, refuses to start if a Factorio process exists outside
it, and signals only its own server/client/trampoline process groups on exit.

It creates a temporary `s9probe` mod, starts a loopback server from the Steam
client binary, connects one graphical client with `--mp-connect`, and runs
these RCON commands:

- `/s9-prepare` — create the lab-tile probe surface, exit the freeplay
  cutscene, ensure a character;
- `/s9-label` — create a chest, draw `S9-LABEL-SECRET-7f3a9c` with
  `rendering.draw_text`, and add a chart tag with the same text;
- `/s9-gui 1` — open a `player.gui.screen` frame captioned "S9 inspect
  (opened for one player only)" for player 1, containing a text
  box with `S9-GUI-SECRET-a17b9c:S9-POD-LOG-SECRET-51d0:...`;
- `/s9-log` — call `game.print(S9-CHAT-SECRET-c044)` and
  `log(S9-FILELOG-SECRET-e221)`;
- `/s9-dump` / `/s9-status` — report the server's view for cross-checking.

The same mod runs on both peers. Each peer writes, in its own `script-output`:

- `s9-events.jsonl`: receipts made inside the replicated RCON command
  handlers, including the full GUI payload before the target-only GUI is
  created;
- `s9-peer.jsonl`: periodic snapshots of `rendering.get_all_objects`, chart
  tags, and every player's `gui.screen.s9_gui_payload` text.

After the observations the script calls `/server-save`, stops both peers,
restarts the server from that save, and queries `/s9-dump` before any client
joins. It then reconnects the client. A watcher captures the transient
`server-write/temp/mp-save-*.zip` that the server serves to that rejoining
peer; the server deletes it after the download, so polling the path is not
enough on its own.

Finally, the script opens the save archives and searches their decompressed
`level.dat*` streams for the unique tokens. Factorio 2.x stores those streams
zlib-compressed inside the zip, so a plain `strings save.zip` or
`unzip -p ... | strings` misses the payload. The same scan is applied to the
served map archive.

Run it with:

```sh
test/spikes/s9-visibility.sh
```

Result on 2026-12-04: **28/28 checks passed**, `S9 RESULT: PASS`.

## Findings

### 1. Labels are peer state and save state, not just server state

`rendering.draw_text` and the chart tag were created inside `/s9-label`. The
client's own receipts and snapshots show the same text:

| Observation | Server | Client |
|---|---:|---:|
| `label` command receipt | yes | yes |
| `LuaRendering` text `S9-LABEL-SECRET-7f3a9c` | yes | yes |
| Chart tag with the same text | yes | yes |
| Text still present after save/restart | yes | yes after rejoin |

The token is in `s9/level.dat0` in the server save and in the served map. The
post-restart `s9-dump` had the rendering object id and the chart tag before a
client joined, and the rejoining client's snapshot had both again. Labels are
therefore replicated to peers and persisted; a label is not a private channel
to one player.

### 2. A GUI opened for one player still puts the payload in shared state

`/s9-gui 1` wrote the full payload in a receipt on both peers before creating
the GUI. The server's player list had one player, and only that player's
`gui.screen` received `s9_gui_payload`. The client's snapshot could read the
text back from:

```lua
game.players[1].gui.screen["s9_gui_payload"]["payload"].text
-- S9-GUI-SECRET-a17b9c:S9-POD-LOG-SECRET-51d0:pod=demo/nginx-7d9f logs
```

The same payload was found in `s9/level.dat1` in the server save and in the
served map. After the server was restarted from that save, `s9-dump` reported
the player as `connected = false` but the GUI still existed with the payload.
When the client rejoined, its own snapshot had the GUI text again.

This is the important negative result for the security model: restricting
the GUI to one player only restricted which screen the mod opens. It did not
keep the payload out of the replicated command, the saved GUI state, or the
map a joining client downloads. The probe does not store the payload in
`storage`; the receipt files are outside the save, and the save hits come
from the GUI itself.

### 3. Player-visible log lines are saved; `log()` is not

Two different mechanisms were used:

| Mechanism | Client evidence | Save evidence |
|---|---|---|
| `game.print("S9-CHAT-SECRET-c044")` | `log_receipt` on the client; the replicated command executed `game.print` there | Token in `s9/level.dat1` and the served map |
| Pod log text in the one-player GUI | Client could read the text-box | `S9-POD-LOG-SECRET-51d0` in `s9/level.dat1` and the served map |
| `log("S9-FILELOG-SECRET-e221")` | Token in the client's `factorio-current.log` | Absent, as expected |

The absent `log()` token is not a failed security property: a mod diagnostic
log is not game state and is not what a joining client downloads. It does
mean `log()` must not be used as evidence that a bridge payload reached the
save. Player-visible log lines must use the GUI/chat path, and those paths
are shared and saved.

### 4. The save a joining peer downloads contains the one-player payload

The server deletes its temporary `mp-save-*.zip` after serving it. Capturing
it while the client rejoined showed the same four tokens as the server save:

| Token | Server save | Served map |
|---|---|---|
| label | `s9/level.dat0` | found |
| GUI payload | `s9/level.dat1` | found |
| pod log line | `s9/level.dat1` | found |
| `game.print` line | `s9/level.dat1` | found |
| `log()` diagnostic | absent | absent |

This is the save-side evidence for a joining client: the full state includes
the GUI payload even though only one player was selected to have that GUI
opened.

## Consequences

- **Keep the §9 security posture.** Read access is shared: anyone who can
  join can receive whatever the bridge's read account sends, regardless of
  which player's GUI displays it. Per-player RBAC is a write-side control
  only.
- **`gui.data` is not a private channel.** The payload is in the replicated
  command and in saved GUI state. Do not send secret values or unnecessary
  sensitive fields in it. Inspect/log responses inherit the bridge's read
  permissions, not the requesting player's Kubernetes RBAC.
- **Pod logs remain double opt-in and default off.** The UI and docs must warn
  that every connected client receives log lines and that they are stored in
  saves. The same warning applies to any other log/inspect text.
- **Saves and autosaves are sensitive files.** This confirms the §9 rule:
  keep them private, protect the save/autosave path, and treat a shared save
  as disclosure of all rendered read data.
- **Use `game.print` / GUI text for player-visible lines, not `log()`.**
  `log()` remains useful for peer-local diagnostics but is not replicated
  game state and is not saved. Do not use it as the bridge's log-delivery
  mechanism or as a persistence oracle.
- **Version caveat closed.** KUB-138 moved the pin to 2.1.25, the version
  used here. The result is engine-level multiplayer/save behaviour, not a
  2.1-only feature; the old re-run-on-2.0.x caveat no longer applies.

No production mod or bridge code was changed by this spike.