#!/usr/bin/env bash
# Spike S1 (spec §12): measure RCON command size, reply size and throughput
# against the pinned headless Factorio image. Throwaway probe; not part of CI.
#
# Usage:
#   test/spikes/s1-rcon.sh           # full run, includes ~100 MB boundary probes
#   test/spikes/s1-rcon.sh --quick   # skip the multi-minute 100 MB probes
#
# Requires: docker, python3. The image must exist (make image).
set -euo pipefail

IMAGE="${KUBETORIO_FACTORIO_IMAGE:-kubetorio-factorio:dev}"
RCON_PASSWORD="${KUBETORIO_RCON_PASSWORD:-kubetorio}"
PORT="${KUBETORIO_S1_RCON_PORT:-27015}"
MODE="full"
if [ "${1:-}" = "--quick" ]; then
  MODE="quick"
fi

for tool in docker python3; do
  command -v "$tool" >/dev/null 2>&1 || { echo "$tool is required" >&2; exit 1; }
done

WORK="$(mktemp -d)"
CONTAINER="kubetorio-s1-$$"
cleanup() {
  docker rm -f "$CONTAINER" >/dev/null 2>&1 || true
  rm -rf "$WORK"
}
trap cleanup EXIT

mkdir -p "$WORK/mod/s1probe"
cat > "$WORK/mod/s1probe/info.json" <<'JSON'
{
  "name": "s1probe",
  "version": "0.0.1",
  "title": "S1 RCON probe (throwaway)",
  "author": "kubetorio",
  "factorio_version": "2.0",
  "description": "Throwaway RCON size/throughput probe for spike S1.",
  "dependencies": ["base >= 2.0"]
}
JSON
cat > "$WORK/mod/s1probe/control.lua" <<'LUA'
-- Throwaway S1 RCON probe. Not part of the shipped mod.
local function checksum(s)
  local h = 0
  for i = 1, #s do
    h = (h * 31 + string.byte(s, i)) % 4294967296
  end
  return h
end

commands.add_command("s1-echo", "S1: reply <length>:<checksum> of the parameter", function(event)
  local p = event.parameter or ""
  rcon.print(string.format("%d:%d", #p, checksum(p)))
end)

commands.add_command("s1-len", "S1: reply with the parameter length", function(event)
  rcon.print(tostring(#(event.parameter or "")))
end)

commands.add_command("s1-reply", "S1: reply with N copies of x", function(event)
  local n = tonumber(event.parameter)
  if not n or n < 0 then
    rcon.print("ERR")
    return
  end
  rcon.print(string.rep("x", n))
end)

commands.add_command("s1-ping", "S1: reply pong", function()
  rcon.print("pong")
end)

commands.add_command("s1-tick", "S1: reply with game.tick", function()
  rcon.print(tostring(game.tick))
end)
LUA
cat > "$WORK/mod/mod-list.json" <<'JSON'
{
  "mods": [
    { "name": "base", "enabled": true },
    { "name": "s1probe", "enabled": true },
    { "name": "kubetorio", "enabled": false },
    { "name": "elevated-rails", "enabled": false },
    { "name": "quality", "enabled": false },
    { "name": "space-age", "enabled": false }
  ]
}
JSON
docker run -d --name "$CONTAINER" --platform linux/amd64 \
  -e RCON_BIND=0.0.0.0:27015 \
  -p "127.0.0.1:${PORT}:27015" \
  -v "$WORK/mod:/opt/factorio/mods:ro" \
  "$IMAGE" >/dev/null

cat > "$WORK/probe.py" <<'PY'
import os
import socket
import statistics
import struct
import sys
import time

ADDR = "127.0.0.1:" + os.environ["S1_PORT"]
PASSWORD = os.environ["S1_PASSWORD"]
FULL = os.environ["S1_MODE"] == "full"
MIB = 1024 * 1024


class RCON:
    def __init__(self, addr, password, timeout=10):
        host, port = addr.rsplit(":", 1)
        self.s = socket.create_connection((host, int(port)), timeout=timeout)
        self.s.settimeout(timeout)
        self.next_id = 0
        self._auth(password)

    def _take_id(self):
        self.next_id += 1
        if self.next_id < 1:
            self.next_id = 1
        return self.next_id

    def _read_exact(self, n):
        chunks = []
        while n:
            chunk = self.s.recv(n)
            if not chunk:
                raise EOFError("connection closed")
            chunks.append(chunk)
            n -= len(chunk)
        return b"".join(chunks)

    def send_packet(self, typ, body, packet_id=None):
        if isinstance(body, str):
            body = body.encode()
        pid = self._take_id() if packet_id is None else packet_id
        payload = struct.pack("<ii", pid, typ) + body + b"\x00\x00"
        self.s.sendall(struct.pack("<i", len(payload)) + payload)
        return pid

    def recv_packet(self):
        (length,) = struct.unpack("<i", self._read_exact(4))
        payload = self._read_exact(length)
        if len(payload) < 10:
            raise ValueError("short packet %d" % length)
        pid, typ = struct.unpack("<ii", payload[:8])
        return pid, typ, payload[8:-2]

    def _auth(self, password):
        pid = self.send_packet(3, password)
        for _ in range(3):
            rid, typ, _ = self.recv_packet()
            if typ == 2:
                if rid == -1:
                    raise RuntimeError("auth failed")
                if rid != pid:
                    raise RuntimeError("auth id mismatch")
                return
        raise RuntimeError("no auth response")

    def command(self, body, timeout=None):
        if timeout is not None:
            self.s.settimeout(timeout)
        pid = self.send_packet(2, body)
        while True:
            rid, typ, payload = self.recv_packet()
            if rid == -1:
                raise RuntimeError("auth failure during command")
            if rid != pid:
                continue
            if typ != 0:
                raise RuntimeError("unexpected response type %d" % typ)
            return payload

    def close(self):
        self.s.close()


def checksum(data):
    h = 0
    for byte in data:
        h = (h * 31 + byte) % 4294967296
    return h


def connect(timeout=10):
    return RCON(ADDR, PASSWORD, timeout=timeout)


def wait_ready():
    deadline = time.time() + 90
    while time.time() < deadline:
        try:
            c = connect(timeout=2)
            if c.command("/s1-ping") == b"pong\n":
                c.close()
                return
            c.close()
        except Exception:
            time.sleep(1)
    raise SystemExit("server did not become ready")


def command_sizes():
    print("== command size ==")
    c = connect(timeout=30)
    for n in [0, 1, 3500, 4096, 16384, 65536]:
        payload = b"a" * n
        body = c.command(b"/s1-echo " + payload)
        want = ("%d:%d\n" % (n, checksum(payload))).encode()
        print("echo payload=%d command=%d %s" % (n, n + 9, "OK" if body == want else "MISMATCH"))
    c.close()

    sizes = [MIB, 4 * MIB]
    if FULL:
        sizes += [16 * MIB, 64 * MIB]
    for n in sizes:
        c = connect(timeout=300)
        payload = b"a" * n
        start = time.perf_counter()
        try:
            body = c.command(b"/s1-len " + payload, timeout=300)
            ok = body == ("%d\n" % n).encode()
            print("len payload=%d command=%d %.2fs %s" % (n, n + 8, time.perf_counter() - start, "OK" if ok else "MISMATCH"))
        except Exception as exc:
            print("len payload=%d command=%d ERROR %s %s" % (n, n + 8, type(exc).__name__, exc))
        c.close()
        del payload

    if FULL:
        # The server logs "RCON data ... exceeds 100 MB; terminating connection".
        # The cap counts the 4-byte length field too: a packet whose total
        # wire size is 100 MiB - 1 survives; 100 MiB is terminated. Packet
        # length excludes the 4-byte length field, and /s1-len plus one
        # space is 8 bytes while id/type plus padding is 10.
        for packet_len in [100 * MIB - 5, 100 * MIB - 4]:
            n = packet_len - 18
            c = connect(timeout=600)
            payload = b"a" * n
            start = time.perf_counter()
            try:
                body = c.command(b"/s1-len " + payload, timeout=600)
                ok = body == ("%d\n" % n).encode()
                print("boundary packet_len=%d payload=%d %.2fs %s" % (packet_len, n, time.perf_counter() - start, "OK" if ok else "MISMATCH"))
            except Exception as exc:
                print("boundary packet_len=%d payload=%d %.2fs ERROR %s %s" % (packet_len, n, time.perf_counter() - start, type(exc).__name__, exc))
            c.close()
            del payload


def reply_sizes():
    print("== reply size ==")
    sizes = [0, 1, 4096, 65536, MIB, 4 * MIB]
    if FULL:
        sizes += [64 * MIB, 100 * MIB, 101 * MIB, 256 * MIB, 512 * MIB]
    for n in sizes:
        c = connect(timeout=120)
        start = time.perf_counter()
        try:
            body = c.command("/s1-reply %d" % n, timeout=120)
            ok = len(body) == n + 1 and body[-1:] == b"\n" and body[:1] == (b"x" if n else b"\n") and body[-2:-1] == (b"x" if n else b"")
            print("reply n=%d bytes=%d %.2fs %s" % (n, len(body), time.perf_counter() - start, "OK" if ok else "MISMATCH"))
        except Exception as exc:
            print("reply n=%d ERROR %s %s" % (n, type(exc).__name__, exc))
        c.close()


def pipeline(c, cmds):
    ids = []
    start = time.perf_counter()
    for cmd in cmds:
        ids.append(c.send_packet(2, cmd))
    pending = set(ids)
    bodies = {}
    while pending:
        rid, _, body = c.recv_packet()
        if rid in pending:
            pending.discard(rid)
            bodies[rid] = body
    return time.perf_counter() - start, ids, bodies


def throughput():
    print("== throughput ==")
    c = connect(timeout=30)
    for _ in range(20):
        c.command("/s1-ping")
    n = 600 if FULL else 300
    latencies = []
    start = time.perf_counter()
    for _ in range(n):
        t = time.perf_counter()
        if c.command("/s1-ping") != b"pong\n":
            raise SystemExit("bad ping reply")
        latencies.append((time.perf_counter() - t) * 1000)
    elapsed = time.perf_counter() - start
    latencies.sort()
    print(
        "sequential n=%d elapsed=%.3fs rate=%.1f cmd/s mean=%.2fms p50=%.2f p95=%.2f p99=%.2f max=%.2f"
        % (
            n,
            elapsed,
            n / elapsed,
            statistics.mean(latencies),
            latencies[len(latencies) // 2],
            latencies[int(len(latencies) * 0.95)],
            latencies[int(len(latencies) * 0.99)],
            latencies[-1],
        )
    )

    payload = b"a" * 3500
    n = 600 if FULL else 300
    start = time.perf_counter()
    for _ in range(n):
        if c.command(b"/s1-echo " + payload) != ("%d:%d\n" % (len(payload), checksum(payload))).encode():
            raise SystemExit("bad echo reply")
    elapsed = time.perf_counter() - start
    print(
        "sequential 3500-byte payload n=%d elapsed=%.3fs rate=%.1f cmd/s payload=%.0f B/s"
        % (n, elapsed, n / elapsed, n * len(payload) / elapsed)
    )
    c.close()

    bursts = [100, 1000, 10000, 100000]
    if FULL:
        bursts.append(1000000)
    for k in bursts:
        c = connect(timeout=120)
        cmds = ["/s1-tick"] + ["/s1-ping"] * (k - 2) + ["/s1-tick"] if k >= 2 else ["/s1-ping"] * k
        try:
            elapsed, ids, bodies = pipeline(c, cmds)
            ok = all(bodies[i] == b"pong\n" for i in ids[1:-1]) if k >= 2 else all(bodies[i] == b"pong\n" for i in ids)
            tick_delta = None
            if k >= 2:
                tick_delta = int(bodies[ids[-1]]) - int(bodies[ids[0]])
                ok = ok and tick_delta >= 0
            extra = " tick_delta=%s" % tick_delta if tick_delta is not None else ""
            print("pipeline k=%d elapsed=%.3fs rate=%.0f cmd/s ok=%s%s" % (k, elapsed, k / elapsed, ok, extra))
        except Exception as exc:
            print("pipeline k=%d ERROR %s %s" % (k, type(exc).__name__, exc))
            c.close()
            break
        c.close()


wait_ready()
print("server: factorio 2.0.77 headless, RCON loopback, mode=%s" % ("full" if FULL else "quick"))
command_sizes()
reply_sizes()
throughput()
print("== done ==")
PY

if ! S1_PORT="$PORT" S1_PASSWORD="$RCON_PASSWORD" S1_MODE="$MODE" python3 "$WORK/probe.py"; then
  echo "probe failed; server logs:" >&2
  docker logs "$CONTAINER" 2>&1 | tail -50 >&2 || true
  exit 1
fi

echo "== server cap messages =="
docker logs "$CONTAINER" 2>&1 | grep -E "exceeds|terminating connection" || echo "(none)"