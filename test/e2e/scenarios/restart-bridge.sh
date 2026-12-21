#!/usr/bin/env bash
# KUB-51 live read-only scenario: restart-bridge.
set -euo pipefail

exec "$(dirname "${BASH_SOURCE[0]}")/../scenario.sh" restart-bridge
