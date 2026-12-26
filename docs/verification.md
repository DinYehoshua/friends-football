# QA / visual verification harness

Purpose: Muse is the QA. Every change is checked in a real rendered
phone viewport **before** merge — measured assertions, interaction
flows and screenshots — so Din approves from evidence instead of
merging to discover bugs and sending testing videos.

Design source of truth: `docs/design-guidelines.md` (tokens, components, per-screen rules).

## One command (everything)

```bash
CHROME_PATH=/path/to/chrome tools/screenshots/run.sh
```

That seeds a throwaway SQLite DB with fake data, starts the app in dev
mode on port 18080, runs the full QA suite, prints a PASS/FAIL
summary, writes screenshots + `qa-report.md`/`qa-report.json` to
`tools/screenshots/output/` (gitignored), stops the app, and exits
non-zero if any check fails.

`CHROME_PATH` must point to a Chrome/Chromium binary
(`playwright-core` does not download one). On macOS typically
`/Applications/Google Chrome.app/Contents/MacOS/Google Chrome`.
`FF_TAILWIND_JS=/path/to/tailwind.js` serves the Tailwind CDN script
locally (offline/sandboxed runs).

## What the suite checks (`tools/screenshots/qa.mjs`)

Viewports: small phone 360×740, iPhone 390×844, large 430×932 (×2).
Screens at each: Ratings (top + bottom), History (top + scrolled),
Generate at 12, Your Teams; plus Add-guest and Who-is sheets.

Measured layout assertions per screen/viewport (failures report
screen + element + measurements):

- No horizontal scroll
- No interactive element overlapping the bottom nav
- No text truncation/overflow in player rows; no ellipsis-truncated names
- Sticky/fixed headers have an opaque background (no content showing through)
- Tap targets ≥ 40px
- WCAG contrast ≥ 4.5 for body text (sampled color pairs)

Interaction flows (390×844, state asserted after each):

- Rate a player (autosave changes the skill value)
- Navigate Ratings / History / Generate
- Edit a result and see the saved score in History
- Generate crossing 12→11 (Upload/Add-guest pills return) and 11→12
  (Generate Teams button returns)
- Add-guest sheet opens and closes; Who-is sheet renders
- Your Teams tap-tap swap actually swaps the players
- Zero console errors / page errors across all flows
  (resource-load errors excluded: CDN/cert noise in sandboxes)

Known failures on the current design are expected and listed in the
report — they are the redesign's fix list, not harness bugs. A design
PR should reduce them; it must not add new ones silently.

## Two layers: generic + per-feature spec

QA is generic — today one feature, tomorrow another — and must prove
that everything agreed in conversation, plans and mockups came out
exact. Two layers:

1. **Generic layer (always runs):** the measured assertions, flows,
   viewports, contrast and screenshots above. Same for every PR,
   whatever the feature.
2. **Spec layer (per feature):** before building, copy
   `docs/feature-spec-template.md` to `docs/specs/<feature>.md` and
   turn the conversation/plan/mockup decisions into measurable
   acceptance criteria, each with a verification method
   (assertion / flow / screenshot-vs-mockup / unit / manual-only
   with reason), a result, and evidence. Design tokens, behavior
   rules, secrecy rules, non-goals and deviations are recorded
   explicitly. Worked example: `docs/specs/example-your-teams.md`.
   Validate no empty result cells:
   `node tools/screenshots/check-spec.mjs docs/specs/<feature>.md`.

## PR requirements (from now on)

Every PR must include in its description:

1. The filled acceptance-criteria table from its spec file, with a
   result and evidence for every criterion.
2. The QA summary line (passed/total) from a full generic run.
3. Screenshots of every changed screen at 390×844 (attach or link).
4. Any remaining QA failures, named, with measurements — or "none".
5. What was not verified (real-phone items below).

Din merges; nothing enters main without him. After merge, Muse
checks the live site and reports — Din's phone check is a final
confirmation, not bug discovery. Any bug Din does find becomes a new
generic assertion in `qa.mjs` or a new spec criterion, so it cannot
regress.

## Manual steps (same thing, pieces)

```bash
go run ./cmd/devseed ./dev.db                 # fake data, dev admin = player 1
FF_DEV_MODE=1 DB_PATH=./dev.db PORT=18080 go run .
# sign in without Google (loopback only):
curl -X POST localhost:18080/api/dev/login -d '{"player_id":1}' -c cookies.txt
cd tools/screenshots && npm install && node qa.mjs
# screenshots only, no assertions:
node screenshots.mjs
```

## Safety

- Dev login (`POST /api/dev/login`) exists only when **all** guards
  pass: `FF_DEV_MODE=1`, no `DATABASE_URL`, no Render markers, no
  `production` env, loopback request. Otherwise it returns 404.
  Covered by `internal/server/dev_mode_test.go`.
- Seed data is clearly fake (050-000-00xx phones, `example.invalid`
  emails, NATO-alphabet names). `cmd/devseed` refuses Postgres, a
  non-empty DB, and never loads the real `players_seed.json`.
- Production auth, ratings secrecy, and product behavior are untouched.

## Checklist when reviewing screenshots

- Text overlap / truncation (long guest names, "Not rated", pills)
- Bottom nav collision; content hidden behind the floating bar
- Scroll behavior: Ratings inner list only, History page scrolls
- Generate 11↔12 states; only-12 view; Show all
- Sheets fit above the nav; buttons not wrapped or cut
- Contrast: secondary text readable on the background
- One design line across Ratings / History / Generate / Your Teams

## Still needs a real phone

Touch feel and animation, iOS share sheet + poster, safe-area insets
on a notched device, keyboard behavior in sheets.
