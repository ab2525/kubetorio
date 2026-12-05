---
title: "Stack: Go bridge + Lua Factorio mod on pinned Factorio 2.0.x headless"
status: accepted
date: 2026-12-02
areas: [language, framework, build, testing, repository layout, transport]
---

> **Version pin superseded by [0008](0008-factorio-2-1-headless-pin.md) on
> 2026-12-05.** The rest of this decision remains accepted.

# Stack: Go bridge + Lua Factorio mod on pinned Factorio 2.0.x headless

## Context

kubetorio-spec.md (sections 3, 8, 11) specifies the architecture: a thin Lua mod inside a stock Factorio headless server and a fat Go bridge process talking to it over RCON. The repository is empty and needs a bootstrap.

## Decision

Bridge: Go module in `bridge/` (client-go informers, impersonation, envtest/fake clientset, Go tests incl. golden files and property tests). Mod: Lua in `mod/kubetorio` (`info.json`, `data.lua`, `control.lua`, `settings.lua`). Server: stock Factorio stable 2.0.x headless, exact version pinned in the container image and `info.json`; space-age, quality and elevated-rails disabled in `mod-list.json`. Build/dev via a top-level Makefile (`dev`, `mod-zip`, `test`, `e2e`, `bench`); dev stack with docker compose + kind; deploy via Helm (server + bridge in one pod). Tests: `go test` for the bridge; headless Factorio in CI driven over RCON and asserted with `/kt-dump` for the mod; e2e with kind + headless Factorio + bridge under docker compose. Repo layout per spec section 11; `docs/DECISIONS.md` records every resolved VERIFY.

## Alternatives considered

Another bridge language (spec open question 2) — Go chosen for client-go informers and impersonation support. Lua UDP or write_file transport — kept as optional/fallback; RCON both ways is primary.

## Consequences

The bootstrap ticket scaffolds the Go module, empty loading mod, Makefile, CI (Go tests + headless boot test) and CLAUDE.md per spec section 11. All later code tickets follow spec section 0 rules: one milestone at a time, every VERIFY resolved in `docs/DECISIONS.md`, every new world state visible in `/kt-dump`.
