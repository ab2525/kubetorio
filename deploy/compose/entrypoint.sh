#!/bin/sh
set -eu

FACTORIO=/opt/factorio/bin/x64/factorio
SAVE=/opt/factorio/saves/kubetorio.zip
RCON_BIND="${RCON_BIND:-127.0.0.1:27015}"
RCON_PASSWORD="${RCON_PASSWORD:-kubetorio}"
SERVER_SETTINGS=/opt/factorio/server-settings.json

if [ -n "${GAME_PASSWORD:-}" ]; then
  jq --arg password "$GAME_PASSWORD" '.game_password = $password' \
    "$SERVER_SETTINGS" > /tmp/kubetorio-server-settings.json
  SERVER_SETTINGS=/tmp/kubetorio-server-settings.json
fi

if [ ! -f "$SAVE" ]; then
  "$FACTORIO" --create "$SAVE" --mod-directory /opt/factorio/mods
fi

exec "$FACTORIO" --start-server "$SAVE" \
  --mod-directory /opt/factorio/mods \
  --server-settings "$SERVER_SETTINGS" \
  --rcon-bind "$RCON_BIND" \
  --rcon-password "$RCON_PASSWORD"
