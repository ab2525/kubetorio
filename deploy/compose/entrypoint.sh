#!/bin/sh
set -eu

FACTORIO=/opt/factorio/bin/x64/factorio
SAVE=/opt/factorio/saves/kubetorio.zip
RCON_BIND="${RCON_BIND:-127.0.0.1:27015}"
RCON_PASSWORD="${RCON_PASSWORD:-kubetorio}"

if [ ! -f "$SAVE" ]; then
  "$FACTORIO" --create "$SAVE" --mod-directory /opt/factorio/mods
fi

exec "$FACTORIO" --start-server "$SAVE" \
  --mod-directory /opt/factorio/mods \
  --server-settings /opt/factorio/server-settings.json \
  --rcon-bind "$RCON_BIND" \
  --rcon-password "$RCON_PASSWORD"
