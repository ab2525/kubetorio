#!/usr/bin/env bash
# Boot the pinned headless Factorio image and assert /kt-hello over RCON.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
IMAGE="${KUBETORIO_FACTORIO_IMAGE:-kubetorio-factorio:dev}"
RCON_PASSWORD="${KUBETORIO_RCON_PASSWORD:-kubetorio}"
EXPECTED_PROTOCOL="${KUBETORIO_EXPECT_PROTOCOL:-1.0}"

MOD_VERSION="$(awk -F'"' '/"version"[[:space:]]*:/ {print $4; exit}' "$ROOT/mod/kubetorio/info.json")"
MOD_ZIP="${KUBETORIO_MOD_ZIP:-$ROOT/dist/kubetorio_${MOD_VERSION}.zip}"
BRIDGE="${KUBETORIO_BRIDGE:-$ROOT/bridge/bin/kubetorio}"
case "$BRIDGE" in
  /*) ;;
  *) BRIDGE="$ROOT/$BRIDGE" ;;
esac

CONTAINER="kubetorio-hello-$$"
cleanup() {
  docker rm -f "$CONTAINER" >/dev/null 2>&1 || true
}
trap cleanup EXIT

# Publish RCON on host loopback. This works on Linux and Docker Desktop for
# Mac, unlike --network host (which does not reach the host loopback on Mac).
# The server binds 0.0.0.0 inside the container; the publish keeps it local.
docker run -d --name "$CONTAINER" --platform linux/amd64 \
  -e RCON_BIND=0.0.0.0:27015 \
  -p 127.0.0.1:27015:27015 \
  -v "$MOD_ZIP:/opt/factorio/mods/kubetorio_${MOD_VERSION}.zip:ro" \
  "$IMAGE" >/dev/null

if ! response="$("$BRIDGE" hello \
    --rcon-addr 127.0.0.1:27015 \
    --rcon-password "$RCON_PASSWORD" \
    --wait 90s)"; then
  echo "kt-hello failed; server logs:" >&2
  docker logs "$CONTAINER" >&2 || true
  exit 1
fi

echo "$response"

json_field() {
  printf '%s' "$response" | python3 -c 'import json,sys; print(json.load(sys.stdin)[sys.argv[1]])' "$1"
}

got_mod="$(json_field mod_version)"
got_protocol="$(json_field protocol_version)"

if [ "$got_mod" != "$MOD_VERSION" ]; then
  echo "mod_version = $got_mod, want $MOD_VERSION" >&2
  exit 1
fi
if [ "$got_protocol" != "$EXPECTED_PROTOCOL" ]; then
  echo "protocol_version = $got_protocol, want $EXPECTED_PROTOCOL" >&2
  exit 1
fi

echo "kt-hello OK: mod $got_mod, protocol $got_protocol"
