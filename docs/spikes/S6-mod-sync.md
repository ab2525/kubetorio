# S6 — client join and mod sync with a private mod

Date: 2026-12-04 · Ticket: KUB-28 · Factorio: **2.1.25** (build 88022,
mac-arm64 Steam client and loopback server)

## Question

Spec §12 M0 S6 and §3 (version pinning): can a real client join a server that
uses a mod that is not on the Factorio mod portal? What does the join-time mod
sync do with that private mod? What is the manual copy procedure for
development before the portal release?

## Answer

**A private mod can be used, but only after the exact mod version is copied to
the client and enabled there. Mod sync cannot fetch a mod that is not on the
portal.**

- With no local copy, the server refuses the connection with `ModsMismatch`.
  The client shows the mod-mismatch/sync prompt. Accepting the sync downloads
  the mod-portal catalogue, writes the server's private mod into the client's
  `mod-list.json` as **disabled** (with the server's version), and restarts.
  No mod zip is downloaded, so the client still cannot join.
- The headless `--sync-mods` path prints `Mods synced` and exits 0 even in
  that state. It means "the mod list was processed", not "the client can join";
  do not use it as a readiness check.
- With the matching zip in the client's `mods/` folder, sync enables it and
  the client joins. A newly added mod may be auto-enabled by the client's
  `enable-new-mods` default; if a disabled entry already exists, enable it
  explicitly.
- The version must match the server. Sync records the server's version in
  `mod-list.json`, but it cannot supply that version for a private mod. With
  only a different local zip, the client loads the local version and the join
  is still a version mismatch.

For Kubetorio this means private development is fine: copy
`dist/kubetorio_<version>.zip` to each developer's client and enable it.
Public portal distribution (decision 0002) remains the way to remove that
manual step for other players.

## Version caveat (closed by KUB-138)

The project pin at the time of this run was **2.0.x**. As in S2 and S9, this
run used the installed Steam client, 2.1.25, because Steam had auto-updated it
and the 2.0.x beta could not be selected non-interactively (the Steam opt-in
UI needs accessibility automation). Client and server versions must match, so
the loopback server was the same 2.1.25 binary started with `--start-server`;
a 2.1.25 client cannot join a 2.0.x server.

Mod sync is engine-level version/mod negotiation, not a 2.1-only feature.
KUB-138 moved the product pin and the mod's `factorio_version` to 2.1, so the
run is now on the pin and the old re-run caveat is closed.

## Method and evidence

The throwaway harness is `test/spikes/s6-mod-sync.sh`. It builds a private
`s6private` 0.0.1 mod, starts the loopback server and the real Steam client,
backs up and restores the client's mod folder, and runs the sync path both
through the client and headlessly with `--sync-mods`. The latter is what made
the join-time behaviour scriptable without GUI accessibility; it uses the
same portal request and produces the same `mod-list.json` transition.

The probe mod is genuinely private. On 2026-12-04:

```text
GET https://mods.factorio.com/api/mods/s6private  -> 404 {"message":"Mod not found"}
GET https://mods.factorio.com/api/mods/kubetorio  -> 404 {"message":"Mod not found"}
```

### 1. Missing private mod: sync cannot complete the join

The real client connected with only `base` enabled. The server refused it:

```text
ConnectionRequestReplyConfirm ...
Refusing connection for address (IP ADDR:({127.0.0.1:56013})), username (ab2525). ModsMismatch
```

After the sync action, the client log showed:

```text
Info HttpSharedState.cpp:57: Downloading https://mods.factorio.com/api/mods?page_size=max&full=true&lang=en
Info AppManager.cpp:1528: Restarting Factorio
```

Its `mod-list.json` then contained:

```json
{
  "name": "s6private",
  "enabled": false,
  "version": "0.0.1"
}
```

No `s6private_*.zip` appeared in the client's mod folder. The 2.1 locale
strings describe this state as `Not on mod portal:` and `The following mods
aren't available on the mod portal: __1__`.

The same transition is deterministic through `--sync-mods`:

```text
$ factorio --mod-directory <empty-client-mods> --sync-mods s6.zip
... Downloading https://mods.factorio.com/api/mods?page_size=max&full=true&lang=en
Mods synced
$ echo $?
0
```

The mod list again had `s6private` disabled at `0.0.1`, and no zip. The zero
exit status and "Mods synced" are therefore not evidence that a client can
join.

### 2. Copied zip: sync enables the private mod

With `s6private_0.0.1.zip` copied into the client's mod folder and the mod
list starting with only `base`, `--sync-mods` changed the entry to:

```json
{"name": "s6private", "enabled": true, "version": "0.0.1"}
```

It also enabled an existing `enabled: false` entry for the same version. No
portal download was needed once the file was local.

### 3. Exact version matters

A sync run with only `s6private_0.0.2.zip` available for a server that runs
0.0.1 still wrote `enabled: true, version: 0.0.1` into `mod-list.json`. The
version field does not pin which local file loads: starting the game in that
state logged:

```text
Loading mod s6private 0.0.2 (data.lua)
```

That client has 0.0.2 while the server has 0.0.1, so the join remains a mod
version mismatch. For private distribution, replace the zip with the server's
exact version; do not rely on sync to repair it.

### 4. Real client join after manual copy

The final phase used the real `~/Library/Application Support/factorio/mods`
folder, restored afterwards. With the matching zip present and enabled, the
client logged:

```text
Loading mod s6private 0.0.1 (data.lua)
```

There was no `ModsMismatch`. The server served the map and logged:

```text
Info ServerMultiplayerManager.cpp:1038: UpdateTick(899) Serving map(...)
Info InputActionHandler.cpp:5098: UpdateTick (908) processed PlayerJoinGame peerID(1) playerIndex(0) mode(create)
2026-12-04 15:24:27 [JOIN] ab2525 joined the game
```

The harness's final run was:

```text
Factorio: Version: 2.1.25 (build 88022, mac-arm64, steam)
PASS missing private mod: server refused the client with ModsMismatch
PASS private sync: no portal download; s6private left disabled at the server version
PASS local sync: copied zip enabled at version 0.0.1
PASS private join: real client joined with s6private 0.0.1 enabled
S6 RESULT: PASS
```

The run left no Factorio process behind, and the client's mod folder was
restored byte-for-byte to its pre-spike state.

## Manual copy procedure for development

The server and client must have the **same mod name, version and contents**.
For a `make dev` server the zip is mounted from `dist/`, and
`deploy/compose/mod-list.json` enables `kubetorio`.

On the macOS Steam client:

1. Build the zip:

   ```sh
   make mod-zip
   # dist/kubetorio_0.0.1.zip
   ```

2. Copy it into the client's mod folder, keeping the zip intact:

   ```sh
   cp dist/kubetorio_0.0.1.zip \
     "$HOME/Library/Application Support/factorio/mods/"
   ```

   The default Steam path is
   `~/Library/Application Support/factorio/mods`. Do not unzip it.

3. Start Factorio, open **Mods**, enable **Kubetorio**, and apply/restart.
   A newly copied mod is often auto-enabled; if an entry exists from an
   earlier failed sync, it is disabled and must be enabled explicitly. The
   equivalent file state is `{"name":"kubetorio","enabled":true}` in
   `mods/mod-list.json` (the version field does not pin a different zip).

4. Check that the Mods list shows the same version as the server (0.0.1 for
   the current skeleton). If the server was upgraded, replace the zip with
   that exact version and remove the old one.

5. Join `127.0.0.1:34197`. For `make dev`, the default game password is
   `kubetorio` (override with `GAME_PASSWORD`). With the matching private mod
   enabled there is no mod-sync prompt and the map loads normally.

For a throwaway client mod folder, the spike script uses
`S6_CLIENT_MODS=/path/to/mods` and restores whatever was there on exit.

## Consequences

- M0/M1 development can proceed without a portal release: every developer and
  test client needs the matching zip copied manually.
- Do not treat "mod sync succeeded", a zero `--sync-mods` exit, or a disabled
  `mod-list.json` entry as proof that a private mod is installed. Check the
  zip and join, or assert the enabled entry plus the real client handshake.
- A private-only distribution would require documenting this copy procedure
  and an exact-version handoff for every update. Decision 0002's public
  portal target remains the lower-friction option; S6 supplies the private
  development procedure either way.
- The GUI phase ran on 2.1.25, which is now the pinned version; the old
  re-run-on-2.0.x caveat is closed by KUB-138. The headless `--sync-mods`
  checks can run on either version.
