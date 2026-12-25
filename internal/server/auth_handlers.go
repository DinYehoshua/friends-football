package server

import (
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"friends-football/internal/database"
)

// Session secret key - uses SESSION_SECRET env var for persistence across restarts
var sessionSecret = getSessionSecret()

func getSessionSecret() []byte {
	// Use environment variable if set (recommended for persistence)
	if secret := os.Getenv("SESSION_SECRET"); secret != "" {
		return []byte(secret)
	}
	// Fallback for local development only. This value is public in the repo,
	// so production MUST set SESSION_SECRET; otherwise anyone can forge a
	// session cookie. We keep the fallback (instead of failing startup) so a
	// deploy without the env var does not take the site down, but warn loudly.
	log.Printf("WARNING: SESSION_SECRET is not set - using the public development fallback secret. Set SESSION_SECRET in production!")
	return []byte("friends-football-local-dev-secret-2024")
}

// sessionTokenMaxAge is how long a session token stays valid after issue.
// The cookie is renewed on every successful /api/auth/me, so an active user
// effectively never gets logged out.
const sessionTokenMaxAge = 180 * 24 * time.Hour

// normalizePhoneNumber converts an Israeli phone number to canonical local
// form (05XXXXXXXX). Accepts +972..., 972..., 05... with spaces/dashes.
func normalizePhoneNumber(raw string) (string, error) {
	phone := strings.NewReplacer(" ", "", "-", "", "(", "", ")", "", ".", "").Replace(strings.TrimSpace(raw))
	switch {
	case strings.HasPrefix(phone, "+972"):
		phone = "0" + phone[len("+972"):]
	case strings.HasPrefix(phone, "972") && len(phone) == 12:
		phone = "0" + phone[len("972"):]
	}
	if len(phone) != 10 || phone[0] != '0' {
		return "", fmt.Errorf("phone number must be 10 digits")
	}
	for _, c := range phone {
		if c < '0' || c > '9' {
			return "", fmt.Errorf("phone number must contain only digits")
		}
	}
	return phone, nil
}

// getPlayerByPhone retrieves a player from the database by phone number.
// Numbers may be stored in local (05...) or international (+972...) form,
// so both variants are matched.
func getPlayerByPhone(rawPhone string) (*database.Player, error) {
	phone, err := normalizePhoneNumber(rawPhone)
	if err != nil {
		return nil, err
	}
	intlPhone := "+972" + phone[1:]
	var player database.Player
	query := fmt.Sprintf(`
		SELECT id, name, COALESCE(phone, ''), email, nickname_aliases, base_skill_rating, base_fitness_rating, is_admin, tier
		FROM players WHERE archived_at IS NULL AND phone IN (%s, %s)
	`, database.Placeholder(1), database.Placeholder(2))
	err = database.DB.QueryRow(query, phone, intlPhone).Scan(&player.ID, &player.Name, &player.Phone, &player.Email, &player.NicknameAliases,
		&player.BaseSkillRating, &player.BaseFitnessRating, &player.IsAdmin, &player.Tier)
	if err != nil {
		return nil, err
	}
	return &player, nil
}

// getPlayerName returns the player's name by ID, or "Unknown" if not found.
func getPlayerName(playerID int) string {
	var name string
	query := fmt.Sprintf(`SELECT name FROM players WHERE id = %s`, database.Placeholder(1))
	err := database.DB.QueryRow(query, playerID).Scan(&name)
	if err != nil {
		return "Unknown"
	}
	return name
}

// createSessionToken creates a signed session token containing the player ID.
func createSessionToken(playerID int) string {
	return createSessionTokenAt(playerID, time.Now())
}

func createSessionTokenAt(playerID int, issuedAt time.Time) string {
	data := fmt.Sprintf("%d:%d", playerID, issuedAt.Unix())
	signature := signData(data)
	return base64.URLEncoding.EncodeToString([]byte(data + "." + signature))
}

// setSessionCookie issues a fresh session cookie for the player. It is the
// single place that defines cookie attributes, and is also used to renew
// (roll) the session on every successful /api/auth/me.
func setSessionCookie(w http.ResponseWriter, r *http.Request, playerID int) {
	secure := r.TLS != nil || strings.EqualFold(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]), "https")
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    createSessionToken(playerID),
		Path:     "/",
		MaxAge:   cookieMaxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
	})
}

// signData creates an HMAC signature for the data.
func signData(data string) string {
	h := hmac.New(sha256.New, sessionSecret)
	h.Write([]byte(data))
	return hex.EncodeToString(h.Sum(nil))
}

// validateSessionToken validates and extracts the player ID from a session token.
func validateSessionToken(token string) (int, error) {
	decoded, err := base64.URLEncoding.DecodeString(token)
	if err != nil {
		return 0, fmt.Errorf("invalid token encoding")
	}

	parts := strings.Split(string(decoded), ".")
	if len(parts) != 2 {
		return 0, fmt.Errorf("invalid token format")
	}

	data, signature := parts[0], parts[1]

	// Verify signature
	expectedSig := signData(data)
	if !hmac.Equal([]byte(signature), []byte(expectedSig)) {
		return 0, fmt.Errorf("invalid signature")
	}

	// Extract player ID
	dataParts := strings.Split(data, ":")
	if len(dataParts) != 2 {
		return 0, fmt.Errorf("invalid data format")
	}

	playerID, err := strconv.Atoi(dataParts[0])
	if err != nil {
		return 0, fmt.Errorf("invalid player ID")
	}

	issuedAtUnix, err := strconv.ParseInt(dataParts[1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid issue time")
	}
	issuedAt := time.Unix(issuedAtUnix, 0)
	now := time.Now()
	if issuedAt.After(now.Add(5 * time.Minute)) {
		return 0, fmt.Errorf("token issued in the future")
	}
	if now.Sub(issuedAt) > sessionTokenMaxAge {
		return 0, fmt.Errorf("session expired")
	}

	return playerID, nil
}

// getSessionPlayerID extracts the player ID from the session cookie.
func getSessionPlayerID(r *http.Request) (int, error) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		return 0, fmt.Errorf("no session cookie")
	}
	return validateSessionToken(cookie.Value)
}

// AuthMeResponse represents the response for the /api/auth/me endpoint.
type AuthMeResponse struct {
	PlayerID int    `json:"player_id"`
	Name     string `json:"name"`
	IsAdmin  bool   `json:"is_admin"`
}

// handleAuthMe checks if the user has a valid session and returns their info.
// This allows the frontend to restore login state on page load.
//
//	GET /api/auth/me
//	Requires: session cookie
//	Response: {"player_id": 1, "name": "Omer", "is_admin": false}
func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	playerID, err := getSessionPlayerID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Not authenticated")
		return
	}

	// Get player info
	var name string
	var isAdmin bool
	query := fmt.Sprintf(`SELECT name, is_admin FROM players WHERE id = %s AND archived_at IS NULL`, database.Placeholder(1))
	err = database.DB.QueryRow(query, playerID).Scan(&name, &isAdmin)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Player not found")
		return
	}

	// Rolling renewal: every successful session check extends the session,
	// so active users stay signed in indefinitely.
	setSessionCookie(w, r, playerID)

	writeJSON(w, http.StatusOK, AuthMeResponse{
		PlayerID: playerID,
		Name:     name,
		IsAdmin:  isAdmin,
	})
}

// PlayerResponse represents a player in API responses.
type PlayerResponse struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Tier    int    `json:"tier"`     // 1=Core, 2=Regular, 3=Occasional, 4=Rare
	IsSelf  bool   `json:"is_self"`  // true if this is the logged-in user
	IsGuest bool   `json:"is_guest"` // true for guests added by name only
	// Appearances in the last 365 days (Match History); primary sort
	// key only. Never exposed in the response, to anyone (PR11);
	// sorting uses it server-side. A player's own count is in
	// /api/stats/me.
	Attendance int `json:"-"`
	// PlayedLastMatch: played in the most recent due Saturday match.
	// InCurrentDraft: selected in this week's shared Generate draft.
	// Ratings keeps guests matching either in the main flow and
	// collapses the rest (PR12). Membership only — no counts.
	PlayedLastMatch bool `json:"played_last_match"`
	InCurrentDraft  bool `json:"in_current_draft"`
	// Voter's existing ratings for this player (null if not rated)
	MySkillRating   *int    `json:"my_skill_rating,omitempty"`
	MyFitnessRating *string `json:"my_fitness_rating,omitempty"` // "Low", "Ok", "Good", "Great", "Excellent"
}

// handleGetPlayers returns all players including the logged-in user, with voter's existing ratings.
// The current user is marked with is_self: true.
// Results are sorted by attendance (last 365 days) DESC, then tier ASC,
// then name ASC — regulars first, tier breaks ties (Din, 2026-12-23).
//
//	GET /api/players
//	Requires: session cookie
//	Response: [{"id": 1, "name": "Dan", "tier": 1, "is_self": false, "my_skill_rating": 7, "my_fitness_rating": "Good"}, ...]
func (s *Server) handleGetPlayers(w http.ResponseWriter, r *http.Request) {
	voterID, err := getSessionPlayerID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Not authenticated")
		return
	}

	log.Printf("[Players] %s fetching player list", getPlayerName(voterID))

	attendance, err := database.GetAttendanceCounts()
	if err != nil {
		log.Printf("[Players] Error fetching attendance: %v", err)
		attendance = map[int]int{}
	}

	// Grouping hints for Ratings (PR12): last Saturday's players and
	// this week's draft selection. Failures degrade to "no hint" —
	// the list itself must still load.
	playedLastMatch, err := database.LatestMatchPlayerIDs()
	if err != nil {
		log.Printf("[Players] Error fetching latest match players: %v", err)
		playedLastMatch = map[int]bool{}
	}
	inCurrentDraft := map[int]bool{}
	if draft, err := database.GetCurrentDraft(); err != nil {
		log.Printf("[Players] Error fetching current draft: %v", err)
	} else if draft != nil {
		for _, id := range draft.PlayerIDs {
			inCurrentDraft[id] = true
		}
	}

	query := fmt.Sprintf(`
		SELECT p.id, p.name, p.tier, p.is_guest, ar.skill_rating, ar.fitness_rating
		FROM players p
		LEFT JOIN anonymous_ratings ar ON ar.target_id = p.id AND ar.voter_id = %s
		WHERE p.archived_at IS NULL
	`, database.Placeholder(1))
	rows, err := database.DB.Query(query, voterID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to fetch players")
		return
	}
	defer rows.Close()

	var players []PlayerResponse
	for rows.Next() {
		var p PlayerResponse
		var skillRating, fitnessRating *int
		if err := rows.Scan(&p.ID, &p.Name, &p.Tier, &p.IsGuest, &skillRating, &fitnessRating); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to scan player")
			return
		}
		// Mark if this is the current user
		p.IsSelf = p.ID == voterID
		if skillRating != nil {
			p.MySkillRating = skillRating
		}
		if fitnessRating != nil {
			category := mapFitnessToCategory(*fitnessRating)
			p.MyFitnessRating = &category
		}
		p.Attendance = attendance[p.ID]
		p.PlayedLastMatch = playedLastMatch[p.ID]
		p.InCurrentDraft = inCurrentDraft[p.ID]
		players = append(players, p)
	}
	sort.Slice(players, func(i, j int) bool {
		if players[i].Attendance != players[j].Attendance {
			return players[i].Attendance > players[j].Attendance
		}
		if players[i].Tier != players[j].Tier {
			return players[i].Tier < players[j].Tier
		}
		return players[i].Name < players[j].Name
	})

	if players == nil {
		players = []PlayerResponse{} // Return empty array instead of null
	}

	writeJSON(w, http.StatusOK, players)
}

// mapFitnessToCategory converts fitness integer to category string.
func mapFitnessToCategory(fitness int) string {
	switch fitness {
	case database.FitnessLow:
		return "Low"
	case database.FitnessOk:
		return "Ok"
	case database.FitnessGood:
		return "Good"
	case database.FitnessGreat:
		return "Great"
	case database.FitnessExcellent:
		return "Excellent"
	default:
		return "Ok"
	}
}

// RatingRequest represents a single rating in a batch submission.
type RatingRequest struct {
	TargetID        int    `json:"target_id"`
	SkillRating     int    `json:"skill_rating"`
	FitnessCategory string `json:"fitness_category"` // "Low", "Ok", "Good", "Great", "Excellent"
}

// handleSubmitRatings saves or updates multiple anonymous peer ratings in a single transaction.
//
//	POST /api/ratings
//	Body: [{"target_id": 2, "skill_rating": 8, "fitness_category": "Good"}, ...]
//	Response: {"success": true, "saved_count": 5}
func (s *Server) handleSubmitRatings(w http.ResponseWriter, r *http.Request) {
	voterID, err := getSessionPlayerID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Not authenticated")
		return
	}

	var ratings []RatingRequest
	if err := decodeJSON(r, &ratings); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: expected array of ratings")
		return
	}

	if len(ratings) == 0 {
		writeJSON(w, http.StatusOK, map[string]interface{}{"success": true, "saved_count": 0})
		return
	}

	// Validate all ratings before starting transaction
	for i, req := range ratings {
		if req.TargetID <= 0 {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("rating %d: invalid target_id", i))
			return
		}
		if req.TargetID == voterID {
			writeError(w, http.StatusBadRequest, "Nice try, but you can't rate yourself!")
			return
		}
		if req.SkillRating < 1 || req.SkillRating > 10 {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("rating %d: skill_rating must be between 1 and 10", i))
			return
		}
		if _, err := mapFitnessCategory(req.FitnessCategory); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("rating %d: %s", i, err.Error()))
			return
		}
	}

	// Begin transaction
	tx, err := database.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback()

	// Prepare statement for upserts
	var upsertQuery string
	if database.ActiveDriver == database.DriverPostgres {
		upsertQuery = `
			INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT(voter_id, target_id) DO UPDATE SET
				skill_rating = EXCLUDED.skill_rating,
				fitness_rating = EXCLUDED.fitness_rating
		`
	} else {
		upsertQuery = `
			INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(voter_id, target_id) DO UPDATE SET
				skill_rating = excluded.skill_rating,
				fitness_rating = excluded.fitness_rating
		`
	}
	stmt, err := tx.Prepare(upsertQuery)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to prepare statement")
		return
	}
	defer stmt.Close()

	// Execute all upserts
	for _, req := range ratings {
		fitnessRating, _ := mapFitnessCategory(req.FitnessCategory) // Already validated
		if _, err := stmt.Exec(voterID, req.TargetID, req.SkillRating, fitnessRating); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save rating")
			return
		}
	}

	// Commit transaction
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit ratings")
		return
	}

	log.Printf("[Ratings] %s submitted %d ratings", getPlayerName(voterID), len(ratings))

	writeJSON(w, http.StatusOK, map[string]interface{}{"success": true, "saved_count": len(ratings)})
}

// mapFitnessCategory converts a fitness category string to its integer value.
func mapFitnessCategory(category string) (int, error) {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "low":
		return database.FitnessLow, nil
	case "ok":
		return database.FitnessOk, nil
	case "good":
		return database.FitnessGood, nil
	case "great":
		return database.FitnessGreat, nil
	case "excellent":
		return database.FitnessExcellent, nil
	default:
		return 0, fmt.Errorf("fitness_category must be 'Low', 'Ok', 'Good', 'Great', or 'Excellent'")
	}
}

// ========================================
// Google OAuth / Account Claiming
// ========================================

// GoogleAuthRequest represents the Google sign-in request.
type GoogleAuthRequest struct {
	IDToken string `json:"id_token"`
}

// GoogleAuthResponse represents the Google sign-in response.
type GoogleAuthResponse struct {
	Status      string `json:"status"`                 // "claimed", "needs_claim", "exists"
	PlayerID    int    `json:"player_id,omitempty"`    // Set if already linked or newly claimed
	Name        string `json:"name,omitempty"`         // Player name
	IsAdmin     bool   `json:"is_admin,omitempty"`     // Admin status
	GoogleEmail string `json:"google_email,omitempty"` // Email from Google (for needs_claim)
	GoogleName  string `json:"google_name,omitempty"`  // Name from Google (for display)
	ClaimToken  string `json:"claim_token,omitempty"`  // Temporary token for claim flow
}

// ClaimAccountRequest represents the account claiming request.
type ClaimAccountRequest struct {
	ClaimToken string `json:"claim_token"`
	Phone      string `json:"phone"`
}

// GoogleClaims represents the decoded Google ID token payload (minimal fields).
type GoogleClaims struct {
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	GivenName     string `json:"given_name"`  // First name
	FamilyName    string `json:"family_name"` // Last name
	Sub           string `json:"sub"`         // Google user ID
	Aud           string `json:"aud"`         // Audience (Client ID)
	Iss           string `json:"iss"`         // Issuer
	Exp           int64  `json:"exp"`         // Expiration time (Unix timestamp)
}

// googleClientID is loaded from GOOGLE_CLIENT_ID environment variable.
var googleClientID = os.Getenv("GOOGLE_CLIENT_ID")

// claimTokens stores temporary claim tokens (email -> token -> expiry).
// In production, consider using Redis or a database table.
var claimTokens = make(map[string]claimTokenData)
var claimTokensMu sync.Mutex

func storeClaimToken(token string, data claimTokenData) {
	claimTokensMu.Lock()
	defer claimTokensMu.Unlock()
	claimTokens[token] = data
}

func lookupClaimToken(token string) (claimTokenData, bool) {
	claimTokensMu.Lock()
	defer claimTokensMu.Unlock()
	data, exists := claimTokens[token]
	return data, exists
}

func deleteClaimToken(token string) {
	claimTokensMu.Lock()
	defer claimTokensMu.Unlock()
	delete(claimTokens, token)
}

type claimTokenData struct {
	Email      string
	Name       string
	GivenName  string
	FamilyName string
	ExpiresAt  time.Time
}

// handleGoogleAuth handles Google OAuth sign-in.
//
//	POST /api/auth/google
//	Body: {"id_token": "..."}
//	Response:
//	  - If email already linked: {"status": "exists", "player_id": 1, "name": "Omer", "is_admin": true}
//	  - If email not linked: {"status": "needs_claim", "google_email": "...", "google_name": "...", "claim_token": "..."}
func (s *Server) handleGoogleAuth(w http.ResponseWriter, r *http.Request) {
	var req GoogleAuthRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.IDToken == "" {
		writeError(w, http.StatusBadRequest, "id_token is required")
		return
	}

	// Verify and decode the Google ID token
	claims, err := verifyGoogleIDToken(req.IDToken)
	if err != nil {
		log.Printf("[GoogleAuth] Token verification failed: %v", err)
		writeError(w, http.StatusUnauthorized, "Invalid Google token")
		return
	}

	if !claims.EmailVerified {
		writeError(w, http.StatusUnauthorized, "Email not verified with Google")
		return
	}

	email := strings.ToLower(strings.TrimSpace(claims.Email))

	// Check if this email is already linked to a player
	player, err := getPlayerByEmail(email)
	if err == nil && player != nil {
		// Email already linked - log them in
		setSessionCookie(w, r, player.ID)

		log.Printf("[GoogleAuth] %s logged in via Google", player.Name)

		writeJSON(w, http.StatusOK, GoogleAuthResponse{
			Status:   "exists",
			PlayerID: player.ID,
			Name:     player.Name,
			IsAdmin:  player.IsAdmin,
		})
		return
	}

	// Email not linked - generate a claim token for the linking flow
	claimToken := generateClaimToken()
	storeClaimToken(claimToken, claimTokenData{
		Email:      email,
		Name:       claims.Name,
		GivenName:  claims.GivenName,
		FamilyName: claims.FamilyName,
		ExpiresAt:  time.Now().Add(10 * time.Minute), // Token valid for 10 minutes
	})

	// Clean up expired tokens periodically
	cleanExpiredClaimTokens()

	log.Printf("[GoogleAuth] New Google sign-in, needs claim: %s", email)

	writeJSON(w, http.StatusOK, GoogleAuthResponse{
		Status:      "needs_claim",
		GoogleEmail: email,
		GoogleName:  claims.Name,
		ClaimToken:  claimToken,
	})
}

// handleClaimAccount links a Google account to an existing player profile.
//
//	POST /api/auth/claim
//	Body: {"claim_token": "...", "phone": "0501234567"}
//	Response: {"status": "claimed", "player_id": 1, "name": "Omer", "is_admin": true}
func (s *Server) handleClaimAccount(w http.ResponseWriter, r *http.Request) {
	var req ClaimAccountRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.ClaimToken == "" {
		writeError(w, http.StatusBadRequest, "claim_token is required")
		return
	}

	if req.Phone == "" {
		writeError(w, http.StatusBadRequest, "phone is required")
		return
	}

	// Validate claim token
	tokenData, exists := lookupClaimToken(req.ClaimToken)
	if !exists {
		writeError(w, http.StatusUnauthorized, "Invalid or expired claim token")
		return
	}

	if time.Now().After(tokenData.ExpiresAt) {
		deleteClaimToken(req.ClaimToken)
		writeError(w, http.StatusUnauthorized, "Claim token expired")
		return
	}

	// Normalize phone number to canonical local form (05XXXXXXXX),
	// accepting +972 / 972 prefixes and dashes/spaces.
	phone, err := normalizePhoneNumber(req.Phone)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Phone number must be 10 digits")
		return
	}

	// Find player by phone. Registration is closed: only numbers the admin
	// added in advance can be claimed. An unknown number is rejected and
	// never creates a new player.
	player, err := getPlayerByPhone(phone)
	if err != nil {
		log.Printf("[ClaimAccount] Rejected claim for unknown phone %s (Google: %s)", phone, tokenData.Email)
		writeError(w, http.StatusNotFound, "המספר לא מוכר, פנה לאדמין")
		return
	}

	// CRITICAL SECURITY CHECK: Only allow claim if email is NULL
	if player.Email.Valid && player.Email.String != "" {
		log.Printf("[ClaimAccount] BLOCKED: Attempted hijack - phone %s already has email %s, tried to claim with %s",
			phone, player.Email.String, tokenData.Email)
		writeError(w, http.StatusConflict, "This account is already linked to a different Google account")
		return
	}

	// Link the email to the player
	if err := updatePlayerEmail(player.ID, tokenData.Email); err != nil {
		log.Printf("[ClaimAccount] Failed to update email for player %d: %v", player.ID, err)
		writeError(w, http.StatusInternalServerError, "Failed to link account")
		return
	}

	// Delete the claim token (one-time use)
	deleteClaimToken(req.ClaimToken)

	// Create session
	setSessionCookie(w, r, player.ID)

	log.Printf("[ClaimAccount] %s claimed account with Google: %s", player.Name, tokenData.Email)

	writeJSON(w, http.StatusOK, GoogleAuthResponse{
		Status:   "claimed",
		PlayerID: player.ID,
		Name:     player.Name,
		IsAdmin:  player.IsAdmin,
	})
}

// getPlayerByEmail retrieves a player by email address.
func getPlayerByEmail(email string) (*database.Player, error) {
	var player database.Player
	query := fmt.Sprintf(`
		SELECT id, name, COALESCE(phone, ''), email, nickname_aliases, base_skill_rating, base_fitness_rating, is_admin, tier
		FROM players WHERE archived_at IS NULL AND LOWER(email) = LOWER(%s)
	`, database.Placeholder(1))
	err := database.DB.QueryRow(query, email).Scan(&player.ID, &player.Name, &player.Phone, &player.Email, &player.NicknameAliases,
		&player.BaseSkillRating, &player.BaseFitnessRating, &player.IsAdmin, &player.Tier)
	if err != nil {
		return nil, err
	}
	return &player, nil
}

// updatePlayerEmail sets the email address for a player.
func updatePlayerEmail(playerID int, email string) error {
	query := fmt.Sprintf(`UPDATE players SET email = %s WHERE id = %s`, database.Placeholder(1), database.Placeholder(2))
	_, err := database.DB.Exec(query, email, playerID)
	return err
}

// generateClaimToken creates a random token for the claim flow.
func generateClaimToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		// Fallback to timestamp-based (not ideal but functional)
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return base64.URLEncoding.EncodeToString(b)
}

// cleanExpiredClaimTokens removes expired tokens from memory.
func cleanExpiredClaimTokens() {
	claimTokensMu.Lock()
	defer claimTokensMu.Unlock()
	now := time.Now()
	for token, data := range claimTokens {
		if now.After(data.ExpiresAt) {
			delete(claimTokens, token)
		}
	}
}

// googleCertsURL is Google's JWKS endpoint for ID token signing keys.
const googleCertsURL = "https://www.googleapis.com/oauth2/v3/certs"

var (
	googleKeysMu     sync.Mutex
	googleKeysCache  = make(map[string]*rsa.PublicKey)
	googleKeysExpiry time.Time
)

// googlePublicKeyForKid resolves a Google signing key by kid. It is a var
// so tests can inject a test key instead of calling Google.
var googlePublicKeyForKid = fetchGooglePublicKey

func fetchGooglePublicKey(kid string) (*rsa.PublicKey, error) {
	googleKeysMu.Lock()
	defer googleKeysMu.Unlock()

	if key, ok := googleKeysCache[kid]; ok && time.Now().Before(googleKeysExpiry) {
		return key, nil
	}

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(googleCertsURL)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch Google signing keys: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to fetch Google signing keys: status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("failed to read Google signing keys: %w", err)
	}

	var jwks struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			Alg string `json:"alg"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(body, &jwks); err != nil {
		return nil, fmt.Errorf("failed to parse Google signing keys: %w", err)
	}

	keys := make(map[string]*rsa.PublicKey, len(jwks.Keys))
	for _, k := range jwks.Keys {
		if k.Kty != "RSA" || k.Kid == "" {
			continue
		}
		nBytes, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil {
			continue
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil {
			continue
		}
		e := 0
		for _, b := range eBytes {
			e = e<<8 | int(b)
		}
		if e == 0 {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: e}
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("no usable Google signing keys")
	}
	googleKeysCache = keys
	googleKeysExpiry = time.Now().Add(googleKeysCacheTTL(resp.Header.Get("Cache-Control")))

	key, ok := googleKeysCache[kid]
	if !ok {
		return nil, fmt.Errorf("unknown Google signing key %q", kid)
	}
	return key, nil
}

func googleKeysCacheTTL(cacheControl string) time.Duration {
	for _, part := range strings.Split(cacheControl, ",") {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(part, "max-age=") {
			if secs, err := strconv.Atoi(strings.TrimPrefix(part, "max-age=")); err == nil && secs > 0 {
				return time.Duration(secs) * time.Second
			}
		}
	}
	return time.Hour
}

// verifyGoogleIDToken verifies and decodes a Google ID token.
// It verifies the RS256 signature against Google's JWKS, then validates
// audience (client ID), issuer, and expiration.
func verifyGoogleIDToken(idToken string) (*GoogleClaims, error) {
	// Check that GOOGLE_CLIENT_ID is configured
	if googleClientID == "" {
		return nil, fmt.Errorf("GOOGLE_CLIENT_ID not configured")
	}

	// Google ID tokens are JWTs with 3 parts: header.payload.signature
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("invalid token format")
	}

	// Parse the header to find the signing key
	headerJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("failed to decode header: %w", err)
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
		Typ string `json:"typ"`
	}
	if err := json.Unmarshal(headerJSON, &header); err != nil {
		return nil, fmt.Errorf("failed to parse header: %w", err)
	}
	if header.Alg != "RS256" {
		return nil, fmt.Errorf("unexpected signing algorithm: %s", header.Alg)
	}
	if header.Kid == "" {
		return nil, fmt.Errorf("missing key id in token header")
	}

	// Verify the signature before trusting any claim
	publicKey, err := googlePublicKeyForKid(header.Kid)
	if err != nil {
		return nil, err
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("failed to decode signature: %w", err)
	}
	signingInput := parts[0] + "." + parts[1]
	hashed := sha256.Sum256([]byte(signingInput))
	if err := rsa.VerifyPKCS1v15(publicKey, crypto.SHA256, hashed[:], signature); err != nil {
		return nil, fmt.Errorf("invalid token signature")
	}

	// Decode the payload (middle part) - it's base64url encoded
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("failed to decode payload: %w", err)
	}

	// Parse the JSON payload
	var claims GoogleClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, fmt.Errorf("failed to parse claims: %w", err)
	}

	// CRITICAL: Validate audience matches our Client ID (prevents confused deputy)
	if claims.Aud != googleClientID {
		return nil, fmt.Errorf("invalid audience: token not issued for this application")
	}

	// Validate issuer is Google
	if claims.Iss != "accounts.google.com" && claims.Iss != "https://accounts.google.com" {
		return nil, fmt.Errorf("invalid issuer: %s", claims.Iss)
	}

	// Validate token hasn't expired
	if time.Now().Unix() > claims.Exp {
		return nil, fmt.Errorf("token expired")
	}

	// Validate email is present
	if claims.Email == "" {
		return nil, fmt.Errorf("no email in token")
	}

	return &claims, nil
}
