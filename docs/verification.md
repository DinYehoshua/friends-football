# Visual verification harness

Purpose: see the app exactly as a phone renders it **before** merging,
so design changes are approved from screenshots instead of discovered
after deploy. Every design PR should attach these screenshots.

## One command

```bash
CHROME_PATH=/path/to/chrome tools/screenshots/run.sh
```

That seeds a throwaway SQLite DB with fake data, starts the app in dev
mode on port 18080, captures all screens at 390×844 (×2) into
`tools/screenshots/output/` (gitignored), and stops the app.

`CHROME_PATH` must point to a Chrome/Chromium binary
(`playwright-core` does not download one). On macOS typically
`/Applications/Google Chrome.app/Contents/MacOS/Google Chrome`.

Captured: Ratings (top + bottom), History, History edit-result panel,
History scrolled, Generate at 12, Your Teams, Generate below 12,
Add guest sheet, Who-is sheet.

## Manual steps (same thing, pieces)

```bash
go run ./cmd/devseed ./dev.db                 # fake data, dev admin = player 1
FF_DEV_MODE=1 DB_PATH=./dev.db PORT=18080 go run .
# sign in without Google (loopback only):
curl -X POST localhost:18080/api/dev/login -d '{"player_id":1}' -c cookies.txt
cd tools/screenshots && npm install && node screenshots.mjs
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

Touch feel and tap targets, iOS share sheet + poster, safe-area
insets on a notched device, keyboard behavior in sheets.
