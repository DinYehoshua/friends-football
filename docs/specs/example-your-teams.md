# Feature: Your Teams screen (worked example)

Retro-filled from PR #17 to show how the template is used. Results
reflect what was actually verified then; items marked manual-only are
exactly what remained for Din's device check.

### Summary

One-page teams screen after generating: Whites left, Blues right,
two graphical balance meters, admin tap-tap swap, silent autosave,
new share poster. The lab for later balancing-algorithm work.

### Source decisions

- Conversation: 2026-12-25, Din reversed the order — teams screen
  before the balancing algorithm, because today's result almost
  always gets a small manual swap. Mockups approved as-is
  ("המוקאפים ואו, אני רוצה את שניהם ככה").
- Mockup / plan: teams + share-poster mockups approved 2026-12-25.
- Existing behavior that must not change: ratings secrecy, shared
  weekly draft, Saturday 19:30 Asia/Jerusalem cutoff, three
  bottom-nav items.

### Design tokens (if UI changes)

| Token | Value | Where used |
|---|---|---|
| Background | pitch gradient (pre-redesign) | whole screen |
| Ink / text | white | names, headings |
| Accent | neon mint `#7CFFC4` | small icons, active tab dot |
| Logo | neon two-people SVG | fixed header |
| Typography | existing app sans | all |
| Radius / spacing | glass card, compact rows | teams card |

### Behavior rules

- Admin tap-tap swap: tap a player, tap an other-team player; meters
  animate; silent autosave; error toast + Retry only on failure.
- No Save button: generate/regenerate/swap autosave to the shared
  draft + history snapshot; last state is what History keeps after
  the Saturday 19:30 cutoff.
- Non-admins view only: no swap, no Regenerate; Copy + Share for all.
- Share poster: landscape canvas PNG, Whites left / Blues right,
  upcoming-Saturday date (Asia/Jerusalem, rolls after 19:30),
  "Bring both colors"; Web Share API with download fallback; admin
  Share autosaves first.
- Classic poster kept as internal revert only
  (`USE_CLASSIC_POSTER = false`), no user-facing option.

### Secrecy / privacy rules

- Balance meters return integer percentage shares only — no
  per-player ratings, no team sums or averages, in any response.

### Non-goals and deviations

- Not doing: balancing-algorithm changes (separate, later);
  drag-and-drop swap (tap-tap first).
- Deviating from mockup/plan: none recorded.

### Acceptance criteria

| ID | Criterion (measurable) | Method | Result | Evidence |
|---|---|---|---|---|
| F1 | Whites left, Blues right, one glass card, 6 rows per team | screenshot | pass | qa screenshot `iphone-390x844-your-teams.png` |
| F2 | Two meters (Skill, Fitness) with tiny "51% / 49%" anchor | screenshot | pass | same screenshot |
| F3 | Balance API returns integer percentage shares only; no per-player rating/sum/average fields | unit | pass | balance secrecy tests in `go test ./...` |
| F4 | Tap-tap swap actually swaps the two players and meters update | flow | pass | qa.mjs flow "Your Teams tap-tap swap" |
| F5 | No Save button; swap/regenerate autosave silently, error+Retry only on failure | flow | pass | qa.mjs flows, zero console errors |
| F6 | Non-admin sees no swap/Regenerate; Copy + Share present | assertion | not-verifiable | seed user is admin; needs a non-admin seed user (follow-up) |
| F7 | Whole screen fits one page at 390×844, nothing under bottom nav | assertion | pass | qa.mjs nav-overlap assertion at 390×844 |
| F8 | Share poster renders and iOS share sheet opens | manual-only | not-verifiable | cannot simulate iOS share; Din device check |
| F9 | Meter animation and tap-tap feel on a real phone | manual-only | not-verifiable | touch/animation need a device; Din device check |

### Generic QA layer

- QA summary line from `tools/screenshots/run.sh`: see PR #18 first
  run (112/168 on the pre-redesign design; failures are the redesign
  fix list, none introduced by this screen at 390×844).
- Remaining generic failures, named with measurements: listed in
  `qa-report.md` from the harness run.
- Screenshots attached to PR: Your Teams at 360×740, 390×844,
  430×932.

### Not verified

- iOS share sheet + poster rendering, tap-tap feel, meter animation
  on device.
