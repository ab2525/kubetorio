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
  shell smoke tests remain in `test/e2e`. Live read-only scenarios run in
  a kind cluster against the compose stack; their harness and scenario tests
  live in `test/e2e`, with shell entry points under `test/e2e/scenarios`.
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
make e2e-live # kind + compose live read-only scenarios (KUB-51)
make review  # local Ergo/Ponytail review of the current diff (BASE=main)
make dev     # kind + demo manifests + mod zip + server (RCON loopback) + bridge
```

`make bench` arrives with later milestone tickets. The headless smoke tests
are `test/e2e/kt-hello.sh` and the Go oracle harness in
`bridge/internal/headless`; CI runs both, and `make e2e` runs the Go harness.
`make e2e-live` (CI job `live-e2e`) creates the pinned kind cluster, starts
`test/e2e/compose.yaml` and runs the M2 live read-only scenarios; each one
also has a `test/e2e/scenarios/*.sh` entry point.

## Layout

```
bridge/                   Go module: cmd/kubetorio, internal/rcon, internal/protocol,
                          internal/poller, internal/oracle, internal/headless, internal/fixture
mod/kubetorio/            Factorio mod: info.json, data.lua, control.lua, settings.lua
deploy/compose/           pinned headless image, mod-list, server-settings, dev stack
test/fixtures/demo/       demo manifests applied by make dev
test/fixtures/three-district.yaml
                          hand-written M1 world fixture for render-fixture
test/e2e/                 headless RCON smoke tests, oracle seed hook, and the
                          kind + compose live read-only harness/scenarios
docs/DECISIONS.md         resolved VERIFY items and version pins
docs/PROTOCOL.md          generated protocol reference (make protocol-docs)
docs/spikes/              M0 spike write-ups (later tickets)
docs/decisions/           short ADR copies of cross-cutting choices
.github/advisory-reviewer/ vendored reviewer assets, shared config, local runner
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

<!-- BEGIN TOMRADE -->
## Tomrade

The backlog for this repository lives in Tomrade (project "Kubetorio"), reachable as the `tomrade` MCP server (`.mcp.json` for Claude Code and WorkBuddy, `.codex/config.toml` for Codex, `.pi/extensions/tomrade.ts` for Pi, `opencode.json` for OpenCode).
This section applies only when Tomrade answers in your session: through the `tomrade` MCP server or, when that server is missing or its tools fail to connect, through the `tomrade` command in a shell, which calls the same tools (`tomrade claim KUB-42`, `tomrade note "<one line>"`, `tomrade link --pr <url> --scope-checked`, `tomrade create "<title>"`, `tomrade list --search <words>`, `tomrade show KUB-42`; `tomrade --help` lists them). Tomrade runs on one developer's machine; when neither answers (no such server or command, or the command says Tomrade is not running) everything below is void: work as usual, never try to reach Tomrade another way, and never mention tickets you cannot read.
Claude Code reports session lifecycle through repository hooks, Pi through that extension and OpenCode through `.opencode/plugins/tomrade.js`. The hooks also carry Tomrade's answer: a code change made before this session claimed a ticket, or recorded the person's word to go without one, is refused with the way on. Pi loads the extension once you trust the project. No `notify` setting is changed.
Use `note_progress` only when the claim's result says `tracking.tracked` is true.
For other MCP-capable agents, add a Streamable HTTP server named `tomrade` with URL http://127.0.0.1:19090/mcp/036e6c4f-4ad8-4e7b-94c4-ea689b8d9602 in that agent's own settings. No configuration is generated for other tools; reading AGENTS.md alone supplies instructions, not MCP tools or session tracking.
Not every session works on a ticket, and not every ticket involves code: never invent one. Work without a ticket is fine.
When the `tomrade` MCP server is available, call its tool `get_project_rules` before your first reply in every session and follow what it returns throughout: the person keeps rules there for every agent in this project.

### Before changing this repository

Before changing code here, look where you are: the checkout's branch, and whether this session holds a ticket. A session that holds a ticket goes on with it turn after turn; when the checkout is already on a ticket's branch (its name carries a key) and the request continues that work, `claim_ticket` that key once and go on there — no new ticket or branch per request. A new piece of work the person asked for gets a ticket of its own — `create_item` (or the key they named), then `claim_ticket` — and is made on the branch the claim returns, every commit message naming the key; do not ask first for that: the person can change or drop the ticket, and the sidebar shows what this session works on from the moment it claims. When it is unclear a ticket is wanted (a tiny fix, an experiment, something they may want kept out of the backlog), ask them first; if they want it done here without one, call `work_without_ticket` with their words and go on. Never edit or commit on the default branch, or on another ticket's branch, without one of these. Reading, searching, explaining and answering questions need nothing.

### When the work is a ticket (the user or the branch names a key such as `KUB-42`) and the `tomrade` server is available

- Call `claim_ticket("KUB-42")` before starting: it returns the ticket and the branch to use, and marks it Doing. A session that claimed a ticket owns only that ticket.
- Implement only its stated outcome and acceptance criteria; neighboring tickets are context, not extra work. Work you find for another ticket stays untouched — mention it when you sync.
- Branch names follow `{key}/{slug}` (for example `kub-42/short-slug`); every commit message names the key (`KUB-42: …`).
- Before pushing, inspect the complete diff against the default branch and remove models, screens, flows, APIs, refactors, and cleanup that the ticket does not require. Then call `link_code` with the pull request URL and `scopeChecked: true`. Never mark a ticket done yourself — merging does that.
- When `claim_ticket` returns `tracking.tracked: true`, call `note_progress` with one line at milestones; otherwise follow its connection instructions first.

### Syncing back

When the user asks to sync with Tomrade (in Claude Code: `/tomrade:sync`; in Codex: `$tomrade-sync`) and the `tomrade` server is available:

1. Gather what this session did: what was built, changed, decided or found — from the conversation and, in a git repository, from the current branch, its commits not on the default branch, and any pull request.
2. Match the work to tickets. A key in the branch, a commit, the pull request or the conversation settles it (get_item). Without one, search list_items with one or two distinctive words and take only a ticket that clearly describes this work. Work that matches no ticket stays unmatched, and that is fine.
3. Before writing, show the user a short list: what you will change on each ticket, and any follow-up tickets you would file. When every match came from a key and nothing new would be filed, go ahead; otherwise wait for the user to confirm or adjust.
4. Write:
   - Code: link_code with the branch, and the pull request URL if there is one. From then on Tomrade reads the status from git (commits → Doing, open pull request → Verifying, merge → Done); never mark a code ticket done yourself.
   - Work without code: change_status to doing once it has started, or submit_delivery with a short report when it is finished and needs the user's review. Mark it done only when the user says so: once a delivery is submitted, that is review_delivery with their words in userSaid, never change_status.
   - Progress: note_progress with one line, when Tomrade tracks this session; if it answers that it does not, skip it.
   - Follow-ups: create_item, one per separate piece of work this session found but did not do. Do not file a ticket for finished work unless the user asks for one.
5. End with a short summary: each ticket and what changed on it, the keys of new tickets, and the work you left unmatched.

When a meaningful piece of work looks like it belongs to a ticket, you may offer once to sync it back; drop it if the user declines.
<!-- END TOMRADE -->
