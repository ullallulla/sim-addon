# NeedSim manual character exporter

Chunk 06's local implementation. **No Forever client build has been tested with
this addon yet.** Live gear/API validation below is still required. This addon
does not yet collect the chunk-07 inputs or send requests to the service.

Copy the entire [NeedSim](NeedSim/) directory into your Forever installation's
`_forever_/Interface/AddOns/` directory, giving
`_forever_/Interface/AddOns/NeedSim/NeedSim_Camelot.toc`. Enable NeedSim in the character
selection AddOns list and log in. The unsuffixed `NeedSim.toc` supplies the same
files as a fallback; verify which TOC your installed client selects.

## Commands

Run these outside combat:

```text
/needsim diagnostics
/needsim export
/needsim export 14624
/needsim export item:14624:0:0:0:0:0:0:0:60
/needsim show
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

This manual test uses the existing v1 envelope's `trigger.type: "need"` and
`roll_id: 0` as a local convention. It does not observe or initiate a loot roll,
enqueue a simulation, capture a screenshot, or transfer data automatically.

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

Talents/Legacy, professions, and weapon skills have required empty arrays plus
explicit entries in `snapshot.missing_fields`. These collectors belong to
chunk 07. **Every chunk-06 export remains incomplete**, including a successful
basic gear capture. Unknown or inaccessible fields are never made into a
default build. Missing required scalar/candidate fields are omitted and marked
missing; those diagnostic documents can also fail structural validation.

Validate a copied export with the existing service CLI:

```sh
go run ./service/cmd/needsim validate character-export.json
```

A normal basic export should receive `incomplete_snapshot`, because the three
chunk-07 inputs are missing. Other errors identify additional missing/invalid
data. Do not remove the completeness markers to submit a real character.

## API baseline and diagnostics

The starting evidence is the community's own
[measured API baseline](https://github.com/Thunderz96/forever-addon-kit/tree/8dc297689059dd204bf8663a05aaa36d6a628b76),
reviewed 2026-10-29: version 1.60.1, build 69893, interface 16001. It reports
modern `C_Item` APIs, missing Classic item globals, a `_Camelot.toc` packaging
signal, and client issues with saved-variable loading. Its
[captured API surface](https://github.com/Thunderz96/forever-addon-kit/blob/8dc297689059dd204bf8663a05aaa36d6a628b76/data/forever_api.json)
contains the APIs used here. This is third-party client evidence, not a test of
NeedSim or certification of the currently installed client.

The addon recognizes only the observed `1.60.x` / `16001` family. Other metadata
is preserved with `unrecognized_forever_client`; neither a Mainline project ID
nor a version-number comparison selects a Classic fallback. Diagnostics lists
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

The 25 Lua fixture checks cover JSON escaping/arrays, every inventory-slot
mapping, full variants, missing/throwing/restricted APIs, pending item recovery
and retry exhaustion, candidate resolution, gear changes while retrying, combat
interruption, identity, slash commands, copy text, and manifest consistency.
`go test ./addon` executes the real Lua modules and checks their output with the
Go decoder: a basic export is rejected as incomplete, while the remaining
contract rules and exact item-link round trip pass. That Go test skips when no
Lua interpreter is installed. Fixture metadata and gear are synthetic.

Local checks on 2026-10-29 passed with Lua 5.1, LuaJIT 2.1, Lua 5.4, and Lua 5.5;
the full Go tests, race checks, and vet also passed. The CLI rejected the
generated basic export with `incomplete_snapshot`, as intended.

To inspect the generated **synthetic, incomplete** export:

```sh
lua5.1 addon/tests/run.lua --export > /tmp/needsim-basic-export.json
go run ./service/cmd/needsim validate /tmp/needsim-basic-export.json
```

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
  decoded hyperlinks and localized names survive. Confirm `incomplete_snapshot`
  for otherwise successful basic exports; chunk-07 fields must stay missing.
- Confirm session/request IDs change across exports and `/reload`, while the
  same character GUID remains stable. Observe saved-variable writes/restoration
  separately; do not rely on persistence for identity or exporting.
- Enter combat while a retry is pending; confirm collection stops, gameplay
  remains functional, and a new out-of-combat export succeeds. Test the copy
  window at the intended resolution/UI scale.

Linux and Windows in-game checks are both unverified. Local Lua fixtures cannot
certify client metadata, API semantics, UI/copy behavior, or visible-gear parity.
