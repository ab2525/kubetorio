# S3 — `helpers.decode_string` encoding

Date: 2026-12-02 · Ticket: KUB-25 · Factorio: **2.0.77** (build 84539,
mac-arm64 Steam build, used as a local headless server)

## Question

Does `helpers.decode_string` accept what Go's `compress/zlib` plus base64
produces, or does it expect raw DEFLATE (`compress/flate`)? Round-trip a sample
protocol envelope through `helpers.json_to_table`.

## Answer

**Use a zlib stream (RFC 1950) followed by standard padded base64.** Do not use
raw DEFLATE.

- Go `compress/zlib` + `base64.StdEncoding` → `helpers.decode_string` returns
  the original JSON, and `helpers.json_to_table` reconstructs the envelope.
- Go `compress/flate` + `base64.StdEncoding` → `helpers.decode_string` returns
  `nil`. The same happens with unpadded base64 around raw DEFLATE.
- The reverse direction agrees: `helpers.encode_string` output base64-decodes to
  a zlib stream (`78 da …`), Go `compress/zlib` reads it back to the exact
  sample envelope, and Go `compress/flate` rejects it.

The 2.0.77 API docs describe the helpers as "Deflates and base64 encodes" /
"Base64 decodes and inflates". In this case "inflate" means the zlib wrapper,
not a raw DEFLATE stream.

## Exact encoding for `internal/protocol`

Bridge to mod (the `/kt-apply <payload>` argument):

1. Marshal the envelope to JSON bytes.
2. Compress with `compress/zlib` (RFC 1950: zlib header, DEFLATE body, Adler-32
   trailer).
3. Encode with `base64.StdEncoding` (standard alphabet, `=` padding).

Mod to bridge, when a payload uses `helpers.encode_string`:

1. Decode with `base64.StdEncoding`.
2. Decompress with `zlib.NewReader`.

Factorio 2.0.77 also accepted base64 with the padding omitted, but the protocol
uses padded `StdEncoding` on both sides; that is the conservative choice and
matches `helpers.encode_string`.

## Probe

`test/spikes/s3-encoding.sh` is the throwaway probe. It creates a temporary
`s3probe` mod, a disposable save and user-data directory, starts a loopback-only
headless server on a free port, and runs a temporary Go program under `bridge/`
(so it can reuse `internal/rcon`). It checks:

- each candidate through `helpers.decode_string`;
- the decoded bytes through `helpers.json_to_table`, including `v`, `seq`,
  `ops[1].op`, `ops[1].connected`, `ops[2].key`, `ops[2].pos.x/y`,
  `ops[2].badges[2]` and `ops[2].tags.namespace`;
- the reverse trip through `helpers.encode_string` and Go's zlib/flate readers.

Run it with a local 2.0.77 binary:

```sh
FACTORIO_BIN=/path/to/factorio test/spikes/s3-encoding.sh
```

Result on 2026-12-02:

```text
Factorio: Version: 2.0.77 (build 84539, mac-arm64, steam)
RCON:     127.0.0.1:<free port>
sample envelope: {"v":1,"seq":1042,"ops":[{"op":"ctx.state","ctx":"kind-a","connected":true,"server_version":"v1.31.0","mode":"read-write"},{"op":"ent.upsert","ctx":"kind-a","key":"pod/abc-123","proto":"kt-pod","pos":{"x":12.5,"y":-3.25},"dir":4,"label":"api-7d9f","status":"running","badges":["ready","2/2"],"tags":{"namespace":"demo"}}]}

zlib + base64 (padded)             decoded=true  json=true  envelope-checks=true
raw DEFLATE + base64               decoded=false rejected-as-expected=true
zlib + base64 (unpadded)           decoded=true  (accepted; protocol still uses padding)

helpers.encode_string: 296 base64 chars
  decoded bytes: 221, first bytes: 78 da 65 4f
  Go compress/zlib: ok, matches sample envelope
  Go compress/flate: rejected (flate: corrupt input before offset 5)

RESULT: PASS — protocol encoding is zlib (RFC 1950) then standard padded base64
```

No production protocol code is changed by this spike; KUB-35 implements the
envelope using the encoding above.