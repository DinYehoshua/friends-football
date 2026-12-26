package server

import (
	"math"
	"net/http"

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
	players := make([]balancer.Player, len(dbPlayers))
	for i, p := range dbPlayers {
		skill, fitness := p.BaseSkillRating, p.BaseFitnessRating
		if avg, ok := avgRatings[p.ID]; ok {
			skill, fitness = avg.AvgSkillRating, avg.AvgFitnessRating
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
	white, err := effectiveBalancerPlayers(whiteDB)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to compute ratings")
		return
	}
	blue, err := effectiveBalancerPlayers(blueDB)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to compute ratings")
		return
	}
	writeJSON(w, http.StatusOK, teamsBalance(white, blue))
}
