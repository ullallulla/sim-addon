# Local WoWSims Forever engine

This step builds the native [WoWSims Forever](https://github.com/wowsims/forever)
command-line engine and runs a real Warrior reference simulation. The service
now connects that engine through the [native worker contract](CONTRACT.md).
The [Warrior adapter](EXPORT.md) maps the supported addon-export subset into
native baseline jobs with explicit rotation and simulation preset choices.

## Quick start

From the project root, on Linux or Windows:

```sh
go run ./service/cmd/needsim engine build
go run ./service/cmd/needsim engine smoke
```

Both commands print a JSON result on stdout. Build progress, subprocess output,
and errors go to stderr. Failed engine operations include a structured
`engine_error` after their progress logs. A successful build prints an artifact manifest;
a successful smoke run prints `status: "ok"`, iterations, DPS and standard
deviation, and paths to its native request, raw result, and log files.

`engine build` also records which item effects the pinned engine simulates, by running
a generated test over the CLI's own `sim.RegisterAll` path and saving `registered_effects.txt` next to the source
(it needs the Go toolchain and the cached source, and also runs when the engine is already
built). If that step fails the build still succeeds and effect support is reported as
`unknown`.

The default target is the host OS/architecture. Supported targets in this step
are `linux/amd64` and `windows/amd64`. A Linux host can cross-build Windows:

```sh
go run ./service/cmd/needsim engine build -target windows/amd64
```

A smoke run executes a native binary, so run the Windows smoke command on
Windows. On either platform, `-cache-dir <directory>` selects a cache location
and `-timeout 15m` sets the operation deadline. Keep the same cache setting for
build and smoke commands. Network access is needed for the first source/tool/
module downloads; a verified cached build and smoke run work offline.

## Prerequisites

- Go 1.25 or newer, as required by the pinned upstream module.
- Git on `PATH`.
- The Protocol Buffers compiler, `protoc`, on `PATH`.
- Access to GitHub and the Go module registry on the first build.

The builder installs `protoc-gen-go` at the locked version, **v1.36.10**, into its
own cache; it does not install tools globally. The verified environment uses
Go 1.27.3 and `libprotoc 36.1`. Other compiler/toolchain combinations should be
checked with the smoke command. Node, npm, the upstream web UI, a local WoW
installation, and extraction of new game data are unnecessary for this recipe.

## Pin and build recipe

[engine/engine.lock.json](engine/engine.lock.json) pins official upstream commit
`f2a4871c8ffdb57bd579915d3964863bfa970b15`, the protobuf generator, the reference
talents, and checksums of the item databases, spell-store input, gear, and APL.

The builder:

1. Creates a source cache, fetches that exact commit, and checks out its detached
   revision. An existing checkout at another revision or with tracked changes is
   rejected; it is never reset.
2. Verifies the locked data/preset checksums.
3. Installs the pinned Go protobuf generator for the host platform, then generates
   bindings from `proto/*.proto`. It includes the upstream descriptor mapping:

   ```text
   --go_opt=Mgoogle/protobuf/descriptor.proto=google.golang.org/protobuf/types/descriptorpb
   ```

4. Builds `./cmd/wowsimcli` with `-mod=readonly`, `-trimpath`,
   `-buildvcs=false`, `-tags=with_db`, `CGO_ENABLED=0`, and `GOAMD64=v1`. The source
   commit is embedded in `main.Version`. Build parallelism is limited to two.
5. Records the executable checksum, input checksums, target, source commit,
   toolchain versions, and build time in `manifest.json`. The upstream MIT
   license is copied alongside the executable.

The `with_db` tag is essential: without it, upstream starts with an empty item
database. With it, the engine embeds the committed `assets/database/db.bin` and
`leftover_db.bin`. The pinned generated spell data is already committed upstream.
The build does not run the game-data generators or change those data files.

The source, generator, dependency checksums, and recipe are pinned. The manifest
records the actual Go and `protoc` versions; binaries built with different tool
versions are not assumed to have identical hashes.

Artifacts live under the ignored project cache:

```text
.cache/engines/forever/<commit>/source/
.cache/engines/forever/<commit>/build/linux-amd64/wowsimcli
.cache/engines/forever/<commit>/build/windows-amd64/wowsimcli.exe
.cache/engines/forever/<commit>/build/<target>/manifest.json
.cache/engines/forever/<commit>/build/<target>/LICENSE.wowsims
```

Go module/build caches and the protobuf generator also live under
`.cache/engines/`. Source and binaries are not vendored into our tracked files.
Repeated builds verify and reuse the existing artifact. A checksum mismatch,
partial build, or relocated cache produces an error with guidance to select a
fresh cache directory. Concurrent builds of one revision are rejected by a
build lock. If a process is forcibly terminated, confirm it has stopped before
removing its `.build.lock`; a new cache directory also avoids a stale lock.

## Warrior reference run

The smoke command generates a native `RaidSimRequest` using the locked upstream
`p1_fury.gear.json` and `fury.apl.json`, plus the Fury talents and consumables
from `sim/warrior/dps/dps_test.go` at that commit. It uses:

- A level-60 Orc Warrior with the upstream Fury equipment, talents, and APL.
- Berserker Stance and Battle Shout, Engineering and Blacksmithing.
- No external raid buffs or debuffs, and the reference consumables recorded in
  the generated request.
- One level-63 mechanical target with 3,731 armor, matching upstream's default
  test target; a 60-second fixed encounter and 20% execute phase.
- 100 iterations and seed 101. Upstream's `isTest` mode fixes concurrency at
  three request splits; `GOMAXPROCS=2` bounds runnable Go threads.

Each invocation creates a new `smoke/run-*` directory containing `request.json`,
`result.json`, `engine.log`, and `summary.json`. A result file left by an old run
cannot satisfy a new check. The checker verifies the embedded revision, manifest
and data checksums, all 100 completed iterations, one expected player, positive
finite DPS, and no error reported inside the result JSON.

This is a build/engine check using upstream presets, not a real player export
or a statement about optimal Warrior gear. DPS standard deviation describes
the spread of simulated fights; it is not a confidence interval for an upgrade.
Comparison uncertainty is handled in the comparison layer.

The chunk-01 `fixtures/warrior-request.v1.json` remains a synthetic export-format
fixture. It is deliberately not sent to the native engine.

## Native CLI findings

The verified CLI supports:

```text
wowsimcli version
wowsimcli sim --infile request.json --outfile result.json
```

Input is protobuf JSON for `proto.RaidSimRequest`, not the addon's export format.
Output is protobuf JSON for `proto.RaidSimResult`. The upstream CLI discards
unknown input fields, so our next adapter must validate/map exports explicitly.
It can also exit successfully with an error inside the result; callers must
inspect that error and the completed iteration count. Using `--outfile` keeps
subprocess log output separate from the structured result.

The HTTP service connects the verified cached engine on startup and reports
`simulation_available: true` once ready. Restart an existing service to load
the worker support, then submit a native job to `POST /api/v1/simulate`.
See the [worker contract](CONTRACT.md) for execution bounds and responses.

## Verification recorded for this step

- Real Linux engine build with committed databases embedded.
- Real 100-iteration Fury smoke simulation with positive DPS and no engine error.
- Cached rebuild verifies the existing executable without downloading again.
- Windows engine and NeedSim executable cross-builds.
- Unit checks for source pinning, preservation of local changes, checksums, build
  locking, platform selection, and failed/incomplete native results.
- Existing protocol, HTTP API, and CLI tests plus `go vet`.

Windows runtime validation is still required. On a Windows machine, install the
prerequisites, run the two Quick start commands, and confirm the JSON smoke result
has `status: "ok"` with 100 completed iterations. Preserve its manifest and smoke
summary with the tested OS/toolchain versions.

WoWSims Forever is MIT licensed, copyright the WoWSims team. Its repository and
license remain linked above and included with downloaded/built engine artifacts.

## Generated class data

Two files are generated from the exact cached upstream commit and checked in:

```sh
go run ./scripts/talent-mapping      # worker/mapping/<class>.v1.json: client talent definition IDs in the engine's tree order
go run ./scripts/class-capabilities  # worker/classes/capabilities.v1.json: armor, weapon, ranged and dual-wield rules
```

Each file records the engine revision and the checksum of its source. The
engine-gated tests (`NEEDSIM_ENGINE_CACHE`) regenerate the talent mappings and
require byte equality, and check that the class rules were generated from the same
source file checksum. A further test compares every mapping with the engine's own
talent protos (below). The talent generator refuses to emit a table with a missing
definition ID, a repeated one, or a tree count other than three. The class-rules
script writes a throwaway test into the cached source, runs it, and removes it.
Neither file is part of the engine lock, so changing them never invalidates a
built engine.

The engine reads a talent string positionally: digit *i* of tree *t* is field number
(sizes of the earlier trees + *i* + 1) of the class's `<Class>Talents` proto message, and
each field names its talent's spell. `TestTalentMappingsMatchTheEnginesPositionalProtoFields`
checks all nine mappings against that, independently of the UI tree files they were
generated from.
