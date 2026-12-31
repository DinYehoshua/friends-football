# Feature spec: Merge a guest into a regular player

### Summary

The hidden `#/admin/merge` tool merges a guest record into a survivor
that may be a guest **or a regular player**. A regular is never merged
away. Plus a duplicate warning when restoring an archived record whose
exact name/alias is already active.

### Source decisions

- Conversation: Din, 2026-12-27 — two "Hirsh" records, one regular and
  one guest with the exact same name; asked how the duplicate was
  created and for guest→regular merge. Approved processing the repo
  code to build it.
- Existing behavior that must not change: hidden merge page (no visible
  link), admin-only server-side, ratings secrecy (response carries no
  ratings), survivor's rating wins conflicts, merged record deleted not
  archived, same-name different people stay possible (two Omers).

### Duplicate-name investigation (how two Hirsh records could exist)

Creation paths already guard exact name/alias against **active**
players: Add guest returns 409 "Did you mean…?" (force = "Create
anyway"), guest rename 409, Make regular 409, New player 409 and
points at Make regular for a guest match. Remaining ways a duplicate
forms:

1. "Create anyway" in the Add-guest duplicate sheet (deliberate force).
2. Archived loophole: checks ignore archived records, so a namesake
   created while one record was archived, then a restore, produced two
   active records with no warning. **Fixed here**: restore returns 409
   with candidates; the UI asks "Restore anyway?"; `force=1` proceeds.
3. Records predating the guards, incl. migration v6 turning legacy
   draft guest names into guest records without checking regulars.

Which of these made the Hirsh pair is not knowable from code alone;
all three are now either deliberate, warned, or mergeable.

### Behavior rules

- Merged-away record must be an active guest; survivor is any other
  active player (guest or regular). Archived on either side: 400.
  Regular merged away: 400. Self-merge: 400. Missing: 404.
- Ratings, aliases (+ merged name), match history, draft selection and
  saved team names move to the survivor in one transaction, exactly as
  guest→guest. Self-ratings created by the move are dropped.
- Regular survivor keeps phone, tier, admin flag and sign-in identity
  untouched; guest phone moves only if the survivor has none.
- Merge page flow: pick guest to merge away → pick record that stays
  (all other players, labelled Guest/Regular) → review → confirm.
- Restore duplicate warning as above; archive unchanged.

### Secrecy / privacy rules

Merge response and logs carry names/IDs only, never ratings.

### Acceptance criteria

| # | Criterion | Result | Evidence |
|---|---|---|---|
| M1 | Guest merges into regular survivor; ratings/history/draft move, conflicts keep survivor's, self-rating dropped | PASS | `merge_test.go` two-Hirsh test, go test green |
| M2 | Regular survivor phone/tier/admin/is_guest untouched; guest alias unioned | PASS | same test |
| M3 | Regular merged away, self-merge, archived either side rejected; missing 404 | PASS | guards test |
| M4 | Guest→guest merge unchanged | PASS | existing PR12 tests green |
| M5 | Restore into active exact-name duplicate: 409 + candidates, force=1 restores | PASS | `players_archive_test.go` |
| M6 | Merge page lists guests to merge away and all players as survivor, Guest/Regular labels | PASS | screenshot in PR chat evidence |
| M7 | QA harness green, no console errors | PASS | QA run output in PR |
