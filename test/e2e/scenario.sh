#!/usr/bin/env bash
# Run one live read-only scenario against a fresh kind + compose stack.
# Usage: test/e2e/scenario.sh <scale|delete-pod|rolling-update|restart-bridge|
#                              save-restart|layout-store-rebuild|cold-starts-identical>
set -euo pipefail

name="${1:?usage: scenario.sh <scenario-name>}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
exec make -C "$ROOT" e2e-live E2E_RUN="TestLiveReadOnly/$name"
