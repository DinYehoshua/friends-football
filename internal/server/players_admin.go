package server

import (
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"strings"

	"friends-football/internal/database"
)

// CreatePlayerRequest is the body of POST /api/admin/players (admin only).
// A guest needs only a name; a regular player also needs a phone number so
// they can claim their account on first sign-in.
type CreatePlayerRequest struct {
	Name    string   `json:"name"`
	Phone   string   `json:"phone,omitempty"`
	Tier    *int     `json:"tier,omitempty"`    // 1=Core, 2=Regular, 3=Occasional, 4=Rare (default 3)
	Skill   *float64 `json:"skill,omitempty"`   // base skill rating 1-10 (default 5)
	Fitness *float64 `json:"fitness,omitempty"` // base fitness rating 1-5 (default 3)
	IsGuest bool     `json:"is_guest,omitempty"`
}

// CreatePlayerResponse is returned with 201 after adding a player.
type CreatePlayerResponse struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Phone   string `json:"phone,omitempty"`
	Tier    int    `json:"tier"`
	IsGuest bool   `json:"is_guest"`
}

// handleCreatePlayer adds a player or guest. Admin-only via requireAdmin.
//
//	POST /api/admin/players
//	Body: {"name": "Guest Name", "is_guest": true}
//	      {"name": "New Player", "phone": "0501234567", "tier": 3}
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

	// Phone: required for regular players, optional for guests. Stored in
	// canonical local form (05XXXXXXXX); claiming matches both formats.
	var phone sql.NullString
	if strings.TrimSpace(req.Phone) != "" {
		normalized, err := normalizePhoneNumber(req.Phone)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid phone number: "+err.Error())
			return
		}
		phone = sql.NullString{String: normalized, Valid: true}
	} else if !req.IsGuest {
		writeError(w, http.StatusBadRequest, "phone is required for a regular player (or mark as guest)")
		return
	}

	// Duplicate name (case-insensitive) -> 409.
	var existingID int
	nameQuery := fmt.Sprintf(`SELECT id FROM players WHERE LOWER(name) = LOWER(%s)`, database.Placeholder(1))
	err := database.DB.QueryRow(nameQuery, name).Scan(&existingID)
	if err == nil {
		writeError(w, http.StatusConflict, fmt.Sprintf("a player named %q already exists", name))
		return
	} else if err != sql.ErrNoRows {
		writeError(w, http.StatusInternalServerError, "failed to check for duplicate name")
		return
	}

	// Duplicate phone (either stored format) -> 409.
	if phone.Valid {
		intlPhone := "+972" + phone.String[1:]
		phoneQuery := fmt.Sprintf(`SELECT id, name FROM players WHERE phone IN (%s, %s)`,
			database.Placeholder(1), database.Placeholder(2))
		var existingName string
		err := database.DB.QueryRow(phoneQuery, phone.String, intlPhone).Scan(&existingID, &existingName)
		if err == nil {
			writeError(w, http.StatusConflict, fmt.Sprintf("phone number already belongs to %s", existingName))
			return
		} else if err != sql.ErrNoRows {
			writeError(w, http.StatusInternalServerError, "failed to check for duplicate phone")
			return
		}
	}

	// Booleans are native in Postgres, 0/1 integers in SQLite.
	boolValue := func(b bool) interface{} {
		if database.ActiveDriver == database.DriverPostgres {
			return b
		}
		if b {
			return 1
		}
		return 0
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
		boolValue(false), tier, boolValue(req.IsGuest)).Scan(&newID)
	if err != nil {
		if isUniqueViolation(err) {
			writeError(w, http.StatusConflict, "a player with this name or phone already exists")
			return
		}
		log.Printf("[CreatePlayer] insert failed: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to add player")
		return
	}

	log.Printf("[CreatePlayer] %s added %s (id=%d, guest=%v)", getPlayerName(adminID), name, newID, req.IsGuest)
	writeJSON(w, http.StatusCreated, CreatePlayerResponse{
		ID:      newID,
		Name:    name,
		Phone:   phone.String,
		Tier:    tier,
		IsGuest: req.IsGuest,
	})
}

func isUniqueViolation(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique") || strings.Contains(msg, "duplicate key")
}
