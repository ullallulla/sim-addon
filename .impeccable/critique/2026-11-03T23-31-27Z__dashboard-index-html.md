---
target: dashboard
total_score: 27
max_score: 40
na_heuristics: 
p0_count: 0
p1_count: 3
target_identity: "file:/home/allu/.t3/projects/sim-addon/dashboard/index.html"
target_fingerprint: "sha256:7c6513d6c48e849043b46c2dc09e404743771d6fba6bc356f75c2218f60d70c6"
target_path: /home/allu/.t3/projects/sim-addon/dashboard/index.html
timestamp: 2026-11-03T23-31-27Z
slug: dashboard-index-html
closed: true
---
⚠️ DEGRADED: single-context (sub-agents only on the user's explicit request; no browser, source-based review)

## Critique: NeedSim dashboard (dashboard/index.html)

### Design Health Score
| # | Heuristic | Score | Key Issue |
|---|---|---|---|
| 1 | Visibility of System Status | 3 | Clear steps, queue position, live regions; finished result appears out of view below import and development panels |
| 2 | Match System / Real World | 2 | APL, Iterations, "(paired)", raw error codes, field paths in import errors |
| 3 | User Control and Freedom | 3 | Cancel, Clear, Back to the latest, History |
| 4 | Consistency and Standards | 3 | Paste from clipboard and Import & simulate share the filled primary style; fixture is a third |
| 5 | Error Prevention | 3 | Import disabled until valid; rotation picked from the export |
| 6 | Recognition Rather Than Recall | 3 | Remembered rotation/options; History survives restarts |
| 7 | Flexibility and Efficiency | 3 | Ctrl+Enter, clipboard button, queued imports |
| 8 | Aesthetic and Minimalist Design | 2 | Development panel, large intro every visit, every class's options shown to all |
| 9 | Error Recovery | 2 | Messages end in raw codes; History shows "Failed (simulation_canceled)" |
| 10 | Help and Documentation | 3 | Thorough inline help, not scannable; no link to the friends guide |
| Total | | 27/40 | Acceptable |

### Design Specificity Verdict
Honest but generic in look (dark navy + gold, rounded cards, small uppercase labels on every section, three-numbers-plus-bars result). The words carry the product. Missed opportunity: item names in their in-game quality colour.
Detector: 2 warnings: 10px "FOREVER" brand suffix (below 11px floor), 11px small uppercase labels (.eyebrow). No overlay (no browser).

### Priority Issues
- [P1] Result lands out of view after Import & simulate (behind options, the development panel and the worker line). Fix: comparison beside import on wide windows, directly under the Import button on narrow ones; scroll into view on start; smaller intro. /impeccable layout
- [P1] Development fixture panel shown to friends ("DEVELOPMENT IMPORT · Fury chest reference", filled "Import fixture & run"). Fix: dev mode only, or move into the details area. /impeccable distill
- [P1] Engine/developer language reaches non-technical friends: APL, iterations, (paired), raw error codes, issue field paths. Fix: plain sentence + next step; codes into the details section. /impeccable clarify
- [P2] Two equal-weight filled buttons; Import & simulate should be the only primary. /impeccable polish
- [P2] Placement table loses column names below 720px (thead hidden, no per-cell labels). /impeccable adapt

### Persona Red Flags
Non-technical Windows friend mid-roll: presses the gold Paste button, notices the development panel, scrolls for the result, cannot read "(simulation_canceled)" or "Failed (interrupted)".
Alex: efficient path (paste, Ctrl+Enter, live updates, queue); the intro costs scrolling; the result is not scrolled into view; no rerun from History with other options.
Sam: good live regions/labels/focus; 10-11px text; stacked table without column names; no focus move or announcement when the result is ready below.

### Minor Observations
- Class-specific options (Hunter ammo, Feral, Enhancement imbue) shown to every class.
- Fight and buffs opened: ~10 controls + encounter editor + dozens of buff boxes.
- Single-comparison three-numbers block now only serves the development fixture.
- Worker and update lines float between panels; better as a header status line.
- Footer explains the fixture button.

### Questions to Consider
- What if the moment after Import & simulate were the design's centre?
- Are Fight and buffs needed mid-roll, or only in review?
- Would item quality colours make results recognisable faster than layout changes?
