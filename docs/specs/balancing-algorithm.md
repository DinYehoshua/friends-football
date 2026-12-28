# Balancing algorithm — design

Status: **implemented in this PR** (Din approved trying the proposal
2026-12-27, with pair repetition framed as soft avoidance among
balanced splits — balance always wins, a repeated pairing never makes
a team "worse"). All of PR A+B+C landed together: exhaustive search,
spread, epsilon pool, pair-history avoidance, rating shrinkage.
The simulation script that produced every number below is
`tools/balancer_simulation.py` (synthetic data only, needs numpy).

### Acceptance criteria

| # | Criterion | Result | Evidence |
|---|---|---|---|
| B1 | All 462 splits scored; chosen within epsilon of best | PASS | balancer_algorithm_test.go TestChosenSplitNearOptimalAndVaried |
| B2 | Third-in-a-row pair avoided when balance equal | PASS | TestThirdInRowPairAvoidedWhenBalanceEqual (20 seeds) |
| B3 | Balance wins over pair avoidance | PASS | TestBalanceWinsOverPairAvoidance |
| B4 | Top two not stacked (spread) | PASS | TestStarsSplitBySpread (20 seeds) |
| B5 | Regenerate variety from epsilon pool | PASS | TestChosenSplitNearOptimalAndVaried distinct splits |
| B6 | History = due matches only, linked ids, upcoming excluded | PASS | database recent_teams_test.go |
| B7 | Thin ratings shrink toward squad prior; meters share it | PASS | server balance_test.go shrinkage spec; combined-team resolve |
| B8 | Ratings secrecy: response key set unchanged | PASS | server balance_test.go exact key-set spec |
| B9 | No migration; history-fetch failure never blocks generation | PASS | code review; handler logs and continues |
| B10 | QA harness green, no UI change | PASS | tools/screenshots/run.sh (see PR) |
| B11 | Attendance fitness adjustment graded/capped, fitness only | PASS | TestAttendanceFitnessAdjustment; meters share adjustment; simulation below |


## TL;DR — the recommendation

Score **every** possible split (462 unique splits of 12 into 6+6;
924 counting mirror images) with one cost function, then pick
**uniformly at random among the splits within ε = 1.0 of the best
cost**. That replaces today's "shuffle and stop at the first
acceptable split".

```
cost(split) =
    3.00 × |skill gap|              team skill sums, skill is 1–10
  + 1.00 × |fitness gap|            team fitness sums, fitness is 1–5
  + 0.75 × spread mismatch          paired-rank skill mismatch (below)
  + Σ over teammate pairs of
        0.30 × recent(pair)         teammates in recent Saturdays, decayed
      + 2.50 × third-in-a-row(pair) teammates both of the last 2 Saturdays
```

Plus an attendance input change (Din, 2026-12-28): peer fitness
ratings describe routine fitness, so effective fitness is scaled by
attendance over the last 4 due Saturdays — 4/4 **+5%**, 3/4 **+2.5%**,
2/4 **0%**, 1/4 **-10%**, 0/4 **-20%** (declines sharpened
per Din — returning after a month out is very visible; guests with
no attendance record keep the -20%, as guests are usually less fit) — fitness only, never skill,
applied identically in generation and the balance meters, never
exposed per-player. Simulation (3,900 matches, proposal + attendance variant): skill gap
0.22 -> 0.22, third-in-a-row 0.44 -> 0.44/match; fitness gap on
unadjusted ratings 0.64 -> 0.72 (expected: the optimiser now
balances adjusted fitness, which is the point).

Plus one input change: a player with very few ratings (typically a
new guest with the adder's single rating) is pulled mildly toward the
squad average instead of being taken at face value (§3.5).

Simulated over 3,900 synthetic Saturdays (§4), old → proposal:

| Metric (mean per match) | Current | Proposal |
|---|---:|---:|
| Skill gap between teams | 0.88 | **0.22** |
| Fitness gap between teams | 1.75 | **0.64** |
| Two best players on the same team | 32% of matches | **15%** |
| Teammate pairs together a 3rd Saturday running | 1.55 per match (82% of matches have ≥1) | **0.44 per match (39%)** |
| Teammate pairs repeated from last Saturday | 6.6 of 30 | 5.7 of 30 |
| Distinct splits in 20 Regenerates (same 12) | 18.5 | 6.2 |

The last row is the honest trade: today Regenerate is very varied
because many of its answers are mediocre. The proposal's variety is
smaller but every option it can show is near-best. ε is the knob if
Din wants more variety (§5, D2).

Hard constraints kept throughout:

- **Ratings secrecy is absolute.** Everything here is server-side.
  The API/UI keep exposing only the two integer percentage meters.
  No per-player rating, team sum, cost, pair penalty, or pool size
  ever leaves the server (§6.3).
- **Tier is not a balancing input.** Tier is attendance frequency
  (sorting/tracking only); it appears nowhere in the cost function.
- Fitness always counts (the Consider Fitness toggle is already gone).
- Manual tap-tap swap, silent autosave, and the Saturday 19:30
  cutoff are untouched. The algorithm only chooses the starting split.

## 1. What the current algorithm actually does

Read from `internal/balancer/balancer.go`,
`internal/server/admin_handlers.go` (`handleGenerateTeams`),
`internal/server/balance_handlers.go` (`effectiveBalancerPlayers`),
and `internal/database/database.go` (`ComputeAverageRatings`) on
main (post-PR #20).

**Inputs.** For each of the 12, the effective skill/fitness is the
average of anonymous peer ratings if the player has any
(`anonymous_ratings`, skill 1–10, fitness 1–5), otherwise the stored
base rating. A brand-new guest therefore enters with exactly the
adder's single rating, at full weight — indistinguishable from a
regular averaged over ten ratings. `RatingCount` is computed but
never used. The legacy `consider_fitness` request flag is accepted
and ignored; the handler always calls `GenerateTeams(players, true)`.

**Search.** `GenerateTeams` shuffles the 12, then scans the
C(12,6) = 924 combinations in lexicographic order of the shuffled
indices, computing

```
TotalCost = 3 × |skill gap| + 1 × |fitness gap|
```

and **breaks out of the scan at the first new best with
TotalCost ≤ 7** (`EarlyExitWithFitness`). Only if no scanned split
reaches 7 does it return the true minimum. Two consequences worth
naming:

1. The early exit is exactly "first split in shuffled scan order
   with cost ≤ 7" — an earlier best above 7 can't block it, and an
   earlier best ≤ 7 would already have stopped the scan. So the
   result is a *random acceptable* split, not a good one. Cost 7
   can mean e.g. skill gap 2.0 + fitness gap 1.0, while a split
   with skill gap 0.2 was sitting later in the scan, unseen. This
   matches the 2026-12-25 audit (worse than optimal in 99% of 2,000
   simulated lineups, average ability gap 0.78 larger than
   achievable) and the simulation here reproduces it: skill gap
   0.88 today vs 0.17 for exhaustive balance-only search.
2. The 924 include every mirror image (Whites/Blues swapped, same
   cost), so there are really 462 distinct splits.

**What it does not consider at all:**

- *Spread.* Only sums matter, so both stars can land together if
  the sums still balance (32% of simulated matches). This is a
  plausible cause of the "almost always a small manual swap" feeling:
  the sums look fine, the teams don't.
- *History.* Last Saturday's teams are invisible to it, so the same
  pairs repeat freely (1.55 pairs per match are together a third
  Saturday running in simulation).
- *Rating confidence.* One guest rating = ten peer ratings.

**Output/secrecy today (keep).** The response carries player
id/name/is_guest per team plus `balance` — integer White percentage
shares for skill and fitness. No sums, no per-player numbers. The
meters and the balancer share `effectiveBalancerPlayers`, so the
meters describe the same numbers the algorithm saw. Any change must
preserve both properties.

## 2. Goals and non-goals

Goals, in Din's terms: use skill, fitness, and playing history;
the same players shouldn't be teammates three times in a row;
balanced **and** varied week to week.

Non-goals for v1:

- **Results, goals, "form".** History enters only as *who played
  with whom*. Win/loss and self-entered goals are noisy, sparse,
  and would create perverse incentives (score more → get weaker
  teammates). Revisit only if pairing history proves insufficient.
- **Opponent-repeat penalty.** Being opponents repeatedly is the
  flip side of teammate rotation; penalising teammates already
  rotates opponents. Adding both double-counts and fights balance.
- **Positions/roles, chemistry, "X must not play with Y" rules.**
  No data model for them; manual swap remains the escape hatch.
- **Guaranteeing zero third-in-a-row pairs.** Impossible in
  general: with the same 12 every week each player has 5 teammates
  a week out of 11 possible, so by week three repeats are forced
  (§4.3). The penalty minimises them; it cannot abolish them.

## 3. The proposed objective

### 3.1 Skill and fitness gaps (weights unchanged)

`3 × |skill gap| + 1 × |fitness gap|` — keep today's weights as
the starting point. In plain terms: a fitness gap of 3 is worth a
skill gap of 1. The scales justify roughly this: team skill sums
are around 78 (12 × ~6.5), fitness sums around 34, so the proposal's
mean gaps (0.22 skill, 0.64 fitness) read on the meters as about
50.1/49.9 and 50.9/49.1 — both meters essentially centred, versus
today's fitness meter averaging roughly 52.6/47.4. Sensitivity to
this weight is in §4.2; the decision is D4.

### 3.2 Spread / star distribution

Sort each team by skill descending and sum the rank-by-rank
mismatch:

```
spread mismatch = Σᵢ |whiteᵢ − blueᵢ|   i = 1..6, each side sorted desc
```

Zero means the teams are mirror images rank for rank (best vs best,
second vs second, …, weakest vs weakest). Both stars together, or
both weakest together, inflate it even when the sums balance.
Weight **0.75**: a mismatch of 4.0 costs the same as a skill gap of
1.0. Effect in simulation: top-2-together drops from 29% (balance
only) to ~13–15%, at a cost of ~0.01–0.05 mean skill gap. It also
protects the weakest players from being stacked together, which a
"split the top two" hard rule would not.

A hard rule ("top 2 must split") was considered and rejected: when
the top two are close in skill to #3/#4 it forbids perfectly good
splits, and it says nothing about the bottom of the teams. A soft
penalty degrades gracefully.

### 3.3 Pair-repeat penalty from match history

For each pair of today's 12 who would be teammates in a candidate
split:

- `recent(pair)` = Σ over the last 4 **due** matches of
  `decay × [were teammates]`, decay = 1, 0.5, 0.25, 0.12 for
  1, 2, 3, 4 Saturdays ago.
- `third-in-a-row(pair)` = 1 if they were teammates in **both** of
  the last two due matches (so both played both Saturdays; a missed
  Saturday resets the streak), else 0. Today would be their third
  consecutive Saturday as teammates.

Weights: **0.30 × recent + 2.50 × third-in-a-row**, summed over the
30 teammate pairs in the split. In skill-gap equivalents (divide by
3): repeating last week's pairing for one pair costs ~0.1 skill
gap — a nudge; a third-in-a-row pair costs ~0.83 skill gap — the
algorithm will accept a noticeably worse balance to break it, but
not a terrible one. The streak term is the one that does the work:
recent-only (streak weight 0) barely moves third-in-a-row pairs,
because by the time a pair has been together twice, a 0.3-ish nudge
loses to balance noise.

History source rules:

- **Final saved teams, not generated ones.** History is
  `matches`/`match_players` as actually played, including manual
  swaps. The penalty learns from reality.
- **Due matches only** (`match_date ≤ LatestDueSaturday(now)`,
  the existing Saturday 19:30 Asia/Jerusalem cutoff). This
  automatically excludes the upcoming Saturday's own saved draft —
  critical, or Regenerate would penalise the teams currently on
  screen and fight itself.
- **Linked players only** (`player_id IS NOT NULL`). Name-only
  guest entries from historical matches can't be identified
  reliably and get no penalty; guest *records* (with ids) do.
  Duplicate guest records dilute a pair's history until merged —
  the existing hidden merge tool is the fix, no new machinery.
- Skipped Saturdays simply don't exist as matches; "last 4 due
  matches" is the right clock, not calendar weeks.

### 3.4 Variety: random among near-optimal

Collect every split with `cost ≤ best cost + ε`, **ε = 1.0**, and
choose uniformly at random. ε = 1.0 in skill equivalents is a third
of a skill-gap point of slack, shared across all terms. Median pool
size in simulation: 4 splits. Regenerate then cycles through a
handful of genuinely good alternatives (6.2 distinct in 20 presses,
vs 18.5 today and exactly 1 at ε = 0). Week-to-week variety also
comes from the pair penalty itself: last week's split is actively
penalised, so even the same 12 with unchanged ratings won't repeat.

Enumeration should be canonical (fix one player, say the lowest id,
in Whites; 462 splits) and then flip a coin for which side is
Whites vs Blues, so colour assignment stays random as today.

Alternatives considered: always-best (ε = 0 — Regenerate becomes a
no-op, rejected); softmax sampling ∝ exp(−cost/T) (smoother, but
harder to explain and to bound worst-case quality; ε-pool has a
hard quality floor, which matters for trust in the meters).

### 3.5 Rating confidence: shrink thin ratings toward the squad

Effective rating becomes a weighted average with a prior:

```
effective = (n × peer-average + m × prior) / (n + m),   m = 1
```

where `n` is the player's rating count (already computed as
`RatingCount`, currently unused) and `prior` is the mean effective
rating of today's well-rated players (n ≥ 3; fallback: mean of all
12, then 6.0 skill / 3.0 fitness). Applied to skill and fitness
alike, inside `effectiveBalancerPlayers`, so meters and balancer
stay in agreement. Players with no ratings keep today's base-rating
fallback, treated as n = 0 against the same prior only if Din
approves D5 in that form; the conservative variant shrinks only
players who have at least one rating.

What it does: a guest rated 8 by the adder, squad prior 6.5 →
effective 7.25. A regular with 10 ratings averaging 8 → 7.86,
barely moved. Simulation (§4.4): with one noisy guest rating
(sd 1.1), true skill gap improves 0.90 → 0.75 at m = 1; m = 2+
over-shrinks. If the adder actually knows the guest well (rating
noise sd 0.7), shrinkage slightly *hurts* — that's the honest
trade behind D5. m = 1 is the mild hedge: it assumes one rating is
worth about as much as "probably around squad average".

Note the base rating is **not** the prior: for a guest, base rating
*is* the adder's rating (guests.go writes both), so shrinking
toward base would shrink toward itself.

### 3.6 Weights summary

| Term | Weight | In skill-gap equivalents |
|---|---:|---|
| Skill gap | 3.00 / point | 1.00 |
| Fitness gap | 1.00 / point | fitness gap 3 = skill gap 1 |
| Spread mismatch | 0.75 / point | mismatch 4 = skill gap 1 |
| Recent pair (last Sat) | 0.30 / pair | ~0.10 |
| Third-in-a-row pair | 2.50 / pair | ~0.83 |
| Near-optimal pool ε | 1.00 cost | ~0.33 slack |
| Rating shrinkage m | 1 pseudo-rating | guest 8 → 7.25 at prior 6.5 |

All weights live as named constants in `internal/balancer` (as
today's `SkillWeight`/`FitnessWeight` do), tunable after a few real
Saturdays without structural change.

## 4. Simulation

### 4.1 Method

`tools/balancer_simulation.py`, fixed seeds, no real player data.
Each variant plays 150 independent 30-week seasons; the first 4
weeks of each season are warm-up (history building) and excluded,
leaving **3,900 counted matches per variant**. The old algorithm is
re-implemented faithfully (shuffle, lexicographic scan, cost ≤ 7
early exit — see §1 for the equivalence). The proposal scores all
462 splits exactly as §3 specifies.

Synthetic world, chosen to be plausible rather than flattering:

- Pool of 18 players per season; true skill ~ N(6.5, 1.35) clipped
  to [3, 9.5]; true fitness ~ N(2.8, 0.75) clipped to [1, 5],
  weakly correlated with skill.
- Each week 12 are drawn with attendance weights (13 core, 5
  occasional) — so the 12 overlap heavily week to week but aren't
  identical. Attendance weight is a simulation device only; it is
  **not** a balancer input (tier stays out).
- The balancer sees observed ratings = truth + small noise
  (skill sd 0.30, fitness sd 0.25), modelling peer averages.
  Reported gaps are on observed ratings — what the meters show.
- History fed to the penalty is the final teams of previous weeks,
  exactly as production would read `match_players`.

Caveat: absolute numbers depend on the assumed distributions;
*comparisons between variants* on identical seasons are the robust
part. Real ratings may be more spread out or more clustered; the
ranking of variants was stable across the sensitivities below.

### 4.2 Results

Main comparison (mean per match; p90 = 90th percentile):

| Variant | Skill gap | p90 | Fitness gap | p90 | Top-2 together | 3rd-in-row /match | Matches with ≥1 | Repeat-last /30 | Pool median |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| **Current** | 0.88 | 1.72 | 1.75 | 3.65 | 32% | 1.55 | 82% | 6.6 | — |
| Exhaustive balance only | 0.17 | 0.35 | 0.48 | 1.02 | 29% | 1.58 | 82% | 6.6 | 8 |
| + spread 0.75 | 0.18 | 0.37 | 0.51 | 1.09 | 13% | 1.63 | 83% | 6.7 | 6 |
| **+ pairs 0.30/2.5 (proposal)** | **0.22** | 0.49 | **0.64** | 1.42 | **15%** | **0.44** | **39%** | **5.7** | 4 |

Reading: exhaustive search alone is the single biggest win (skill
gap ÷5). Spread fixes star-stacking almost free. The pair penalty
then trades a little balance back (0.18 → 0.22 skill gap — still
4× better than today) to cut third-in-a-row pairs by ~72%.

Sensitivities around the proposal (one knob at a time):

| Change | Skill gap | Fitness gap | Top-2 | 3rd-in-row /match | ≥1 | Pool median |
|---|---:|---:|---:|---:|---:|---:|
| Proposal as above | 0.22 | 0.64 | 15% | 0.44 | 39% | 4 |
| Pairs weak (0.15 / 1.25) | 0.20 | 0.56 | 15% | 0.59 | 50% | 4 |
| Pairs strong (0.60 / 5.0) | 0.24 | 0.67 | 15% | 0.37 | 34% | 3 |
| ε = 0 (always best) | 0.17 | 0.51 | 14% | 0.43 | 38% | 1 |
| ε = 2 | 0.32 | 0.85 | 17% | 0.47 | 41% | 9 |
| Fitness weight 0.5 | 0.20 | 1.01 | 16% | 0.41 | 37% | 5 |
| Fitness weight 2 | 0.27 | 0.39 | 17% | 0.49 | 42% | 3 |
| Spread 1.5 | 0.24 | 0.65 | 12% | 0.45 | 40% | 3 |
| Spread 0 | 0.21 | 0.60 | 29% | 0.43 | 39% | 4 |

Variety (same 12, 20 Regenerates, distinct splits, mirrors counted
once): current **18.5**, proposal ε = 1 **6.2**, ε = 0 exactly 1,
ε = 2 **11.9**. Note the current 18.5 includes splits the proposal
would never show; variety of *good* splits is what ε buys.

### 4.3 Stress case: literally the same 12 every week

| Variant | Skill gap | Fitness gap | 3rd-in-row /match | Repeat-last /30 |
|---|---:|---:|---:|---:|
| Current | 0.89 | 1.69 | 6.50 | 13.9 |
| Exhaustive balance only | 0.17 | 0.47 | 6.86 | 14.2 |
| Proposal | 0.23 | 0.63 | 4.00 | 12.4 |

With a fixed 12, third-in-a-row pairs are largely forced (each
player cycles through 5 teammates/week from 11 possible) — the
penalty cuts them ~40% but cannot approach zero without wrecking
balance. Din should expect the benefit to show most in normal
weeks where the 12 rotate a little, which is the real pattern.

### 4.4 Guest shrinkage

One guest (single integer rating, noise sd 1.1 around true skill)
+ 11 regulars, 3,000 trials; **true** skill gap (what the match
feels, not what the meters show):

| Shrinkage m | 0 (today) | **1** | 2 | 3 | 5 |
|---|---:|---:|---:|---:|---:|
| True skill gap | 0.90 | **0.75** | 0.84 | 0.90 | 0.97 |

Exploratory check on rating quality: if the adder's rating is
accurate (noise sd 0.7), m = 0 wins narrowly (0.61 vs 0.67 at
m = 1); if it's rough (sd 1.5), m = 1 wins big (0.85 vs 1.21).
m = 1 is insurance priced in the currency of trusting the adder
slightly less.

## 5. Decisions for Din

Each with a recommendation; implementation (§6) can start with D1–D3
answered, the rest can ride along or follow.

- **D1 — Pair-penalty strength.** *Recommend proposal (0.30/2.5):*
  third-in-a-row 0.44/match at skill gap 0.22. Weak (0.15/1.25)
  keeps balance marginally tighter, 0.59/match. Strong (0.60/5.0)
  gets 0.37/match for skill gap 0.24 — also defensible if "not
  three times in a row" is the headline complaint.
- **D2 — Variety ε.** *Recommend ε = 1.0* (median pool 4, 6.2
  distinct in 20 Regenerates, hard quality floor). ε = 2 roughly
  doubles variety (11.9) at skill gap 0.32 / fitness 0.85 — still
  far better than today, if Regenerate feeling "stuck" is a worry.
- **D3 — Spread term on?** *Recommend on, 0.75.* Top-2-together
  29% → 15% for ~0.01–0.04 skill gap. Off only if Din actually
  likes star pairs sometimes.
- **D4 — Fitness weight.** *Recommend keep 1.0* (fitness gap 3 =
  skill gap 1; both meters centred). 0.5 if fitness is a
  tie-breaker only; 2 if late-game running matters as much as
  skill — fitness gap 0.39 but skill gap 0.27.
- **D5 — Guest/thin-rating shrinkage m = 1.** *Recommend yes,*
  applied to skill and fitness inside `effectiveBalancerPlayers`
  (meters move with it). Sub-choice: shrink only players with
  ≥1 rating (conservative, recommended) vs also pulling
  no-rating base values toward the prior.
- **D6 — Streak definition.** *Recommend consecutive due
  Saturdays* (missed week resets), as simulated. The alternative —
  last two matches *both played*, however far apart — makes far
  more pairs qualify and the penalty starts dominating balance;
  it also punishes a pair for a reunion after a month apart.
- **D7 — History = final played teams** (incl. manual swaps),
  due matches only, linked ids only. *Recommend yes* — it's the
  only definition that learns from reality and can't fight the
  current draft. No real alternative; listed so it's explicit.
- **D8 — Results/goals/form as inputs.** *Recommend no for v1*
  (§2). Revisit after a few Saturdays on the new algorithm.

## 6. Implementation plan (PR-sized, Din merges each)

No schema migration anywhere in this plan. History already exists
in `matches`/`match_players`; rating counts already exist in
`ComputeAverageRatings`.

### PR A — Exhaustive search + spread + ε-pool (balancer core only)

- `internal/balancer`: replace shuffle+early-exit with canonical
  enumeration of 462 splits; cost = skill/fitness/spread terms;
  uniform pick from ε-pool; random Whites/Blues flip. Inject a
  `*rand.Rand` (or a `Source`) so tests are deterministic. Keep
  `ErrInvalidPlayerCount`; drop the now-meaningless
  `considerFitness` parameter and early-exit constants (internal
  callers only — handler already forces fitness on).
- This alone delivers most of the balance win and is independently
  shippable/revertible. No API or UI change; response shape
  identical.

### PR B — Pair-history penalty

- `internal/database`: `RecentDueMatchTeams(limit, now)` — last
  `limit` due matches (`match_date ≤ LatestDueSaturday(now)`,
  newest first), participants with `player_id IS NOT NULL` and
  team. Placeholder-style SQL for SQLite/Postgres parity; no
  boolean arithmetic (the `COALESCE(boolean, integer)` lesson).
- `internal/balancer`: accept pair history as plain data
  (`[]map[int]bool`-style or a small struct), add recent+streak
  terms. Pure function, no DB import — keeps the package testable
  exactly as now.
- `handleGenerateTeams`: fetch history (limit 4), pass through.
  On history-fetch error, log and generate without the penalty
  rather than failing generation (balance must never be blocked
  by a history read).

### PR C — Rating-confidence shrinkage

- `effectiveBalancerPlayers`: use `RatingCount`; compute prior
  from today's well-rated players; apply m = 1 to skill/fitness.
  Meters inherit it automatically via the shared helper — verify
  with the existing balance tests plus new ones.
- Smallest PR; can merge before/with A if Din prefers.

Order A → B → C, or A → C → B; each is one reviewable PR with CI
green, nothing to main without Din.

### 6.1 Performance

462 splits × (sums + 30 pair lookups) ≈ trivial microseconds-to-
milliseconds in Go; the current code already scans up to 924.
No caching, no precomputation, no new indexes needed (history query
reads ≤ 4 matches × 12 rows via existing `idx_matches_date` /
`idx_match_players_match`).

### 6.2 Tests

Balancer (extend `balancer_test.go`, Ginkgo as now):

- Crafted case where the old early exit stops at cost ≤ 7 but a
  far better split exists: new code must return a pool member
  within ε of the true optimum (compute optimum by brute force in
  the test, independently).
- Spread: two stars + balanced sums → stars split in the chosen
  pool's every member (or in ≥ X% of seeded draws).
- Pair penalty: two equal-balance splits, one repeating a
  third-in-a-row pair → the other wins; missed-Saturday pair is
  not streak-penalised; name-only/absent players get no penalty.
- ε-pool: seeded RNG draws stay within ε of optimum; ε = 0 is
  deterministic up to colour flip; mirrors never double-counted.
- Input slice not mutated; invalid counts still error (existing).

Server/database:

- `RecentDueMatchTeams`: excludes the upcoming (not-due) Saturday
  even when teams are saved; excludes name-only guests; newest
  first; limit respected; SQLite test + Postgres-safe SQL review.
- Shrinkage: guest n = 1 pulled toward prior; regular n = 10
  barely moved; prior fallback when nobody is well-rated.
- **Secrecy regression:** generate-teams and teams-balance
  responses contain exactly the current keys — no cost, no sums,
  no per-player rating, no pool size, no pair data. Assert key
  sets, not just absence of one field.

Simulation script stays out of CI (numpy dependency); it's a design
artifact, rerun manually when weights are revisited.

### 6.3 Secrecy safeguards

- Cost, gaps, spread, pair penalties, pool contents/size, priors,
  and effective ratings are computed and discarded server-side.
  The only numbers leaving the server remain the two integer
  meter percentages.
- Logging: keep today's shape (who generated, duration). Do **not**
  log cost/gaps/pool size/pair penalties — logs are a side channel
  and none of it is needed to debug. History-fetch failures log
  the error only.
- Pair history itself is not secret (past teams are in the History
  feed for everyone), but the *penalty values* stay internal
  anyway; no UI explanation of "why these teams" beyond the
  meters. If Din later wants a "fresh pairings" badge, that's a
  separate decision — it would reveal aggregate history facts,
  not ratings, but it is not in this design.
- Weights/constants in code are fine to be public (repo already
  is); knowing the weights without the ratings reveals nothing
  about any player.

### 6.4 Rollout / tuning

Ship PR A, play a Saturday, then B, then C — or all three across
one week; each step's effect is visible on the meters and in
whether the manual swap still feels necessary. After 3–4 Saturdays,
revisit D1/D2/D4 with real feel; weights are constants, tuning is
a one-line PR. If anything misbehaves, reverting a single PR
restores the previous behaviour exactly (no data was written by
any of this — generation remains read-only until the existing
silent autosave).

## 7. Risks and open edges

- **Rating quality dominates.** Exhaustive search optimises the
  ratings it is given; if peer averages are stale or a guest is
  mis-rated, teams will be precisely balanced around wrong
  numbers. Shrinkage (D5) hedges guests only. Nothing here
  replaces people keeping ratings current.
- **Thin early history.** ~13 matches exist, some with name-only
  guests; pair penalty strengthens as linked history accumulates.
  It degrades gracefully (no history → no penalty).
- **Duplicate guest records** split a person's pair history (and
  ratings) across ids until merged via the existing hidden tool.
- **Pool size 1 weeks.** Occasionally one split is clearly best
  and Regenerate will flip colours only. That's the algorithm
  being confident; ε = 2 (D2) is the lever if it feels stuck.
- **Manual swaps remain final.** History learns from swapped
  teams, so persistent manual corrections (e.g. always separating
  two players) will be partially learned by the pair penalty —
  a feature, within the weights Din chooses.
