// Command devseed creates a fresh local SQLite database with fake data
// for the visual-verification harness. See docs/verification.md.
//
// Usage: go run ./cmd/devseed [db-path]   (default ./dev.db)
package main

import (
	"fmt"
	"log"
	"os"

	"friends-football/internal/database"
	"friends-football/internal/devseed"
)

func main() {
	if os.Getenv("DATABASE_URL") != "" {
		log.Fatal("devseed: DATABASE_URL is set; refusing to run anywhere near production")
	}
	// Never load the real players_seed.json into a dev database.
	os.Setenv("SEED_FILE", "no-such-seed-file.json")

	dbPath := "./dev.db"
	if len(os.Args) > 1 {
		dbPath = os.Args[1]
	}
	if err := database.Init(dbPath); err != nil {
		log.Fatalf("devseed: init: %v", err)
	}
	defer database.Close()
	if err := devseed.Seed(); err != nil {
		log.Fatalf("devseed: %v", err)
	}
	fmt.Printf("Seeded %s with fake players, history and a 12-player draft. Dev admin = player 1.\n", dbPath)
}
