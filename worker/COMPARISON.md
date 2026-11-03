# Chest armor comparison v1

Chunk 04 runs a known native Warrior baseline and one ordinary plate chest
replacement. It is usable from the CLI and HTTP independently of the planned
addon and dashboard.

```sh
go run ./service/cmd/needsim compare worker/fixtures/warrior-chest.v1.json
```

With `needsim serve` running:

```sh
curl -H 'Content-Type: application/json' \
  --data-binary @worker/fixtures/warrior-chest.v1.json \
  http://127.0.0.1:7331/api/v1/compare
```

PowerShell users should use `curl.exe`. Build the pinned engine first using the
[engine guide](README.md). Windows cross-compilation has passed; native Windows
execution remains unverified.

## Request and scope

[comparison-v1.schema.json](comparison-v1.schema.json) describes the envelope:

```json
{
  "comparison_version": 1,
  "request_id": "warrior-chest-reference-v1",
  "baseline": {},
  "candidate": {"slot": "chest", "item_id": 12618}
}
```

The example is abbreviated. `baseline` must be a complete [native worker
job](CONTRACT.md), as in [the runnable fixture](fixtures/warrior-chest.v1.json).
The addon export is not accepted here. Transport rules remain strict: one UTF-8
JSON document, 256 KiB maximum, case-sensitive fields, no unknown envelope
fields, duplicate keys, nulls, or trailing data.

The fixture starts from the unchanged upstream-based Fury job, increasing the
iterations to 1,000 per variant. It compares Dark Iron Plate (11604) with
Enchanted Thorium Breastplate (12618). The [provenance
file](fixtures/warrior-chest.v1.provenance.json) records fixture and database
hashes. Upstream content retains its [license](UPSTREAM_LICENSE).

Both old and replacement chest items must exist in the exact database embedded
by the pinned engine and be Warrior-compatible plate chest armor with ordinary
scaling entry zero. Sets, item effects, random variants, unique/limit categories,
faction restrictions, and profession requirements are outside this first
comparison's scope. Unknown items and other slots are rejected. Item metadata
does not certify that a character can obtain the item or meet an in-game level
requirement.

The baseline must already be a valid native configuration. Equipment must have
17 entries in native slot order, using `{}` for empty slots. Every occupied
position is checked against the pinned item's type; chest is index 4. This
prevents the engine's type-based equipment loader from silently equipping a
different chest later in the list. Other slots retain their existing settings
and mechanics. Full loadout/equip validation, weapon replacements, and the
character export adapter are later chunks. Custom player databases and item
swap configurations/actions are rejected.

The candidate policy is `as_dropped_unenchanted`: replace the entire chest
ItemSpec with only the candidate ID. Preserve the baseline chest's recognized,
chest-compatible enchant in the baseline; do not transfer it to the candidate.
Candidate enchant overrides and random suffixes are not accepted. Talents,
rotation, buffs/consumables, encounter, iteration count, seed, and every other
slot remain identical. The input object supplied by the caller is not mutated.

## Results and uncertainty

`status: "complete"` is returned only after both runs succeed. The result contains
both structured worker results, old/new item names and IDs, the replacement
policy, engine revision/checksum, unique comparison ID, and:

- `difference.absolute`: candidate DPS minus baseline DPS.
- `difference.percentage`: absolute difference divided by baseline DPS, times
  100; JSON `null` when baseline DPS is zero.
- `difference.uncertainty`: an approximate 95% normal interval for the absolute
  difference, its `method`, and the `equivalence_margin` (in DPS) and
  `equivalence_percent` of the practically-the-same band.
- `difference.outcome`: `same` if the whole interval lies within the band (±0.5% of
  the baseline), otherwise `upgrade` if the interval is wholly positive, `downgrade`
  if wholly negative, or `inconclusive` if it includes zero.

**Paired runs (`paired_normal`).** Comparison runs ask the engine to keep every
iteration's values (`saveAllValues`; submitted jobs may not set it). The engine runs
iteration *i* at seed + *i*, and in test mode each kind of roll has its own stream, so
iteration *i* of the baseline and of the candidate saw the same luck. The service
subtracts them iteration by iteration:

```text
d_i      = candidate_i - baseline_i
SE       = stdev(d) / sqrt(iterations)
interval = difference +/- 1.96 * SE
```

Each iteration's pair is independent of the others, so this is valid however closely
the runs track each other; the closer they do, the narrower it is. Measured with the
pinned engine: a stats-only chest at 1,000 iterations, ±0.02 DPS paired against ±3.8
DPS with the bound below (about 170× narrower); a two-hander swap, about 1.6×. The
engine's own stat weights pair runs the same way. The values are used in memory only:
they are not in responses, `summary.json` or the job history (the engine's
`result.json` keeps them).

**Fallback (`conservative_normal_bound`).** Without one finite value per iteration
from both runs (an older result), the correlation is unknown, so the service uses the
Cauchy–Schwarz upper bound, labeled with `standard_error_upper_bound` rather than a
standard error:

```text
SE_upper = (baseline_stdev + candidate_stdev) / sqrt(iterations)
interval = difference +/- 1.96 * SE_upper
```

**Practically the same.** A paired interval can be a hundredth of a DPS wide, which
would make a +0.05% change read as a confident upgrade. Such a change is far below
what the engine's modelling can be trusted to, so a difference whose whole interval
lies within ±0.5% of the baseline is `same`. A smaller but certain change beyond the
band is still an `upgrade` or `downgrade`.

The normal approximation concerns sampling variation under the selected engine
model; it does not measure model accuracy. More iterations narrow either interval.

Each call saves its normalized request under `comparisons/comparison-*` in the
data directory (`-data-dir`). A successful call adds `summary.json`. Each variant
has its own fresh `runs/run-*` directory there with the exact native input,
output, job and bounded log, referenced in the response. The outer request ID
labels both variants. Reusing a request ID runs a new comparison. The newest 50
comparison and 150 run directories are kept.

## Execution and failures

The worker is reserved across baseline and candidate execution. Neither another
comparison nor a single simulation can interleave. Concurrent calls return
`worker_busy` (HTTP 503, with `Retry-After: 1`).

`-timeout` on the CLI and `-simulation-timeout` on `serve` set one deadline for
both runs together, default 30 seconds and maximum one minute. Request
cancellation and service shutdown terminate active work. Each process retains
the existing CPU, output and log limits.

A baseline failure stops the comparison. A candidate failure returns an error,
never a partial successful comparison. The original worker error code is
preserved, with the failing variant named in its message. Already saved variant
artifacts remain available for diagnosis. There is no completed comparison
summary on these failures.

The [worker HTTP error mapping](CONTRACT.md#execution-and-errors) applies.
`invalid_armor_candidate`, `unsupported_armor_candidate`,
`invalid_comparison_request` and `unsupported_comparison_version` return HTTP
422. Mismatched or invalid comparison results return
`comparison_result_invalid` (HTTP 502). CLI failures write the normal JSON error
envelope to stderr and exit 1; usage errors exit 2.

## Verification for chunk 04

Verified the real Linux CLI comparison and live HTTP endpoint. Both variants
agree with independently constructed requests run directly through the pinned
upstream CLI. Confirmed that only the chest changed, invalid candidates start
no subprocess, a real deadline kills execution, and the service shuts down
cleanly. Tests cover immutable input, enchant policy, item metadata/restrictions,
both failure stages, shared deadline, worker exclusion during the candidate,
cancellation, undefined percentages, conservative uncertainty, and HTTP errors.
Race tests, `go vet`, and Linux/Windows cross-build checks pass. Native Windows
execution and actual Forever-client behavior remain unverified.

## Placement comparisons v2 (chunk 13)

Version 1 above compares an ordinary plate chest only. Version 2 evaluates one
candidate item in **every legal position** of the same complete native baseline,
and is what an addon import produces. The request has no slot: where the item can
go follows from the item. See [placement-v2.schema.json](placement-v2.schema.json).

```json
{"comparison_version": 2, "request_id": "...", "baseline": {}, "candidate": {"item_id": 12345},
 "faction": "horde", "professions": [202]}
```

`faction` and `professions` (primary professions at rank 300) are the character
facts a faction- or profession-restricted candidate needs; the native baseline does
not contain them. They are optional otherwise.

| Candidate | Placements |
|---|---|
| Plate chest armor | `chest` |
| Ring | `finger1`, `finger2` |
| Trinket | `trinket1`, `trinket2` |
| One-handed weapon (axe, dagger, fist weapon, mace, sword), Fury builds | `main_hand` and/or `off_hand`, by the item's hand type |
| Two-handed weapon (axe, mace, sword, polearm, staff), Arms builds | `main_hand` only; the off hand stays empty |

The baseline runs once, then each placement once, under one worker reservation and
the same deadline as version 1 (about 0.5 s per run on the reference machine, so a
ring or one-handed weapon is three runs). Rules:

- An empty target slot is a legal placement that displaces nothing.
- Placements that produce the same set of items are merged (two identical rings, or
  an empty finger slot, give one result). Hands are never merged.
- A candidate identical to the item already in a slot is skipped for that slot.
- `unique` and limit-category rules apply against everything that stays equipped.
  A candidate with no legal placement is refused (`no_legal_placement`).
- Faction, profession and class restrictions refuse with `candidate_not_equippable`
  or `invalid_candidate`. Random-suffix items are refused: the suffix is not part
  of the engine item.
- The candidate is evaluated as dropped, without enchants. The displaced item's
  enchant is not transferred. Candidate enchant overrides remain unsupported.
- The native loader fills rings, trinkets and weapons by order and hand type, not
  by list index. A test against the pinned engine confirms two layouts holding the
  same rings or trinkets simulate identically.

**Weapons follow the build's validated loadout.** On a Fury build (two one-handed weapons) only
one-handed weapons are compared, in each legal hand. On an Arms build (one two-hander, empty off
hand) only two-handed weapons are compared, in the main hand, and a one-hander is refused; a
two-hander on a Fury build is refused with a pointer to Arms. The spec comes from the baseline's
talent string: the verified spec whose required talent (Bloodthirst, Mortal Strike) is present.

**Not supported yet:** shields and off-hand holdables, ranged slots, and armor other than the chest.
A weapon whose base skill
the export does not report is refused; a missing skill is never assumed to be 300.

### Item effects the engine does not simulate

The engine simulates an item's effect only if it has a handler registered for that
item ID; otherwise it uses the item's stats and **silently ignores the effect**.
The service therefore does not gate effect-bearing items. It records which item
effects the pinned engine registers (`needsim engine build` runs a small generated test against the same
`sim.RegisterAll` path the CLI uses, covering class packages as well as
`sim/common`, and stores `registered_effects.txt` beside the engine source for that
revision), and labels results:

- Each variant carries `effect_notes`: `not_simulated` (no handler), `unknown` (the
  list was not recorded for this engine build) or `set_unverified` (set bonuses are
  not part of the registry and no source says they are modeled). Each note names the
  item and whether it is the `candidate` or the `displaced` item.
- With any note present the variant's `difference.outcome` is `unverified`, never
  `upgrade`, `downgrade`, `same` or `inconclusive`. The numbers are still reported.
- Items equipped in other slots are not labeled, since they are identical in both runs.

Against the pinned revision (Warrior-usable items with level-60 scaling data), items
whose effect is absent or simulated versus labeled:

| Slot | Usable | No effect | Effect simulated | Effect not simulated |
|---|---|---|---|---|
| Rings | 246 | 243 | 2 | 1 |
| Trinkets | 156 | 58 | 56 | 42 |
| Weapons | 1088 | 1015 | 33 | 40 |

As upstream adds handlers, labels disappear without code changes here. Packaged
builds have no Go toolchain, so the packaging chunk must ship
`registered_effects.txt` or every effect item will show `unknown`.

Enchants follow the same rule. Equipped enchants with a proc or effect list are
accepted. When the item a candidate **replaces** carries one the engine does not
simulate, the variant gets an `effect_notes` entry with `enchant_id` set and the
outcome is `unverified`: the candidate is dropped bare, so that effect would be missing
from the baseline too. Enchants are still refused when unknown, wrong for the slot,
restricted by class or profession, or of a kind other than normal/kit. Effects on
items that stay equipped are identical in both runs and are not labeled.

No HTTP endpoint or CLI command accepts a version 2 request directly yet; only
`POST /api/v1/imports` produces one. `/api/v1/compare` and `needsim compare` remain
version 1.

### Baseline cache

A baseline is simulated once per identical character. The cache key is the SHA-256 of the
validated native baseline (which holds the whole character, rotation, consumables, buffs,
encounter and the quality parameters: iterations and seed), plus the exact engine binary
checksum, the adapter version and the worker version; the request ID labels a run but cannot
change it, so it is not in the key. A later comparison for the same character reuses the baseline
(`baseline_cached: true`) and simulates only its placements, so a burst of rolls costs one baseline.
Changed talents, gear, enchants, settings, encounter, seed, iterations, engine or adapter produce a
different key and a fresh baseline; failed or canceled baselines are never cached. The cache is in
memory (32 entries, oldest evicted) and starts empty after a restart. A reused baseline names the
artifact folder of the run that produced it, which may since have been pruned.

### Result

```text
status, comparison_version 2, request_id, comparison_id, engine_revision, candidate,
candidate_policy, baseline (one run), variants[], elapsed_ms, artifacts
variants[]: placement, replaces[] (displaced items), result (run), difference, effect_notes[]
```

Variants are listed in placement order and never ranked. Errors carry the failing
placement in their message. Imports return this shape in the dashboard job's
`placements` field; version 1 jobs keep using `result`.
