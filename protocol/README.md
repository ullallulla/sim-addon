# Export contract v1

The addon and service share the types in [request.go](request.go), the structural
[JSON Schema](request-v1.schema.json), and the synthetic
[Warrior fixture](../fixtures/warrior-request.v1.json). This format is independent
of WoWSims' input format. The [Warrior adapter](../worker/EXPORT.md) translates
the supported subset into the pinned engine's input.

## Envelope and identity

Every export includes `protocol_version: 1`, `request_id`, `session_id`,
`addon_version`, `client`, `captured_at`, `trigger`, `snapshot`, `character`, and
`candidate`. Field names are case-sensitive and unknown fields are rejected.

- `request_id` identifies one logical export. Retransmission must preserve it.
- `session_id` identifies an addon session. A new session must use a new ID so
  reused game roll IDs cannot collide across logins.
- `character.id` is a stable local identifier, without requiring a name or realm.
- These identifiers use 1–128 ASCII letters/digits plus `.`, `_`, `:`, and `-`,
  beginning with a letter or digit. They are identifiers, not file paths.
- `client.product` is `wow_forever`. Version, build, and interface metadata are
  required; their presence does not certify a client build as tested.
- `captured_at` is an RFC 3339 timestamp with a timezone.
- New addon exports use `trigger.type: "sim"` for an explicit simulation request.
  `need` remains accepted for legacy saved v1 exports; accepting it does not
  connect game loot votes to simulation. Other trigger types are rejected.
  `roll_id` is an explicit non-negative integer; omitting it differs from zero.

One request is one UTF-8 JSON document of at most 256 KiB. Duplicate object keys,
`null`, trailing documents, and nesting beyond the decoder limit are rejected.
Use `[]` for empty arrays and omit optional properties. JSON Schema describes
structure; the Go validator additionally enforces the semantic rules below.

## Character and equipment

The snapshot contains class, numeric race ID, faction (`alliance` or `horde`),
level, equipment, talents, professions, and weapon skills. The class token is one
of the nine Forever classes, such as `WARRIOR`. The contract permits levels 1–255;
this is transport validation and does not assert engine level support.

All 19 slots must be explicitly present:

```text
head neck shoulder shirt chest waist legs feet wrist hands
finger1 finger2 trinket1 trinket2 back main_hand off_hand ranged tabard
```

An item entry preserves its positive `id` and full `link`, either an `item:` string
or a WoW hyperlink. The ID encoded in the link must match `id`. Optional
`enchant_id` and `random_suffix_id` preserve parsed metadata; absent optional
metadata is not silently defaulted to zero. Zero is a valid explicit enchant ID,
and random suffix IDs may be negative. Link/metadata reconciliation and actual
item support belong to the engine adapter.

The candidate contains an item entry plus `equip_location`, for example
`INVTYPE_CHEST`. This token is recorded here; legal replacement slots and equip
restrictions will be checked by the engine adapter.

Slot states are distinct:

```json
{"status":"equipped","item":{"id":11726,"link":"item:11726:0"}}
```

```json
{"status":"empty"}
```

```json
{"status":"unavailable","reason":"item_data_pending"}
```

An empty slot means the character actually wears nothing there. An unavailable
slot means a lookup failed or is pending; it must never become empty to pass
validation. Equipped slots require an item. Empty and unavailable slots omit
`item`, and unavailable slots require a reason.

Talent selections carry `tree_id`, `node_id`, `spell_id`, and purchased `rank` as
positive integers. Nodes are unique within a tree. New exports also include
`kind` (`class` or `legacy`) and numeric `definition_id`; conversion requires
these fields to distinguish unknown Legacy effects from supported class talents.
The older transport-only fixture may omit them. Professions and weapon skills
carry positive `id` and `rank` pairs, with unique IDs within each list. All three
lists are required, even when empty. Authenticity, talent mapping, and supported
effects are verified by the engine adapter. Weapon skill ranks are trained base
ranks, excluding temporary, racial, and gear modifiers, which the engine adds.
Only the two primary professions are exported; secondary skills are excluded.

`character.warrior`, when present, requires the explicit boolean
`has_battle_shout_rank_7`. The transport still accepts older exports without this
object; Warrior conversion rejects its absence. The selected simulation preset
controls stance, starting rage, shout use, and other simulation choices separately.

## Completeness

The validator accepts a snapshot only when:

- `snapshot.complete` is `true`;
- `snapshot.missing_fields` and `snapshot.unsupported_features` are present and
  empty arrays;
- every required slot is present and none has status `unavailable`;
- the rest of the contract validates.

Incomplete exports remain representable for addon diagnostics. Record missing
field paths and reasons explicitly, then recapture/resend when complete. The API
rejects incomplete exports even if the exporter accidentally sets `complete` to
`true` while equipment remains unavailable.

The [manual addon exporter](../addon/README.md) uses `sim` with roll ID zero as
a manual-test convention. The separate [Sim loot button](../addon/ROLLS.md)
records the actual roll ID and cached candidate link. It freezes one character
read per Sim click. Loot choices and their confirmation dialogs never produce
simulation requests. Pending or restricted reads stay incomplete rather than
retrying with a later character. Both export paths preserve missing/unsupported
Warrior inputs; transport validity does not imply engine adapter support.

This extends the v1 trigger enum without changing existing fields or the meaning
of saved `need` exports. Older services accepting only `need` must be updated
before reading new `sim` exports; the addon never disguises Sim clicks as Need.

Retail UI diagnostics identify `client.product: "wow_retail"`, include
`retail_ui_test_only`, and stay incomplete; the service rejects them. The
synthetic `/needsim testroll` preview always adds `loot_ui_test_only` and remains
incomplete, including on Forever. These test paths do not extend engine support
or make test snapshots eligible for simulation.

## Responses and versioning

Successful validation returns:

```json
{"valid":true,"request_id":"fixture-need-001","protocol_version":1,"simulation_available":false}
```

This does not enqueue work or claim that a character, item, level, or talent build
is supported by a simulator. Dashboard import, persistent deduplication, and worker
execution are subsequent chunks.

Errors use one envelope in both the CLI and HTTP API:

```json
{"error":{"code":"invalid_request","message":"Request does not satisfy the v1 export contract.","issues":[{"path":"character.equipment.head","message":"Required slot; use status empty for an unequipped slot."}]}}
```

The core codes are `invalid_json`, `request_too_large`,
`unsupported_protocol_version`, `invalid_request`, `incomplete_snapshot`, and
`unsupported_features`. `issues` is optional. The HTTP API additionally uses
`unsupported_media_type`, `method_not_allowed`, `not_found`, and `forbidden`.
The CLI uses `file_error` for unreadable files.

Exports with another protocol version are rejected before interpreting that
version's fields. Required fields or changes to their meaning require a new
protocol version. Coordinate any new fields with both addon and service releases;
v1 consumers reject unrecognized fields rather than discard them.
