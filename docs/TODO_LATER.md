# Things to do later (saved 2026-11-02)

Nothing here has been done. Order matters for the first four.

## Before friends can get releases

1. **Make the release signing key.** Run `go run ./service/cmd/needsim release keygen`.
   - It writes the private key outside the repo (your user config folder) and prints a public key line.
   - Put that one line in `service/update/release.pub` and commit it.
   - **Back up the private key** somewhere safe. Never commit it. Without the public key committed, every build
     refuses updates; without the private key you cannot publish updates.
2. **Create a private GitHub repo for releases only** (for example `needsim-releases`). Keep it separate from the
   source repo (`ullallulla/sim-addon`) so the shared token cannot read your source.
3. **Create the read-only token.** GitHub → Settings → Developer settings → Fine-grained personal access tokens.
   - Resource owner: you. Repository access: only the releases repo. Permission: Contents → Read-only.
   - Pick an expiry (max one year) and put the date in your calendar.
   - One token is shared with all friends. They do not need GitHub accounts. Details: `docs/RELEASING.md`.
4. **Test the real GitHub flow yourself first.** Real GitHub has never been tried (only a local fake):
   - Build both engines and packages (`docs/RELEASING.md`, "Each release"), upload the zips, `release.json` and
     `release.json.sig` to a release tagged `v0.2.0` in the releases repo.
   - From an older install run `needsim update --repo YOU/needsim-releases --token TOKEN`, then `--check`, then update.
   - Confirm the read-only token can download the release files from the private repo. If it cannot, tell me and I'll fix it.
5. Send friends `docs/FRIENDS.md` (it is also inside the zip) plus the repo name and token.

## Windows checks (I was told not to run these; you will)

Run section B of `docs/LIVE_CHECKLIST.md` on a real Windows machine. The riskiest items:
- the launcher hand-over after `needsim.exe update` (never run on Windows),
- whether SmartScreen or Defender blocks the unsigned `needsim.exe` / `wowsimcli.exe`,
- the data folder (`%LocalAppData%\needsim`), the stale-lock takeover and Ctrl+C handling.

Note: one Wine run (not Windows) was done before you said to stop; its result is written in `docs/RELEASING.md`
and `docs/IMPLEMENTATION_CHUNKS.md` labeled "Wine". Delete those lines if you would rather not keep them.

## When the Forever game is released

Run the rest of `docs/LIVE_CHECKLIST.md` and the addon's own checklist in `addon/README.md` and `addon/ROLLS.md`:
the addon in the real client, real loot rolls, the full-payload copy/paste, and the measurements in section C.
Also check the Hunter pet training reads: that `C_SpellBook.IsSpellKnown(spellID, pet bank)` answers for pet spells (Cobra Reflexes 25077; Pet Aggression 6311-6317 is still read but no longer simulated, because the engine found nothing in the game that teaches it) and that the creature's Faster or Slower Attack passive (1263099-1263114) is visible in the pet's spell book. Also check that an item link's random suffix number is the engine's suffix ID (the 87 IDs 12718-13199 in the engine database; labelled `suffix_unverified` until then), and check the Hunter collector in the client: ammo in slot 0, quivers in bag slots 20-23, `UnitExists`/`UnitCreatureFamily("pet")` (English name?), and that a pet really is out all fight. Also check whether the Balance reference's SAF-T Clever Dynamite (260814) needs Engineering in the game; the converter treats it as not needing it because upstream's own suite runs it without. Also find the race IDs of Forever's new races (upstream's Mage suite names High Order Skyborne as its primary race; the converter refuses any race outside the original eight), and the client SkillLine ID for Wands (priest, mage and warlock wand skill is not collected until then).

## Decisions I am waiting on

- Rank buffs (since engine 2990867): the Strength of Earth and Grace of Air totems and the blessings of Might and Wisdom are switches that
  set rank 1, the trainer's top rank, as upstream's FullBuffs does. The book rank (2) is not offered. Say if you want a rank choice.

- Healers: nothing to decide. WoWSims Forever marks all four healer specs as a gear planner with no simulation planned, so they will not be added.
- Enhancement Shaman: nothing to decide. The weapon imbue defaults to Windfury and is a dashboard choice. Check in the live client whether the imbue can be read from the game.

## Not built (say if you want any of these)

Installers; start at login (deliberately not built: only a printed systemd unit for servers exists); a first-run wizard;

## Click through the encounter editor

The encounter editor under "Fight and buffs" (targets, saved encounters, execute windows, area types) was only syntax-checked; no browser was available. Open the dashboard and check:
- loading each saved encounter (Movement, Dynamic Adds, Custom Boss) fills the target boxes, including their special inputs;
- editing a field switches the preset to "Custom", Add and Remove target work, and "Back to the default encounter" clears it;
- the choices survive a page reload (they are kept in the browser) and are shown in the result's options line;
- an import with a changed encounter runs, and its result carries the note that the encounter is not checked against upstream's results.

## Click through the import queue and the automatic rotation (added 2026-11-03)

Importing while a comparison runs, and picking the rotation from the pasted export, were checked by running the real
`dashboard.js` against a fake page and service in Node, and the service side with the real engine, but never in a
browser. `scripts/workflow-smoke.mjs` covers part of it once Playwright and a browser are installed. Open the dashboard and check:
- pasting a Warrior Arms export switches the rotation to Arms and the note under the menu says why; a Mage export
  then switches to a Mage rotation; picking Frost by hand, then pasting another Mage export, keeps Frost;
- a healer build (for example a Holy Priest) changes nothing and the note says no simulated rotation fits;
- Import & simulate stays enabled while a comparison runs; a second import shows "1 comparison is ahead of this one";
- when the first one finishes while the second is shown, it appears under the progress with its verdict and an
  Open button; opening it shows its result, and "Show the comparison in progress" goes back to the second;
- the layout of the new note, the queue line and the two buttons on a phone-width window;
- History (added 2026-11-04): Open on an older row retitles the panel "Earlier comparison: <item>, <time>", highlights that
  row with its button reading "Shown", and shows "Back to the latest comparison", which returns; checked only against a fake page in Node;
- the rotation and preset menus, now loaded from the service (`GET /api/v1/rotations`): they fill in on page load with
  all 31 rotations in their groups, Enhancement Shaman's reference preset says "needs Engineering 300", a Rogue rotation
  offers only "Reference consumables and poisons", and picking a reference preset then another rotation keeps a
  reference preset; with the service stopped, the menu says rotations are unavailable and fills in once it is back.

## Engine bumps

The first real bump (f2a4871 to 2990867) was done on 2026-11-04 on branch `engine-bump-2990867`; what it needed by hand is in
docs/RELEASING.md. When upstream moves again, run `go run ./scripts/engine-bump -revision <commit>`.

**Bump to f6ef2e6 (2026-11-24, branch `engine-bump-f6ef2e6`, not committed yet): left for later.** Every test passes against the new
engine. Still to do:
- Rewrite the hand-written provenance text (`recipe`, `upstream_check`, `note`, `talents_source`) of every reference fixture except
  Hunter's, which is done. The text still names the old gear (Rogue `p1_muti`, Mage `p1Arcane`, Warrior Protection `prebis`, Warlock
  `preraid`, Shaman `testing` builds) and quotes the old recorded numbers; the new ones are in the engine-gated tests.
- Add "what the f6ef2e6 bump needed by hand" to docs/RELEASING.md and an entry to docs/IMPLEMENTATION_CHUNKS.md.
- Upstream's Warlock `.results` predate its item database update, so six Warlock lines don't reproduce at f6ef2e6; the tests check
  the engine's values (`staleWarlockLines` in worker/warlock_test.go). Drop entries when upstream regenerates them.
- The browser smoke scripts were not run (Playwright not installed).

New upstream rotations from that bump, not offered here yet (say if you want any). None of them is in upstream's recorded test results,
so like `arcaneFireFill` they could only be offered unverified:
- Hunter: `default_hawks` (Melee Weave with hawks), `default_mm` (Melee Weave, MM) and `turret_multi` (Turret with Multi-Shot), and the
  Hunter build files `bm`, `bm_weave`, `mm`, `mm_weave`, `sv` and `sv_weave`.
- Upstream's suites also run "book rank" variants of the Hunter, Mage, Warrior and Enhancement rotations (the same APL with a
  higher-rank spell from a book). Ours cast what the APL names.
