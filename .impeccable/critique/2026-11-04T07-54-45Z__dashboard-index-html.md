---
target: dashboard
total_score: 31
max_score: 40
na_heuristics: 
p0_count: 0
p1_count: 0
target_identity: "file:/home/allu/.t3/projects/sim-addon/dashboard/index.html"
target_fingerprint: "sha256:67e0d53acb000a19627bdb1b85990efe6ffd6b9fd07f8e355b73ecc989943fbf"
target_path: /home/allu/.t3/projects/sim-addon/dashboard/index.html
timestamp: 2026-11-04T07-54-45Z
slug: dashboard-index-html
---
⚠️ DEGRADED: single-context (sub-agents only on the user's explicit request; visual evidence from headless Firefox renders)

## Critique: NeedSim dashboard (dashboard/index.html), second run

### Design Health Score
| # | Heuristic | Score | Key Issue |
|---|---|---|---|
| 1 | Visibility of System Status | 4 | Result beside import or revealed and focused; plain progress; queue position; earlier/latest heading; shown History row |
| 2 | Match System / Real World | 3 | Main path plain; Fight and buffs still carries engine asides |
| 3 | User Control and Freedom | 3 | Cancel, Clear, Back to the latest, History; no rerun of a History entry |
| 4 | Consistency and Standards | 3 | One primary per panel, one label role, type roles; buff names lowercase |
| 5 | Error Prevention | 3 | Import waits for a valid export; inapplicable options hidden and not sent |
| 6 | Recognition Rather Than Recall | 3 | Remembered choices; History survives restarts |
| 7 | Flexibility and Efficiency | 3 | Ctrl+Enter, clipboard, queue; no rerun |
| 8 | Aesthetic and Minimalist Design | 3 | Dev panel gone; Fight and buffs dense when opened; long result note |
| 9 | Error Recovery | 3 | Plain messages + next step; codes as a bug-report line |
| 10 | Help and Documentation | 3 | Inline help; no link to the friends guide |
| Total | | 31/40 | Good |

### Design Specificity Verdict
Incumbent dark navy and gold kept (right for Operate); specificity lands at the result: item quality colours, slot-by-slot table, numbers first. Detector: 0 findings (was 2).

### Priority Issues
- [P2] Fight and buffs is the last dense, engine-flavoured area (long engine asides in labels, nested encounter editor, dozens of lowercase buff checkboxes, buff package button apart from the list). Fix: quick choices first (full raid buffs beside the list, fight length), labels to their effect with the reason as a hint, buffs grouped by provider in sentence case. /impeccable distill + /impeccable clarify
- [P2] The note under the result is one 4-5 line block; split into "what was assumed" and "how sure it is", fight count to the Completed line. /impeccable clarify
- [P2] Nothing moves while a comparison runs; show elapsed time in the progress line (no invented progress). /impeccable harden

### Persona Red Flags
Non-technical friend: Fight and buffs reads like a developer panel; twenty seconds of the same sentence while running.
Alex: no rerun of a History entry with other settings; no keyboard way into the History.
Sam: focus move, live regions, labelled cells and quality in words all good; 12px labels pass narrowly.

### Minor Observations
- Lowercase buff names; rotation-menu waiting note flickers on load; "Local simulator" line redundant; no link to docs/FRIENDS.md.

### Questions to Consider
- Fight and buffs led by the two choices friends make?
- Does the result note need reading every time?
- Would "Running · 12 s" make slow feel trustworthy?
