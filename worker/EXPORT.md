# Warrior export conversion (adapter v1)

`needsim convert` maps a complete [addon export](../protocol/README.md) into a
native baseline job for the installed, pinned engine. It does not start a sim,
replace the candidate, or queue a comparison. `Runner.ComparisonFromExport` (used by
the dashboard service's `POST /api/v1/imports`) builds the baseline plus a
[version 2 placement comparison](COMPARISON.md#placement-comparisons-v2-chunk-13) and runs
every check without starting work. The candidate must be a chest, ring, trinket or
one-handed weapon location with a full link (a random suffix is allowed; gems and bonus fields are not) and
no enchant; everything else is refused up front. The dashboard button uses it (chunk 12). Validation alone never claims
that an export is supported by this adapter.

The export's `Rotation` setting names the specialization explicitly (`arms`, `fury`, `protection` for a
Warrior; `assassination`, `combat`, `subtlety` for a Rogue). The class and rotation are resolved through the spec registry; `fury`, `arms` and the three Rogue rotations are verified, and every
other recognized spec is refused with the chunk that plans it. A talent build that does not match the
selected spec is refused and says what the talents look like.

Build the engine first, then run from the repository root:

```sh
go run ./service/cmd/needsim engine build
go run ./service/cmd/needsim convert -rotation fury -preset fury-reference-v1 \
  fixtures/warrior-export.v1.json > /tmp/needsim-warrior-job.json
go run ./service/cmd/needsim simulate /tmp/needsim-warrior-job.json
```

`-` reads an export from stdin. `-engine-cache <directory>` selects the installed
engine. Output is a normal [worker job](CONTRACT.md); errors are structured JSON
on stderr. Rotation and preset are required choices and never inferred from gear
or substituted for missing talents. `Runner.ConvertExport` exposes the same
conversion to future service integrations. The existing HTTP endpoints retain
their validation/native-job contracts.

## Explicit choices

Every class's export is accepted and validated, but only five rotations are validated, each using its pinned upstream APL (the three Rogue rotations share upstream's single `rogue/dps/apls/default.apl.json`, which handles all three trees; the rotation name only records the build you intend, and the preset is `<rotation>-reference-v1` because the poisons are consumables, so Rogue has no unbuffed preset). The Warrior pair is: `fury` and `arms` (Warrior), `default`, `clean_weave`, `melee`, `turret` and `turret_hawk` (Hunter, each an upstream APL; a Hunter export must also carry the reported ammunition, bag items and pet family), plus `assassination`, `combat` and `subtlety` (Rogue). The rotation is only the choice of upstream APL: the converter does not require a particular talent or weapon arrangement. Whatever the character holds is simulated (a two-hander with an empty off hand, or two one-handed weapons, under either Warrior APL), limited only by the game's own rules (what the class can wield or wear, no off hand beside a two-hander). The APL itself skips spells the build cannot cast. Warrior protection, shields, and every other class are
rejected, each with the chunk that plans it. The character must be level 60. Other legal talent allocations are encoded from their
actual selections; they are not certified as optimal rotations.

- `fury-reference-v1`: the existing upstream-based reference consumables,
  requiring Engineering 300. These are explicit simulation assumptions, not
  consumables read from the character. Item IDs: resource potion 13442, flask
  274274, food 20452, explosive 18588, off-hand imbue 12404, extras 10646/10309/10310.
- `unbuffed-v1`: the same rotation and encounter without those consumables.

Both presets use 100 iterations (upstream's; `needsim convert` keeps them, and an
import runs 5,000 unless the dashboard sets another count), seed 101, a fixed 60-second fight, one level-63
mechanical target with 3,731 armor, 20% execute phase, no external buffs/debuffs,
and the bounded worker test concurrency. Options explicitly select Berserker
stance, zero starting rage, own Battle Shout, no stance snapshot, no assumed T2
shout set bonus, and zero queue delay. The learned Battle Shout rank-7 boolean
comes from the export. Preset selection never fills missing character choices.
This is an initial reproducible baseline, not a full settings UI or raid setup.

## Numeric mapping and rejection policy

The derived [Warrior mapping](mapping/warrior.v1.json) records all 52 talent
positions, definition/spell IDs, maximum ranks, tiers and prerequisites from
`ui/sim/talents/trees/warrior.json` at engine revision
`2990867a89b6227203113aacd6d9ee0c02c57069`, with its source checksum. Talent
names are never used. Unknown definitions, mismatching spells, duplicate
selections, illegal ranks/tiers/prerequisites, and point totals over 51 fail.
The reference test checks the derived mapping against the pinned source.

The pinned engine exposes class talents and no separate Legacy-selection input.
The addon still exports numeric Legacy selections with `kind: "legacy"`.
**Any purchased Legacy selection is rejected**, even if its spell resembles a
class talent. Generic config enumeration and the client-specific skill tuple
remain unverified in an actual Forever client; incomplete reads stay diagnostic
exports. An older export without talent source/definition IDs or learned Warrior
options is also unsupported. No unknown selection becomes an empty/default build.

All 19 game slots are required. The adapter explicitly maps the 17 native slots,
including the different back/wrist/waist ordering. Empty slots remain empty.
Shirt and tabard must currently be empty so effects in omitted cosmetic slots
cannot disappear. Equipped items must exist in the checksum-verified database,
match their native slot/class, and have level-60 scaling data.

Items with effects or sets are accepted: the engine loads them, and a result whose
compared items include an effect the engine does not simulate is labeled
(see [COMPARISON.md](COMPARISON.md#item-effects-the-engine-does-not-simulate)).
A random suffix must be one the engine database lists for the item (its number is read as
the engine's own suffix ID and labeled unverified); a suffixed item whose link carries none is
refused. Unique/limit categories, weapon hands, faction,
and reference profession requirements are checked. Unknown items and missing scaling
fail. Enchants with a proc or effect list are accepted and labeled like item effects;
unknown, wrong-slot, class- or profession-restricted enchants, and enchants that do not fit the
item by the engine's own rule (two-hand enchants on a one-hander, and so on) fail.

Full links must contain at least the fields up to the suffix (an `item:ID` alone
fails). An empty field means zero, as the live client writes it: Forever 1.60.1
(build 70790) sends `|cnIQ2:|Hitem:6201::::::::10:1491:::::::::|h[Lithe Boots]|h|r`,
with the quality named in the colour code. Parsed metadata must agree with the link.
Gems, nonzero bonus/upgrade/variant fields, a negative suffix, and conflicting
tooltip scaling levels fail instead of losing their effects. Fields that do not
change item stats are accepted and ignored: field 9, the viewer's specialization
ID (1491 on a live Warrior); field 11, the item's source context (11 and 75 seen
live); field 17, a crafted item's maker (`Player-0000-0000000A`); and unique IDs. No candidate item is applied to the baseline;
the existing ordinary-chest comparison contract remains separate.

Primary profession IDs/ranks map to native enums and `prof1Rank`/`prof2Rank`.
Unknown professions and ranks above 300 fail; an explicit empty list means none.
Weapon skill IDs map to native `WeaponSkillValue` entries using trained **base**
ranks, before racial, gear or temporary bonuses. Each equipped weapon must have
an explicit base skill; missing values cannot invoke the engine's maximum-skill
default. Extra learned skills are preserved. Ranks outside 1–300 are rejected.

## Verification and provenance

[warrior-export.v1.json](../fixtures/warrior-export.v1.json) is a synthetic export
with the genuine upstream reference gear/talents and invented tree/node IDs.
It is not a captured client character. The independently configured
[native expectation](fixtures/warrior-export-baseline.v1.json) starts from the
existing genuine Fury job, adding explicit primary profession ranks and base
weapon skills, and setting its display name to the fixture character ID.
Normalized generated input matches it exactly. The Lua reference fixture walks
the actual collector and encoder and produces the same native input.

```sh
lua5.1 addon/tests/run.lua
luajit addon/tests/run.lua
go test ./...
NEEDSIM_ENGINE_CACHE="$PWD/.cache/engines" go test ./worker -run TestRealExportParity -v -count=1
go test -race ./...
go vet ./...
go test ./worker -run '^$' -fuzz FuzzExportItemLink -fuzztime 3s -parallel 2
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o bin/needsim.exe ./service/cmd/needsim
```

The opt-in parity check requires an installed engine. It executes the independent
native input directly, runs the converted input through the worker, and compares
DPS, stdev and uncertainty. It also checks the Lua-to-adapter reference round trip
when Lua 5.1 is installed and executes a supported chest replacement. Unit tests
cover changed talents/gear/skills/options and strict rejection paths without
requiring an engine build.

On Linux on 2026-10-29, the 100-iteration native and converted reference runs
matched at **287.439748731 DPS**, stdev **40.661744642**. This proves fixture and
engine conversion parity. Live character/API/Legacy coverage and native Windows
execution remain pending; use the [addon acceptance checklist](../addon/README.md).
Upstream-derived mapping data retains the [WoWSims license](UPSTREAM_LICENSE).
