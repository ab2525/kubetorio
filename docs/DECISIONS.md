# Decisions

Resolved **VERIFY** items, version pins and changed decisions (spec §11). The
cross-cutting architecture choices live in [decisions/](decisions/); this log
keeps the implementation-level answers beside the code.

## 2026-12-02 — KUB-32: S10 UDP spike

- **Decision: do not adopt `helpers.send_udp`; RCON stays the only
  transport.** The server entrypoint does not pass `--enable-lua-udp`, and the
  mod must not call `helpers.recv_udp`. The throwaway harness is
  `test/spikes/s10-udp/`; the measurements are in
  [spikes/S10-udp.md](spikes/S10-udp.md).
- **Send path is stable, receive path is not.** On the pinned 2.0.77 headless
  build, send-only runs (including two 5-minute runs at up to 60,000-byte
  datagrams and 10 sends/tick) did not crash and lost nothing while the
  receiver drained. `helpers.recv_udp()` with a datagram pending reliably
  crashed the server (`TickClosure.cpp:91: Trying to add invalid input action
  to the closure`, exit 1) in six independent runs; the same datagram without
  the receive call was harmless. The flag enables both directions and there
  is no send-only switch.
- **UDP has no delivery signal.** A 65,507-byte payload is the maximum; larger
  payloads are dropped with only a server-log warning. With a 256 KiB receive
  buffer, a roughly four-second consumer stall lost 25% of the datagrams.
  A tight loop costs about 0.6–0.9 ms per call, so 50 sends/tick dropped the
  server to about 37 UPS and 100/tick to about 18 UPS.
- **Why not adopt a send-only hint path.** It would add a second transport and
  a full-server crash footgun for a latency optimization RCON polling already
  covers. Reliable player intents would need sequence numbers, acks and
  retries on top of UDP, which duplicates RCON request/response.
- **Revisit only if** a future pin fixes the receive-path crash and a measured
  latency need appears. Then use it send-only, at low rate, with sequence
  numbers, and treat datagrams as hints, never as a reliable transport.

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
  (saves hold cluster metadata and are disposable) and `auto_pause=false`.
  M0 keeps the world running so RCON probes do not depend on pause behavior;
  spike S7 decides the final idle policy.
- **Server flags.** The image entrypoint uses `--create`, `--start-server`,
  `--mod-directory`, `--server-settings`, `--rcon-bind` and
  `--rcon-password`. The headless boot job exercises all of them on every
  change.
