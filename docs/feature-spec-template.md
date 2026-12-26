# Feature spec template

Copy this file to `docs/specs/<feature>.md` and fill it in **before**
building. The point: everything agreed in conversation, plans and
mockups becomes measurable acceptance criteria, so the finished PR can
prove — criterion by criterion — that it came out exact. Today one
feature, tomorrow another; the template stays the same.

Rules:

- Write criteria in measurable terms ("background is #FAF9FA",
  "exactly 3 bottom-nav items", "no per-player rating in any API
  response"), not vibes ("looks premium").
- Every criterion gets a verification method and, before the PR is
  opened, a result with evidence. No empty result cells.
- `manual-only` is allowed only with a reason (e.g. iOS share sheet
  cannot be simulated) and becomes Din's short final check.
- Deviations from the mockup/plan are listed explicitly, never silent.
- The filled criteria table goes into the PR description, together
  with the generic QA summary line and screenshots
  (see `docs/verification.md`).
- Any bug Din finds after merge becomes a new criterion here or a new
  generic assertion in `tools/screenshots/qa.mjs`, so it cannot
  regress.

Validate a filled spec (no empty result/evidence cells):

```bash
node tools/screenshots/check-spec.mjs docs/specs/<feature>.md
```

---

## Feature: <name>

### Summary

<One or two sentences: what changes, for whom.>

### Source decisions

Where each decision came from, so nothing rests on memory:

- Conversation: <date + what Din decided, in his words where possible>
- Mockup / plan: <file or link, date approved>
- Existing behavior that must not change: <list>

### Design tokens (if UI changes)

| Token | Value | Where used |
|---|---|---|
| Background | `#......` | |
| Ink / text | `#......` | |
| Accent | `#......` | |
| Logo | <description / file> | |
| Typography | <family, weights, sizes> | |
| Radius / spacing | <values> | |

### Behavior rules

- <Rule, e.g. "At exactly 12 selected, Generate Teams replaces both
  pill buttons; dropping below 12 brings them back.">
- <Rule>

### Secrecy / privacy rules

- <e.g. "No per-player rating, skill, fitness or tier in any history
  or stats API response. Balance meters return integer percentage
  shares only.">

### Non-goals and deviations

- Not doing: <explicitly out of scope>
- Deviating from mockup/plan: <what and why, or "none">

### Acceptance criteria

Verification methods: `assertion` (measured in browser),
`flow` (interaction test), `screenshot` (vs mockup, eyeballed),
`unit` (go test), `manual-only` (with reason).
Results: `pass`, `fail`, `not-verifiable` (with reason).

| ID | Criterion (measurable) | Method | Result | Evidence |
|---|---|---|---|---|
| F1 | | | | |
| F2 | | | | |
| F3 | | | | |

### Generic QA layer

- QA summary line from `tools/screenshots/run.sh`: <passed/total>
- Remaining generic failures, named with measurements: <or "none">
- Screenshots attached to PR: <screens + viewport>

### Not verified

- <Real-phone items: touch feel, animation, iOS share, safe-area,
  keyboard in sheets — or "none">
