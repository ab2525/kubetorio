---
title: "Factorio 2.1.x headless pin (supersedes 0001's version pin)"
status: accepted
date: 2026-12-05
areas: [framework, build, testing, deployment]
---

# Factorio 2.1.x headless pin (supersedes 0001's version pin)

## Context

ADR 0001 pinned the stock Factorio stable 2.0.x headless server and a mod
`factorio_version` of `"2.0"`. Steam's default branch is now 2.1.25, so a
stock client cannot join that server without selecting the old beta. The
KUB-34 gate demo therefore ran on a locally rebuilt 2.1.25 server and verified
the changes below with a stock Steam 2.1.25 client.

## Decision

Pin the server image to Factorio **2.1.25** with the SHA-256 of the
factorio.com headless linux64 download, re-verified on 2026-12-05:

- `FACTORIO_VERSION=2.1.25`
- `FACTORIO_SHA256=78da2f5aa99e9e0af7586d6bf82c04aae91165d53036720dabb26e855688f3ae`

The mod declares `factorio_version` `"2.1"` (2.1 rejects a 2.0 declaration)
and depends on `base >= 2.1`. `deploy/compose/mod-list.json` disables the
new 2.1 built-in `recycler` mod alongside `space-age`, `quality` and
`elevated-rails`: `recycler` is enabled by default and a base-only client has
no data for it, which otherwise produces `ModsMismatch`. Spike harnesses
declare the same 2.1 target.

This ADR supersedes only the version pin in 0001; the Go bridge, Lua mod,
RCON transport, repository layout and deployment shape remain as decided
there and in 0007.

## Alternatives considered

Stay on 2.0.x and require every developer to select the matching Steam beta —
rejected because the beta cannot be selected non-interactively and the stock
client can no longer join the dev server. Track the 2.1.x experimental channel
— rejected because the project pins a stable release; KUB-87 owns the
experimental CI job.

## Consequences

The compose dev server accepts a stock Steam 2.1.25 client without Space Age
and without `ModsMismatch` (verified in the KUB-34 demo). CI's
`headless-hello` continues to assert protocol 1.0 on the new pin. S2, S6 and
S9 ran on 2.1.25 while the old pin was 2.0.x; moving the pin to 2.1.25 closes
their re-run-on-the-pin caveats. KUB-87's experimental CI job should track
2.1.x/next. Future pin bumps must update the Dockerfile version and checksum,
the mod declaration and spike harness targets together, and record the new
versions in `docs/DECISIONS.md`.