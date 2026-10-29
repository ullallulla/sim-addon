# Implementation chunks

This breaks the [project plan](PROJECT_PLAN.md) into small, independently verifiable changes. Each numbered chunk is intended to be one focused implementation task. The engine build and live-client checks are investigation tasks first; their outcome determines whether later tasks need adjustment.

Target: WoW Forever, Linux and Windows, Warrior DPS first, results in a local browser dashboard. Start with the level-60 Fury reference case described in the project plan. Export actual talents and keep rotation selection configurable.

## Working approach

- Implement one chunk at a time, preserving a runnable application after each integration step.
- Use saved fixtures to develop the backend without requiring WoW to be running.
- Use real WoWSims results once the worker exists. Fixtures may exercise transport/UI states, but must never be presented as completed real sims.
- Keep upstream engine source and generated binaries in application/build directories rather than copying them into our repository.
- Record the commands and evidence needed to verify each chunk. Cross-compiling a Windows binary is a build check; Windows runtime validation is a separate check.
- Stop a narrow investigation when it exposes an unsupported API or engine requirement, document the finding, and adjust the dependent chunks before expanding implementation.

## First useful result: a real local comparison

### 01. Define the shared request and scaffold the service

**Status:** implemented. The [service CLI](../service/cmd/needsim/main.go),
[HTTP endpoints](../service/httpapi/server.go), [v1 contract](../protocol/README.md),
and [synthetic Warrior fixture](../fixtures/warrior-request.v1.json) are available.
Validation covers malformed/ambiguous JSON, completeness, explicit equipment
states, and unsupported versions. Verified with Go tests, `go vet`, a short parser
fuzz run, Linux and Windows cross-builds, and a live Linux HTTP/shutdown smoke
check. Windows runtime validation remains unverified. Run commands are in the
[README](../README.md).

Create the Go service entry point, repository directories, a versioned export contract, and a sanitized Warrior snapshot fixture. Define equipment slot identifiers, candidate item representation, snapshot completeness, request identity, and error responses. Add a minimal health command/endpoint.

**Done:** the service starts locally and validates a known-good request while rejecting incomplete or unsupported versions. The fixture explicitly distinguishes an empty equipment slot from a failed item lookup.

**Depends on:** none.

### 02. Prove a reproducible upstream engine build

**Status:** implemented. The [engine build/smoke commands](../worker/README.md)
pin official commit `f2a4871c8ffdb57bd579915d3964863bfa970b15`, generate protobuf
bindings with a pinned plugin, and build the CLI with its embedded databases.
Verified a real 100-iteration Fury simulation on Linux, cached build reuse, and
Windows cross-builds. Windows runtime verification remains documented and pending.

Inspect and pin an official WoWSims Forever commit. Build its native executable on Linux and establish the Windows build path. Identify generated protobuf files, item/spell data, embedded assets, toolchain requirements, and available CLI behavior. Record the exact build recipe and whether the CLI can be used directly.

**Done:** a real engine executable runs a known level-60 Warrior input on Linux; the Windows binary builds and has a documented runtime verification procedure. Record unsupported prerequisites or client data requirements explicitly.

**Depends on:** none; do this before significant dashboard/addon work.

### 03. Give the service a real simulation worker

**Status:** implemented. The [worker contract](../worker/CONTRACT.md), genuine
Fury fixture, `needsim simulate`, worker readiness metadata and HTTP simulation
endpoint are available. Native input is validated against the pinned protobuf
descriptor before execution. Verified real CLI/HTTP runs against the equivalent
direct upstream request, process deadlines, failure recovery, race tests, a short
fuzz run, and Windows cross-builds. Native Windows execution remains unverified.

Wrap the verified CLI, or implement a small Go worker against the pinned engine if the CLI contract requires it. Define structured input/output, worker version reporting, timeouts, and process error handling. Add one genuine upstream Warrior fixture, including its rotation and encounter settings.

**Done:** one command sends the fixture to the worker and receives structured DPS, iterations, uncertainty, and engine revision. It agrees with the equivalent upstream configuration within expected simulation uncertainty.

**Depends on:** 01, 02.

### 04. Compare one ordinary armor item

**Status:** implemented. The [comparison contract](../worker/COMPARISON.md),
`needsim compare`, and `POST /api/v1/compare` compare the genuine Fury baseline
with an ordinary plate chest replacement. Both runs share one worker reservation
and total deadline; output includes absolute/percentage DPS difference, a
conservative uncertainty interval, and retained inputs/results. Verified against
independent direct native requests and the real Linux HTTP endpoint, including
invalid-item rejection and process deadlines. Unit/race checks and Windows
cross-builds pass; native Windows execution remains unverified.

Starting from the known engine request, run the baseline and a legal single-slot armor replacement. Calculate the absolute and percentage DPS difference and retain the inputs and engine revision. Limit this first comparison to a known engine item and one obvious slot.

**Done:** a command produces a real baseline/candidate result for the fixture. Both variants use identical settings, and worker failures cannot become a successful comparison.

**Depends on:** 03.

### 05. Show that comparison in a minimal dashboard

**Status:** implemented. The [embedded dashboard](../dashboard/README.md) at `/`
imports the saved Fury chest fixture and runs the real worker through an
asynchronous job endpoint. Server-sent events replay queued/running/terminal
states, and the latest job survives page reloads within the service session.
Results show both items/DPS, differences, uncertainty, completion time, engine
revision, and artifact paths. Verified the real Linux browser workflow, mobile
layout, reload recovery, failed-job display, origin protection, cancellation,
and event replay. Go tests/race checks, vet, and Linux/Windows builds pass.
Native Windows execution remains unverified; persistent history is deferred.

Serve a local page and add a development import action for the saved fixture. Display queued/running/complete/failed states and real baseline/candidate results. Use a simple local progress connection; leave settings pages and historical browsing for a later chunk.

**Done:** submitting the fixture in the browser runs the real worker and updates the page automatically. The server binds to loopback and protects mutation endpoints against unexpected web origins.

**Depends on:** 04.

At this point the local simulator and browser workflow are usable for fixture imports, independently of the addon.

## Connect the game to that working service

### 06. Export a basic character snapshot from Forever

**Status:** local implementation available; **live Forever acceptance pending**.
The [addon and verification guide](../addon/README.md) supplies Forever TOCs,
capability diagnostics, `/needsim export`, explicit equipment states, full
item links/variant metadata, a test candidate, and bounded item-data retries.
Local Lua fixtures and a Lua-to-Go contract check verify collection and JSON
behavior. The initial basic exporter marked talents/Legacy, professions, and
weapon skills explicitly missing; chunk 07 now supplies their collectors and
the supported engine conversion.
No actual client build, visible-gear comparison, or Linux/Windows in-game run
has been verified; the acceptance checklist remains open.

Create the addon manifest, capability checks, diagnostics, and a manual export command. Collect class/race/faction/level, explicit equipment slots, full item links, enchants, item variants, and a test candidate. Handle uncached item information with bounded retries.

**Done:** a real Forever export matches the character's visible gear and the shared contract. Missing data is marked incomplete. Validate supported client metadata and API calls in game; local Lua fixtures cover formatting and collection logic.

**Depends on:** 01.

### 07. Complete the Warrior inputs and engine conversion

**Status:** local implementation and real Linux reference parity verified;
**live Forever acceptance pending**. The [Warrior collector](../addon/NeedSim/Warrior.lua)
exports numeric class/Legacy traits, primary professions, base weapon skills,
and learned Battle Shout rank. The [adapter and command](../worker/EXPORT.md)
map the supported level-60 dual-wield Fury subset with explicit rotation/preset
choices. Saved exports and actual Lua fixture output match an independently
configured native reference exactly; the real engine produces matching DPS and
uncertainty. Unsupported levels, unknown traits/effects, variants, missing skills,
and missing options are rejected. Go tests/race checks, vet, Lua 5.1/LuaJIT,
item-link fuzzing, Linux builds and Windows cross-builds pass. This engine has no
separate Legacy schema;
nonempty Legacy selections remain unsupported. The client-specific skill-return
signature and Generic-config Legacy coverage require live checks. Chunks 08/12
must preserve these unsupported/incomplete outcomes; fixture parity does not
certify arbitrary live builds. Verification commands and limitations are in the
adapter and addon guides.

Collect numeric talent/Legacy selections and relevant professions, weapon skills, and Warrior options. Map the export into the pinned engine's gear and talent schemas. Select an explicit Warrior rotation and simulation preset. Reject unsupported levels and missing item effects.

**Done:** the exported level-60 Warrior baseline agrees with the same manually configured upstream input. Changing gear or talents changes the generated input; unsupported information cannot silently become a default build.

**Depends on:** 03, 06.

### 08. Add a Sim loot button and capture the correct roll

**Status:** local implementation and callback fixtures verified; **live Forever
acceptance pending**. The [Sim loot button](../addon/ROLLS.md) caches exact links
at roll start and adds an independent button to each default loot card. A Sim
click freezes one JSON request with trigger `sim`; Need/Greed/Pass and their
confirmation dialogs never create sim requests. Sim submits no loot vote and
leaves the roll open. Fixtures cover duplicate clicks, simultaneous items,
recycled cards/IDs, cancellation/expiration, event order and incomplete inputs.
Forever and Retail TOCs load the integration; copy commands expose bounded request history.
Retail support is for UI testing only: its native OnShow/direct-button layout
is supported, `/needsim testroll` supplies a safe preview, and Retail/preview
diagnostics remain unsupported by the service. The [Retail test guide](../addon/README.md#test-the-button-on-retail)
describes installation and pending live checks.
Lua 5.1/LuaJIT fixtures, Lua-to-Go validation, full Go race tests and vet pass.
The pinned Forever UI source supports the attachment design; actual placement,
combat/taint behavior, replacement loot UIs, and Linux/Windows in-game results
remain on the separate live checklist. QR transfer and simulation wiring are
deferred to their planned chunks.

Cache item links when rolls begin and add a Sim button beside the normal loot choices. Produce an immutable request when Sim is clicked, independently of Need/Greed/Pass. Account for canceled rolls, duplicate clicks, recycled frames, and rapidly simming multiple items.

**Done:** Sim creates one request for the correct item and character snapshot without casting a loot vote. Need/Greed/Pass create no sim jobs, and the normal roll remains functional. Record actual Forever client test results separately from UI/callback fixtures.

**Depends on:** 06, 07.

### 09. Render and capture one QR frame

**Status:** local implementation and independent synthetic JPG decoding verified;
**live WoW JPG acceptance pending**. The [capture command and guide](../addon/QR.md)
provide `/needsim qrtest`, a pinned BSD-3-Clause Lua encoder, the exact prefixed
test payload, a four-module quiet zone, and integer physical-pixel rendering.
The controller waits for visible game updates, serializes one screenshot,
handles success/failure/timeouts/cancel, restores temporary JPEG settings, and
defers before issuance during combat/loading/hidden UI. Uncertain issued
captures require reload so late events cannot complete a later test. Lua
5.1/LuaJIT fixtures, ZBar decoding of actual renderer output in synthetic JPGs
across three resolutions/scales, Go tests/race checks, and vet pass. No real
Forever/Retail JPG, in-game API behavior, or Linux/Windows client execution has
been verified. The guide retains the required live checklist; synthetic images
do not satisfy that acceptance criterion. Screenshot watching and full snapshot
framing remain in chunks 10–11.

Choose a suitably licensed Lua QR encoder. Render a fixed small test payload with an application prefix and proper quiet zone. Trigger a normal screenshot after rendering completes; handle success/failure/timeout, visibility cleanup, and restoration of temporary screenshot settings.

**Done:** a real WoW JPG contains a decodable, exact test payload at the tested resolutions/UI scales. Document behavior during combat and loading, and defer capture when the client requires it.

**Depends on:** 06.

### 10. Watch the screenshot folder and decode QR data

**Status:** local implementation and Linux folder-to-dashboard checks verified;
**real WoW capture and native Windows acceptance pending**. The
[screenshot receiver](../screenshots/README.md) adds `serve -screenshots-dir`,
cross-platform filesystem notifications, stable bounded reads, a fixed decoder
pool, JPEG/PNG QR decoding, and bounded content deduplication. A protected
read-only status endpoint feeds the dashboard's latest-test-payload panel,
independently of the simulation worker. Tests cover partial/corrupt/unrelated
images, duplicate events/content, resource limits, directory recovery, origin
checks, cancellation, and no screenshot-triggered sim jobs. Linux browser
verification uses the actual decoder and a synthetic JPG from the Lua renderer;
full Go/race checks, vet, and Linux/Windows builds pass. Original files stay
untouched. Live Forever/Retail JPG capture and native Windows execution remain
on the separate acceptance checklist; the synthetic result does not certify
end-to-end game capture. Multipart transport stays in chunk 11.

Add a folder watcher with configurable Linux/Windows paths, stable-file reads, bounded decoder workers, and recognition of our QR prefix. Expose the latest received test payload in the dashboard. Keep ordinary screenshots untouched.

**Done:** placing a captured test screenshot in the configured folder updates the dashboard once. Unrelated images and partially written files do not create simulation jobs or block subsequent images.

**Depends on:** 05, 09.

### 11. Transfer complete snapshots across multiple frames

**Status:** local multipart implementation and synthetic screenshot round trip
verified; **real WoW screenshot acceptance pending**. The
[wire format and sender guide](../transport/README.md) define versioned frames,
original session/request IDs, indices/count, byte length, SHA-256, and uncompressed
JSON chunks. `/needsim transfer` sends a frozen manual export with cooperative
hash/QR work, serialized screenshots, bounded retries/resends and shared cleanup.
The receiver reassembles out of order, rejects corruption/conflicts, expires
partial groups, validates the strict export schema, and preserves unsupported
outcomes. Dashboard progress exposes missing indices; only verified full JSON
is available from the snapshot endpoint. Lua 5.1/LuaJIT fixtures, Go race tests,
parser fuzzing, browser checks and Linux/Windows builds pass. An actual Lua-rendered
5,184-byte Warrior fixture survives 14 synthetic JPGs exactly and repeated
captures remain one logical request. No real Forever/Retail screenshots, in-game
performance or native Windows runtime checks have been verified. Live acceptance
remains separate; automatic Sim-to-simulation wiring stays in chunk 12.

Serialize actual snapshots and define the frame envelope: protocol version, session/request IDs, index/count, payload length, and integrity digest. Split large requests, serialize screenshot capture, reassemble out-of-order frames, and handle duplicates, timeouts, corruption, and bounded retransmission. Keep uncompressed JSON initially unless measured payloads justify compression.

**Done:** a full Warrior snapshot survives an addon-to-decoder round trip through real screenshots. A corrupted or missing frame cannot produce a partially valid request, and repeated captures create one logical request. QR work stays bounded per game frame.

**Depends on:** 01, 09, 10.

### 12. Connect the Sim button to automatic simulation

Wire Sim-button requests through the QR transport, export adapter, comparison runner, and dashboard. Add request IDs to all stages and expose waiting-for-frames, queued, running, complete, unsupported, and failed states. Add resend-last-request and diagnostic actions.

**Done:** after setup, pressing Sim on a supported armor item produces a real comparison in the browser without copy/paste, reload, or another submission. Need/Greed/Pass remain independent. Deferred capture is shown explicitly instead of using a silently stale snapshot.

**Depends on:** 04, 05, 07, 08, 11.

This is the first complete automatic workflow. Test it in the actual Forever client before adding updater or packaging complexity.

## Broaden comparisons and make the service reliable

### 13. Handle rings, trinkets, and Warrior weapons

Enumerate both ring/trinket slots and legal main/off-hand weapon replacements, including two-handed weapons and displaced equipment. Enforce equip restrictions and set interactions through the engine. Show which slot or configuration each result compares. Explicitly state the policy for candidate enchants.

**Done:** reference fixtures cover each equipment rule and match equivalent upstream configurations. Invalid combinations are rejected. Add Arms verification using an appropriate rotation fixture before marking that configuration supported.

**Depends on:** 07, 12.

### 14. Persist requests, results, and deduplication

Add SQLite persistence for requests, QR assembly metadata where needed, job status, input snapshots, and results. Recover complete requests at startup and mark or retry interrupted work according to a documented policy.

**Done:** restarting the service does not rerun completed requests, lose completed comparisons, or leave interrupted jobs appearing to run forever. Partial QR assemblies expire predictably.

**Depends on:** 11, 12.

### 15. Add resource limits and correct baseline caching

Introduce a bounded job queue, one active comparison initially, cancellation, worker thread limits, and timeouts. Cache baselines using the full character snapshot, selected settings/rotation, engine revision, adapter version, and quality parameters. Label statistically inconclusive differences.

**Done:** a burst of rolls stays within the configured CPU/queue budget. Changed talents, gear, settings, or engine invalidate affected cached results. Cancellation and worker crashes release the queue for subsequent jobs.

**Depends on:** 13, 14.

## Keep WoWSims current without breaking active sims

### 16. Discover and build upstream updates

Add version pinning, check-now, and upstream checks on service startup and every six hours. Fetch a changed official commit into a separate staging directory and build a candidate worker using the recipe from chunk 02. Record logs, revision, matching data/schema, and checksum. Keep failed checks/builds visible without replacing the active engine.

**Done:** a test revision is discovered and built separately while the installed engine remains usable. Offline/network/build failures back off and preserve the active version. A version pin prevents automatic activation.

**Depends on:** 02, 03, 15.

### 17. Validate updates, activate, and roll back

Run worker capability and known-input checks before activation. Accept legitimate tuning changes while rejecting incompatible mappings or invalid results. Activate a compatible candidate for new jobs, retain old workers for running jobs, and provide rollback to the previous working version.

**Done:** tests cover a successful update, a schema-incompatible candidate, a failed smoke sim, and an update during an active comparison. Each job uses one consistent worker/data version and retains its revision for reproduction.

**Depends on:** 16.

## Finish the user workflow and release

### 18. Finish dashboard settings and history

Add first-run screenshot path selection, Warrior rotation and encounter presets, buffs/consumables, quality/CPU controls, history, watcher diagnostics, and engine update/rollback status. Make every result show its comparison assumptions and uncertainty. Keep automatic updates visible without interrupting routine use.

**Done:** a user can configure the service through the dashboard, inspect old results, identify unsupported input or missing QR frames, and change engine/update settings without editing files.

**Depends on:** 14, 15, 17.

### 19. Package Linux, Windows, and the addon

Produce the Forever addon ZIP and native service packages. Include or document the exact engine build prerequisites, application-data locations, manual startup, and optional user-session startup. Cover manual path selection and common Wine/Proton installations. Preserve dependency licenses and WoWSims attribution.

**Done:** clean-install instructions work on both operating systems, packages contain the expected files, and version/build information is accessible. Document which Windows checks were actually run rather than treating cross-compilation as runtime certification.

**Depends on:** 17, 18.

### 20. Run the live-client release checklist

Exercise the packaged workflow on Linux and Windows with real Forever rolls, character changes, several pending items, UI scaling, combat/loading transitions, a service restart, offline operation, and an engine update. Measure screenshot-to-queue and simulation latency separately.

**Done:** publish the tested client builds, validated Warrior configurations, observed performance, and remaining limitations. Any untested platform/client behavior remains marked unverified.

**Depends on:** 19 and access to the actual game on both platforms.

## Suggested execution order

Implement 01–05 first to obtain a real local comparison with a minimal browser view. Then implement 06–12 to obtain the Sim-button workflow. Follow with 13–15 for item coverage and reliable job handling, 16–17 for automatic engine updates, and 18–20 for complete setup and release validation.

The backend, request mapping, and transport can be developed with fixtures here. Live Forever API behavior and full Windows runtime behavior require their respective environments; those checks are explicit deliverables, not assumptions.
