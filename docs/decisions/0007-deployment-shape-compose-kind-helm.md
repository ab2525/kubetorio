---
title: "Deployment shape: compose + kind for dev, one Helm pod for deployment"
status: accepted
date: 2026-12-02
areas: [deployment]
---

# Deployment shape: compose + kind for dev, one Helm pod for deployment

## Context

The bridge and the Factorio headless server must share a loopback RCON endpoint and be operated as one unit; the game port is only for trusted networks.

## Decision

Development uses docker compose with kind (`make dev`, added with KUB-22). Deployment is a Helm chart that runs the headless server and bridge in one pod with RCON on localhost, plus RBAC manifests. The bootstrap records this shape; it does not build the chart or the dev stack.

## Alternatives considered

Separate server and bridge deployments — RCON would need a network hop and extra exposure. Host networking — weaker isolation for a component with cluster write access.

## Consequences

Later tickets fill `deploy/compose`, `deploy/helm/kubetorio` and `deploy/rbac`. RCON is never exposed outside the pod/loopback.
