package server

import (
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"friends-football/internal/database"
)

// CreatePlayerRequest is the body of POST /api/admin/players (admin only).
// Phone is always required: whoever is added may sign in one day, and the
// phone number is how they claim their account on first sign-in.
type CreatePlayerRequest struct {
	Name    string   `json:"name"`
	Phone   string   `json:"phone,omitempty"`
	Tier    *int     `json:"tier,omitempty"`    // 1=Core, 2=Regular, 3=Occasional, 4=Rare (default 3)
	Skill   *float64 `json:"skill,omitempty"`   // base skill rating 1-10 (default 5)
	Fitness *float64 `json:"fitness,omitempty"` // base fitness rating 1-5 (default 3)
}

// CreatePlayerResponse is returned with 201 after adding a player.
type CreatePlayerResponse struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Phone    string `json:"phone,omitempty"`
	Tier     int    `json:"tier"`
	Restored bool   `json:"restored,omitempty"` // true when an archived player was reactivated
}

// handleCreatePlayer adds a player. Admin-only via requireAdmin.
//
//	POST /api/admin/players
//	Body: {"name": "New Player", "phone": "0501234567", "tier": 3}
func (s *Server) handleCreatePlayer(w http.ResponseWriter, r *http.Request) {
	adminID, _ := getSessionPlayerID(r)

	var req CreatePlayerRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if len([]rune(name)) > 50 {
		writeError(w, http.StatusBadRequest, "name is too long")
		return
	}

	tier := 3
	if req.Tier != nil {
		tier = *req.Tier
	}
	if tier < 1 || tier > 4 {
		writeError(w, http.StatusBadRequest, "tier must be between 1 and 4")
		return
	}

	skill := 5.0
	if req.Skill != nil {
		skill = *req.Skill
	}
	if skill < 1 || skill > 10 {
		writeError(w, http.StatusBadRequest, "skill must be between 1 and 10")
		return
	}

	fitness := 3.0
	if req.Fitness != nil {
		fitness = *req.Fitness
	}
	if fitness < 1 || fitness > 5 {
		writeError(w, http.StatusBadRequest, "fitness must be between 1 and 5")
		return
	}

	// Phone: always required. Stored in canonical local form
	// (05XXXXXXXX); claiming matches both formats.
	if strings.TrimSpace(req.Phone) == "" {
		writeError(w, http.StatusBadRequest, "phone is required")
		return
	}
	normalized, err := normalizePhoneNumber(req.Phone)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid phone number: "+err.Error())
		return
	}
	phone := sql.NullString{String: normalized, Valid: true}

	// A name/phone matching an existing guest must not create a
	// duplicate (or restore over the guest): point the admin at
	// Make regular on that guest record instead (PR11).
	if matches, _, err := exactPlayerMatches([]string{name}, phone.String, 0); err == nil {
		var guestMatches []GuestCandidate
		for _, m := range matches {
			if m.IsGuest {
				guestMatches = append(guestMatches, m)
			}
		}
		if len(guestMatches) > 0 {
			writeJSON(w, http.StatusConflict, map[string]interface{}{
				"error":      fmt.Sprintf("%s is already in the group as a guest — use Make regular on that guest instead of adding a new player", guestMatches[0].Name),
				"guest_id":   guestMatches[0].ID,
				"candidates": guestMatches,
			})
			return
		}
	} else {
		writeError(w, http.StatusInternalServerError, "failed to check for existing guest")
		return
	}

	// Phone first: an archived player with this phone is restored in
	// place (same record, history and ratings linkage preserved)
	// instead of creating a duplicate. Name/tier update to the
	// submitted values; a name clash with a different player is 409.
	{
		intlPhone := "+972" + phone.String[1:]
		phoneQuery := fmt.Sprintf(`SELECT id, name, archived_at FROM players WHERE phone IN (%s, %s)`,
			database.Placeholder(1), database.Placeholder(2))
		var existingID int
		var existingName string
		var archivedAt sql.NullTime
		err := database.DB.QueryRow(phoneQuery, phone.String, intlPhone).Scan(&existingID, &existingName, &archivedAt)
		if err == nil {
			if !archivedAt.Valid {
				writeError(w, http.StatusConflict, fmt.Sprintf("phone number already belongs to %s", existingName))
				return
			}
			nameQuery := fmt.Sprintf(`SELECT id FROM players WHERE LOWER(name) = LOWER(%s) AND id <> %s`,
				database.Placeholder(1), database.Placeholder(2))
			var clashID int
			if err := database.DB.QueryRow(nameQuery, name, existingID).Scan(&clashID); err == nil {
				writeError(w, http.StatusConflict, fmt.Sprintf("a player named %q already exists", name))
				return
			} else if err != sql.ErrNoRows {
				writeError(w, http.StatusInternalServerError, "failed to check for duplicate name")
				return
			}
			update := fmt.Sprintf(`UPDATE players SET archived_at = NULL, name = %s, tier = %s WHERE id = %s`,
				database.Placeholder(1), database.Placeholder(2), database.Placeholder(3))
			if _, err := database.DB.Exec(update, name, tier, existingID); err != nil {
				log.Printf("[CreatePlayer] restore failed: %v", err)
				writeError(w, http.StatusInternalServerError, "failed to restore player")
				return
			}
			log.Printf("[CreatePlayer] %s restored archived player %s (id=%d)", getPlayerName(adminID), name, existingID)
			writeJSON(w, http.StatusCreated, CreatePlayerResponse{
				ID: existingID, Name: name, Phone: phone.String, Tier: tier, Restored: true,
			})
			return
		} else if err != sql.ErrNoRows {
			writeError(w, http.StatusInternalServerError, "failed to check for duplicate phone")
			return
		}
	}

	// Duplicate name (case-insensitive) -> 409.
	var existingID int
	nameQuery := fmt.Sprintf(`SELECT id FROM players WHERE LOWER(name) = LOWER(%s)`, database.Placeholder(1))
	err = database.DB.QueryRow(nameQuery, name).Scan(&existingID)
	if err == nil {
		writeError(w, http.StatusConflict, fmt.Sprintf("a player named %q already exists", name))
		return
	} else if err != sql.ErrNoRows {
		writeError(w, http.StatusInternalServerError, "failed to check for duplicate name")
		return
	}

	insertQuery := fmt.Sprintf(`
		INSERT INTO players (name, phone, base_skill_rating, base_fitness_rating, is_admin, tier, is_guest)
		VALUES (%s, %s, %s, %s, %s, %s, %s)
		RETURNING id`,
		database.Placeholder(1), database.Placeholder(2), database.Placeholder(3),
		database.Placeholder(4), database.Placeholder(5), database.Placeholder(6),
		database.Placeholder(7))
	var newID int
	err = database.DB.QueryRow(insertQuery, name, phone, skill, fitness,
		boolValue(false), tier, boolValue(false)).Scan(&newID)
	if err != nil {
		if isUniqueViolation(err) {
			writeError(w, http.StatusConflict, "a player with this name or phone already exists")
			return
		}
		log.Printf("[CreatePlayer] insert failed: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to add player")
		return
	}

	log.Printf("[CreatePlayer] %s added %s (id=%d)", getPlayerName(adminID), name, newID)
	writeJSON(w, http.StatusCreated, CreatePlayerResponse{
		ID:    newID,
		Name:  name,
		Phone: phone.String,
		Tier:  tier,
	})
}

func isUniqueViolation(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique") || strings.Contains(msg, "duplicate key")
}

// ArchivedPlayer is one row of GET /api/admin/archived-players.
type ArchivedPlayer struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	IsGuest    bool   `json:"is_guest"`
	ArchivedAt string `json:"archived_at,omitempty"`
}

// handleListArchivedPlayers lists archived players for the restore UI.
// Admin-only via requireAdmin.
func (s *Server) handleListArchivedPlayers(w http.ResponseWriter, r *http.Request) {
	rows, err := database.DB.Query(`
		SELECT p.id, p.name, p.archived_at, p.is_guest
		FROM players p WHERE p.archived_at IS NOT NULL ORDER BY p.name ASC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to fetch archived players")
		return
	}
	defer rows.Close()
	players := []ArchivedPlayer{}
	for rows.Next() {
		var p ArchivedPlayer
		var archivedAt sql.NullTime
		if err := rows.Scan(&p.ID, &p.Name, &archivedAt, &p.IsGuest); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to scan archived player")
			return
		}
		if archivedAt.Valid {
			p.ArchivedAt = archivedAt.Time.Format("2006-01-02")
		}
		players = append(players, p)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to fetch archived players")
		return
	}
	writeJSON(w, http.StatusOK, players)
}

// handleArchivePlayer archives a player (soft delete): hidden from
// Ratings/Generate/pickers and unable to sign in, history untouched.
// Admin-only; an admin cannot archive themselves.
func (s *Server) handleArchivePlayer(w http.ResponseWriter, r *http.Request) {
	s.setArchived(w, r, true)
}

// handleRestorePlayer reactivates an archived player. Admin-only.
func (s *Server) handleRestorePlayer(w http.ResponseWriter, r *http.Request) {
	s.setArchived(w, r, false)
}

func (s *Server) setArchived(w http.ResponseWriter, r *http.Request, archive bool) {
	adminID, _ := getSessionPlayerID(r)
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid player id")
		return
	}
	if archive && id == adminID {
		writeError(w, http.StatusBadRequest, "you cannot remove yourself")
		return
	}
	if !archive && r.URL.Query().Get("force") != "1" {
		// Duplicate guard (2026-12-27): creation paths check exact
		// name/alias against active players only, so a record archived
		// while its namesake was created could be restored straight
		// into an active duplicate (the two-Hirsh case). Warn first;
		// force=1 restores anyway — same-name different people are
		// legitimate (the two Omers).
		var name string
		var aliasesJSON sql.NullString
		query := fmt.Sprintf(`SELECT name, nickname_aliases FROM players WHERE id = %s`,
			database.Placeholder(1))
		err := database.DB.QueryRow(query, id).Scan(&name, &aliasesJSON)
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "player not found or already in that state")
			return
		}
		if err != nil {
			log.Printf("[RestorePlayer] load failed: %v", err)
			writeError(w, http.StatusInternalServerError, "failed to restore player")
			return
		}
		names := append([]string{name}, parseAliases(aliasesJSON)...)
		candidates, _, err := exactPlayerMatches(names, "", id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to check for duplicates")
			return
		}
		if len(candidates) > 0 {
			writeGuestConflict(w, fmt.Sprintf(
				"%q is already active in the group — restoring creates a second record with that name",
				candidates[0].Name), candidates)
			return
		}
	}
	var query string
	if archive {
		query = fmt.Sprintf(`UPDATE players SET archived_at = CURRENT_TIMESTAMP
			WHERE id = %s AND archived_at IS NULL`, database.Placeholder(1))
	} else {
		query = fmt.Sprintf(`UPDATE players SET archived_at = NULL
			WHERE id = %s AND archived_at IS NOT NULL`, database.Placeholder(1))
	}
	res, err := database.DB.Exec(query, id)
	if err != nil {
		log.Printf("[ArchivePlayer] update failed: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to update player")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusNotFound, "player not found or already in that state")
		return
	}
	action := "restored"
	if archive {
		action = "archived"
	}
	log.Printf("[ArchivePlayer] %s %s %s (id=%d)", getPlayerName(adminID), action, getPlayerName(id), id)
	writeJSON(w, http.StatusOK, map[string]interface{}{"id": id, "archived": archive})
}
