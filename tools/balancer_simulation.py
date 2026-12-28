#!/usr/bin/env python3
"""Synthetic simulation: current Friends Football balancer vs proposed design.

No real player data. Skill 1-10, fitness 1-5 (the app's scales).
Requires numpy. Run: python3 tools/balancer_simulation.py

Old algorithm, re-implemented from internal/balancer/balancer.go semantics:
shuffle the 12, scan 6-combinations in lexicographic order of the shuffled
indices, cost = 3*|skill delta| + 1*|fitness delta|, stop at the first new
best with cost <= 7. (That is exactly the first scanned split with cost <= 7:
any earlier best above 7 cannot block it, and an earlier best <= 7 would
already have stopped the scan.) If none qualifies, the scan's minimum wins.

Proposed algorithm: score all 462 unique splits (924 counting mirrors) with
  cost = 3*|skill delta| + 1*|fitness delta|
       + 0.75 * paired-rank spread mismatch
       + sum over teammate pairs of (0.30*recent + 2.5*third-in-a-row)
where recent weights teammate Saturdays 1, 2, 3, 4 ago as 1, .5, .25, .12,
then choose uniformly at random among splits within epsilon=1.0 of the best.
"""
import itertools, random, statistics
from collections import defaultdict

import numpy as np

COMBOS = [c for c in itertools.combinations(range(12), 6) if 0 in c]      # 462 unique
ALL_COMBOS = list(itertools.combinations(range(12), 6))                    # 924 with mirrors
MASK = np.array([[1.0 if i in c else 0.0 for i in range(12)] for c in COMBOS])
ALL_MASK = np.array([[1.0 if i in c else 0.0 for i in range(12)] for c in ALL_COMBOS])
PAIRS = list(itertools.combinations(range(12), 2))                         # 66 pairs
TEAMMATE = np.array([[1.0 if (i in c) == (j in c) else 0.0 for i, j in PAIRS]
                     for c in COMBOS])
HOME_IDX = np.array(COMBOS)
AWAY_IDX = np.array([[i for i in range(12) if i not in c] for c in COMBOS])


def clip(x, lo, hi):
    return max(lo, min(hi, x))


def make_pool(rng, n=18):
    pool = []
    for i in range(n):
        skill = clip(rng.gauss(6.5, 1.35), 3.0, 9.5)
        fit = clip(2.8 + 0.18 * (skill - 6.5) + rng.gauss(0, 0.75), 1.0, 5.0)
        attend_w = 1.0 if i < 13 else (0.55 if i < 16 else 0.3)  # core vs occasional
        pool.append(dict(id=i, skill=skill, fit=fit, w=attend_w))
    return pool


def pick12(rng, pool):
    return sorted(pool, key=lambda p: rng.random() ** (1.0 / p["w"]), reverse=True)[:12]


def observed(rng, players):
    """Regulars: average of many peer ratings, so small noise around the truth."""
    return [dict(p, skill=clip(p["skill"] + rng.gauss(0, 0.30), 1, 10),
                    fit=clip(p["fit"] + rng.gauss(0, 0.25), 1, 5)) for p in players]


def deltas(players, home):
    hs = sum(players[i]["skill"] for i in home); hf = sum(players[i]["fit"] for i in home)
    ts = sum(p["skill"] for p in players); tf = sum(p["fit"] for p in players)
    return abs(2 * hs - ts), abs(2 * hf - tf)


def old_generate(rng, players):
    order = list(range(12)); rng.shuffle(order)
    skill = np.array([players[i]["skill"] for i in order])
    fit = np.array([players[i]["fit"] for i in order])
    cost = 3 * np.abs(2 * ALL_MASK @ skill - skill.sum()) + np.abs(2 * ALL_MASK @ fit - fit.sum())
    under = np.nonzero(cost <= 7.0)[0]
    pick = int(under[0]) if len(under) else int(np.argmin(cost))
    return frozenset(order[i] for i in ALL_COMBOS[pick])


def pair_penalties(players, history):
    """history: most-recent-first list of dict id->team. Returns (recent, streak)
    vectors over the 66 index pairs. streak=1 when the pair were teammates in
    each of the last two due matches (so both played both Saturdays and were
    teammates both times; a missed Saturday resets the streak), meaning today
    would be their third Saturday in a row as teammates."""
    decay = [1.0, 0.5, 0.25, 0.12]
    recent = np.zeros(66); streak = np.zeros(66)
    for k, (i, j) in enumerate(PAIRS):
        idi, idj = players[i]["id"], players[j]["id"]
        flags = []
        for age, match in enumerate(history[:4]):
            together = idi in match and idj in match and match[idi] == match[idj]
            flags.append(together)
            if together:
                recent[k] += decay[age]
        if len(flags) >= 2 and flags[0] and flags[1]:
            streak[k] = 1.0
    return recent, streak


def new_generate(rng, players, history, *, w_skill=3.0, w_fit=1.0, w_spread=0.75,
                 lam_recent=0.30, lam_streak=2.5, epsilon=1.0, attendance=False):
    skill = np.array([p["skill"] for p in players])
    fit = np.array([p["fit"] for p in players])
    if attendance and history:
        hist = history[:4]
        for i, p in enumerate(players):
            f = sum(p["id"] in m for m in hist) / len(hist)
            fit[i] *= 1 + (0.10 if f >= 0.5 else 0.40) * (f - 0.5)
    cost = (w_skill * np.abs(2 * MASK @ skill - skill.sum())
            + w_fit * np.abs(2 * MASK @ fit - fit.sum()))
    if w_spread:
        home_sorted = np.sort(skill[HOME_IDX], axis=1)
        away_sorted = np.sort(skill[AWAY_IDX], axis=1)
        cost = cost + w_spread * np.abs(home_sorted - away_sorted).sum(axis=1)
    if lam_recent or lam_streak:
        recent, streak = pair_penalties(players, history)
        cost = cost + TEAMMATE @ (lam_recent * recent + lam_streak * streak)
    pool = np.nonzero(cost <= cost.min() + epsilon)[0]
    return frozenset(COMBOS[int(rng.choice(pool.tolist()))]), len(pool)


def teammate_id_pairs(players, home):
    pairs = set()
    for team in (home, set(range(12)) - set(home)):
        for i, j in itertools.combinations(sorted(team), 2):
            pairs.add(frozenset((players[i]["id"], players[j]["id"])))
    return pairs


def _third_in_row(pair, history):
    """Pair were teammates in each of the last two due matches."""
    a, b = tuple(pair)
    return (len(history) >= 2
            and all(a in m and b in m and m[a] == m[b] for m in history[:2]))


def run_seasons(variant, seasons=150, weeks=30, seed=20261227, **kw):
    rng = random.Random(seed)
    rows, pool_sizes = [], []
    for _ in range(seasons):
        pool = make_pool(rng)
        history, pair_history = [], []
        for wk in range(weeks):
            players = pick12(rng, pool)
            obs = observed(rng, players)
            if variant == "old":
                home = old_generate(rng, obs)
            else:
                home, psz = new_generate(rng, obs, history, **kw)
                pool_sizes.append(psz)
            sd, fd = deltas(obs, home)
            top2 = sorted(range(12), key=lambda i: -obs[i]["skill"])[:2]
            pairs = teammate_id_pairs(players, home)
            if wk >= 4:  # warm-up weeks build the history the penalty reads
                rows.append(dict(
                    sd=sd, fd=fd,
                    top2=(top2[0] in home) == (top2[1] in home),
                    third=sum(1 for pr in pairs if _third_in_row(pr, history)),
                    repeat_last=len(pairs & pair_history[0]),
                ))
            history.insert(0, {players[i]["id"]: (0 if i in home else 1) for i in range(12)})
            pair_history.insert(0, pairs)
    mean = lambda k: statistics.mean(r[k] for r in rows)
    p90 = lambda k: sorted(r[k] for r in rows)[int(0.9 * len(rows))]
    return dict(n=len(rows), skill_gap=mean("sd"), skill_p90=p90("sd"),
                fit_gap=mean("fd"), fit_p90=p90("fd"), top2_pct=100 * mean("top2"),
                third_per_match=mean("third"),
                third_any_pct=100 * statistics.mean(r["third"] > 0 for r in rows),
                repeat_last=mean("repeat_last"),
                pool_median=statistics.median(pool_sizes) if pool_sizes else None)


def fixed_twelve(variant, seasons=150, weeks=30, seed=4242, **kw):
    """Stress case: literally the same 12 every Saturday."""
    rng = random.Random(seed)
    rows = []
    for _ in range(seasons):
        players = make_pool(rng, 12)
        history, pair_history = [], []
        for wk in range(weeks):
            obs = observed(rng, players)
            home = (old_generate(rng, obs) if variant == "old"
                    else new_generate(rng, obs, history, **kw)[0])
            sd, fd = deltas(obs, home)
            pairs = teammate_id_pairs(players, home)
            if wk >= 4:
                rows.append((sd, fd, sum(1 for pr in pairs if _third_in_row(pr, history)),
                             len(pairs & pair_history[0])))
            history.insert(0, {players[i]["id"]: (0 if i in home else 1) for i in range(12)})
            pair_history.insert(0, pairs)
    return [statistics.mean(r[i] for r in rows) for i in range(4)]


def variety(trials=300, regenerates=20, seed=7, **kw):
    """Same 12, press Regenerate repeatedly: distinct splits seen (mirrors = same)."""
    rng = random.Random(seed)
    distinct_old, distinct_new = [], []
    for _ in range(trials):
        obs = observed(rng, pick12(rng, make_pool(rng)))
        def canon(home):
            a = frozenset(obs[i]["id"] for i in home)
            b = frozenset(p["id"] for p in obs) - a
            return min(a, b, key=sorted)
        distinct_old.append(len({canon(old_generate(rng, obs)) for _ in range(regenerates)}))
        distinct_new.append(len({canon(new_generate(rng, obs, [], **kw)[0])
                                 for _ in range(regenerates)}))
    return statistics.mean(distinct_old), statistics.mean(distinct_new)


def guest_shrinkage(trials=3000, seed=99):
    """One guest with a single integer rating (noise sd 1.1) + 11 regulars.
    Effective guest skill = (rating + m*prior)/(1+m), prior = mean of the 11.
    Reports the TRUE skill gap, which is what the match feels."""
    rng = random.Random(seed)
    results = defaultdict(list)
    for _ in range(trials):
        players = pick12(rng, make_pool(rng))
        guest_true = clip(rng.gauss(6.5, 1.35), 3, 9.5)
        players[0] = dict(players[0], skill=guest_true,
                          fit=clip(rng.gauss(2.8, 0.75), 1, 5))
        rating = clip(round(guest_true + rng.gauss(0, 1.1)), 1, 10)
        prior = statistics.mean(p["skill"] for p in players[1:])
        for m in (0, 1, 2, 3, 5):
            obs = [dict(p) for p in players]
            obs[0] = dict(obs[0], skill=(rating + m * prior) / (1 + m))
            home, _ = new_generate(rng, obs, [], lam_recent=0, lam_streak=0)
            results[m].append(deltas(players, home)[0])
    return {m: statistics.mean(v) for m, v in results.items()}


if __name__ == "__main__":
    variants = [
        ("old (current)", "old", {}),
        ("exhaustive balance only", "new", dict(w_spread=0, lam_recent=0, lam_streak=0)),
        ("+ spread 0.75", "new", dict(lam_recent=0, lam_streak=0)),
        ("+ pairs .30/2.5 (proposal)", "new", dict()),
        ("pairs weak .15/1.25", "new", dict(lam_recent=0.15, lam_streak=1.25)),
        ("pairs strong .60/5.0", "new", dict(lam_recent=0.60, lam_streak=5.0)),
        ("proposal, epsilon 0", "new", dict(epsilon=0)),
        ("proposal, epsilon 2", "new", dict(epsilon=2.0)),
        ("proposal, fitness weight 0.5", "new", dict(w_fit=0.5)),
        ("proposal, fitness weight 2", "new", dict(w_fit=2.0)),
        ("proposal, spread 1.5", "new", dict(w_spread=1.5)),
        ("proposal, spread 0", "new", dict(w_spread=0)),
        ("proposal + attendance fitness", "new", dict(attendance=True)),
    ]
    for name, var, kw in variants:
        r = run_seasons(var, **kw)
        print(f"{name:34s} skill {r['skill_gap']:.2f} (p90 {r['skill_p90']:.2f})  "
              f"fit {r['fit_gap']:.2f} (p90 {r['fit_p90']:.2f})  top2 {r['top2_pct']:4.1f}%  "
              f"3rd-in-row/match {r['third_per_match']:.2f} (any {r['third_any_pct']:.0f}%)  "
              f"repeat-last {r['repeat_last']:.1f}/30  pool-med {r['pool_median']}")
    for name, var, kw in [("fixed same 12, old", "old", {}),
                          ("fixed same 12, balance only", "new",
                           dict(w_spread=0, lam_recent=0, lam_streak=0)),
                          ("fixed same 12, proposal", "new", dict())]:
        sd, fd, third, repeat = fixed_twelve(var, **kw)
        print(f"{name:34s} skill {sd:.2f}  fit {fd:.2f}  3rd-in-row/match {third:.2f}  "
              f"repeat-last {repeat:.1f}/30")
    print("distinct splits in 20 regenerates, old vs proposal(eps=1):",
          tuple(round(x, 1) for x in variety()))
    print("distinct, epsilon 0:", round(variety(epsilon=0)[1], 1),
          " epsilon 2:", round(variety(epsilon=2.0)[1], 1))
    print("guest shrinkage, true skill gap by m:",
          {k: round(v, 3) for k, v in guest_shrinkage().items()})
