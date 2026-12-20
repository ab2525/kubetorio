# Layout algorithm

KUB-46, spec §4.1 and §5. The layout engine lives in
`bridge/internal/layout`. It is a pure, deterministic in-memory allocator:
the caller observes cluster objects in first-seen order, and the engine
returns absolute tile rectangles and positions. It has no Kubernetes,
Factorio, RCON, or storage dependency.

![Kubetorio layout geography: Internet Edge north, plaza at origin, Node Yard west, System Quarter south-west, districts east and south](layout-algorithm.svg)

## Invariants

1. **Deterministic.** The same sequence of observations and the same clock
   produce the same snapshot.
2. **Stable.** Creating or deleting object X changes only X's placement.
   The sole exception is an overflow migration, which relocates the whole
   district.
3. **Non-overlapping.** Districts, rows, pod footprints, node footprints,
   and the fixed geography are disjoint. Property tests enforce this after
   every operation in randomized sequences.
4. **Chunk-aligned plots.** Every district plot starts on a 32-tile chunk
   boundary and is a whole number of chunks wide and deep.

The engine is intentionally **stateful**. Recomputing a compact layout from
current objects after every change would move surviving objects when an
earlier one disappeared. Assignments are therefore sticky: rows, plots,
slots, and node positions are never compacted.

## Geography

Coordinates are tiles; rectangles are top-left plus size with half-open
bounds. The plaza is centered on `(0, 0)`. X ranges are fixed when the
engine starts; only the southern extent grows.

| Region | Placement | Growth |
|---|---|---|
| Control Plane plaza | Centered at the origin, 4×4 chunks by default | Fixed |
| Internet Edge | Band north of the plaza and district field | Fixed |
| Node Yard | Immediately west of the plaza, 8 chunks wide by default | Adds rows south |
| System Quarter | South-west of the plaza, west of the Node Yard | Adds shelves south |
| Namespace districts | East of the plaza, starting at its north edge | Shelf-packs east, then south |

The default one-chunk gap between the plaza and the Node Yard, between the
Node Yard and the System Quarter, and between district plots is the
`StreetChunks` setting. District plot origins are aligned up to chunk
boundaries; the System Quarter origin is aligned down so its plots never
cross into the Node Yard.

`kube-system` is always a system namespace. Other protected namespaces can
be added with `Config.SystemNamespaces` or `NamespaceSpec.System`; they use
the System Quarter's independent shelf packer.

## Configuration (spec 5.2)

`DefaultConfig()` returns the spec values. Every spatial constant is
configurable. A completely zero `Config` passed to `New` also gets these
defaults; otherwise start from `DefaultConfig()` so every positive geometry
field is populated. In a non-zero config, optional zeros are deliberate:
`OverflowCooldown: 0` disables rate limiting, and zero margins stay zero.

| Setting | Default |
|---|---:|
| Chunk | 32 tiles |
| Pod slot | 4 tiles (3-tile machine + gap) |
| Workload row | 7 tiles |
| Plot classes | S 2×2, M 4×4, L 8×8, XL 16×16 chunks |
| District inner margin | 4 tiles |
| Row header zone | 8 tiles |
| Warehouse strip | 8 tiles, along the bottom |
| Street between plots/shelves | 1 chunk |
| Overflow cooldown | 10 minutes per district |

From those values the engine derives the usable geometry:

| Class | Plot | Rows | Slots/row | Pod capacity |
|---|---|---:|---:|---:|
| S | 64×64 | 6 | 12 | 72 |
| M | 128×128 | 16 | 28 | 448 |
| L | 256×256 | 34 | 60 | 2,040 |
| XL | 512×512 | 70 | 124 | 8,680 |

The S row count and capacity are the worked example in spec 5.2: 56×56
inside the walls, 48 tiles of row depth after the warehouse strip (6 rows),
and 48 tiles of row width after the header (12 pods).

## First-seen order

The engine records a monotonic first-seen sequence when it first observes an
object. Callers must therefore observe objects in the spec 5.3 order:

- initial informer objects: creation timestamp, namespace, name;
- later arrivals: arrival order.

`internal/kube.FirstSeen.Ordered()` already implements that ordering for the
informer set. Layout uses the recorded sequence only for allocation order
and deterministic tie-breaking; it never sorts current state by name to
re-pack it.

## District plot selection

At first sight of a namespace, the engine chooses the smallest plot class
whose pod capacity is at least `2 × object count`. The caller supplies the
object count (`NamespaceSpec.ObjectCount`). Counts are measured in
pod-slot equivalents because the spec expresses plot capacity in pods; the
geometric allocator still enforces actual row usage and can trigger overflow
when many non-pod objects consume rows. Later count updates never shrink or
re-classify the plot.

Plots are placed with **next-fit shelf packing** in first-seen order:

1. Keep the current shelf's y, height, and width fixed when its first plot
   is placed.
2. Append the next plot to the shelf if it fits in the remaining width and
   is no taller than the shelf.
3. Otherwise start a new shelf below the previous one, separated by one
   street, and use the new plot's height.
4. Never move an existing plot. Deleted plots leave holes; new plots append
   after the last one.

A district that migrates to a larger plot is allocated through the same
packer, so its new plot is also non-overlapping and stable. The abandoned
rectangle is not reused.

## Inside a district

```
plot (chunk-aligned)
┌──────────────────────────────────────────────┐
│ 4-tile margin                                │
│  ┌────────────────────────────────────────┐  │
│  │ row 0: [8-tile header][slot][slot]...  │  │  7 tiles
│  ├────────────────────────────────────────┤  │
│  │ row 1: [8-tile header][slot][slot]...  │  │  7 tiles
│  ├────────────────────────────────────────┤  │
│  │ ...                                    │  │
│  ├────────────────────────────────────────┤  │
│  │ warehouse strip, 8 tiles deep          │  │
│  └────────────────────────────────────────┘  │
└──────────────────────────────────────────────┘
```

- A row is 7 tiles deep. Its header zone is the first 8 tiles; pod slots
  start after it.
- A pod slot is 4 tiles wide. The exposed pod footprint is the 3×3 machine
  inside the slot; adjacent slots leave a one-tile gap.
- A workload claims one row on first sight. Workloads are processed in
  first-seen order and take the lowest free row. Existing rows are sticky;
  deleting a workload frees its rows for later workloads.
- Pods take the lowest free slot in their workload's rows, scanning rows
  top to bottom and slots left to right. Freed slots are reused. A workload
  that fills its rows claims another row; rows are appended in claim order
  and are never compacted.
- Bare pods share a special `LoosePods/loose-pods` workload row. It behaves
  like any other workload and wraps to more rows only if necessary.

### StatefulSet and DaemonSet slots

StatefulSet and DaemonSet pods use indexed slots rather than the lowest-free
rule:

- **StatefulSet:** slot index = ordinal, parsed from the pod name suffix
  (or supplied by `PodSpec.Ordinal`). Rows are addressed in claim order, so
  ordinal N stays in the same slot as the workload grows. A migration to a
  larger plot changes the number of slots per row; the engine reindexes
  StatefulSet pods by ordinal in the new geometry (allowed by the overflow
  exception).
- **DaemonSet:** slot index = the node's index in the Node Yard. The index
  is derived from the node's pool row and slot, so a node has a consistent
  slot in every DaemonSet and adding a node does not move existing pods.

## Node Yard

Nodes are grouped by node-pool label. `NodeSpec.Pool` can supply the value
directly; otherwise the configured label keys are tried in order
(`node-pool`, `node-pool.kubernetes.io/name`, common cloud/Karpenter keys).
Pools claim rows in first-seen order. Nodes within a pool take the lowest
free slot in that pool's rows, left to right starting nearest the plaza.
Deleting a node frees its slot; pool rows stay reserved so other nodes do
not move.

## Overflow

When a workload needs a row and the district has none free, the engine:

1. Chooses the smallest larger plot class that fits the required rows and
   the 2× object headroom (or the largest larger class if none fits).
2. Migrates the district to that plot, preserving row indices and
   assignments, and reindexes StatefulSet/DaemonSet pods for the new slot
   geometry.
3. Records an `overflow` event, writes a log line, and invokes the
   configured `Announcer` so the render layer can announce it in game chat.

An XL district has no larger class, so its unplaceable objects stay pending.

Migrations are rate-limited to **one per district per 10 minutes**. A second
overflow inside the window leaves the affected objects unplaced with
`Placed=false` and a `Pending` record (`Since`, `Reason`, `RetryAt`) rather
than moving the district again. `Engine.Tick(now)` retries pending
migrations; the controller calls it periodically. A pending migration is
cleared if the space pressure disappears first. Unplaced objects never
have rectangles, so the no-overlap invariant holds while they wait.

## Snapshots

`Engine.Snapshot()` returns a deep, deterministic copy:

- `Geography` — the five disjoint regions;
- `Districts` — plot, inner rectangle, warehouse, rows, workloads, pod
  placements, pending state, and last migration time;
- `Nodes` — pool, yard row/column, yard index, footprint, and position;
- `Events` — overflow events in occurrence order.

All slices are sorted by first-seen sequence with stable name tie-breakers;
map iteration order never reaches the snapshot. `District`, `Pod`, and
`Node` lookups are convenience wrappers around the same state.

For persistence, the engine exports `layout.State` and restores it with
`NewFromState` / `Engine.Restore`. The state is deliberately **not** the
`Snapshot` read model: it includes the next first-seen sequence, shelf state
(including holes), row owners, workload row claims and slot maps, pod
assignments, node/pool rows, last migration times, pending records, and
events. Restoring those fields restores both current positions and future
allocation behaviour.

The bridge stores one state value per kube context in a single bbolt file
(`layout.OpenStore`, `Engine.Save`, `layout.Load`). `Load` reports whether an
entry existed; a missing entry is the signal to rebuild.

`layout.RebuildFromDump(oracle.Snapshot, config)` is the lost-store recovery
path. It treats the rendered world as the assignment record:

- namespace/system zones provide plot rectangles and plot classes;
- `kt-node` entities provide Node Yard slots and pools;
- `kt-workload-header` entities provide workload row claims;
- `kt-pod` entities provide pod slots.

A district can be auto-created by a pod before its Namespace object arrives.
To preserve that distinction, the renderer should put
`layout.ZoneFlagNamespaceSeen` or `layout.ZoneFlagNamespaceUnseen` in the
zone's flags. A missing flag means seen, matching a normal namespace zone.

Entity identity uses the renderer's `namespace`, `role`, `workload`,
`workload_kind`, `pod`, `node`, `pool`, and `uid` tags, with conventional
key/label fallbacks for the M1 fixture form. Every observed object keeps its
exact position, and new allocations avoid all observed plots, rows and slots.
Unplaced pods are not rendered and are re-derived from the informer stream
after recovery. Allocation history that is not visible in the world
(abandoned shelves/rows and exact first-seen sequence numbers) is re-derived
deterministically, so the store remains authoritative for future allocation
behaviour.

## Tests

```sh
cd bridge && CGO_ENABLED=0 go test ./internal/layout -count=1
```

Unit tests cover the worked S-district capacity, plot-class headroom
boundaries, geography, first-seen shelf packing, row/slot reuse,
StatefulSet ordinals, DaemonSet node slots, loose pods, node pools,
overflow logging/announcement/rate limiting, and reindexing after
migration.

Persistence tests in `persist_test.go` and `rebuild_test.go` cover the three
KUB-47 recovery cases:

- save, close and reopen the bbolt file, then compare the complete snapshot
  and continue allocating identically;
- delete the store file, rebuild from a rendered `/kt-dump` snapshot, and
  verify every visible district, pod and node keeps its position;
- build the same observation sequence twice and compare the cold-start
  snapshots.

The property tests in `property_test.go` run randomized operation
sequences and assert:

- **No overlap** — fixed regions, plots, rows, pod footprints, and node
  footprints are disjoint, and plots remain chunk-aligned, including across
  overflow migrations.
- **Stability** — after every create/delete operation, every surviving
  placement is byte-for-byte unchanged; only the target object disappears
  or appears.
- **Determinism** — replaying the same recorded operation sequence into a
  fresh engine produces an identical snapshot, repeated snapshots are
  identical, and identical cold starts match.
