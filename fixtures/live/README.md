# Live client exports

Exports copied from the real WoW Forever client (`NeedSimDB.last_export_json` in
`WTF/Account/<account>/SavedVariables/NeedSim.lua`). The only change is the character GUID,
replaced by `Player-0000-0000000A` everywhere, including the crafter field of crafted links.

| File | Client | Character | Notes |
|---|---|---|---|
| `forever-1.60.1-70790-warrior-level13.json` | 1.60.1, build 70790, interface 16001, Windows 11, 2026-11-05 | Human Warrior, level 13 | Refused as `level_60_only`. Shows the live link shapes: `|cnIQ<quality>:` colours, empty zero fields, specialization 1491 in field 9, item context in field 11, crafter GUID in field 17. |

These are not simulation inputs: no level-60 character has been exported yet.
`worker/live_export_test.go` checks that every equipped link here converts once its level field reads 60.
