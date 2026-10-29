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
- `difference.uncertainty`: an approximate conservative 95% normal interval for
  the absolute difference.
- `difference.outcome`: `upgrade` if the interval is wholly positive,
  `downgrade` if wholly negative, or `inconclusive` if it includes zero.

Both runs share the same random seed. Their correlation is unknown from the
CLI's aggregate output, so the service does not assume independence or claim
paired per-fight samples. It uses the Cauchy–Schwarz upper bound:

```text
SE_upper = (baseline_stdev + candidate_stdev) / sqrt(iterations)
interval = difference +/- 1.96 * SE_upper
```

The method is labeled `conservative_normal_bound`, with
`standard_error_upper_bound` rather than an exact standard error. The normal
approximation concerns sampling variation under the selected engine model; it
does not measure model accuracy. A positive mean difference can remain
inconclusive. More iterations may narrow the interval.

Each call saves its normalized request under `comparisons/comparison-*` next to
the native executable. A successful call adds `summary.json`. Each variant has
its own fresh `runs/run-*` directory with the exact native input, output, job and
bounded log, referenced in the response. The outer request ID labels both
variants. Reusing a request ID runs a new comparison; caching, deduplication,
retention and persistent history are later work.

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
