# WoW Forever loot simulation

Status: implementation plan. Updated 2026-10-30.

Implementation progress: chunks 01–05 are complete. The service exposes health,
export validation, native worker simulation, and ordinary chest comparisons with
structured results and execution limits. A local dashboard imports the genuine
Warrior comparison fixture and shows live job states and results. Export-to-engine
mapping and the addon have local implementations in chunks 06–08; live Forever
acceptance remains pending. The QR prototype formerly built as chunks 09–11 is
superseded by the copy/paste workflow specified below. Those chunk numbers now
describe replacement work: chunks 09 (copy window), 10 (paste/validate panel)
11 (import API) and 12 (dashboard import and progress) are implemented locally, and 13 is
partly implemented (chest, rings, trinkets and weapons with effect-support
labels). Chunk 21 (a registry and generated class data for every class and spec) is partly done,
chunk 22 has the addon collect every class (live client unverified), and chunk 23 has verified Warrior Fury and Arms, Rogue (all three trees) and Hunter (five upstream APLs). The QR code was
removed on 2026-11-01 (last present in commit `f79ae93`).
Settings and persistent history also remain planned. See the [dashboard guide](../dashboard/README.md),
[worker contract](../worker/CONTRACT.md), and [engine build guide](../worker/README.md).

For the task-by-task build order and completion checks, see [implementation chunks](IMPLEMENTATION_CHUNKS.md).

## Product goal

Pressing a separate Sim button beside the loot-roll choices in WoW Forever captures the dropped item and the character's current equipment, then opens a window containing the complete export text. The player copies it, pastes it into the local browser dashboard, and selects **Import & simulate**. The local service validates the export, runs WoWSims Forever, and updates the dashboard. Sim leaves the roll open and casts no loot vote; Need, Greed and Pass remain independent and never start simulations. Regular engine updates run automatically inside the service.

The normal workflow is **Sim → Ctrl+C → paste into the dashboard → Import & simulate**. One complete text block transfers one request, regardless of how many screenshots the old transport needed. Results update automatically after submission. If the client restricts required data or displaying the window during combat, the addon explicitly marks the snapshot incomplete or defers showing the already captured text; it must not silently replace the clicked character snapshot with a later one. This behavior must be verified in Forever.

## Agreed scope and initial assumptions

- Support Linux and Windows. WoW and the service run on the same computer; the player transfers an export through the system clipboard to the local dashboard.
- Replace QR rendering, screenshots, folder watching, and multipart reassembly with a copyable addon window and a dashboard paste/import flow. QR transport is no longer part of the intended product or release acceptance.
- Use the official `wowsims/forever` engine, rather than writing a new combat simulator.
- Validate Warrior DPS first, then expand to every class and spec WoWSims Forever supports (scope widened 2026-11-02; see chunks 21–25 in the [implementation chunks](IMPLEMENTATION_CHUNKS.md)). Until a class or spec has its own verified chunk, it stays explicitly unsupported. Use a level-60 Fury reference fixture for the first integration test; export the player's actual talents and provide a selectable Warrior rotation preset. Add verified Arms coverage after the first fixture works. This is a reference case, not a claim that every Warrior build is already validated.
- Build a local browser dashboard for results and configuration.
- Export a class-independent character snapshot, but initially enable simulation only for explicitly validated Warrior configurations.
- Check upstream for engine updates on startup and every six hours by default, with manual check, pause, and version pin controls.
- Compare the dropped item against equipped items. Whole-bag gear optimization and lower-level engine development are later scope. Healing and tank metrics are now in scope for the all-classes work but need a decision on what to compare (see chunks 24–25); other classes and specs are chunks 21–25.

## Findings that affect implementation

Forever uses the modern Mainline API family, but has client-specific differences in talents, specializations, and interface numbering. Capability checks and actual Forever testing are required; identifying it as Retail is insufficient. The community's [measured Forever API baseline](https://github.com/Thunderz96/forever-addon-kit) is a starting point, not a guarantee about the current client.

The multipart prototype moved a 5,184-byte synthetic Warrior export through 14 JPGs. That screenshot count makes the original transport unsuitable for the desired workflow. The addon already has a copy window for manual exports; extend that foundation to Sim clicks and provide a direct paste destination in the dashboard.

WoWSims Forever exposes a [Go simulation API](https://github.com/wowsims/forever/blob/master/sim/core/api.go), [request schemas](https://github.com/wowsims/forever/blob/master/proto/api.proto), and [build targets for local executables](https://github.com/wowsims/forever/blob/master/makefile). The upstream [Releases page](https://github.com/wowsims/forever/releases) currently has no releases, despite download links in its README. The updater must support building a worker from an exact source commit rather than depend on those links.

The inspected engine currently declares [character level as a constant of 60](https://github.com/wowsims/forever/blob/master/sim/core/constants.go). The service must reject unsupported levels explicitly. Changing one constant is not sufficient to establish correct leveling simulation.

## Architecture

1. A Lua addon caches each loot roll, adds a separate Sim button to its card, and collects a character snapshot when Sim is clicked.
2. It serializes the immutable request and opens a window with the complete text focused and selected for copying.
3. The player pastes the text into the dashboard; a Go service validates and imports the complete request when **Import & simulate** is selected.
4. A versioned adapter combines the snapshot with the user's simulation settings and produces WoWSims requests.
5. An isolated WoWSims worker computes the baseline and each legal item replacement.
6. A local HTTP server pushes job progress and results to the browser dashboard.
7. An update manager builds and validates new engine versions separately, then activates them between jobs.

The service, worker, and dashboard run locally. Network access is needed for installation and upstream updates, not for routine sims after installation. Results do not require a live communication channel back into the addon.

Proposed implementation stack: Lua for the addon, Go for the service and worker adapter, and a small HTML/CSS/TypeScript dashboard served by the service. Reuse the existing v1 JSON export contract for clipboard transfer.

## Addon and exported data

Cache the full item link at loot-roll start, before the roll frame disappears. Add an independent Sim button beside the normal loot choices, verifying the attachment point and layout on the actual Forever client. Sim captures a request without calling or hooking the loot-vote functions or accepting a confirmation dialog. Handle canceled rolls, duplicate clicks, recycled loot frames and replacement loot UIs. Need/Greed/Pass must remain functional and create no simulation requests.

Each request contains:

- Protocol version, addon version, client build, session identifier, unique request identifier, roll identifier, and capture time.
- Character class, race, faction, level, and a stable local character identifier.
- Equipment by explicit game slot, preserving full item links, item IDs, permanent enchants, random properties, and other variant information exposed by the client.
- Candidate item link, parsed item identifiers, and equip restrictions.
- Talent and Legacy selections represented by numeric identifiers and purchased ranks. Convert these to WoWSims' talent representation in the adapter, not using localized talent names.
- Professions and ranks, weapon skills, and any class-specific or seasonal choices required by the validated engine configuration.
- Snapshot completeness and unsupported-data flags, so missing information cannot silently become default equipment or talents.

Capture only inputs the supported simulation actually needs. Audit whether learned spell ranks, temporary weapon effects, and other Warrior settings are required by the engine or supplied by its selected preset. Manual exports may wait for uncached item data with a bounded retry. Sim reads once at the click and marks pending data incomplete; never substitute an empty slot for a failed lookup.

Refresh cached character data after equipment, talent, level, and relevant skill changes. Each roll request refers to an immutable snapshot taken for that request; changing gear after the click must not change a queued comparison. If exact capture is restricted, preserve the clicked request with explicit incomplete markers. Deferring the copy window must not recapture the character or substitute an older complete snapshot.

Expose enable/disable, reopen the last Sim export, reopen a retained request by ID, manual character export, and diagnostic slash commands. Reopening copies the same frozen data and IDs. Package for Forever with verified interface metadata and its supported TOC suffix.

## Copy/paste transfer

Use the existing versioned v1 JSON document as the export text. Preserve session/request IDs, item links, capture time, all character inputs, and completeness/unsupported markers. Keep one full snapshot per request. The initial format is uncompressed JSON; it does not need a QR frame envelope, prefix, compression, or an additional encoding layer.

### Addon copy window

- A Sim click opens the window automatically after the immutable request is captured. Show the candidate item, capture time, request ID, and whether the snapshot is complete.
- Put the full JSON in one scrollable text field, focused and selected on opening. Explain **Ctrl+C, then paste into the local NeedSim dashboard**. Actual copying uses the player's keyboard action; a direct addon clipboard API is not a requirement.
- Support selecting the full text again, closing with Escape or the close button, and reopening the exact export through `/needsim show sim` or `/needsim show <request ID>`.
- Retain separately captured requests when several items are simmed. Display which request is selected and do not silently replace text while the player is copying it; make pending requests accessible by ID.
- Show incomplete/unsupported inputs clearly. If opening must wait for a safe UI state, keep the original request unchanged and explain the delay.
- Accommodate the full contract limit of 256 KiB without silent truncation. An export exceeding the supported limit fails visibly; splitting it into multiple copies is not the fallback.

### Dashboard paste and import

- Place a clearly labeled **Import from WoW** panel on the main dashboard with a large multiline field and the instruction **Paste your NeedSim export here**. Ordinary Ctrl+V must work without extra setup.
- Provide a **Paste from clipboard** convenience button when the browser supports clipboard reading. If access is unavailable or denied, keep the text field usable and tell the player to use Ctrl+V.
- Use one primary **Import & simulate** action. Pasting alone does not start work. Also support Ctrl+Enter from the field to submit.
- The service parses and validates one complete JSON document, checks engine support, and combines it with the selected simulation settings. Only a complete, supported request may enter the comparison queue. Keep `/api/v1/validate` validation-only; use a separate import action for job creation.
- Accept surrounding whitespace, preserve JSON string contents, and reject truncated/malformed text, multiple documents, oversized input, unsupported versions, and incomplete snapshots with readable errors. Keep the pasted text on failure so it can be corrected or replaced.
- On acceptance, show the imported candidate, character/snapshot identity, capture time, request/job IDs, and automatic progress/results. Missing workers and busy/full queues produce visible retry guidance without losing the text.
- Deduplicate by session/request identity. Repeated submission of the same export returns the existing job/result; different content with the same identity is rejected. Deduplication is durable (SQLite, chunk 14). Transport validation alone never establishes engine support.

No screenshot location or filesystem watcher is required for this workflow. The QR commands, automatic capture, screenshot receiver and QR-only dependencies were removed on 2026-11-01; they remain in git history (last present in commit `f79ae93`).

## Local simulation service

Provide a user application that can remain running while WoW is open. Configuration includes the simulation preset, CPU budget, update interval, engine version pin, and history retention. Require no WoW screenshot path. Support Linux and Windows application-data locations, including use alongside WoW running through Wine/Proton.

Persist request metadata, job state, simulation inputs, and result summaries in a local SQLite database. Store engine versions and optional detailed outputs in separate application-data directories. Resume or clearly mark interrupted jobs after restart.

Separate pasted-export parsing/validation, input conversion, and worker execution behind explicit interfaces. Use the upstream CLI if its input/output contract passes the first milestone. If it does not, build a small JSON-in/JSON-out Go worker against the pinned upstream engine. The service must not rely on browser UI automation to run sims.

The adapter must:

- Map game equipment slots and talent identifiers to the exact pinned engine schema.
- Select the configured Warrior rotation and include the user's actual talents and required class settings.
- Apply one consistent encounter, buffs, debuffs, consumables, and enchant policy to all variants.
- Check all equipped items, candidate variants, and required effects against the worker's data and capabilities. Report unsupported inputs explicitly.
- Reject unsupported levels and class configurations before starting a simulation.

Run the current equipment baseline and every legal replacement slot for the candidate. Rings and trinkets need both slots considered; weapon comparisons must respect main/off-hand restrictions, two-handed weapons, and legal equipment combinations. Initially evaluate the candidate as dropped, without silently granting it a new enchant; display this policy with results.

Cache baselines by the complete snapshot, simulation preset, engine commit, adapter version, rotation, and quality settings. Results from different engine versions must never share a comparison. Use controlled random seeds and report iteration count and uncertainty; tiny noisy differences should be labeled inconclusive. A faster preliminary pass may be refined automatically within a configured time/CPU budget after measurements justify it.

Keep a bounded persistent job queue. Start with one active comparison, limit worker CPU threads so the game remains usable, and support cancellation and timeouts. Preserve completed history and identify which request, character snapshot, and engine produced each result.

## Engine updates

Track the official repository's configured ref, initially `master`, by exact commit SHA. The periodic updater is part of the local service; this planning task does not create a scheduled task in the development environment.

For a changed upstream revision:

1. Fetch the revision into a version-specific staging directory, leaving the active version intact.
2. Build the native worker and required matching schemas/data. Audit toolchain, generated protobuf files, and item-database requirements in the first milestone; do not assume a plain `go build` is sufficient. Bundle or document the Linux and Windows build prerequisites.
3. Record the source revision, worker checksum, schema version, adapter version, and build outcome.
4. Run startup, capability, and reference simulation checks. Check statistical validity and expected input mapping; changed DPS values alone are not an update failure because tuning can change.
5. Atomically activate a compatible version for new jobs. Each running job keeps its original worker and data directory until completion.
6. Retain the previous working version for rollback and keep the active version when a download, build, or compatibility check fails.

Pinning disables automatic activation. Include update-now, rollback, last-check time, active revision, pending revision, and readable error information in the dashboard. Back off on network failures and respect upstream rate limits. Continue using the installed version offline.

If future upstream releases provide compatible native artifacts, add an artifact install path while retaining the verified source-build fallback. Changes to our addon, protocol, or service remain separate from engine updates.

## Browser dashboard

Serve a local page bound to loopback. Make the paste/import panel easy to find on the main page. Show service/worker health, active worker revision, update status, and the latest imported request. The dashboard receives job updates automatically through server-sent events or an equivalent local connection.

For each comparison show the item and proposed replacement slot, baseline DPS, candidate DPS, absolute/percentage difference, uncertainty, progress, and completion time. Show the selected encounter and rotation and provide a history/detail view with the input snapshot and engine revision for reproduction. A Warrior DPS comparison describes damage under the selected settings, not a tank survivability recommendation.

Provide clear states for waiting for an export, validating, queued, running, complete, inconclusive, unsupported, failed, and canceled. Do not present an unsupported or incomplete character as a valid DPS result. Use readable messages such as "Paste your NeedSim export here", "The export is incomplete; copy it again", or "This engine does not support level 30" where applicable.

Settings cover encounter duration and target profile, buffs/consumables, Warrior rotation, CPU/quality budget, update behavior, and local history. Validate local API mutations against unexpected web origins and keep job/configuration access local. No account or cloud upload is required.

## Delivery milestones

### 1. Prove local WoWSims execution

Pin one official upstream commit and build a working native worker for Linux and Windows. Audit native CLI behavior, data generation, talent mapping, available Warrior presets, and supported levels. Produce a level-60 Fury reference request and compare the worker's result with the same upstream configuration.

Done when a known request can be run repeatedly on both platforms with structured output, a recorded revision, and documented build requirements. Confirm that any differences fall within the expected simulation error before proceeding.

### 2. Prove Forever-to-service transport

Extend the addon copy window to Sim-button requests using cached roll item data, and add the dashboard paste/import panel. Exercise full realistic exports, large payloads, UI scaling, selection/copy behavior, invalid/truncated pastes, duplicates, and combat/loading transitions. Verify ordinary paste even when browser clipboard-button access is unavailable.

Done when Sim opens the correct frozen request, one copy/paste imports the full request, and repeated submissions do not create duplicate jobs. Copying needs no reload, file save, or multiple text blocks. Need/Greed/Pass must create no sim requests. Verify this in the actual client on Linux and Windows.

### 3. Run Warrior comparisons from imported exports

Collect real character data, implement the protocol schema and engine adapter, and connect the persistent queue to the worker. Add slot enumeration, baseline caching, unsupported-input checks, and saved simulation settings.

Done when a real level-60 Warrior's exported baseline and item comparison match equivalent manually configured upstream runs within uncertainty. Include single-slot armor, rings, trinkets, and legal weapon replacement fixtures. Confirm that gear/talent changes create new snapshots and invalidate the appropriate cached baseline.

### 4. Deliver the browser dashboard

Add first-run engine/settings setup, paste/import and job health, automatic progress/results, history, and configuration. Show enough comparison context to reproduce a result and distinguish incomplete or unsupported requests.

Done when a user can launch the service, configure it once, press Sim in WoW, copy the selected text, paste it into the dashboard, select Import & simulate, and see the comparison update automatically. Choosing a loot vote is separate.

### 5. Add automatic updates and recovery

Implement periodic ref checks, staged builds, compatibility checks, activation, version pinning, rollback, and offline operation. Exercise an update while a comparison is running, an incompatible schema change, a failed build, and an unavailable network.

Done when a compatible update becomes active for subsequent jobs and failed updates leave normal simulations working on the previous version. Every result remains reproducible against its recorded revision.

### 6. Package and validate the first release

Ship a Forever addon ZIP, Linux application package/archive, Windows executable package, and setup/troubleshooting instructions. Add optional user-session startup after the manual workflow works. Document the tested WoW builds, validated Warrior configurations, and known engine limitations. Preserve third-party licenses and visible WoWSims attribution.

Done when a clean installation on each supported OS completes setup, copies and imports Sim-button requests, runs local sims, updates the engine, and recovers from a service restart. Measure export-window readiness, import-to-queue, and simulation latency separately on the test machines; publish observed behavior instead of promising a fixed completion time in advance.

## Repository layout

```text
addon/NeedSim/          Forever Lua addon and packaging metadata
protocol/              Request schema, version rules, and transport fixtures
service/               Export import/validation, queue, persistence, HTTP API, updater
worker/                WoWSims integration and build adapter
dashboard/             Browser UI served by the service
fixtures/              Sanitized exports and reference simulation inputs
scripts/               Linux/Windows build and packaging scripts
docs/                  Project plan, setup, compatibility, and troubleshooting
```

## Validation strategy

Use meaningful checks at the boundaries: Lua JSON encoding to pasted-export round trips, full-payload copy/import without truncation, validation and deduplication, game-to-engine input mapping, legal item replacements, known upstream reference sims, and update activation/rollback. Use the same fixtures on Linux and Windows where possible.

Automated checks cannot certify the live client's loot hooks, restrictions, text selection, system clipboard transfer, or UI impact. Maintain an in-game checklist for each supported Forever build, and keep client verification distinct from local tests. All development can proceed with sanitized fixtures, but release acceptance requires an actual Forever copy/paste round trip and a real Warrior export.

The first two milestones determine whether the remaining design is practical. Any lower-level engine work, missing Warrior mechanics, or upstream-breaking changes discovered there should be recorded as concrete scope changes before the broader UI and packaging work.
