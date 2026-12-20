#!/usr/bin/env bash
# KUB-51 live read-only scenario: layout-store-rebuild.
set -euo pipefail

exec "$(dirname "${BASH_SOURCE[0]}")/../scenario.sh" layout-store-rebuild
