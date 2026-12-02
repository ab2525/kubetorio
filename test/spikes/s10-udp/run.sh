#!/usr/bin/env bash
# S10 throwaway harness: helpers.send_udp / helpers.recv_udp on the pinned
# headless build. Not wired into Make or CI; run by hand:
#
#   make image                      # once, if the pinned image is missing
#   test/spikes/s10-udp/run.sh      # ~2-3 minutes
#   S10_LONG=1 test/spikes/s10-udp/run.sh   # adds two 5-minute runs
#
# Requires docker, go and python3. The receiver runs inside the server
# container because helpers.send_udp is localhost-only.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
SPIKE="$ROOT/test/spikes/s10-udp"
IMAGE="${KUBETORIO_FACTORIO_IMAGE:-kubetorio-factorio:dev}"
RCON_PORT="${S10_RCON_PORT:-27018}"
WORK="$(mktemp -d)"
CONTAINER="kubetorio-s10-$$"

cleanup() {
  docker rm -f "$CONTAINER" >/dev/null 2>&1 || true
  rm -rf "$WORK"
}
trap cleanup EXIT

log() { printf '\n\033[1m%s\033[0m\n' "$*"; }

rcon() {
  python3 "$SPIKE/rcon.py" 127.0.0.1 "$RCON_PORT" kubetorio "$@"
}

json_field() {
  python3 -c 'import json,sys; print(json.load(sys.stdin)[sys.argv[1]])' "$1"
}

start_server_args() {
  local extra="$1"
  docker rm -f "$CONTAINER" >/dev/null 2>&1 || true
  rm -f "$WORK/out/receiver.json"
  docker run -d --name "$CONTAINER" --platform linux/amd64 \
    -v "$WORK/mods:/opt/factorio/mods" \
    -v "$WORK/out:/out" \
    -v "$WORK/bin/udptool:/usr/local/bin/udptool:ro" \
    -p "127.0.0.1:$RCON_PORT:27015" \
    --entrypoint /bin/sh "$IMAGE" -c "
/opt/factorio/bin/x64/factorio --create /tmp/s10.zip --mod-directory /opt/factorio/mods >/tmp/s10-create.log 2>&1
exec /opt/factorio/bin/x64/factorio --start-server /tmp/s10.zip \
  --mod-directory /opt/factorio/mods \
  --server-settings /opt/factorio/server-settings.json \
  --rcon-bind 0.0.0.0:27015 --rcon-password kubetorio \
  $extra
" >/dev/null
  wait_rcon
}

start_server() {
  start_server_args "--enable-lua-udp 34198"
}

start_server_no_udp() {
  start_server_args ""
}

wait_rcon() {
  local i out status
  for i in $(seq 1 120); do
    if out="$(rcon /s10-stats 2>/dev/null)" && [ -n "$out" ]; then
      return 0
    fi
    status="$(docker inspect -f '{{.State.Status}}' "$CONTAINER" 2>/dev/null || true)"
    if [ "$status" = "exited" ] || [ "$status" = "dead" ]; then
      echo "server exited before RCON was ready:" >&2
      docker logs "$CONTAINER" 2>&1 | tail -20 >&2
      return 1
    fi
    sleep 0.5
  done
  echo "timed out waiting for RCON" >&2
  return 1
}

stop_server() {
  docker rm -f "$CONTAINER" >/dev/null 2>&1 || true
}

start_receiver() {
  local rcvbuf="$1" delay="${2:-0s}" attempt i
  rm -f "$WORK/out/receiver.json" "$WORK/out/receiver.log"
  # Docker Desktop occasionally drops a detached exec issued immediately
  # after the server starts, so verify the receiver and retry.
  sleep 1
  for attempt in 1 2 3; do
    docker exec -d "$CONTAINER" /bin/sh -c "exec /usr/local/bin/udptool recv \
      -addr 127.0.0.1:34199 -rcvbuf $rcvbuf -delay $delay \
      -out /out/receiver.json >/out/receiver.log 2>&1"
    for i in $(seq 1 12); do
      if docker exec "$CONTAINER" pgrep -f '^/usr/local/bin/udptool recv' >/dev/null 2>&1; then
        return 0
      fi
      sleep 0.25
    done
  done
  echo "receiver failed to start:" >&2
  cat "$WORK/out/receiver.log" >&2 2>/dev/null || true
  return 1
}

stop_receiver() {
  local i
  docker exec "$CONTAINER" pkill -TERM -f 'udptool recv' >/dev/null 2>&1 || true
  for i in $(seq 1 20); do
    [ -f "$WORK/out/receiver.json" ] && break
    sleep 0.25
  done
  cat "$WORK/out/receiver.json" 2>/dev/null || {
    cat "$WORK/out/receiver.log" >&2 2>/dev/null || true
    echo '{}'
  }
}

run_case() {
  local name="$1" size="$2" per_tick="$3" duration="$4"
  local rcvbuf="${5:-262144}" delay="${6:-0s}"
  local start_stats end_stats stop_stats start_tick end_tick t0 t1 elapsed ups recv status crashes warnings

  log "$name: ${size}B x ${per_tick}/tick for ${duration}s (rcvbuf request $rcvbuf, read delay $delay)"
  start_server
  start_receiver "$rcvbuf" "$delay"
  sleep 1

  start_stats="$(rcon /s10-stats)"
  start_tick="$(printf '%s' "$start_stats" | json_field tick)"
  t0="$(python3 -c 'import time; print(time.time())')"
  rcon /s10-start 34199 "$size" "$per_tick" $((duration * 60)) >/dev/null
  sleep "$duration"
  end_stats="$(rcon /s10-stats)"
  t1="$(python3 -c 'import time; print(time.time())')"
  stop_stats="$(rcon /s10-stop)"
  recv="$(stop_receiver)"

  status="$(docker inspect -f '{{.State.Status}} exit={{.State.ExitCode}}' "$CONTAINER")"
  crashes="$(docker logs "$CONTAINER" 2>&1 | grep -c 'Factorio crashed' || true)"
  warnings="$(docker logs "$CONTAINER" 2>&1 | grep -c 'helpers.send_udp error' || true)"
  end_tick="$(printf '%s' "$end_stats" | python3 -c 'import json,sys; print(json.load(sys.stdin).get("tick",0))')"
  elapsed="$(python3 -c "print(round($t1 - $t0, 2))")"
  ups="$(python3 -c "print(round(($end_tick - $start_tick) / ($t1 - $t0), 1))")"

  echo "  server: $status, ${ups} UPS (${elapsed}s), crashes=$crashes, send_udp warnings=$warnings"
  echo "  mod:    $stop_stats"
  echo "  recv:   $recv"
  stop_server
}

oversize_case() {
  local recv warnings
  log "oversize: 65,507 vs 65,508 byte datagrams"
  start_server
  start_receiver 262144 0s
  sleep 1
  rcon /s10-size 34199 65507
  rcon /s10-size 34199 65508
  sleep 0.5
  recv="$(stop_receiver)"
  warnings="$(docker logs "$CONTAINER" 2>&1 | grep -c 'helpers.send_udp error' || true)"
  echo "  recv:   $recv"
  echo "  send_udp warnings in log: $warnings (the Lua calls themselves report success)"
  stop_server
}

bench_case() {
  log "tight loop: 1,000 helpers.send_udp calls in one RCON command"
  start_server
  start_receiver 262144 0s
  sleep 1
  python3 "$SPIKE/bench.py" "$SPIKE/rcon.py" "$RCON_PORT"
  stop_receiver >/dev/null
  stop_server
}

no_flag_case() {
  local recv
  log "no --enable-lua-udp: send_udp exists but is a silent no-op"
  start_server_no_udp
  start_receiver 262144 0s
  sleep 1
  rcon /s10-available
  rcon /s10-size 34199 512
  sleep 0.5
  recv="$(stop_receiver)"
  echo "  recv:   $recv (expect 0 packets)"
  stop_server
}

recv_crash_case() {
  local status crashes invalid
  log "recv path: one datagram to the mod port, then helpers.recv_udp()"
  start_server
  docker exec "$CONTAINER" /usr/local/bin/udptool send -addr 127.0.0.1:34198 -size 512 -count 1
  sleep 1
  rcon /s10-recv || true
  sleep 8
  status="$(docker inspect -f '{{.State.Status}} exit={{.State.ExitCode}}' "$CONTAINER")"
  crashes="$(docker logs "$CONTAINER" 2>&1 | grep -c 'Factorio crashed' || true)"
  invalid="$(docker logs "$CONTAINER" 2>&1 | grep -c 'invalid input action' || true)"
  echo "  with recv_udp:    $status, crashes=$crashes, invalid-input-action=$invalid"
  stop_server

  log "control: same datagram, never call helpers.recv_udp()"
  start_server
  docker exec "$CONTAINER" /usr/local/bin/udptool send -addr 127.0.0.1:34198 -size 512 -count 1
  sleep 8
  status="$(docker inspect -f '{{.State.Status}} exit={{.State.ExitCode}}' "$CONTAINER")"
  crashes="$(docker logs "$CONTAINER" 2>&1 | grep -c 'Factorio crashed' || true)"
  echo "  without recv_udp: $status, crashes=$crashes"
  stop_server
}

for tool in docker go python3; do
  command -v "$tool" >/dev/null 2>&1 || { echo "$tool is required" >&2; exit 1; }
done
docker image inspect "$IMAGE" >/dev/null 2>&1 || {
  echo "image $IMAGE not found; run 'make image' first" >&2
  exit 1
}

mkdir -p "$WORK/mods" "$WORK/out" "$WORK/bin"
cp -R "$SPIKE/mod/s10udp" "$WORK/mods/s10udp"
cat > "$WORK/mods/mod-list.json" <<'JSON'
{
  "mods": [
    { "name": "base", "enabled": true },
    { "name": "s10udp", "enabled": true }
  ]
}
JSON
(
  cd "$SPIKE/udptool"
  GO111MODULE=off GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o "$WORK/bin/udptool" .
)

log "S10 UDP spike on $IMAGE (RCON host port $RCON_PORT)"
run_case rate-512B-5 512 5 15
run_case rate-512B-20 512 20 15
run_case rate-512B-100 512 100 15
run_case rate-60KB-10 60000 10 15
run_case paused-60KB-10 60000 10 15 131072 5s
oversize_case
no_flag_case
bench_case
recv_crash_case

if [ "${S10_LONG:-0}" = "1" ]; then
  run_case sustain-60KB-10 60000 10 300
  run_case sustain-512B-5 512 5 300
fi

log "S10 spike complete. Results are written up in docs/spikes/S10-udp.md"