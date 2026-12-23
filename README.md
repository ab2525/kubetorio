# kubetorio

A factorio mod and bridge layer for managing your kubernetes clusters. You already spend all night in Factorio, why not all day too?

The bridge is Go, the mod is Lua, and the two talk over RCON through a stock
Factorio 2.1.x headless server. See [CLAUDE.md](CLAUDE.md) for the stack, the
build/test/lint commands, the repository layout and the Tomrade conventions.
Cross-cutting choices are recorded in [docs/decisions/](docs/decisions/).
The advisory Ergo/Ponytail pull-request review, its AWS OIDC setup and its
cost/limits are documented in [docs/ADVISORY_REVIEW.md](docs/ADVISORY_REVIEW.md).

## Draw a factory floor from a file

`kubetorio run --floor FILE` draws a [floor snapshot](docs/floor-snapshot-v1.md)
instead of a cluster. It needs no Kubernetes and is read-only. To try it with the
example file, start only the Factorio server and point the bridge at a folder
that holds the snapshot:

```sh
make mod-zip
mkdir -p dist/floor
cp bridge/internal/floor/testdata/floor-snapshot-v1.json dist/floor/floor.json
export COMPOSE_FILE=deploy/compose/compose.yaml
docker compose up --build -d factorio
docker compose build bridge
docker compose run --rm -v "$PWD/dist/floor:/floor:ro" bridge run --floor /floor/floor.json
```

Join `127.0.0.1:34197` (game password `kubetorio`), open the map and pick
`kt:factory-floor` in the surface list. The example was written long ago, so every
station says `OLD since Dec 23 06:30 UTC`. From another terminal, replace the file
with one written now, and the notice goes away for a minute:

```sh
sed "s/\"at\": \"[^\"]*\"/\"at\": \"$(date -u +%Y-%m-%dT%H:%M:%SZ)\"/" \
  bridge/internal/floor/testdata/floor-snapshot-v1.json > dist/floor/next.json
mv dist/floor/next.json dist/floor/floor.json
```

The bridge reads the file every second and sends only what changed. When the file
is older than 60 seconds, missing or broken, the last picture stays and says since
when it is old. If you already have a Factorio server with the mod, run
`bridge/bin/kubetorio run --floor FILE --rcon-addr HOST:PORT --rcon-password PASSWORD`
after `make build`. A floor and a cluster can share one server: run one bridge for
each.
