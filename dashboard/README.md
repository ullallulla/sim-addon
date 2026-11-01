# Minimal local dashboard

Build the pinned engine once, start the service, and open the printed loopback
address (default `http://127.0.0.1:7331`):

```sh
go run ./service/cmd/needsim engine build
go run ./service/cmd/needsim serve
```

Select **Import fixture & run**. The service imports the exact saved
[`warrior-chest.v1.json`](../worker/fixtures/warrior-chest.v1.json) input, not
precomputed results. It compares Dark Iron Plate with unenchanted Enchanted
Thorium Breastplate using the pinned native WoWSims Forever worker. Both variants
use 1,000 iterations, the same seed, talents, rotation, encounter, and buffs.
The fixture is an Orc level-60 Fury reference with a 60-second encounter against
one level-63 target. It is development input, not a live character export.

The page shows queued, running, complete, and failed states automatically.
Completed results include item names, both average DPS values, a common-scale
bar comparison, absolute/percentage difference, the conservative approximate
95% difference interval, outcome, iteration count, completion time, engine
revision, and reproduction paths. A difference whose interval includes zero is
labeled inconclusive. A worker error never displays partial DPS as a completed
comparison. Missing workers disable import and explain how to build the engine.

HTML, CSS, JavaScript, and the fixture are embedded in the Go executable. There
is no frontend build step, CDN, or runtime browser dependency. The compiled
service can run outside the repository when given its engine cache path.

## Job lifetime and progress

Only the latest dashboard job is retained in memory. A second import while it
is queued/running receives `worker_busy` (HTTP 503 with `Retry-After: 1`); there is
no waiting backlog. The worker also excludes simultaneous calls from the
existing synchronous simulation/comparison endpoints. If a synchronous caller
already owns the worker, the dashboard job fails with the worker's busy error.

Reloading restores the latest job. Closing the page or losing its progress
connection does not cancel an accepted job. The service's shutdown context and
the worker's configured total deadline still cancel real processes. Failed and
completed jobs can be replaced by another import. Each import creates a unique
job ID even though the saved fixture has a fixed request ID.

Restarting clears the in-memory job. The worker continues to retain inputs and
results in its artifact directories. Settings, persistent history, durable
deduplication, and a general queue remain later chunks.

## HTTP endpoints

| Method and path | Behavior |
| --- | --- |
| `GET /` | Embedded dashboard. |
| `GET /api/v1/fixtures/warrior-chest` | Exact committed development comparison input. |
| `POST /api/v1/comparison-jobs` | Validate a native comparison envelope; return HTTP 202 with a `queued` job and a progress `Location`. Requires `application/json`. |
| `GET /api/v1/comparison-jobs/latest` | `{ "job": null }` before submission; otherwise the latest job snapshot. |
| `GET /api/v1/comparison-jobs/{id}/events` | Server-sent `job` events with JSON snapshots and sequence IDs 1–3. |

Each job has `id`, `request_id`, `state`, `sequence`, and `queued_at`. Running
adds `started_at`; a terminal snapshot adds `completed_at` and either `result`
(the complete [comparison result](../worker/COMPARISON.md)) or a structured
`error`. Progress reports whole-comparison states, not per-iteration percentages.

The event stream replays queued, running, and terminal snapshots to a new
subscriber, so fast workers cannot lose a state before the browser connects.
Reconnections use `Last-Event-ID` to receive only later sequences. Streams close
after the terminal state and send keepalive comments while idle. Slow or absent
subscribers do not block job updates. Unknown/replaced job IDs return HTTP 404.

All endpoints retain the local Host and exact Origin checks. Browser fetch
metadata marked `cross-site` or `same-site` is rejected, including when Origin is
absent. Mutation requests require JSON, preventing ordinary cross-origin form
submissions. No CORS access is enabled. A content security policy restricts
assets and connections to the local service and prevents framing. CLI clients
without browser Origin/fetch metadata remain supported. The CLI accepts only
literal loopback listen addresses, including IPv6 loopback.

## Import from WoW (paste and validate)

The **Import from WoW** panel at the top of the page takes the text copied from the
addon's export window. Paste with Ctrl+V, or use **Paste from clipboard** where the
browser allows it (loopback HTTP counts as a secure context). If clipboard access is
unavailable or denied the button says so and the field still works with Ctrl+V.

The pasted text is sent unchanged to the validation-only `POST /api/v1/validate`
shortly after each edit and on Ctrl+Enter; it is never trimmed, re-serialized or
length-limited by the field. Surrounding whitespace is accepted. The browser checks
the 256 KiB limit in bytes first and does not upload an oversized paste. A valid
export shows the candidate, character, capture time, request and session IDs, and
the reminder that engine support is checked later. Truncated, malformed,
multi-document, incomplete (with the missing/unsupported reasons), Retail, and
unsupported-version exports show readable errors; the pasted text is always kept.
Validation works with `serve -no-engine`.

**Import & simulate** is disabled and says why: the import service is chunk 11, so
nothing is simulated yet. Ctrl+Enter only validates. The optional
[import smoke script](../scripts/import-smoke.mjs) drives the panel in a real
browser against `serve -no-engine` (same Playwright setup as below):

```sh
PLAYWRIGHT_MODULE="$PWD/.cache/dashboard-test/node_modules/playwright/index.mjs" \
  node scripts/import-smoke.mjs http://127.0.0.1:7331
```

## Verification for chunk 05

```sh
go test ./...
go test -race ./...
go vet ./...
go build -o bin/needsim ./service/cmd/needsim
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o bin/needsim.exe ./service/cmd/needsim
```

HTTP tests exercise event ordering/replay, terminal snapshots, concurrency,
disconnects, shutdown cancellation, invalid/oversized requests, wrong methods,
missing workers, process errors, timeouts, partial results, and unexpected
origins/hosts/fetch metadata.

The optional [browser smoke script](../scripts/dashboard-smoke.mjs) needs Node
and Playwright installed separately. It connects to an already running service
with a real worker; the runtime service needs neither dependency. For an
isolated test dependency installation from the repository root:

```sh
npm install --prefix .cache/dashboard-test --no-save playwright@1.60.0
.cache/dashboard-test/node_modules/.bin/playwright install chromium
PLAYWRIGHT_MODULE="$PWD/.cache/dashboard-test/node_modules/playwright/index.mjs" \
  node scripts/dashboard-smoke.mjs http://127.0.0.1:7331
```

Set `BROWSER_EXECUTABLE` to use an existing Chromium-compatible browser instead
of downloading Chromium. `PLAYWRIGHT_MODULE` also accepts the absolute path of
an existing `playwright-core/index.js` installation.

The browser check clicks import, observes actual queued/running/complete SSE
events, checks displayed DPS against the real worker result, restores completion
after reload, checks a 390px viewport, and verifies a real invalid-item failure
shows an error without results. It leaves that deliberate failed job as the
latest snapshot; import again to rerun the genuine fixture.

Verified on Linux with headless Chromium-compatible Brave through Playwright 1.60.0:
baseline **286.2558946118628 DPS**, candidate **289.70224901915753 DPS**, difference
**+3.4463544072947343 DPS (+1.2039418129599324%)**, conservative approximate 95%
interval **[-1.1651101018939318, 8.0578189164834] DPS**, outcome **inconclusive**.
Engine revision: `f2a4871c8ffdb57bd579915d3964863bfa970b15`.
These are recorded verification results; the dashboard computes fresh results
for every import. Also verified the compiled service from outside the repository,
including the missing-worker explanation and disabled import in `-no-engine`
mode. Native Windows/browser execution remains unverified.
