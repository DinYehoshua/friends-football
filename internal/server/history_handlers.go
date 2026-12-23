package server

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"friends-football/internal/database"
)

// Match History API. Admin Save/Share writes the weekly draft and the
// normalized history snapshot immediately; Saturday 19:30 Israel time is
// the cutoff after which the match is visible, counts in statistics, and
// can receive a result/goals. Any signed-in player may edit a due result
// and enter their own goals; only admins may edit teams. Statistics cover
// due matches from the last 365 days. Per-player ratings are never stored
// in or returned from history.

type historyPlayerResponse struct {
	PlayerID int    `json:"player_id,omitempty"`
	Name     string `json:"name"`
	IsGuest  bool   `json:"is_guest,omitempty"`
	Goals    *int   `json:"goals"` // self-entered; null = not entered
}

type historyMatchResponse struct {
	MatchDate     string                  `json:"match_date"`
	Status        string                  `json:"status"`
	ScoreBlue     *int                    `json:"score_blue"`
	ScoreWhite    *int                    `json:"score_white"`
	Blue          []historyPlayerResponse `json:"blue"`
	White         []historyPlayerResponse `json:"white"`
	IsParticipant bool                    `json:"is_participant"` // signed-in player played
	MyGoals       *int                    `json:"my_goals"`       // own entered goals, if any
}

// handleGetHistory returns the Saturday feed, newest first.
//
//	GET /api/history?limit=20&before=YYYY-MM-DD
//	Requires: session cookie
func (s *Server) handleGetHistory(w http.ResponseWriter, r *http.Request) {
	playerID, err := getSessionPlayerID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Not authenticated")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	before := r.URL.Query().Get("before")
	if before != "" {
		if _, err := time.Parse("2006-01-02", before); err != nil {
			writeError(w, http.StatusBadRequest, "before must be YYYY-MM-DD")
			return
		}
	}
	matches, err := database.GetHistory(limit, before)
	if err != nil {
		log.Printf("[History] Error fetching history: %v", err)
		writeError(w, http.StatusInternalServerError, "Failed to fetch history")
		return
	}
	resp := make([]historyMatchResponse, 0, len(matches))
	for _, m := range matches {
		entry := historyMatchResponse{
			MatchDate:  m.MatchDate,
			Status:     m.Status,
			ScoreBlue:  m.ScoreBlue,
			ScoreWhite: m.ScoreWhite,
			Blue:       []historyPlayerResponse{},
			White:      []historyPlayerResponse{},
		}
		for _, p := range m.Blue {
			entry.Blue = append(entry.Blue, historyPlayerResponse{
				PlayerID: p.PlayerID, Name: p.Name, IsGuest: p.IsGuest, Goals: p.Goals})
			if p.PlayerID == playerID {
				entry.IsParticipant = true
				entry.MyGoals = p.Goals
			}
		}
		for _, p := range m.White {
			entry.White = append(entry.White, historyPlayerResponse{
				PlayerID: p.PlayerID, Name: p.Name, IsGuest: p.IsGuest, Goals: p.Goals})
			if p.PlayerID == playerID {
				entry.IsParticipant = true
				entry.MyGoals = p.Goals
			}
		}
		resp = append(resp, entry)
	}
	writeJSON(w, http.StatusOK, resp)
}

type setScoreRequest struct {
	ScoreBlue  *int `json:"score_blue"`
	ScoreWhite *int `json:"score_white"`
}

// handleSetMatchScore records a result. Any signed-in player may edit
// the result of a Saturday in history.
//
//	PUT /api/history/{match_date}/score
//	Body: {"score_blue": 5, "score_white": 3}
func (s *Server) handleSetMatchScore(w http.ResponseWriter, r *http.Request) {
	playerID, err := getSessionPlayerID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Not authenticated")
		return
	}
	matchDate := r.PathValue("match_date")
	if _, err := time.Parse("2006-01-02", matchDate); err != nil {
		writeError(w, http.StatusBadRequest, "match_date must be YYYY-MM-DD")
		return
	}
	var req setScoreRequest
	if err := decodeJSON(r, &req); err != nil || req.ScoreBlue == nil || req.ScoreWhite == nil {
		writeError(w, http.StatusBadRequest, "score_blue and score_white are required")
		return
	}
	if *req.ScoreBlue < 0 || *req.ScoreBlue > 99 || *req.ScoreWhite < 0 || *req.ScoreWhite > 99 {
		writeError(w, http.StatusBadRequest, "Scores must be between 0 and 99")
		return
	}
	if err := database.SetMatchScore(matchDate, *req.ScoreBlue, *req.ScoreWhite, playerID); err != nil {
		if errors.Is(err, database.ErrMatchNotDue) {
			writeError(w, http.StatusConflict, "This match enters history after Saturday 19:30")
			return
		}
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "No match in history for that date")
			return
		}
		log.Printf("[History] Error setting score for %s: %v", matchDate, err)
		writeError(w, http.StatusInternalServerError, "Failed to save score")
		return
	}
	log.Printf("[History] %s set score for %s: %d-%d", getPlayerName(playerID), matchDate, *req.ScoreBlue, *req.ScoreWhite)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success":     true,
		"match_date":  matchDate,
		"score_blue":  *req.ScoreBlue,
		"score_white": *req.ScoreWhite,
	})
}

// editTeamMember is one slot in the typo-proof team editor: either a
// registered player chosen by ID from the picker, or an explicit
// name-only guest. Exactly one of the two must be set.
type editTeamMember struct {
	PlayerID  int    `json:"player_id,omitempty"`
	GuestName string `json:"guest_name,omitempty"`
}

type editTeamsRequest struct {
	Blue  []editTeamMember `json:"blue,omitempty"`
	White []editTeamMember `json:"white,omitempty"`
	// Legacy name/ID arrays, still accepted for older clients.
	BlueTeam     []string `json:"blue_team,omitempty"`
	WhiteTeam    []string `json:"white_team,omitempty"`
	BlueTeamIDs  []int    `json:"blue_team_ids,omitempty"`
	WhiteTeamIDs []int    `json:"white_team_ids,omitempty"`
}

// toTeamMembers validates the structured picker payload: every slot is
// exactly one of a player ID or an explicit guest name, no identity
// appears twice across both teams, and both teams are non-empty.
// Player ID existence is validated in database.SaveMatchTeams.
func (req editTeamsRequest) toTeamMembers() (blue, white []database.TeamMember, ok bool) {
	if req.Blue == nil && req.White == nil {
		// Legacy payload: names with optional parallel IDs.
		if len(req.BlueTeam) == 0 || len(req.WhiteTeam) == 0 {
			return nil, nil, false
		}
		return teamMembers(req.BlueTeam, req.BlueTeamIDs),
			teamMembers(req.WhiteTeam, req.WhiteTeamIDs), true
	}
	seen := map[string]bool{}
	convert := func(slots []editTeamMember) ([]database.TeamMember, bool) {
		members := make([]database.TeamMember, 0, len(slots))
		for _, slot := range slots {
			guest := strings.TrimSpace(slot.GuestName)
			switch {
			case slot.PlayerID > 0 && guest == "":
				key := "player:" + strconv.Itoa(slot.PlayerID)
				if seen[key] {
					return nil, false
				}
				seen[key] = true
				members = append(members, database.TeamMember{ID: slot.PlayerID})
			case slot.PlayerID == 0 && guest != "" && len(guest) <= 50:
				key := "guest:" + strings.ToLower(guest)
				if seen[key] {
					return nil, false
				}
				seen[key] = true
				members = append(members, database.TeamMember{Name: guest, Guest: true})
			default:
				return nil, false
			}
		}
		return members, len(members) > 0
	}
	var blueOK, whiteOK bool
	blue, blueOK = convert(req.Blue)
	white, whiteOK = convert(req.White)
	return blue, white, blueOK && whiteOK
}

// handleEditMatchTeams replaces the split of an existing history entry.
// Admin-only (requireAdmin). The result and self-entered goals are
// preserved; there is deliberately no way to add or delete a match here.
//
//	PUT /api/history/{match_date}/teams
//	Body: {"blue": [{"player_id": 1}, {"guest_name": "Friend Yoav"}],
//	       "white": [{"player_id": 2}]}
func (s *Server) handleEditMatchTeams(w http.ResponseWriter, r *http.Request) {
	playerID, err := getSessionPlayerID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Not authenticated")
		return
	}
	matchDate := r.PathValue("match_date")
	if _, err := time.Parse("2006-01-02", matchDate); err != nil {
		writeError(w, http.StatusBadRequest, "match_date must be YYYY-MM-DD")
		return
	}
	var req editTeamsRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	blue, white, ok := req.toTeamMembers()
	if !ok {
		writeError(w, http.StatusBadRequest, "Each slot must be a player or a guest, nobody twice, both teams non-empty")
		return
	}
	exists, err := database.MatchExists(matchDate)
	if err != nil {
		log.Printf("[History] Error checking match %s: %v", matchDate, err)
		writeError(w, http.StatusInternalServerError, "Failed to edit teams")
		return
	}
	if !exists {
		writeError(w, http.StatusNotFound, "No match in history for that date")
		return
	}
	if !database.IsMatchDueAt(matchDate, time.Now()) {
		writeError(w, http.StatusConflict, "This match enters history after Saturday 19:30; edit it through Generate Save/Share until then")
		return
	}
	if err := database.SaveMatchTeams(matchDate, blue, white, playerID); err != nil {
		if errors.Is(err, database.ErrInvalidTeams) {
			writeError(w, http.StatusBadRequest, "Unknown player in teams")
			return
		}
		log.Printf("[History] Error editing teams for %s: %v", matchDate, err)
		writeError(w, http.StatusInternalServerError, "Failed to edit teams")
		return
	}
	log.Printf("[History] %s edited teams for %s (%d blue, %d white)",
		getPlayerName(playerID), matchDate, len(blue), len(white))
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true, "match_date": matchDate,
	})
}

type setMyGoalsRequest struct {
	Goals *int `json:"goals"` // null clears the entry
}

// handleSetMyGoals sets the signed-in player's own goals for a Saturday
// they played in. Guests have no account and cannot enter goals, and
// nobody can enter goals for someone else.
//
//	PUT /api/history/{match_date}/my-goals
//	Body: {"goals": 3}  ({"goals": null} clears)
func (s *Server) handleSetMyGoals(w http.ResponseWriter, r *http.Request) {
	playerID, err := getSessionPlayerID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Not authenticated")
		return
	}
	matchDate := r.PathValue("match_date")
	if _, err := time.Parse("2006-01-02", matchDate); err != nil {
		writeError(w, http.StatusBadRequest, "match_date must be YYYY-MM-DD")
		return
	}
	var req setMyGoalsRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	if req.Goals != nil && (*req.Goals < 0 || *req.Goals > 30) {
		writeError(w, http.StatusBadRequest, "Goals must be between 0 and 30")
		return
	}
	if err := database.SetMyGoals(matchDate, playerID, req.Goals); err != nil {
		if errors.Is(err, database.ErrMatchNotDue) {
			writeError(w, http.StatusConflict, "This match enters history after Saturday 19:30")
			return
		}
		if errors.Is(err, database.ErrNotParticipant) {
			writeError(w, http.StatusForbidden, "You did not play in that match")
			return
		}
		log.Printf("[History] Error setting goals for %s: %v", matchDate, err)
		writeError(w, http.StatusInternalServerError, "Failed to save goals")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true, "match_date": matchDate, "goals": req.Goals,
	})
}

type statsResponse struct {
	PlayerID   int     `json:"player_id"`
	Name       string  `json:"name"`
	Played     int     `json:"played"` // appearances, last 365 days
	Wins       int     `json:"wins"`
	Draws      int     `json:"draws"`
	Losses     int     `json:"losses"`
	Scored     int     `json:"scored_matches"` // appearances with a result
	WinPercent float64 `json:"win_percent"`
	Goals      int     `json:"goals"` // self-entered goals, last 365 days
}

func toStatsResponse(s *database.PlayerStats) statsResponse {
	return statsResponse{
		PlayerID: s.PlayerID, Name: s.Name, Played: s.Played,
		Wins: s.Wins, Draws: s.Draws, Losses: s.Losses,
		Scored: s.Scored, WinPercent: s.WinPercent, Goals: s.Goals,
	}
}

// handleGetMyStats returns the signed-in player's last-365-days record.
//
//	GET /api/stats/me
func (s *Server) handleGetMyStats(w http.ResponseWriter, r *http.Request) {
	playerID, err := getSessionPlayerID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Not authenticated")
		return
	}
	stats, err := database.GetPlayerStats()
	if err != nil {
		log.Printf("[Stats] Error fetching stats: %v", err)
		writeError(w, http.StatusInternalServerError, "Failed to fetch stats")
		return
	}
	me := stats[playerID]
	if me == nil {
		me = &database.PlayerStats{PlayerID: playerID}
	}
	writeJSON(w, http.StatusOK, toStatsResponse(me))
}

// handleGetAllStats returns every player's last-365-days record, most
// appearances first. Admin-only (route wrapped in requireAdmin):
// attendance counts are not shown to regular players.
//
//	GET /api/stats/players
func (s *Server) handleGetAllStats(w http.ResponseWriter, r *http.Request) {
	if _, err := getSessionPlayerID(r); err != nil {
		writeError(w, http.StatusUnauthorized, "Not authenticated")
		return
	}
	stats, err := database.GetPlayerStats()
	if err != nil {
		log.Printf("[Stats] Error fetching stats: %v", err)
		writeError(w, http.StatusInternalServerError, "Failed to fetch stats")
		return
	}
	resp := make([]statsResponse, 0, len(stats))
	for _, st := range stats {
		resp = append(resp, toStatsResponse(st))
	}
	sort.Slice(resp, func(i, j int) bool {
		if resp[i].Played != resp[j].Played {
			return resp[i].Played > resp[j].Played
		}
		return resp[i].Name < resp[j].Name
	})
	writeJSON(w, http.StatusOK, resp)
}
