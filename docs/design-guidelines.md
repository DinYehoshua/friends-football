# Friends Football — Design Guidelines

**Version:** 1.0 · **Date:** 2026-12-26 · **Status:** Living document

This document defines the design language for Friends Football, modeled on the
official Fantasy Premier League (FPL) visual identity and adapted to our app.
It is the source of truth for every future feature: design tokens, components,
and per-screen rules live here, and acceptance criteria in feature specs
(`docs/feature-spec-template.md`) should reference it instead of restating
values.

**Background.** The group found the previous design too green and glaring: a
dark pitch background, neon-mint glow, and bright green text. The chosen
direction is the opposite: light and calm, deep plum ink, one gradient moment
per screen, and neon green reduced to a tiny accent. The logo is the "FF"
mark: two leaning F-shaped people in a single plum color, with a small cyan
dot as a football at the right figure's foot.

## Table of contents

1. [Research: what Fantasy Premier League design actually is](#1-research-what-fantasy-premier-league-design-actually-is)
2. [Design principles for Friends Football](#2-design-principles-for-friends-football)
3. [Design tokens](#3-design-tokens)
4. [Components](#4-components)
5. [Per-screen application](#5-per-screen-application)
6. [Accessibility](#6-accessibility)
7. [Do / don't vs. the previous design](#7-do--dont-vs-the-previous-design)
8. [Migration notes](#8-migration-notes)
9. [Open decisions](#9-open-decisions)
10. [Sources](#10-sources)

---

## 1. Research: what Fantasy Premier League design actually is

Findings from direct observation of the official site
(fantasy.premierleague.com, 2026-12-26) and public Premier League brand
sources. Hex values sampled from the rendered page are close visual matches,
not published design tokens.

### 1.1 Overall character

Energetic, broadcast-sport/entertainment styling: very dark plum structure and
text, a near-white page background, and saturated cyan-to-violet gradients
with flashes of neon green. Mostly flat color, but gradients, photographic
player cutouts, confetti texture, and wavy neon linework keep it from feeling
minimal or corporate. Crucially, **the design is not dark**: darkness is an
accent, not the canvas.

### 1.2 Color

| Role | Value | Where it appears |
|---|---|---|
| Primary plum / ink | `#37003C` | Wordmarks, nav text, headings, hero panel, footer, active states. Also the official Premier League brand color (Pantone 2627 C, RGB 55/0/60) |
| Page background | `#FAF9FA` | Warm off-white page canvas |
| Surface | `#FFFFFF` | Header, cards, primary button on plum |
| Electric cyan | `#05EFFF`–`#25D5FF` | Left end of masthead/card gradients |
| Violet | `#844DFE`–`#9241FF` | Middle/right of gradients; documented brand secondary "Electric Violet" is `#963CFF` |
| Neon green | `#00FF87` | Gradient waves, goalkeeper card, rank-up indicators, imagery |
| Magenta | `#E90052` | Alerts / difficulty / status only |
| Secondary text | plum-gray | Body copy on light backgrounds |
| Dividers | muted lavender-gray | Table rows, card borders |

The 2016 rebrand palette (DesignStudio) had five colors — purple, sky blue,
magenta, yellow, lime green — with a bespoke lowercase typeface. The lesson
for us: **plum is the identity; everything else is seasoning.**

### 1.3 Header and navigation

Two stacked white header rows (thin utility row, then main nav with logo and
bold plum links), followed by a full-bleed **masthead**: cyan → blue →
violet → green gradient with confetti texture, an oversized plum "Fantasy"
wordmark, and player cutouts. Game tabs sit on the masthead's lower edge; the
active tab is a white card with rounded top corners. A darker blue-to-purple
sub-nav strip carries white links with a short white underline for the active
item.

### 1.4 Hero

A wide, dark-plum rounded rectangle (radius roughly 16–20px) on the off-white
background. Left-aligned white headline, smaller supporting copy, and two
pill buttons: secondary transparent with a thin white outline, primary solid
white with plum text. Generous empty plum space makes it feel spacious, not
dense. This is the model for our one dark "anchor" card per screen.

### 1.5 Typography

A clean geometric/humanist sans throughout, in the spirit of the Premier
League's bespoke sans: bold, tight headings; medium/semibold navigation;
regular body copy. Headings are sentence/title case, never all-caps; plum on
light, white on plum. Small labels are semibold plum. No serif, no condensed
display type.

### 1.6 Layout, cards, and shapes

Centered max-width content column, clear vertical rhythm, strong left
alignment inside cards, moderate-to-generous whitespace. Feature cards have
large rounded corners and saturated gradient artwork; article cards are white
with subtle border/shadow and image-led tops. Tables use white/pale rows,
thin dividers, compact numeric columns, and small circular green-up/red-down
rank badges. Shapes are consistently soft: pill buttons, rounded
tabs/cards/panels, circular icon and badge containers.

### 1.7 Gradient vs. flat

Hybrid. Structural areas (header, hero, footer, cards) are flat plum / white /
off-white. Promotional areas (masthead, card art, sub-nav, thumbnails) use
vivid multi-stop gradients, typically cyan → blue → violet with neon-green
wave accents. Shadows are soft and minimal; depth comes from overlap, tilt,
translucency, and color contrast — not glow.

### 1.8 Signature elements: borrow vs. do not copy

**Borrow:** plum ink on warm off-white; one strong gradient masthead; one
dark plum anchor card; pill buttons; large corner radii; small circular
badges; hero numbers; neon green as a pinpoint accent.

**Do not copy:** the lion/crown (trademark), club kits, sponsor clutter,
photographic player cutouts, heavy confetti, gradients everywhere.

---

## 2. Design principles for Friends Football

1. **Light and calm by default.** Warm off-white background, white cards,
   plum ink. Eyes rest; this is the direct fix for "too green, too glaring."
2. **Gradient is an event, not a background.** Only the masthead and one
   active state per screen (active tab or primary button). Everything else
   is flat.
3. **Neon green is a pinpoint.** A status dot, one number, a thin line.
   Never a background, body text, or row glow.
4. **One dark anchor per screen.** A plum card (stats / result) gives depth
   without darkening the app.
5. **Numbers are heroes.** Scores, balance percentages, and stats are large,
   bold, and tabular.
6. **Ratings secrecy is a design rule.** No element may hint at an individual
   player's rating; balance meters show percentages only.
7. **Mobile first, three screens.** Ratings / History / Generate, with Your
   Teams inside Generate. Bottom navigation has exactly three items.

---

## 3. Design tokens

### 3.1 Color

| Token | Hex | Use | Never |
|---|---|---|---|
| `--plum` | `#37003C` | Primary ink: headings, text, icons, anchor card, primary button | Full-screen background |
| `--plum-soft` | `#5A2A5E` | Secondary text, labels | Small text on saturated color |
| `--bg` | `#FAF9FA` | App background | — |
| `--surface` | `#FFFFFF` | Cards, rows, sheets | — |
| `--lavender` | `#F1EAF4` | Secondary pill background, subtle selected row, section dividers | Text |
| `--border` | `#E7DCEC` | Card borders, dividers | — |
| `--cyan` | `#05C8E8` (muted from FPL's `#05EFFF` for legibility) | Gradient start, logo dot, secondary highlight | Body text on white |
| `--violet` | `#844DFE` | Gradient end, active state | Large backgrounds |
| `--gradient` | `linear-gradient(90deg, #05EFFF, #2E7CF6 45%, #844DFE)` | Masthead, active tab, one primary button | Cards, rows, text |
| `--neon` | `#00C853` on light / `#00FF87` on plum | Positive status pinpoint, Win % on the plum card | Backgrounds, glow, body text |
| `--magenta` | `#E90052` | Error, delete, alert only | Decoration |
| `--blue-team` | `#2E7CF6` | Blues dot, blue side of balance meter | — |
| `--white-team` | `#FFFFFF` with `#C9B8D4` border | Whites dot, white side of balance meter | Borderless on white |
| `--guest` | bg `#F1EAF4`, text `--plum-soft` | Guest tag | Loud colors |

Rule of thumb for screen area: **80% light/white, 15% plum, 4% gradient,
1% neon/magenta.**

### 3.2 Typography

System sans (SF Pro / Roboto) — no webfont download, no CDN dependency.
Weights 400 / 600 / 800.

| Role | Size / weight | Notes |
|---|---|---|
| Screen title | 32 / 800 | Plum, tight, sentence case |
| Card title | 17 / 700 | |
| Player name / body | 16 / 600 name, 15 / 400 body | Names never truncate; wrapping to two lines beats ellipsis |
| Label | 12 / 700, uppercase, 0.06em tracking | PLAYER / FITNESS / SKILL |
| Hero number | 28–40 / 800, tabular | Score, stats |
| Button | 15 / 700 | |

### 3.3 Spacing, radius, shadow

- 4px spacing scale: 4 / 8 / 12 / 16 / 20 / 24 / 32. Screen margins 16px.
  Card gaps 12–16px.
- Radius: card 20px; sheet 24px top corners; pill fully round; row inside a
  card 0 (divider) or 14px if standalone.
- Card border 1px `--border`; exactly one soft shadow:
  `0 6px 24px rgba(55, 0, 60, .08)`. No colored glow.
- Tap targets ≥ 44×44px, including +/− steppers and the guest-edit pencil.

---

## 4. Components

**Masthead.** Gradient band, ~76px tall plus safe-area inset. White FF logo +
bold white "Friends Football". Logo variants: on the masthead, white figures
with the cyan dot; on light backgrounds, plum figures with the cyan dot.
Below it, the screen title in plum on the light background. No bell, no
decorative icons.

**Bottom navigation.** Fixed white bar (not floating glass), top border
`--border`, three items: Ratings / History / Generate. Active item: gradient
pill behind icon + bold plum label. Inactive: `--plum-soft` icon + label.
Content must end above the nav — verified by QA measurement, not by eye.

**Card.** White, radius 20, border, soft shadow. **Anchor card:** plum
background, white text, at most one number in neon.

**Player row.** Name 16/600 plum; sub-line (Guest / Make regular /
Not rated) beneath the name, never overlapping controls. Selected in
Generate: `--lavender` background + plum check in a small gradient circle.
No green glow, no bright frame.

**Buttons.** Primary: plum pill, white text (gradient only if it is the
screen's single main action). Secondary: white pill, `--border` outline,
plum text. Destructive: magenta text. Primary action height ≥ 48px.

**Choice pills (Fitness).** `--lavender` background, plum text; a good/
selected value may carry a small neon dot, never a green fill.

**Sheets (Add guest / Who is / Edit result).** White, 24px top radius, drag
handle, plum title, primary plum pill at the bottom above safe-area and
keyboard.

**Balance meters.** White card, SKILL / FITNESS label, split bar (bordered
white vs. blue), plum marker, small `51% | 49%` anchor. Percentages only —
ratings secrecy.

**Stats strip.** One plum card, one row: Played / Wins / Draws / Losses /
Goals / Win %, Win % in neon, labels soft white. Compact, so players are
visible immediately on entry.

**Guest tag.** Small lavender pill. For admins, "Make regular" replaces the
tag, placed under the name.

**Team dots.** Whites: white with border. Blues: blue. Symmetric around the
score. Won/Lost/Draw: small tag; green only as Won text/dot.

**Empty / error / loading states.** White card, soft-plum icon, one sentence,
Retry pill. Save failure: light-magenta banner with Retry, persistent until
fixed. No success toast (saving is silent).

---

## 5. Per-screen application

- **Ratings.** Masthead, title + one-line subtitle, plum stats card, white
  list card, sticky column header with opaque white background, guests after
  regulars under a "Guests" heading that never slides under the sticky
  header. Only the inner list scrolls; the page does not.
- **History.** One card per Saturday, score as hero number, symmetric team
  dots, full names (two lines if needed), Won/Lost/Draw tag only for players
  who played, own row highlighted in lavender without "(you)". No weekday or
  date icon — matches are always Saturday.
- **Generate.** `n/12` counter as a lavender pill; at exactly 12 the primary
  Generate Teams button replaces Upload/Add guest entirely; one scrolling
  list, selected on top, unselected guests folded at the bottom; "Show all"
  fully visible above the nav.
- **Your Teams.** Two balance meters, one teams card (Whites left, Blues
  right), Regenerate/Copy secondary, Share primary. Fits one page without
  scrolling at 390×844.
- **Share poster.** Plum background, thin gradient masthead at top, FF logo,
  Whites/Blues in white panels, Saturday date. No pitch green.

---

## 6. Accessibility

- Body-text contrast ≥ 4.5:1; large text and icons ≥ 3:1. Plum on white is
  roughly 17:1. Cyan/neon are never body text on white.
- Tap targets ≥ 44px.
- Information is never carried by color alone: check mark for selected, text
  label for status, dot + name for team.
- Respect `prefers-reduced-motion`; animations 200–300ms, no flashing.

---

## 7. Do / don't vs. the previous design

**Do:** light background, plum ink, one gradient, one anchor card, hero
numbers, full names.

**Don't:** green pitch background, mint glow on rows, neon-green text, gray
boxes, glass on everything, transparent headers over scrolling content,
ellipsis-truncated names.

---

## 8. Migration notes

- **Remove the Tailwind CDN dependency** in the redesign. If the CDN fails
  to load, the entire UI breaks (caught by QA). Hand-written CSS using the
  tokens above, no network dependency.
- Every screen is verified with the QA harness (`docs/verification.md`):
  measured layout assertions, interaction flows, three viewport sizes,
  screenshots, and an acceptance-criteria table derived from this document.
  Target: all checks pass before the PR is opened.
- The FF logo ships as inline SVG (two F-people + cyan dot), not an image.

---

## 9. Open decisions

Each decision lists the recommendation; Din decides before the redesign PR.

1. **Gradient masthead or white masthead with plum logo?**
   Recommendation: gradient — it is the FPL signature; the rest of the
   screen stays calm.
2. **Fixed white bottom nav or floating?**
   Recommendation: fixed white, like the official site; also eliminates
   content-overlap bugs.
3. **Plum stats card or white?**
   Recommendation: plum — one anchor per screen.
4. **Muted cyan `#05C8E8` or original bright `#05EFFF`?**
   Recommendation: bright only inside the gradient and the logo dot; muted
   everywhere else.
5. **Share poster plum or light?**
   Recommendation: plum — it stands out in WhatsApp.
6. **Dark mode later?**
   Recommendation: not now; one good light theme first.

---

## 10. Sources

- Direct browser observation of fantasy.premierleague.com/en, 2026-12-26
  (colors sampled from the rendered page; layout, typography, and component
  patterns as described in §1).
- Premier League brand color `#37003C` / Pantone 2627 C and the 2016
  five-color palette: public brand sources.
- Electric Violet `#963CFF`: Brandfetch brand data.
- Neon green `#00FF87` and magenta `#E90052`: documented FPL community
  palette.

Sampled hex values are visual matches, not official published tokens. Where
this document adapts a value for legibility (e.g. `--cyan`), the adaptation
is stated explicitly.
