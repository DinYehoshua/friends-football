package server

import (
	"log"
	"math"
	"net/http"
	"time"

	"friends-football/internal/balancer"
	"friends-football/internal/database"
)

// Team balance meters (Din, 2026-12-26): the Teams screen shows two
// graphical meters, Skill and Fitness, so the split can be judged at a
// glance. Ratings stay secret: the ONLY numbers that leave the server
// are each team's integer percentage share of the two teams' combined
// aggregate. No per-player rating, no team sum, no average.

// BalanceShare is one meter: Whites' integer percentage share.
// Blues' share is 100 minus this.
type BalanceShare struct {
	WhitePercent int `json:"white_percent"`
}

// TeamsBalance carries the two meters.
type TeamsBalance struct {
	Skill   BalanceShare `json:"skill"`
	Fitness BalanceShare `json:"fitness"`
}

// effectiveBalancerPlayers resolves DB players to the ratings the
// balancer uses: anonymous peer-rating averages when present, else the
// stored base ratings. Shared by generation and the balance meters so
// the meters always describe the same numbers the algorithm saw.
func effectiveBalancerPlayers(dbPlayers []database.Player) ([]balancer.Player, error) {
	playerIDs := make([]int, 0, len(dbPlayers))
	for _, p := range dbPlayers {
		if p.ID > 0 {
			playerIDs = append(playerIDs, p.ID)
		}
	}
	var avgRatings map[int]database.PlayerRatingAvg
	if len(playerIDs) > 0 {
		var err error
		avgRatings, err = database.ComputeAverageRatings(playerIDs)
		if err != nil {
			return nil, err
		}
	}
	// Rating-confidence shrinkage (m=1): a player with very few
	// ratings (typically a new guest with the adder's single rating)
	// is pulled mildly toward the squad prior instead of being taken
	// at face value. Prior = mean of today's well-rated players
	// (n>=3); fallback mean of all rated, then 6.0/3.0. Players with
	// no ratings keep their base rating untouched.
	priorSkill, priorFitness := ratingPrior(avgRatings)
	players := make([]balancer.Player, len(dbPlayers))
	for i, p := range dbPlayers {
		skill, fitness := p.BaseSkillRating, p.BaseFitnessRating
		if avg, ok := avgRatings[p.ID]; ok && avg.RatingCount > 0 {
			n := float64(avg.RatingCount)
			skill = (n*avg.AvgSkillRating + priorSkill) / (n + 1)
			fitness = (n*avg.AvgFitnessRating + priorFitness) / (n + 1)
		}
		players[i] = balancer.Player{
			ID:            p.ID,
			Name:          p.Name,
			SkillRating:   skill,
			FitnessRating: fitness,
		}
	}
	return players, nil
}

func ratingPrior(avgRatings map[int]database.PlayerRatingAvg) (float64, float64) {
	for _, minCount := range []int{3, 1} {
		var skill, fitness float64
		var count int
		for _, avg := range avgRatings {
			if avg.RatingCount >= minCount {
				skill += avg.AvgSkillRating
				fitness += avg.AvgFitnessRating
				count++
			}
		}
		if count > 0 {
			return skill / float64(count), fitness / float64(count)
		}
	}
	return 6.0, 3.0
}

func sharePercent(white, blue float64) int {
	total := white + blue
	if total <= 0 {
		return 50
	}
	return int(math.Round(100 * white / total))
}

// teamsBalance computes the two meter shares from resolved players.
func teamsBalance(white, blue []balancer.Player) TeamsBalance {
	var wSkill, bSkill, wFit, bFit float64
	for _, p := range white {
		wSkill += p.SkillRating
		wFit += p.FitnessRating
	}
	for _, p := range blue {
		bSkill += p.SkillRating
		bFit += p.FitnessRating
	}
	return TeamsBalance{
		Skill:   BalanceShare{WhitePercent: sharePercent(wSkill, bSkill)},
		Fitness: BalanceShare{WhitePercent: sharePercent(wFit, bFit)},
	}
}

// TeamsBalanceRequest identifies the two current teams by player ID
// (name-only entries resolve by name, like generate-teams).
type TeamsBalanceRequest struct {
	White []PlayerInput `json:"white"`
	Blue  []PlayerInput `json:"blue"`
}

// handleTeamsBalance returns the Skill/Fitness meter shares for the
// teams as currently arranged (after a manual swap, or when reopening
// saved teams). Aggregate shares only — see the secrecy note above.
//
//	POST /api/teams/balance
//	Body: {"white": [{"id": 1}, ...], "blue": [{"id": 2}, ...]}
//	Response: {"skill": {"white_percent": 51}, "fitness": {"white_percent": 48}}
func (s *Server) handleTeamsBalance(w http.ResponseWriter, r *http.Request) {
	var req TeamsBalanceRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.White) == 0 || len(req.Blue) == 0 || len(req.White)+len(req.Blue) > 24 {
		writeError(w, http.StatusBadRequest, "both teams need players")
		return
	}
	whiteDB, err := resolvePlayers(req.White)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	blueDB, err := resolvePlayers(req.Blue)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Resolve both teams together so the shrinkage prior is the
	// whole squad's, identical to generation.
	combined, err := effectiveBalancerPlayers(append(whiteDB, blueDB...))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to compute ratings")
		return
	}
	// Same attendance fitness adjustment generation applies, so the
	// meters describe the numbers the algorithm saw. A history read
	// failure degrades to unadjusted, never an error.
	if recent, herr := database.RecentDueMatchTeams(balancer.HistoryMatches, time.Now()); herr != nil {
		log.Printf("[Balance] attendance history unavailable, meters unadjusted: %v", herr)
	} else {
		history := make([]balancer.MatchTeams, 0, len(recent))
		for _, m := range recent {
			history = append(history, balancer.MatchTeams{WhiteIDs: m.WhiteIDs, BlueIDs: m.BlueIDs})
		}
		combined = balancer.AdjustFitnessForAttendance(combined, history)
	}
	writeJSON(w, http.StatusOK, teamsBalance(combined[:len(whiteDB)], combined[len(whiteDB):]))
}
