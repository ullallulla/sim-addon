# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

The design surface is the local browser dashboard (`dashboard/`, served by `needsim serve` at http://127.0.0.1:7331). The in-game part is a WoW Forever Lua addon (`addon/NeedSim/`) whose frames follow the game client's own UI, not this record's design work.

## Users

The maintainer and a small group of friends who play WoW Forever together. Most friends are on Windows and are not comfortable with terminals: after installing (unzip, copy the addon, start the service), the dashboard is the only part of NeedSim they really see and use.

They use it in two moments, equally:
- **During a loot roll**, mid-dungeon or raid: they click Sim on the roll, copy the export, alt-tab to the dashboard and paste, with the roll still open.
- **Between pulls or after a run**: they reopen earlier comparisons from the History and read the detail (intervals, per-placement rows, ability breakdown, labels).

## Product Purpose

NeedSim answers "how does this drop change my damage (or, for a tank, my threat and damage taken)?" for the character as it is right now, by running the real WoWSims Forever simulator on the player's own computer. Nothing is uploaded.

Success is a player who reads the numbers and makes their own call: the result leads with the DPS (or TPS/DTPS) difference and its uncertainty interval for each legal placement of the item, and the verdict word (upgrade, downgrade, practically the same, inconclusive, unverified) supports the numbers rather than replacing them.

## Positioning

One click from the in-game loot roll (a separate Sim button that never casts a vote) to a paired comparison run by the official WoWSims Forever engine on the exact exported character: their real talents, gear, professions and class state, every legal slot the item can go in, and a statistical interval on the difference. It runs locally and says plainly where its result is not backed by upstream's own recorded results.

## Operating Context

- The workflow is **Sim → Ctrl+C in the export window → paste into the dashboard → Import & simulate**. Results update in the page as the comparison runs; several imports queue and run one after another.
- WoW and the service run on the same computer (Linux or Windows); the dashboard is reached only through loopback.
- Comparisons take seconds to tens of seconds; the page shows queued, running and finished states and keeps a history that survives restarts.
- Settings people change: the rotation (an upstream APL, chosen automatically from the export and changeable), a preset (reference consumables or unbuffed), and fight and buff options (length, iterations, raid buffs, debuffs, the encounter).

## Capabilities and Constraints

- Simulates every damage spec WoWSims Forever supports and three tanks (Protection Warrior, Protection Paladin, Feral Bear). Healers are not simulated: upstream offers only a gear planner for them, so no rotation fits a healer build.
- Every result states its assumptions: what the export could not carry (the Holy Shock swap set, a Warlock's demon and shards, a pet's training), item effects the engine does not simulate (labelled unverified, never given a verdict), and encounters not covered by upstream's recorded results.
- Only rotations upstream ships (APLs) are offered; none are hand-written.
- Level 60 only, as the engine is.
- The Forever client is not released: the addon and the copy/paste step have not been tried in the real game, and the dashboard has only been exercised against the service, never by the friends.
- Terminology to keep: *Sim* (the in-game button), *export*, *Import & simulate*, *rotation*, *preset*, *placement* (a slot the item can go in), *comparison*, *History*.
  On the page: *simulator*, not "worker" or "engine"; a rotation, not an "APL"; *simulated fights*, with *iterations* only as the option's own name; *the item* or *the dropped item*, not "candidate"; error codes only as a secondary "Code for a bug report" line.

## Brand Commitments

- Name: **NeedSim**. Icon: `assets/icon.svg`.
- Voice (from the existing docs and result text): plain, factual, specific; it says what was and was not checked and never overstates certainty.
- Credit to the engine: "Powered by WoWSims Forever".

## Evidence on Hand

- Real engine results reproduced against upstream's recorded test lines for every supported spec (see `docs/IMPLEMENTATION_CHUNKS.md`).
- Synthetic test exports built from upstream reference gear and talents (`fixtures/*-export.v1.json`); there are no captured exports from the real client yet.
- No users' testimonials, screenshots of real use, or live-client measurements exist; future work must not invent them.

## Product Principles

1. **Numbers first, honestly bounded.** The difference and its interval lead; the verdict word helps, it does not decide for the player.
2. **Never look more certain than the engine is.** Unsimulated effects, unverified setups and assumptions are stated with the result, not hidden behind a verdict.
3. **Serve the roll and the review.** A result must be readable in the seconds a roll allows, and its detail must hold up when read calmly afterwards.
4. **The dashboard is the product for most users.** Friends who never open a terminal must be able to understand every state, error and setting from the page itself.
5. **The player's character, as it is.** Simulate the exported talents, gear and state; do not substitute defaults silently, and say when something had to be assumed.
