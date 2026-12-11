<img src="assets/icon.svg" width="64" height="64" alt="">

# sim-addon

WoW Forever addon and local companion for comparing loot with a separate Sim button beside the normal roll choices.

The planned system opens a copyable character/item export when Sim is clicked.
Copy the selected text, paste it into the local dashboard, and select
**Import & simulate** to run WoWSims Forever locally on Linux or Windows.
The dashboard updates progress and results automatically.

Status: the whole copy/paste workflow, from a Sim click to a ranked result, runs locally on Linux against the real WoWSims Forever engine for every class: all damage specs and the
three tanks (Protection Warrior and Paladin, Feral Bear). Healers are not simulated, because upstream offers only a
gear planner for them. It has not been tried in the real Forever client (not released) or on native Windows. The [status table](docs/IMPLEMENTATION_CHUNKS.md#status-at-a-glance) says where every chunk stands.

See the [project plan](docs/PROJECT_PLAN.md) for scope, architecture, milestones, engine updates, and validation.

The [implementation chunks](docs/IMPLEMENTATION_CHUNKS.md) break that plan into focused tasks with dependencies and completion checks.

Releases reach friends as signed packages on [GitHub Releases](https://github.com/ullallulla/sim-addon/releases/latest) (see [docs/RELEASING.md](docs/RELEASING.md) and [docs/FRIENDS.md](docs/FRIENDS.md)). The
live-game and Windows checks are listed, not run, in [docs/LIVE_CHECKLIST.md](docs/LIVE_CHECKLIST.md), and what is left to do is in [docs/TODO_LATER.md](docs/TODO_LATER.md).
The [Retail UI test guide](addon/README.md#test-the-button-on-retail) includes a Mainline TOC and `/needsim testroll` preview; Retail simulations remain unsupported.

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
interval, and an `upgrade`, `downgrade`, `same` (within ±0.5%), or `inconclusive` outcome. Both native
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

Open that address in a browser and select **Import fixture & run** at the bottom of the page. The button shows on a build from
source (version `dev`), and on a release only when the page is opened with `?dev` (`http://127.0.0.1:7331/?dev`), so friends never
see it. This loads
the committed Fury chest comparison input and runs both variants through the
real worker. Queued, running, complete, and failed states update automatically
over a local server-sent event connection. Results show both items and DPS,
absolute/percentage difference, the uncertainty interval (runs paired iteration by iteration), iteration
count, completion time, engine revision, and saved artifact paths.

The page and fixture are embedded in the executable; no frontend build or
external assets are required. Reloading restores the latest job. Closing the
page leaves an accepted comparison running; stopping the service cancels it.
Jobs, their results and the pasted exports are kept in a database in the data
directory (`-data-dir`; by default `~/.local/share/needsim`, or
`%LocalAppData%\needsim` on Windows), so a restart keeps finished work and the
page lists recent comparisons. One comparison runs at a time and up to 8 more
wait behind it (`-queue-size`). One service owns a data directory at a time. See
the [dashboard guide](dashboard/README.md) for endpoints and browser verification.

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
receives HTTP 503 with a retry hint. These direct requests are not recorded; the
dashboard uses the separate, stored and queued job endpoints.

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

## Use it from another machine (home server)

The service listens on this machine only (loopback), by design: it has no login. To use a NeedSim running on a home
server from your main computer, forward its port over SSH. On your main computer run:

```sh
ssh -L 7331:127.0.0.1:7331 you@homeserver
```

Leave that running and open http://127.0.0.1:7331 in your browser on your main computer. It shows the server's
NeedSim; paste exports there as usual. Replace `you@homeserver` with your login and the server's name or IP address;
add `-N` to forward without opening a shell. On Windows 10 and later, `ssh` is built in to PowerShell.

To have the server start NeedSim at boot, run `needsim service unit` there (see [docs/RELEASING.md](docs/RELEASING.md)).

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
