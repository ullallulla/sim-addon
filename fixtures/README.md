# Fixtures

`warrior-request.v1.json` is a synthetic, sanitized **protocol fixture** for a
level-60 Warrior. Empty slots are intentionally empty, not failed lookups. Its
talent identifiers are invented test identifiers; its client metadata and gear
are illustrative. It is not a real Forever export, a Fury reference build, or
a validated WoWSims simulation input.
Its `need` trigger is retained as a legacy v1 compatibility case; current addon
exports use `sim`, and ordinary game Need votes create no simulation requests.

An incomplete export can be made from this fixture by changing a slot to
`{"status":"unavailable","reason":"item_data_pending"}`, setting
`snapshot.complete` to `false`, and recording the slot path in
`snapshot.missing_fields`. The service must reject that request with a structured
error. Do not change the slot to `empty` to make validation succeed.

The chunk-02 `engine smoke` command generates a native upstream reference request
from the pinned Fury gear/APL into its ignored build cache. See the
[engine guide](../worker/README.md). This export-format fixture is separate from
that native input. Chunk 03 adds the genuine committed worker job at
`worker/fixtures/warrior-fury.v1.json`.

Chunk 07 adds `warrior-export.v1.json`: a **synthetic export with genuine upstream
reference gear and talents**, explicit Engineering/Blacksmithing ranks and base
weapon skills, and the current `sim` trigger. Trait tree/node IDs are invented;
numeric talent definitions and
spells come from the pinned upstream mapping. Client metadata is illustrative,
not a captured/tested build. Shirt/tabard are empty. This fixture can be converted
with `needsim convert -rotation fury -preset fury-reference-v1` and run through
the real worker. Its candidate is separate from that baseline.

The independent native expectation is
`worker/fixtures/warrior-export-baseline.v1.json`; it adds explicit ranks/skills to
the existing genuine Fury fixture. The addon also supplies synthetic API returns
for these inputs in `addon/tests/reference.lua`, exercised through the actual Lua
collector and encoder. See the [adapter guide](../worker/EXPORT.md) for parity
verification, assumptions, limitations and live checks still pending.

`warrior-export.v1.json` is the Fury reference export; `warrior-arms-export.v1.json` is its Arms
counterpart (gear `p1_arms`, the upstream Arms talent string expanded into client talent
selections, a two-handed weapon and an empty off hand, and a two-handed candidate). Both are
synthetic exports built from upstream's reference data, not captures from the live Forever
client, which is not released.
