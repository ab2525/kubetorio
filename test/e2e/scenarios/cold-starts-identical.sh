#!/usr/bin/env bash
# KUB-51 live read-only scenario: cold-starts-identical.
set -euo pipefail

exec "$(dirname "${BASH_SOURCE[0]}")/../scenario.sh" cold-starts-identical
