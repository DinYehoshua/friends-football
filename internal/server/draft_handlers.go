package server

import (
	"errors"
	"fmt"
	"log"
	"net/http"

	"friends-football/internal/database"
)

// DraftResponse represents the current draft state. The selection is
// player IDs only — guests are player records (PR11).
type DraftResponse struct {
	MatchDate string   `json:"match_date"`
	PlayerIDs []int    `json:"player_ids"`
	BlueTeam  []string `json:"blue_team,omitempty"`
	WhiteTeam []string `json:"white_team,omitempty"`
}

// SaveDraftRequest represents the request to save a draft selection.
type SaveDraftRequest struct {
	PlayerIDs []int `json:"player_ids"`
}

// SaveTeamsRequest represents the request to save teams. Names are kept
// for the draft display; the optional parallel ID arrays (0 = guest /
// resolve by name) let an admin's historical team edit link real player
// records.
type SaveTeamsRequest struct {
	BlueTeam     []string `json:"blue_team"`
	WhiteTeam    []string `json:"white_team"`
	BlueTeamIDs  []int    `json:"blue_team_ids,omitempty"`
	WhiteTeamIDs []int    `json:"white_team_ids,omitempty"`
}

func teamMembers(names []string, ids []int) []database.TeamMember {
	members := make([]database.TeamMember, 0, len(names))
	for i, name := range names {
		m := database.TeamMember{Name: name}
		if i < len(ids) {
			m.ID = ids[i]
		}
		members = append(members, m)
	}
	return members
}

// handleGetCurrentDraft returns the draft for the upcoming Saturday.
//
//	GET /api/draft/current
//	Requires: session cookie
//	Response: {"match_date": "2026-06-27", "player_ids": [1,2,3]}
func (s *Server) handleGetCurrentDraft(w http.ResponseWriter, r *http.Request) {
	playerID, err := getSessionPlayerID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Not authenticated")
		return
	}

	draft, err := database.GetCurrentDraft()
	if err != nil {
		log.Printf("[Draft] Error fetching draft: %v", err)
		writeError(w, http.StatusInternalServerError, "Failed to fetch draft")
		return
	}

	// Return empty state if no draft exists
	if draft == nil {
		log.Printf("[Draft] %s fetched empty draft for %s", getPlayerName(playerID), database.GetUpcomingSaturday())
		writeJSON(w, http.StatusOK, DraftResponse{
			MatchDate: database.GetUpcomingSaturday(),
			PlayerIDs: []int{},
		})
		return
	}

	log.Printf("[Draft] %s fetched draft for %s: %d players, teams saved: %v",
		getPlayerName(playerID), draft.MatchDate, len(draft.PlayerIDs), len(draft.BlueTeam) > 0)

	playerIDs := draft.PlayerIDs
	if playerIDs == nil {
		playerIDs = []int{}
	}
	writeJSON(w, http.StatusOK, DraftResponse{
		MatchDate: draft.MatchDate,
		PlayerIDs: playerIDs,
		BlueTeam:  draft.BlueTeam,
		WhiteTeam: draft.WhiteTeam,
	})
}

// handleSaveCurrentDraft saves the draft for the upcoming Saturday.
//
//	POST /api/draft/current
//	Requires: session cookie
//	Body: {"player_ids": [1,2,3]} (max 12, unique, active players)
//	Response: {"success": true, "match_date": "2026-06-27"}
func (s *Server) handleSaveCurrentDraft(w http.ResponseWriter, r *http.Request) {
	playerID, err := getSessionPlayerID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Not authenticated")
		return
	}

	var req SaveDraftRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	if req.PlayerIDs == nil {
		req.PlayerIDs = []int{}
	}
	if err := validateDraftPlayerIDs(req.PlayerIDs); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	err = database.SaveCurrentDraft(req.PlayerIDs)
	if err != nil {
		log.Printf("[Draft] Error saving draft: %v", err)
		writeError(w, http.StatusInternalServerError, "Failed to save draft")
		return
	}

	matchDate := database.GetUpcomingSaturday()
	log.Printf("[Draft] %s saved draft for %s: %d players",
		getPlayerName(playerID), matchDate, len(req.PlayerIDs))

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success":    true,
		"match_date": matchDate,
	})
}

// handleSaveTeams saves the final team assignments for the upcoming
// Saturday. Admin-only (requireAdmin): only admins save teams. Save and
// admin Share use this endpoint, which atomically updates both the
// weekly draft and the normalized history snapshot; the match becomes
// visible/countable after Saturday 19:30 Israel time.
//
//	POST /api/draft/teams
//	Requires: admin session cookie
//	Body: {"blue_team": ["Player1"], "white_team": ["Player3"], "blue_team_ids": [1], "white_team_ids": [3]}
//	Response: {"success": true, "match_date": "2026-06-27"}
func (s *Server) handleSaveTeams(w http.ResponseWriter, r *http.Request) {
	playerID, err := getSessionPlayerID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Not authenticated")
		return
	}

	var req SaveTeamsRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	err = database.SaveTeams(
		teamMembers(req.BlueTeam, req.BlueTeamIDs),
		teamMembers(req.WhiteTeam, req.WhiteTeamIDs), playerID)
	if err != nil {
		if errors.Is(err, database.ErrInvalidTeams) {
			writeError(w, http.StatusBadRequest, "Both teams need at least one player, or both must be empty to cancel before Saturday 19:30")
			return
		}
		log.Printf("[Draft] Error saving teams: %v", err)
		writeError(w, http.StatusInternalServerError, "Failed to save teams")
		return
	}

	matchDate := database.GetUpcomingSaturday()
	log.Printf("[Draft] %s saved teams for %s: %d blue, %d white",
		getPlayerName(playerID), matchDate, len(req.BlueTeam), len(req.WhiteTeam))

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success":    true,
		"match_date": matchDate,
	})
}

// validateDraftPlayerIDs enforces the shared-draft selection rules: at
// most 12 players, no duplicates, and every ID an existing, non-archived
// player (guests included).
func validateDraftPlayerIDs(playerIDs []int) error {
	if len(playerIDs) > 12 {
		return fmt.Errorf("at most 12 players can be selected")
	}
	seen := make(map[int]bool, len(playerIDs))
	for _, id := range playerIDs {
		if id <= 0 {
			return fmt.Errorf("invalid player id %d", id)
		}
		if seen[id] {
			return fmt.Errorf("player %d is selected more than once", id)
		}
		seen[id] = true
	}
	if len(playerIDs) == 0 {
		return nil
	}
	placeholders, args := database.BuildInClause(playerIDs)
	query := fmt.Sprintf(`SELECT COUNT(*) FROM players
		WHERE archived_at IS NULL AND id IN (%s)`, placeholders)
	var active int
	if err := database.DB.QueryRow(query, args...).Scan(&active); err != nil {
		return fmt.Errorf("failed to validate players")
	}
	if active != len(playerIDs) {
		return fmt.Errorf("every selected player must exist and not be archived")
	}
	return nil
}
