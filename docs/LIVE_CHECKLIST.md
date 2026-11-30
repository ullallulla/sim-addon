# Live checklist (chunk 20): nothing here has been run

These checks need the real WoW Forever client (not released yet) and, for the Windows section,
a real Windows machine. Everything in the repository's tests uses fixtures, a fake release server
and, for Linux, the real engine; none of it certifies the items below. Record the date, OS, game
build/interface and which package version you used next to each result, and keep the exported JSON
of any failing case.

The addon's own detailed checklist stays in [addon/README.md](../addon/README.md#live-forever-acceptance-checklist--pending)
and [addon/ROLLS.md](../addon/ROLLS.md#live-forever-acceptance--pending). This page adds the packaged
workflow and the measurements.

## A. Packaged workflow (Linux and Windows)

| # | Check | Linux | Windows |
|---|---|---|---|
| A1 | Unzip a release anywhere; `needsim serve` from a different directory with no flags starts and reports the engine ready | package tested on Linux | **to do** |
| A2 | Open http://127.0.0.1:7331, paste the reference export from `fixtures/`, Import & simulate: a real result appears | tested on Linux | tested 2026-11-02 via API (Windows 11, engine built natively, real result); browser paste not run |
| A3 | Copy `addon/NeedSim` into the game's AddOns folder and enable it; no client Lua errors at login | **to do** (needs the game) | **to do** |
| A4 | Click Sim on a real loot roll, Ctrl+C in the export window, paste: the full payload arrives (no truncation), including from a long item name | **to do** | **to do** |
| A5 | Clipboard button denied by the browser: the Ctrl+V fallback still works | **to do** | **to do** |
| A6 | Paste the same export twice, then a changed one with the same request ID: duplicate returns the stored result; conflict is refused | tested with fixtures | tested 2026-11-02 via API (duplicate returns the stored result; changed export with the same ID is refused with 409) |
| A7 | Restart the service: the history and a repeated paste survive; a kill during a job shows "interrupted" and re-pasting retries it | tested on Linux | tested 2026-11-02 (history and repeated paste survive a restart; jobs cut off by a kill show "interrupted"; re-pasting retries and completes) |
| A8 | Several exports in a row: they queue, run one at a time, and Cancel works on a running one | tested on Linux | tested 2026-11-02 via API (queued one at a time; Cancel on a running job ends `wowsimcli.exe` and the job is recorded as failed with code `simulation_canceled`) |
| A9 | Offline: the service and a comparison work with no internet; `needsim update --check` fails with a clear message | **to do** | **to do** |
| A10 | UI scaling and combat/loading transitions around the export window (addon) | **to do** | **to do** |
| A11 | Run `/needsim bags` in-game with enchanted and unenchanted gear in bags: verify `C_Container.GetContainerNumSlots` / `GetContainerItemID` / `GetContainerItemLink` scan all bags, retry uncached items, skip non-gear, and auto-populate Gear Optimizer on paste | **to do** (needs the game) | **to do** |

## B. Windows-only checks (for you to run)

1. `needsim.exe version` prints the release version; `needsim.exe serve` starts, and the data folder is
   created under `%LocalAppData%\needsim` (the database and `update.json`).
   *Done 2026-11-02: version prints `dev`; the database and lock are created (`update.json` not checked).*
2. Windows Defender / SmartScreen: note whether the unsigned `needsim.exe` or `wowsimcli.exe` is blocked
   or quarantined, and what you had to do to run it.
3. Starting `needsim.exe` from a path with spaces, and from a different drive than the working directory.
   *Done 2026-11-02: path with spaces and working directory on another drive both start.*
4. The engine runs: the A2 import completes, and Task Manager shows `wowsimcli.exe` ending afterwards;
   Cancel on a running comparison ends the process.
   *Done 2026-11-02 via API: the import completes and `wowsimcli.exe` is gone afterwards; Cancel ends it too.*
5. A second `needsim.exe serve` on the same data folder is refused with the "in use" message, and a
   service killed from Task Manager does not block the next start (Windows releases the `LockFileEx`
   lock on `.lock` when the process dies; the file itself stays, holding the last process ID).
   *Done 2026-11-02: refusal works. The stale lock was NOT taken over (every PID counted as alive). A first fix (an `OpenProcess` exit-code check) passed a recheck, but it has since been replaced by the `LockFileEx` lock, which has not been run on Windows yet: **recheck**.*
6. **Update and launcher:** with a release repository set up ([RELEASING.md](RELEASING.md)),
   `needsim.exe update --check`, `update`, then start `needsim.exe` again: it must run the new version
   (`needsim.exe version`), and `update --rollback` must return to the old one. A second `update` after
   the rollback must switch back to the new version without downloading it again. On Windows the starting
   program runs the active version as a child process, which has only been reasoned about, never run.
   *Done 2026-11-02 on Windows 11 against a local stand-in for the GitHub API (throwaway signing key, versions 0.1.0 and 0.2.0): `update --check` verified the signature; `update` installed 0.2.0 and the launcher then ran it as a child process (service reported 0.2.0, engine ready); `update` is refused while the service runs; `--rollback` returned to 0.1.0. Findings: after a rollback `update` cannot go forward to the same version again ("version 0.2.0 is already installed"); killing only the launcher in Task Manager leaves the child service running. Real GitHub was not tried.*
7. Ctrl+C in the terminal stops the service cleanly (the job it was running shows as canceled, not stuck).
8. The saved update token file is plain text (Windows does not apply the 0600 mode); check where it lives
   and that your friends have been told.

## C. Measurements to publish

Measure separately, with the numbers in the results below: time from Sim click to the export window being
ready; time from pressing Import & simulate to the job leaving the queue; and simulation time for a ring
(three runs) and a weapon. Reference on this development machine (Linux, 2 threads): about 0.5 s per run.

## D. Results

Tested game builds: none yet. Validated configurations: Warrior Fury and Arms, Rogue (three trees) and Hunter (five APLs) against the pinned engine,
with synthetic exports built from upstream data (not captures from the live client). Remaining
limitations are listed in the README and in each chunk's status.
