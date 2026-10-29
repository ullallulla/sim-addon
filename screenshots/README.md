# Screenshot receiver

Chunk 10 watches a configured local screenshot directory, reads completed
JPEG/PNG files, decodes QR symbols, and shows the latest diagnostic payload
in the dashboard. It works with `-no-engine` and never creates a simulation
job. Chunk 11 adds [multipart snapshot reception](../transport/README.md);
Sim-button wiring remains chunk 12.

Start the service **before** capturing or copying a test image:

```sh
go run ./service/cmd/needsim serve -no-engine \
  -screenshots-dir '/path/to/World of Warcraft/_forever_/Screenshots'
```

For Wine/Proton, pass the actual Linux filesystem path, for example:

```sh
go run ./service/cmd/needsim serve -no-engine \
  -screenshots-dir "$HOME/.wine/drive_c/Program Files/World of Warcraft/_forever_/Screenshots"
```

The example path is illustrative; there is no client-path auto-detection.
On native Windows PowerShell, use a Windows path with spaces quoted:

```powershell
.\needsim.exe serve -no-engine -screenshots-dir 'C:\Games\World of Warcraft\_forever_\Screenshots'
```

Omit `-no-engine` to retain normal comparison functionality. The receiver is
disabled when `-screenshots-dir` is omitted. The directory must already exist
and be watchable; an invalid path fails startup with a diagnostic. Relative
paths resolve from the process working directory. `-screenshot-workers 1`
reduces concurrency; values 1–4 are supported, with 2 by default. Configuration
is CLI-only until the later dashboard settings chunk.

Open `http://127.0.0.1:7331`. The **Screenshot receiver** panel displays the
active directory and watch state. Run `/needsim qrtest` with the addon installed,
or copy the [synthetic fixture](testdata/needsim-test.jpg) into the watched folder
after startup. The panel automatically shows:

```text
NEEDSIM:TEST:1:HELLO-WOW
```

It also shows the screenshot's filename, receipt time and capture sequence.
The browser polls every second with no overlapping requests and a five-second
request timeout. Reloading restores the latest receipt while the service is
running. Receiver diagnostics and comparison progress work independently.

## File handling and bounds

The receiver watches the directory, not individual files, using
[fsnotify v1.10.1](https://github.com/fsnotify/fsnotify/tree/v1.10.1).
It handles creation, writes and atomic replacement into that directory.
Subdirectories, symlinks, nonregular files and extensions other than `.jpg`,
`.jpeg` and `.png` (case-insensitive) are ignored. Existing files are not scanned
at startup: restart does not replay an entire screenshot archive. Copy a saved
capture into the folder again to import it in the current session.

Every 250 ms, pending files are checked for unchanged identity, byte size and
modification time. A file must be quiet for 750 ms before reading. The open
file and its directory entry are checked again before/after the bounded read,
and the metadata is checked again after decoding. Changed/replaced files return
to settling. Invalid/incomplete images get up to five reads of an unchanged
file, with at least 750 ms between retries. Pending captures expire after 30
seconds; a later write can reintroduce a changed file. Empty files, corrupt
JPGs and valid ordinary screenshots cannot block the remaining worker pool.

Resource limits are explicit:

| Resource | Limit |
| --- | --- |
| Concurrent decoder workers | 2 by default; 1–4 configurable |
| Decode queue | 16 files |
| Total tracked pending files, including queued/active | 256 |
| Compressed file data per read | 32 MiB |
| Decoded image area | 16,777,216 pixels |
| Image width or height | 8192 pixels |
| Completed-file metadata cache | 1024 entries |
| Content SHA-256 deduplication cache | 1024 entries |

The area limit accepts 3840×2160 but rejects 7680×4320. Oversized files and
image dimensions are rejected before full-image allocation. Decoder calls run
inside the fixed worker pool with no goroutine per event or per timeout.
Shutdown cancels pending work and joins workers; an already running image/QR
library call finishes before its worker exits. These are input/concurrency
bounds, not an interruptible per-image wall-clock deadline.

The receiver opens screenshots read-only. It does not move, delete, rename,
annotate, or rewrite them, and never exposes image bytes through HTTP. Duplicate
filesystem events are coalesced; repeated file metadata and identical SHA-256
contents do not produce another receipt while retained in the bounded caches.
Different JPG bytes containing the same test string are different captures.
State and deduplication are in memory and reset on service restart; durable
request deduplication is chunk 14.

Prefix recognition is case-sensitive: only `NEEDSIM:` belongs to this app.
The diagnostic receipt accepts only the exact test string above. Multipart
`NEEDSIM:FRAME:1:` data is routed to the bounded chunk 11 assembler. Other prefixed
versions/frame types are counted as unsupported; foreign QR strings, ordinary
screenshots, and corrupt data never become simulation requests. Multiple QR
symbols can be decoded from one image; finding the test string produces at most
one receipt for that image. Decoding uses the pinned pure-Go
[gozxing v0.1.1](https://github.com/makiuchi-d/gozxing/tree/v0.1.1) QR reader.
The service needs no ZBar executable, CGO, native QR DLL, Python, or Lua at runtime.

If the directory disappears or is replaced, the panel reports `unavailable`
and reattaches when it returns. Files created during the outage are not replayed;
recopy a missed capture after the panel says **Watching**. A full pending backlog
or native event overflow leaves a visible warning; capacity drops are counted.
New events continue processing after capacity returns. Recopy any missing test
captures. Warnings and the latest file failure remain available for diagnosis.
Native notifications require a supporting local filesystem; network shares and
some virtual mounts may not produce events. They have no polling fallback.

## HTTP status

`GET /api/v1/screenshots` returns a read-only status snapshot with the existing
loopback Host and same-origin protections. No new mutation route is added.

```json
{
  "state": "watching",
  "directory": "/games/WoW/_forever_/Screenshots",
  "workers": 2,
  "pending": 0,
  "active": 0,
  "processed": 1,
  "received": 1,
  "ignored": 0,
  "unsupported": 0,
  "duplicates": 0,
  "failed": 0,
  "dropped": 0,
  "latest": {
    "sequence": 1,
    "payload": "NEEDSIM:TEST:1:HELLO-WOW",
    "filename": "WoWScrnShot.jpg",
    "sha256": "<content SHA-256>",
    "received_at": "2026-10-30T12:00:00Z"
  }
}
```

Before a receipt, `latest` is `null`. Without a configured receiver, `state` is
`disabled`. `pending` includes settling, queued and active files; `active`
counts queued/running decoder work. `processed` counts completed image decodes,
including ignored/duplicate images; `failed` counts exhausted reads and rejected
limits. `error` describes an unavailable directory; `warning` describes event or
capacity loss; `last_failure` identifies the latest failed filename and reason.
Latest receipt order reflects completion at the receiver, not screenshot names
or client timestamps. Unknown frame data is not returned as an accepted payload.
The status also includes `transport` progress, missing frame indices and logical
request counters. `GET /api/v1/snapshots/latest` exposes only the latest fully
verified snapshot, including explicit unsupported outcomes; it never exposes
partial JSON or starts simulations. Details are in the [wire-format guide](../transport/README.md).

## Verification

```sh
go test ./...
go test -race ./...
go vet ./...
go build -o bin/needsim ./service/cmd/needsim
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o bin/needsim.exe ./service/cmd/needsim
```

Go tests use a committed full-screen synthetic JPG produced by the actual Lua
renderer, so decoder tests run without external interpreters. They cover real
filesystem events, stable reads, partial/corrupt/empty files, atomic rename and
replacement, symlinks, size/pixel limits, ignored/unsupported QR data, bounded
queues/caches/workers, cancellation, directory recovery, API origin protection,
and no simulation calls/jobs from screenshot reception.
Multiple-symbol images and replacement during decoding are also verified: an
unrelated QR cannot hide the test symbol, and an obsolete decode cannot publish
after the screenshot has changed. The existing real-worker comparison browser
smoke check also passes with the receiver panel present.

The optional browser smoke test starts an isolated compiled service with no
engine, writes partial/corrupt/valid images, checks exactly one dashboard receipt
and content deduplication, reloads, checks a 390px layout, and verifies the JPG
remains byte-for-byte unchanged. Install Playwright separately as in the
[dashboard guide](../dashboard/README.md), then run:

```sh
PLAYWRIGHT_MODULE="$PWD/.cache/dashboard-test/node_modules/playwright/index.mjs" \
  BROWSER_EXECUTABLE=/usr/bin/brave \
  node scripts/screenshots-smoke.mjs bin/needsim
```

Linux filesystem and headless browser tests pass with the synthetic JPG.
Windows cross-builds are build checks; native Windows filesystem/browser checks
remain pending. A real WoW JPG still requires chunk 09's
[live capture acceptance](../addon/QR.md#live-client-acceptance--pending). After
capturing it with the addon, retain the original JPG and verify exactly one
dashboard receipt, no job, no byte changes, and successful reception of the
next capture on both platforms. Synthetic fixtures do not certify client APIs,
in-game capture, or a full addon-to-service round trip.

The [license directory](licenses/) retains fsnotify, gozxing/ZXing and the new
Go support dependencies' license texts. Include these notices with distributed
service binaries. Source versions/checksums are pinned in `go.mod`/`go.sum`.
