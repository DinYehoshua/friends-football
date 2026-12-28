package balancer

import (
	"errors"
	"math"
	"math/rand"
	"sort"
)

// Cost weights (docs/specs/balancing-algorithm.md). Balance terms
// dominate; the pair terms are a soft avoidance preference among
// near-equally-balanced splits, never a claim that a team is worse
// because two players have played together before.
const (
	SkillWeight        = 3.0
	FitnessWeight      = 1.0
	SpreadWeight       = 0.75
	RecentPairWeight   = 0.30
	ThirdInRowWeight   = 2.50
	NearOptimalEpsilon = 1.0
	HistoryMatches     = 4
	// Attendance fitness adjustment (Din, 2026-12-28): peer fitness
	// ratings describe routine fitness. Recent attendance preserves
	// or slightly strengthens it; a month away reduces it. Applied
	// as a capped percentage of effective fitness only, never skill:
	// attended 4/4 +5%, 3/4 +2.5%, 2/4 0%, 1/4 -10%, 0/4 -20%
	// (declines sharpened per Din: a month out is very visible;
	// guests with no attendance record keep the -20%).
	AttendanceFitnessBonusMax   = 0.05
	AttendanceFitnessPenaltyMax = 0.20
)

var recentDecay = [HistoryMatches]float64{1, 0.5, 0.25, 0.12}

// Player is a player with effective ratings for team balancing.
type Player struct {
	ID            int
	Name          string
	SkillRating   float64
	FitnessRating float64
}

// Team is one side of a split. Totals are server-internal only and
// must never be serialised (ratings secrecy).
type Team struct {
	Players      []Player
	TotalSkill   float64
	TotalFitness float64
}

// TeamResult is the chosen split. Cost fields are server-internal.
type TeamResult struct {
	Home       Team
	Away       Team
	SkillDelta float64
	CostDelta  float64 // fitness delta (legacy name)
	TotalCost  float64
}

// MatchTeams is one past match's final teams, by player ID.
// History slices are newest first.
type MatchTeams struct {
	WhiteIDs []int
	BlueIDs  []int
}

var ErrInvalidPlayerCount = errors.New("exactly 12 players are required")

// GenerateTeams splits 12 players into two balanced teams of 6,
// scoring every one of the 462 distinct splits and choosing
// uniformly at random among those within NearOptimalEpsilon of the
// best cost, so Regenerate varies without showing mediocre splits.
func GenerateTeams(players []Player, considerFitness bool) (*TeamResult, error) {
	return GenerateTeamsWithHistory(players, considerFitness, nil, nil)
}

// GenerateTeamsWithHistory additionally soft-avoids repeating recent
// teammate pairings (history newest first, at most HistoryMatches
// used). rng may be nil; tests inject a seeded one.
func GenerateTeamsWithHistory(players []Player, considerFitness bool, history []MatchTeams, rng *rand.Rand) (*TeamResult, error) {
	if len(players) != 12 {
		return nil, ErrInvalidPlayerCount
	}
	if rng == nil {
		rng = rand.New(rand.NewSource(rand.Int63()))
	}
	players = AdjustFitnessForAttendance(players, history)
	pairCost := pairCosts(players, history)

	type candidate struct {
		homeIdx []int
		cost    float64
	}
	var pool []candidate
	best := math.MaxFloat64
	// Canonical enumeration: player 0 fixed in Home, choose 5 of the
	// other 11 -> 462 splits, no mirror duplicates.
	indices := []int{1, 2, 3, 4, 5}
	for {
		homeIdx := append([]int{0}, indices...)
		cost := splitCost(players, homeIdx, considerFitness, pairCost)
		if cost < best {
			best = cost
			pool = pool[:0]
		}
		if cost <= best+NearOptimalEpsilon {
			pool = append(pool, candidate{append([]int(nil), homeIdx...), cost})
		}
		if !NextCombination(indices, 12) {
			break
		}
		if indices[0] == 0 {
			break
		}
	}
	// The pool above may retain candidates that were within epsilon
	// of an earlier, higher best; filter against the final best.
	filtered := pool[:0]
	for _, c := range pool {
		if c.cost <= best+NearOptimalEpsilon {
			filtered = append(filtered, c)
		}
	}
	chosen := filtered[rng.Intn(len(filtered))]
	inHome := make([]bool, 12)
	for _, i := range chosen.homeIdx {
		inHome[i] = true
	}
	var home, away []Player
	for i, p := range players {
		if inHome[i] {
			home = append(home, p)
		} else {
			away = append(away, p)
		}
	}
	if rng.Intn(2) == 0 {
		home, away = away, home
	}
	hs, hf := sumRatings(home)
	as, af := sumRatings(away)
	return &TeamResult{
		Home:       Team{Players: home, TotalSkill: hs, TotalFitness: hf},
		Away:       Team{Players: away, TotalSkill: as, TotalFitness: af},
		SkillDelta: math.Abs(hs - as),
		CostDelta:  math.Abs(hf - af),
		TotalCost:  chosen.cost,
	}, nil
}

// AdjustFitnessForAttendance returns a copy of players with
// effective fitness scaled by recent attendance over the last
// HistoryMatches due matches in history (newest first). Attendance
// fraction f: f>=1/2 scales by 1+2*BonusMax*(f-1/2) (max +5% at
// 4/4), f<1/2 by 1+2*PenaltyMax*(f-1/2) (max -10% at 0/4). Skill
// is untouched. No history means no adjustment. Server-internal:
// adjusted values must never be serialised (ratings secrecy).
func AdjustFitnessForAttendance(players []Player, history []MatchTeams) []Player {
	out := append([]Player(nil), players...)
	if len(history) > HistoryMatches {
		history = history[:HistoryMatches]
	}
	if len(history) == 0 {
		return out
	}
	attended := make(map[int]int, len(players))
	for _, match := range history {
		seen := map[int]bool{}
		for _, side := range [][]int{match.WhiteIDs, match.BlueIDs} {
			for _, id := range side {
				if !seen[id] {
					seen[id] = true
					attended[id]++
				}
			}
		}
	}
	for i := range out {
		f := float64(attended[out[i].ID]) / float64(len(history))
		scale := 1.0
		if f >= 0.5 {
			scale += 2 * AttendanceFitnessBonusMax * (f - 0.5)
		} else {
			scale += 2 * AttendanceFitnessPenaltyMax * (f - 0.5)
		}
		out[i].FitnessRating *= scale
	}
	return out
}

func splitCost(players []Player, homeIdx []int, considerFitness bool, pairCost map[[2]int]float64) float64 {
	inHome := make([]bool, 12)
	for _, i := range homeIdx {
		inHome[i] = true
	}
	var home, away []Player
	for i, p := range players {
		if inHome[i] {
			home = append(home, p)
		} else {
			away = append(away, p)
		}
	}
	hs, hf := sumRatings(home)
	as, af := sumRatings(away)
	cost := SkillWeight * math.Abs(hs-as)
	if considerFitness {
		cost += FitnessWeight * math.Abs(hf-af)
	}
	cost += SpreadWeight * spreadMismatch(home, away)
	for _, team := range [][]Player{home, away} {
		for i := 0; i < len(team); i++ {
			for j := i + 1; j < len(team); j++ {
				cost += pairCost[pairKey(team[i].ID, team[j].ID)]
			}
		}
	}
	return cost
}

// spreadMismatch compares the teams rank by rank (best vs best, ...,
// weakest vs weakest) so stars, or the weakest players, are not
// stacked on one side even when the sums balance.
func spreadMismatch(home, away []Player) float64 {
	skills := func(team []Player) []float64 {
		out := make([]float64, len(team))
		for i, p := range team {
			out[i] = p.SkillRating
		}
		sort.Sort(sort.Reverse(sort.Float64Slice(out)))
		return out
	}
	h, a := skills(home), skills(away)
	total := 0.0
	for i := range h {
		total += math.Abs(h[i] - a[i])
	}
	return total
}

func pairKey(a, b int) [2]int {
	if a > b {
		a, b = b, a
	}
	return [2]int{a, b}
}

// pairCosts precomputes the soft-avoidance cost of every pair among
// today's 12: decayed recent-teammate repeats over the last
// HistoryMatches due matches, plus a stronger term when today would
// be their third consecutive Saturday as teammates (teammates in
// both of the last two due matches; a missed Saturday resets it
// because they were not teammates that week).
func pairCosts(players []Player, history []MatchTeams) map[[2]int]float64 {
	costs := map[[2]int]float64{}
	if len(history) > HistoryMatches {
		history = history[:HistoryMatches]
	}
	present := make(map[int]bool, len(players))
	for _, p := range players {
		present[p.ID] = true
	}
	teammates := make([]map[[2]int]bool, len(history))
	for m, match := range history {
		teammates[m] = map[[2]int]bool{}
		for _, side := range [][]int{match.WhiteIDs, match.BlueIDs} {
			for i := 0; i < len(side); i++ {
				for j := i + 1; j < len(side); j++ {
					if present[side[i]] && present[side[j]] {
						teammates[m][pairKey(side[i], side[j])] = true
					}
				}
			}
		}
		for pair := range teammates[m] {
			costs[pair] += RecentPairWeight * recentDecay[m]
		}
	}
	if len(history) >= 2 {
		for pair := range teammates[0] {
			if teammates[1][pair] {
				costs[pair] += ThirdInRowWeight
			}
		}
	}
	return costs
}

// PlayerScore calculates the score for a player based on the rating criteria.
func PlayerScore(p Player, considerFitness bool) float64 {
	if considerFitness {
		return p.SkillRating + p.FitnessRating
	}
	return p.SkillRating
}

func sumRatings(players []Player) (skill, fitness float64) {
	for _, p := range players {
		skill += p.SkillRating
		fitness += p.FitnessRating
	}
	return
}

// NextCombination generates the next combination in lexicographic order.
// Returns false when all combinations have been exhausted.
func NextCombination(indices []int, n int) bool {
	k := len(indices)
	i := k - 1
	for i >= 0 && indices[i] == n-k+i {
		i--
	}
	if i < 0 {
		return false
	}
	indices[i]++
	for j := i + 1; j < k; j++ {
		indices[j] = indices[j-1] + 1
	}
	return true
}
