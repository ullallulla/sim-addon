# Native worker v1

The worker wraps the verified, pinned WoWSims CLI. It accepts a native job through
`needsim simulate` or `POST /api/v1/simulate`; the HTTP service connects an
already built engine on startup. `GET /api/v1/worker` and `/healthz` expose its
version and readiness. See [build instructions](README.md) for engine setup.

## Input

[job-v1.schema.json](job-v1.schema.json) describes the envelope:

```json
{
  "worker_version": 1,
  "request_id": "warrior-fury-reference-v1",
  "engine_revision": "f2a4871c8ffdb57bd579915d3964863bfa970b15",
  "character_level": 60,
  "input": {}
}
```

`input` must contain a complete native `proto.RaidSimRequest`. The abbreviated
example above is not runnable. The actual reference is
[fixtures/warrior-fury.v1.json](fixtures/warrior-fury.v1.json), including the
upstream equipment, full APL, talents, consumables, and encounter. Its
[provenance](fixtures/warrior-fury.v1.provenance.json) records the pinned source
and fixture checksum. The source data is covered by [UPSTREAM_LICENSE](UPSTREAM_LICENSE).

The native job is distinct from the addon's [export contract](../protocol/README.md).
The [Warrior adapter](EXPORT.md) provides explicit manual conversion through
`needsim convert`. This endpoint handles one native
simulation; the separate [comparison contract](COMPARISON.md) defines chest item
replacements through `needsim compare` and `POST /api/v1/compare`.

The envelope uses case-sensitive fields, rejects unknown fields, duplicate JSON
keys, `null`, and trailing data, and has a 256 KiB UTF-8 limit. IDs have the same
1–128 character token restrictions as export request IDs. JSON nesting is bounded
by the shared transport decoder. Required worker settings are:

- Worker version 1, the pinned engine revision, and character level 60.
- One named DPS Warrior in one party, with a known race, explicit equipment,
  an explicit APL rotation, and Warrior class options in Battle or Berserker Stance.
- The talent string must identify exactly one verified specialization: a `dpsWarrior` job
  needs Bloodthirst (Fury) or Mortal Strike (Arms) and not both. A job with neither is
  refused with `unsupported_character`, as it would otherwise run a rotation built for
  talents it does not have. (Before Arms was verified such jobs were accepted.)
- Player and encounter `apiVersion` matching the pinned schema version, currently 2.
- One level-60–63 target and a fixed 1–600 second encounter.
- 3–100,000 iterations and an explicit nonzero signed 64-bit `randomSeed`.
- `isTest: true`, which fixes this engine's concurrent runner at three splits.
  Worker subprocesses also use `GOMAXPROCS=2`.
- Debug, debug-first-iteration, save-all-values and interactive options disabled.

Native input is checked against the embedded protobuf descriptor generated from
the exact engine commit. Unknown nested fields, types, unsupported enum names,
and duplicate protobuf field aliases are rejected before spawning a process.
Normal protobuf snake_case aliases are accepted and normalized. Object keys and
numeric JSON representations are normalized for a stable input checksum.

Native schema validation checks structure and the execution bounds above. Game
item effects and class mechanics are supplied by the pinned engine. The first
verified configuration is the committed Fury reference.

## Output

A successful result has `status: "complete"` and contains:

- Worker version, caller request ID and unique local run ID.
- Engine commit and executable SHA-256, plus character level.
- The normalized native input SHA-256.
- Player name, completed iterations, average DPS and fight-to-fight DPS standard
  deviation.
- Sampling uncertainty: standard error `stdev / sqrt(iterations)` and an
  approximate 95% normal interval `mean +/- 1.96 * standard_error`.
- Execution elapsed milliseconds and paths to the saved job, native request,
  native result and bounded process log.

The interval describes Monte Carlo sampling variation for the selected model
and settings. It is not an item-upgrade recommendation; comparing items is a
separate operation.

The worker requires explicit DPS metrics and all requested completed iterations.
It verifies the expected player, rejects non-finite values and errors inside the
native result, and accepts a legitimate explicit zero DPS result. A missing metric
cannot silently become zero.

Each call writes into a fresh `runs/run-*` directory in the data directory
(`-data-dir`, the same one the service keeps its database in; by default
`~/.local/share/needsim`, or `%LocalAppData%\needsim` on Windows). The newest 150
run directories and 50 comparison directories are retained (about 35 MB); older
ones are removed when the next job starts. Run folders that older builds left next
to the engine executables are deleted when a worker connects.
An old result cannot satisfy a new call. Input and logs use user-private file
permissions on systems supporting them. Logs are capped at 64 KiB plus a truncation
marker, and results are limited to 16 MiB. Completed calls also write `summary.json`.
Request IDs are labels, so repeated submissions run again with different run IDs.
Persistent history and deduplication are later chunks.

## Execution and errors

The native executable's cached manifest, binary checksum, data files, and version
command are checked before connection. The embedded descriptor must match that
revision. The service makes no build/download calls during worker startup.

Default simulation timeout is 30 seconds, configurable from 1ms to 1m. Timeouts,
caller cancellation and service shutdown terminate the subprocess and release
the worker. One job runs per worker instance; concurrent attempts receive a
`worker_busy` error and are not queued. Every run starts a new subprocess, so a
failed run does not poison a persistent native process.

Comparisons reserve the same worker for both variants and use one overall
deadline. Worker information includes `comparison_version: 1` and
`comparison_slots: ["chest"]`. Startup also loads and verifies the pinned item
database used to validate these replacements.

CLI errors use the existing `{"error":{"code":...,"message":...}}` envelope on
stderr and exit 1. Usage errors exit 2. The HTTP API maps errors as follows:

- HTTP 400: malformed JSON; 413: oversized body; 415: wrong content type.
- HTTP 422: unsupported worker version, revision/level mismatch or invalid native
  input (`invalid_native_input`).
- HTTP 503: unavailable engine or `worker_busy`; busy responses have `Retry-After: 1`.
- HTTP 504: `simulation_timeout`; 408: `simulation_canceled`.
- HTTP 502: native process failure or invalid/incomplete native result.
- HTTP 500: local filesystem/output failures.

The service's request context reaches the worker. Disconnecting a client or
stopping the service cancels active work. Missing or corrupt engine artifacts
leave health and export validation available with simulations marked unavailable;
`worker_error` explains the connection failure. Start with `serve -no-engine`
when only export validation is wanted.

## Regenerating the schema

From the project root, after the pinned engine source is cached:

```sh
go run ./scripts/worker-schema
```

This checks the cached source revision and tracked-file cleanliness, runs
`protoc --include_imports` for the API and UI/database schemas, and writes
`schema/forever.pb`, its source/checksum
manifest, and the upstream license. `-cache-dir` and `-out` select other locations.
The checked-in descriptor lets the compiled service validate jobs without
requiring Go, Git or `protoc` at runtime. Keep the engine pin, descriptor and
reference fixture coordinated when changing the integration.

## Verification for chunk 03

Verified a real CLI worker run, HTTP readiness and simulation, agreement with
the equivalent direct upstream CLI request within sampling uncertainty, strict
unknown-field rejection, a real process deadline, and graceful service shutdown.
Unit tests cover failed/partial/missing process results, timeouts, cancellation,
busy-worker recovery and bounded logs. Race tests, a short worker-input fuzz run,
`go vet`, and the Windows cross-build pass. Native Windows execution remains
unverified; run the same committed job through the CLI and service on Windows.
