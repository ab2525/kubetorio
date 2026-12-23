# Decisions

Resolved **VERIFY** items, version pins and changed decisions (spec §11). The
cross-cutting architecture choices live in [decisions/](decisions/); this log
keeps the implementation-level answers beside the code.

## 2026-12-23 — RAD-56: the live floor is tested on every pull request, and an update is fast

- **Where it runs.** `TestHeadlessRAD54Floor` covers the whole path from the
  snapshot file to `/kt-dump`. It takes about 35 s, most of it waiting for a
  snapshot to turn 60 seconds old, so it stays in the `headless-hello` job.
- **One update with 500 items**, from reading the file to the mod's last reply,
  on an Apple Silicon Mac with the amd64 image emulated:

  | Update | Ops | Time |
  |---|---|---|
  | Whole floor, new surface | 701 | 429–489 ms |
  | Newest ticket of a pile moves | 3 | 14 ms |
  | Oldest ticket of a 100-item pile moves | 101 | 48 ms |
  | Nothing changed | 0 | 3 ms |

  The bridge reads the file once a second, so a change shows up to a second
  later than that. The test logs these numbers on every run and sets no limit.

## 2026-12-23 — RAD-53: the factory floor has fixed plots, and worlds carry belt loads

- **Fixed plots.** `floor.Render` gives every station a constant rectangle and
  stops its pile at 100 items and its workers at 10, so no ticket can move
  another station. Above a cap the zone label gives both numbers.
- **Slot keys.** Floor entities are keyed by slot (`item/build/000`); the ticket
  key is the label and the `item` tag. Items queue oldest first, so an arrival
  is usually one new entity and a departure relabels the slots behind it.
- **Belts.** One each way between neighbours, one item per move in 24 hours, up
  to a full belt (96). A move that skips a station rides every belt on its way.
- **`render.World.Loads`.** The reconciler now sends `belt.load`. A world must
  list every belt, empty ones too: a resync does not clear a belt it keeps.
  Kubernetes worlds have no loads and are unchanged.

## 2026-12-23 — RAD-51: belt items are sprites, set by `belt.load`

- **Sprites, not item stacks.** `belt.load` draws `item/<name>` render objects
  that target the `kt-belt` entity. Real items could be picked up by players
  and `kt-inserter`s, would flow onto the next belt (so a belt's contents
  would drift from the wanted set) and would land in a player's inventory when
  the belt is mined. Sprites have none of those paths, and the engine removes
  them with the belt.
- **Whole list, slot order.** `items` replaces the previous load; an identical
  list leaves the sprites alone and an empty one clears the belt. A belt that
  `ent.upsert` moves keeps its load. A resync does not clear the load of a
  belt it keeps, so send an empty `items` to clear one.
- **Cap of 8**, the slot count of a vanilla belt tile. A longer list draws the
  first 8 and returns an op error naming both numbers, so that op is not
  counted in `applied`. A sender should trim to the cap: the reconciler treats
  any op error as a reason to resync. Nothing in the bridge sends `belt.load`
  yet.
- **Motion.** Sprites do not ride a belt by themselves, so the mod updates
  their offsets every 2 ticks at vanilla belt speed, for loaded belts only.
  This is recurring Lua work, unlike the pod animation (spike S4); raise
  `BELT_ITEM_INTERVAL` if many loaded belts make it show up in a profile.

## 2026-12-20 — KUB-51: kind e2e harness and live read-only scenarios

- **Harness.** `test/e2e` is now also a Go module
  (`github.com/ab2525/kubetorio/bridge/e2e`, nested so it can import the
  bridge's `internal/oracle`/`internal/rcon`). `make e2e-live` builds the mod,
  pinned server image and a linux/amd64 bridge binary, creates a kind cluster,
  starts `test/e2e/compose.yaml` (headless Factorio + bridge on the kind Docker
  network) and runs `TestLiveReadOnly`. Scenario entry points live in
  `test/e2e/scenarios/*.sh`; the Go tests apply the manifests, poll
  `/kt-dump`, and compare layout signatures.
- **Pins.** kind **v0.33.0** (CI binary SHA-256
  `aee6151561422756b764a4ae28e7f44cda5af5a9eead3cc9985112b1de8d8e0d`),
  `kindest/node:v1.31.0`, and kubectl **v1.31.0** (SHA-256
  `7c27adc64a84d1c0cc3dcf7bf4b6e916cc00f3f576a2dbac51b318d926032437`).
  This resolves the "not pinned yet" note in the KUB-33 entry. Scenario images
  (`busybox:1.36`, `busybox:1.37`) are rebuilt as local single-platform tags
  and `kind load`ed; loading Docker Hub's multi-platform manifest directly
  fails with newer kind/containerd ("content digest not found").
- **Scenarios.** Scale up/down, delete-pod replacement in a free slot,
  rolling-update tint turnover, bridge restart with no movement, fresh save
  with the same layout, deleted layout store rebuilt from `/kt-dump` with no
  movement, and two cold starts producing identical layouts. Scale latency is
  measured from the Kubernetes API observation of the new pod set to the
  matching `/kt-dump`, which is the §10 "cluster event to visible" budget;
  kubectl-to-world time is logged separately because ReplicaSet creation and
  termination are not bridge latency.
- **Rebuild fix.** The M2 gate exposed a lost-store bug: the renderer keys
  namespace zones `namespace/<uid>` while `RebuildFromDump` treated the id
  suffix as the namespace name, so a real dump failed with "references
  namespace ... with no district zone". `districtZoneIdentity` now uses the
  zone label when the suffix is a UID (hand-written name ids are unchanged).
  A regression test rebuilds a dump whose zone ids are UID-based.
- **CI.** The `live-e2e` job installs the pinned tools and runs
  `make e2e-live FACTORIO_IMAGE=kubetorio-factorio:ci`. Failure logs include
  the compose services and the cluster pod list; `KUBETORIO_E2E_KEEP=1`
  leaves a local stack running for debugging.

## 2026-12-20 — KUB-50: world reconciler, debounce and resync

- **Observed mirror.** `bridge/internal/world` keys the acknowledged mirror
  by context. `Diff` is a deterministic desired-vs-observed comparison:
  changed surface/zones/entities are upserted, vanished zones/entities are
  removed, and status/badge-only changes use `ent.status`. `Apply` advances
  the mirror only from error-free `/kt-apply` replies; a reply with op
  errors, a bad sequence/acknowledgement, or a transport failure leaves
  that command's changes unobserved and marks the context for a full
  resync.
- **Debounce.** Status and badge changes for an existing entity use a
  trailing 200 ms per-entity debounce. Repeated observations of the same
  status do not extend it, a flap back to the acknowledged value cancels it,
  and a structural upsert carries its current status immediately. Each
  entity has an independent deadline; the command loop wakes on the earliest
  one so idle informer periods still flush status updates.
- **Resync.** The first plan for a context, and every plan after an apply
  failure, is a full mark-and-sweep: `resync.begin`, `surface.ensure`, the
  complete sorted zone/entity set, then `resync.end`. The generation starts
  above the value in `/kt-hello` so a bridge restart cannot reuse the save's
  current generation. A resync advances the observed mirror only after
  every command in it succeeds.
- **Live pipeline.** `world.Projector`/`SyncLayout` consume informer
  snapshots in first-seen order, map pods to their drawn controller
  (ReplicaSets resolve to their Deployment), preserve existing layout slots
  and render the desired world. `kubetorio run --config` enables the one
  observe-mode context; informer events trigger reconciliation, `/kt-poll`
  remains active, and each entity's debounce timer drives status flushes.
  Non-observe modes are refused until their milestone. The layout store is
  loaded before informers start, a missing/mismatched store is rebuilt from
  `/kt-dump`, and assignments are saved before the first draw. Unchanged
  pods keep their slots (status-only reconciles do not re-place them or
  advance the layout sequence), and the informer's current workload UID
  wins over a stale UID in an old pod's owner chain.
- **Configuration.** `--config`/`KUBETORIO_CONFIG` selects the context file;
  `--layout-store`/`KUBETORIO_LAYOUT_STORE` overrides the bbolt path
  (default: the user config directory); `--surface-label` and
  `--status-debounce` (default 200 ms) tune the live pipeline. Without
  `--config`, the existing handshake-and-poll behaviour is unchanged.
- **Tests.** Unit tests cover desired/observed diffing, acknowledgement
  gating, startup/error resync generations, trailing and per-entity
  debounce, status cancellation, structural upserts, and model→layout→render
  scale-up/removal stability (including unchanged-state and canonical-UID
  regressions).
## 2026-12-20 — KUB-49: pod appearance and rollout tint

- **State mapping.** `internal/render/appearance.go` turns each spec 4.3 pod
  state into a phase-level `status` and semantic badges. Running ready keeps
  the native assembling-machine working animation; running-not-ready adds
  `not-ready`; pending unscheduled adds `pending` (ghost tint); pending
  pulling/creating adds `waiting`; pull failures add `image-error`;
  `CrashLoopBackOff` adds `crash-loop`, `restarts-<n>` and the fire effect;
  `OOMKilled` adds `oom` and the restart count; terminating is a distinct
  `terminating` status/badge; Succeeded and Failed add their matching badges.
  Container counts remain a separate `containers-<n>` badge.
- **OOM is one-off.** The bridge keeps the `oom` badge while the current or
  last terminated container state is OOMKilled, so the observation survives
  polling. The mod keys the explosion off the restart count and fires it once
  per count; later identical upserts leave the scene untouched. The pod's
  current phase decides the steady appearance, so a running pod that survived
  OOM keeps its working animation after the explosion.
- **Rollout tint.** `model.Pod.IsNewRevision` is combined with the revisions
  actually present on pods: a tint requires old and new revisions to coexist.
  A scale-up or an unready pod within one revision is not a rollout, and a
  settled workload is not left tinted. The wire marker is the semantic
  `new-revision` badge; the mod renders it as a translucent cyan wash. Tinting
  is deliberately a badge rather than a new protocol field so `ent.status` can
  turn it on and off without a geometry update.
- **Mod visuals and oracle.** `mod/kubetorio/control.lua` applies the
  appearance: `disabled_by_script` freezes non-working machines, ghost
  prototypes and translucent overlays render pending/rollout states, badge
  sprites and restart-count text float above the pod, a cosmetic fire marks
  crash loops, OOM creates a one-off `big-explosion`, terminating uses a
  render-only deconstruction mark (never a real order, so construction robots
  cannot remove the pod), and Succeeded/Failed get a dark overlay. Every
  entity's `/kt-dump` record now carries an `appearance` object (mode,
  working/ghost/tinted/deconstructing/fire/explosion flags, explosion and
  restart counts, badge sprites, native entity status and render ids), so
  headless tests can assert the rendered treatment. Existing render-object
  ids stay out of oracle equality; a fixture may still assert them directly.
- **Tests/docs.** Table tests cover every state and rollout boundary. The
  headless KUB-49 test applies each status and checks the `/kt-dump`
  appearance, including idempotence of the one-off explosion. The prototype
  catalog and `kt-prototypes.sh` include `kt-badge-new-revision` and the
  non-damaging `kt-cosmetic-fire` prototype.

## 2026-12-20 — KUB-48: desired world rendering

- **Package boundary.** `bridge/internal/render` is a pure
  `model.Input + layout.Snapshot -> World` transform. `World` holds the
  surface label, namespace zones and entities, and `Ops()` emits
  `surface.ensure`, `zone.upsert` then sorted `ent.upsert` operations. It
  does not mutate Kubernetes objects or layout state, and the world
  reconciler (KUB-50) owns observed state, diffing and debounce.
- **Identity and order.** Zone IDs and entity keys use `<kind>/<uid>` with a
  namespace/name fallback only for synthetic objects. Zones sort by ID and
  entities by key; duplicate keys are an error. Namespace zones use the
  layout rectangle and a name-hash tint; the mod derives both the nameplate
  and map tag from the zone label/tint. Zones carry the
  `kt-namespace-seen`/`kt-namespace-unseen` flags consumed by KUB-47's
  `/kt-dump` rebuild, and entities carry the `namespace`/`role`/`uid`
  identity tags the rebuild uses.
- **Mapping.** Nodes use `kt-node`; Deployments, StatefulSets and DaemonSets
  use `kt-workload-header` with bridge-formatted
  `desired=… ready=… updated=…`; Jobs use `kt-job`; CronJobs use
  `kt-cronjob-header` with the `clock` badge and schedule. Bare pods render
  without a synthetic LoosePods header. Pod labels include the node name.
- **CPU tiers and badges.** A pod's effective CPU request (sum of containers,
  or the largest init container, plus overhead) selects `kt-pod-1` up to one
  core, `kt-pod-2` over one and up to two cores, and `kt-pod-3` above two
  cores. The tier prototypes share the existing void-energy fixed recipe and
  3×3 footprint. Pods with more than one container carry a
  `containers-<n>` badge; the count is also in tags. Fixed-completion Jobs
  show `succeeded=<n>/<completions>`; work-queue Jobs show `succeeded=<n>`
  rather than inventing a target. Suspended CronJobs use status/tags and do
  not get an extra badge. Pod phase is passed through as status for now; the
  full phase/rollout appearance mapping is KUB-49.
- **Tests/docs.** Golden files cover the complete desired world; unit tests
  cover tint determinism, tier boundaries and op ordering. Prototype docs
  and the headless prototype inventory include the new entities.

## 2026-12-20 — KUB-47: layout persistence and /kt-dump rebuild

- **Embedded store: bbolt v1.3.8.** The spec allows bbolt or SQLite. bbolt is
  pure Go, so it keeps the bridge's `CGO_ENABLED=0` build and the Alpine image
  intact; the SQLite options would have required either cgo or a much larger
  pure-Go driver. One bbolt file holds one JSON state value per kube context
  under the `layout-v1` bucket. The store is opened with a one-second lock
  timeout; a second bridge process cannot silently share it. No other
  database or filesystem format is involved.
- **What is persisted.** The store holds a versioned `layout.State`, not the
  read-model `Snapshot`: next first-seen sequence, both shelf packers
  (including empty shelves/holes), district class/rect/object count/namespace
  flags, every row owner, workload row claims and slot map, pod
  row/column/ordinal/placement, node-pool rows and node yard slots, last
  migration time, pending overflow records, and overflow events. Restoring
  those fields restores both current positions and future allocation
  behaviour. `NewFromState`/`Engine.Restore` validate the stored config and
  return `ErrConfigMismatch` instead of restoring onto different geometry.
  `Engine.Save` holds a save mutex across export and write so concurrent
  informer-driven saves cannot persist an older snapshot over a newer one.
- **Lost store recovery.** `layout.RebuildFromDump(oracle.Snapshot, config)`
  reads the rendered world: namespace/system zones give plot rectangles,
  `kt-node` entities give yard slots, `kt-workload-header` entities give row
  ownership, and `kt-pod` entities give pod slots. Identities use the
  renderer's `namespace`, `role`, `workload`, `workload_kind`, `pod`, `node`,
  `pool`, and `uid` tags, with key/label fallbacks for the M1 fixture form.
  Every observed object keeps its exact position, and new allocations avoid
  all observed plots/rows/slots. Unplaced pods are not in `/kt-dump`; they are
  re-derived from the informer stream after recovery. Allocation history that
  is not visible in the world (abandoned shelves/rows and exact first-seen
  sequence numbers) is re-derived deterministically, so the store remains
  the authoritative source for future allocation behaviour. The renderer marks
  a pod-auto-created district with the `kt-namespace-unseen` zone flag (and
  `kt-namespace-seen` once the namespace object arrives), so a rebuild
  preserves whether the first namespace observation may still reclassify the
  plot. A missing flag means seen. DaemonSet node fallback uses the pod's row
  position within its workload, not the absolute district row.
- **Tests.** A restart test saves a multi-district, multi-class world with
  freed slots, holes, nodes, StatefulSet/DaemonSet pods, overflow events and
  pending state, reopens the file, and compares the full snapshot plus
  subsequent allocations. A lost-store test deletes the bbolt file, rebuilds
  from a rendered `/kt-dump` snapshot, and compares every visible district,
  pod and node position plus subsequent allocations. Additional regressions
  cover explicit empty config slices, concurrent saves, unseen-namespace
  reclassification, and tagless DaemonSet node inference. A cold-start test
  builds the same observation sequence twice. `make test` and `make lint`
  pass.

## 2026-12-20 — KUB-44: informers for core workload kinds

- **Config.** `bridge/internal/kube` loads one spec 8.4 context from the
  `contexts` list. An omitted `mode` defaults to `observe`; the other spec
  modes (`dryrun`, `operate`) are accepted for later milestones. A leading
  `~/` in `kubeconfig` expands to the user's home; an empty kubeconfig uses
  the standard client-go loading rules. Other spec 8.4 sections are decoded
  and ignored so a complete config stays valid as later tickets add fields.
- **Read-only observe credentials.** `ContextConfig.ReadOnly()` is true only
  for observe. In that mode `NewClient` wraps the REST transport so only GET
  requests leave the process (Kubernetes get, list and watch), even if the
  kubeconfig credentials allow more. `deploy/rbac/observe.yaml` provides the
  matching ServiceAccount, ClusterRole and binding with exactly
  `get/list/watch` on namespaces, nodes, pods, deployments, replicasets,
  statefulsets, daemonsets, jobs and cronjobs; no secrets and no mutating
  verbs. Dry-run and operate are intentionally not read-only.
- **Informer set.** `NewSet` owns one `SharedInformerFactory` (no periodic
  resync) for Namespace, Node, Pod, Deployment, ReplicaSet, StatefulSet,
  DaemonSet, Job and CronJob. `Start` is non-blocking and
  `WaitForCacheSync` reports which caches did not sync.
- **First-seen order.** The informer handlers use client-go's
  `OnAdd(obj, isInInitialList)` flag, so initial-list and later arrivals are
  distinguished by the informer itself rather than by timing. `FirstSeen`
  keeps the first sighting only, sorts initial entries by creation
  timestamp, namespace, name (kind and UID are deterministic tie-breakers), and appends later
  arrivals in arrival order (spec 5.3). Deletion forgets the entry so a
  recreated object gets a fresh first sighting.
- **Dependencies.** `k8s.io/api`, `k8s.io/apimachinery` and
  `k8s.io/client-go` are pinned to **v0.27.4**, which builds with the
  repository's Go 1.21 toolchain and exposes the initial-list flag. The
  client-go choice itself is ADR 0001, not a new dependency decision.
- **Tests.** Fake clientsets cover all nine informers, initial-list ordering,
  later arrivals, config defaults, the read-only transport, and the RBAC
  manifest's exact verb/resource set.

## 2026-12-05 — KUB-40: mod outbox and /kt-poll

- **Outbox.** `on_player_joined_game` and `on_player_left_game` append
  `{event="player.join", player=name}` / `{event="player.leave", player=name}`
  to the same `storage.outbox` that KUB-37 initialised. The handlers are
  deterministic and run on every peer, so every peer's storage copy stays
  identical. The RCON-only `/kt-poll` command returns the queued events as a
  JSON array in order and clears the outbox in that same command; an empty
  outbox is `[]`. It reuses the oracle's explicit JSON writer, so the reply is
  always an array rather than the ambiguous `{}` of
  `helpers.table_to_json({})`.
- **Bridge polling.** `bridge/internal/poller` executes `/kt-poll` and decodes
  the reply with `protocol.DecodeEvents`. `kubetorio run` polls immediately and
  then every `--poll-interval` / `KUBETORIO_POLL_INTERVAL`, defaulting to
  **250 ms** from spec 6.3, and prints each decoded event as JSON. The command
  remains the only consumer of the outbox; apply results stay in `/kt-apply`
  replies.
- **Headless test.** The temporary test hook simulates join/leave by calling
  the same enqueue helpers as the real handlers because a headless server has
  no client. The oracle test checks that the outbox count is visible in
  `/kt-dump`, that the seeded events drain in order, that a second poll is
  empty, and that a simulated join/leave round-trips before the next poll
  clears it.

## 2026-12-05 — KUB-37: /kt-dump oracle and Go headless harness

- **Storage layout.** `mod/kubetorio/control.lua` now initialises the spec
  7.2 state (`protocol_version`, per-context `generation`, `entities`,
  `by_unit`, `zones`, `pending`, `outbox`, `frozen`) in `on_init` and
  `on_configuration_changed`, and defensively on every RCON command.
  `/kt-dump` reports the context generation, the frozen flag and a bounded
  storage summary (per-context entity/by-unit/zone/pending counts and the
  global outbox count) alongside the paged records.
- **Paging and schema.** Entities are sorted by key and precede zones sorted
  by id. A page has at most 100 records; `cursor` is a zero-based offset into
  that ordered concatenation and `next_cursor` is `null` on the final page.
  Entity records carry `key`, `proto`, `position`, `status`, `badges`, `gen`
  and any label/direction/tags. Zone records carry `id`/`key`, kind, proto,
  `rect`, top-left `position`, label, status, badges and any flags/tint/gen. The full schema is in `docs/PROTOCOL.md`.
- **Empty arrays.** On 2.1.25 `helpers.table_to_json({})` emits `{}`, so the
  oracle uses a small explicit JSON writer with array and null markers.
  Empty entity, zone and badge collections are therefore always `[]`, never
  an ambiguous object. The headless test also round-trips quotes,
  backslashes, newlines and non-ASCII tag text through that writer.
- **Harness.** `bridge/internal/oracle` owns the dump types, parser,
  page-continuity validation and snapshot comparison.
  `bridge/internal/headless` starts the pinned image on a dynamic loopback
  RCON port, waits for `/kt-hello`, and executes commands from Go tests.
  Because a second fixture mod's `storage` writes were not visible to
  Kubetorio on 2.1.25, the harness appends a test-only seed hook to a
  temporary extraction of the production mod; the shipped zip is unchanged.
  The test seeds 105 entities and three zones, checks pages of 100 and 8,
  and compares the merged dump with the expected snapshot.
- **CI.** `headless-hello` now runs `go test ./internal/headless` after the
  existing shell smoke tests. `make e2e` builds the mod and pinned image and
  runs the same test; ordinary `go test ./...` skips it unless
  `KUBETORIO_FACTORIO_IMAGE` is set.

## 2026-12-05 — KUB-138: Factorio pin moves to 2.1.25

- **Pins.** `deploy/compose/Dockerfile.factorio` now pins
  `FACTORIO_VERSION=2.1.25` and SHA-256
  `78da2f5aa99e9e0af7586d6bf82c04aae91165d53036720dabb26e855688f3ae`,
  re-downloaded and verified on 2026-12-05. `mod/kubetorio/info.json`
  declares `factorio_version` `"2.1"` and `base >= 2.1`, because 2.1 rejects
  a mod that declares 2.0. This supersedes the 2.0.x pin recorded in the
  KUB-33 and KUB-22 entries below and ADR 0001's version pin; the new
  [ADR 0008](decisions/0008-factorio-2-1-headless-pin.md) records the
  decision.
- **Mod set.** Factorio 2.1 adds the built-in `recycler` mod, enabled by
  default. Base-only Steam clients have no data for it and refuse the join
  with `ModsMismatch`, so `deploy/compose/mod-list.json` now disables
  `recycler` alongside `space-age`, `quality` and `elevated-rails`. The
  KUB-34 demo verified that a stock Steam 2.1.25 client without Space Age
  joins the compose dev server with this list.
- **Spikes.** The harnesses declare `factorio_version` 2.1 / `base >= 2.1`
  and use 2.1.25 version checks; none targets the old pin. Their historical
  write-ups keep the conditions under which each run happened.
- **S2/S6/S9 caveat closed.** Those spikes ran on 2.1.25 while the product
  pin was 2.0.x, because the matching beta client could not be selected
  non-interactively. The pin is now 2.1.25, the version those runs used, so
  their re-run-on-the-pin caveats are closed. The historical entries below
  stay unchanged as the record of what ran when.
- **Protocol and CI.** Protocol stays **1.0**. `headless-hello` builds the
  2.1.25 image and asserts `kt-hello OK: mod 0.0.1, protocol 1.0`. KUB-87's
  experimental CI job should now track 2.1.x/next.

## 2026-12-05 — KUB-33: M0 VERIFY sweep, budgets, pins, prior art

Remaining spec §0 and §3–7 VERIFY items, checked inside a mod on the pinned
image (`Version: 2.0.77 (build 84539, linux64, headless)`) with
`test/spikes/m0-verify.sh`. Every §3–7 VERIFY is now resolved here or in an
earlier entry below.

- **API renames (§0.4) confirmed.** `storage` is a table and `global` is nil.
  `helpers.table_to_json`, `json_to_table`, `write_file`, `encode_string`,
  `decode_string` and `send_udp` exist; none of them exists on `game`.
  `script.register_on_object_destroyed` exists and
  `script.register_on_entity_destroyed` does not.
- **Event names (§7.2) confirmed.** `defines.events` has
  `on_player_mined_entity`, `on_entity_died`, `on_marked_for_deconstruction`,
  `on_built_entity`, `on_gui_opened`, `on_gui_click`,
  `on_player_joined_game`, `on_player_left_game` and `on_object_destroyed`;
  `on_entity_destroyed` is gone. Mining payload behaviour is in the KUB-30
  entry.
- **mod-list default (§3) is unsafe, so the explicit list stays.** A mod
  directory without `mod-list.json` gets one with `base`, `elevated-rails`,
  `quality`, `space-age` and every found mod **enabled**. Relying on the
  default would turn Space Age on and lock out base-game clients;
  `deploy/compose/mod-list.json` disables the three explicitly (KUB-22).
- **Server flags (§11) confirmed by `factorio --help` on 2.0.77.**
  `--start-server FILE`, `--create FILE`, `--map-gen-settings FILE`,
  `--server-settings FILE`, `--mod-directory PATH`, `--rcon-bind
  ADDRESS:PORT` and `--rcon-password PASSWORD` all exist. The entrypoint uses
  all but `--map-gen-settings`; lab tiles come from the surface API (KUB-27),
  so no map-gen file is needed. `--enable-lua-udp` exists and stays off
  (KUB-32).
- **Latest stable (§3) has moved to 2.1.** On 2026-12-05
  https://factorio.com/api/latest-releases reported stable **2.1.25**
  (experimental 2.1.26), as on 2026-12-02. The spec's "stable 2.0.77, 2.1
  experimental" is out of date; the pin stays **2.0.77** per decision 0001
  until an explicit upgrade ticket. The §13 "CI job against experimental"
  mitigation now has to track 2.1.x. S2, S6 and S9 ran on 2.1.25 because no
  2.0.77 client could be selected; their re-run caveats below still stand.
- **Other §3–7 VERIFYs** were settled by the spikes: RCON replication §3
  (S2, KUB-24), lab tiles/always-day and chunk/chart rule §4.1/§7.2 (S5,
  KUB-27), RCON packet limit §6.1 (S1, KUB-23), pod prototype §7.1 (S4,
  KUB-26). Read visibility §9 is S9 (KUB-31). kwok for scale tests (§10) is
  out of the M0 scope and stays with M6.
- **Spec updated.** `kubetorio-spec.md` (Tomrade Files) now records these
  answers in §0.4, §3, §4.1, §6.1, §7.1, §7.2, §9, §10, §11, §13 and §15;
  no VERIFY remains in §0.4 or §3–7.

**Performance budgets (§10), revised from S1, S4 and S5.** M6 enforces these.

| Budget | Was | Now | Evidence |
|---|---|---|---|
| Cluster event to visible in game, p95 | under 2 s | under 2 s | Transport adds one tick per command (S1: 16.9 ms mean); the rest is informer and reconcile time, not yet measured |
| Initial render of 2,000 entities | under 30 s | under 10 s | Batched `ent.upsert` ops encode to ~27 B each, so 2,000 fit in ~16 commands of 3,500 B (~0.3 s at 60 commands/s, S1); the margin covers per-op Lua cost and zone generation |
| XL zone (16×16 chunks) generated and charted | — | under 1 s | New. S5: 47–149 ms forced generation, ~400 ms (24 ticks) to chart with a player connected |
| Server UPS, 5,000 pod entities, one client | 55 or higher | 55 or higher | S4: 60.00 UPS, 0.279 ms/tick with no client; S2: client replication clean. Kept, because production pods add labels, badges and overlays S4 did not draw |
| Bridge memory, 5,000 pods, one context | under 500 MB | under 500 MB | Not measurable until informers exist (M2) |
| Full resync leaves the dump unchanged | always | always | — |

**Pinned versions.**

- Factorio headless **2.0.77** (build 84539), tarball SHA-256
  `c4efc11529f74d37c96933e291e0db73fd9f5aa4738913d9301b24680b3e947f`
  (`deploy/compose/Dockerfile.factorio`, base `ubuntu:24.04`). Mod
  `info.json`: `factorio_version` `"2.0"`, mod version 0.0.1.
- Go **1.21** (`bridge/go.mod`; CI reads it through `setup-go`
  `go-version-file`); bridge image `golang:1.21-alpine` build, `alpine:3.20`
  runtime. No third-party Go modules yet.
- CI actions: `actions/checkout@v4`, `actions/setup-go@v5` on
  `ubuntu-latest`.
- Not pinned yet: kind and its node image (`make dev` uses the installed
  kind's default) and kubectl. Pin them with the first ticket that depends on
  a Kubernetes version (M2 informers).

**Prior art (§15), repeated 2026-12-05.** Still no project renders Kubernetes
inside Factorio. Searches: web ("Kubernetes Factorio mod", "factorio
kubernetes github"), GitHub repository search, and the full mod-portal list
(`/api/mods?page_size=max`, 25,623 mods): no name, title or summary mentions
Kubernetes, k8s or kubectl, and `kubetorio` is free. New neighbours:

- KubeFactory (https://github.com/DasCondor/kubefactory): a standalone Godot
  first-person factory game that views and manages Kubernetes clusters and
  Docker. Same idea, not Factorio; worth reading for the pod/service
  metaphors and its "cluster permissions are the security boundary" stance.
- CubeHarvest: Cluster Frontier (https://bogay.itch.io/cubeharvest): a Rust
  game that renders a real cluster as a mining operation and recommends kwok
  for safe play.
- KubeInvaders (https://lucky-sideburn.github.io/kubeinvaders): chaos
  engineering as Space Invaders.
- kubedoom (https://github.com/storax/kubedoom): re-checked; still kills pods
  (and, in a newer mode, namespaces) by shooting them in Doom.
- Clusterio (https://github.com/clusterio/factorioClusterio) is still active
  and remains the closest bridge-plus-mod architecture reference.

## 2026-12-04 — KUB-28: spike S6 private mod sync

- **Private mods work only after an exact-version manual copy.** A client with
  no copy of `s6private` is refused with `ModsMismatch`. Accepting the
  join-time sync downloads the portal catalogue, writes the server's private
  mod into the client's `mod-list.json` as `enabled: false` with the server
  version, and restarts, but it cannot download a mod that is not on the
  portal (both `s6private` and `kubetorio` returned 404 from the mod API), so
  the client still cannot join. A matching zip copied into the client's
  `mods/` folder is enabled by sync and joins normally; the final check must
  be the real client handshake, not the mod-list entry.
- **`--sync-mods` is a false-positive trap.** The headless sync path prints
  `Mods synced` and exits 0 even when it left a private mod disabled and
  downloaded nothing. The same applies to a disabled `mod-list.json` entry:
  it records what the server wants, not what the client has. Do not use
  either as a join-readiness check.
- **Exact version is required for private distribution.** Sync records the
  server's version, but with only `s6private_0.0.2.zip` for a 0.0.1 server it
  still wrote `enabled: true, version: 0.0.1`; the game then loaded the
  installed 0.0.2, so the join remained a version mismatch. The manual
  procedure is `make mod-zip`, copy `dist/kubetorio_<version>.zip` unchanged
  into `~/Library/Application Support/factorio/mods/`, enable Kubetorio in
  Mods (or `mod-list.json`), verify the version, then join
  `127.0.0.1:34197` with the game password (`kubetorio` by default).
  `test/spikes/s6-mod-sync.sh` backs up and restores the client mod folder.
- **Distribution consequence.** Private development is viable with the manual
  copy, but every update needs an exact-version handoff to each client.
  Decision 0002's public portal target remains the lower-friction option; S6
  does not change it. Evidence: [spikes/S6-mod-sync.md](spikes/S6-mod-sync.md).
- **Version caveat.** The run used the installed Steam 2.1.25 client/server,
  as S2 and S9 did, because the 2.0.77 beta could not be selected
  non-interactively. Re-confirm the GUI dialog and restart behaviour on the
  pinned 2.0.77 client when available; the pin itself is unchanged.

## 2026-12-04 — KUB-31: spike S9 read visibility

- **Read visibility is shared.** On Factorio 2.1.25 (the installed Steam
  client; 2.0.77 is still the product pin), a server and one loopback client
  both received RCON payloads for a world label, a one-player GUI payload and
  log lines. The client could read the label (rendering text and chart tag)
  and the GUI text-box back from its own state. The one-player GUI was not a
  privacy boundary: the payload was in the replicated command, in the saved
  GUI, and in the map served to the rejoining client. A second graphical
  client could not be kept as a stable peer (the server never reported two
  connected players; across attempts the second process was refused or
  crashed in Steam), so
  the non-target-peer evidence comes from the save and the rejoining client,
  not from a second live screen. Evidence:
  `docs/spikes/S9-visibility.md` and `test/spikes/s9-visibility.sh` (28/28
  checks).
- **Saves are the disclosure boundary.** Decompressing the `level.datN` zlib
  streams showed the label, GUI payload, pod-log line and `game.print` line in
  the server save and in the exact `mp-save-*.zip` served to the rejoining
  client. After a server restart the one-player GUI still existed with its
  payload while the player was disconnected, and the rejoining client read it
  again. Treat every bridge-to-mod payload as visible to all players and
  persistent in saves/autosaves; per-player RBAC applies to writes only.
  `gui.data` must not carry secret values, and pod logs keep the double
  opt-in/default-off rule and the warning that lines reach every client and
  are stored in saves.
- **`log()` is not game state.** A `log()` token executed on the client and
  appeared in its `factorio-current.log`, but was absent from the save. Use
  `game.print`/GUI text for player-visible log lines and do not use `log()` as
  the bridge's log-delivery mechanism or as a save-visibility oracle.
- **Version caveat.** The run used 2.1.25 because Steam auto-updated the only
  installed client and the 2.0.77 beta cannot be selected non-interactively
  (the S2 constraint). The throwaway mod is patched to the running
  major.minor; the product pin is unchanged. Re-run on 2.0.77 when a client is
  available.

## 2026-12-04 — KUB-24: spike S2 RCON replication

- **RCON commands are replicated as input actions.** With a real Steam
  client connected, a counter incremented inside every RCON command handler
  advanced identically on both peers (148 at the last common tick), and
  `storage` written inside an RCON command appeared in the client's own
  `storage` (`s2_marker = "final"`, `s2_counter = 60`). Entity sets matched
  at the same tick: 2,010 common ticks with zero mismatches at lag 0, while
  lag 1 already had 80. The client stayed connected, no `desync` line
  appeared in either log and no desync report was written. Evidence:
  `docs/spikes/S2-replication.md` and
  `test/spikes/s2-replication/`.
- **Transport consequence.** `/kt-apply` ops applied inside an RCON command
  handler are safe: the command runs on the server and every client, so
  command-driven world and storage changes converge. Command handlers must
  be deterministic and must not read server-only state. Storage written
  outside a replicated command would not reach clients. `rcon.print` is
  callable on the client during command execution (the RCON caller still
  receives only the server's reply).
- **Version caveat.** Steam had auto-updated the only installed client to
  **2.1.25** (build 88022), and the 2.0.77 beta could not be selected
  non-interactively. The spike therefore ran a loopback 2.1.25 server and
  the 2.1.25 Steam client, not the pinned 2.0.77 dev image. Re-run
  `test/spikes/s2-replication/run.sh` on 2.0.77 when a 2.0.77 client is
  available; the product pin is unchanged.

## 2026-12-04 — KUB-30: spike S8 mining events

- **No-result `kt-*` prototypes must be minable with no result, not
  `minable = nil`.** On 2.0.77, `minable = {mining_time = 0.5 }` (no `result`
  or `results`) mines successfully and raises `on_player_mined_entity` with an
  empty buffer; `on_player_mined_item` does not fire and no item reaches the
  player or the ground. `minable = {mining_time = 0.5, results = {}}` behaves
  the same. `minable = nil` cannot be mined (even
  `player.mine_entity(entity, true)`), cannot be marked for deconstruction,
  and raises neither the mining nor the mark event (`on_entity_died` still
  fires). S4's `asm.minable = nil` was harmless for its UPS
  measurement but must not be copied into production prototypes. The 2.0.77
  `MinableProperties` docs say: "If you want the entity to not be minable,
  don't specify the minable properties, if you want it to be minable with no
  result item, don't specify the result at all."
- **Event names and payloads.** The 2.0.77 API names are
  `on_player_mined_entity`, `on_entity_died` and
  `on_marked_for_deconstruction`; `on_player_mined_item` is also valid but a
  no-result prototype does not raise it. `on_entity_died` fires for both the
  minable and `minable = nil` clones and its `loot` is empty for the no-result
  prototype. `on_marked_for_deconstruction` fires only for the minable form.
- **Same-tick placeholder.** In `on_player_mined_entity` the entity is still
  valid and its position is readable; `surface.create_entity{name =
  "kt-terminating", position = ..., force = ...}` succeeds directly in the
  handler, the placeholder survives after the mined entity is removed, and
  `game.tick` is unchanged. The same direct create works in `on_entity_died`.
  In `on_marked_for_deconstruction` the original stays marked, so a true
  replacement must `destroy()` it and then create the placeholder in the same
  handler; capture position/force before destroying. Destroying in the mark
  handler did not raise `on_cancelled_deconstruction`.
- **Headless driver.** A 2.0.77 headless server has no `LuaPlayer`, and
  `player.mine_entity` needs a character; `LuaEntity.mine` does not raise
  `on_player_mined_entity` (only `script_raised_destroy`), and 2.0.77 has no
  `--test-scenario`. `test/spikes/s8-mining.sh` therefore starts the headless
  server, attaches a loopback client with `--mp-connect`, waits for the
  character and runs the 81-check suite over RCON. Evidence:
  `docs/spikes/S8-mining.md`.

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

## 2026-12-02 — KUB-25: spike S3 payload encoding

- **Envelope encoding.** `helpers.decode_string` expects **zlib (RFC 1950)
  followed by standard padded base64**, not raw DEFLATE. The probe sent a
  sample envelope through Go `compress/zlib` + `base64.StdEncoding` and through
  `compress/flate` + `base64.StdEncoding`: the zlib form decoded and survived
  `helpers.json_to_table` with nested ops intact; the raw-DEFLATE form returned
  `nil`. The reverse direction matches: `helpers.encode_string` output
  base64-decodes to a `78 da` zlib stream that Go `compress/zlib` reads back
  exactly, while `compress/flate` rejects it.
- **Protocol consequence.** `internal/protocol` must compress envelope JSON
  with `compress/zlib`, then encode with `base64.StdEncoding`; decode
  `helpers.encode_string` payloads with `base64.StdEncoding` and `zlib.NewReader`.
  Factorio 2.0.77 also tolerated unpadded base64, but the protocol does not rely
  on that. Evidence and reproduction: `docs/spikes/S3-encoding.md` and
  `test/spikes/s3-encoding.sh`.

## 2026-12-04 — KUB-27: surfaces, teleport, remote view and charting

- **Context surfaces (spec §4.1, §7.2).** `game.create_surface(name)` with
  `surface.generate_with_lab_tiles = true` and `surface.always_day = true`
  before generation is confirmed on 2.0.77. Chunks generate with `lab-dark-1`
  and `darkness` stays 0. On a lab surface a generation request is expanded by
  three chunks per side (radius 0 → 7×7, radius 4 → 15×15), unlike a normal
  surface. Layout code must verify `is_chunk_generated` rather than assume
  the requested area.
- **Teleport and map view.** `player.teleport(position, surface)` returns
  true, moves the character and switches the client view; screenshots taken
  after teleporting between two lab surfaces confirmed the switch. A fresh
  `--create` map joins players into the freeplay cutscene, so probes must
  `exit_cutscene()` / `create_character()` first; production spawn handling
  is separate.
- **Remote view.** `set_controller({type = defines.controllers.remote,
  surface = ..., position = ...})` does look at another context's surface
  without moving the character. It is **not** used for V1 navigation:
  `player.surface` becomes the remote surface, and returning to the character
  errors unless the remote controller is first moved back to the character's
  surface. V1 uses `player.teleport`; a later read-only peek must track
  `player.character.surface` as the physical location.
- **Generation and chart rule (spec §7.2).** `request_to_generate_chunks`
  queues; `force_generate_chunk_requests()` blocks and generates. For an
  exact 16×16-chunk lab plot, four radius-4 requests around adjacent chunk
  centres plus one forced generation produced 256 chunks with none outside.
  `force.chart(surface, area)` is asynchronous; completion arrives through
  `on_chunk_charted` / `is_chunk_charted`. On 2.0.77 charting did not advance
  while the force had no connected players, so chart-dependent drawing must
  wait for a player to join. Generate and chart once per zone, never per
  entity, before drawing entities or map tags.
- **Why generate/chart before drawing.** The calls do not hard-fail: an
  entity created on an ungenerated chunk stayed on an `out-of-map` tile, and
  a chart tag created on an uncharted chunk existed but was not on a charted
  map. The rule prevents invisible/misplaced output rather than an exception.
- **Cost.** On the M3 Pro headless host, quiet-run blocking generation for
  256 lab chunks was about 47–68 ms (one loaded run 149 ms). The `force.chart`
  call was under 0.1 ms; the 256 chunks then charted over **24 ticks
  (~400 ms)** with one connected client. Treat chart completion as a
  multi-tick budget, not a synchronous call.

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

## 2026-12-02 — KUB-23: spike S1 (RCON transport)

Measured on the pinned 2.0.77 headless image; method and full tables are in
[spikes/S1-rcon.md](spikes/S1-rcon.md).

- **RCON size limits.** The Source RCON 4096-byte cap does not apply. An
  inbound command packet is terminated when its total wire size reaches
  100 MiB: the largest surviving packet length field was 100 MiB − 5
  (104,857,595 B), while 100 MiB − 4 was refused. For `/kt-apply <payload>`
  that leaves at most 104,857,575 B of encoded payload. Outbound `rcon.print`
  replies survived to at least 512 MiB; no server-side reply cap was found.
  `rcon.print` appends one trailing newline.
- **`maxCommandBytes` default.** Keep `factorio.rcon.maxCommandBytes` at
  **3500 bytes** of encoded `/kt-apply` payload. The old 4096 assumption was
  wrong, but 3500 remains the policy: it fits one tick, leaves large headroom
  and bounds head-of-line blocking and per-tick Lua work. Larger commands are
  legal but slow (64 MiB took ~99 s to receive in the probe).
- **Expected throughput.** Plan on **60 request/response commands/s** per RCON
  connection: measured 59.3 commands/s for `/s1-ping` (one per 60 UPS tick,
  mean 16.86 ms) and 59.7 commands/s with a 3500-byte payload (~209,000
  payload B/s). Pipelined trivial commands drained at ~120,000/s with no reply
  loss or tick stall through 1,000,000 queued, so RCON burst capacity is not
  the bottleneck; the ack-per-command pattern and real per-command Lua work
  are. Batch more ops per command before considering pipelining.
- **Bridge packet limit.** `--rcon-max-packet-size` (1 MiB body plus framing)
  is a client-side policy, not a Factorio limit. Leave it for M0; choose
  `/kt-dump` page sizes with it in mind or raise it deliberately.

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

## 2026-12-02 — KUB-26: spike S4 pod prototype

- **Pod prototype.** Use **(a) an assembling machine with a void energy source
  and a hidden, ingredient-free fixed recipe** (spec §7.1). On Factorio 2.0.77
  all 5,000 machines report `entity_status.working` and `is_crafting()`, their
  `crafting_progress` advances, and `disabled_by_script` freezes the native
  animation for non-running phases, so no per-tick Lua is needed. Option (b),
  `simple-entity-with-owner` with five graphic variations, also works and is
  slightly cheaper, but it is static and needs Lua for state changes. The
  production `kt-pod` clone and its phase badges/overlays belong to the
  pod-rendering ticket; see `docs/spikes/S4-pod-prototype.md`.
- **UPS at 5,000.** On the native mac-arm64 2.0.77 headless server (Apple M3
  Pro, no client, 30 s live samples) the empty baseline, (b) and (a) hold
  **60.00, 59.99 and 60.00 UPS** respectively. Update-only `--benchmark` (6,000 ticks × 5, median) gives
  **0.201 ms/tick (~4,971 max UPS)** empty, **0.188 ms/tick (~5,313)** for (b)
  and **0.279 ms/tick (~3,590)** for (a). Both candidates clear the §10 budget
  of 55 UPS with 5,000 pods and one client; the client replication cost is S2
  and M6 enforces the full budget on the pinned Linux image.
