<img src="assets/icon.svg" width="64" height="64" alt="">

# sim-addon

WoW Forever addon and local companion for comparing loot with a separate Sim button beside the normal roll choices.

The planned system opens a copyable character/item export when Sim is clicked.
Copy the selected text, paste it into the local dashboard, and select
**Import & simulate** to run WoWSims Forever locally on Linux or Windows.
The dashboard updates progress and results automatically.

Specification revised 2026-10-30: copy/paste replaces QR screenshots; the QR
prototype was removed on 2026-11-01 (last present in commit `f79ae93`). The
copy/paste workflow is implemented locally end to end: the addon opens a copy window
on a Sim click (chunk 09), the dashboard validates the pasted export (chunk 10) and
imports it through `POST /api/v1/imports` with in-memory deduplication (chunk 11),
**Import & simulate** runs a real comparison with live progress (chunk 12), and chunk 13
(partly done) compares chest armor, rings, trinkets and one-handed or, on Arms builds, two-handed weapons in every legal slot,
labeling results whose item effects the engine does not simulate.
It has not been tried in the real Forever client, which is not released yet.

See the [project plan](docs/PROJECT_PLAN.md) for scope, architecture, milestones, engine updates, and validation.

The [implementation chunks](docs/IMPLEMENTATION_CHUNKS.md) break that plan into focused tasks with dependencies and completion checks.

Status: chunks 01–05 implemented. The service validates addon exports, runs
native Warrior jobs, and compares chest, ring, trinket and one-handed weapon
candidates through a verified WoWSims Forever worker. A local dashboard imports the saved comparison fixture
and shows live progress, DPS, differences, sampling uncertainty, and engine
revision. Chunk 06's [manual addon exporter](addon/README.md) is implemented
locally; live Forever validation remains pending. Chunk 07 adds numeric Warrior
inputs and a [strict export adapter](worker/EXPORT.md), verified against the real
Linux engine using saved fixtures. Unsupported Legacy effects remain explicit.
Chunk 08 adds a [Sim loot button](addon/ROLLS.md), cached roll links, and
immutable requests captured on Sim clicks. Need, Greed and Pass never start sims.
The button layout still requires live Forever validation. The former QR screenshot
chunks 09–11 were removed; revised chunks 09–12 implement copy/paste instead (09–12 are done locally, 13 partly). Releases reach friends through signed packages in a private GitHub repository (see
[docs/RELEASING.md](docs/RELEASING.md) and [docs/FRIENDS.md](docs/FRIENDS.md)); the live-game and Windows checks
are listed, not run, in [docs/LIVE_CHECKLIST.md](docs/LIVE_CHECKLIST.md). Chunks 21 and 22 (every class and spec) are partly done: the addon collects talents,
professions and weapon skills for all nine classes (live client unverified), and a spec
registry with generated talent and equip-rule data covers all nine, with Warrior Fury and
Arms, Rogue (assassination, combat, subtlety) and Hunter (five upstream APLs) verified (chunk 23).
The [Retail UI test guide](addon/README.md#test-the-button-on-retail) includes a
Mainline TOC and `/needsim testroll` preview; Retail simulations remain unsupported.

## Build and check the engine

With Go, Git, and `protoc` installed, run from the repository root:

```sh
go run ./service/cmd/needsim engine build
go run ./service/cmd/needsim engine smoke
```

The first command downloads/builds the pinned official WoWSims Forever engine.
The second runs a real level-60 Fury reference simulation and prints its result
summary. Source, tools, and artifacts stay in the ignored `.cache/engines/`
directory. The first build requires network access.

See the [engine build guide](worker/README.md) for the pin, dependencies, Windows
builds, generated request/results, and verification procedure. The native engine
comes from [WoWSims Forever](https://github.com/wowsims/forever).

## Run a simulation

After building the engine, run the committed upstream-based Fury job:

```sh
go run ./service/cmd/needsim simulate worker/fixtures/warrior-fury.v1.json
```

This runs the worker directly and prints a structured result. It accepts `-` to
read a job from stdin. Optional flags before the file path include `-timeout 30s`
and `-engine-cache .cache/engines`. See the [worker contract](worker/CONTRACT.md)
for the job format, supported settings, uncertainty, and error handling.

## Compare chest armor

After building the engine, run the genuine Warrior chest fixture:

```sh
go run ./service/cmd/needsim compare worker/fixtures/warrior-chest.v1.json
```

This compares Dark Iron Plate with Enchanted Thorium Breastplate using identical
settings and 1,000 iterations per variant. The candidate is unenchanted. JSON
output includes both results, absolute/percentage DPS difference, an uncertainty
interval, and an `upgrade`, `downgrade`, or `inconclusive` outcome. Both native
inputs and results are saved for reproduction.

Use `-timeout 30s` before the file path to set one deadline for the entire
comparison. See the [comparison contract](worker/COMPARISON.md) for scope,
candidate rules, uncertainty, and the versioned request format.

## Run the service

Requires Go 1.25 or newer. Go downloads the pinned protobuf runtime dependency
when needed; the compiled service runs locally without dependency downloads.

From the repository root:

```sh
go run ./service/cmd/needsim serve
```

The service listens on `http://127.0.0.1:7331`. Stop it with Ctrl+C. To choose a
different local port, add `-listen 127.0.0.1:7332`. Only literal loopback listen
addresses are accepted; `[::1]:7331` is also supported.

Open that address in a browser and select **Import fixture & run**. This loads
the committed Fury chest comparison input and runs both variants through the
real worker. Queued, running, complete, and failed states update automatically
over a local server-sent event connection. Results show both items and DPS,
absolute/percentage difference, the conservative uncertainty interval, iteration
count, completion time, engine revision, and saved artifact paths.

The page and fixture are embedded in the executable; no frontend build or
external assets are required. Reloading restores the latest job. Closing the
page leaves an accepted comparison running; stopping the service cancels it.
Only the latest dashboard job is kept in memory, with one active comparison and
no waiting backlog. Restarting clears that job; the worker's saved artifacts
remain on disk. Settings and historical browsing are later chunks. See the
[dashboard guide](dashboard/README.md) for endpoints and browser verification.

Startup verifies and connects the cached native engine. Restart any existing
service process to load the dashboard and worker support. If the engine is
missing or invalid, the dashboard explains why its import button is disabled,
while export validation remains available. `serve -no-engine` explicitly starts
without a worker. Use
`-engine-cache <directory>` for another cache, and `-simulation-timeout 30s` to
set the worker deadline (between 1ms and 1m). Startup does not build an engine.

Check health:

```sh
curl http://127.0.0.1:7331/healthz
```

With the verified engine connected, health reports `simulation_available: true`
and includes the worker version, engine revision/checksum, target and execution
limits. `GET /api/v1/worker` returns that information directly.

Run the same genuine reference job through the service:

```sh
curl -H 'Content-Type: application/json' \
  --data-binary @worker/fixtures/warrior-fury.v1.json \
  http://127.0.0.1:7331/api/v1/simulate
```

Simulation requests wait for one result. There is one active job per service
instance; a comparison holds that worker for both variants. Another request
receives HTTP 503 with a retry hint. Persistent jobs are a later chunk; the
dashboard uses a separate asynchronous job endpoint.

Run a comparison through the service (restart an older service first):

```sh
curl -H 'Content-Type: application/json' \
  --data-binary @worker/fixtures/warrior-chest.v1.json \
  http://127.0.0.1:7331/api/v1/compare
```

Import a complete addon export as a comparison job (the reference export is a
genuine supported one; both settings are required):

```sh
curl -H 'Content-Type: application/json' \
  --data-binary @fixtures/warrior-export.v1.json \
  'http://127.0.0.1:7331/api/v1/imports?rotation=fury&preset=fury-reference-v1'
curl http://127.0.0.1:7331/api/v1/comparison-jobs/latest
```

The second command shows the job's progress and, when complete, its result.
Sending the same export again returns the same job. See the
[import API](dashboard/README.md#import-api) for outcomes and limits.

Validate the synthetic Warrior fixture without running a server:

```sh
go run ./service/cmd/needsim validate fixtures/warrior-request.v1.json
```

The command accepts `-` instead of a file path to read JSON from standard input.
Validation success is JSON on stdout with exit code 0. Invalid exports or file
errors produce structured JSON on stderr with exit code 1; command usage errors
exit with code 2.

Or validate through HTTP:

```sh
curl -H 'Content-Type: application/json' \
  --data-binary @fixtures/warrior-request.v1.json \
  http://127.0.0.1:7331/api/v1/validate
```

On Windows PowerShell, use `curl.exe` for these curl examples. Addon export
validation returns `simulation_available: false`: validation does not queue a
simulation. The simulation endpoint accepts the separate native worker job.
Convert a supported saved export explicitly, then run its baseline:

```sh
go run ./service/cmd/needsim convert -rotation fury -preset fury-reference-v1 \
  fixtures/warrior-export.v1.json > /tmp/needsim-warrior-job.json
go run ./service/cmd/needsim simulate /tmp/needsim-warrior-job.json
```

Use `unbuffed-v1` for the same encounter without reference consumables. Read the
[adapter guide](worker/EXPORT.md) for assumptions, strict support limits, and the
pending live-client checks. The original `fixtures/warrior-request.v1.json` is a
transport-only synthetic fixture and cannot be converted to a real simulation.

The API returns JSON with HTTP 400 for malformed JSON, 413 for an oversized
request, 415 for a missing/wrong content type, and 422 for an invalid or incomplete
export or unsupported protocol version. It accepts browser requests only from its
own origin and does not enable cross-origin access.

See the [export contract](protocol/README.md) for the schema, required fields,
equipment states, and error responses. See [fixture notes](fixtures/README.md)
before treating sample data as a simulation input.

## Build and test

For addon fixture checks, run `lua5.1 addon/tests/run.lua` or
`luajit addon/tests/run.lua`. See the [addon guide](addon/README.md) for
installation, manual exports, and the pending live-client checklist.

```sh
go test ./...
go vet ./...
go build -o bin/needsim ./service/cmd/needsim
```

On Windows, use `go build -o bin/needsim.exe ./service/cmd/needsim`. To cross-build
the Windows executable from Linux:

```sh
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o bin/needsim.exe ./service/cmd/needsim
```

The Windows build check does not replace testing the application on Windows.
