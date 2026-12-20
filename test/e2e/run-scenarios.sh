#!/usr/bin/env bash
# Run the complete live read-only scenario suite against one kind + compose
# stack. Scenario scripts in scenarios/ run one scenario at a time.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
exec make -C "$ROOT" e2e-live
