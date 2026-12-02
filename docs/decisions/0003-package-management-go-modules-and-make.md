---
title: "Package management: Go modules and Make"
status: accepted
date: 2026-12-02
areas: [package manager, build]
---

# Package management: Go modules and Make

## Context

The repository has a Go bridge and a plain-Lua Factorio mod. It needs a dependency mechanism and one obvious way to run build, test and lint.

## Decision

Use Go modules for the bridge (`bridge/go.mod`, module `github.com/ab2525/kubetorio/bridge`) and a top-level Makefile as the task entry point. The mod stays plain Lua with no package manager; dependencies are added with `go get` inside `bridge/`.

## Alternatives considered

Go workspaces or vendoring — unnecessary for one module at bootstrap. A separate task runner (Task, just) — Make is already the spec's chosen entry point.

## Consequences

`go build`, `go test` and `go vet` are invoked through `make build`, `make test` and `make lint`. The Go version is declared in `bridge/go.mod` and CI reads it from there.
