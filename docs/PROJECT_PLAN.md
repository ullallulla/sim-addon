# WoW Forever loot simulation

Status: implementation plan. Updated 2026-10-29.

Implementation progress: chunks 01–05 are complete. The service exposes health,
export validation, native worker simulation, and ordinary chest comparisons with
structured results and execution limits. A local dashboard imports the genuine
Warrior comparison fixture and shows live job states and results. Export-to-engine
mapping, QR transport, the addon, settings, and persistent history follow in later
chunks. See the [dashboard guide](../dashboard/README.md),
[worker contract](../worker/CONTRACT.md), and [engine build guide](../worker/README.md).

For the task-by-task build order and completion checks, see [implementation chunks](IMPLEMENTATION_CHUNKS.md).

## Product goal

Pressing a separate Sim button beside the loot-roll choices in WoW Forever starts a local comparison of the dropped item against the character's current equipment. Sim leaves the roll open and casts no loot vote; Need, Greed and Pass remain independent and never start simulations. The addon exports the request through QR images in normal WoW screenshots. A local service decodes the screenshots, runs WoWSims Forever, and updates a browser dashboard. Regular engine updates run automatically inside that service.

After initial setup, clicking Sim is the only simulation action: no copy/paste, UI reload, or browser submission. Results arrive after capture and computation finish. If the client restricts capture or required data during combat, the addon explicitly marks the request incomplete or deferred; it must not silently replace the clicked character snapshot with a later one. This behavior must be verified in Forever.

## Agreed scope and initial assumptions

- Support Linux and Windows. WoW and the service run on the same computer; the service reads that computer's WoW screenshot directory.
- Use the official `wowsims/forever` engine, rather than writing a new combat simulator.
- Validate Warrior DPS first. Use a level-60 Fury reference fixture for the first integration test; export the player's actual talents and provide a selectable Warrior rotation preset. Add verified Arms coverage after the first fixture works. This is a reference case, not a claim that every Warrior build is already validated.
- Build a local browser dashboard for results and configuration.
- Export a class-independent character snapshot, but initially enable automatic simulation only for explicitly validated Warrior configurations.
- Check upstream for engine updates on startup and every six hours by default, with manual check, pause, and version pin controls.
- Compare the dropped item against equipped items. Whole-bag gear optimization, healing metrics, tank survivability, other classes, and lower-level engine development are later scope.

## Findings that affect implementation

Forever uses the modern Mainline API family, but has client-specific differences in talents, specializations, and interface numbering. Capability checks and actual Forever testing are required; identifying it as Retail is insufficient. The community's [measured Forever API baseline](https://github.com/Thunderz96/forever-addon-kit) is a starting point, not a guarantee about the current client.

QR screenshot export is an established transport: [ApplicantScout documents this mechanism](https://github.com/Antrakt92/ApplicantScout-Addon#how-it-works). We will implement our own small protocol and select appropriately licensed QR libraries rather than copy its implementation without reviewing its license.

WoWSims Forever exposes a [Go simulation API](https://github.com/wowsims/forever/blob/master/sim/core/api.go), [request schemas](https://github.com/wowsims/forever/blob/master/proto/api.proto), and [build targets for local executables](https://github.com/wowsims/forever/blob/master/makefile). The upstream [Releases page](https://github.com/wowsims/forever/releases) currently has no releases, despite download links in its README. The updater must support building a worker from an exact source commit rather than depend on those links.

The inspected engine currently declares [character level as a constant of 60](https://github.com/wowsims/forever/blob/master/sim/core/constants.go). The service must reject unsupported levels explicitly. Changing one constant is not sufficient to establish correct leveling simulation.

## Architecture

1. A Lua addon caches each loot roll, adds a separate Sim button to its card, and collects a character snapshot when Sim is clicked.
2. It serializes the snapshot, splits it into QR frames if necessary, renders them, and takes normal WoW screenshots.
3. A Go service watches the configured screenshot folder, decodes complete requests, and stores them locally.
4. A versioned adapter combines the snapshot with the user's simulation settings and produces WoWSims requests.
5. An isolated WoWSims worker computes the baseline and each legal item replacement.
6. A local HTTP server pushes job progress and results to the browser dashboard.
7. An update manager builds and validates new engine versions separately, then activates them between jobs.

The service, worker, and dashboard run locally. Network access is needed for installation and upstream updates, not for routine sims after installation. Results do not require a live communication channel back into the addon.

Proposed implementation stack: Lua for the addon, Go for the service and worker adapter, and a small HTML/CSS/TypeScript dashboard served by the service. Choose and pin the QR encoder and decoder during the transport prototype based on license, correctness, size, and cross-platform packaging.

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

Capture only inputs the supported simulation actually needs. Audit whether learned spell ranks, temporary weapon effects, and other Warrior settings are required by the engine or supplied by its selected preset. Wait for uncached item data with a bounded retry; never substitute an empty slot for a failed lookup.

Refresh cached character data after equipment, talent, level, and relevant skill changes. Each roll request refers to an immutable snapshot taken for that request; changing gear after the click must not change a queued comparison. If exact capture is temporarily restricted, retain the last complete snapshot and explicitly identify any stale or deferred request rather than silently simulate it as current.

Expose enable/disable, QR test, resend last request, manual character export, and diagnostic slash commands. Package for Forever with verified interface metadata and its supported TOC suffix.

## QR protocol and screenshot handling

Use an application-specific prefix and a versioned envelope around compact JSON. Begin with uncompressed data for the prototype; add compression only if realistic snapshots require it.

Every frame carries the session ID, request ID, frame index/count, total payload length, and an integrity digest. Keep a complete character snapshot in each logical request initially, even when it spans multiple images. Avoid a cached-profile/delta protocol until transport reliability is proven.

Measure the worst-case payload before choosing frame capacity. Render a high-contrast QR with a proper quiet zone and integer pixel sizing that survives WoW's JPG output, UI scaling, and common display resolutions. Yield QR generation across frames to avoid visible game stalls.

The addon serializes capture jobs. It waits for the QR to render before requesting a screenshot, handles screenshot success/failure events and timeouts, and hides the QR only after capture completes. It must not mix frames from separate requests. Because the service cannot acknowledge reception to the addon directly, use bounded redundant captures and a manual resend command. Restore any temporary screenshot settings after success, failure, or disable.

The service waits until each image is fully written, reads existing images during startup recovery, decodes in a background worker, and reassembles frames by session and request. Reject incomplete, corrupt, oversized, unsupported-version, or expired requests. Repeated frames must create exactly one logical job, including after a service restart.

Do not remove ordinary user screenshots. Default cleanup applies only to images confidently identified as this project's transport images after their request has been saved successfully; provide a keep-transport-images option for diagnostics.

## Local simulation service

Provide a user application that can remain running while WoW is open. Configuration includes the Forever installation/screenshot path, simulation preset, CPU budget, update interval, engine version pin, and history retention. Support Linux paths, Windows paths, and common Wine/Proton layouts through discovery plus a manual path setting.

Persist request metadata, job state, simulation inputs, and result summaries in a local SQLite database. Store engine versions and optional detailed outputs in separate application-data directories. Resume or clearly mark interrupted jobs after restart.

Separate transport decoding, input conversion, and worker execution behind explicit interfaces. Use the upstream CLI if its input/output contract passes the first milestone. If it does not, build a small JSON-in/JSON-out Go worker against the pinned upstream engine. The service must not rely on browser UI automation to run sims.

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

Serve a local page bound to loopback. Show configured screenshot folder, watcher health, active worker revision, update status, and the latest decoded request. The dashboard receives updates automatically through server-sent events or an equivalent local connection.

For each comparison show the item and proposed replacement slot, baseline DPS, candidate DPS, absolute/percentage difference, uncertainty, progress, and completion time. Show the selected encounter and rotation and provide a history/detail view with the input snapshot and engine revision for reproduction. A Warrior DPS comparison describes damage under the selected settings, not a tank survivability recommendation.

Provide clear states for waiting for QR frames, queued, running, complete, inconclusive, unsupported, failed, and canceled. Do not present an unsupported or incomplete character as a valid DPS result. Use readable messages such as "Waiting for screenshot 2 of 3" or "This engine does not support level 30" where applicable.

Settings cover encounter duration and target profile, buffs/consumables, Warrior rotation, CPU/quality budget, screenshot location, update behavior, and local history. Validate local API mutations against unexpected web origins and keep job/configuration access local. No account or cloud upload is required.

## Delivery milestones

### 1. Prove local WoWSims execution

Pin one official upstream commit and build a working native worker for Linux and Windows. Audit native CLI behavior, data generation, talent mapping, available Warrior presets, and supported levels. Produce a level-60 Fury reference request and compare the worker's result with the same upstream configuration.

Done when a known request can be run repeatedly on both platforms with structured output, a recorded revision, and documented build requirements. Confirm that any differences fall within the expected simulation error before proceeding.

### 2. Prove Forever-to-service transport

Create a minimal Forever addon that renders a test payload and triggers screenshots, plus the local screenshot watcher/decoder. Exercise real JPG files, large multi-frame payloads, UI scaling, corruption, duplicates, service restarts, and combat/loading transitions. Then connect the Sim button using cached roll item data.

Done when one Sim click creates one correct local request without a manual copy, reload, or further submission, and capture failures result in a visible retry or failure state. Need/Greed/Pass must create no sim requests. Verify this in the actual client on Linux and Windows.

### 3. Run automatic Warrior comparisons

Collect real character data, implement the protocol schema and engine adapter, and connect the persistent queue to the worker. Add slot enumeration, baseline caching, unsupported-input checks, and saved simulation settings.

Done when a real level-60 Warrior's exported baseline and item comparison match equivalent manually configured upstream runs within uncertainty. Include single-slot armor, rings, trinkets, and legal weapon replacement fixtures. Confirm that gear/talent changes create new snapshots and invalidate the appropriate cached baseline.

### 4. Deliver the browser dashboard

Add first-run path selection, watcher/job health, automatic progress/results, history, and configuration. Show enough comparison context to reproduce a result and distinguish incomplete or unsupported requests.

Done when a user can launch the service, configure it once, press Sim in WoW, and see the resulting comparison arrive in the dashboard without another simulation action. Choosing a loot vote is separate.

### 5. Add automatic updates and recovery

Implement periodic ref checks, staged builds, compatibility checks, activation, version pinning, rollback, and offline operation. Exercise an update while a comparison is running, an incompatible schema change, a failed build, and an unavailable network.

Done when a compatible update becomes active for subsequent jobs and failed updates leave normal simulations working on the previous version. Every result remains reproducible against its recorded revision.

### 6. Package and validate the first release

Ship a Forever addon ZIP, Linux application package/archive, Windows executable package, and setup/troubleshooting instructions. Add optional user-session startup after the manual workflow works. Document the tested WoW builds, validated Warrior configurations, and known engine limitations. Preserve third-party licenses and visible WoWSims attribution.

Done when a clean installation on each supported OS completes setup, captures Sim-button requests, runs local sims, updates the engine, and recovers from a service restart. Measure capture-to-queue and simulation latency separately on the test machines; publish observed behavior instead of promising a fixed completion time in advance.

## Repository layout

```text
addon/NeedSim/          Forever Lua addon and packaging metadata
protocol/              Request schema, version rules, and transport fixtures
service/               Watcher, decoder, queue, persistence, HTTP API, updater
worker/                WoWSims integration and build adapter
dashboard/             Browser UI served by the service
fixtures/              Sanitized snapshots, screenshots, and reference inputs
scripts/               Linux/Windows build and packaging scripts
docs/                  Project plan, setup, compatibility, and troubleshooting
```

## Validation strategy

Use meaningful checks at the boundaries: Lua payload encoding to decoder round trips, real screenshot decoding, protocol integrity and deduplication, game-to-engine input mapping, legal item replacements, known upstream reference sims, and update activation/rollback. Use the same fixtures on Linux and Windows where possible.

Automated checks cannot certify the live client's loot hooks, restrictions, screenshot timing, or UI impact. Maintain an in-game checklist for each supported Forever build, and keep client verification distinct from local tests. All development can proceed with sanitized fixtures, but release acceptance requires real Forever screenshots and a real Warrior export.

The first two milestones determine whether the remaining design is practical. Any lower-level engine work, missing Warrior mechanics, or upstream-breaking changes discovered there should be recorded as concrete scope changes before the broader UI and packaging work.
