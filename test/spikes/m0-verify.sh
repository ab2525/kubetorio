#!/usr/bin/env bash
# Throwaway probe (KUB-33): resolve the remaining spec §3–7 VERIFY items
# against the pinned headless image. Prints the version, the server flags
# from --help, the mod-list.json a fresh mod directory gets by default, and
# a JSON report of the 2.0 API renames and event names from inside a mod.
#
# Requires docker and the pinned image (make image). Nothing is kept.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
IMAGE="${KUBETORIO_FACTORIO_IMAGE:-kubetorio-factorio:dev}"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/kubetorio-m0verify.XXXXXX")"
CONTAINER="kubetorio-m0verify-$$"
cleanup() {
  docker rm -f "$CONTAINER" >/dev/null 2>&1 || true
  rm -rf "$TMP"
}
trap cleanup EXIT

run() {
  docker run --rm --platform linux/amd64 --entrypoint /opt/factorio/bin/x64/factorio \
    -v "$TMP/mods:/m" "$IMAGE" "$@"
}

mkdir -p "$TMP/mods/m0verify"
cat > "$TMP/mods/m0verify/info.json" <<'EOF'
{"name": "m0verify", "version": "0.0.1", "title": "M0 VERIFY probe",
 "author": "kubetorio", "factorio_version": "2.0", "dependencies": ["base >= 2.0"]}
EOF
cat > "$TMP/mods/m0verify/control.lua" <<'EOF'
local function has(obj, key)
  local ok, v = pcall(function() return obj[key] end)
  return ok and v ~= nil
end
commands.add_command("m0-verify", nil, function()
  local r = {
    storage_is_table = type(storage) == "table",
    global_is_nil = rawget(_ENV, "global") == nil,
    helpers = {}, game_legacy = {}, events = {},
    register_on_object_destroyed = has(script, "register_on_object_destroyed"),
    register_on_entity_destroyed = has(script, "register_on_entity_destroyed"),
  }
  for _, k in ipairs({"table_to_json", "json_to_table", "write_file", "encode_string", "decode_string", "send_udp"}) do
    r.helpers[k] = has(helpers, k)
    r.game_legacy[k] = has(game, k)
  end
  for _, e in ipairs({"on_player_mined_entity", "on_entity_died", "on_marked_for_deconstruction",
      "on_built_entity", "on_gui_opened", "on_gui_click", "on_player_joined_game",
      "on_player_left_game", "on_object_destroyed", "on_entity_destroyed"}) do
    r.events[e] = defines.events[e] ~= nil
  end
  rcon.print(helpers.table_to_json(r))
end)
EOF

echo "== version"
run --version | head -1

echo "== server flags (--help)"
help="$(run --help)"
for flag in --start-server --create --map-gen-settings --server-settings \
    --mod-directory --rcon-bind --rcon-password --enable-lua-udp; do
  if grep -q -- "$flag" <<<"$help"; then echo "ok      $flag"; else echo "MISSING $flag"; fi
done

echo "== default mod-list.json (no list in the mod directory)"
run --create /tmp/probe.zip --mod-directory /m >/dev/null
cat "$TMP/mods/mod-list.json"

echo "== API probe"
python3 - "$ROOT/deploy/compose/mod-list.json" "$TMP/mods/mod-list.json" <<'EOF'
import json, sys
mods = json.load(open(sys.argv[1]))
mods["mods"] = [m for m in mods["mods"] if m["name"] != "kubetorio"]
mods["mods"].append({"name": "m0verify", "enabled": True})
json.dump(mods, open(sys.argv[2], "w"))
EOF
docker run -d --name "$CONTAINER" --platform linux/amd64 \
  --entrypoint /bin/sh -p 127.0.0.1::27015 -v "$TMP/mods:/m" "$IMAGE" -c \
  '/opt/factorio/bin/x64/factorio --create /tmp/s.zip --mod-directory /m >/dev/null &&
   exec /opt/factorio/bin/x64/factorio --start-server /tmp/s.zip --mod-directory /m \
     --rcon-bind 0.0.0.0:27015 --rcon-password m0verify' >/dev/null
port="$(docker port "$CONTAINER" 27015/tcp | head -1 | sed 's/.*://')"
python3 "$ROOT/test/spikes/s5-surfaces/rcon.py" --wait 90 127.0.0.1 "$port" m0verify /m0-verify
