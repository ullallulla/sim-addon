# Releasing NeedSim to friends

This is the maintainer's guide. Friends never need Go, `protoc` or a GitHub account: they get a
zip that contains the service, the prebuilt engine and the addon, and update it with one command.

## How it works

- Releases are built and published automatically by [`.github/workflows/release.yml`](../.github/workflows/release.yml)
  when you push a version tag such as `v0.1.0` (or built locally with `go run ./scripts/release`).
- Each release publishes five files to **GitHub Releases** on the public repository (`ullallulla/sim-addon`):
  - `needsim-<version>-windows-amd64.zip` and `needsim-<version>-linux-amd64.zip` (each containing the service,
    prebuilt PGO-optimized engine, `addon/NeedSim`, quick-start guide, and licenses)
  - `NeedSim-addon-<version>.zip` (standalone WoW addon zip for anyone who only wants to grab the addon)
  - `release.json` (version, platform packages, and each zip's SHA-256)
  - `release.json.sig` (an ed25519 signature over those exact bytes)
- Friends download their first copy from `https://github.com/ullallulla/sim-addon/releases/latest` (no GitHub
  account or token required). Release builds embed `ullallulla/sim-addon` as the default update repository.
- To update later, a friend stops NeedSim and runs `needsim update`. It reads the latest release from GitHub,
  **checks the signature before it trusts anything in the manifest**, checks the zip against the signed SHA-256,
  unpacks it next to the current version, starts it once to prove it runs, and only then switches to it.
  If the bundled `addon/NeedSim` files changed between versions, `needsim update` prints a reminder with the
  path to copy into their WoW `Interface/AddOns/` folder (NeedSim never modifies the WoW folder itself).
  `needsim update --rollback` returns to the previous version; a later `needsim update` switches back to the
  newer one already on disk without downloading it again. Old versions are pruned to the last three.
- Updates install side by side (`versions/<v>/`) and the `needsim` the friend starts hands over to the
  current one, so it works on Windows, where a running program cannot replace itself.
- A running release service checks for a newer release ten seconds after it starts and then once a day
  (development builds built from source have no default repo and never touch the network unless a source is saved).
  The dashboard shows the version and, when one exists, "version X is available. Stop NeedSim and run: needsim update",
  with a Check for updates button (`POST /api/v1/update/check`; status at `GET /api/v1/status`). The check verifies
  the release signature like `update --check` does, only reads, and a failure (offline, rate-limited) is shown and
  never stops the service. `serve -no-update-check` turns it off. Installing stays manual, because the service must be stopped.
- Private release repositories are still supported via `needsim update --repo OWNER/REPO --token THE_TOKEN`
  if you ever want to point an install at a private repo instead.
- **Start at boot is opt-in and only for a server.** NeedSim never registers itself to start at login or boot. On a home
  server (Linux with systemd), `needsim service unit` prints a unit file (`-system -user NAME` for a system unit that
  starts at boot; without them a user unit, which with `loginctl enable-linger` also starts at boot). It installs and
  enables nothing; the printed instructions say where to save it. The service stays on loopback, so use an SSH tunnel to
  reach the dashboard from another machine. Not tried on a real systemd machine; Windows and macOS have no equivalent.
- The data folder (history, results, optional custom update settings) is separate and survives updates.

## One-time setup

1. **Signing key.** Run `go run ./service/cmd/needsim release keygen`. It writes the private key outside the
   repository (in your user config folder) and prints the public key.
2. **Commit the public key.** Put the printed one-line public key into `service/update/release.pub` and commit it.
   **Back up the private key** somewhere safe and never commit it. Without the public key, builds refuse every
   update ("this build has no release key"); without the private key you cannot publish updates that existing
   installs will accept.
3. **Add the GitHub Actions secret.** In your GitHub repository: **Settings → Secrets and variables → Actions →
   New repository secret**:
   - Name: `RELEASE_SIGNING_KEY`
   - Value: the single hex line inside your `release.key` file.

## Each release (via GitHub Actions)

1. Make sure `main` is up to date and pushed.
2. Create and push a version tag (the version must be newer than every installed one; `needsim update` never
   installs an older one; pre-releases like `v0.1.0-rc.1` are marked as GitHub pre-releases automatically):
   ```sh
   git tag v0.1.0
   git push origin v0.1.0
   ```
3. GitHub Actions (`.github/workflows/release.yml`) builds and smoke-tests both the Linux and Windows engines
   natively (with Go PGO), runs tests, packages and signs the release, and publishes it to GitHub Releases.
4. You can also run a dry-run build without publishing from the GitHub **Actions → Release → Run workflow** button
   (leave *publish* unchecked).

### Manual local release (alternative)

1. Make sure the code is committed, the tests pass, and both engines are built:
   ```sh
   go run ./service/cmd/needsim engine build -target linux/amd64
   go run ./service/cmd/needsim engine build -target windows/amd64
   ```
2. `go run ./scripts/release -version 0.1.0 -key PATH/TO/release.key`
3. Upload `dist/*` to a new GitHub Release tagged `v0.1.0`.

## What was and was not checked

- Checked in this repository: the signature and checksum rules, extraction safety (path traversal,
  special files), the token never being sent to the host GitHub redirects downloads to or appearing in
  errors, side-by-side install, hand-over, rollback and refusing to update while the service runs; and
  a real end-to-end run on Linux with real binaries against a local stand-in for the GitHub API.
- Checked under **Wine on Linux** (not Windows): the Windows package's `needsim.exe` starts, finds its
  engine next to it from another directory with no flags, and imports the reference export to the same
  result as the Linux package (214.0 DPS at the same seed).
- **Not checked:** real GitHub; real Windows (including the hand-over launcher, which runs the active
  version as a child process there, and the update command, which has only been run on Linux); macOS is
  not supported.
- A release built without `-key` is unsigned and every install will refuse it.

## Updating the simulator engine

Treat an engine bump as a new release. **`go run ./scripts/engine-bump -revision <40-hex commit>` does steps 1 to 6 below for you**
(`-plan` lists them without running anything). It needs a clean git tree, works on a new branch `engine-bump-<revision>`, and never
discards anything: it fetches the new source, pins the revision and the input checksums in the lock (editing the file in place), builds
the engine, previews the fixture changes, regenerates the schema, talent mapping, class rules, item quality table, fixtures and golden files, runs every
test, and lists upstream rotations that no fixture uses. It writes a report (`<engine cache>/bump-<revision>.md`) and prints it, with a
verdict: **routine** (exit 0: no fixture changed, every test passed, schema/talent/class data unchanged apart from the revision, no
unused upstream rotation), **needs attention** (exit 3: it names the changed fixtures, the upstream test files to read, the recorded
upstream lines that stopped matching, and the new rotations), or **stopped** (exit 1: a step failed, with its output). Nothing is
committed. It cannot update the recipe constants in `worker/refgen/recipes.go` or the descriptive provenance text, nor decide whether
a new upstream rotation should become a rotation here; those stay with you (steps 3 and 7). Trying it on the current revision in a
clean clone takes about a minute and gives "routine". The manual steps follow for reference and for when a step fails:

1. **Pin the new revision** (`worker/engine/engine.lock.json`) and build the engine from it (`needsim engine build`). The source tree lands in
   `<engine cache>/forever/<revision>/source`.
2. **See what the new source changes before writing anything:**
   `go run ./scripts/reference-fixtures` (add `-source DIR -revision SHA -engine BIN` to look at a checkout without pinning it). It rebuilds all 29 reference
   fixtures and the chest comparison from the upstream gear sets, APLs and build files and prints, per fixture, whether it is *unchanged*, only
   *reformatted*, or *changed* (and where: the rotation, the gear, a consumable), plus every upstream file whose checksum differs from the one
   its provenance recorded, with a nonzero exit if anything changed. A rotation or gear edit upstream shows up here and nowhere else.
3. **Review the constants.** Talents, consumables, spec options, race and professions are transcribed in `worker/refgen/recipes.go` from the upstream
   test file named in each provenance; when the report lists a test file (for example `sim/mage/mage_test.go`) as changed, open it and update the recipe.
   The Warlock builds take their setup from the build files and need no transcription.
4. **Write:** `go run ./scripts/reference-fixtures -write` rewrites the fixtures and the machine part of their provenance (checksums, revision). The
   descriptive provenance (the recipe, the upstream lines it matched) is kept and must be reviewed by hand.
5. **Regenerate the other derived data:** `scripts/worker-schema`, `scripts/talent-mapping`, `scripts/class-capabilities`, `scripts/item-quality` (the item
   quality table the dashboard colours item names by, read from upstream's UI database, which releases do not ship) and the engine build's effect list;
   regenerate the golden files with `UPDATE_GOLDEN=1 go test ./worker`; and check `ui/sim/player/specs/*.ts` statuses (a test compares them with the registry).
6. **Run the engine-gated tests** (`NEEDSIM_ENGINE_CACHE=... go test ./...`). They are what says a fixture still reproduces the engine: every recorded
   upstream line (the DPS, and for tanks TPS and DTPS) must match to five decimals, the full-buffs lines check the consumables, and the export parity
   tests check the converter. A recorded line that no longer matches means the upstream setup changed in a way the recipe does not yet follow.
7. Review the diff of everything generated, then release.

Not covered by the tool: the hand-built export fixtures in `fixtures/` (test inputs built from upstream gear sets and talent strings; if a gear set they use changed they
still convert, they just no longer mirror upstream), and the descriptive text of the provenance files. Unchanged schema, talent and class data means a routine bump;
changed data means the adapter needs attention before releasing.

**SIML files.** Upstream writes some gear sets, rotations and build files in SIML (`.siml`, since 2990867: Hunter and both Paladin specs).
The fixture tool reads them through the engine built from the same source (`wowsimcli siml parse -json`), never with a parser of its own, and
records the checksum of each file a SIML file imports (Hunter's `common.apl.siml`), so a change to a shared part is reported. Run against a
checkout that is not the pinned one, it needs that checkout's engine too: `-source DIR -revision SHA -engine BIN`. When upstream moves a spec from
JSON to SIML, the preview stops with "no such file" for the old `.json` path: change the recipe's paths in `worker/refgen/recipes.go` to the `.siml` files.

**What the first real bump (f2a4871 to 2990867, 2026-11-04) needed by hand**, beyond the steps above, so the next one can look for the same things:
- Renamed or removed upstream rotations (Mage's `arcaneFrostFill` became `arcane`): rename the recipe, the fixture and provenance, the golden file, the
  spec registry entry (`worker/specs.go`), the menu label (`worker/menu.go`) and the tests that name it.
- Reworked talent trees (Druid, Paladin, Priest): the regenerated mapping makes the hand-built exports in `fixtures/` stop converting ("spell/definition
  mismatch"). Re-expand each export's talents from its reference talent string with the new mapping (`node_id` = `definition_id` + 200000).
- The recorded upstream numbers hard-coded in the engine-gated tests: look each one up in the old `.results` files by key and take the same key's value
  from the new ones. A key that vanished (a removed talent set, a renamed rotation) needs reading the new suite.
- Renamed or retyped buff fields in `proto/buffs.proto` (Arcane Brilliance became Arcane Intellect; the totems and the blessings of Might and Wisdom became
  rank numbers): update `upstreamFullBuffs` and `rankBuffs` in `worker/options.go`.
- Removed engine options (Hunter `petAggression`): the converter must stop sending them, or every such run fails as invalid input.
- Numbers a test took from direct CLI runs (the encounter test): rerun the CLI on the same hand-edited requests.

**What the second bump (2990867 to f6ef2e6, 2026-11-24) needed by hand**, beyond the steps and the list above:
- Renamed or replaced gear sets in upstream's suites (Rogue `p1_muti` became `muti`, Mage `p1Arcane` became `preraid`, Warrior Protection `prebis`
  became `prebis_balanced`, Hunter `p1` became `prebis_weave`, and each Warlock build now has a gear set of its own name instead of the shared
  `preraid`): the preview stops with "no such file" for the old path; change the recipe's `Gear` in `worker/refgen/recipes.go`.
- Renamed build files (Shaman `testing` became `default`, and the suites now take the build's consumables): rename the recipe, fixture, provenance,
  golden file and tests, and add `consumables` to the recipe's `BuildKeys`.
- Consumables that change whether a reference needs Engineering (Enhancement and Warlock Affliction (Wrack) lost their explosives): the menu
  label and the conversion test follow the fixture, but the tests that state which references need Engineering must be updated.
- Upstream `.results` files that upstream did not regenerate after an engine change (all of sim/warlock's): a recorded line no longer reproduces
  with upstream's own engine. Check upstream's history for the file before chasing it; if it is stale, test the engine's value and keep
  upstream's beside it (`staleWarlockLines` in worker/warlock_test.go).
- Removed encounter options (health-based fight length) and retyped buffs (Judgement of the Crusader became a TristateEffect): remove the option
  from the worker and dashboard, and offer a tristate as a switch that sets the regular effect (`tristateBuffs` in `worker/options.go`).
- New player fields a template can carry (the Hunter melee build's `reactionTimeMaxMs`): the converter must copy them from the template.
- Reworked talent trees (Rogue, Warrior, Shaman): re-expand the hand-built exports as before. An export whose new gear holds a faction-restricted
  item needs a race of that faction (the Elemental export is an Orc for its Horde-only Mindfang).
- The descriptive provenance text: every changed gear set, talent string, consumable and recorded number in `recipe`, `upstream_check`, `note`
  and `talents_source`. Quote only the lines the engine-gated tests rerun, or rerun any other line before quoting it.

**What the third bump (f6ef2e6 to 98707e9, 2026-11-30) needed by hand**, beyond the steps and the lists above:
- Bumped `proto_version` (2 → 3) in `worker/engine/engine.lock.json`, `worker/refgen/recipes.go`, `worker/refgen/refgen.go`, `worker/CONTRACT.md`,
  and the two warrior export baselines (`worker/fixtures/warrior-*-export-baseline.v1.json`) because `proto/druid.proto` renamed Balance talents
  and lowered `improved_starfire` max rank from 5 to 2.
- Specs migrated to single-file `defaults.siml` (Balance Druid, Shadow Priest, Elemental Shaman) and `.gear.siml`/`.apl.siml` (Feral Bear, Feral Cat):
  switch their recipes in `worker/refgen/recipes.go` to `Build: ".../defaults.siml"` or the `.siml` paths, keeping `channelClipDelayMs: 50`
  (which upstream's `SettingsCombos` still uses). Balance Druid and Shadow Priest suites also pass `defaults.siml`'s own buffs/debuffs into
  `FullBuffs` instead of `core.Full*Buffs` (`defaultsBuffsInput` in `worker/fullbuffs_test.go`).
- Removed upstream build (`priest-smite_testing`) and renamed `priest-shadow_testing` → `priest-shadow` (`shadow` rotation): remove the fixture,
  provenance, spec entry and menu item; update `worker/refgen/refgen_test.go` recipe count (29 → 28), `worker/specs_test.go`, `worker/suggest_test.go`,
  and `addon/contract_test.go`.
- Retribution `default.apl.siml` gained an inert Manual Crowd Pummeler swap check in the rotation, so `retribution_test.go` checks the player's
  `itemSwap` field rather than searching the full job JSON for `"itemSwap"`.
- Mage's `DefaultConsumables` switched food from Nightfin Soup (13931) to Baked Salmon (13935).
- Balance Druid export fixture (`fixtures/balance-export.v1.json`) re-expanded for the updated Balance talent mapping (`5532220115001321--5553`).
- Upstream regenerated all Warlock `.results` files, so `staleWarlockLines` was removed from `worker/warlock_test.go`.

**What the fourth bump (98707e9 to d7a4d67, 2026-12-02) needed by hand**, beyond the steps and the lists above:
- Renamed Feral gear sets (`druid/feralbear/gear_sets/default.gear.siml` → `bear.gear.siml`, `druid/feralcat/gear_sets/default.gear.siml` → `cat.gear.siml`): updated `worker/refgen/recipes.go`.
- Added `OtherActionHealthRegen` ("Health regeneration") to `otherActionNames` in `worker/abilities.go` after upstream added in-combat HP5 regeneration (`StatHP5`).
- Regenerated `worker/fixtures/encounters.v1.json` from upstream's `assets/database/db.json` (stats array grew from 39 to 40 for `StatHP5`).
- Updated `worker/fixtures/warrior-export-baseline.v1.json` and `worker/fixtures/warrior-arms-export-baseline.v1.json` for the new engine revision and Battle Chicken APL updates.
- Added the four remaining upstream rotations — Warrior `fury_2h`, Retribution Paladin `uw_sor_sof`, Hunter `normal_weave`, and Hunter `turret_multi` (34 verified rotations total) — and switched `hunter-melee` to build directly from `ui/specs/hunter/dps/builds/sv_melee.siml` (picking up its updated talents `53200005001-005005-5002302300500221`).

**What the fifth bump (d7a4d67 to 403367c, 2026-12-02) needed by hand**, beyond the steps and the lists above:
- Updated `engine_revision` in `worker/fixtures/warrior-export-baseline.v1.json` and `worker/fixtures/warrior-arms-export-baseline.v1.json`.
- Updated recorded upstream results and provenance descriptions for Feral Bear (`worker/feralbear_test.go`), Protection Paladin (`worker/paladin_test.go`), Protection Warrior (`worker/protection_test.go`), and the Undead lines of Shadow Priest (`worker/priest_test.go`) and Retribution Paladin (`worker/retribution_test.go`) after upstream's 15-health-per-stamina, bleed armor-ignore, item/PPM, and downranking changes; all metrics match upstream's `.results` files to five decimals.
- Upstream merged initial healing simulation work (`ui/specs/priest/healer/builds/disc_testing.build.json`, `holy_testing.build.json`), while keeping all four healer specs at `LaunchStatus.GearPlanner`, so no healer rotations were added.

**What the sixth bump (403367c to 16b2294, 2026-12-08) needed by hand**, beyond the steps and the lists above:
- Bumped `proto_version` (3 → 4) in `worker/engine/engine.lock.json`, `worker/refgen/recipes.go`, `worker/refgen/refgen.go`, `worker/CONTRACT.md`, and the two Warrior export baselines (`worker/fixtures/warrior-*-export-baseline.v1.json`) after upstream overhauled Batch ranking (`proto/api.proto` replaced `BulkSimStage` / `BulkSimStageMetrics` / `paired_error_to_next_result` / stage timings with `BulkRankingStep` / `BulkRankingStepMetrics` / `tie_group`, and added `SimPrecision` and `channel_clip_delay_max_ms`).
- Updated `worker/engine/bulk_cli.go` to serialize `needsim-bulk`'s own JSON result structs (matching `worker/bulk.go` directly instead of the removed `proto.BulkSimStage` / `proto.BulkSimStageMetrics` / `proto.BulkSimTimings` fields), switch concurrent single-sim execution to `core.RunRaidSimConcurrentAsync`, merge `DistributionMetrics` locally (upstream removed exported `core.CombineDistributionMetrics`), and generate candidates via `bulk.BulkCandidates` so the worn-gear baseline and empty-slot excluded combinations stay in the ranked candidate list (`EnsureBulkSimCandidatesGenerated` now strips worn gear upstream). Updated `worker/bulk_test.go` for upstream allowing single-ring combinations when no pair fits.
- Followed upstream's new default test suite timing ranges (`reactionTimeMs: 150` / `reactionTimeMaxMs: 350`, `channelClipDelayMs: 100` / `channelClipDelayMaxMs: 250` in `sim/core/test_generators.go`; Hunter dropped its 250 ms override) in `worker/refgen/recipes.go` and copied `channelClipDelayMaxMs` from templates in `worker/export.go`.
- Switched Enhancement Shaman in `worker/refgen/recipes.go` from `builds/default.build.json` to `ui/specs/shaman/enhancement/defaults.siml` (which now includes `saf_t_clever_dynamite`, so `worker/menu_test.go` expects `NeedsEngineering = true` again).
- Updated `fixtures/rogue-export.v1.json` (chest `226825 → 15056`, legs `15057 → 226827`) to match upstream's updated `muti.gear.json`, updated the two Warrior export baselines for the new revision/APLs/reaction times, updated Holy Shock's swap-set gap wording in `worker/retribution.go` (3% to 4%, down from 5% to 9%), and updated recorded upstream `.results` numbers, `worker/encounter_test.go` direct CLI numbers, and provenance descriptions across all specs (all matching upstream `.results` to five decimals).

**What the seventh bump (16b2294 to f0b470f, 2026-12-10) needed by hand**, beyond the steps and the lists above:
- Updated Feral Bear's `DefaultTalents` in `worker/refgen/recipes.go` (`050022-5023030212310112501-055` → `-50230332123110125511-055`) to follow `sim/druid/feralbear/feralbear_test.go`, and regenerated `worker/fixtures/druid-feralbear.v1.json` and its golden baseline.
- Updated `worker/fixtures/encounters.v1.json` (`Default/Raid Target` `minBaseDamage` `2601 → 6260`) to match upstream's updated `assets/database/db.json`.
- Updated `engine_revision` in `worker/fixtures/warrior-export-baseline.v1.json` and `worker/fixtures/warrior-arms-export-baseline.v1.json`.
- Updated recorded upstream `.results` numbers and provenance descriptions for Enhancement Shaman (`defaults.siml` moved The Unstoppable Force to main hand and Manual Crowd Pummeler to `item_swap`), Feral Bear, Mage (`arcane`, `deepFire`, `ffb`), Protection Paladin, Protection Warrior, Retribution Paladin (Undead lines), Shadow Priest (Undead lines), and Warlock (`demo_shadow_brand`, `destro`, `sm_ruin`); all match upstream `.results` to five decimals. `proto/api.proto` only added backwards-compatible stat-weights fields, so `proto_version` stayed at 4.

**What the eighth bump (f0b470f to 72db81e, 2026-12-14) needed by hand**, beyond the steps and the lists above:
- Updated Mage `DefaultConsumables` (`mhImbueId` `20749` Brilliant Wizard Oil → `20750` Wizard Oil) and Protection Warrior `DefaultConsumables` (`mhImbueId` `3241` Heavy Weightstone → `12643` Dense Weightstone) in `worker/refgen/recipes.go` to follow `sim/mage/mage_test.go` and `sim/warrior/protection/protection_test.go`, and regenerated the reference fixtures and golden baselines (`hunter-melee` also picked up `flask_of_natural_precision` from `sv_melee.siml`, and Hunter APLs picked up upstream's turret downranking and weave updates).
- Regenerated `worker/fixtures/encounters.v1.json` from upstream's `assets/database/db.json` (measured `Default/Raid Target` melee tuning — AP `337.47`, `minBaseDamage` `5085.15`, `damageSpread` `0.116`, `swingSpeed` `3`, `creatureMeleeDamageMod` `1.05` — plus the new `Onyxia's Lair/Onyxia` preset) and updated `worker/encounter_test.go` preset path list and direct CLI DPS numbers.
- Updated `engine_revision` in `worker/fixtures/warrior-export-baseline.v1.json` and `worker/fixtures/warrior-arms-export-baseline.v1.json`.
- Updated recorded upstream `.results` numbers and provenance descriptions across all specs (matching upstream `.results` to five decimals). Protobuf changes (`proto/api.proto`, `proto/common.proto`, `proto/hunter.proto`, `proto/ui.proto`) are purely additive, so `proto_version` stayed at 4. Upstream added initial Holy Paladin healing test build `ui/specs/paladin/holy/builds/holy_testing.build.json`, while keeping all four healer specs at `LaunchStatus.GearPlanner`, so no healer rotations were added.

**What the ninth bump (72db81e to e877441, 2026-12-21) needed by hand**, beyond the steps and the lists above:
- Bumped `proto_version` (4 → 5) in `worker/engine/engine.lock.json`, `worker/refgen/recipes.go`, `worker/refgen/refgen.go`, `worker/CONTRACT.md`, and the two Warrior export baselines (`worker/fixtures/warrior-*-export-baseline.v1.json`) to follow `proto/common.proto` (`ProtoVersion` raised to 5 after replacing `stats`/`pseudo_stats` with `UnitStats unit_stats` in `Consumable`, `SimEnchant`, `UIEnchant`, `ItemRandomSuffix`, `AreaStats`, `MobTypeStats`, `ZoneStats`, `MobTypeBonus`, `MobTypeBonusSource`, and `VersusEffect`, and lowering Warrior `iron_will` max rank from 5 to 3).
- Updated `worker/catalog.go` to read consumable `Stats` and `PseudoStats` from `Consumable.unit_stats` instead of the removed top-level fields.
- Updated `worker/refgen/recipes.go` for Rogue's moved gear path (`ui/specs/rogue/dps/gear_sets/muti.gear.json` → `ui/specs/rogue/dps/gear_sets/muti/muti.gear.json`) and upstream's updated Warrior talent strings (`DefaultFuryTalents` `30303213102-050530035122100231`, `DefaultArmsTalents` `30303213132215201-05050005012-1`, `DefaultProtectionTalents` `04-05050005-050530120301021351`), updated `warrior_talents` in `worker/engine/engine.lock.json` and the Arms talent check in `worker/arms_test.go`, and updated `fixtures/rogue-export.v1.json` equipment (and its golden baseline) to match the new raid-tier `muti/muti.gear.json`.
- Regenerated `worker/fixtures/encounters.v1.json` from upstream's `assets/database/db.json` (adding `Barrow Deeps/Umbrinoth`), updated `worker/encounter_test.go` preset path list and direct CLI DPS numbers, and updated both Warrior export baselines (`engine_revision`, `apiVersion: 5`, and updated APLs).
- Updated recorded upstream `.results` numbers and provenance descriptions across affected specs (Balance Druid, Enhancement Shaman, Elemental Shaman, Mage, Protection Paladin, Retribution Paladin, Shadow Priest, Rogue, Warlock, Warrior Arms/Fury 2H/Protection — all matching upstream `.results` to five decimals). Upstream added Restoration Shaman raw-healing rotations (`ui/specs/shaman/restoration/rotations/chain_heal.apl.json`, `mana_first.apl.json`), while keeping all four healer specs at `LaunchStatus.GearPlanner`, so no healer rotations were added.
