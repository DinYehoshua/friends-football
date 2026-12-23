package server

import (
	"database/sql"
	"log"
	"net/http"
	"sort"
	"strconv"
	"time"

	"friends-football/internal/database"
)

// Match History API. Teams saved for a Saturday (POST /api/draft/teams)
// upsert that Saturday's match; admins enter the result afterwards.
// Statistics cover the last 365 days of matches that already happened.

type historyPlayerResponse struct {
	PlayerID int    `json:"player_id,omitempty"`
	Name     string `json:"name"`
	IsGuest  bool   `json:"is_guest,omitempty"`
}

type historyMatchResponse struct {
	MatchDate  string                  `json:"match_date"`
	Status     string                  `json:"status"`
	ScoreBlue  *int                    `json:"score_blue"`
	ScoreWhite *int                    `json:"score_white"`
	Blue       []historyPlayerResponse `json:"blue"`
	White      []historyPlayerResponse `json:"white"`
}

// handleGetHistory returns the Saturday feed, newest first.
//
//	GET /api/history?limit=20&before=YYYY-MM-DD
//	Requires: session cookie
func (s *Server) handleGetHistory(w http.ResponseWriter, r *http.Request) {
	if _, err := getSessionPlayerID(r); err != nil {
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
			entry.Blue = append(entry.Blue, historyPlayerResponse{PlayerID: p.PlayerID, Name: p.Name, IsGuest: p.IsGuest})
		}
		for _, p := range m.White {
			entry.White = append(entry.White, historyPlayerResponse{PlayerID: p.PlayerID, Name: p.Name, IsGuest: p.IsGuest})
		}
		resp = append(resp, entry)
	}
	writeJSON(w, http.StatusOK, resp)
}

type setScoreRequest struct {
	ScoreBlue  *int `json:"score_blue"`
	ScoreWhite *int `json:"score_white"`
}

// handleSetMatchScore records a result. Admin-only (requireAdmin).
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
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "No match saved for that date yet")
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

type statsResponse struct {
	PlayerID   int     `json:"player_id"`
	Name       string  `json:"name"`
	Played     int     `json:"played"` // appearances, last 365 days
	Wins       int     `json:"wins"`
	Draws      int     `json:"draws"`
	Losses     int     `json:"losses"`
	Scored     int     `json:"scored_matches"` // appearances with a result
	WinPercent float64 `json:"win_percent"`
}

func toStatsResponse(s *database.PlayerStats) statsResponse {
	return statsResponse{
		PlayerID: s.PlayerID, Name: s.Name, Played: s.Played,
		Wins: s.Wins, Draws: s.Draws, Losses: s.Losses,
		Scored: s.Scored, WinPercent: s.WinPercent,
	}
}

// handleGetMyStats returns the signed-in player's last-year record.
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

// handleGetAllStats returns every player's last-year record, most
// appearances first.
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

type createPastMatchRequest struct {
	MatchDate  string   `json:"match_date"`
	BlueTeam   []string `json:"blue_team"`
	WhiteTeam  []string `json:"white_team"`
	ScoreBlue  *int     `json:"score_blue"`
	ScoreWhite *int     `json:"score_white"`
}

// handleCreatePastMatch lets an admin enter a past Saturday manually
// (teams by name + optional result), e.g. matches from before history
// existed. Names link only on a unique player match, else guest names.
// Re-entering the same date replaces the lineup (and score if given).
//
//	POST /api/admin/history (admin only)
//	Body: {"match_date":"2026-11-28","blue_team":["Omer"],"white_team":["Dan"],"score_blue":4,"score_white":2}
func (s *Server) handleCreatePastMatch(w http.ResponseWriter, r *http.Request) {
	playerID, err := getSessionPlayerID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Not authenticated")
		return
	}
	var req createPastMatchRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	if _, err := time.Parse("2006-01-02", req.MatchDate); err != nil {
		writeError(w, http.StatusBadRequest, "match_date must be YYYY-MM-DD")
		return
	}
	if req.MatchDate > database.TodayIsrael() {
		writeError(w, http.StatusBadRequest, "match_date cannot be in the future")
		return
	}
	if len(req.BlueTeam) == 0 || len(req.WhiteTeam) == 0 {
		writeError(w, http.StatusBadRequest, "Both teams need at least one player")
		return
	}
	if (req.ScoreBlue == nil) != (req.ScoreWhite == nil) {
		writeError(w, http.StatusBadRequest, "Enter both scores or neither")
		return
	}
	if req.ScoreBlue != nil && (*req.ScoreBlue < 0 || *req.ScoreBlue > 99 || *req.ScoreWhite < 0 || *req.ScoreWhite > 99) {
		writeError(w, http.StatusBadRequest, "Scores must be between 0 and 99")
		return
	}
	if err := database.SaveMatchTeams(req.MatchDate,
		teamMembers(req.BlueTeam, nil), teamMembers(req.WhiteTeam, nil), playerID); err != nil {
		log.Printf("[History] Error creating past match %s: %v", req.MatchDate, err)
		writeError(w, http.StatusInternalServerError, "Failed to save match")
		return
	}
	if req.ScoreBlue != nil {
		if err := database.SetMatchScore(req.MatchDate, *req.ScoreBlue, *req.ScoreWhite, playerID); err != nil {
			log.Printf("[History] Error setting past match score %s: %v", req.MatchDate, err)
			writeError(w, http.StatusInternalServerError, "Match saved, but failed to save score")
			return
		}
	}
	log.Printf("[History] %s entered past match %s (%d blue, %d white)",
		getPlayerName(playerID), req.MatchDate, len(req.BlueTeam), len(req.WhiteTeam))
	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"success": true, "match_date": req.MatchDate,
	})
}
