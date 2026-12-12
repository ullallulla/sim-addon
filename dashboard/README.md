# Minimal local dashboard

Open the service URL with `/?preview` for the alternative layout. The preview
uses the same simulator, queue, browser settings, and saved history as `/` on
that service. To try it with an isolated history on Windows, run the following
from the repository root with the engine built and open
[the preview](http://127.0.0.1:17333/?preview).

```powershell
go run ./service/cmd/needsim serve -listen 127.0.0.1:17333 -data-dir "$PWD\.cache\live-preview-17333" -no-update-check
```

Build the pinned engine once, start the service, and open the printed loopback
address (default `http://127.0.0.1:7331`):

```sh
go run ./service/cmd/needsim engine build
go run ./service/cmd/needsim serve
```

Select **Import fixture & run** at the bottom of the page. That development panel shows on a build from source (version `dev`); a
release hides it unless the page is opened with `?dev`. The Fight and buffs options show only those that apply to the selected
rotation (Hunter ammunition, the Enhancement imbue, the Feral switches), and a hidden option is left out of the request; the
browser still remembers it for when that rotation is chosen again. The service imports the exact saved
[`warrior-chest.v1.json`](../worker/fixtures/warrior-chest.v1.json) input, not
precomputed results. It compares Dark Iron Plate with unenchanted Enchanted
Thorium Breastplate using the pinned native WoWSims Forever worker. Both variants
use 1,000 iterations, the same seed, talents, rotation, encounter, and buffs.
The fixture is an Orc level-60 Fury reference with a 60-second encounter against
one level-63 target. It is development input, not a live character export.

The page shows queued, running, complete, and failed states automatically.
Completed results include item names, both average DPS values, a common-scale
bar comparison, absolute/percentage difference, the approximate 95% difference
interval (paired iteration by iteration, or the conservative bound for older
results), outcome, iteration count, completion time, engine revision, and
reproduction paths. A difference within ±0.5% is labeled practically the same, and
one whose interval includes zero inconclusive. A worker error never displays partial DPS as a completed
comparison. Missing workers disable import and explain how to build the engine.

HTML, CSS, JavaScript, and the fixture are embedded in the Go executable. There
is no frontend build step, CDN, or runtime browser dependency. The compiled
service can run outside the repository when given its engine cache path.

## Job lifetime and progress

Jobs are stored in a database and wait in a bounded queue behind the running one;
both are described under *durable deduplication* and *Queue and cancellation* below.
The worker runs one native comparison at a time, shared with the synchronous
simulation/comparison endpoints: a queued job waits while a direct request holds
the worker.

Reloading restores the latest job. Closing the page or losing its progress
connection does not cancel an accepted job. The service's shutdown context, a
cancel request and the worker's configured total deadline still stop real
processes. Each import creates a unique job ID even though the saved fixture has a
fixed request ID.

## HTTP endpoints

| Method and path | Behavior |
| --- | --- |
| `GET /` | Embedded dashboard. |
| `GET /api/v1/fixtures/warrior-chest` | Exact committed development comparison input. |
| `POST /api/v1/comparison-jobs` | Validate a native comparison envelope; return HTTP 202 with a `queued` job and a progress `Location`. Requires `application/json`. |
| `GET /api/v1/rotations` | The dashboard's rotation menu, built from the spec registry: `groups`, each with a `label` and `rotations` (`name`, `label`, `class`, `tank`, and `presets` with `name`, `label`, `consumables` and `needs_engineering`). Needs no engine. |
| `POST /api/v1/rotations` | The rotations an addon export's class and talents point to: `class`, `tree_points` (points per talent tree), `rotations` (simulatable, usual choice first) and `by_talents` (false when no single tree dominates, so the whole class is listed). Needs no engine and records nothing; refusals are those of `/api/v1/validate`. |
| `POST /api/v1/imports?rotation=…&preset=…` | Import one complete addon export (the raw v1 JSON body, up to 256 KiB) as a comparison job; see [Import API](#import-api). |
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

## Import API

`POST /api/v1/imports?rotation=<apl>&preset=<rotation>-reference-v1|unbuffed-v1[&options=<json>]` takes the
export text unchanged (`application/json`) and, unlike `/api/v1/validate`, queues a
real comparison. The rotation is the upstream APL to run (`fury`, `arms`, `assassination`, `combat`, `subtlety`,
`default`, `clean_weave`, `melee`, `turret`, `turret_hawk`; Rogue has no unbuffed preset). Rotation and preset are required and explicit.
The optional `options` parameter holds the fight and buff choices as JSON (`duration_seconds`, `iterations`, `ammo`, and the
`raid_buffs`, `party_buffs`, `individual_buffs` and `debuffs` lists); the names offered come from `GET /api/v1/run-options`, which lists the
engine's own switches. The options may be up to 64 KiB of JSON (`max_options_bytes` in `GET /api/v1/run-options`), enough
for ten of the largest preset targets; larger ones are a `414` `options_too_large`, which the page checks before sending.
Unknown or repeated query parameters are a 400. Everything that can reject an export (protocol, completeness,
adapter support, chest candidate rules, catalog checks) runs **before** anything is
queued or recorded, so a refusal can simply be retried.

| Outcome | Status | Notes |
| --- | --- | --- |
| New job | `202` | `{ "job", "duplicate": false }` plus a progress `Location`. |
| Same session and request ID, same export and settings | `200` | `{ "job", "duplicate": true }`: the existing job in whatever state it is in, with its result when finished. `Location` only while it is running. Reformatting (whitespace, CRLF) does not change identity. |
| Same IDs and export, other settings (rotation, preset or options) | `202` | A new job beside the earlier one, which stays as it was: this is how the History's **Load** runs an export again. |
| Same IDs, different export | `409` `import_conflict` | The original is untouched; click Sim again in WoW for a new request. |
| Malformed, truncated, two documents / oversized / wrong media type | `400` / `413` / `415` | |
| Incomplete, unsupported version, unsupported input | `422` | e.g. `incomplete_snapshot`, `unsupported_candidate` (not a chest), `unsupported_export`. |
| No engine, or the queue behind the running comparison is full | `503` | `worker_unavailable`, or `worker_busy` with `Retry-After`; nothing is recorded. |

A job created this way carries an `import` object: session, request and character
IDs, `captured_at`, candidate item, rotation, preset, a SHA-256 `fingerprint`,
adapter version, and the engine revision and checksum that ran it (the export itself
is not repeated in events). Identity is session ID + request ID + fingerprint (the export with its
settings); one session and request ID belong to one export, whose content digest is stored with
each import, so the same export with other settings is a new job and another export is a conflict.
Duplicates are answered before the busy rule, so resubmitting the running export returns that job.

Deduplication is durable (chunk 14). Jobs, import identities, the pasted export and the
prepared comparison are kept in a SQLite database in the data directory (`-data-dir`,
default the user's application-data folder: `~/.local/share/needsim`, or
`%LocalAppData%\needsim` on Windows). One service owns a directory at a time, through an operating-system lock
on its `.lock` file that is released when the service exits, even by a crash. The newest 50 finished jobs are retained, which matches
the worker's 50 retained comparison folders (kept in the same data directory), and a queued or running job is never pruned.
Restarting the service does not rerun a completed request: pasting the same export with the same
settings returns the stored job and result, and different content under the same identity is a
conflict. The database has a schema version: version 2 (the import identity above) migrates a
version 1 directory in place on first start, and a newer version than the build knows is refused.

`GET /api/v1/comparison-jobs/{id}/export` returns an imported comparison's stored export (the
canonical JSON the service kept, which imports as the same export) with its rotation, preset,
options, candidate name and queue time. A fixture run has no export (`404` `export_not_kept`), and
a pruned comparison is gone (`404` `job_not_found`). History entries carry `loadable` for the
imported ones, and their run `options`, so a row describes its setup in the same words as the result
("Mage: frost", then "90 s fight, 300 iterations; no consumables").

*Queue and cancellation (chunk 15).* Comparisons wait in a bounded FIFO queue (`-queue-size`,
default 8) behind the one that is running; the worker still runs exactly one native comparison at a
time, and a direct `/api/v1/compare` or `/simulate` request that holds the worker makes a queued job
wait for it. A submission past the limit is refused with 503 `worker_busy` and a `Retry-After`, and
is not recorded, so it can be sent again. `POST /api/v1/comparison-jobs/{id}/cancel` cancels a
waiting job (it never runs) or a running one (its native process is killed); a finished or unknown
job answers 409 or 404. Both end as `simulation_canceled`, so re-importing the same export runs it
again. A worker crash or timeout releases the queue like any other ending. `-threads` (default 2)
limits the CPU threads one native simulation may use. At shutdown the jobs still waiting are
recorded as canceled before the database closes. The page follows one job at a time and offers a
Cancel button for it; the queue is also what lets several clients or rapid pastes share the worker.
Importing while a comparison runs queues the new one, and the page follows it and says how many are
ahead. A comparison that finishes while the page shows another is listed under the progress with an
Open button, and *Show the comparison in progress* returns to one still waiting or running. Earlier
comparisons can be opened from the history at any time.

*First run.* With no comparison yet, the comparison panel says what will appear there and offers
**Try an example**: `GET /api/v1/example-export` returns the reference Fury Warrior export
(`fixtures/warrior-export.v1.json`, embedded), which the page puts in the box like a paste. Its
comparisons carry `import.example` (and `example` in the History), and the page labels them
"example character, not yours" in the comparison title and the History. `GET /guide` shows
`docs/FRIENDS.md`, the quick start that ships in the release zip, as a page in the dashboard's style;
the import panel and the footer link to it.

*Load (run an earlier comparison again).* Each imported History row also has **Load**, which puts
that comparison's export back in the paste box and its rotation, consumables, fight length,
iterations, buffs, class options and encounter back in the controls, with a note naming the item
and time. Change any setting and press Import & simulate: other settings run as a new comparison,
unchanged ones show the earlier comparison again. If the box holds a pasted export that was not
imported, Load first asks whether to replace it. A rotation the menu no longer offers (renamed by an
engine update) is chosen from the export instead, and the note says so; a comparison that is no
longer kept says so and leaves the box as it was.

*Failure policy.* A failed job is returned like any other, except when the service itself
caused the failure. At startup any job still recorded as queued or running is marked failed
with the code `interrupted` (nothing is rerun automatically), and a re-import of the **same**
export after `interrupted` or `simulation_canceled` starts a new attempt under the same
identity. Engine errors and timeouts are not retried, since the same input would fail again.
Finished jobs can be replayed from history: their event stream sends the final event and
closes. `/comparison-jobs/latest` returns the most recently queued job.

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

## Import & simulate

**Import & simulate** (or Ctrl+Enter in the field) posts the field's text, unchanged,
to `POST /api/v1/imports?rotation=fury&preset=…`; the checking above only previews
it. The button is enabled when the worker is ready and the current text has been
accepted as a valid export (a comparison already running does not block it: the new one queues); otherwise it stays disabled
and the note beneath it says why. Ctrl+Enter may submit text that has not been
previewed yet, because the service validates it anyway. Nothing ever edits or clears
the field, so a pasted draft survives every outcome.

The **rotation** (the upstream APL that runs) is selected from the pasted export: the service reads
its class and the talent tree most points went into (`POST /api/v1/rotations`), and a note under the
menu says what was chosen and what else fits. A rotation picked by hand is remembered for that class and
preferred whenever it fits a later export; one that already fits is never changed. Options that apply to one class (a
Hunter's ammunition, the Enhancement imbue, the Feral switches) sit right under the rotation and show only for it.

Under **Fights, buffs & debuffs**, pick **Raid** for three minutes with full raid buffs and debuffs
or **Unbuffed** for one minute without buffs or debuffs. Choose **Edit** to match your dungeon group's
buffs, change the fight length or iterations, or adjust the encounter.
Hover over an icon or tab to a choice to see the spell or item tooltip.

**Consumables** offers the rotation's **Reference** set or **None**. Select **Edit** to open the drawer
and search by item or slot. Radio buttons select one item per slot and checkboxes allow multiple items.
By default the drawer shows reference items and your current selections. **Show all consumables for this class**
expands the list to the simulator's full catalog for that class, including profession requirements.
Editing the list sends your choices as the `consumables` run option. The service checks
each item against the database and the character (slot, class, profession) and refuses with the item named. A result with chosen
consumables says they are not checked against upstream's recorded results. The rotation and presets come from the service
(`GET /api/v1/rotations`), so they always match what an import accepts; the preset is remembered as a kind, reference or unbuffed,
across rotations. Left empty, a run uses
the preset's 60-second fight with no buffs. The choices are remembered in the browser, kept with the job, and shown with its result. Importing the same request again with
other settings or options runs it as a new comparison (see Load above). A damage result shows, for each slot the item fits
(named when there are several), the current gear DPS with the item it replaces, the DPS with the item, and the difference with
its verdict and 95% interval; the difference is green when positive and red when negative, and keeps its sign. Below them every
run's DPS is a bar on one scale from zero. A tank result keeps its table, since each row also carries threat and damage taken.
**Where the difference comes from** then sets the current gear against the item in a chosen slot ability by ability, and the
notes list what the run assumed.

The **Latest comparison** panel shows what happens next, with import wording for jobs
created from an export: *waiting for an export* (nothing yet), *queued*, *running*,
*complete* (badged *Same* when every placement is practically the same, *Inconclusive* when every interval includes zero), *failed*, and
*canceled* (the service stopped or the time limit passed). An export the service
refuses is shown above as *not supported yet* (or *incomplete; copy it again*) and
never becomes a job. Importing an export that was already imported links to the
existing comparison instead of starting another (a finished one is shown from the
response); a network failure says the import may have been accepted, and repeating it
is safe. The reproduction details list the session, character, capture time,
settings, export fingerprint and engine checksum. Reloading restores the latest job.

Optional browser checks (Node and Playwright installed separately, as below) drive
the real page:

```sh
# panel only, no engine needed: serve -no-engine
PLAYWRIGHT_MODULE="$PWD/.cache/dashboard-test/node_modules/playwright/index.mjs" \
  node scripts/import-smoke.mjs http://127.0.0.1:7331
# whole workflow against a FRESH `serve` with a built engine and an EMPTY data directory
# (the page restores the latest stored job, so a used directory changes what is asserted):
#   go run ./service/cmd/needsim serve -data-dir "$(mktemp -d)"
PLAYWRIGHT_MODULE="$PWD/.cache/dashboard-test/node_modules/playwright/index.mjs" \
  node scripts/workflow-smoke.mjs http://127.0.0.1:7331
```

`workflow-smoke.mjs` pastes an export, imports it, checks the real result, duplicates,
conflicts, refusals, reload and the 390px layout, and uses synthetic responses for
states the engine cannot produce on demand (canceled, failed, busy, network loss).
Set `EXPORT_FILE` to use another export, for example the real addon output from
`lua5.1 addon/tests/run.lua --reference-roll`.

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
with a real worker, started fresh (a leftover finished job fails its first
assertion); the runtime service needs neither dependency. For an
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
