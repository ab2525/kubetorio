# S1 — RCON command size and throughput

**Date:** 2026-12-02
**Server:** the Factorio 2.0.x headless image pinned at the time (`make image`), stock RCON
loopback, `auto_pause=false`, no players connected.
**Probe:** `test/spikes/s1-rcon.sh` (throwaway; not part of CI). It boots the
server with a temporary `s1probe` mod, drives RCON from a small Python client,
and prints the measurements below. Run with `--quick` to skip the multi-minute
100 MB boundary probes.

## Method

The probe mod registers RCON-only commands that reply with `rcon.print`:

- `/s1-echo <payload>` — replies `<length>:<checksum>` so the client can prove
  the whole parameter arrived unchanged.
- `/s1-len <payload>` — replies only the parameter length; used for very large
  commands so the measurement is not dominated by the Lua checksum loop.
- `/s1-reply <n>` — replies `n` bytes and a trailing newline.
- `/s1-ping`, `/s1-tick` — reply `pong` and `game.tick` for throughput.

Commands must be sent with the leading slash. Without it Factorio treats the
RCON input as chat and does not run the command.

Environment: OrbStack on Apple Silicon, `linux/amd64` image under Rosetta
emulation. The 60 Hz tick bound and the server's size cap are server logic; the
absolute pipelined rates include this host's emulation and client overhead.

## Command size

| `/s1-echo` payload | Command body | Result |
|---:|---:|---|
| 0 B | 9 B | OK |
| 1 B | 10 B | OK |
| 3,500 B | 3,509 B | OK, checksum intact |
| 4,096 B | 4,105 B | OK, checksum intact |
| 16,384 B | 16,393 B | OK, checksum intact |
| 65,536 B | 65,545 B | OK, checksum intact |

Large commands used `/s1-len`:

| Payload | Command body | Result |
|---:|---:|---|
| 1 MiB | 1,048,584 B | OK |
| 4 MiB | 4,194,312 B | OK |
| 16 MiB | 16,777,224 B | OK, 6.2 s |
| 64 MiB | 67,108,872 B | OK, 99 s |
| 104,857,577 B (100 MiB − 23 B) | 104,857,585 B | OK, 159 s |
| 104,857,578 B (100 MiB − 22 B) | 104,857,586 B | connection terminated |

The server logs the reason:

```
RCON data from client ... exceeds 100 MB; terminating connection
```

The cap is on the whole RCON packet including the 4-byte length field, and it
is 100 MiB, not the Source RCON 4096 bytes:

- largest surviving packet length field: **100 MiB − 5 = 104,857,595 B**
  (100 MiB − 1 B on the wire);
- a packet length of 100 MiB − 4 B (exactly 100 MiB on the wire) is refused.

For a future `/kt-apply <payload>` command, the 10-byte command prefix leaves
at most **104,857,575 B** of encoded payload. That is a transport ceiling, not
a useful working size: 16 MiB already took seconds to receive and a 64 MiB
command took about a minute and a half.

## Reply size

`rcon.print` appends one trailing newline. Every reply below arrived complete:

| Requested `x` bytes | Reply bytes incl. newline | Result |
|---:|---:|---|
| 0 | 1 | OK |
| 1 | 2 | OK |
| 4,096 | 4,097 | OK |
| 65,536 | 65,537 | OK |
| 1 MiB | 1,048,577 | OK |
| 4 MiB | 4,194,305 | OK |
| 64 MiB | 67,108,865 | OK |
| 100 MiB | 104,857,601 | OK |
| 101 MiB | 105,906,177 | OK |
| 256 MiB | 268,435,457 | OK |
| 512 MiB | 536,870,913 | OK |

No server-side reply cap was found up to **512 MiB**. The bridge's
`--rcon-max-packet-size` default (1 MiB of body plus framing) is a client-side
policy, not a Factorio limit; it can be raised when paged dumps need it.

## Throughput

Sequential request/response (`s1-ping`, 600 round trips):

- **59.3 commands/s**, mean 16.86 ms, p50 16.68 ms, p95 19.57 ms,
  p99 26.98 ms, max 75.23 ms.
- With a 3,500-byte payload: **59.7 commands/s**, about **209,000 payload B/s**.

This is one command per server tick: Factorio runs at 60 UPS and answers a
command in the tick after it arrives.

Pipelined bursts (all commands sent before reading replies):

| Commands | Elapsed | Drain rate | Replies | Tick delta |
|---:|---:|---:|---|---:|
| 100 | 0.058 s | 1,722/s | all `pong` | 0 |
| 1,000 | 0.095 s | 10,504/s | all `pong` | 0 |
| 10,000 | 0.142 s | 70,408/s | all `pong` | 0 |
| 100,000 | 0.899 s | 111,262/s | all `pong` | 1 |
| 1,000,000 | 8.353 s | 119,723/s | all `pong` | 16 |

No overload was observed at any tested rate: no missing or truncated replies,
no disconnects, and the server kept ticking. "Falls behind" was defined as
reply loss/mismatch, connection loss, or tick progress stalling. For trivial
commands the transport did not fall behind through one million queued
commands; the measured wall-clock rate is dominated by the client and network,
while the server drains tens of thousands of commands per tick.

The limit that matters for Kubetorio is the strict request/response pattern
(about 60 commands/s per RCON connection) plus the Lua work each real command
does, not RCON's burst capacity.

## Conclusions

- The Source RCON 4096-byte assumption is false for Factorio 2.0.x. Inbound
  commands are capped at 100 MiB on the wire; outbound replies survived to at
  least 512 MiB.
- Keep `factorio.rcon.maxCommandBytes` at **3500 bytes of encoded `/kt-apply`
  payload**. It is far below the transport ceiling, fits in a single tick, and
  bounds head-of-line blocking and per-tick Lua work. Raising it is a
  performance decision for later milestones, not a transport requirement.
- Plan on **60 request/response commands/s** per bridge connection, roughly
  **209 kB/s** of encoded payload at 3500 bytes per command. If more throughput
  is needed, batch more ops per command before considering pipelining; RCON
  itself can drain far more than 60 trivial commands/s.
- `rcon.print` adds one trailing newline to every reply; JSON parsing tolerates
  it, and any exact-length protocol must account for it.
- The bridge's 1 MiB default RCON packet limit is local policy. It does not
  need to change for S1, but `/kt-dump` paging should choose a page size with
  that limit in mind or raise it deliberately.