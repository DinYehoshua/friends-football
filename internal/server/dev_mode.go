package server

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"

	"friends-football/internal/database"
)

// Dev mode exists only for the local visual-verification harness
// (docs/verification.md): it lets a developer sign in as a seeded fake
// player without Google, so every screen can be screenshot-tested.
//
// It is deliberately hard to enable anywhere near production. ALL of
// these must hold, checked on every request:
//   - FF_DEV_MODE=1 is set explicitly;
//   - DATABASE_URL is unset (production runs on Neon Postgres);
//   - no Render environment markers are present;
//   - FF_ENV / APP_ENV / NODE_ENV do not say "production";
//   - the request comes from a loopback address.
//
// If any check fails the endpoint behaves as if it does not exist (404).
func devModeEnabled(getenv func(string) string) bool {
	if getenv("FF_DEV_MODE") != "1" {
		return false
	}
	if getenv("DATABASE_URL") != "" {
		return false
	}
	for _, key := range []string{"RENDER", "RENDER_GIT_COMMIT", "RENDER_EXTERNAL_URL", "RENDER_SERVICE_ID"} {
		if getenv(key) != "" {
			return false
		}
	}
	for _, key := range []string{"FF_ENV", "APP_ENV", "NODE_ENV"} {
		if strings.EqualFold(getenv(key), "production") {
			return false
		}
	}
	return true
}

func isLoopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// handleDevLogin signs in as an existing (seeded, fake) player.
// POST /api/dev/login {"player_id": 1} — dev mode only, see above.
func (s *Server) handleDevLogin(w http.ResponseWriter, r *http.Request) {
	if !devModeEnabled(os.Getenv) || !isLoopbackRequest(r) {
		writeError(w, http.StatusNotFound, "Not found")
		return
	}
	var req struct {
		PlayerID int `json:"player_id"`
	}
	if err := decodeJSON(r, &req); err != nil || req.PlayerID <= 0 {
		writeError(w, http.StatusBadRequest, "player_id required")
		return
	}
	var name string
	var isAdmin bool
	query := fmt.Sprintf(`SELECT name, is_admin FROM players WHERE id = %s AND archived_at IS NULL`, database.Placeholder(1))
	if err := database.DB.QueryRow(query, req.PlayerID).Scan(&name, &isAdmin); err != nil {
		writeError(w, http.StatusNotFound, "Player not found")
		return
	}
	log.Printf("[DevMode] local dev login as player %d (%s)", req.PlayerID, name)
	setSessionCookie(w, r, req.PlayerID)
	writeJSON(w, http.StatusOK, AuthMeResponse{PlayerID: req.PlayerID, Name: name, IsAdmin: isAdmin})
}
