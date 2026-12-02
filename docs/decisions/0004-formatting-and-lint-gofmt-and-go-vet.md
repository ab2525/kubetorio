---
title: "Formatting and lint: gofmt and go vet"
status: accepted
date: 2026-12-02
areas: [lint, formatting]
---

# Formatting and lint: gofmt and go vet

## Context

The bootstrap needs a lint command that runs in CI and locally without extra services.

## Decision

Use `gofmt` for formatting and `go vet` for static checks. `make lint` fails on any file gofmt would reformat or on go vet findings; `make fmt` applies gofmt.

## Alternatives considered

golangci-lint — more checks, but an extra binary and config to pin. It can be added later behind the same `make lint` target if the codebase needs it.

## Consequences

All Go code must be gofmt-clean and vet-clean before merge. No third-party lint dependency is introduced at bootstrap.
