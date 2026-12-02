# Decisions

Resolved **VERIFY** items, version pins and changed decisions (spec §11). The
cross-cutting architecture choices live in [decisions/](decisions/); this log
keeps the implementation-level answers beside the code.

## 2026-12-02 — KUB-22: M0 skeleton

- **Factorio pin.** The headless server image installs Factorio **2.0.77** and
  verifies the tarball SHA-256
  `c4efc11529f74d37c96933e291e0db73fd9f5aa4738913d9301b24680b3e947f`.
  On 2026-12-02, https://factorio.com/api/latest-releases reported stable
  2.1.25 (experimental 2.1.26), so the stable channel had moved to 2.1.x. On
  the same date the download endpoint returned 404 for 2.0.78, 2.0.79 and
  2.0.80; 2.0.77 is the 2.0.x release named by the spec.
  `mod/kubetorio/info.json` keeps `factorio_version` `"2.0"` because the mod
  format only accepts major.minor. The project stays on 2.0.x per decision
  0001 until an explicit upgrade.
- **Mod set.** `deploy/compose/mod-list.json` explicitly enables `base` and
  `kubetorio` and disables `space-age`, `quality` and `elevated-rails`. The
  headless tarball ships all three optional mods, so the list never relies on
  defaults; base-game clients are not locked out by Space Age content.
- **Protocol version.** `/kt-hello` returns `protocol_version` `"1.0"`.
  `bridge/internal/protocol` owns the constant; the bridge refuses a different
  major and accepts minor differences. The headless CI job compares the
  returned version with `1.0`, which also catches Lua/Go drift.
- **RCON client.** The bridge uses a small standard-library Source RCON client
  (`bridge/internal/rcon`) rather than a third-party dependency. It handles the
  optional empty `SERVERDATA_RESPONSE_VALUE` packet some servers send before
  the auth response. RCON is bound to loopback only. The packet length cap
  defaults to 1 MiB of body plus framing and is configurable through
  `rcon.Options` / `--rcon-max-packet-size`; the real Factorio limit remains
  an S1 measurement.
- **Server settings.** `deploy/compose/server-settings.json` sets
  `visibility.public=false`, `visibility.lan=false`,
  `require_user_verification=true`, a `game_password` (overridable with the
  `GAME_PASSWORD` environment variable), `autosave_interval=0`
  (saves hold cluster metadata and are disposable). M0 set `auto_pause=false`
  so RCON probes did not depend on pause behavior; KUB-29 measured the
  behavior and set the final idle policy to `auto_pause=true` (below).
- **Server flags.** The image entrypoint uses `--create`, `--start-server`,
  `--mod-directory`, `--server-settings`, `--rcon-bind` and
  `--rcon-password`. The headless boot job exercises all of them on every
  change.

## 2026-12-02 — KUB-29: spike S7 auto-pause

- **RCON while auto-paused.** On Factorio 2.0.77, an empty server with
  `auto_pause=true` does not set `game.tick_paused`; it stops advancing the
  simulation between RCON commands. Each RCON command runs exactly one tick
  and one `on_tick` call. Commands execute immediately, Lua effects apply and
  persist across a save/restart, and `/kt-hello` answers normally. With an
  explicit `game.tick_paused=true`, RCON commands and their effects still
  apply, but `game.tick` and `on_tick` freeze. `game.paused` does not exist in
  2.0.77; use `game.tick_paused`.
- **`auto_pause` setting.** `deploy/compose/server-settings.json` sets
  `auto_pause=true`, `auto_pause_when_players_connect=false` and
  `only_admins_can_pause_the_game=true`. The world does not go stale while
  empty, so the bridge keeps normal reconciliation/rendering; the server
  sleeps between commands instead of running 60 UPS with nobody connected.
  The headless CI job boots with this setting, so `/kt-hello` exercises
  RCON-while-auto-paused on every change.
- **M6 idle behavior.** On the first `player.join` after an empty period, the
  bridge runs a mark-and-sweep resync (`resync.begin`/`resync.end`) as a
  safety net. While auto-paused, `game.tick` and `game.ticks_played` advance
  once per RCON command, not in wall-clock time, so TTLs, debounces and
  timeouts that must track real time use the bridge's clock, not `game.tick`.
  If M6 later skips rendering while empty, the first-join resync becomes
  required rather than optional. See `docs/spikes/S7-auto-pause.md`.
