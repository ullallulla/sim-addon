# Fixtures

`warrior-request.v1.json` is a synthetic, sanitized **protocol fixture** for a
level-60 Warrior. Empty slots are intentionally empty, not failed lookups. Its
talent identifiers are invented test identifiers; its client metadata and gear
are illustrative. It is not a real Forever export, a Fury reference build, or
a validated WoWSims simulation input.

An incomplete export can be made from this fixture by changing a slot to
`{"status":"unavailable","reason":"item_data_pending"}`, setting
`snapshot.complete` to `false`, and recording the slot path in
`snapshot.missing_fields`. The service must reject that request with a structured
error. Do not change the slot to `empty` to make validation succeed.

The chunk-02 `engine smoke` command generates a native upstream reference request
from the pinned Fury gear/APL into its ignored build cache. See the
[engine guide](../worker/README.md). This export-format fixture is separate from
that native input. Chunk 03 adds the genuine committed worker job at
`worker/fixtures/warrior-fury.v1.json`. Conversion of addon exports into engine
requests remains a later adapter step.
