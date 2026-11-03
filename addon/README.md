# NeedSim character exporter and Sim loot button

Chunks 06–09's local addon implementation. **No Forever client build has been tested
with this addon yet.** Live gear/API validation below is still required. Warrior
inputs can be collected and converted manually with the [engine adapter](../worker/EXPORT.md);
the [Sim loot button](ROLLS.md) retains requests locally. Automatic Sim-button
the dashboard imports and simulates the copied export (chunks 10–12); the former QR transport was removed.

Copy the entire [NeedSim](NeedSim/) directory into your Forever installation's
`_forever_/Interface/AddOns/` directory, giving
`_forever_/Interface/AddOns/NeedSim/NeedSim_Camelot.toc`. Enable NeedSim in the character
selection AddOns list and log in. The unsuffixed `NeedSim.toc` supplies the same
files as a fallback; verify which TOC your installed client selects.

## Test the button on Retail

Copy the same entire `NeedSim` directory into
`World of Warcraft/_retail_/Interface/AddOns/`, so it contains
`_retail_/Interface/AddOns/NeedSim/NeedSim_Mainline.toc`. Enable **NeedSim (Retail
UI test)** in the AddOns list and log in. The Mainline TOC targets Retail 12.1.5
(interface `120105`); if your patch differs and it is listed as outdated, enable
**Load out of date AddOns** for this UI test.

After logging in on Retail, a **NeedSim Test** button appears below the center
of the screen. Outside combat, click it to open a safe test card, then click
**Sim** beside the card. No group, loot window, or slash command is needed.
Click **NeedSim Test** again for a fresh test. The launcher is Retail-only;
if you load the addon in combat, it appears when combat ends.

For diagnostics or to open the same preview manually, run outside combat:

```text
/needsim diagnostics
/needsim testroll
```

This opens an addon-owned test card using your equipped chest. Click **Sim**;
the button should change to **Test saved**. The preview's Need/Greed/Pass buttons
are disabled and never invoke a game loot action. Use `/needsim testroll <item ID or full link>`
for another item, `/needsim show sim` to inspect the JSON after clicking **Sim**,
and `/needsim testroll hide` (or Escape/the close button) to dismiss the preview.
Opening it again creates a fresh test. Numeric item IDs request missing item data
and retry up to six reads over 2.5 seconds before reporting a lookup failure.
Wait for **Test roll ready**, then click **Sim** to save a request; opening the
card alone does not save one. An empty chest or unresolved item produces an
explicit message; supply a full link if loading still fails. Hiding the preview,
selecting another item, or entering combat cancels a pending item lookup.

The Sim button also attaches to real default Retail loot cards through
`GroupLootFrame_OnShow` and its direct button layout. Normal Need/Greed/Pass stay
independent. Replacement loot UI addons still need their own integration.

Retail is supported for UI testing only. Captures identify `wow_retail`, include
`retail_ui_test_only`, and remain incomplete. Forever talent/profession/weapon
skill readers are skipped. Preview captures additionally include
`loot_ui_test_only`, even on Forever. The service rejects these diagnostics;
Retail characters, item effects and simulations have not been added. Seeing
missing Forever APIs in diagnostics on Retail is expected. Live Retail and
Forever validation still require their respective clients.

## Commands

Run these outside combat:

```text
/needsim diagnostics
/needsim export
/needsim export 14624
/needsim export item:14624:0:0:0:0:0:0:0:60
/needsim show
/needsim show sim
/needsim testroll
/needsim testroll hide
```

`export` without an argument uses the currently equipped chest as the test
candidate. It reports a missing candidate when that slot is empty. To test a
replacement, supply an item ID, `item:` string, or full hyperlink (shift-click an
item into the command). A numeric ID is resolved to its cached full hyperlink;
explicit links retain their exact variants. Candidates require an equipment
location from `C_Item.GetItemInfo`; non-equippable items remain unsupported.

The copy window selects the resulting JSON for Ctrl+C. Save it as a UTF-8 file,
for example `character-export.json`. `/needsim show` reopens the last export.
The last JSON is also stored in `NeedSimDB.last_export_json`; a normal logout or
`/reload` asks the client to write it into
`_forever_/WTF/Account/<account>/SavedVariables/NeedSim.lua`. That file is Lua, not JSON:
use the copy window to obtain the JSON document. Saved-variable restoration is
not assumed to work across client launches.

This manual test uses the v1 envelope's `trigger.type: "sim"` and
`roll_id: 0` as a local convention. It does not observe or initiate a loot roll,
enqueue a simulation, or transfer data automatically.

Each default loot card gets an extra **Sim** button beside the normal roll
choices. Clicking Sim captures one immutable request without casting a loot
vote or dismissing the card. You can then choose Need, Greed or Pass separately;
none of those choices or their confirmation dialogs starts a sim. The addon
caches exact item links at `START_LOOT_ROLL`. Each Sim click opens the copy window with that request; `/needsim show sim`
reopens the latest, and diagnostics lists retained IDs for `/needsim show <request ID>`.
See the [roll guide](ROLLS.md) for behavior, limits, source evidence and live checks.

## Collection and completeness

The export records the character GUID as the stable local ID, class token,
numeric race ID, faction, level, actual `GetBuildInfo` metadata, UTC capture time,
and all 19 [contract slots](../protocol/README.md). It preserves full item links
and parses enchant and signed random-suffix IDs only when those fields are
present. Other variant/bonus fields stay in the original link. JSON escapes
pipes as `\u007c` so WoW's EditBox cannot interpret links as markup; decoding
restores the full link, including localized item names.

A slot is empty only when successful inventory ID, link, and texture reads all
return nil. A pending ID/link, texture without item data, mismatched ID, absent
API, API error, or restricted return makes the slot unavailable. Those entries
retain a reason and appear in `snapshot.missing_fields`. Pending item data gets
up to six reads, with five 0.5-second timers (2.5 seconds of scheduled delay;
frame stalls can extend wall time). Each pass requests missing item data once
per item ID and reads the entire character afresh. The final pass determines
the timestamp and gear; an intermediate snapshot is never exported. One export
can collect at a time. Entering combat or losing access to combat state cancels
collection; start another export when out of combat.

Those retries apply to manual exports. Sim reads the character once at the
click: pending data and combat/access restrictions stay explicitly incomplete.
It never resamples a queued Sim with later equipment, talents, or capture time.

Talent collection (for every class: `Character.lua`) reads the active `C_ClassTalents` config and Generic
`C_Traits` configs for Legacy. It records purchased ranks, numeric tree/node/
definition/spell IDs, and `kind: class|legacy`. Inactive Combat loadouts are
excluded. Pending/staged configs, absent trees/nodes, granted ranks that cannot
be represented as purchased ranks, failed reads and unknown API shapes make
the snapshot incomplete. The adapter currently rejects all purchased Legacy
selections because the pinned engine has no separate Legacy schema.

### Classes

All nine classes use one collector for talents, professions and weapon skills; the
class token is just recorded. A class-specific **options** entry exists only where a
specialization's native options need learned character state: today only the Warrior's
Battle Shout rank (`NS.ClassOptions.WARRIOR`). A class with no entry emits no options
block and is not marked incomplete, so a Mage export is complete and reaches the worker,
which says "Mage is recognized but not verified yet (planned in chunk 24)". Entries are
added next to the specialization that needs them (chunks 23–25).

Where each engine option belongs, so later chunks do not reopen it (classified from the
pinned protos; whether a given item is learnable or detectable in the client is for the
live checklist):

| Option | Class | Belongs to |
|---|---|---|
| Battle Shout rank 7 known | Warrior | character state, collected |
| Hunter ammunition, bag items (quiver) and pet family and training | Hunter | character state, collected (`NS.ClassOptions.HUNTER`; ammo slot 0, bag slots 20-23, the summoned pet's family name and, from its spell book, Cobra Reflexes, Pet Aggression rank (reported but not simulated: the engine dropped it in 2990867) and attack-speed passive, all unverified in the live client; the pet is assumed out for the whole fight) |
| Shaman weapon imbues | Shaman | character state (temporary weapon enchants), decide in chunk 23/24 |
| Paladin aura | Paladin | simulation assumption, dashboard setting |
| Feral Druid toggles (`cannot_shred_target`, `assume_bleed_active`, `prepull_clearcasting`) | Druid | simulation assumptions, dashboard settings |
| Druid Innervate target | Druid | simulation assumption, dashboard setting |
| Rogue options | Rogue | none (empty message) |

The weapon-skill ID list is shared with the worker's adapter (a Go contract test keeps
them equal). **Wands are not collected**: no pinned source gives the client SkillLine ID,
so priest, mage and warlock wand skill is absent and wand candidates stay unsupported
until the checklist below confirms it.

The two primary professions use numeric skill-line IDs and actual ranks from
`GetProfessions`/`GetProfessionInfo`; secondary professions are excluded.
Weapon skills use numeric IDs and base ranks from
`C_SkillInfo.GetSkillLineInfoByID`, excluding temporary/racial/gear bonuses.
The collector currently recognizes the relocated Classic tuple shape (name,
header, expanded, rank, temporary points, modifier, maximum); this signature is
an explicit live-client verification requirement, not established by API
presence. Nil entries are omitted as unlearned; the adapter requires an explicit
skill for each equipped weapon, so an omitted skill cannot silently become 300.
An entirely empty weapon-skill read stays incomplete.

`C_SpellBook.IsSpellKnown(25289)` records the learned Battle Shout rank-7 option
as an explicit boolean. Stance, starting rage, shout use, buffs/consumables,
rotation and encounter belong to the selected simulation preset. These reads
are repeated with every gear retry. Missing APIs, nested restricted values,
and unknown signatures remain incomplete; they never become a default build.

Validate a copied export with the existing service CLI:

```sh
go run ./service/cmd/needsim validate character-export.json
```

A successful read can pass transport validation. An inaccessible input should
receive `incomplete_snapshot` or a structural error, with the diagnostic paths
retained. Do not remove completeness markers to submit a real character. A
transport-valid export still needs to satisfy the adapter's support checks:

```sh
go run ./service/cmd/needsim convert -rotation fury -preset unbuffed-v1 \
  character-export.json > /tmp/needsim-character-job.json
go run ./service/cmd/needsim simulate /tmp/needsim-character-job.json
```

## API baseline and diagnostics

The starting evidence is the community's own
[measured API baseline](https://github.com/Thunderz96/forever-addon-kit/tree/8dc297689059dd204bf8663a05aaa36d6a628b76),
reviewed 2026-10-29: version 1.60.1, build 69893, interface 16001. It reports
modern `C_Item` APIs, missing Classic item globals, a `_Camelot.toc` packaging
signal, and client issues with saved-variable loading. Its
[captured API surface](https://github.com/Thunderz96/forever-addon-kit/blob/8dc297689059dd204bf8663a05aaa36d6a628b76/data/forever_api.json)
contains the APIs used here. This is third-party client evidence, not a test of
NeedSim or certification of the currently installed client.

Trait-walking evidence comes from the kit's
[trait walker](https://github.com/Thunderz96/forever-addon-kit/blob/8dc297689059dd204bf8663a05aaa36d6a628b76/addons/ForeverBeacon/FB_Spells.lua)
and the official exporter's
[Forever talent reader](https://github.com/wowsims/exporter/blob/1ae82913df1adcdafd6c8de11a405416a9c0d92e/Flavors/Forever/Talents.lua).
These establish the investigation starting point. Generic-config coverage of
all active Legacy choices still requires live validation. Unlike the official
reader's forgiving export, NeedSim rejects missing/granted/unknown inputs.

The simulation collector recognizes only the observed `1.60.x` / `16001` family.
Retail Mainline metadata is labeled `wow_retail` / `retail_ui_test_only` for UI
tests, while other metadata remains `unrecognized_forever_client`. Forever's
metadata is checked first because it also reports the Mainline project ID.
Neither a project ID nor version comparison selects a Classic fallback. Diagnostics lists
the observed client metadata and each API's availability. Presence alone does
not establish that a call works. Export calls use protected error handling and
check returned values with `issecretvalue` before inspecting them. Unknown
event registration is protected as well.

## Local verification

From the repository root (Lua 5.1 or LuaJIT is recommended for WoW compatibility):

```sh
lua5.1 addon/tests/run.lua
luajit addon/tests/run.lua
go test ./addon ./protocol
go test ./...
go test -race ./...
go vet ./...
```

The Lua fixture checks cover JSON escaping/arrays, every inventory-slot
mapping, full variants, missing/throwing/restricted APIs, pending item recovery
and retry exhaustion, candidate resolution, gear changes while retrying, combat
interruption, identity, slash commands, copy text, manifest consistency, numeric
class/Legacy traits, staged/missing configs, nested restricted returns, base
weapon ranks, primary profession slots and learned spell options.
Roll fixtures additionally cover the real Sim click handler, loot-choice
independence, cached variants, concurrent items, duplicate clicks, canceled/expired
rolls, recycled frames/IDs, UI/addon event ordering, deferred UI loading/combat
creation, cache/history limits, restricted IDs and failure containment.
Retail fixtures cover its direct-button layout and OnShow callback, absent
Forever APIs, independent loot votes, test-card reuse/copying and service
rejection of both Retail and preview requests.
`go test ./addon` executes the real Lua modules and checks their output with the
Go decoder: both a complete manual Warrior export and an explicit Sim request
pass transport validation with exact links and roll IDs. That Go test skips when no
Lua interpreter is installed. Fixture metadata and gear are synthetic.

To inspect the generated **synthetic** export:

```sh
lua5.1 addon/tests/run.lua --export > /tmp/needsim-export.json
go run ./service/cmd/needsim validate /tmp/needsim-export.json
```

The default Lua fixture deliberately includes an unsupported random variant,
so it is transport-valid but unsuitable for conversion. `--reference` supplies
the upstream-based reference gear/talents instead. See the adapter guide for
the opt-in real-engine parity check, which includes the Lua reference output.
`lua5.1 addon/tests/run.lua --reference-roll [item link]` prints the Sim request for a roll
on that reference character (default: plate chest 12618), which the dashboard's
workflow smoke test pastes into the real page.

## Live Forever acceptance checklist — pending

Record the date, OS, actual version/build/interface, and which TOC loaded.
Retain a sanitized JSON export and API diagnostics with the results.

- Confirm the addon loads and `/needsim diagnostics` reports the expected
  metadata and callable APIs. Check for client Lua errors during all commands.
- On a real character, compare class, numeric race, faction, level, and all 19
  slots with the character window. Check empty shirt/tabard/off-hand slots
  separately from a failed lookup.
- Export enchanted and random-variant items; compare the exact decoded links,
  enchant IDs, signed suffix IDs, and remaining link fields with the game.
- Supply a shift-clicked candidate and a numeric candidate. Check the full link
  and equipment location. Test an empty default chest and a non-equippable item.
- Exercise an uncached item: confirm bounded loading or an unavailable slot;
  it must never become empty. Change gear during a pending export and confirm
  all final gear and the capture time reflect the final read.
- Copy JSON from the actual EditBox, parse it with the CLI, and check that
  decoded hyperlinks and localized names survive. Verify required inputs are
  present or explicitly missing; failed reads must never pass as complete.
- Compare numeric class talent selections/ranks and Legacy selections with
  the visible trees. Confirm Generic configs cover every active Legacy choice
  and inactive class loadouts are excluded. Test uncommitted changes and a
  talent respec during a pending item retry.
- Verify `C_SkillInfo.GetSkillLineInfoByID`'s actual return signature; confirm
  exported values are trained base ranks, without racial/gear/temporary bonuses.
  Test an untrained weapon, a sub-300 skill, profession changes and Battle Shout
  rank-7 book knowledge. Unknown signatures must produce an incomplete export.
- For a supported level-60 Fury character without Legacy selections, compare
  the converted baseline to the same manually configured upstream input and
  simulation preset. Verify unsupported Legacy effects/gear are rejected.
- Run the exporter on a character of **each class** (nine): confirm class token, talents
  (every tree), professions including Jewelcrafting (SkillLine 755, accepted by the
  adapter but not passed to the engine) and weapon skills. Find the Wands SkillLine ID.
  Confirm a character with no weapon skill for a line omits it, not a zero rank.
- Confirm session/request IDs change across exports and `/reload`, while the
  same character GUID remains stable. Observe saved-variable writes/restoration
  separately; do not rely on persistence for identity or exporting.
- Enter combat while a retry is pending; confirm collection stops, gameplay
  remains functional, and a new out-of-combat export succeeds. Test the copy
  window at the intended resolution/UI scale.

Linux and Windows in-game checks are both unverified. Local Lua fixtures cannot
certify client metadata, API semantics, UI/copy behavior, or visible-gear parity.
The [step 08 live-roll checklist](ROLLS.md#live-forever-acceptance--pending) is also
pending on both platforms.
