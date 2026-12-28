package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"friends-football/internal/balancer"
	"friends-football/internal/database"
	"friends-football/internal/parser"
)

// UploadPlayerResponse represents a player in the upload response.
// Unresolved entries keep ID=-1 placeholders so the list stays at 12.
type UploadPlayerResponse struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	IsGuest bool   `json:"is_guest"`
}

// UploadResponse represents the response from chat upload.
type UploadResponse struct {
	Players           []UploadPlayerResponse `json:"players"`
	Unresolved        []UnresolvedResponse   `json:"unresolved,omitempty"`
	RegisteredPlayers []RegisteredPlayer     `json:"registered_players,omitempty"` // Only included when unresolved is not empty
}

// UnresolvedResponse is one extracted entry that was not auto-selected
// (no exact match, or an ambiguous exact match). Candidates are the
// players a human may pick in the "Who is 'X'?" sheet.
type UnresolvedResponse struct {
	Name        string             `json:"name"`
	Index       int                `json:"index"`
	Phone       string             `json:"phone,omitempty"`
	ProfileName string             `json:"profile_name,omitempty"`
	Candidates  []parser.Candidate `json:"candidates"`
}

// RegisteredPlayer represents a player available for alias mapping.
type RegisteredPlayer struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	IsGuest    bool   `json:"is_guest"`
	LastPlayed string `json:"last_played"`
}

const (
	maxScreenshots     = 6
	maxScreenshotBytes = 8 << 20 // 8MB per screenshot
	maxUploadBytes     = 32 << 20
)

var screenshotMIMETypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/webp": true,
}

// validateScreenshot sniffs the real content type (never trusts the
// client-declared type or filename) and enforces the size cap.
func validateScreenshot(data []byte) (string, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("empty screenshot")
	}
	if len(data) > maxScreenshotBytes {
		return "", fmt.Errorf("screenshot over 8MB")
	}
	mime := http.DetectContentType(data)
	if i := strings.IndexByte(mime, ';'); i >= 0 {
		mime = mime[:i]
	}
	if !screenshotMIMETypes[mime] {
		return "", fmt.Errorf("unsupported image type %q (use PNG, JPEG, or WebP)", mime)
	}
	return mime, nil
}

// handleUploadChat processes registration input: either screenshot(s)
// of the WhatsApp registration, or the exported chat zip. Both end in
// the same resolve flow; neither is stored.
//
//	POST /api/admin/upload
//	Content-Type: multipart/form-data
//	Form fields: "screenshots" (1-6 images) OR "chat_file" (the .zip)
//	Response: {"players": [...], "unresolved": [...]}
func (s *Server) handleUploadChat(w http.ResponseWriter, r *http.Request) {
	adminID, _ := getSessionPlayerID(r)
	adminName := getPlayerName(adminID)
	log.Printf("[Upload] %s starting registration upload", adminName)
	start := time.Now()

	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)
	if err := r.ParseMultipartForm(maxUploadBytes); err != nil {
		writeError(w, http.StatusBadRequest, "failed to parse form data")
		return
	}

	// Screenshots path (preferred: quick to take and upload).
	var screenshots []parser.Screenshot
	if r.MultipartForm != nil {
		for _, header := range r.MultipartForm.File["screenshots"] {
			f, err := header.Open()
			if err != nil {
				writeError(w, http.StatusBadRequest, "failed to read screenshot")
				return
			}
			data, err := io.ReadAll(io.LimitReader(f, maxScreenshotBytes+1))
			f.Close()
			if err != nil {
				writeError(w, http.StatusBadRequest, "failed to read screenshot")
				return
			}
			mime, err := validateScreenshot(data)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			screenshots = append(screenshots, parser.Screenshot{MIMEType: mime, Data: data})
		}
	}
	if len(screenshots) > maxScreenshots {
		writeError(w, http.StatusBadRequest, "up to 6 screenshots at a time")
		return
	}

	// Chat-export path (unchanged fallback).
	var chatContent string
	if len(screenshots) == 0 {
		file, _, err := r.FormFile("chat_file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "upload registration screenshots or a chat .zip")
			return
		}
		defer file.Close()
		zipData, err := io.ReadAll(file)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read file")
			return
		}
		chatContent, err = parser.ExtractChatFromZipBytes(zipData)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid zip file: "+err.Error())
			return
		}
		log.Printf("[Upload] Extracted chat content (%d chars)", len(chatContent))
	} else {
		log.Printf("[Upload] %d screenshot(s)", len(screenshots))
	}

	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()

	p, err := parser.New(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to initialize parser: "+err.Error())
		return
	}
	defer p.Close()

	log.Println("[Upload] Calling Gemini API to parse registration...")
	var result *parser.ParseResult
	if len(screenshots) > 0 {
		result, err = p.ParseScreenshotsAndResolve(ctx, screenshots)
	} else {
		result, err = p.ParseAndResolve(ctx, chatContent)
	}
	if err != nil {
		log.Printf("[Upload] Gemini parsing failed: %v", err)
		// Check if it's the AI overloaded error - return clean 503
		if err == parser.ErrAIOverloaded {
			writeError(w, http.StatusServiceUnavailable, "ai_overloaded")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to parse chat: "+err.Error())
		return
	}
	log.Printf("[Upload] Resolved %d players, %d unresolved (took %v)", len(result.Players), len(result.UnresolvedPlayers), time.Since(start))

	// Build response
	response := UploadResponse{
		Players: make([]UploadPlayerResponse, 0, len(result.Players)),
	}

	for _, player := range result.Players {
		response.Players = append(response.Players, UploadPlayerResponse{
			ID:      player.ID,
			Name:    player.Name,
			IsGuest: player.IsGuest,
		})
	}

	for _, unresolved := range result.UnresolvedPlayers {
		candidates := unresolved.Candidates
		if candidates == nil {
			candidates = []parser.Candidate{}
		}
		response.Unresolved = append(response.Unresolved, UnresolvedResponse{
			Name:        unresolved.ExtractedName,
			Index:       unresolved.Index,
			Phone:       unresolved.Phone,
			ProfileName: unresolved.ProfileName,
			Candidates:  candidates,
		})
	}

	// If there are unresolved players, include all registered players for alias mapping
	if len(response.Unresolved) > 0 {
		registeredPlayers, err := getAllRegisteredPlayers()
		if err != nil {
			log.Printf("[Upload] Warning: failed to fetch registered players: %v", err)
		} else {
			response.RegisteredPlayers = registeredPlayers
		}
	}

	writeJSON(w, http.StatusOK, response)
}

// PlayerInput represents a player in the generate teams request.
// Either ID or Name must be provided. If ID > 0, lookup by ID. Otherwise, resolve by name.
// For unrecognized players, Skill and Fitness can be provided to override defaults.
type PlayerInput struct {
	ID      int    `json:"id,omitempty"`
	Name    string `json:"name,omitempty"`
	Skill   *int   `json:"skill,omitempty"`   // Temporary skill (1-10) for unrecognized players
	Fitness *int   `json:"fitness,omitempty"` // Temporary fitness (1-5) for unrecognized players
}

// GenerateTeamsRequest represents the request body for team generation.
// ConsiderFitness is accepted for compatibility but ignored: fitness
// always counts (PR11, the toggle was removed).
type GenerateTeamsRequest struct {
	Players         []PlayerInput `json:"players"`
	ConsiderFitness bool          `json:"consider_fitness"`
}

// TeamPlayerResponse represents a player in a generated team response.
// Ratings are secret: no per-player skill/fitness ever leaves the server.
type TeamPlayerResponse struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	IsGuest bool   `json:"is_guest,omitempty"`
}

// TeamResponse represents a team in the API response (no totals —
// team skill/fitness sums would leak ratings; the balance meters
// expose only integer percentage shares, see balance_handlers.go).
type TeamResponse struct {
	Players []TeamPlayerResponse `json:"players"`
}

// GenerateTeamsResponse represents the response from team generation.
type GenerateTeamsResponse struct {
	Home    TeamResponse `json:"home"`
	Away    TeamResponse `json:"away"`
	Balance TeamsBalance `json:"balance"`
}

// handleGenerateTeams generates balanced teams from 12 players.
// Players can be specified by ID (from upload response) or by name (if admin edited manually).
//
//	POST /api/admin/generate-teams
//	Body: {"players": [{"id": 1}, {"id": 2}, {"name": "Guest Player"}, ...]}
//	Response: {"home": {"players": [...]}, "away": {"players": [...]}}
func (s *Server) handleGenerateTeams(w http.ResponseWriter, r *http.Request) {
	adminID, _ := getSessionPlayerID(r)
	adminName := getPlayerName(adminID)
	log.Printf("[Generate] %s starting team generation", adminName)
	start := time.Now()

	var req GenerateTeamsRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// Validate player count
	if len(req.Players) != 12 {
		writeError(w, http.StatusBadRequest, "We need exactly 12 players. No more, no less!")
		return
	}

	// Step 1: Resolve all players from DB (by ID or name)
	dbPlayers, err := resolvePlayers(req.Players)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Step 2+3: effective ratings (peer averages, else base), shared
	// with the balance meters.
	players, err := effectiveBalancerPlayers(dbPlayers)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to compute ratings: "+err.Error())
		return
	}

	// Step 4: Generate balanced teams. Fitness always counts, whatever
	// the (legacy) consider_fitness flag says.
	// Pair history: final teams of the last due matches, for soft
	// avoidance of repeat pairings. A history read failure must
	// never block generation; log the error only (no cost/pair data
	// in logs, ratings secrecy).
	var history []balancer.MatchTeams
	if recent, herr := database.RecentDueMatchTeams(balancer.HistoryMatches, time.Now()); herr != nil {
		log.Printf("[Generate] pair history unavailable, generating without it: %v", herr)
	} else {
		for _, m := range recent {
			history = append(history, balancer.MatchTeams{WhiteIDs: m.WhiteIDs, BlueIDs: m.BlueIDs})
		}
	}
	result, err := balancer.GenerateTeamsWithHistory(players, true, history, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate teams: "+err.Error())
		return
	}
	log.Printf("[Generate] Teams balanced (took %v)", time.Since(start))

	guestByID := make(map[int]bool, len(dbPlayers))
	for _, p := range dbPlayers {
		guestByID[p.ID] = p.IsGuest
	}
	response := GenerateTeamsResponse{
		Home:    buildTeamResponse(result.Home, guestByID),
		Away:    buildTeamResponse(result.Away, guestByID),
		Balance: teamsBalance(result.Home.Players, result.Away.Players),
	}

	writeJSON(w, http.StatusOK, response)
}

// resolvePlayers converts PlayerInput slice to database.Player slice.
// Players with ID > 0 are fetched by ID; others are resolved by name/nickname.
func resolvePlayers(inputs []PlayerInput) ([]database.Player, error) {
	var result []database.Player
	var idsToFetch []int
	var namesToResolve []struct {
		index int
		name  string
	}

	// Categorize inputs
	for i, input := range inputs {
		if input.ID > 0 {
			idsToFetch = append(idsToFetch, input.ID)
		} else if input.Name != "" {
			namesToResolve = append(namesToResolve, struct {
				index int
				name  string
			}{i, input.Name})
		} else {
			return nil, fmt.Errorf("player at index %d has neither id nor name", i)
		}
	}

	// Fetch players by ID
	var playersByID map[int]database.Player
	if len(idsToFetch) > 0 {
		players, err := database.GetPlayersByIDs(idsToFetch)
		if err != nil {
			return nil, fmt.Errorf("failed to fetch players by ID: %w", err)
		}
		playersByID = make(map[int]database.Player, len(players))
		for _, p := range players {
			playersByID[p.ID] = p
		}
	}

	// Resolve players by name using parser's matching logic
	var resolvedByName map[string]database.Player
	if len(namesToResolve) > 0 {
		names := make([]string, len(namesToResolve))
		for i, n := range namesToResolve {
			names[i] = n.name
		}
		parseResult, err := parser.ResolvePlayersFromDB(names)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve players by name: %w", err)
		}
		resolvedByName = make(map[string]database.Player, len(names))
		for i, p := range parseResult.Players {
			resolvedByName[names[i]] = p
		}
	}

	// Build result in original order
	result = make([]database.Player, len(inputs))
	for i, input := range inputs {
		if input.ID > 0 {
			p, ok := playersByID[input.ID]
			if !ok {
				return nil, fmt.Errorf("player with ID %d not found", input.ID)
			}
			result[i] = p
		} else {
			p := resolvedByName[input.Name]
			if p.ID == -1 {
				// Unresolved - create guest player with provided or default ratings
				skillRating := 5.0
				fitnessRating := 3.0 // Default to Average (3)
				if input.Skill != nil {
					skillRating = float64(*input.Skill)
				}
				if input.Fitness != nil {
					fitnessRating = float64(*input.Fitness)
				}
				result[i] = database.Player{
					ID:                -1,
					Name:              input.Name,
					BaseSkillRating:   skillRating,
					BaseFitnessRating: fitnessRating,
				}
			} else {
				result[i] = p
			}
		}
	}

	return result, nil
}

// buildTeamResponse converts balancer.Team to TeamResponse.
func buildTeamResponse(team balancer.Team, guestByID map[int]bool) TeamResponse {
	players := make([]TeamPlayerResponse, len(team.Players))
	for i, p := range team.Players {
		players[i] = TeamPlayerResponse{
			ID:      p.ID,
			Name:    p.Name,
			IsGuest: guestByID[p.ID],
		}
	}
	return TeamResponse{Players: players}
}

// RecalculateBaseRatingsResponse represents the response from base ratings recalculation.
type RecalculateBaseRatingsResponse struct {
	Success      bool `json:"success"`
	PlayersCount int  `json:"players_updated"`
}

// handleRecalculateBaseRatings triggers a full recalculation of base_skill_rating and
// base_fitness_rating for all players based on their anonymous peer ratings.
//
//	POST /api/admin/recalculate-base-ratings
//	Requires: session cookie (admin only)
//	Response: {"success": true, "players_updated": 15}
func (s *Server) handleRecalculateBaseRatings(w http.ResponseWriter, r *http.Request) {
	adminID, _ := getSessionPlayerID(r)
	adminName := getPlayerName(adminID)
	log.Printf("[Recalculate] %s starting base ratings recalculation", adminName)
	count, err := database.RecalculateAllBaseRatings()
	if err != nil {
		log.Printf("[Recalculate] Failed: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to recalculate ratings: "+err.Error())
		return
	}
	log.Printf("[Recalculate] Updated %d players", count)

	writeJSON(w, http.StatusOK, RecalculateBaseRatingsResponse{
		Success:      true,
		PlayersCount: count,
	})
}

// getAllRegisteredPlayers fetches all players from the database for alias mapping dropdown.
func getAllRegisteredPlayers() ([]RegisteredPlayer, error) {
	query := `SELECT p.id, p.name, p.is_guest,
		       COALESCE((SELECT MAX(m.match_date) FROM match_players mp
		                 JOIN matches m ON m.id = mp.match_id
		                 WHERE mp.player_id = p.id), '')
		FROM players p WHERE p.archived_at IS NULL ORDER BY p.name ASC`
	rows, err := database.DB.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	players := []RegisteredPlayer{}
	for rows.Next() {
		var p RegisteredPlayer
		if err := rows.Scan(&p.ID, &p.Name, &p.IsGuest, &p.LastPlayed); err != nil {
			return nil, err
		}
		if len(p.LastPlayed) > 10 {
			p.LastPlayed = p.LastPlayed[:10]
		}
		players = append(players, p)
	}
	return players, rows.Err()
}

// ResolveAliasRequest represents a single alias resolution in the batch.
type ResolveAliasRequest struct {
	UnresolvedName string `json:"unresolved_name"`
	PlayerID       int    `json:"player_id"` // 0 or -1 means "guest"
	Index          int    `json:"index"`     // Original index in the players list
}

// ResolveAliasesRequest represents the request body for alias resolution.
type ResolveAliasesRequest struct {
	Mappings []ResolveAliasRequest `json:"mappings"`
}

// ResolveAliasesResponse represents the response from alias resolution.
type ResolveAliasesResponse struct {
	Success      bool                   `json:"success"`
	AliasesSaved int                    `json:"aliases_saved"`
	Players      []UploadPlayerResponse `json:"players"` // Updated player list with resolved IDs
}

// handleResolveAliases processes alias mappings from the "Who Are They?" screen.
// For each mapping:
// - If PlayerID > 0: append the unresolved name to that player's nickname_aliases
// - If PlayerID <= 0: treat as guest (no DB change)
//
//	POST /api/admin/resolve-aliases
//	Body: {"mappings": [{"unresolved_name": "יוסי", "player_id": 5, "index": 2}, ...]}
//	Response: {"success": true, "aliases_saved": 2, "players": [...]}
func (s *Server) handleResolveAliases(w http.ResponseWriter, r *http.Request) {
	adminID, _ := getSessionPlayerID(r)
	adminName := getPlayerName(adminID)
	log.Printf("[ResolveAliases] %s starting alias resolution", adminName)

	var req ResolveAliasesRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if len(req.Mappings) == 0 {
		writeJSON(w, http.StatusOK, ResolveAliasesResponse{
			Success:      true,
			AliasesSaved: 0,
			Players:      []UploadPlayerResponse{},
		})
		return
	}

	// Separate mappings into those that need DB update vs guests
	aliasUpdates := make(map[int][]string) // playerID -> list of new aliases
	for _, m := range req.Mappings {
		if m.PlayerID > 0 && m.UnresolvedName != "" {
			aliasUpdates[m.PlayerID] = append(aliasUpdates[m.PlayerID], m.UnresolvedName)
		}
	}

	// Update aliases in database
	aliasesSaved := 0
	if len(aliasUpdates) > 0 {
		count, err := appendPlayerAliases(aliasUpdates)
		if err != nil {
			log.Printf("[ResolveAliases] Failed to save aliases: %v", err)
			writeError(w, http.StatusInternalServerError, "failed to save aliases: "+err.Error())
			return
		}
		aliasesSaved = count
	}

	// Build response with updated player info
	// For mappings with PlayerID > 0, fetch the player's real name
	// For guests (PlayerID <= 0), keep the unresolved name with ID = -1
	playerIDs := make([]int, 0)
	for _, m := range req.Mappings {
		if m.PlayerID > 0 {
			playerIDs = append(playerIDs, m.PlayerID)
		}
	}

	playerMap := make(map[int]database.Player)
	if len(playerIDs) > 0 {
		players, err := database.GetPlayersByIDs(playerIDs)
		if err != nil {
			log.Printf("[ResolveAliases] Warning: failed to fetch player names: %v", err)
		} else {
			for _, p := range players {
				playerMap[p.ID] = p
			}
		}
	}

	// Build result players list
	resultPlayers := make([]UploadPlayerResponse, len(req.Mappings))
	for i, m := range req.Mappings {
		if m.PlayerID > 0 {
			player := playerMap[m.PlayerID]
			name := player.Name
			if name == "" {
				name = m.UnresolvedName // Fallback
			}
			resultPlayers[i] = UploadPlayerResponse{
				ID:      m.PlayerID,
				Name:    name,
				IsGuest: player.IsGuest,
			}
		} else {
			// Guest player
			resultPlayers[i] = UploadPlayerResponse{
				ID:   -1,
				Name: m.UnresolvedName,
			}
		}
	}

	log.Printf("[ResolveAliases] %s saved %d aliases", adminName, aliasesSaved)

	writeJSON(w, http.StatusOK, ResolveAliasesResponse{
		Success:      true,
		AliasesSaved: aliasesSaved,
		Players:      resultPlayers,
	})
}

// appendPlayerAliases appends new aliases to existing players' nickname_aliases JSON arrays.
// Returns the count of players updated.
func appendPlayerAliases(updates map[int][]string) (int, error) {
	tx, err := database.DB.Begin()
	if err != nil {
		return 0, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback()

	count := 0
	for playerID, newAliases := range updates {
		// Get current aliases
		var currentAliasesJSON sql.NullString
		query := fmt.Sprintf(`SELECT nickname_aliases FROM players WHERE id = %s`, database.Placeholder(1))
		err := tx.QueryRow(query, playerID).Scan(&currentAliasesJSON)
		if err != nil {
			return 0, fmt.Errorf("failed to fetch player %d: %w", playerID, err)
		}

		// Parse existing aliases
		var aliases []string
		if currentAliasesJSON.Valid && currentAliasesJSON.String != "" {
			if err := json.Unmarshal([]byte(currentAliasesJSON.String), &aliases); err != nil {
				aliases = []string{} // Start fresh if parse fails
			}
		}

		// Append new aliases (avoid duplicates)
		existingSet := make(map[string]bool)
		for _, a := range aliases {
			existingSet[strings.ToLower(a)] = true
		}
		for _, newAlias := range newAliases {
			if !existingSet[strings.ToLower(newAlias)] {
				aliases = append(aliases, newAlias)
			}
		}

		// Serialize and update
		aliasesJSON, err := json.Marshal(aliases)
		if err != nil {
			return 0, fmt.Errorf("failed to marshal aliases: %w", err)
		}

		updateQuery := fmt.Sprintf(`UPDATE players SET nickname_aliases = %s WHERE id = %s`,
			database.Placeholder(1), database.Placeholder(2))
		if _, err := tx.Exec(updateQuery, string(aliasesJSON), playerID); err != nil {
			return 0, fmt.Errorf("failed to update player %d: %w", playerID, err)
		}
		count++
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("failed to commit transaction: %w", err)
	}

	return count, nil
}
