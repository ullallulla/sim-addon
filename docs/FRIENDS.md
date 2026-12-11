# NeedSim — quick start

NeedSim compares a loot drop with your gear in WoW Forever by running the real WoWSims
Forever simulator on your own computer. Nothing is uploaded anywhere.

**Status you should know about:** the Forever game is not released yet, so the addon has
not been tried in the real game. The simulator side is tested; the game side is not. Results
are labeled when an item's effect is not simulated — read those labels.

## Install

1. **Unzip** this folder anywhere you like (keep it together; do not move files out of it).
2. **Addon:** copy the `addon/NeedSim` folder into your game's `Interface/AddOns/` folder
   (for Forever that is `_forever_/Interface/AddOns/`). Enable NeedSim at character select.
3. **Start the service:** run `needsim serve` from this folder (Windows: double-click
   `needsim.exe` after right-clicking → run in a terminal, or `needsim.exe serve` in PowerShell).
   Leave that window open while you play.
4. **Open the dashboard:** http://127.0.0.1:7331 in your browser.

## Use

In game, click **Sim** on a loot roll, press **Ctrl+C** in the export window, switch to the
dashboard, paste into the box and press **Import & simulate**.

- **Rotation** is set from your talents when you paste; change it if you play another build.
- **Consumables**, **Iterations** and **Fight and buffs** are optional. Left alone, the fight is
  60 seconds against one target with no buffs.
- **The result** shows your DPS with your current gear and with the item, for each slot it fits,
  and whether that is an upgrade, a downgrade or practically the same. Effects the simulator does
  not model are labelled.
- **History** keeps every comparison: **Open** shows one again, **Load** puts its export and
  settings back so you can run it with other settings.

No export from the game yet? Press **Try an example** on the dashboard to run a reference Fury
Warrior's export and see a full result. It is marked as the example wherever it appears.

The dashboard links to this guide (**Quick start**), so you can read it again there.

## Running it on a server

If NeedSim runs on another machine, forward its port over SSH and use the dashboard locally:
`ssh -L 7331:127.0.0.1:7331 you@server`, then open http://127.0.0.1:7331. The service does not accept connections from
other machines directly.

## Update

```
needsim update --check      # is there a newer version?
needsim update              # download, verify and install it
needsim update --rollback   # go back to the previous version
```

Stop NeedSim before running `needsim update`. Updates are downloaded from GitHub Releases and checked
against a signature before anything is installed. If the WoW addon changed in a new version, `needsim update`
will tell you which `addon/NeedSim` folder to copy into your WoW `Interface/AddOns/` folder (NeedSim never
modifies your WoW folder directly).

You can also always download the latest build or standalone addon zip manually from
https://github.com/ullallulla/sim-addon/releases/latest.

## Where things are

- Your results and history: `~/.local/share/needsim` (Windows: `%LocalAppData%\needsim`).
- The simulator engine is inside this folder (`engines/`); you do not need Go or any tools.

## Licenses

NeedSim runs the WoWSims Forever simulator (MIT, © the WoWSims team); see `NOTICE.txt` for it and
for the other open-source components. NeedSim is a personal project and is not affiliated with
WoWSims or Blizzard.
