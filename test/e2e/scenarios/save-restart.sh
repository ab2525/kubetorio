#!/usr/bin/env bash
# KUB-51 live read-only scenario: save-restart.
set -euo pipefail

exec "$(dirname "${BASH_SOURCE[0]}")/../scenario.sh" save-restart
