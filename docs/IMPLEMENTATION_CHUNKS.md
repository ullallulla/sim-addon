# Implementation chunks

This breaks the [project plan](PROJECT_PLAN.md) into small, independently verifiable changes. Each numbered chunk is intended to be one focused implementation task. The engine build and live-client checks are investigation tasks first; their outcome determines whether later tasks need adjustment.

Target: WoW Forever, Linux and Windows, Warrior DPS first, results in a local browser dashboard. Start with the level-60 Fury reference case described in the project plan. Export actual talents and keep rotation selection configurable.

Specification revised 2026-10-30: replace QR/screenshot transfer with one complete
copyable export and a dashboard paste/import flow. Chunks 09–12 below describe
the replacement work; 09–12 are implemented locally and 13 is partially implemented, even though the removed QR
prototype used the same numbers. The QR prototype itself was deleted on 2026-11-01.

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
remain on the separate live checklist. Automatic copy-window opening, dashboard import, and simulation wiring are
deferred to their planned chunks.

Cache item links when rolls begin and add a Sim button beside the normal loot choices. Produce an immutable request when Sim is clicked, independently of Need/Greed/Pass. Account for canceled rolls, duplicate clicks, recycled frames, and rapidly simming multiple items.

**Done:** Sim creates one request for the correct item and character snapshot without casting a loot vote. Need/Greed/Pass create no sim jobs, and the normal roll remains functional. Record actual Forever client test results separately from UI/callback fixtures.

**Depends on:** 06, 07.

### Removed QR prototype

The previous chunks 09–11 implemented a single-frame QR capture test, a screenshot
receiver, and a multipart sender/reassembly. Local Lua, decoder, browser, and Linux
checks passed, but real WoW screenshots and native Windows runtime acceptance
remained unverified, and a 5,184-byte Warrior fixture required 14 synthetic JPGs.
The implementation was removed on 2026-11-01; the last commit containing it is
`f79ae93`.

### 09. Open a copyable export window from Sim

**Status:** local implementation and Lua fixtures verified; **live Forever
acceptance blocked until the game is released**. A Sim click now opens the
[copy window](../addon/ROLLS.md) with a header (candidate, capture time, request
ID, completeness and first problems), selected read-only text, Select all, and
Escape/close. A different request never replaces showing text (notice instead);
combat defers the open without recapturing; failures keep the request. Fixtures
cover these plus a 256 KiB round trip. Focus, selection, scrolling with large
text, real clipboard transfer on Linux and Windows, and combat behavior remain
unverified in the client.

After a Sim click freezes the request, open a scrollable window containing the
entire v1 JSON document, with the text focused and selected for Ctrl+C. Show the
candidate item, capture time, request ID, completeness, and instructions to paste
into the local dashboard. Support selecting all again, Escape/close, and reopening
the exact export using `/needsim show sim` or `/needsim show <request ID>`.
Retain simultaneous requests without replacing text while the player is copying
it. Defer window display when required by client restrictions without resampling
the character. Preserve incomplete/unsupported diagnostics.

**Done:** Sim exposes the correct immutable request in one copy, and a near-limit
256 KiB export is not truncated. Oversized exports fail visibly. Reopening
preserves bytes and IDs; newer rolls do not silently change the active copy.
Need/Greed/Pass remain independent. Verify selection, keyboard focus, close/reopen,
combat behavior, and actual clipboard transfer in Forever on both platforms.

**Depends on:** 06, 08.

### 10. Add the dashboard paste destination

**Status:** implemented locally; **live Forever copy/paste blocked until the game is
released**. The [Import from WoW panel](../dashboard/README.md#import-from-wow-paste-and-validate)
validates pasted exports through the unchanged validation-only API, shows candidate
and request context or readable errors, keeps the text on failure, and leaves
**Import & simulate** disabled until chunk 12 connected it. Verified in headless Brave with
[`scripts/import-smoke.mjs`](../scripts/import-smoke.mjs) (clipboard granted, denied
and absent; oversized/truncated/incomplete/version/Retail inputs; no job started).
Firefox and Windows browsers, and a real WoW-to-dashboard paste, are unverified.

Add a prominent **Import from WoW** panel with a multiline field and the hint
**Paste your NeedSim export here**. Support ordinary Ctrl+V and a **Paste from
clipboard** convenience button where supported, with a clear Ctrl+V fallback
when unavailable or denied. Validate pasted exports through the existing
validation-only API and show the candidate/request context and readable errors.
Keep the pasted text on errors. Prepare the **Import & simulate** action and
Ctrl+Enter shortcut; keep submission disabled until the import service exists.
Pasting alone does not start a simulation.

**Done:** one complete addon export can be pasted and validated without a file,
reload, screenshot path, or multiple text blocks. Surrounding whitespace is
accepted; malformed, truncated, oversized, incomplete, and unsupported-version
inputs show useful feedback. Ordinary paste works without clipboard-button access.

**Depends on:** 01, 05.

### 11. Import complete exports and deduplicate submissions

**Status:** implemented locally and verified end to end against the pinned engine
(Linux). `POST /api/v1/imports` (see the [Import API](../dashboard/README.md#import-api))
runs every unsupported-input check before queueing, deduplicates by session + request ID
in memory (identical → the existing job, changed export or settings → `409`, newest 32
kept), refuses busy/missing-worker without recording, and retains snapshot and engine
identity on the job. A failed job is returned as a duplicate rather than silently
rerun (a new Sim click is the retry). Verified with the genuine reference export:
real comparison, duplicates (incl. CRLF/indent reformatting), conflicts, and refusals
for incomplete, ring-candidate and missing-preset input. The dashboard button stays
disabled until chunk 12 connected it. Windows runtime is unverified.

Add a protected import/job-creation API for complete v1 exports, separate from
`/api/v1/validate`. Validate the full document within the 256 KiB contract limit,
check adapter support and selected rotation/preset, and prepare the baseline and
legal ordinary armor replacement through the existing comparison runner. Return
job identity and progress using the dashboard job mechanism. Reject unsupported
inputs before queueing. Deduplicate by session/request ID: identical submissions
return the existing job/result, and changed content with the same identity is
rejected. Begin with in-memory deduplication; persistence follows in chunk 14.
Missing engines and busy/full queues must not consume a request as accepted.

**Done:** a genuine supported export runs a real comparison; malformed/incomplete
or unsupported exports never run. Repeated or concurrent submissions create at
most one job per accepted request. Failed admission can be retried, and conflicting
payloads cannot replace the original. Job state retains snapshot and engine identity.

**Depends on:** 04, 07, 10.

### 12. Connect copy/paste to the complete comparison workflow

**Status:** implemented locally and verified in headless Brave against the pinned
engine (Linux); **the live Forever workflow is blocked until the game is released**.
**Import & simulate** and Ctrl+Enter post the unchanged pasted text to
`/api/v1/imports` with an explicit preset; the page shows waiting, queued, running,
complete (inconclusive when applicable), failed and canceled jobs, refusals as
not-supported/incomplete messages, links duplicates to the existing result, and keeps
the draft through every outcome. [`scripts/workflow-smoke.mjs`](../scripts/workflow-smoke.mjs)
ran the whole path with the real addon's Lua output (a Sim click on plate chest 12618)
and the real engine. Firefox, Windows, a hand-typed Ctrl+V and a real WoW copy are
unverified.

Connect **Import & simulate** and Ctrl+Enter to the import API and automatic
progress/results. Show waiting-for-export, validating, queued, running, complete,
inconclusive, unsupported, failed, and canceled states. Preserve drafts on failed
submission and link duplicate imports to their existing job/result. (The QR
commands, screenshot receiver and QR-only dependencies were already removed on
2026-11-01.)

**Done:** **Sim → Ctrl+C → dashboard paste → Import & simulate** produces a real
comparison for a supported item and preserves the clicked snapshot. Results update
automatically. No screenshot configuration is required. Need/Greed/Pass remain
independent, clipboard-button failure has a usable fallback, and incomplete data
cannot become a successful sim. Confirm the actual Forever workflow on Linux and Windows.

**Depends on:** 08, 09, 10, 11.

This is the first complete copy/paste workflow. Test it in the actual Forever client before adding updater or packaging complexity.

## Broaden comparisons and make the service reliable

### 13. Handle rings, trinkets, and Warrior weapons

**Status:** **partially implemented**: chest armor, rings, trinkets and one-handed
weapons are done and verified against the pinned engine (Linux); two-handed weapons,
shields and off-hand holdables are **not done** (two-handed weapons arrived with Warrior Arms in chunk 23). The live Forever workflow is still
blocked until the game is released. Imports now
produce [version 2 placement comparisons](../worker/COMPARISON.md#placement-comparisons-v2-chunk-13):
one baseline run plus one run per legal placement of chest armor, rings (`finger1`,
`finger2`), trinkets (`trinket1`, `trinket2`) and one-handed axes, daggers, fist
weapons, maces and swords (`main_hand`, `off_hand`). Empty target slots, displaced
items, unique and limit-category rules, faction/profession/class restrictions and
weapon-skill availability are enforced; equivalent placements are merged. The
dashboard shows one row per placement with its displaced item, difference, interval
and outcome. The browser workflow imports a real ring and shows both finger slots.

The item-effect gate was removed. WoWSims loads any item, but silently skips the
effect of items without a registered handler, so the engine build records its
registered effects (from the CLI's own registration path) and results involving an
unsimulated effect or unverified set are labeled `unverified` instead of given a
verdict. Candidate enchant policy: candidates are compared as dropped, unenchanted.

**Not done, deliberately:** shields, off-hand holdables and non-chest armor are
refused. Two-handed weapons were added with Warrior Arms in chunk 23, and ranged weapons later (see below). Only Linux has been exercised; the
reference fixtures here are the saved Fury export plus engine-gated tests
(`NEEDSIM_ENGINE_CACHE`), not a hand-built corpus for every equipment rule.

Original description: Enumerate both ring/trinket slots and legal main/off-hand weapon replacements, including two-handed weapons and displaced equipment. Enforce equip restrictions and set interactions through the engine. Show which slot or configuration each result compares. Explicitly state the policy for candidate enchants.

**Done:** reference fixtures cover each equipment rule and match equivalent upstream configurations. Invalid combinations are rejected. Add Arms verification using an appropriate rotation fixture before marking that configuration supported.

**Depends on:** 07, 12.

### 14. Persist requests, results, and deduplication

Add SQLite persistence for imported requests, session/request deduplication, job status, input snapshots, and results. Recover accepted requests at startup and mark or retry interrupted work according to a documented policy.

**Status:** **implemented locally and verified with the real binary** (2026-11-02). The store
([`service/store`](../service/store/store.go)) keeps jobs, import identities, the pasted export and the
prepared comparison in SQLite (pure Go `modernc.org/sqlite` v1.40.1, WAL, one connection, a schema-version
table for later migrations; `go.mod`'s `go` line did not move and the Windows cross-build still passes). The
database is the record: an import's identity and queued job are written in one transaction before the job
starts, every state change updates the row, and deduplication, `/latest` and event replay read it. The data
directory (`-data-dir`, default the user's application-data folder) is owned by one service at a time and a
crashed owner's lock is taken over. **Failure policy:** at startup, queued and running jobs are marked failed
`interrupted` and nothing is rerun; an identical re-paste after `interrupted` or `simulation_canceled` runs
again under the same identity, while changed content stays a conflict and engine errors or timeouts are
returned, not retried. Shutdown waits for running jobs to record their final state before the database closes.
Retention keeps the newest 100 finished jobs (never an unfinished one), matched to the worker's retained
comparison folders (now three runs per comparison); results of pruned runs may name artifact folders that no
longer exist. Verified: a restart test, a crash test (a hard kill mid-job, then restart, `interrupted`, retry
and completion) and a second service refused on the same directory, with the real engine. Dependency licenses
(`modernc.org/sqlite` and its libc, memory and mathutil modules are BSD-3-Clause; SQLite itself is public
domain) still need their notices in the packages (chunk 19).

**Done:** restarting the service does not rerun completed requests, lose completed comparisons, or leave interrupted jobs appearing to run forever. Pasting an already accepted export after restart returns its existing job/result, and conflicting content is rejected.

**Depends on:** 11, 12.

### 15. Add resource limits and correct baseline caching

Introduce a bounded job queue, one active comparison initially, cancellation, worker thread limits, and timeouts. Cache baselines using the full character snapshot, selected settings/rotation, engine revision, adapter version, and quality parameters. Label statistically inconclusive differences.

**Status:** **implemented locally and verified with the real engine** (2026-11-02). Dashboard jobs wait in a
bounded FIFO queue (`-queue-size`, default 8; one native comparison at a time, direct requests share the
same gate), a full queue is refused with a retryable `worker_busy` that records nothing, jobs can be
canceled while waiting or running (`POST /api/v1/comparison-jobs/{id}/cancel`, a Cancel button; a running
job's native process is killed), and `-threads` limits the CPU threads one simulation may use (default 2).
Baselines are cached in memory by the full validated native input, engine binary checksum and adapter and
worker versions ([details](../worker/COMPARISON.md#baseline-cache)). Statistically inconclusive differences
were already labeled (chunk 04/13). Verified with the real binary: five rapid imports into a queue of two
gave three accepted and two refused, canceling a running job brought the native process count from 1 to 0,
and the next job ran; tests also cover first-in-first-out order, never more than one active comparison,
a worker failure and a cancellation releasing the queue, shutdown recording waiting jobs as canceled, and
every kind of change invalidating the baseline. Not done: the page still follows a single job (history and
queue positions belong to chunk 18), and the baseline cache does not survive a restart.

**Done criteria:** a burst of rolls stays within the configured CPU/queue budget. Changed talents, gear, settings, or engine invalidate affected cached results. Cancellation and worker crashes release the queue for subsequent jobs.

**Depends on:** 13, 14.

## Keep WoWSims current without breaking active sims

### 16. Discover and build upstream updates

Add version pinning, check-now, and upstream checks on service startup and every six hours. Fetch a changed official commit into a separate staging directory and build a candidate worker using the recipe from chunk 02. Record logs, revision, matching data/schema, and checksum. Keep failed checks/builds visible without replacing the active engine.

**Status (2026-11-02): replaced by a lighter design, because NeedSim is personal software shared with a few
friends.** There is no background updater, staging build or runtime engine switching. An engine bump is a new
release: the maintainer pins the revision, regenerates the derived data, runs the tests (the Fury and Arms
provenance and parity tests are the compatibility alarm) and publishes. Friends install it with
`needsim update`, which checks the release against an ed25519 signature, installs it side by side and
switches only after the new version has started once; `needsim update --rollback` returns to the previous
one. See [RELEASING.md](RELEASING.md). Not built: periodic or automatic update checks, an update status
panel (chunk 18), and tooling that automates the pin bump (the procedure is documented).

**Done:** a test revision is discovered and built separately while the installed engine remains usable. Offline/network/build failures back off and preserve the active version. A version pin prevents automatic activation.

**Depends on:** 02, 03, 15.

### 17. Validate updates, activate, and roll back

Run worker capability and known-input checks before activation. Accept legitimate tuning changes while rejecting incompatible mappings or invalid results. Activate a compatible candidate for new jobs, retain old workers for running jobs, and provide rollback to the previous working version.

**Done:** tests cover a successful update, a schema-incompatible candidate, a failed smoke sim, and an update during an active comparison. Each job uses one consistent worker/data version and retains its revision for reproduction.

**Depends on:** 16.

## Finish the user workflow and release

### 18. Finish dashboard settings and history

Add first-run engine setup, Warrior rotation and encounter presets, buffs/consumables, quality/CPU controls, history, import/job diagnostics, and engine update/rollback status. Make every result show its comparison assumptions and uncertainty. Keep automatic updates visible without interrupting routine use.

**Status (2026-11-02): scoped down and partly implemented.** Done: a history of earlier comparisons
(`GET /api/v1/comparison-jobs` lists the newest 20, `GET /api/v1/comparison-jobs/{id}` opens one; the page
has a History section whose entries re-open a stored result, which survives restarts), rotation and preset
selection with each result showing its assumptions and uncertainty, cancel, and an engine/version line
via `/healthz`. Not built, because this is personal software: a first-run engine setup (the package ships its
engine), buffs/consumables and encounter editors, quality/CPU controls in the page (they are `serve` flags),
and an update-status panel (updating is the `needsim update` command).

**Done:** a user can configure the service through the dashboard, inspect old results, identify invalid/incomplete or unsupported pasted exports, and change engine/update settings without editing files.

**Depends on:** 14, 15, 17.

### 19. Package Linux, Windows, and the addon

Produce the Forever addon ZIP and native service packages. Include or document the exact engine build prerequisites, application-data locations, manual startup, and optional user-session startup. Cover the copy/paste workflow and common Wine/Proton installations. Preserve dependency licenses and WoWSims attribution.

**Status (2026-11-02): implemented for Linux and Windows 64-bit, distributed through signed releases in a
private GitHub repository** ([RELEASING.md](RELEASING.md), [the friends' guide](FRIENDS.md)).
`go run ./scripts/release` builds one zip per platform with the service, the prebuilt engine and its locked
data, the addon, the guide, and a NOTICE with the license of every linked Go module and the WoWSims license.
Checked: unpacking the Linux zip and starting it from another directory with no flags gives a real
comparison; a real update, hand-over, rollback and refusal-while-running cycle with real binaries against a
local stand-in for the GitHub API; the Windows package's contents; and the Windows package under **Wine**
(starts, finds its engine, same result). **Not checked:** real GitHub, real Windows, macOS (unsupported).
Not built: installers, optional start at login, Wine/Proton setup notes for the game itself.

**Done:** clean-install instructions work on both operating systems, packages contain the expected files, and version/build information is accessible. Document which Windows checks were actually run rather than treating cross-compilation as runtime certification.

**Depends on:** 17, 18.

### 20. Run the live-client release checklist

Exercise the packaged workflow on Linux and Windows with real Forever rolls, character changes, several retained exports, UI scaling, combat/loading transitions, full-payload clipboard transfer, clipboard-button denial, invalid/repeated pastes, a service restart, offline operation, and an engine update. Measure export-window readiness, import-to-queue, and simulation latency separately.

**Status (2026-11-02): prepared, not run.** [LIVE_CHECKLIST.md](LIVE_CHECKLIST.md) lists every check that
needs the real game or a real Windows machine, with which ones are already covered on Linux, a Windows-only
section for the maintainer to run, and the measurements to record. Every item is unverified until it is run.

**Done:** publish the tested client builds, validated Warrior configurations, observed performance, and remaining limitations. Any untested platform/client behavior remains marked unverified.

**Depends on:** 19 and access to the actual game on both platforms.

## Support every WoWSims class and spec

Scope widened 2026-11-02: support every class and spec WoWSims Forever supports,
not only Warrior DPS. Item coverage (chunk 13) and enchant/effect labeling are already
class-independent in intent; what follows is the per-class work. Chunks 14–20 do not
depend on it and may proceed in parallel. At the pinned revision the engine registers
Druid (balance, feral cat, feral bear, restoration), Hunter, Mage, Paladin (holy,
protection, retribution), Priest (shadow, healer), Rogue, Shaman (elemental,
enhancement, restoration), Warlock and Warrior (DPS, protection). Only 9 specs ship a
rotation (APL) file upstream; the rest use options built into the engine, so each
spec needs its own audit.

Warrior assumptions to remove, found by survey: the protocol's `Warrior` options block
and `validate.go`; `worker/job.go` (`ClassWarrior`, `DpsWarrior`, stance options);
`worker/export.go` (Fury-only Bloodthirst check, `warrior.v1.json` talent mapping,
dual-wield weapon rules, Warrior weapon skills); the catalog's `allowsWarrior` class
filter; the Warrior-only addon collector (`addon/NeedSim/Warrior.lua`); the dashboard
rotation/preset choices; and the pinned lock's Warrior reference files.

### 21. Generalize the core for any class

Replace the Warrior-specific protocol block with a per-class options object and a
class/spec registry shared by the protocol, adapter and worker. Make item eligibility
class-aware (class allowlist, armor proficiency, weapon types and skills, dual wield,
two-handers, shields, relics/wands/thrown in the ranged slot). Generate each class's
talent mapping from the pinned `ui/sim/talents/trees/<class>.json` with a script,
instead of hand-writing `warrior.v1.json`. Detect the spec from the talents, and keep
rotation selection explicit. Warrior behavior must stay identical (the existing
fixtures and real-engine tests are the regression suite).

Prior art to reuse, MIT-licensed with attribution: the official WoWSims exporter addon
(`github.com/wowsims/exporter`, read 2026-11-02 at commit `00ddbb8`) already supports
WoW Forever for all nine classes. Its `tools/gen_forever_talents.py` generates a
TraitDefinition-ID table in engine tree order from a `wowsims/forever` checkout, its
`Flavors/Forever/Flavor.lua` maps each class and highest-point tree to an engine spec
directory (for example `priest/healer`, `hunter/dps`), and its tests replay the engine's
preset talent strings through the export. The Warrior order in our `warrior.v1.json` is
identical to its table, from an independent source and a different engine commit.
It does not export weapon skills, faction-independent class options (such as Battle Shout
rank 7), snapshot completeness, or a loot candidate, so those remain ours.

**Status:** **partially implemented** (2026-11-02). Done: a spec registry
([`worker/specs.go`](../worker/specs.go)) naming every recognized spec of all nine classes
with its native player field, engine spec, talent tree and the chunk that will verify it;
only Warrior Fury was `Verified` here (Arms joined in chunk 23). Export conversion resolves the class and the explicit
rotation through it, and refuses a recognized-but-unverified spec ("Mage fire is recognized
but not verified yet (planned in chunk 24)") or an unknown name. Spec detection
(`specsByTalents`) returns candidates, never an answer: ties identify nothing, and Feral
Druid yields cat and bear. Native-job validation, item and enchant eligibility
(class allowlist, armor proficiency, weapon types, dual wield, ranged types) and talent
conversion all take the class from the registry. Talent mappings for all nine classes are
generated by `go run ./scripts/talent-mapping` and class equip rules by
`go run ./scripts/class-capabilities`, from the pinned source; tests regenerate them and
require equality with the committed files. Warrior Fury's native input is locked by golden
files and unchanged.

Talent order was verified against the engine itself, not only the UI tree files: for all
nine classes, the spell at each flattened position of the mapping equals the
`talent_spell_id` of the proto field the engine's `FillTalentsProto` reads at that position,
and the first two tree sizes equal the engine's `TalentTreeSizes` (Priest declares 18 for a
last tree whose proto and UI both hold 17; the last size is never used as an offset). The
official exporter addon, which was generated from a different engine commit (`b70888a`; our
shallow checkout cannot order the two), disagrees with our tables for Druid (feral tree
order), Hunter (beast mastery tree order) and Paladin (talent content); the other six
classes are identical. Such differences are exactly why conversion stays keyed by definition
ID against the pinned trees: a string built from another commit's table would be misread.

Not done, deliberately: the protocol keeps its Warrior-only `warrior` options block and
version 1 (chunk 22 adds what other classes need), the Fury preset builder (moved behind the registry in chunk 23) was still
written for Fury when this chunk landed, and no other spec had an
options converter, rotation or reference run (chunks 23–25). The race table still holds
the eight classic races; the engine's class tables also list two Skyborne races whose
Forever client IDs are unknown, so they are refused. The v2 chest rule now follows the
class armor table (a Warrior may compare a cloth chest); the legacy v1 comparison is
unchanged.

**Remaining inside this chunk:** nothing: the Fury preset builder moved behind the registry
with Arms (chunk 23). Beyond it, chunks 22–25 add the addon collectors and the per-spec options,
rotations and verification.
**Depends on:** 13.

### 22. Addon collectors for every class

**Status:** **implemented locally; live client unverified** (2026-11-02). One generic collector
([`addon/NeedSim/Character.lua`](../addon/NeedSim/Character.lua)) reads talents, professions and
weapon skills for all nine classes, with a per-class options table (`NS.ClassOptions`) holding only
the Warrior's Battle Shout probe. The addon no longer marks non-Warriors `warrior_only` unsupported,
which used to stop every other class before the worker could say what it plans: a Mage export is
now a complete snapshot that the worker answers with "recognized but not verified yet (planned in
chunk 24)". Warrior output is byte-identical (golden files compare the Lua `--reference`,
`--reference-roll` and `--export` output), the Go contract test runs all nine classes through the
Lua export, the decoder and `ConvertExport`, and a second test keeps the addon's weapon SkillLine
list equal to the worker's. Jewelcrafting (SkillLine 755, from the official exporter's table) is
accepted and left out of the native professions, because the engine has no such profession.

The protocol is unchanged (v1, the `warrior` block only): a spec chunk adds a typed block next to
it when it needs one, rather than a free-form map. The addon README classifies each engine option
as character state or a simulation assumption for chunks 23–25. **Wands are not collected**: no
pinned source gives their client SkillLine ID. The Forever client is not released, so every client
API assumption stays provisional; the new checks (all nine classes, Jewelcrafting, Wands) are on
the addon's live checklist.

**Depends on:** 21.

### 23. Melee and ranged physical DPS

**Status:** **partially implemented**. **Warrior Arms, Rogue and Hunter are verified** (2026-11-02). Remaining:
Retribution Paladin, Enhancement Shaman, Feral Cat Druid.

**Hunter** offers all five upstream APLs as rotations (`default`, `clean_weave`, `melee`, `turret`, `turret_hawk`), each pinned by
checksum in its own `hunter-<apl>.v1.provenance.json` with `p1` gear, upstream's `DefaultMMTalents`, `DefaultOptions` and
`DefaultConsumables`, Orc, Engineering and Blacksmithing, a 12 yard start and a 250 ms reaction time (copied from the template by the
converter, like Rogue's). Evidence (Linux): `default` and `clean_weave` reproduce the DPS upstream recorded in
`sim/hunter/TestHunter.results` (371.6043, 20 iterations, no buffs); `melee`, `turret` and `turret_hawk` have **no recorded upstream
run** (they are upstream's own UI preset APLs, run unchanged). The `melee` reference follows upstream's own "SV Melee" build
(`presets.ts`): P1 Dual Wield gear, the Survival melee talents, a Raptor pet, a 5 yard start and both weapons sharpened (429 DPS,
against 211 when it was wrongly run on the ranged P1 gear at 12 yards). The melee APL is a melee-weapon rotation, two one-handers or a two-hander,
and the converter places no restriction on that. The converted export (hand-built from `p1`, see below) matches each
reference job exactly once the export's own gear, talents and hunter options are laid over it. Ammunition, quiver and pet are **read from the client** (user decision 2026-11-02): the addon sends the ammo-slot
item, the four bag-slot items and the summoned pet's family name; the worker maps arrows and quivers by item ID (the fastest quiver
applies), maps English pet family names, and **refuses** a localized family name it cannot match. Ammunition the engine does not model (a gun's
shot, e.g. Light Shot, item 2516) is simulated as the engine's usual arrow, Thorium Headed, unless the person picks another arrow on the dashboard, and **said in the result** (see "Run assumptions" below). A pet is assumed out the whole fight (`petUptime` 1); Cobra Reflexes, Pet Aggression and attack-speed passives
are not collected and stay untrained. The slot numbers and calls are unverified until the live checklist. Both presets exist. Not
covered: the converter does not support `p1`'s random-suffix ring (supported since the suffix change below, so the test export carries it) and its main-hand two-hand enchant 2646 (supported since the enchant-kind change below); a
Cat pet lowered DPS in our run (450.9 vs 461.7), which is the engine's result and has not been investigated.

**Rogue** (assassination, combat, subtlety) uses upstream's one `default.apl.json`, pinned by checksum in
[`rogue.v1.provenance.json`](../worker/fixtures/rogue.v1.provenance.json) with `p1_muti` gear, upstream's
`DefaultTalents`, empty `RogueOptions`, upstream's `DefaultConsumables` (including both poisons) and the
`reactionTimeMs: 100` upstream's generator sets. Evidence against the pinned engine (Linux): at upstream's own
settings (20 iterations, seed 101, 60 s, no buffs) the reference job reproduces the DPS recorded in
`sim/rogue/TestRogue.results` exactly for all three upstream talent sets, for both Human and Orc
(Orc: 267.40712 / 192.20553 / 264.8065). The converted export (real item database; [`rogue-export.v1.json`](../fixtures/rogue-export.v1.json) is built by hand from upstream's `p1_muti` gear, with placeholder `tree_id`/`node_id` values, not produced by the addon) gives the same
DPS and deviation as the reference job; the poisons change the result (358.8 vs 314.1 DPS without them); and a real weapon candidate
runs through both hand placements. Rogue has **no unbuffed preset** (user decision 2026-11-02): the poisons
are consumables and would be dropped silently. The spec is chosen by the explicit rotation name; no talent is
required, since upstream does not gate the APL on one. Not covered: enchant/imbue differences from the
reference (the converter keeps the exported enchants, and poison choice is the reference's), Rogue-specific item
effects beyond what the engine registers (labeled as for Warrior), and everything in-client.

Arms is built from upstream's own `dps_test.go` configuration: gear `p1_arms`, the upstream
`DefaultArmsTalents` string (`30325213132515201-0505-2`), the pinned `arms.apl.json`, the test's
options and consumables (including its off-hand imbue on an empty off hand, kept verbatim so the
fixture matches an upstream run), and the same target, encounter, iterations and seed as Fury.
[`warrior-arms.v1.json`](../worker/fixtures/warrior-arms.v1.json) records checksums of its three
source files in its provenance file; an engine-gated test checks them against the cached source.
Evidence against the pinned engine (Linux): converting a saved Arms export gives exactly the
same DPS and standard deviation, at the same seed, as an independently saved native configuration
([`warrior-arms-export-baseline.v1.json`](../worker/fixtures/warrior-arms-export-baseline.v1.json));
a real two-hander (Bastard Sword) replacing the Arcanite Reaper runs in the main hand only;
golden files lock the Arms native input as they do Fury's; and the browser workflow imports a
real Arms export. Arms and Fury share the native `dpsWarrior` field, so the spec is chosen by
the talent string (the verified spec whose required talent, Mortal Strike or Bloodthirst, is
present). The Fury builder (template, presets, options) now lives behind the spec registry, which
closes the remaining item of chunk 21, and the weapon-skill maps come from the engine.

Each remaining spec needs: rotation fixture or documented engine default, one reference comparison
matching an equivalent upstream run, spec detection, and its weapon and off-hand rules. Other
two-handed melee builds (Retribution, Enhancement, Feral) will reuse the two-hander placement.

**Depends on:** 21, 22.

### 24. Caster DPS

Mage, Warlock, Shadow Priest, Elemental Shaman, Balance Druid, with the same per-spec
verification. Their ranged slot holds wands and relics, which chunk 21 must model.

**Depends on:** 21, 22.

### 25. Tanks and healers

Protection Warrior, Protection Paladin, Feral Bear Druid, and the healing specs (Holy and
Discipline Priest, Holy Paladin, Restoration Druid and Shaman). Their results are not
DPS: tanks need threat and survivability, healers need healing output and mana. **Open
decision before starting:** which metric each role compares, and how the dashboard words a
verdict that is not "more DPS". Results for these specs must say what they measure.

**Depends on:** 23.

## Suggested execution order

Chunks 01–05 provide a real local comparison with a minimal browser view; 06–08
have local implementations with live acceptance pending, and 09–12 (copy window,
paste/validate panel, import API, dashboard import) are implemented locally, giving
the complete Sim-button copy/paste workflow. It must be confirmed in the real client
before the updater or packaging work (blocked until Forever is released).
Follow with 13–15 for item coverage and reliable job handling, 16–17 for automatic
engine updates, and 18–20 for complete setup and release validation. Chunks 21–25
(every class and spec) build on 13 and can run alongside 14–20; 21 is the gate for the rest.

The backend, request mapping, and transport can be developed with fixtures here. Live Forever API behavior and full Windows runtime behavior require their respective environments; those checks are explicit deliverables, not assumptions.

## Rotations are never restricted (2026-11-02)

Decision: a rotation is only the choice of upstream APL. The converter no longer requires Bloodthirst for Fury or
Mortal Strike for Arms, and no longer demands dual wield for Fury or a two-hander for Arms (there is no Titan's Grip
or two-handed Fury APL upstream; at the pinned revision Warrior has only `arms` and `fury`). Only the game's own rules remain,
read from engine data: what the class can wear or wield, whether the spec can dual wield, and no off hand beside a two-hander.
Candidate weapons are placed by what they are and what is held: a two-hander takes the main hand and empties the off hand
(both displaced weapons are reported); with a two-hander held, a one-hander takes the main hand and the off hand stays empty.
Not modeled: re-pairing a one-hander with a new off hand when a two-hander is displaced.

## Enchant kinds (2026-11-02)

The converter used to accept only "Normal" and "Kit" enchants, a leftover from before it knew what weapon an item was. It now accepts
every kind and applies the engine's own fit rule (`enchantRowAppliesToItem` in `sim/core/database.go`) to the item: two-hand enchants need
a two-hander, staff enchants a staff, shield and off-hand enchants exactly shields and off-hand items, ranged enchants a bow, crossbow or
gun, and anything else must not sit on a ranged item (a wand is allowed). Still refused: enchants that need a profession, enchants
restricted to another class, and an enchant that does not fit its item. `p1`'s main-hand 2646 now converts, and the Hunter export
matches its reference to the last digit with it. Suffixes are unchanged and still refused.

## Random suffixes (2026-11-02)

Items with a random suffix ("of Agility") are now accepted. The link's suffix field is read as the engine's own suffix ID, exactly as the
official WoWSims exporter sends it (`random_suffix` straight from the link), and goes to the engine as `randomSuffix`. The converter
accepts it only if the engine database lists it among the item's `random_suffix_options` (87 suffixes in the pinned database, IDs 12718-13199)
and refuses a negative or impossible suffix, or a suffixed item whose link carries none, because the engine **panics** on an unknown suffix
(`No random suffix with id`) and would simulate a plain item for a missing one. Dropped items carry their suffix into the comparison
(`random_suffix` on the candidate); the same item with another suffix is a different item. Every suffix used in a comparison, on the candidate or
on the displaced item, is labelled `suffix_unverified`: **no real Forever link has confirmed that the game's suffix number is the engine's**, which
is the official exporter's assumption too. Evidence: a Hunter export carrying the real p1 ring (Selenium Loop of Agility, 12728) converts and matches
the reference; two different suffixes on the same ring simulate to different DPS (467.5 vs 468.5). Live check: compare a real in-game link's suffix to the
engine's table (`docs/TODO_LATER.md`).

## Fight and buff options (2026-11-02)

A comparison can now carry the person's own assumptions instead of the preset's fixed ones: fight length (1-600 s), iterations (3-100000) and
which raid buffs, party buffs, blessings/self buffs and target debuffs are up. They travel as one `options` JSON query parameter on
`/api/v1/imports` (and as `ExportSettings.Options` in the worker), and are written into the native request: `encounter.duration`,
`simOptions.iterations`, `raid.buffs`, `raid.parties[0].buffs`, the player's `buffs` and `raid.debuffs`. The offered switches are not a list we wrote: they
are the boolean fields of the engine's own `RaidBuffs`, `PartyBuffs`, `IndividualBuffs` and `Debuffs` messages, read from the pinned schema
(`GET /api/v1/run-options`, also returning the "engine test suite buffs" package, upstream's `FullBuffs` without its valued entries). Valued
fields (Battle Shout rank, totem ranks, spell-power amounts) are not offered yet. Names are validated against that schema, sorted and de-duplicated
before the identity fingerprint, so the same choices are the same submission and other choices for the same request are a conflict. The options are retained
on the job (`import.options`), shown with the result ("Assumptions: ..."), and part of the baseline cache key through the native input.
Evidence (Linux, real engine): the Hunter reference goes from 468.5 to 778.6 DPS with the test-suite buffs; a 180 s fight with 200 iterations applies and
changes the result; a full service run (HTTP import with options, real catalog, real engine) completes. The dashboard controls are untested in a real browser.
Not covered: target level, armor and other target settings; consumables beyond the two presets; valued buffs; per-spec buff defaults.

## Ability breakdown (2026-11-02)

Every result now carries `abilities`: the engine's per-source damage for the run, largest first (at most 60 rows). Each row has a name, kind
(spell, item, other), the pet it belongs to if any, per-fight averages of casts, hits, crits and misses, and the DPS it adds. The dashboard shows, under the placement
table, a "Where the difference comes from" table that sets the current gear against one placement of the item, source by source, with a totals row.
Only damage dealt to the encounter's targets counts, because the player's actions also land on other units (a self-damaging explosive), which the reported DPS
leaves out; with that rule the rows add up to the reported DPS (429.4 = 429.4 for the Hunter melee reference, and the same for the Rogue and Fury references).
Names come from the pinned spell store (`Names`, checksum-checked), the item database and, for consumables, the identifiers of the engine's
consumables table (display only, not checksum-pinned). Auto attacks are worded from their hand tag (14 main hand, 15 off hand). Results saved before this
change have no breakdown and the section stays hidden. Not covered: threat, healing and damage taken (the same result holds them; tanks and healers need
them in chunk 25), buff and aura uptimes, resource use, per-ability crit rates (the engine's `hits` may exclude crits; raw counts are shown instead), a browser test of the
table (its logic was exercised with a stub DOM), and the noise in single-ability differences at 100 iterations.

## Ranged-slot candidates (2026-11-02)

A dropped bow, gun, crossbow or thrown weapon (`INVTYPE_RANGED`, `INVTYPE_RANGEDRIGHT`, `INVTYPE_THROWN`) is compared in the ranged slot, one placement
(`ranged`). It must be a ranged type the class can use (the engine's class rules), have a weapon skill the engine models, and the export must report that
skill's base rank (a missing one is never assumed 300). As with every candidate, it arrives bare: the worn weapon's scope or other enchant is dropped with it. Wands and relics
(librams, idols, totems) are refused: wand skill IDs are unknown until the live client and relics have no weapon skill; both belong to the caster chunk. A Hunter changing
between an arrow weapon (bow or crossbow; crossbows take arrows in Forever, per the user) and another kind such as a gun gets an `ammo_unverified` note on the result: the engine adds the reported ammunition's damage to any ranged weapon, so it may
credit arrows a gun could not fire (guns fire shot, per the user); nothing is changed in the run. Evidence (Linux, real engine): a real Heavy Crossbow, Hornwood Recurve Bow and Ornate Blunderbuss
run against the Hunter export, in the ranged slot, with ability breakdowns; only the crossbow-to-gun style change carries the note. Not covered: a real shot table (the engine has arrows only).

## Run assumptions (2026-11-02)

Each result now carries `assumptions`: what the run takes for granted about the character that the engine cannot model or the export cannot say. They are listed with the
other notes under the placement table. For a Hunter they are: ammunition the engine does not know is simulated as no ammunition, so every DPS is lower by its
damage (a gun's shot, e.g. Light Shot, item 2516, because the engine has arrows only: 450.6 against 468.5 DPS for the same Hunter on arrows); and a pet is assumed out for the whole fight and untrained
(no Cobra Reflexes, Pet Aggression or attack-speed passives). Arrows and no pet say nothing. This replaces the earlier refusal of unmodeled ammunition, in line with passing items to
the engine and labelling what it leaves out. The mechanism is per specialization (`Assumptions` on the spec), so other specs can state theirs.

## Shot as arrows (2026-11-02)

The engine gives a gun the same ammunition damage as a bow (`sim/hunter/hunter.go`: "A gun is taken to fire them too, so no bullets are kept beside them") and has no table for
shot. Following the user ("make guns use arrows and quivers, there is always a shot equivalent of an arrow"), ammunition the engine does not know is now simulated as the
engine's usual arrow, **Thorium Headed**, and not as no ammunition. A new dashboard choice under "Fight and buffs" (`ammo` in the run options, validated against the engine's nine arrows)
lets the person pick the tier their shot matches; it replaces whatever the game reported and is said in the result. We hold no shot damage values, so the default is not
matched to the shot's own tier (the pinned data lacks them and Wowhead's pages could not be read), and the result says so. Evidence (Linux, real engine): shot as
the default arrow gives the same DPS as Thorium Headed Arrows (the run is identical), and choosing Rough Arrow lowers it.

## Pet training (2026-11-02)

A Hunter's pet training is now read from the game instead of assumed untrained. When a pet is out, the addon asks the pet's spell book (`C_SpellBook.IsSpellKnown` with the pet bank) about
the spells the engine's data names: Cobra Reflexes (25077), the five Pet Aggression ranks (6311, 6314-6317) and the nine Faster or Slower Attack passives a creature carries (1263099-1263114).
It reports `pet_training`: Cobra Reflexes taught or not, the highest Aggression rank (0-5) and the first attack-speed passive found (0 for none). The worker passes them as
`cobraReflexes`, `petAggression` and `petAttackSpeed`, refuses a passive it does not know, and ignores training for a Hunter without a pet. The lists are written twice (addon and
worker) and a Go test requires them equal. Without `pet_training` (an older export) the pet stays untrained and the result says so; with it, the result says the training was read from the
spell book and is unverified in the live client. Evidence (Linux, real engine): a Raptor with Cobra Reflexes, Aggression 5 and Faster Attack II gives 469.3 DPS against 458.2 untrained. The bank argument
(`Enum.SpellBookSpellBank.Pet`, else the classic `true`), whether passives show in the pet's spell book at all, and the spell IDs as the client learns them are all unverified until the live checklist. Not covered:
the pet's own level and happiness, its talents, and which abilities it casts (Growl, Dash and Cower are the engine's concern).
