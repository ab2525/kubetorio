# S10 — `helpers.send_udp` stability on headless

Date: 2026-12-02
Ticket: KUB-32
Pin at the time of the run: Factorio **2.0.x** (build 84539, linux64 headless), image
`deploy/compose/Dockerfile.factorio`
Decision: **do not adopt**. RCON stays the only transport; see
[`../DECISIONS.md`](../DECISIONS.md).

## Question

With `--enable-lua-udp`, is `helpers.send_udp` to localhost stable enough on
the pinned headless build to be an optional faster event path? RCON remains
primary either way. The spec calls out a 256 KB receive buffer and crash
reports on headless servers (§3, §12 S10).

## Method

The throwaway harness is `test/spikes/s10-udp/`:

- `mod/s10udp/` — a probe mod, not the Kubetorio mod. It sends from `on_tick`
  or on demand and exposes the receive call.
- `udptool/` — a Go UDP receiver/sender, built for linux/amd64 and run inside
  the server container, because `helpers.send_udp` is localhost-only.
- `rcon.py` / `bench.py` — RCON control and the tight-loop timing.
- `run.sh` — starts the pinned image with `--enable-lua-udp 34198`, runs the
  matrix, and prints the counters.

The server used the image's normal `server-settings.json` (`auto_pause=false`,
autosave off). RCON was used only to start/stop load and read counters; the
UDP traffic under test went from the mod to `127.0.0.1:34199` inside the
container.

Linux doubles a requested `SO_RCVBUF`. The receiver therefore measured
524,288 bytes when it asked for 262,144, and 262,144 bytes when it asked for
131,072. The paused-consumer case used the latter, i.e. a 256 KiB receive
buffer.

## Findings

### 1. The flag is required, but the API is always present

`helpers.send_udp` and `helpers.recv_udp` are non-nil even without the flag.
Without `--enable-lua-udp`, `send_udp` is a **silent no-op**: the call raises
no Lua error and no datagram leaves the host. With `--enable-lua-udp 34198`,
the server log shows `Opening socket at (IP ADDR:({127.0.0.1:34198}))` and
sending works.

The argument is a port, not a boolean, on 2.0.x. The flag enables both
directions; there is no send-only switch.

### 2. The receive path is the crash; the send path did not crash

`helpers.recv_udp()` is safe while its queue is empty. If a datagram is
pending, calling it reliably kills the headless server a few seconds later:

```
TickClosure.cpp:91: Trying to add invalid input action to the closure.
Factorio crashed. Generating symbolized stacktrace, please wait ...
```

| Scenario | Result |
|---|---|
| `recv_udp()` with nothing pending, including 20 calls in one run | no crash |
| One datagram to the mod port, never call `recv_udp()` | no crash |
| Same datagram, then `recv_udp()` | **crash**, exit 1 |
| Self-send to the mod port, never call `recv_udp()` (16,950 datagrams in 30 s) | no crash |
| Self-send, then `recv_udp()` | **crash**, exit 1 |
| Send-only load to another localhost port, all runs including two 5-minute runs | no crash |

The pending-datagram-plus-`recv_udp()` crash was reproduced in six
independent runs. The final harness reproduces it and its no-`recv_udp()`
control. This matches the spec's warning about crash reports, but the trigger
is the **receive** call, not `helpers.send_udp`.

### 3. Send throughput: no loss with a draining receiver, but UPS falls off a cliff

Each run used a fresh server and a receiver draining continuously. "Loss" is
the receiver's count of sequence gaps.

| Payload | Sends/tick | Duration | Server UPS | Datagrams received | Loss |
|---|---:|---:|---:|---:|---:|
| 512 B | 5 | 15 s | 60.2 | 4,505 | 0 |
| 512 B | 10 | 20 s | 60.1 | 12,010 | 0 |
| 512 B | 20 | 20 s | 58.2 | 23,480 | 0 |
| 512 B | 50 | 20 s | 36.7 | 37,050 | 0 |
| 512 B | 100 | 20 s | 18.1 | 36,400 | 0 |
| 512 B | 1,000 | 20 s | 2.1 | 36,000 | 0 |
| 8 KiB | 100 | 20 s | 14.2 | 28,600 | 0 |
| 60,000 B | 10 | 300 s | 59.3 | 177,960 | 0 |
| 60,000 B | 100 | 20 s | 8.0 | 16,100 | 0 |

A separate tight-loop test sent 1,000 datagrams from one RCON command:

| Payload | Wall time for 1,000 calls |
|---|---:|
| 512 B | 0.57–0.69 s |
| 60,000 B | 0.65–0.67 s |

So a call costs roughly 0.6–0.9 ms regardless of payload size. Exact UPS
varies with host load (a 30/tick run stayed at 59.9 UPS while a 20/tick run
dipped to 58.2), but the shape is consistent: low rates are free, and tens of
calls per tick start eating the 16.7 ms tick budget.

### 4. Datagram size limit is silent at the Lua boundary

- 65,507 bytes: delivered.
- 65,508 bytes and larger: dropped. The server logs
  `LuaHelpersObject.cpp:237: helpers.send_udp error: Sendto failed: Message too long`,
  but the Lua call raises no error, so the caller cannot detect the failure.
- 0- and 1-byte payloads were accepted.

The practical maximum is the IPv4 UDP payload limit, 65,507 bytes.

### 5. A slow consumer loses data

With a 256 KiB receive buffer, pausing the receiver's reads for about four
seconds while the mod sent 60,000-byte datagrams at 10/tick lost **about
25%** of 9,010 datagrams (2,256 in the final run). The server stayed up and
kept sending; UDP gave no backpressure or error.

With a continuously draining receiver, the two 5-minute runs were clean:

| Payload | Sends/tick | Duration | Received | Loss | Server |
|---|---:|---:|---:|---:|---|
| 60,000 B | 10 | 300 s | 177,960 (10.68 GB) | 0 | 59.3 UPS, no crash |
| 512 B | 5 | 300 s | 89,945 (46 MB) | 0 | 59.9 UPS, no crash |

## Interpretation

- `helpers.send_udp` itself was stable in every send-only run on 2.0.x.
  The reproducible headless crash is `helpers.recv_udp()` with pending data.
- Enabling the flag is all-or-nothing: it opens the receive socket and
  enables the crashing call. A send-only design can avoid the crash only by
  convention — never call `recv_udp()`, and never let anything send to the
  mod's UDP port.
- UDP is fire-and-forget here. Oversize datagrams fail only in the log, and a
  stalled consumer loses data with no signal to the sender. Player intents
  would still need sequence numbers, acknowledgements and retries.
- It is not a high-rate event firehose. At roughly 0.6–0.9 ms per call, tens
  of sends per tick visibly reduce UPS.

## Recommendation

**Do not adopt `helpers.send_udp` for Kubetorio V1.** Keep
`--enable-lua-udp` out of the server entrypoint and RCON as the only
transport:

1. The only measured benefit is a lower-latency hint path, while RCON
   request/response already carries commands, results and events.
2. The required flag enables a receive path that reliably crashes the pinned
   headless build. Avoiding it is a convention, not a guarantee.
3. UDP gives no delivery signal. Building the required reliability on top
   would duplicate what RCON already provides.
4. The per-call cost makes it unsuitable for the event volumes that would
   justify a second transport.

Revisit only if a future pinned Factorio fixes the receive-path crash and a
measured latency requirement appears. Even then, use it send-only, at low
rate, with sequence numbers, and treat datagrams as hints rather than a
reliable transport.

## Reproduce

```sh
make image                              # once
test/spikes/s10-udp/run.sh              # ~3 minutes
S10_LONG=1 test/spikes/s10-udp/run.sh   # adds two 5-minute runs
```

The script needs `docker`, `go` and `python3`. It uses host RCON port 27018 by
default; override with `S10_RCON_PORT`. It does not modify the Kubetorio mod,
the server entrypoint, or the deployment.