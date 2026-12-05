#!/usr/bin/env bash
# Throwaway spike S3 (KUB-25): check helpers.decode_string against Go's
# compress/zlib and compress/flate, then round-trip a sample envelope through
# helpers.json_to_table.
#
# Requires Go and a Factorio 2.0.77 binary. Set FACTORIO_BIN if it is not in a
# standard location. The script creates a temporary mod, save and user-data
# directory, starts a loopback-only headless server, runs the probe, and
# removes everything it created. It does not touch the bridge's production
# packages.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
source "$ROOT/test/spikes/lib/factorio-native-lock.sh"
factorio_native_lock_acquire
factorio_native_require_idle "S3"
RCON_PASSWORD="${S3_RCON_PASSWORD:-kubetorio-s3}"
if [[ -n "${S3_RCON_ADDR:-}" ]]; then
  RCON_ADDR="$S3_RCON_ADDR"
elif command -v python3 >/dev/null 2>&1; then
  # Other spikes and the dev stack use 27015/27016; take a free port.
  RCON_ADDR="127.0.0.1:$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')"
else
  RCON_ADDR="127.0.0.1:27017"
fi

if [[ -z "${FACTORIO_BIN:-}" ]]; then
  for candidate in \
    "$HOME/Library/Application Support/Steam/steamapps/common/Factorio/factorio.app/Contents/MacOS/factorio" \
    "/Applications/factorio.app/Contents/MacOS/factorio" \
    "$HOME/.factorio/bin/x64/factorio" \
    "/opt/factorio/bin/x64/factorio"; do
    if [[ -x "$candidate" ]]; then
      FACTORIO_BIN="$candidate"
      break
    fi
  done
fi
if [[ -z "${FACTORIO_BIN:-}" ]] && command -v factorio >/dev/null 2>&1; then
  FACTORIO_BIN="$(command -v factorio)"
fi
if [[ -z "${FACTORIO_BIN:-}" || ! -x "$FACTORIO_BIN" ]]; then
  echo "Set FACTORIO_BIN to a Factorio 2.0.77 binary." >&2
  exit 1
fi

TMP="$(mktemp -d "${TMPDIR:-/tmp}/kubetorio-s3.XXXXXX")"
GO_TMP=""
SERVER_PID=""
cleanup() {
  factorio_native_stop_group "$SERVER_PID"
  if [[ -n "$GO_TMP" ]]; then
    rm -rf "$GO_TMP"
  fi
  factorio_native_lock_release
  rm -rf "$TMP"
}
trap cleanup EXIT

echo "Factorio: $("$FACTORIO_BIN" --version 2>&1 | head -n 1)"
echo "RCON:     $RCON_ADDR"

mkdir -p "$TMP/mods/s3probe" "$TMP/saves" "$TMP/write-data"

cat > "$TMP/mods/s3probe/info.json" <<'EOF'
{
  "name": "s3probe",
  "version": "0.0.1",
  "title": "S3 encoding probe",
  "author": "kubetorio",
  "factorio_version": "2.0",
  "dependencies": ["base >= 2.0"]
}
EOF

cat > "$TMP/mods/mod-list.json" <<'EOF'
{
  "mods": [
    {"name": "base", "enabled": true},
    {"name": "s3probe", "enabled": true}
  ]
}
EOF

cat > "$TMP/mods/s3probe/control.lua" <<'EOF'
local function reply(value)
  rcon.print(helpers.table_to_json(value))
end

local function decode_probe(parameter)
  local raw = helpers.decode_string(parameter or "")
  if raw == nil then
    return { decoded = false }
  end

  local ok, result = pcall(function()
    local t = helpers.json_to_table(raw)
    if t == nil then
      return { decoded = true, json = false, raw = raw }
    end
    return {
      decoded = true,
      json = true,
      raw = raw,
      checks = {
        v = t.v,
        seq = t.seq,
        op_count = #t.ops,
        first_op = t.ops[1].op,
        first_connected = t.ops[1].connected,
        second_key = t.ops[2].key,
        second_pos_x = t.ops[2].pos.x,
        second_pos_y = t.ops[2].pos.y,
        second_badge_2 = t.ops[2].badges[2],
        namespace = t.ops[2].tags.namespace,
      },
    }
  end)
  if not ok then
    return { decoded = true, json = false, raw = raw, error = tostring(result) }
  end
  return result
end

commands.add_command("s3-decode", "Decode an S3 candidate", function(event)
  if event.player_index ~= nil then
    return
  end
  reply(decode_probe(event.parameter))
end)

commands.add_command("s3-encode", "Encode a sample with helpers.encode_string", function(event)
  if event.player_index ~= nil then
    return
  end
  local encoded = helpers.encode_string(event.parameter or "")
  reply({ encoded = encoded or false })
end)
EOF

cat > "$TMP/config.ini" <<EOF
[path]
read-data=__PATH__system-read-data__
write-data=$TMP/write-data

[general]
locale=en
EOF

cat > "$TMP/server-settings.json" <<'EOF'
{
  "name": "kubetorio-s3-probe",
  "description": "Throwaway S3 encoding probe",
  "tags": [],
  "max_players": 4,
  "visibility": {"public": false, "lan": false},
  "username": "",
  "password": "",
  "token": "",
  "game_password": "",
  "require_user_verification": false,
  "max_upload_in_kilobytes_per_second": 0,
  "max_upload_slots": 5,
  "minimum_latency_in_ticks": 0,
  "ignore_player_limit_for_returning_players": false,
  "allow_commands": "admins-only",
  "autosave_interval": 0,
  "autosave_slots": 1,
  "afk_autokick_interval": 0,
  "auto_pause": false,
  "only_admins_can_pause": true,
  "autosave_only_on_server": true,
  "non_blocking_saving": false,
  "minimum_segment_size": 25,
  "minimum_segment_size_peer_count": 20,
  "maximum_segment_size": 100,
  "maximum_segment_size_peer_count": 10
}
EOF

"$FACTORIO_BIN" -c "$TMP/config.ini" \
  --create "$TMP/saves/s3.zip" \
  --mod-directory "$TMP/mods" >"$TMP/create.log" 2>&1

set -m
"$FACTORIO_BIN" -c "$TMP/config.ini" \
  --start-server "$TMP/saves/s3.zip" \
  --mod-directory "$TMP/mods" \
  --server-settings "$TMP/server-settings.json" \
  --rcon-bind "$RCON_ADDR" \
  --rcon-password "$RCON_PASSWORD" >"$TMP/server.log" 2>&1 &
SERVER_PID=$!
set +m

HOST="${RCON_ADDR%:*}"
PORT="${RCON_ADDR##*:}"
ready=false
for _ in $(seq 1 60); do
  if ! kill -0 "$SERVER_PID" 2>/dev/null; then
    echo "Factorio exited before RCON was ready:" >&2
    tail -n 40 "$TMP/server.log" >&2
    exit 1
  fi
  if (echo > "/dev/tcp/$HOST/$PORT") >/dev/null 2>&1; then
    ready=true
    break
  fi
  sleep 1
done
if [[ "$ready" != true ]]; then
  echo "Timed out waiting for RCON on $RCON_ADDR:" >&2
  tail -n 40 "$TMP/server.log" >&2
  exit 1
fi

# The probe imports bridge/internal/rcon, so its temporary package must live
# under bridge/. Nothing here is part of the bridge build after cleanup.
GO_TMP="$(mktemp -d "$ROOT/bridge/s3tmp.XXXXXX")"
cat > "$GO_TMP/main.go" <<'EOF'
// Throwaway S3 probe. It is generated by test/spikes/s3-encoding.sh and
// deleted when the script exits.
package main

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/rcon"
)

const sampleEnvelope = `{"v":1,"seq":1042,"ops":[{"op":"ctx.state","ctx":"kind-a","connected":true,"server_version":"v1.31.0","mode":"read-write"},{"op":"ent.upsert","ctx":"kind-a","key":"pod/abc-123","proto":"kt-pod","pos":{"x":12.5,"y":-3.25},"dir":4,"label":"api-7d9f","status":"running","badges":["ready","2/2"],"tags":{"namespace":"demo"}}]}`

type decodeReply struct {
	Decoded bool           `json:"decoded"`
	JSON    bool           `json:"json"`
	Raw     string         `json:"raw"`
	Checks  map[string]any `json:"checks"`
	Error   string         `json:"error"`
}

func compressed(kind string, raw []byte) []byte {
	var buf bytes.Buffer
	var w io.WriteCloser
	switch kind {
	case "zlib":
		w = zlib.NewWriter(&buf)
	case "flate":
		w, _ = flate.NewWriter(&buf, flate.DefaultCompression)
	default:
		panic(kind)
	}
	_, _ = w.Write(raw)
	_ = w.Close()
	return buf.Bytes()
}

func main() {
	addr := os.Getenv("S3_RCON_ADDR")
	password := os.Getenv("S3_RCON_PASSWORD")
	var client *rcon.Client
	var err error
	deadline := time.Now().Add(60 * time.Second)
	for {
		client, err = rcon.Dial(addr, password, rcon.Options{Timeout: 2 * time.Second})
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			fmt.Println("RCON dial:", err)
			os.Exit(1)
		}
		time.Sleep(500 * time.Millisecond)
	}
	defer client.Close()

	fmt.Printf("sample envelope: %s\n\n", sampleEnvelope)
	failures := 0

	expectedChecks := map[string]any{
		"v":               float64(1),
		"seq":             float64(1042),
		"op_count":        float64(2),
		"first_op":        "ctx.state",
		"first_connected": true,
		"second_key":      "pod/abc-123",
		"second_pos_x":    12.5,
		"second_pos_y":    -3.25,
		"second_badge_2":  "2/2",
		"namespace":       "demo",
	}

	probe := func(name string, payload []byte, wantDecoded bool) {
		encoded := base64.StdEncoding.EncodeToString(payload)
		out, err := client.Execute("/s3-decode " + encoded)
		if err != nil {
			fmt.Printf("%-34s RCON error: %v\n", name, err)
			failures++
			return
		}
		var reply decodeReply
		if err := json.Unmarshal([]byte(out), &reply); err != nil {
			fmt.Printf("%-34s bad probe reply: %v\n", name, err)
			failures++
			return
		}
		ok := reply.Decoded == wantDecoded
		if wantDecoded {
			ok = ok && reply.JSON && reply.Raw == sampleEnvelope && reflect.DeepEqual(reply.Checks, expectedChecks)
		}
		if !ok {
			failures++
		}
		if wantDecoded {
			fmt.Printf("%-34s decoded=%-5v json=%-5v envelope-checks=%v\n", name, reply.Decoded, reply.JSON, ok)
		} else {
			fmt.Printf("%-34s decoded=%-5v rejected-as-expected=%v\n", name, reply.Decoded, ok)
		}
		if reply.Error != "" {
			fmt.Printf("  probe error: %s\n", reply.Error)
		}
	}

	probe("zlib + base64 (padded)", compressed("zlib", []byte(sampleEnvelope)), true)
	probe("raw DEFLATE + base64", compressed("flate", []byte(sampleEnvelope)), false)

	unpadded := base64.StdEncoding.WithPadding(base64.NoPadding).EncodeToString(compressed("zlib", []byte(sampleEnvelope)))
	out, err := client.Execute("/s3-decode " + unpadded)
	if err != nil {
		fmt.Printf("%-34s RCON error: %v\n", "zlib + base64 (unpadded)", err)
		failures++
	} else {
		var reply decodeReply
		if err := json.Unmarshal([]byte(out), &reply); err != nil || !reply.Decoded {
			fmt.Printf("%-34s unexpectedly rejected unpadded base64\n", "zlib + base64 (unpadded)")
			failures++
		} else {
			fmt.Printf("%-34s decoded=%-5v (accepted; protocol still uses padding)\n", "zlib + base64 (unpadded)", reply.Decoded)
		}
	}

	fmt.Println()
	out, err = client.Execute("/s3-encode " + sampleEnvelope)
	if err != nil {
		fmt.Printf("helpers.encode_string: RCON error: %v\n", err)
		os.Exit(1)
	}
	var encoded struct {
		Encoded string `json:"encoded"`
	}
	if err := json.Unmarshal([]byte(out), &encoded); err != nil || encoded.Encoded == "" {
		fmt.Printf("helpers.encode_string: bad reply: %s\n", out)
		os.Exit(1)
	}
	fmt.Printf("helpers.encode_string: %d base64 chars\n", len(encoded.Encoded))

	decoded, err := base64.StdEncoding.DecodeString(encoded.Encoded)
	if err != nil {
		fmt.Printf("  Go base64 decode failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("  decoded bytes: %d, first bytes: % x\n", len(decoded), decoded[:min(4, len(decoded))])

	zr, err := zlib.NewReader(bytes.NewReader(decoded))
	if err != nil {
		fmt.Printf("  Go compress/zlib reader failed: %v\n", err)
		os.Exit(1)
	}
	plain, err := io.ReadAll(zr)
	_ = zr.Close()
	if err != nil || string(plain) != sampleEnvelope {
		fmt.Printf("  Go compress/zlib round-trip failed: err=%v\n", err)
		os.Exit(1)
	}
	fmt.Println("  Go compress/zlib: ok, matches sample envelope")

	fr := flate.NewReader(bytes.NewReader(decoded))
	_, flateErr := io.ReadAll(fr)
	_ = fr.Close()
	if flateErr == nil {
		fmt.Println("  Go compress/flate unexpectedly decoded encode_string output")
		os.Exit(1)
	}
	fmt.Printf("  Go compress/flate: rejected (%v)\n", flateErr)

	if failures > 0 {
		fmt.Printf("\nRESULT: FAIL (%d checks failed)\n", failures)
		os.Exit(1)
	}
	fmt.Println("\nRESULT: PASS — protocol encoding is zlib (RFC 1950) then standard padded base64")
}
EOF

RUN_FLAGS=()
if [[ "$(uname -s)" == "Darwin" ]]; then
  # Go 1.21's linker output needs external linking on macOS 25; -s -w keeps
  # the temporary binary loadable. Linux uses the default go run path.
  RUN_FLAGS+=("-ldflags=-linkmode=external -s -w")
fi
(
  cd "$ROOT/bridge"
  S3_RCON_ADDR="$RCON_ADDR" S3_RCON_PASSWORD="$RCON_PASSWORD" \
    go run "${RUN_FLAGS[@]}" "./$(basename "$GO_TMP")"
)