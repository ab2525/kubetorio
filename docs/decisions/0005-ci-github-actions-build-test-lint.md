---
title: "CI: GitHub Actions running build, test and lint"
status: accepted
date: 2026-12-02
areas: [CI, testing]
---

# CI: GitHub Actions running build, test and lint

## Context

The repository is on GitHub and needs CI that proves the scaffold builds, tests pass and lint is clean. The headless Factorio boot test is a separate M0 ticket (KUB-22).

## Decision

Use GitHub Actions (`.github/workflows/ci.yml`). It runs on pull requests and pushes to main, sets up Go from `bridge/go.mod`, and runs `make build`, `make test` and `make lint`. No secrets or external services are needed.

## Alternatives considered

Another CI provider — the repository and PR flow are on GitHub. Running only Go tests in CI — build and lint are part of the bootstrap acceptance criteria too.

## Consequences

Every PR must be green on build, test and lint. KUB-22 adds the headless Factorio boot job to this workflow.
