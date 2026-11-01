# A separate Sim loot button

Chunk 08 is implemented locally, with Retail UI test support. **Live Retail and
Forever loot UI validation remain pending.**
The addon adds a **Sim** button beside the normal loot choices. Clicking Sim
creates a simulation request without casting a loot vote or closing the card.
Need, Greed, Pass and their confirmation dialogs create no sim requests.

This step captures and retains requests locally and opens a copy window for each
Sim click (chunk 09). The dashboard paste panel (chunk 10) and import API (chunk 11) exist; connecting
them to this workflow is chunk 12, and the button does not claim to have run a
simulation before then.

## Behavior

The Forever and Retail TOCs load `Rolls.lua` after the exporter. It registers `START_LOOT_ROLL`,
`CANCEL_LOOT_ROLL`, `CANCEL_ALL_LOOT_ROLLS`, `ADDON_LOADED` and
`PLAYER_REGEN_ENABLED`. A secure post-hook on the default UI's
`GroupLootFrame_SetupItemDisplay` attaches an independent `UIPanelButtonTemplate`
child beside the card. Retail's alternative `GroupLootFrame_OnShow` callback and
direct `NeedButton`/`PassButton` fields are also supported. The integration does
not replace existing controls, change their
scripts, resize their container, or hook/call `RollOnLoot` or `ConfirmLootRoll`.
Sim can be clicked before choosing a loot vote. Confirmation dialogs do not gate
or cancel an already captured Sim request.

At roll start, the addon caches the exact `GetLootRollItemLink(rollID)` result,
including enchant, suffix and variant fields, and warms the item-data cache.
Missing links get at most six reads with five 0.5-second delays. The cache never
substitutes a base-item lookup or an equipped item for a missing roll link.

Each Sim click reads the character once and immediately serializes a v1 request
with `trigger.type: "sim"` and the actual roll ID. Request IDs share the manual
exporter's session/sequence generator. Every request has its own JSON string;
later gear, talent, skill or character changes cannot mutate it. Rapidly simming
several items keeps their links and snapshots independent.

The button becomes disabled with **Requested**, or **Incomplete** if collection
failed completeness checks. Retail/preview captures instead show **Test saved**.
Repeated clicks and UI refreshes create one request
per cached roll generation. Reused cards bind to their currently displayed roll;
stale/hidden cards and canceled or expired rolls cannot create a request. The
Sim control hides with its parent card, and cancellation/expiration hides it
explicitly. Ending a roll does not remove a captured request.

There are no character retries for Sim. Pending equipment/candidate data retains
its missing paths plus `sim_exact_capture_item_data_pending`. Missing roll links
add `sim_roll_item_unavailable`, with the lookup error when available. Combat adds
`sim_capture_in_combat`; an inaccessible combat API adds its own reason. Existing
missing traits/skills, unknown client metadata and other unsupported flags remain
intact. These diagnostics cannot pass service completeness validation. A
transport-valid request can still contain Legacy/effects unsupported by the
strict engine adapter. No older complete snapshot is substituted for the click.

## UI lifecycle and limits

The default four card buttons are created outside combat. If the UI loads later,
`ADDON_LOADED` installs the integration; creation deferred by combat is retried
on `PLAYER_REGEN_ENABLED`. Both UI-first and addon-first delivery of roll-start
events are handled, as are cards displayed later from the game's waiting list.
Rolls already in progress when the addon loads are not reconstructed; a card
without an observed start has no active Sim button.

The integration targets the default Forever and Retail loot cards. Replacement
loot UIs that do not use the supported item-display/OnShow callbacks need a separate attachment
adapter. Diagnostics reports when the default UI has not loaded. Gamepad layout,
clipping, right-edge placement and combat/taint behavior require live checks;
creating the button successfully is not layout certification.

The latest 32 requests are retained in click order. Overflow discards the oldest
with a chat message. `NeedSimDB.sim_requests` stores the same JSON strings for
normal saved-variable writes. This is diagnostic history, not a durable queue;
it is not restored after addon reload. Forever saved-variable restoration remains
unverified. Old `need_requests` data does not start simulations.

Up to 128 rolls are tracked; overflow is reported and skipped. Roll records
expire at the supplied duration (1–600,000 ms). A changed non-nil loot handle
identifies a reused roll ID before expiration. Repeated starts with the same
ID/handle retain the deduplication marker; without a distinguishing handle, an
old record stays until expiration. Old timers cannot expire a newer generation.

Unavailable APIs, failed event registration and UI/callback exceptions disable
Sim buttons with a diagnostic reason. Their errors stay contained; manual export
and normal game voting remain independent. Incoming event IDs and returned data
are checked for secrets. `/reload` reinstalls a disabled integration.

## Inspect requests

```text
/needsim diagnostics
/needsim show sim
/needsim show <request ID>
```

Diagnostics lists UI availability, cached rolls, and retained request IDs and
completeness.

A Sim click opens the copy window automatically, after the request is frozen and
saved. The window shows the candidate item, capture time, request ID and
completeness (an incomplete snapshot lists its first few problems and says the
dashboard will reject it), and selects the complete JSON for Ctrl+C. The text is
read-only in effect: typing in the box restores the export. **Select all**
re-selects it; Escape or the close button hides it. Behavior worth knowing:

- If the window already shows a different request, the new one does **not**
  replace it. The window and chat name the newer request; `/needsim show <ID>`
  switches. Explicit `/needsim show` and manual exports always replace the text.
- In combat the window is deferred. The request stays frozen (the character is
  never recaptured) and opens when combat ends; `/needsim show <ID>` works sooner.
- A window failure keeps the request; reopen it with `/needsim show <ID>`.
- An export over 256 KiB fails on that roll only (**Failed**); it is never truncated
  or split.

Manual exports keep their separate retry loop and also use this window.

For an immediate UI check without a group roll, click the **NeedSim Test**
button below the screen center on Retail. It appears automatically outside
combat and opens a fresh preview on each click, without a slash command or
native loot window. Alternatively, use `/needsim testroll [item ID or link]`
outside combat on either client (default: equipped chest). It opens an addon-owned card
with disabled loot-choice buttons and the same Sim handler. It does not emit
native loot events, modify real roll cards or call the loot-vote functions. Close
it with Escape/the close button or `/needsim testroll hide`; reopening resets it.
It has private roll state, so its diagnostic roll ID zero cannot collide with
a real game roll ID zero. Preview requests always include `loot_ui_test_only`
and stay incomplete.

Numeric preview IDs request missing item data and retry the link lookup up to
six times over 2.5 seconds. Hiding the preview, selecting a new item, or entering
combat cancels pending loading. Wait for the card, then click **Sim** before
using `/needsim show sim`; opening a preview does not capture a request.
Only the preview's item lookup retries; a Sim click still freezes the character
exactly once. An unresolved link reports its lookup reason and allows a full
item hyperlink instead; no base-item link is fabricated.

Retail loads `NeedSim_Mainline.toc` (interface `120105`), identifies its captures
as `wow_retail` with `retail_ui_test_only`, and skips Forever's Warrior data
readers. No Retail simulation mapping is supplied; the existing service rejects
the product and completeness markers. Follow the [Retail installation and test steps](README.md#test-the-button-on-retail).
A preview exercises the shared click handler; an actual Retail group roll is
still required to validate attachment.

New manual and Sim-button exports use `sim`. The service and JSON Schema also
accept legacy saved `need` exports for compatibility; accepting old data does
not connect loot votes to simulation. Other trigger values remain invalid.

## Source evidence

Inspected 2026-10-29, pinned `Gethe/wow-ui-source` Forever commit
`ca8368f2f2380cbe696854f7f2646387c278a61b` (Blizzard UI source mirror):

- [GroupLootFrame.lua](https://github.com/Gethe/wow-ui-source/blob/ca8368f2f2380cbe696854f7f2646387c278a61b/Interface/AddOns/Blizzard_UIPanels_Game/Mainline/GroupLootFrame.lua)
  assigns `rollID` before showing reusable cards and calls the shared
  `GroupLootFrame_SetupItemDisplay` for both ordinary and gamepad cards.
- [GroupLootFrame.xml](https://github.com/Gethe/wow-ui-source/blob/ca8368f2f2380cbe696854f7f2646387c278a61b/Interface/AddOns/Blizzard_UIPanels_Game/Mainline/GroupLootFrame.xml)
  defines the four default cards, `LootButtonContainer`, and existing loot-vote
  callbacks. The Sim button uses its own template and click handler.

This supports the attachment design; only an actual client can verify layout,
protected-action behavior and compatibility with installed loot UI addons.

Retail was inspected at commit `15881d522c44cd106d3d8660106ec9f9d2f44167`:
[version.txt](https://github.com/Gethe/wow-ui-source/blob/15881d522c44cd106d3d8660106ec9f9d2f44167/version.txt)
reports `12.1.5.70575`;
[GroupLootFrame.lua](https://github.com/Gethe/wow-ui-source/blob/15881d522c44cd106d3d8660106ec9f9d2f44167/Interface/AddOns/Blizzard_UIPanels_Game/Mainline/GroupLootFrame.lua)
uses `GroupLootFrame_OnShow`, and
[GroupLootFrame.xml](https://github.com/Gethe/wow-ui-source/blob/15881d522c44cd106d3d8660106ec9f9d2f44167/Interface/AddOns/Blizzard_UIPanels_Game/Mainline/GroupLootFrame.xml)
places loot buttons directly on the card. This source evidence is separate
from a live test of NeedSim.

## Local verification

Verified on the Linux development host: 63 fixtures pass in Lua 5.1 and LuaJIT;
the full Go race suite, `go vet`, and a Lua Sim JSON/service validation round
trip pass. HTTP tests require local loopback listeners.

```sh
lua5.1 addon/tests/run.lua
luajit addon/tests/run.lua
go test ./addon ./protocol
go test -race ./...
go vet ./...
lua5.1 addon/tests/run.lua --sim > /tmp/needsim-sim.json
go run ./service/cmd/needsim validate /tmp/needsim-sim.json
```

Lua fixtures exercise the actual Sim click handler and mocked reusable loot
frames, not a second implementation of request creation. They cover cached
variants, independent loot votes/confirmations, duplicate clicks, rapid items,
immutable snapshots, canceled/expired rolls, reused cards/IDs, event order,
queued cards, UI loading/combat deferral, missing data, bounds and failure
containment. The Go addon test decodes actual Lua output and validates `sim`,
roll identity, the exact candidate link and unchanged character equipment.
Retail/preview cases also verify UI-only markers, missing Forever APIs, the
alternate native card layout, disabled preview votes and rejection by the service.
The legacy `need` protocol fixture remains a compatibility regression case.
Fixture metadata is synthetic, not a captured/tested client build.

## Live Retail test — pending

Use the [Retail test steps](README.md#test-the-button-on-retail) and record the
actual build/interface, TOC and loot addons. Check the preview, copy/reopen/close,
then real group-loot cards, card reuse, multiple items, UI scale and combat.
Confirm **Test saved**, `wow_retail`, and service rejection; ordinary loot votes
must remain functional and create no requests. Retail UI success does not
certify Forever API collection or engine parity.

## Live Forever acceptance — pending

Record date, OS, client version/build/interface, TOC, loot UI/addon versions and
sanitized diagnostics/JSON. No Linux or Windows in-game result has been recorded.

- Confirm every default roll card shows one Sim button beside Need/Greed/Pass,
  with no overlap at intended resolutions/UI scales or screen edges. Verify
  button hover/click placement, clipping, gamepad and the actual loot UI in use.
- Click Sim and confirm the card stays open and no game vote is cast. Inspect
  the exact item link, roll ID, character data and capture time. Then select
  Need, Greed or Pass and verify normal game behavior with no extra sim request.
- Exercise confirmation acceptance, Cancel and Escape for ordinary loot votes;
  none may create a Sim request. A captured Sim must remain inspectable.
- Roll several simultaneous items, including identical IDs with different
  variants. Click Sim rapidly/in a different order, double-click, and allow
  queued cards to reuse visible frames. Verify exactly one correct request per
  roll generation with independent snapshots.
- Change gear/talents between clicks and after capture. Exercise uncached
  items and combat; incomplete flags must survive copying and be rejected by
  the service, without a later silent character recapture.
- Copy window: confirm it opens on a Sim click with the text focused and fully
  selected, that Ctrl+C copies the whole export, and that a large export scrolls.
  Confirm Escape and the close button release keyboard focus, Select all works,
  a second Sim does not replace showing text, and an in-combat Sim defers the
  window until combat ends. Paste the clipboard into a UTF-8 file and validate it
  on both Linux and Windows.
- Cancel/expire one roll or all rolls, leave the group/change zones, hide/reuse
  cards and receive late callbacks. Sim must hide or bind to the current roll;
  an old timer or click must never create a request for a different item.
- Load/reload during combat and while rolls are already in progress. Confirm
  deferred button creation resumes on leaving combat, unsupported replacement
  UIs are diagnosed, and there are no Lua, taint or protected-action errors.
  Verify normal voting with Sim unavailable or a collector API failing.
- Copy `/needsim show sim` and IDs from diagnostics to UTF-8 JSON and validate
  them. Check saved-variable writes/restoration separately.
