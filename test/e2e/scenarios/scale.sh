#!/usr/bin/env bash
# KUB-51 live read-only scenario: scale.
set -euo pipefail

exec "$(dirname "${BASH_SOURCE[0]}")/../scenario.sh" scale
