package database

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	_ "github.com/lib/pq"           // PostgreSQL driver
	_ "github.com/mattn/go-sqlite3" // SQLite driver
)

// DriverType represents the active database driver.
type DriverType string

const (
	DriverSQLite   DriverType = "sqlite3"
	DriverPostgres DriverType = "postgres"
)

// FitnessCategory represents the categorical fitness rating (1-5 scale).
const (
	FitnessLow       = 1 // Low - Struggles with continuous running
	FitnessOk        = 2 // Ok - Standard match pace
	FitnessGood      = 3 // Good - Solid endurance
	FitnessGreat     = 4 // Great - High work rate
	FitnessExcellent = 5 // Excellent - Tireless, peak stamina
)

// DB holds the database connection pool.
var DB *sql.DB

// ActiveDriver tracks which driver is currently in use.
var ActiveDriver DriverType

// sqliteSchema contains the DDL statements for SQLite.
const sqliteSchema = `
-- Main Players Table
CREATE TABLE IF NOT EXISTS players (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    phone TEXT UNIQUE,
    email TEXT UNIQUE,
    nickname_aliases TEXT,
    base_skill_rating REAL DEFAULT 5.0,
    base_fitness_rating REAL DEFAULT 3.0,
    is_admin INTEGER DEFAULT 0,
    tier INTEGER DEFAULT 3,
    is_guest INTEGER DEFAULT 0,
    archived_at TIMESTAMP
);

-- Anonymous Peer Ratings Table
CREATE TABLE IF NOT EXISTS anonymous_ratings (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    voter_id INTEGER REFERENCES players(id),
    target_id INTEGER REFERENCES players(id),
    skill_rating INTEGER CHECK (skill_rating BETWEEN 1 AND 10),
    fitness_rating INTEGER CHECK (fitness_rating BETWEEN 1 AND 5),
    UNIQUE(voter_id, target_id)
);

-- Weekly Draft Table (shared collaborative workspace + match history)
CREATE TABLE IF NOT EXISTS weekly_drafts (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    match_date DATE UNIQUE NOT NULL,
    player_ids TEXT,
    guest_names TEXT, -- legacy (PR11): draft is player IDs only; column kept for migration v6
    status TEXT DEFAULT 'draft',
    blue_team TEXT,
    white_team TEXT,
    score_blue INTEGER,
    score_white INTEGER,
    created_by INTEGER REFERENCES players(id),
    updated_at TEXT DEFAULT CURRENT_TIMESTAMP
);

-- Match History (one row per Saturday; see history.go)
CREATE TABLE IF NOT EXISTS matches (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    match_date TEXT UNIQUE NOT NULL,
    score_blue INTEGER,
    score_white INTEGER,
    status TEXT NOT NULL DEFAULT 'draft',
    created_by INTEGER REFERENCES players(id),
    score_updated_by INTEGER REFERENCES players(id),
    score_updated_at TIMESTAMP,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS match_players (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    match_id INTEGER NOT NULL REFERENCES matches(id),
    player_id INTEGER REFERENCES players(id),
    guest_name TEXT,
    team TEXT NOT NULL CHECK (team IN ('blue','white')),
    goals INTEGER,
    assists INTEGER,
    UNIQUE(match_id, player_id)
);

-- Index for faster lookups by phone number
CREATE INDEX IF NOT EXISTS idx_players_phone ON players(phone);

-- Index for faster rating lookups by target
CREATE INDEX IF NOT EXISTS idx_ratings_target ON anonymous_ratings(target_id);

-- Index for faster draft lookups by date
CREATE INDEX IF NOT EXISTS idx_drafts_date ON weekly_drafts(match_date);
`

// postgresSchema contains the DDL statements for PostgreSQL.
const postgresSchema = `
-- Main Players Table
CREATE TABLE IF NOT EXISTS players (
    id SERIAL PRIMARY KEY,
    name TEXT NOT NULL,
    phone TEXT UNIQUE,
    email TEXT UNIQUE,
    nickname_aliases TEXT,
    base_skill_rating DOUBLE PRECISION DEFAULT 5.0,
    base_fitness_rating DOUBLE PRECISION DEFAULT 3.0,
    is_admin BOOLEAN DEFAULT FALSE,
    tier INTEGER DEFAULT 3,
    is_guest BOOLEAN DEFAULT FALSE,
    archived_at TIMESTAMP
);

-- Anonymous Peer Ratings Table
CREATE TABLE IF NOT EXISTS anonymous_ratings (
    id SERIAL PRIMARY KEY,
    voter_id INTEGER REFERENCES players(id),
    target_id INTEGER REFERENCES players(id),
    skill_rating INTEGER CHECK (skill_rating BETWEEN 1 AND 10),
    fitness_rating INTEGER CHECK (fitness_rating BETWEEN 1 AND 5),
    UNIQUE(voter_id, target_id)
);

-- Weekly Draft Table (shared collaborative workspace + match history)
CREATE TABLE IF NOT EXISTS weekly_drafts (
    id SERIAL PRIMARY KEY,
    match_date DATE UNIQUE NOT NULL,
    player_ids JSONB,
    guest_names JSONB, -- legacy (PR11): draft is player IDs only; column kept for migration v6
    status TEXT DEFAULT 'draft',
    blue_team JSONB,
    white_team JSONB,
    score_blue INTEGER,
    score_white INTEGER,
    created_by INTEGER REFERENCES players(id),
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

-- Match History (one row per Saturday; see history.go)
CREATE TABLE IF NOT EXISTS matches (
    id SERIAL PRIMARY KEY,
    match_date TEXT UNIQUE NOT NULL,
    score_blue INTEGER,
    score_white INTEGER,
    status TEXT NOT NULL DEFAULT 'draft',
    created_by INTEGER REFERENCES players(id),
    score_updated_by INTEGER REFERENCES players(id),
    score_updated_at TIMESTAMP,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS match_players (
    id SERIAL PRIMARY KEY,
    match_id INTEGER NOT NULL REFERENCES matches(id),
    player_id INTEGER REFERENCES players(id),
    guest_name TEXT,
    team TEXT NOT NULL CHECK (team IN ('blue','white')),
    goals INTEGER,
    assists INTEGER,
    UNIQUE(match_id, player_id)
);

-- Index for faster lookups by phone number
CREATE INDEX IF NOT EXISTS idx_players_phone ON players(phone);

-- Index for faster rating lookups by target
CREATE INDEX IF NOT EXISTS idx_ratings_target ON anonymous_ratings(target_id);

-- Index for faster draft lookups by date
CREATE INDEX IF NOT EXISTS idx_drafts_date ON weekly_drafts(match_date);
`

// Player represents a player record from the database.
type Player struct {
	ID                int
	Name              string
	Phone             string
	Email             sql.NullString
	NicknameAliases   sql.NullString
	BaseSkillRating   float64
	BaseFitnessRating float64
	IsAdmin           bool
	Tier              int // 1=Core, 2=Regular, 3=Occasional, 4=Rare
	IsGuest           bool
	LastPlayed        string // YYYY-MM-DD of latest match appearance, "" if none (populated where needed)
}

// Init opens a database connection with automatic driver selection.
// If DATABASE_URL env var is set and starts with postgres://, uses PostgreSQL.
// Otherwise, falls back to SQLite using the provided dbPath.
func Init(dbPath string) error {
	// Check for PostgreSQL connection string
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL != "" && (strings.HasPrefix(databaseURL, "postgres://") || strings.HasPrefix(databaseURL, "postgresql://")) {
		return initPostgres(databaseURL)
	}

	// Fall back to SQLite
	return initSQLite(dbPath)
}

// initPostgres initializes a PostgreSQL connection.
func initPostgres(databaseURL string) error {
	var err error
	ActiveDriver = DriverPostgres

	DB, err = sql.Open("postgres", databaseURL)
	if err != nil {
		return fmt.Errorf("failed to open PostgreSQL database: %w", err)
	}

	// Verify the connection is valid
	if err = DB.Ping(); err != nil {
		return fmt.Errorf("failed to ping PostgreSQL database: %w", err)
	}

	// Run migrations
	if err = migrate(); err != nil {
		return fmt.Errorf("failed to run migrations: %w", err)
	}

	// Seed data if empty
	if err = seedIfEmpty(); err != nil {
		return fmt.Errorf("failed to seed database: %w", err)
	}

	log.Println("PostgreSQL database initialized successfully")
	return nil
}

// initSQLite initializes a SQLite connection.
func initSQLite(dbPath string) error {
	var err error
	ActiveDriver = DriverSQLite

	DB, err = sql.Open("sqlite3", dbPath)
	if err != nil {
		return fmt.Errorf("failed to open SQLite database: %w", err)
	}
	// SQLite allows one writer at a time; a single connection also keeps
	// per-connection pragmas (foreign_keys) and :memory: databases coherent.
	DB.SetMaxOpenConns(1)

	// Verify the connection is valid
	if err = DB.Ping(); err != nil {
		return fmt.Errorf("failed to ping SQLite database: %w", err)
	}

	// Enable foreign key support (disabled by default in SQLite)
	if _, err = DB.Exec("PRAGMA foreign_keys = ON;"); err != nil {
		return fmt.Errorf("failed to enable foreign keys: %w", err)
	}

	// Run migrations
	if err = migrate(); err != nil {
		return fmt.Errorf("failed to run migrations: %w", err)
	}

	// Seed data if empty
	if err = seedIfEmpty(); err != nil {
		return fmt.Errorf("failed to seed database: %w", err)
	}

	log.Println("SQLite database initialized successfully")
	return nil
}

// migrate executes the base DDL (CREATE TABLE IF NOT EXISTS) for the active
// driver, then applies any pending versioned migrations. The base schema
// always describes the current shape for fresh databases; versioned steps
// bring existing databases up to date.
func migrate() error {
	var schema string
	switch ActiveDriver {
	case DriverPostgres:
		schema = postgresSchema
	default:
		schema = sqliteSchema
	}

	if _, err := DB.Exec(schema); err != nil {
		return fmt.Errorf("migration failed: %w", err)
	}
	if err := runVersionedMigrations(); err != nil {
		return err
	}
	log.Printf("Database migrations completed (%s)", ActiveDriver)
	return nil
}

// schemaMigration is one versioned, idempotent schema change. Steps must be
// safe to run against a database that already has the change (e.g. a fresh
// database created from the current base schema).
type schemaMigration struct {
	version int
	name    string
	apply   func(tx *sql.Tx) error
}

// migrations is the ordered list of schema changes beyond the original
// CREATE TABLE IF NOT EXISTS schema. Append new steps; never edit old ones.
var migrations = []schemaMigration{
	{version: 1, name: "players.phone nullable + players.is_guest", apply: migratePlayersGuest},
	{version: 2, name: "matches + match_players with weekly_drafts backfill", apply: migrateMatchHistory},
	{version: 3, name: "seed six recorded past Saturdays", apply: seedPastMatches},
	{version: 4, name: "fill recorded scores for seeded Saturdays backfilled without results", apply: reconcileSeededScores},
	{version: 5, name: "players.archived_at (archive instead of delete)", apply: migratePlayersArchived},
	{version: 6, name: "weekly_drafts.guest_names -> guest player records", apply: migrateDraftGuestNames},
}

// runVersionedMigrations applies pending migrations in order, each in its
// own transaction, recording applied versions in schema_migrations.
func runVersionedMigrations() error {
	if _, err := DB.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		name TEXT NOT NULL,
		applied_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		return fmt.Errorf("failed to create schema_migrations: %w", err)
	}

	for _, m := range migrations {
		var count int
		query := fmt.Sprintf(`SELECT COUNT(*) FROM schema_migrations WHERE version = %s`, Placeholder(1))
		if err := DB.QueryRow(query, m.version).Scan(&count); err != nil {
			return fmt.Errorf("failed to check migration %d: %w", m.version, err)
		}
		if count > 0 {
			continue
		}

		// SQLite table rebuilds need foreign keys off, and the pragma is a
		// no-op inside a transaction, so toggle it around the transaction.
		if ActiveDriver == DriverSQLite {
			if _, err := DB.Exec("PRAGMA foreign_keys = OFF;"); err != nil {
				return fmt.Errorf("migration %d: failed to disable foreign keys: %w", m.version, err)
			}
		}
		err := applyMigration(m)
		if ActiveDriver == DriverSQLite {
			if _, pragmaErr := DB.Exec("PRAGMA foreign_keys = ON;"); pragmaErr != nil && err == nil {
				err = fmt.Errorf("migration %d: failed to re-enable foreign keys: %w", m.version, pragmaErr)
			}
		}
		if err != nil {
			return err
		}
		log.Printf("Applied schema migration %d: %s", m.version, m.name)
	}
	return nil
}

func applyMigration(m schemaMigration) error {
	tx, err := DB.Begin()
	if err != nil {
		return fmt.Errorf("migration %d: failed to begin: %w", m.version, err)
	}
	defer tx.Rollback()

	if err := m.apply(tx); err != nil {
		return fmt.Errorf("migration %d (%s) failed: %w", m.version, m.name, err)
	}
	insert := fmt.Sprintf(`INSERT INTO schema_migrations (version, name) VALUES (%s, %s)`, Placeholder(1), Placeholder(2))
	if _, err := tx.Exec(insert, m.version, m.name); err != nil {
		return fmt.Errorf("migration %d: failed to record: %w", m.version, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migration %d: failed to commit: %w", m.version, err)
	}
	return nil
}

// migratePlayersGuest makes players.phone nullable (guests have no phone)
// and adds players.is_guest.
func migratePlayersGuest(tx *sql.Tx) error {
	if ActiveDriver == DriverPostgres {
		if _, err := tx.Exec(`ALTER TABLE players ALTER COLUMN phone DROP NOT NULL`); err != nil {
			return err
		}
		if _, err := tx.Exec(`ALTER TABLE players ADD COLUMN IF NOT EXISTS is_guest BOOLEAN NOT NULL DEFAULT FALSE`); err != nil {
			return err
		}
		return nil
	}

	// SQLite cannot drop NOT NULL or add a column with all constraints in
	// place, so rebuild the table when the current shape is outdated.
	columns, err := sqliteTableColumns(tx, "players")
	if err != nil {
		return err
	}
	phone, hasPhone := columns["phone"]
	_, hasGuest := columns["is_guest"]
	if hasPhone && !phone.notNull && hasGuest {
		return nil // Fresh database already on the current schema.
	}

	guestExpr := "0"
	if hasGuest {
		guestExpr = "is_guest"
	}
	statements := []string{
		`CREATE TABLE players_new (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			phone TEXT UNIQUE,
			email TEXT UNIQUE,
			nickname_aliases TEXT,
			base_skill_rating REAL DEFAULT 5.0,
			base_fitness_rating REAL DEFAULT 3.0,
			is_admin INTEGER DEFAULT 0,
			tier INTEGER DEFAULT 3,
			is_guest INTEGER DEFAULT 0
		)`,
		fmt.Sprintf(`INSERT INTO players_new
			(id, name, phone, email, nickname_aliases, base_skill_rating, base_fitness_rating, is_admin, tier, is_guest)
			SELECT id, name, phone, email, nickname_aliases, base_skill_rating, base_fitness_rating, is_admin, tier, %s
			FROM players`, guestExpr),
		`DROP TABLE players`,
		`ALTER TABLE players_new RENAME TO players`,
		`CREATE INDEX IF NOT EXISTS idx_players_phone ON players(phone)`,
	}
	// legacy_alter_table keeps other tables' REFERENCES players(id) pointing
	// at "players" instead of being rewritten to "players_new" on rename.
	if _, err := tx.Exec(`PRAGMA legacy_alter_table = ON`); err != nil {
		return err
	}
	for _, stmt := range statements {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`PRAGMA legacy_alter_table = OFF`); err != nil {
		return err
	}
	return nil
}

// migratePlayersArchived adds players.archived_at. Archived players are
// hidden from every active list but their history rows stay untouched;
// NULL means active. Idempotent on both drivers.
func migratePlayersArchived(tx *sql.Tx) error {
	if ActiveDriver == DriverPostgres {
		_, err := tx.Exec(`ALTER TABLE players ADD COLUMN IF NOT EXISTS archived_at TIMESTAMP`)
		return err
	}
	columns, err := sqliteTableColumns(tx, "players")
	if err != nil {
		return err
	}
	if _, ok := columns["archived_at"]; ok {
		return nil
	}
	_, err = tx.Exec(`ALTER TABLE players ADD COLUMN archived_at TIMESTAMP`)
	return err
}

// boolValue returns a boolean in the form the active driver stores:
// native bool in Postgres, 0/1 integer in SQLite.
func boolValue(b bool) interface{} {
	if ActiveDriver == DriverPostgres {
		return b
	}
	if b {
		return 1
	}
	return 0
}

// migrateDraftGuestNames (v6) converts legacy weekly_drafts.guest_names
// name strings into real guest player records (PR11: guests are players
// with is_guest=true, and the draft holds player IDs only). For each
// draft, every guest name reuses an existing active guest with that exact
// name (case-insensitive) or creates one (tier 3, base skill 5 / fitness
// 2, no phone); the guest IDs are appended to player_ids (deduplicated)
// and guest_names is cleared to '[]'. The guest_names column itself stays
// as a legacy column. Idempotent: a second run sees only empty/'[]'/NULL
// guest_names and does nothing. Works on SQLite (TEXT) and Postgres
// (JSONB) via CAST(... AS TEXT) reads and Placeholder binds.
func migrateDraftGuestNames(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT id, CAST(player_ids AS TEXT), CAST(guest_names AS TEXT) FROM weekly_drafts ORDER BY id`)
	if err != nil {
		return err
	}
	type draftRow struct {
		id         int
		playerIDs  sql.NullString
		guestNames sql.NullString
	}
	var drafts []draftRow
	for rows.Next() {
		var d draftRow
		if err := rows.Scan(&d.id, &d.playerIDs, &d.guestNames); err != nil {
			rows.Close()
			return err
		}
		drafts = append(drafts, d)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, d := range drafts {
		var guestNames []string
		if d.guestNames.Valid {
			raw := strings.TrimSpace(d.guestNames.String)
			if raw != "" && raw != "null" {
				if err := json.Unmarshal([]byte(raw), &guestNames); err != nil {
					return fmt.Errorf("draft %d: parse guest_names: %w", d.id, err)
				}
			}
		}
		// Drop blank names; nothing left means already converted (or
		// never had guests) — the idempotent no-op path.
		names := make([]string, 0, len(guestNames))
		for _, name := range guestNames {
			if name = strings.TrimSpace(name); name != "" {
				names = append(names, name)
			}
		}
		if len(names) == 0 {
			continue
		}

		var playerIDs []int
		if d.playerIDs.Valid {
			raw := strings.TrimSpace(d.playerIDs.String)
			if raw != "" && raw != "null" {
				if err := json.Unmarshal([]byte(raw), &playerIDs); err != nil {
					return fmt.Errorf("draft %d: parse player_ids: %w", d.id, err)
				}
			}
		}
		seen := make(map[int]bool, len(playerIDs))
		merged := make([]int, 0, len(playerIDs)+len(names))
		for _, id := range playerIDs {
			if !seen[id] {
				seen[id] = true
				merged = append(merged, id)
			}
		}

		for _, name := range names {
			guestID, err := findOrCreateGuest(tx, name)
			if err != nil {
				return err
			}
			if !seen[guestID] {
				seen[guestID] = true
				merged = append(merged, guestID)
			}
		}

		mergedJSON, err := json.Marshal(merged)
		if err != nil {
			return err
		}
		update := fmt.Sprintf(`UPDATE weekly_drafts SET player_ids = %s, guest_names = %s WHERE id = %s`,
			Placeholder(1), Placeholder(2), Placeholder(3))
		if _, err := tx.Exec(update, string(mergedJSON), "[]", d.id); err != nil {
			return fmt.Errorf("draft %d: %w", d.id, err)
		}
	}
	return nil
}

// findOrCreateGuest returns the ID of an existing active guest with the
// exact name (case-insensitive), creating the guest record if needed.
func findOrCreateGuest(tx *sql.Tx, name string) (int, error) {
	query := fmt.Sprintf(`SELECT id FROM players
		WHERE is_guest = %s AND archived_at IS NULL AND LOWER(name) = LOWER(%s)
		ORDER BY id LIMIT 1`, Placeholder(1), Placeholder(2))
	var id int
	err := tx.QueryRow(query, boolValue(true), name).Scan(&id)
	if err == nil {
		return id, nil
	}
	if err != sql.ErrNoRows {
		return 0, err
	}
	insert := fmt.Sprintf(`INSERT INTO players
		(name, phone, nickname_aliases, base_skill_rating, base_fitness_rating, is_admin, tier, is_guest)
		VALUES (%s, NULL, NULL, 5.0, 2.0, %s, 3, %s) RETURNING id`,
		Placeholder(1), Placeholder(2), Placeholder(3))
	if err := tx.QueryRow(insert, name, boolValue(false), boolValue(true)).Scan(&id); err != nil {
		return 0, fmt.Errorf("create guest %q: %w", name, err)
	}
	return id, nil
}

type sqliteColumn struct {
	notNull bool
}

func sqliteTableColumns(tx *sql.Tx, table string) (map[string]sqliteColumn, error) {
	rows, err := tx.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	columns := make(map[string]sqliteColumn)
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull, pk int
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &defaultValue, &pk); err != nil {
			return nil, err
		}
		columns[name] = sqliteColumn{notNull: notNull != 0}
	}
	return columns, rows.Err()
}

// Close safely closes the database connection.
func Close() error {
	if DB != nil {
		log.Println("Closing database connection")
		return DB.Close()
	}
	return nil
}

// Placeholder returns the correct placeholder syntax for the active driver.
// For SQLite: returns "?"
// For PostgreSQL: returns "$N" where N is the position (1-indexed)
func Placeholder(position int) string {
	if ActiveDriver == DriverPostgres {
		return "$" + strconv.Itoa(position)
	}
	return "?"
}

// BuildPlaceholders returns a comma-separated list of placeholders for N values.
// For SQLite: "?, ?, ?" (for N=3)
// For PostgreSQL: "$1, $2, $3" (for N=3, starting at offset)
func BuildPlaceholders(count, offset int) string {
	placeholders := make([]string, count)
	for i := 0; i < count; i++ {
		placeholders[i] = Placeholder(offset + i + 1)
	}
	return strings.Join(placeholders, ", ")
}

// BuildInClause returns an IN clause with proper placeholders.
// Returns the clause string and updates the args slice.
func BuildInClause(ids []int) (string, []interface{}) {
	args := make([]interface{}, len(ids))
	placeholders := make([]string, len(ids))
	for i, id := range ids {
		args[i] = id
		placeholders[i] = Placeholder(i + 1)
	}
	return strings.Join(placeholders, ", "), args
}

// GetPlayersByIDs retrieves players by their IDs.
func GetPlayersByIDs(ids []int) ([]Player, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	placeholders, args := BuildInClause(ids)
	query := fmt.Sprintf(`SELECT id, name, COALESCE(phone, ''), email, nickname_aliases, base_skill_rating, base_fitness_rating, is_admin, tier, is_guest
	          FROM players WHERE id IN (%s)`, placeholders)

	rows, err := DB.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query players: %w", err)
	}
	defer rows.Close()

	var players []Player
	for rows.Next() {
		var p Player
		if err := rows.Scan(&p.ID, &p.Name, &p.Phone, &p.Email, &p.NicknameAliases, &p.BaseSkillRating, &p.BaseFitnessRating, &p.IsAdmin, &p.Tier, &p.IsGuest); err != nil {
			return nil, fmt.Errorf("failed to scan player: %w", err)
		}
		players = append(players, p)
	}

	return players, rows.Err()
}

// PlayerRatingAvg holds the computed average ratings for a player.
type PlayerRatingAvg struct {
	PlayerID         int
	AvgSkillRating   float64
	AvgFitnessRating float64
	RatingCount      int
}

// ComputeAverageRatings calculates the average anonymous peer ratings for the given player IDs.
// Returns a map of playerID -> PlayerRatingAvg.
func ComputeAverageRatings(playerIDs []int) (map[int]PlayerRatingAvg, error) {
	if len(playerIDs) == 0 {
		return nil, nil
	}

	placeholders, args := BuildInClause(playerIDs)
	query := fmt.Sprintf(`SELECT target_id, AVG(skill_rating), AVG(fitness_rating), COUNT(*)
	          FROM anonymous_ratings WHERE target_id IN (%s) GROUP BY target_id`, placeholders)

	rows, err := DB.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query average ratings: %w", err)
	}
	defer rows.Close()

	result := make(map[int]PlayerRatingAvg)
	for rows.Next() {
		var avg PlayerRatingAvg
		if err := rows.Scan(&avg.PlayerID, &avg.AvgSkillRating, &avg.AvgFitnessRating, &avg.RatingCount); err != nil {
			return nil, fmt.Errorf("failed to scan average rating: %w", err)
		}
		result[avg.PlayerID] = avg
	}

	return result, rows.Err()
}

// RecalculateAllBaseRatings computes the average anonymous ratings for ALL players
// who have received at least one rating and updates their base_skill_rating and
// base_fitness_rating columns. Returns the count of players updated.
func RecalculateAllBaseRatings() (int, error) {
	// Get all averages grouped by target_id
	query := `SELECT target_id, AVG(skill_rating), AVG(fitness_rating)
	          FROM anonymous_ratings GROUP BY target_id`

	rows, err := DB.Query(query)
	if err != nil {
		return 0, fmt.Errorf("failed to query average ratings: %w", err)
	}
	defer rows.Close()

	type avgRating struct {
		targetID   int
		avgSkill   float64
		avgFitness float64
	}
	var averages []avgRating

	for rows.Next() {
		var avg avgRating
		if err := rows.Scan(&avg.targetID, &avg.avgSkill, &avg.avgFitness); err != nil {
			return 0, fmt.Errorf("failed to scan average rating: %w", err)
		}
		averages = append(averages, avg)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("error iterating ratings: %w", err)
	}

	if len(averages) == 0 {
		return 0, nil // No ratings to sync
	}

	// Begin transaction for batch update
	tx, err := DB.Begin()
	if err != nil {
		return 0, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback()

	// Build update query with proper placeholders
	updateQuery := fmt.Sprintf(`UPDATE players SET base_skill_rating = %s, base_fitness_rating = %s WHERE id = %s`,
		Placeholder(1), Placeholder(2), Placeholder(3))

	stmt, err := tx.Prepare(updateQuery)
	if err != nil {
		return 0, fmt.Errorf("failed to prepare update statement: %w", err)
	}
	defer stmt.Close()

	for _, avg := range averages {
		if _, err := stmt.Exec(avg.avgSkill, avg.avgFitness, avg.targetID); err != nil {
			return 0, fmt.Errorf("failed to update player %d: %w", avg.targetID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("failed to commit transaction: %w", err)
	}

	log.Printf("Recalculated base ratings for %d players", len(averages))
	return len(averages), nil
}

// SeedPlayer represents a player in the seed JSON file.
// Note: base_skill_rating and base_fitness_rating are omitted;
// they use schema defaults (5.0 and 2.0 respectively).
type SeedPlayer struct {
	Name            string   `json:"name"`
	Phone           string   `json:"phone"`
	NicknameAliases []string `json:"nickname_aliases,omitempty"`
	IsAdmin         bool     `json:"is_admin"`
	Tier            int      `json:"tier"`
}

// seedIfEmpty checks if the players table is empty and seeds it from players_seed.json if found.
func seedIfEmpty() error {
	var count int
	err := DB.QueryRow("SELECT COUNT(*) FROM players").Scan(&count)
	if err != nil {
		return fmt.Errorf("failed to count players: %w", err)
	}

	if count > 0 {
		log.Printf("Database already has %d players, skipping seed", count)
		return nil
	}

	// Try to load seed file
	seedPath := os.Getenv("SEED_FILE")
	if seedPath == "" {
		seedPath = "players_seed.json"
	}

	data, err := os.ReadFile(seedPath)
	if err != nil {
		if os.IsNotExist(err) {
			log.Println("No seed file found, skipping database seeding")
			return nil
		}
		return fmt.Errorf("failed to read seed file: %w", err)
	}

	var players []SeedPlayer
	if err := json.Unmarshal(data, &players); err != nil {
		return fmt.Errorf("failed to parse seed file: %w", err)
	}

	if len(players) == 0 {
		log.Println("Seed file is empty, skipping database seeding")
		return nil
	}

	// Begin transaction for bulk insert
	tx, err := DB.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin seed transaction: %w", err)
	}
	defer tx.Rollback()

	// Build insert query with proper placeholders
	// Note: base_skill_rating and base_fitness_rating use schema defaults (5.0 and 2.0)
	insertQuery := fmt.Sprintf(`INSERT INTO players (name, phone, nickname_aliases, is_admin, tier)
		VALUES (%s, %s, %s, %s, %s)`,
		Placeholder(1), Placeholder(2), Placeholder(3), Placeholder(4), Placeholder(5))

	stmt, err := tx.Prepare(insertQuery)
	if err != nil {
		return fmt.Errorf("failed to prepare seed insert: %w", err)
	}
	defer stmt.Close()

	for _, p := range players {
		var aliasesJSON sql.NullString
		if len(p.NicknameAliases) > 0 {
			aliasBytes, _ := json.Marshal(p.NicknameAliases)
			aliasesJSON = sql.NullString{String: string(aliasBytes), Valid: true}
		}

		// Handle is_admin based on driver
		var isAdmin interface{}
		if ActiveDriver == DriverPostgres {
			isAdmin = p.IsAdmin // PostgreSQL accepts bool directly
		} else {
			if p.IsAdmin {
				isAdmin = 1
			} else {
				isAdmin = 0
			}
		}

		if _, err := stmt.Exec(p.Name, p.Phone, aliasesJSON, isAdmin, p.Tier); err != nil {
			return fmt.Errorf("failed to insert player %s: %w", p.Name, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit seed transaction: %w", err)
	}

	log.Printf("Seeded database with %d players from %s", len(players), seedPath)
	return nil
}

// WeeklyDraft represents a shared draft for the upcoming match. The
// selection is player IDs only (guests are player records too, PR11);
// the legacy guest_names column is no longer read or written here.
type WeeklyDraft struct {
	ID        int
	MatchDate string   // YYYY-MM-DD format
	PlayerIDs []int    // Selected player IDs (guests included)
	BlueTeam  []string // Saved blue team player names
	WhiteTeam []string // Saved white team player names
	UpdatedAt string
}

// GetUpcomingSaturday returns the date of the upcoming Saturday.
// The week resets on Sunday at 06:00 AM Israel time (IDT = UTC+3).
// - If it's Sunday before 06:00 AM IDT, target is the previous Saturday.
// - If it's Sunday at/after 06:00 AM IDT, target is the next Saturday.
func GetUpcomingSaturday() string {
	return UpcomingSaturdayAt(time.Now())
}

// UpcomingSaturdayAt is GetUpcomingSaturday for a supplied time, so the
// Saturday cutoff behavior can be tested deterministically.
func UpcomingSaturdayAt(now time.Time) string {
	// Israel time zone (IDT = UTC+3, IST = UTC+2 in winter)
	israelTZ, err := time.LoadLocation("Asia/Jerusalem")
	if err != nil {
		// Fallback to UTC+3 if timezone not available
		israelTZ = time.FixedZone("IDT", 3*60*60)
	}

	now = now.In(israelTZ)
	weekday := now.Weekday()

	// Calculate days until Saturday
	var daysUntilSaturday int
	if weekday == time.Saturday {
		// It's Saturday - target is today
		daysUntilSaturday = 0
	} else if weekday == time.Sunday {
		// Sunday - check if before or after 06:00 AM
		resetTime := time.Date(now.Year(), now.Month(), now.Day(), 6, 0, 0, 0, israelTZ)
		if now.Before(resetTime) {
			// Before 06:00 AM Sunday - target is yesterday (Saturday)
			daysUntilSaturday = -1
		} else {
			// After 06:00 AM Sunday - target is next Saturday (6 days)
			daysUntilSaturday = 6
		}
	} else {
		// Monday(1) to Friday(5) - calculate days until Saturday(6)
		daysUntilSaturday = int(time.Saturday - weekday)
	}

	targetDate := now.AddDate(0, 0, daysUntilSaturday)
	return targetDate.Format("2006-01-02")
}

// GetCurrentDraft retrieves the draft for the upcoming Saturday.
// Returns nil if no draft exists (not an error).
func GetCurrentDraft() (*WeeklyDraft, error) {
	matchDate := GetUpcomingSaturday()

	var draft WeeklyDraft
	var playerIDsJSON, blueTeamJSON, whiteTeamJSON sql.NullString
	var updatedAt sql.NullString

	query := fmt.Sprintf(`SELECT id, match_date, CAST(player_ids AS TEXT), CAST(blue_team AS TEXT), CAST(white_team AS TEXT), updated_at
		FROM weekly_drafts WHERE match_date = %s`, Placeholder(1))

	err := DB.QueryRow(query, matchDate).Scan(
		&draft.ID, &draft.MatchDate, &playerIDsJSON, &blueTeamJSON, &whiteTeamJSON, &updatedAt)

	if err == sql.ErrNoRows {
		return nil, nil // No draft exists, not an error
	}
	if err != nil {
		return nil, fmt.Errorf("failed to query draft: %w", err)
	}

	// Parse player IDs JSON
	if playerIDsJSON.Valid && playerIDsJSON.String != "" {
		if err := json.Unmarshal([]byte(playerIDsJSON.String), &draft.PlayerIDs); err != nil {
			log.Printf("Warning: failed to parse player_ids JSON: %v", err)
			draft.PlayerIDs = []int{}
		}
	}

	if draft.PlayerIDs == nil {
		draft.PlayerIDs = []int{}
	}

	// Parse blue team JSON
	if blueTeamJSON.Valid && blueTeamJSON.String != "" {
		if err := json.Unmarshal([]byte(blueTeamJSON.String), &draft.BlueTeam); err != nil {
			log.Printf("Warning: failed to parse blue_team JSON: %v", err)
			draft.BlueTeam = []string{}
		}
	}

	// Parse white team JSON
	if whiteTeamJSON.Valid && whiteTeamJSON.String != "" {
		if err := json.Unmarshal([]byte(whiteTeamJSON.String), &draft.WhiteTeam); err != nil {
			log.Printf("Warning: failed to parse white_team JSON: %v", err)
			draft.WhiteTeam = []string{}
		}
	}

	if updatedAt.Valid {
		draft.UpdatedAt = updatedAt.String
	}

	return &draft, nil
}

// SaveCurrentDraft upserts the draft selection (player IDs only,
// guests included) for the upcoming Saturday. The legacy guest_names
// column is left untouched (migration v6 cleared it).
func SaveCurrentDraft(playerIDs []int) error {
	matchDate := GetUpcomingSaturday()
	if playerIDs == nil {
		playerIDs = []int{}
	}

	playerIDsJSON, err := json.Marshal(playerIDs)
	if err != nil {
		return fmt.Errorf("failed to marshal player_ids: %w", err)
	}

	// Upsert query (different syntax for SQLite vs PostgreSQL)
	var query string
	if ActiveDriver == DriverPostgres {
		query = `INSERT INTO weekly_drafts (match_date, player_ids, updated_at)
			VALUES ($1, $2, CURRENT_TIMESTAMP)
			ON CONFLICT (match_date)
			DO UPDATE SET player_ids = $2, updated_at = CURRENT_TIMESTAMP`
	} else {
		query = `INSERT INTO weekly_drafts (match_date, player_ids, updated_at)
			VALUES (?, ?, CURRENT_TIMESTAMP)
			ON CONFLICT (match_date)
			DO UPDATE SET player_ids = excluded.player_ids, updated_at = CURRENT_TIMESTAMP`
	}

	_, err = DB.Exec(query, matchDate, string(playerIDsJSON))
	if err != nil {
		return fmt.Errorf("failed to save draft: %w", err)
	}

	log.Printf("Saved draft for %s: %d players", matchDate, len(playerIDs))
	return nil
}
