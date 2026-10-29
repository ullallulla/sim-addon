# Multipart screenshot transport v1

Chunk 11 transfers a frozen addon export as uncompressed JSON across multiple
QR screenshots. It supplies framing, integrity, reassembly, deduplication and
manual retransmission. It does not queue simulations or automatically connect
the Sim button; those are chunk 12.

The local Lua → rendered JPG → Go decoder → receiver/dashboard round trip is
verified with a synthetic full Warrior snapshot. **No real WoW screenshot round
trip has been verified.** Forever/Windows live acceptance remains pending.

## Manual workflow

Install the whole updated addon, including `TransportCodec.lua`, `Transfer.lua`
and `Libs/`. Start the receiver before capturing:

```sh
go run ./service/cmd/needsim serve -no-engine -screenshots-dir '/path/to/WoW/_forever_/Screenshots'
```

Open the local dashboard, then in game:

```text
/needsim export 14624
/needsim transfer
/needsim diagnostics
/needsim transfer resend
/needsim transfer cancel
```

`export` retains the actual collected JSON. `transfer` sends that immutable JSON
and its original session/request IDs; it never reads later gear or talents.
An export made while a transfer is pending does not change the pending data.
Incomplete/unsupported inputs retain all their markers. Retail diagnostic
exports can be transported, but remain unsupported by export validation.

Capture runs one frame at a time. Entering combat/loading or hiding the UI
before a screenshot defers that frame using the [shared capture controller](../addon/QR.md).
The saved snapshot stays frozen. A failed, expired or canceled transfer does
not silently recollect the character. Collect a new export when you want current
gear or talents. `/needsim qrtest` cannot interleave with a snapshot transfer.

The addon reports **captured** after the client acknowledges all screenshot
calls. This is not a receiver acknowledgement: inspect **Snapshot transfer**
in the dashboard for receiving, missing-frame, received, unsupported, failed or
expired status. The latest fully reassembled JSON is available from
`GET /api/v1/snapshots/latest`; no partial request is exposed there.

Use `transfer resend` to repeat the same frozen request, including all frames.
There are at most three passes per retained snapshot: initial plus two manual
resends. Repeating bare `transfer` for the same export uses that same pass limit.
Each frame may retry one explicitly acknowledged `SCREENSHOT_FAILED`; a missing
acknowledgement, interrupted issued screenshot or timeout requires `/reload`
under the shared capture policy. There is no automatic missing-frame feedback
from the service to the addon. Reload clears the sender's retained batch;
collect a fresh export afterward. Resending does not change request identity.

## Wire format

A QR contains exactly ten colon-separated ASCII fields, without whitespace or
a trailing newline:

```text
NEEDSIM:FRAME:1:<session_b64url>:<request_b64url>:<index>:<count>:<length>:<sha256>:<chunk_b64url>
```

| Field | Meaning |
| --- | --- |
| `NEEDSIM:FRAME:1` | Application prefix, frame type and transport version 1. Independent of the JSON's `protocol_version`. |
| `session_b64url`, `request_b64url` | Original ASCII IDs, each 1–128 bytes matching the export identifier rules, encoded with canonical unpadded base64url. Colons in IDs remain unambiguous. |
| `index` | One-based frame index. |
| `count` | Exactly `ceil(length / 384)`, between 1 and 256. |
| `length` | Original JSON byte count, between 1 and 98,304. |
| `sha256` | 64 lowercase hexadecimal digits: SHA-256 of the exact full JSON bytes, before base64 encoding. |
| `chunk_b64url` | Exactly 384 original bytes, except the final chunk's remaining bytes, encoded with canonical unpadded base64url. |

Integers are canonical positive decimals, without leading zeros or signs.
Every frame repeats the same IDs, count, length and digest. Frame text is capped
at 1024 bytes. Extra/missing fields, invalid alphabets or padding, noncanonical
encodings, inconsistent lengths/counts and unsupported versions are rejected.
IDs and data use [RFC 4648 base64url](https://datatracker.ietf.org/doc/html/rfc4648#section-5);
the digest algorithm follows [SHA-256 in FIPS 180-4](https://nvlpubs.nist.gov/nistpubs/FIPS/NIST.FIPS.180-4.pdf).
The digest detects transport corruption; it is not sender authentication.

There is no compression. Chunk boundaries are bytes and may split a UTF-8
character; concatenation restores the original bytes before JSON parsing.
The transport cap is **96 KiB**, deliberately below the export contract's
256 KiB ceiling, to bound screenshot count and resources. Larger exports are
rejected explicitly; they are never truncated or partially transferred.
The measured reference export is 5,184 bytes: 14 frames of 384-byte chunks.

## Sender scheduling and rendering

The existing encoder remains pinned to its BSD-licensed upstream commit; the
[local adapter](../addon/NeedSim/Libs/README.md) adds optional cooperative yield
points without changing matrix contents. The sender hashes one 64-byte SHA-256
block per yield, builds one frame on demand, and encodes it in a coroutine.
QR checkpoints yield after 1024 instrumented inner-loop iterations, including
matrix preparation, data placement, scoring and Reed–Solomon XOR division.
Remaining fixed loops/string operations are bounded by the frame-size cap.

Each sender `OnUpdate` resumes at most eight work units and checks a two-ms
elapsed-time budget after each resume. This is cooperative scheduling, not
preemption or a guaranteed two-ms latency ceiling for an individual work unit.
The fixed QR lookup table is still initialized once on addon load. A prepared
matrix is handed to the screenshot controller only after encoding finishes.
Required coroutine functions are capability-checked; their absence disables the
multipart sender without disabling the small test QR. Blizzard's
[console source](https://github.com/Gethe/wow-ui-source/blob/live/Interface/AddOns/Blizzard_Console/Blizzard_Console.lua)
uses this coroutine/update-budget pattern, but Forever behavior still requires
the live checks below.

Multipart QRs use error correction Q, four physical pixels per module and the
same opaque four-module quiet zone. The test command retains its original H
correction/eight-pixel geometry. Both use integer physical positioning. Rendering
updates at most four QR rows per game update; unused textures are hidden in
batches of at most 128 while the overlay is hidden. A complete overlay waits
at least two updates and 0.1 seconds before capture. Between successive frame
acknowledgements/next captures there is at least a two-second cooldown, avoiding
same-second filename collisions. Only one matrix is encoded/captured at a time;
textures are reused across frames.

The shared controller restores screenshot settings after every frame and on
failure/cancel. A batch expires after 15 minutes; each individual capture keeps
the existing deferral/render/acknowledgement limits. Stalled clients can hit
those limits rather than completing a large export. No live timing or frame-rate
measurements are claimed.

## Receiver integrity and resource bounds

Frames can arrive out of order or from concurrent snapshots. Assemblies are
keyed by both session and request ID. Metadata must remain identical; a conflict
cannot replace an existing identity's data. An identical repeated index is
ignored and does not extend expiry. A conflicting chunk aborts that assembly
attempt. Length and SHA-256 must match after every index is present; corrupted
or missing data never becomes a partially valid request.

After integrity checks, the receiver applies the existing strict JSON decoder
(UTF-8, duplicate keys, field names, shapes, nulls and nesting), verifies the
inner IDs against the frame IDs, and runs export validation. Valid exports get
`complete`; complete transported JSON with unsupported/incomplete input gets
`unsupported` and retains its original JSON and structured validation error.
Malformed JSON or mismatched IDs are failures and do not replace the latest
fully transported snapshot. Engine support is still checked separately by the
adapter when simulation wiring is added.

There are at most eight simultaneous partial assemblies, 256 chunks/96 KiB per
payload, 1024 remembered identity records, and one retained full snapshot. Each
attempt expires after two minutes without a **new** frame or 15 minutes total.
Missing indices remain visible after expiry. A clean retransmission may start
another attempt, with at most three receiver attempts per remembered identity.
Conflicting metadata requires a fresh export identity; bounded caches and all
deduplication reset at service restart. Completed and unsupported identities
are remembered and never create another logical receipt while retained, even
when retransmitted screenshots have different image bytes.

The [screenshot watcher's](../screenshots/README.md) file/image/worker limits stay
in force. Multipart frames pass to the assembler even when JPG content is
duplicated, allowing an expired assembly to be repaired by recopying the same
images under new names. File metadata caching still coalesces unchanged native
events. Ordinary screenshots remain untouched. This is in-memory transport;
durable deduplication, crash recovery and history belong to chunk 14.

`GET /api/v1/screenshots` now includes `transport`: active assembly count, frame/
duplicate/completed/unsupported/failure/expiry counters, latest progress, and
the bounded active-transfer list with missing indices. `GET /api/v1/snapshots/latest`
returns `{ "snapshot": null }` until a full payload is verified, then the latest
receipt (`sequence`, IDs, original byte length/digest, state, receipt time,
optional validation error and `request` JSON). Its enclosing HTTP JSON formatting
is not the original byte stream; the retained digest describes original export
bytes. Both endpoints retain loopback/same-origin protections and expose no
simulation mutation action.

## Verification and pending live acceptance

```sh
lua5.1 addon/tests/run.lua
luajit addon/tests/run.lua
go test -race ./...
go vet ./...
go test ./transport -run '^$' -fuzz FuzzFrameParse -fuzztime=3s -parallel=2
go build -o bin/needsim ./service/cmd/needsim
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o bin/needsim.exe ./service/cmd/needsim
```

The Lua fixtures verify digest/base64 vectors, cooperative encoder parity,
per-update resume bounds, actual export freezing, serialized capture, combat
deferral, pass/frame retry limits, missing acknowledgements, cancellation,
cleanup and independence from loot voting. Go tests cover canonical parsing,
corruption, missing/out-of-order/conflicting frames, interleaved requests,
idle/total expiry, bounded attempts/caches and explicit unsupported outcomes.

`TestLuaSnapshotScreenshotRoundTrip` executes the real Lua modules and native
screenshot callbacks against synthetic client APIs. It rasterizes their actual
texture rectangles into 1280×720 JPGs (effective scale 0.9, JPEG quality 75),
decodes them through the production watcher, deliberately withholds frame 1,
then checks exact reassembled bytes and repeat-capture deduplication. This test
skips if no Lua interpreter is installed. It does not use a mock QR encoder.

To reproduce synthetic images for the optional browser test (Pillow/Lua required):

```sh
python3 addon/tests/transfer_images.py .cache/transfer-fixtures
PLAYWRIGHT_MODULE="$PWD/.cache/dashboard-test/node_modules/playwright/index.mjs" \
  BROWSER_EXECUTABLE=/usr/bin/brave \
  node scripts/screenshots-smoke.mjs bin/needsim .cache/transfer-fixtures
```

See the [dashboard guide](../dashboard/README.md) for installing optional
Playwright. The browser test verifies missing-frame progress, out-of-order
arrival, exact full snapshot, logical deduplication, reload, mobile layout and
no simulation job. Fixture generation used at most eight resumes per update;
its virtual clock is not an in-game performance measurement.

**Live checklist — pending on Linux/Wine and native Windows:** record client
metadata and TOC, resolution/UI/effective scale and screenshot settings; retain
all untouched JPGs and the original sanitized export. Transfer a real Warrior
snapshot, compare the full received JSON with that export, and verify all
original bytes/IDs through an independent decoder. Repeat at intended scales,
change gear after export, withhold/corrupt a frame, reorder/duplicate captures,
resend the same frozen batch, and exercise combat/loading/cancel/reload and
screenshot failures. Verify one logical request, preserved unsupported markers,
restored settings and no loot votes/jobs. Measure per-update work and total
capture latency in the real client. The synthetic 14-frame result and Windows
cross-build do not satisfy those live acceptance requirements.
