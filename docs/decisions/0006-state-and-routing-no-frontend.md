---
title: "State and routing: no frontend state library or router"
status: accepted
date: 2026-12-02
areas: [state, routing]
---

# State and routing: no frontend state library or router

## Context

The ticket template asks for state-management and routing choices, but kubetorio has no web frontend. Its interfaces are the Factorio mod GUI and the bridge's controller loops.

## Decision

No frontend state-management library and no client-side routing. The cluster is the source of truth; the bridge derives an in-memory model from informers and reconciles the Factorio world toward it. The mod is a thin renderer driven by RCON ops and Factorio's own GUI/input systems.

## Alternatives considered

A web dashboard with a JavaScript framework and router — out of scope and contrary to the in-game design. Any future web surface would need its own decision.

## Consequences

There is no npm/Node toolchain and no router dependency. State that matters survives in Kubernetes or in the save as a projection, not in a browser.
