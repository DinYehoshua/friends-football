# Feature spec: Design overhaul (FPL design language)

### Summary

Full visual redesign of Friends Football to the light Fantasy Premier
League-modeled language in `docs/design-guidelines.md` v1.1, replacing the
dark green pitch design the group found too green and glaring. No behavior,
API, or algorithm changes.

### Source decisions

- Conversation: Din, 2026-12-26 — "מהפך המהפכים"; approved all six design
  recommendations; chose the FF logo (two leaning F-people, one color,
  cyan dot ball at the right foot); approved building after research
  closure; algorithm work parked.
- Mockups approved in direction 2026-12-26: Ratings / History / Generate /
  Your Teams (light, plum ink, gradient masthead, plum stats card).
  Deviations NOT to ship: garbled Ratings title, all-green stats numbers
  (only Win % neon), bell icon, avatar circles, season selector.
- Existing behavior that must not change: ratings secrecy, exactly 3 nav
  items, no weekday/date icon, no games count beside names, "You can't
  rate yourself" row, Ratings inner-list scroll only, guests after
  regulars, hidden `#/admin/merge`, silent autosave, admin-only rules,
  11↔12 Generate actions swap, tap-tap swap, percent-only balance meters.

### Design tokens (if UI changes)

| Token | Value | Where used |
|---|---|---|
| Background | `#FAF9FA` | App canvas |
| Ink / text | `#37003C` plum, `#5A2A5E` secondary | Headings, text, icons |
| Surface | `#FFFFFF`, border `#E7DCEC`, lavender `#F1EAF4` | Cards, pills, selected rows |
| Gradient | `linear-gradient(90deg,#05EFFF,#2E7CF6 45%,#844DFE)` | Masthead, active nav pill only |
| Neon | `#00FF87` on plum only | Win % pinpoint |
| Magenta | `#E90052` | Error/destructive only |
| Logo | Inline SVG FF people, white on gradient, cyan dot | Masthead, favicon, poster |
| Typography | System sans 400/600/800, title 32/800 | All screens |
| Radius / spacing | Card 20px, sheet 24px, pill round; 4px scale | All components |

### Behavior rules

- Identical flows and states as before; only presentation changes.
- Tailwind CDN removed: UI renders with zero external CSS fetches.
- QA first-run failures (112/168) fixed: nav overlaps, transparent
  sticky headers, tap targets, History name truncation.

### Secrecy / privacy rules

- No per-player rating/skill/fitness/tier in history/stats/teams API
  responses; balance meters show integer percentage shares only.
  (Unchanged code paths; verified by existing tests + flows.)

### Non-goals and deviations

- Not doing: balancing algorithm, dark mode, behavior changes, new screens.
- Deviating from mockup: stats numbers white except Win % (per guidelines);
  no bell/avatars/season selector (named deviations, Din-approved).

### Acceptance criteria

| ID | Criterion (measurable) | Method | Result | Evidence |
|---|---|---|---|---|
| D1 | Background #FAF9FA, plum #37003C ink, white cards on all 4 screens | screenshot | pass | QA screenshots 360/390/430, all screens |
| D2 | Gradient only in masthead + active nav pill; no green pitch/glow anywhere | screenshot | pass | Screenshots; gradient only masthead + active nav + check circles |
| D3 | FF logo inline SVG (white figures, cyan dot) in masthead; no emoji/neon-ring logo | screenshot | pass | Masthead screenshot; inline SVG in index.html |
| D4 | Fixed white bottom nav, exactly 3 items, gradient active pill | assertion | pass | QA nav checks pass; screenshot |
| D5 | Plum stats card, white numbers, only Win % neon #00FF87 | screenshot | pass | Ratings screenshot (Win % neon, rest white) |
| D6 | No Tailwind CDN or external CSS; page renders styled offline | assertion | pass | No CDN link in index.html; QA ran with no Tailwind route |
| D7 | QA harness: no nav overlap at 360/390/430 widths | assertion | pass | QA 168/168, no-nav-overlap pass all viewports |
| D8 | QA harness: sticky/fixed headers opaque | assertion | pass | QA sticky-header-opaque pass |
| D9 | QA harness: tap targets ≥40px (target ≥44px) | assertion | pass | QA tap-target>=40px pass (44px design target) |
| D10 | QA harness: no ellipsis-truncated names (History, Generate, Teams) | assertion | pass | QA no-ellipsis-truncation pass; names wrap |
| D11 | QA harness: contrast ≥4.5 body text, no horizontal scroll | assertion | pass | QA contrast + no-horizontal-scroll pass |
| D12 | All interaction flows pass, zero console errors | flow | pass | QA flows pass, zero console errors |
| D13 | Ratings page does not scroll; inner list only; guests after regulars; "You can't rate yourself" present | flow | pass | QA flows + Ratings screenshot |
| D14 | Ratings secrecy unchanged (meters percent-only, no rating fields in history) | unit | pass | go test ./... green (existing secrecy tests) |
| D15 | Share poster = Din mockup 2026-12-26: portrait stadium night, floodlights, slightly smaller metallic SATURDAY LINEUP title (Din 2026-12-27), DD.MM.YYYY date pill, glass panels + generic clean shield crests (white shirt left, blue shirt right; no stars/stripes/letters, Din 2026-12-27), Bring Both Colors pill, World Cup 2026 tri-color (red/blue/green) ball, footer "Friends Football ⚽👨🏽‍🤝‍👨🏻" matching group name in English (Din 2026-12-27); classic behind internal toggle | screenshot vs Din mockup | pass | share-poster.png rendered from dev seed vs Din mockup; template image derived from mockup (names/date removed), code overlays only date+names; hand-drawn version rejected by Din 23:48 and replaced; date text sized/centered to pill per Din 2026-12-27 |
| D16 | go vet + go test ./... green; node --check clean | unit | pass | go vet clean, go test green, node --check clean |
| D17 | Sheets/modals white, 24px top radius, plum primary pill | screenshot | pass | Add-guest + Who-is + New-player sheet screenshots |
| D18 | Ratings controls proportionate: stepper visual 34px in 44px hit area, fitness pill 40px; visual/row ratio 0.30–0.68, consistent sizes | assertion | pass | QA control-proportion pass all viewports (Din review 2026-12-26) |
| D19 | History names flush left, left edges align within 2px per column | assertion | pass | QA column-alignment pass; ul padding reset |
| D20 | Goals shown as small plum pill (ball icon + count) at column right edge; no crystal-ball circle | screenshot | pass | History screenshot; goals-pill in index.html |
| D21 | Your Teams Skill/Fitness meters side by side at 360/390/430 | screenshot | pass | Your Teams screenshots all viewports |
| D22 | Generate below 12 shows Upload screenshots + Add guest pills | screenshot | pass | generate-below-12 screenshots all viewports |
| D23 | Ratings states legible: unrated regular (dash + Not rated hint), guest admin view (Make regular, hint wraps below, no overlap), unrated guest, non-admin Guest tag | screenshot | pass | ratings-unrated-regular, ratings-guest-states, ratings-guest-tag-nonadmin screenshots (Din voice review 2026-12-26) |
| D24 | New player modal vertically centered | screenshot | pass | add-player-sheet screenshot |
| D25 | History team dot left of every name, uniform indent, goals pill only for scorers; dot+name left edges align ≤2px | assertion | pass | QA column-alignment (dots + names) pass; History screenshot |
| D26 | Generate check circle solid plum + white check, clean empty ring; rows compressed (48px) | screenshot | pass | generate-below-12 screenshot |
| D27 | Swap meter update shows loading state during /api/teams/balance round-trip (meters are server shares, not instant); stale shares dim/pulse, aria-busy, latest request wins | flow | pass | QA tap-tap swap flow pass; loading class in refreshTeamsBalance |
| D28 | History match cards have no WHITES/BLUES column headers above names (redundant with score line + dots beside names); dots, alignment, goals pills kept | screenshot | pass | History screenshot (Din voice note 2026-12-27); QA 281/281 |

| D29 | WhatsApp/social link preview: og:title "Friends Football ⚽👨🏽‍🤝‍👨🏻", og:description, og:type/url, og:image 1200×630 absolute production URL served 200 image/jpeg at /og-image.jpg, twitter summary_large_image, theme-color plum | curl | pass | Served HTML contains all tags; GET /og-image.jpg 200 image/jpeg (dev server verified); QA 281/281. WhatsApp caches previews, so first share after deploy may lag |

| D30 | Returning to Generate with teams already generated for the current 12 shows Your Teams with the same saved teams (not selection); only explicit Regenerate or changing the 12 creates new teams; holds after navigating to History and after page reload | flow | pass | QA flow generate-return-shows-saved-teams (Din bug report 2026-12-27) |

| D31 | Entering Generate with existing teams never paints player selection first: loading state shown until draft decides selection vs Your Teams | flow | pass | QA generate-return flow with delayed /api/draft/current asserts selection hidden + loading visible (Din 2026-12-27) |
| D32 | Regenerate shows loading: Skill/Fitness meters dim/pulse aria-busy + button disabled during server round-trip | flow | pass | QA regenerate-loading-state flow with delayed generate-teams response |
| D33 | Your Teams back control is a labeled pill (pencil icon + "Players", >=44px tall), not chevron-only, so users landing directly on teams can find player selection when lineup changed | screenshot | pass | Your Teams screenshot 390x844 (Din 2026-12-27); QA 283/283 |

| D34 | Modal/sheet windows never collide with the bottom-nav area: card box ends above nav (nav height + safe area reserved below every overlay, card height capped), no control under nav; remove-players modal with long archived list keeps Close fully visible (flex column, internal list scroll, pinned footer) at 360/390/430 widths | QA assertion | pass | Generic QA checks modal-box-not-over-nav (card vs nav bounding boxes) + modal-controls-not-under-nav (hit-test + footer-in-viewport) on every audited screen; remove-players-long audit with 30 archived rows at 3 viewports (Din screenshot + clarification 2026-12-27) |

### Generic QA layer

- QA summary line from `tools/screenshots/run.sh`: **283/283 passed, 0 failed** (generate-return-shows-saved-teams regression flow added after Din bug report 2026-12-27)
- Remaining generic failures: none
- Screenshots: Ratings/History/Generate/Your Teams/sheets at 390×844 (+360/430), share poster; in PR description

### Not verified

- Real iPhone touch feel/animation, iOS share sheet + poster rendering,
  notch safe-area, keyboard behavior in sheets (manual-only, cannot be
  simulated in the harness).
