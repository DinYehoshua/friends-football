// Package server provides the HTTP API for Friends Football.
//
// # API Endpoints
//
// ## Authentication (Google SSO Only)
//
//	POST /api/auth/google
//	  - Login with Google OAuth, sets session cookie if already linked
//	  - Body: {"id_token": "..."}
//	  - Response (linked): {"status": "exists", "player_id": 1, "name": "Omer", "is_admin": false}
//	  - Response (not linked): {"status": "needs_claim", "google_email": "...", "claim_token": "..."}
//
//	POST /api/auth/claim
//	  - Link Google account to existing player profile (one-time setup)
//	  - Body: {"claim_token": "...", "phone": "0501234567"}
//	  - Response: {"status": "claimed", "player_id": 1, "name": "Omer", "is_admin": false}
//
// ## Player Portal
//
//	GET /api/players
//	  - Get all players except the logged-in user (for rating)
//	  - Requires: session cookie
//	  - Response: [{"id": 1, "name": "Dan", ...}, ...]
//
//	POST /api/ratings
//	  - Submit batch of anonymous ratings for players
//	  - Requires: session cookie
//	  - Body: [{"target_id": 2, "skill_rating": 7, "fitness_category": "Good"}, ...]
//	  - fitness_category: "Low" (1), "Ok" (2), "Good" (3), "Great" (4), "Excellent" (5)
//	  - Response: {"success": true, "saved_count": 5}
//
// ## Generate / Upload (any signed-in user)
//
// Despite the /api/admin/ prefix, these are open to every signed-in user.
// Admin-only exceptions: POST /api/admin/players (below), saving teams
// (POST /api/draft/teams) and editing a historical split
// (PUT /api/history/{match_date}/teams).
//
//	POST /api/admin/upload
//	  - Upload WhatsApp chat zip file, parse and extract 12 players
//	  - Requires: session cookie
//	  - Content-Type: multipart/form-data
//	  - Form field: "chat_file" (the .zip file)
//	  - Response: {"players": [...], "unresolved": [...]}
//
//	POST /api/admin/generate-teams
//	  - Generate balanced teams from 12 players (by ID or name)
//	  - Requires: session cookie
//	  - Body: {"players": [{"id": 1}, {"name": "Guest"}, ...], "consider_fitness": true}
//	  - Response: {"home": {...}, "away": {...}, "skill_delta": 0.5, "total_cost": 1.5}
//
//	POST /api/admin/players
//	  - Add a player (admin only, is_admin checked in DB; phone required)
//	  - Body: {"name": "New Player", "phone": "0501234567", "tier": 3}
//	  - Response: 201 {"id": 42, "name": "...", "tier": 3}
//
// ## Match History
//
//	GET /api/history?limit=20&before=YYYY-MM-DD
//	  - Saturday feed, newest first. Teams saved during the week enter
//	    history automatically on Saturday 19:30 Israel time.
//	PUT /api/history/{match_date}/score
//	  - Edit a result (any signed-in player)
//	  - Body: {"score_blue": 5, "score_white": 3}
//	PUT /api/history/{match_date}/teams
//	  - Edit a historical split (admin only)
//	PUT /api/history/{match_date}/my-goals
//	  - Enter your own goals for a match you played in
//	  - Body: {"goals": 3} (null clears)
//
//	POST /api/admin/recalculate-base-ratings
//	  - Recalculate all players' base ratings from anonymous peer ratings
//	  - Requires: session cookie
//	  - Response: {"success": true, "players_updated": 15}
//
// # cURL Examples
//
//	# Get players for rating (requires valid session)
//	curl http://localhost:8080/api/players -b cookies.txt
//
//	# Submit batch ratings
//	curl -X POST http://localhost:8080/api/ratings \
//	  -H "Content-Type: application/json" \
//	  -d '[{"target_id": 2, "skill_rating": 8, "fitness_category": "Good"}]' \
//	  -b cookies.txt
//
//	# Upload chat file
//	curl -X POST http://localhost:8080/api/admin/upload \
//	  -F "chat_file=@WhatsApp Chat.zip" \
//	  -b cookies.txt
//
//	# Generate teams
//	curl -X POST http://localhost:8080/api/admin/generate-teams \
//	  -H "Content-Type: application/json" \
//	  -d '{"players": [{"id":1},{"id":2},{"name":"Guest"},...], "consider_fitness": true}' \
//	  -b cookies.txt
package server

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"friends-football/internal/database"
)

const (
	defaultPort       = ":8080"
	sessionCookieName = "ff_session"
	cookieMaxAge      = 86400 * 180 // 180 days, renewed on every /api/auth/me
)

// Server represents the HTTP server for Friends Football.
type Server struct {
	httpServer  *http.Server
	mux         *http.ServeMux
	staticFiles embed.FS

	// Throttles the history materialization catch-up check.
	materializeMu        sync.Mutex
	lastMaterializeCheck time.Time
}

// Config holds server configuration.
type Config struct {
	Port        string
	StaticFiles embed.FS // Embedded static files from frontend package
}

// New creates a new Server with configured routes.
func New(cfg Config) *Server {
	if cfg.Port == "" {
		cfg.Port = defaultPort
	}

	mux := http.NewServeMux()
	s := &Server{
		mux:         mux,
		staticFiles: cfg.StaticFiles,
		httpServer: &http.Server{
			Addr:         cfg.Port,
			Handler:      mux,
			ReadTimeout:  15 * time.Second,
			WriteTimeout: 45 * time.Second, // Longer timeout for Gemini API calls
			IdleTimeout:  60 * time.Second,
		},
	}

	s.registerRoutes()
	return s
}

// registerRoutes sets up all API routes.
func (s *Server) registerRoutes() {
	// Auth endpoints (Google SSO only)
	s.mux.HandleFunc("POST /api/auth/google", s.handleGoogleAuth)
	s.mux.HandleFunc("POST /api/auth/claim", s.handleClaimAccount)
	s.mux.HandleFunc("GET /api/auth/me", s.handleAuthMe)

	// Player endpoints
	s.mux.HandleFunc("GET /api/players", s.handleGetPlayers)
	s.mux.HandleFunc("POST /api/ratings", s.handleSubmitRatings)

	// Draft endpoints (shared collaborative workspace). Saving teams is
	// admin-only; the draft selection itself stays collaborative.
	s.mux.HandleFunc("GET /api/draft/current", s.handleGetCurrentDraft)
	s.mux.HandleFunc("POST /api/draft/current", s.handleSaveCurrentDraft)
	s.mux.HandleFunc("POST /api/draft/teams", s.requireAdmin(s.handleSaveTeams))

	// Generate/upload endpoints: open to every signed-in user (Din's
	// decision — only adding players and saving/editing teams are
	// admin-only).
	s.mux.HandleFunc("POST /api/admin/upload", s.requireAuth(s.handleUploadChat))
	s.mux.HandleFunc("POST /api/admin/generate-teams", s.requireAuth(s.handleGenerateTeams))
	s.mux.HandleFunc("POST /api/admin/recalculate-base-ratings", s.requireAuth(s.handleRecalculateBaseRatings))
	s.mux.HandleFunc("POST /api/admin/resolve-aliases", s.requireAuth(s.handleResolveAliases))

	// Match History + statistics. Any signed-in player may edit a
	// result and enter their own goals; editing teams is admin-only.
	// There is no add/delete-match endpoint by design.
	s.mux.HandleFunc("GET /api/history", s.handleGetHistory)
	s.mux.HandleFunc("PUT /api/history/{match_date}/score", s.handleSetMatchScore)
	s.mux.HandleFunc("PUT /api/history/{match_date}/teams", s.requireAdmin(s.handleEditMatchTeams))
	s.mux.HandleFunc("PUT /api/history/{match_date}/my-goals", s.handleSetMyGoals)
	s.mux.HandleFunc("GET /api/stats/me", s.handleGetMyStats)
	s.mux.HandleFunc("GET /api/stats/players", s.handleGetAllStats)

	// Admin-only endpoints
	s.mux.HandleFunc("POST /api/admin/players", s.requireAdmin(s.handleCreatePlayer))

	// Health check and deployed-version identification
	s.mux.HandleFunc("GET /health", s.handleHealth)
	s.mux.HandleFunc("GET /version", s.handleVersion)

	// Static files (frontend SPA)
	s.registerStaticFiles()
}

// registerStaticFiles serves embedded static files at root.
func (s *Server) registerStaticFiles() {
	// Get the "static" subdirectory from the embedded FS
	staticFS, err := fs.Sub(s.staticFiles, "static")
	if err != nil {
		log.Printf("Warning: static files not available: %v", err)
		return
	}

	// Serve static files, with index.html as fallback for SPA routing
	fileServer := http.FileServer(http.FS(staticFS))
	s.mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		// Try to serve the requested file
		path := r.URL.Path
		if path == "/" {
			path = "/index.html"
		}

		// Check if file exists
		if _, err := fs.Stat(staticFS, path[1:]); err == nil {
			fileServer.ServeHTTP(w, r)
			return
		}

		// Fallback to index.html for SPA routing
		r.URL.Path = "/"
		fileServer.ServeHTTP(w, r)
	})
}

// requireAuth wraps a handler to require a signed-in user. Most endpoints
// are open to every signed-in friend; see requireAdmin for the exceptions.
func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, err := getSessionPlayerID(r); err != nil {
			writeError(w, http.StatusUnauthorized, "Not authenticated")
			return
		}
		next(w, r)
	}
}

// requireAdmin wraps a handler to enforce admin-only access, checking
// is_admin in the database on every request.
func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		playerID, err := getSessionPlayerID(r)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "Not authenticated")
			return
		}

		var isAdmin bool
		query := fmt.Sprintf(`SELECT is_admin FROM players WHERE id = %s`, database.Placeholder(1))
		if err := database.DB.QueryRow(query, playerID).Scan(&isAdmin); err != nil {
			writeError(w, http.StatusUnauthorized, "Player not found")
			return
		}
		if !isAdmin {
			writeError(w, http.StatusForbidden, "Only admins can do that")
			return
		}

		next(w, r)
	}
}

// Start begins listening for HTTP requests.
func (s *Server) Start() error {
	log.Printf("Starting HTTP server on %s", s.httpServer.Addr)
	if err := s.httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("server error: %w", err)
	}
	return nil
}

// Shutdown gracefully stops the server.
func (s *Server) Shutdown(ctx context.Context) error {
	log.Println("Shutting down HTTP server...")
	return s.httpServer.Shutdown(ctx)
}

// ServeHTTP implements http.Handler for testing.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.catchUpHistory()
	s.mux.ServeHTTP(w, r)
}

// catchUpHistory materializes any Saturday whose 19:30 Israel-time
// cutoff has passed, at most once a minute. This is the catch-up path:
// if the server was asleep at the cutoff, the first request afterwards
// records the match with the correct date and last saved teams. The
// in-server job in main covers the on-time path.
func (s *Server) catchUpHistory() {
	s.materializeMu.Lock()
	defer s.materializeMu.Unlock()
	if time.Since(s.lastMaterializeCheck) < time.Minute {
		return
	}
	s.lastMaterializeCheck = time.Now()
	if _, err := database.MaterializeDueMatches(time.Now()); err != nil {
		log.Printf("[History] Materialization catch-up failed: %v", err)
	}
}

// handleVersion reports which commit is deployed. Render provides
// RENDER_GIT_COMMIT for services deployed from Git.
func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	commit := os.Getenv("RENDER_GIT_COMMIT")
	if commit == "" {
		commit = "unknown"
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"service": "friends-football",
		"commit":  commit,
	})
}

// handleHealth returns server health status.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// writeJSON sends a JSON response.
func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(data); err != nil {
		log.Printf("Error encoding JSON response: %v", err)
	}
}

// writeError sends a JSON error response.
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// decodeJSON decodes JSON request body into v.
func decodeJSON(r *http.Request, v interface{}) error {
	if r.Body == nil {
		return fmt.Errorf("empty request body")
	}
	defer r.Body.Close()
	return json.NewDecoder(r.Body).Decode(v)
}
