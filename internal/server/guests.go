package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"friends-football/internal/database"
)

// Guests are real player records (is_guest=true, tier 3) created the
// moment the Add-guest sheet is confirmed (PR11): the ID is the identity,
// so the shared screen, ratings, and history all refer to the same guest.
// Any signed-in user may add or rename a guest; only admins convert a
// guest to a regular player.

// GuestCandidate is an existing player a guest create/rename/conversion
// collided with, returned with 409 so the sheet can ask "Did you mean X?".
type GuestCandidate struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	IsGuest bool   `json:"is_guest"`
}

// CreateGuestRequest is the body of POST /api/guests.
type CreateGuestRequest struct {
	Name    string `json:"name"`
	Skill   *int   `json:"skill,omitempty"`   // 1-10, default 5
	Fitness *int   `json:"fitness,omitempty"` // 1-5, default 2
	Phone   string `json:"phone,omitempty"`
	Alias   string `json:"alias,omitempty"` // e.g. the screenshot name / profile name
	Force   bool   `json:"force,omitempty"` // create despite a name/alias match
}

// GuestResponse is returned after creating/updating/converting a guest.
type GuestResponse struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	IsGuest bool   `json:"is_guest"`
	Tier    int    `json:"tier"`
	Phone   string `json:"phone,omitempty"`
}

// boolValue returns a boolean in the form the active driver stores:
// native bool in Postgres, 0/1 integer in SQLite.
func boolValue(b bool) interface{} {
	if database.ActiveDriver == database.DriverPostgres {
		return b
	}
	if b {
		return 1
	}
	return 0
}

func writeGuestConflict(w http.ResponseWriter, message string, candidates []GuestCandidate) {
	if candidates == nil {
		candidates = []GuestCandidate{}
	}
	writeJSON(w, http.StatusConflict, map[string]interface{}{
		"error":      message,
		"candidates": candidates,
	})
}

// exactPlayerMatches returns active players (excluding excludeID) whose
// name or nickname alias exactly matches any of names (case-insensitive),
// or whose phone matches phone (already normalized, "" for none). The
// second return value reports whether any match was by phone: a phone
// belongs to exactly one person and can never be forced past.
func exactPlayerMatches(names []string, phone string, excludeID int) ([]GuestCandidate, bool, error) {
	wanted := map[string]bool{}
	for _, name := range names {
		if normalized := strings.ToLower(strings.TrimSpace(name)); normalized != "" {
			wanted[normalized] = true
		}
	}

	rows, err := database.DB.Query(`
		SELECT id, name, COALESCE(phone, ''), nickname_aliases, is_guest
		FROM players WHERE archived_at IS NULL`)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	var candidates []GuestCandidate
	phoneConflict := false
	for rows.Next() {
		var c GuestCandidate
		var playerPhone string
		var aliasesJSON sql.NullString
		if err := rows.Scan(&c.ID, &c.Name, &playerPhone, &aliasesJSON, &c.IsGuest); err != nil {
			return nil, false, err
		}
		if c.ID == excludeID {
			continue
		}
		matched := wanted[strings.ToLower(strings.TrimSpace(c.Name))]
		if !matched && aliasesJSON.Valid && aliasesJSON.String != "" {
			var aliases []string
			if err := json.Unmarshal([]byte(aliasesJSON.String), &aliases); err == nil {
				for _, alias := range aliases {
					if wanted[strings.ToLower(strings.TrimSpace(alias))] {
						matched = true
						break
					}
				}
			}
		}
		if phone != "" && playerPhone != "" {
			if normalized, err := normalizePhoneNumber(playerPhone); err == nil && normalized == phone {
				matched = true
				phoneConflict = true
			}
		}
		if matched {
			candidates = append(candidates, c)
		}
	}
	return candidates, phoneConflict, rows.Err()
}

// upsertRating saves voter's anonymous rating of target (insert or update).
func upsertRating(tx *sql.Tx, voterID, targetID, skill, fitness int) error {
	var query string
	if database.ActiveDriver == database.DriverPostgres {
		query = `INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT(voter_id, target_id) DO UPDATE SET
				skill_rating = EXCLUDED.skill_rating,
				fitness_rating = EXCLUDED.fitness_rating`
	} else {
		query = `INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(voter_id, target_id) DO UPDATE SET
				skill_rating = excluded.skill_rating,
				fitness_rating = excluded.fitness_rating`
	}
	_, err := tx.Exec(query, voterID, targetID, skill, fitness)
	return err
}

func validGuestName(w http.ResponseWriter, raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return "", false
	}
	if len([]rune(name)) > 50 {
		writeError(w, http.StatusBadRequest, "name is too long")
		return "", false
	}
	return name, true
}

// handleCreateGuest adds a guest player immediately, with the adder's
// skill/fitness saved as their anonymous rating of the guest.
//
//	POST /api/guests (any signed-in user)
//	Body: {"name": "Moshe", "skill": 6, "fitness": 3, "phone": "050...", "alias": "~Moshe", "force": false}
//	409 {"error": "...", "candidates": [{"id": 1, "name": "...", "is_guest": false}]}
//	when the name/alias/phone exactly matches an existing active player,
//	unless force=true (a phone match can never be forced).
func (s *Server) handleCreateGuest(w http.ResponseWriter, r *http.Request) {
	adderID, _ := getSessionPlayerID(r)

	var req CreateGuestRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	name, ok := validGuestName(w, req.Name)
	if !ok {
		return
	}
	skill := 5
	if req.Skill != nil {
		skill = *req.Skill
	}
	if skill < 1 || skill > 10 {
		writeError(w, http.StatusBadRequest, "skill must be between 1 and 10")
		return
	}
	fitness := 2
	if req.Fitness != nil {
		fitness = *req.Fitness
	}
	if fitness < 1 || fitness > 5 {
		writeError(w, http.StatusBadRequest, "fitness must be between 1 and 5")
		return
	}

	var phone sql.NullString
	if strings.TrimSpace(req.Phone) != "" {
		normalized, err := normalizePhoneNumber(req.Phone)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid phone number: "+err.Error())
			return
		}
		phone = sql.NullString{String: normalized, Valid: true}
	}

	alias := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(req.Alias), "~"))
	if len([]rune(alias)) > 50 {
		writeError(w, http.StatusBadRequest, "alias is too long")
		return
	}
	if strings.EqualFold(alias, name) {
		alias = "" // the name itself needs no alias entry
	}

	// Duplicate guard: an exact name/alias/phone match asks first, so a
	// guest is never silently created on top of an existing player (the
	// Hadar incident). Force creates anyway — except for a phone match.
	candidates, phoneConflict, err := exactPlayerMatches([]string{name, alias}, phone.String, 0)
	if err != nil {
		log.Printf("[CreateGuest] duplicate check failed: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to check for duplicates")
		return
	}
	if len(candidates) > 0 && (phoneConflict || !req.Force) {
		writeGuestConflict(w, fmt.Sprintf("%q may already be in the group", name), candidates)
		return
	}

	var aliasesJSON sql.NullString
	if alias != "" {
		encoded, _ := json.Marshal([]string{alias})
		aliasesJSON = sql.NullString{String: string(encoded), Valid: true}
	}

	tx, err := database.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to add guest")
		return
	}
	defer tx.Rollback()

	insert := fmt.Sprintf(`INSERT INTO players
		(name, phone, nickname_aliases, base_skill_rating, base_fitness_rating, is_admin, tier, is_guest)
		VALUES (%s, %s, %s, %s, %s, %s, 3, %s) RETURNING id`,
		database.Placeholder(1), database.Placeholder(2), database.Placeholder(3),
		database.Placeholder(4), database.Placeholder(5), database.Placeholder(6),
		database.Placeholder(7))
	var guestID int
	err = tx.QueryRow(insert, name, phone, aliasesJSON, float64(skill), float64(fitness),
		boolValue(false), boolValue(true)).Scan(&guestID)
	if err != nil {
		if isUniqueViolation(err) {
			writeGuestConflict(w, "a player with this phone already exists", candidates)
			return
		}
		log.Printf("[CreateGuest] insert failed: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to add guest")
		return
	}
	// The adder's rating counts like any anonymous rating; others refine
	// it in Ratings.
	if err := upsertRating(tx, adderID, guestID, skill, fitness); err != nil {
		log.Printf("[CreateGuest] rating failed: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to add guest")
		return
	}
	if err := tx.Commit(); err != nil {
		log.Printf("[CreateGuest] commit failed: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to add guest")
		return
	}

	log.Printf("[CreateGuest] %s added guest %s (id=%d)", getPlayerName(adderID), name, guestID)
	writeJSON(w, http.StatusCreated, GuestResponse{
		ID: guestID, Name: name, IsGuest: true, Tier: 3, Phone: phone.String,
	})
}

// UpdateGuestRequest is the body of PATCH /api/guests/{id}.
type UpdateGuestRequest struct {
	Name    *string `json:"name,omitempty"`
	Skill   *int    `json:"skill,omitempty"`
	Fitness *int    `json:"fitness,omitempty"`
}

// handleUpdateGuest renames a guest and/or saves the editor's rating of
// them. Any signed-in user may edit a guest (shared screen); the record
// (and its aliases/history) stays the same, only the label changes.
//
//	PATCH /api/guests/{id} (any signed-in user)
//	Body: {"name": "Itamar, friend of David", "skill": 6, "fitness": 3}
func (s *Server) handleUpdateGuest(w http.ResponseWriter, r *http.Request) {
	editorID, _ := getSessionPlayerID(r)
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid guest id")
		return
	}

	var req UpdateGuestRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Skill != nil && (*req.Skill < 1 || *req.Skill > 10) {
		writeError(w, http.StatusBadRequest, "skill must be between 1 and 10")
		return
	}
	if req.Fitness != nil && (*req.Fitness < 1 || *req.Fitness > 5) {
		writeError(w, http.StatusBadRequest, "fitness must be between 1 and 5")
		return
	}

	var currentName string
	var isGuest bool
	var tier int
	var archivedAt sql.NullTime
	query := fmt.Sprintf(`SELECT name, is_guest, tier, archived_at FROM players WHERE id = %s`, database.Placeholder(1))
	err = database.DB.QueryRow(query, id).Scan(&currentName, &isGuest, &tier, &archivedAt)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "guest not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to fetch guest")
		return
	}
	if !isGuest || archivedAt.Valid {
		writeError(w, http.StatusBadRequest, "only an active guest can be edited this way")
		return
	}

	name := currentName
	if req.Name != nil {
		validated, ok := validGuestName(w, *req.Name)
		if !ok {
			return
		}
		name = validated
		if !strings.EqualFold(name, currentName) {
			candidates, _, err := exactPlayerMatches([]string{name}, "", id)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "failed to check for duplicates")
				return
			}
			if len(candidates) > 0 {
				writeGuestConflict(w, fmt.Sprintf("%q may already be in the group", name), candidates)
				return
			}
		}
	}

	tx, err := database.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update guest")
		return
	}
	defer tx.Rollback()

	update := fmt.Sprintf(`UPDATE players SET name = %s WHERE id = %s`,
		database.Placeholder(1), database.Placeholder(2))
	if _, err := tx.Exec(update, name, id); err != nil {
		log.Printf("[UpdateGuest] update failed: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to update guest")
		return
	}

	if req.Skill != nil || req.Fitness != nil {
		// Fill a missing side from the editor's existing rating, else
		// the guest defaults, so the upsert always stores both.
		skill, fitness := 5, 2
		ratingQuery := fmt.Sprintf(`SELECT skill_rating, fitness_rating FROM anonymous_ratings
			WHERE voter_id = %s AND target_id = %s`, database.Placeholder(1), database.Placeholder(2))
		var existingSkill, existingFitness int
		if err := tx.QueryRow(ratingQuery, editorID, id).Scan(&existingSkill, &existingFitness); err == nil {
			skill, fitness = existingSkill, existingFitness
		}
		if req.Skill != nil {
			skill = *req.Skill
		}
		if req.Fitness != nil {
			fitness = *req.Fitness
		}
		if err := upsertRating(tx, editorID, id, skill, fitness); err != nil {
			log.Printf("[UpdateGuest] rating failed: %v", err)
			writeError(w, http.StatusInternalServerError, "failed to update guest")
			return
		}
	}

	if err := tx.Commit(); err != nil {
		log.Printf("[UpdateGuest] commit failed: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to update guest")
		return
	}

	log.Printf("[UpdateGuest] %s edited guest %s (id=%d)", getPlayerName(editorID), name, id)
	writeJSON(w, http.StatusOK, GuestResponse{ID: id, Name: name, IsGuest: true, Tier: tier})
}

// MakeRegularRequest is the body of POST /api/admin/players/{id}/make-regular.
type MakeRegularRequest struct {
	Name  string `json:"name"`
	Phone string `json:"phone"`
	Tier  *int   `json:"tier,omitempty"` // 1-4, default 3
}

// handleMakeRegular converts a guest to a regular player in place: same
// record, history, ratings, and aliases; official name, phone, and tier
// set, is_guest cleared. Admin-only via requireAdmin.
//
//	POST /api/admin/players/{id}/make-regular
//	Body: {"name": "Moshe Levi", "phone": "0501234567", "tier": 2}
func (s *Server) handleMakeRegular(w http.ResponseWriter, r *http.Request) {
	adminID, _ := getSessionPlayerID(r)
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid player id")
		return
	}

	var req MakeRegularRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	name, ok := validGuestName(w, req.Name)
	if !ok {
		return
	}
	if strings.TrimSpace(req.Phone) == "" {
		writeError(w, http.StatusBadRequest, "phone is required")
		return
	}
	phone, err := normalizePhoneNumber(req.Phone)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid phone number: "+err.Error())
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

	var isGuest bool
	var archivedAt sql.NullTime
	query := fmt.Sprintf(`SELECT is_guest, archived_at FROM players WHERE id = %s`, database.Placeholder(1))
	err = database.DB.QueryRow(query, id).Scan(&isGuest, &archivedAt)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "player not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to fetch player")
		return
	}
	if !isGuest || archivedAt.Valid {
		writeError(w, http.StatusBadRequest, "only an active guest can be made regular")
		return
	}

	// Conflicts: the official name/alias or phone already belongs to
	// another active player. (A phone held by an archived player is
	// caught by the unique constraint below.)
	candidates, _, err := exactPlayerMatches([]string{name}, phone, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check for duplicates")
		return
	}
	if len(candidates) > 0 {
		writeGuestConflict(w, fmt.Sprintf("%q may already be in the group", name), candidates)
		return
	}

	update := fmt.Sprintf(`UPDATE players SET name = %s, phone = %s, tier = %s, is_guest = %s WHERE id = %s`,
		database.Placeholder(1), database.Placeholder(2), database.Placeholder(3),
		database.Placeholder(4), database.Placeholder(5))
	if _, err := database.DB.Exec(update, name, phone, tier, boolValue(false), id); err != nil {
		if isUniqueViolation(err) {
			writeGuestConflict(w, "a player with this phone already exists", candidates)
			return
		}
		log.Printf("[MakeRegular] update failed: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to make player regular")
		return
	}

	log.Printf("[MakeRegular] %s made guest %s (id=%d) a regular player", getPlayerName(adminID), name, id)
	writeJSON(w, http.StatusOK, GuestResponse{
		ID: id, Name: name, IsGuest: false, Tier: tier, Phone: phone,
	})
}
