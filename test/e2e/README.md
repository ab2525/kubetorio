# Live read-only e2e harness (KUB-51)

This directory runs the M2 gate against a real cluster:

```
kind cluster (control-plane + worker)
  └── kind Docker network
        ├── headless Factorio (pinned image)
        └── bridge (linux/amd64 binary mounted from dist/)
```

The scenario tests are Go tests in the nested `bridge/e2e` module. They apply
manifests with `kubectl`, poll `/kt-dump` over RCON, and compare layout
signatures. Shell entry points in `scenarios/` make each scenario runnable on
its own; CI runs the whole suite.

## Prerequisites

- Docker with the compose plugin
- `kind` and `kubectl` (CI pins v0.33.0 and v1.31.0)
- Go (the version in `bridge/go.mod`)

`make e2e-live` builds the mod zip, the pinned Factorio image and
`dist/kubetorio-linux-amd64` before starting the harness.

## Run

```sh
make e2e-live                       # all scenarios
test/e2e/run-scenarios.sh           # same, via the test directory
test/e2e/scenarios/scale.sh         # one scenario on a fresh stack
test/e2e/scenarios/rolling-update.sh
```

The harness creates a uniquely named kind cluster, writes a temporary
kubeconfig and bridge config, starts `test/e2e/compose.yaml`, runs the
scenarios in order, then deletes the cluster and compose project. Set
`KUBETORIO_E2E_KEEP=1` to leave the stack running after a failure and inspect
it with `docker compose -p <project> -f test/e2e/compose.yaml logs`.

## Scenarios

| Script | What it proves |
|---|---|
| `scale.sh` | `kubectl scale` up/down appears in `/kt-dump` within the §10 latency budget (API observation → dump; kubectl→dump is logged too). |
| `delete-pod.sh` | The deleted pod's machine disappears and a replacement appears in a free slot. |
| `rolling-update.sh` | New-revision pods coexist with old ones and carry the `new-revision` badge; the old line then turns over without moving the header/nodes. |
| `restart-bridge.sh` | Restarting only the bridge leaves every entity in place. |
| `save-restart.sh` | Deleting the Factorio save and restarting recreates the same layout from the bridge's layout store. |
| `layout-store-rebuild.sh` | Deleting the bbolt layout store rebuilds it from `/kt-dump`; nothing moves. |
| `cold-starts-identical.sh` | Deleting both save and store twice yields identical cold-start layouts. |

`manifests/web.yaml` uses a short readiness delay so the rolling-update
scenario can observe old and new ReplicaSets side by side. Scenario images
are rebuilt locally and loaded into kind so the tests do not depend on a
registry pull from inside the nodes.

## Layout comparison

A layout signature is the keyed set of entity prototypes, positions and
directions plus zone rectangles. It intentionally excludes generation,
appearance render ids, surface/chunk counters, labels and status fields, so a
resync or a pod becoming ready does not count as movement. The restart and
cold-start scenarios compare those signatures exactly.