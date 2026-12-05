# Kubetorio

A Factorio multiplayer server whose world is a live rendering of Kubernetes
clusters, plus the Go bridge that keeps the two in sync. The mod draws what the
bridge tells it and reports player intents; all Kubernetes logic lives in the
bridge (spec §2–3).

## Stack

- **Bridge:** Go, module `github.com/ab2525/kubetorio/bridge`, in `bridge/`.
  Chosen for client-go informers and impersonation
  (`docs/decisions/0001-stack-go-bridge-lua-factorio-mod.md`).
- **Mod:** plain Lua in `mod/kubetorio` (`info.json`, `data.lua`, `control.lua`,
  `settings.lua`), loaded by a stock Factorio stable 2.1.x headless server.
  The server image is pinned to 2.1.25 in `deploy/compose/Dockerfile.factorio`;
  `info.json` uses `factorio_version` `"2.1"` because the mod format only
  accepts major.minor.
- **Transport:** RCON both ways — bridge-to-mod custom commands, mod-to-bridge
  `rcon.print` polling (decision 0001).
- **State/routing:** no web frontend, so no SPA state library or client-side
  router. The cluster is the source of truth and the bridge keeps derived
  in-memory state (`docs/decisions/0006-state-and-routing-no-frontend.md`).
- **Package management:** Go modules; Make is the task entry point
  (`docs/decisions/0003-package-management-go-modules-and-make.md`).
- **Tests:** Go tests (`go test`) for the bridge; mod and end-to-end tests run
  against headless Factorio (decisions 0001 and 0005). The Go oracle harness
  in `bridge/internal/headless` starts the pinned image and drives it over
  RCON, with dump parsing/comparison in `bridge/internal/oracle`; the older
  shell smoke tests remain in `test/e2e`.
- **Lint/format:** gofmt + go vet
  (`docs/decisions/0004-formatting-and-lint-gofmt-and-go-vet.md`).
- **CI:** GitHub Actions runs build, test and lint on every pull request and
  push to main (`docs/decisions/0005-ci-github-actions-build-test-lint.md`).
  This repository uses Git's SHA-256 object format, so the workflow sets
  `GIT_DEFAULT_HASH=sha256` for `actions/checkout`; without it the checkout
  initialises a SHA-1 workspace and the fetch fails.
- **Deployment:** dev with docker compose + kind; deployment is one Helm pod
  with the headless server and bridge, RCON on loopback
  (`docs/decisions/0007-deployment-shape-compose-kind-helm.md`).

## Commands

```sh
make build   # go build ./... -> bridge/bin/kubetorio
make test    # go test ./...
make lint    # gofmt check + go vet ./...
make fmt     # gofmt -w
make protocol-docs # regenerate docs/PROTOCOL.md from internal/protocol
make mod-zip # dist/kubetorio_<version>.zip from mod/kubetorio
make image   # build the pinned headless Factorio image
make e2e     # build the mod and pinned image, run the Go headless RCON oracle
make dev     # kind + demo manifests + mod zip + server (RCON loopback) + bridge
```

`make bench` arrives with later milestone tickets. The headless smoke tests
are `test/e2e/kt-hello.sh` and the Go oracle harness in
`bridge/internal/headless`; CI runs both, and `make e2e` runs the Go harness.

## Layout

```
bridge/                   Go module: cmd/kubetorio, internal/rcon, internal/protocol,
                          internal/poller, internal/oracle, internal/headless, internal/fixture
mod/kubetorio/            Factorio mod: info.json, data.lua, control.lua, settings.lua
deploy/compose/           pinned headless image, mod-list, server-settings, dev stack
test/fixtures/demo/       demo manifests applied by make dev
test/fixtures/three-district.yaml
                          hand-written M1 world fixture for render-fixture
test/e2e/                 headless RCON smoke tests and oracle seed/player-event hook
docs/DECISIONS.md         resolved VERIFY items and version pins
docs/PROTOCOL.md          generated protocol reference (make protocol-docs)
docs/spikes/              M0 spike write-ups (later tickets)
docs/decisions/           short ADR copies of cross-cutting choices
.github/workflows/ci.yml  CI: build, test, lint, headless /kt-hello
.codex/config.toml        Codex MCP config (Tomrade)
.mcp.json                 Claude Code MCP config (Tomrade)
Makefile
```

Planned by spec §11 and later tickets: `deploy/helm/kubetorio`, `deploy/rbac`,
`docs/RUNBOOK.md`.

The design spec (`kubetorio-spec.md`) and the owner decisions worksheet live in
the project's Tomrade Files; the decisions on record are mirrored into
`docs/decisions/`.

## Tomrade conventions

- Work starts from a ticket such as `KUB-135`; claim it before changing code.
- Branch per ticket, named `<key>/<slug>` with a lowercase key —
  `kub-135/bootstrap-kubetorio-stack-scaffold-claud`.
- Every commit message names the key: `KUB-135: add the scaffold`.
- Pull request titles start with the key; the human merges.
- Never commit to `main`; one ticket per branch; keep the diff scoped to the
  ticket.
- `.mcp.json` (Claude Code) and `.codex/config.toml` (Codex) point at this
  project's Tomrade MCP endpoint, so an agent you open yourself can read the
  backlog.
