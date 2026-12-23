package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

// Match History: one row per Saturday in matches, one row per participant
// in match_players. weekly_drafts stays the current-week workspace: saving
// or sharing teams only updates the draft, and the last saved teams for a
// Saturday materialize into history automatically on Saturday 19:30
// Israel time (in-server job plus catch-up; see MaterializeDueMatches).
// Migration 2 backfilled past drafts; migration 3 seeds the six past
// Saturdays Din recorded. Attendance/statistics count only matches that
// already happened (match_date <= today, Israel time) within the last
// 365 days. Per-player ratings are sensitive: they are never stored in,
// or returned from, match history.

// Match is one Saturday game.
type Match struct {
	ID         int
	MatchDate  string // YYYY-MM-DD
	ScoreBlue  *int
	ScoreWhite *int
	Status     string // "draft" (teams saved, no result yet) or "played"
	Blue       []MatchPlayer
	White      []MatchPlayer
}

// MatchPlayer is one participant. PlayerID is 0 for a guest (name only).
type MatchPlayer struct {
	PlayerID int
	Name     string
	IsGuest  bool
	Team     string // "blue" or "white"
	Goals    *int
	Assists  *int
}

// TeamMember is one player in a saved team. ID 0 means "resolve by name":
// a unique player-name match links the record, otherwise it is a guest.
type TeamMember struct {
	ID   int
	Name string
}

// PlayerStats aggregates one player's last-365-days record.
type PlayerStats struct {
	PlayerID   int
	Name       string
	Played     int // appearances (matches with teams saved, date passed)
	Wins       int
	Draws      int
	Losses     int
	Scored     int // appearances in matches that have a result
	WinPercent float64
	Goals      int // self-entered goals, last 365 days
}

// israelLocation returns the Asia/Jerusalem timezone.
func israelLocation() *time.Location {
	loc, err := time.LoadLocation("Asia/Jerusalem")
	if err != nil {
		loc = time.FixedZone("IDT", 3*60*60)
	}
	return loc
}

// TodayIsrael returns today's date (YYYY-MM-DD) in Asia/Jerusalem.
func TodayIsrael() string {
	return time.Now().In(israelLocation()).Format("2006-01-02")
}

// History materialization cutoff: Saturday 19:30 Israel time. The last
// teams saved for that Saturday enter history then, initially with no
// result; a Saturday with no saved teams (no match) is skipped.
const (
	historyCutoffHour   = 19
	historyCutoffMinute = 30
	// How many past Saturdays each materialization pass considers, so a
	// server that was down for a few weeks still catches up.
	historyCatchUpSaturdays = 8
)

// dueSaturdayDates returns the Saturday dates (newest first) whose 19:30
// Israel-time cutoff has passed at now.
func dueSaturdayDates(now time.Time) []string {
	loc := israelLocation()
	local := now.In(loc)
	offset := (int(local.Weekday()) - int(time.Saturday) + 7) % 7
	saturday := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc).
		AddDate(0, 0, -offset)
	cutoff := time.Date(saturday.Year(), saturday.Month(), saturday.Day(),
		historyCutoffHour, historyCutoffMinute, 0, 0, loc)
	if local.Before(cutoff) {
		saturday = saturday.AddDate(0, 0, -7)
	}
	dates := make([]string, 0, historyCatchUpSaturdays)
	for i := 0; i < historyCatchUpSaturdays; i++ {
		dates = append(dates, saturday.AddDate(0, 0, -7*i).Format("2006-01-02"))
	}
	return dates
}

// MaterializeDueMatches creates history entries for every Saturday whose
// 19:30 cutoff has passed and that has saved teams in weekly_drafts.
// Idempotent (one entry per Saturday; existing entries are untouched, so
// scores and self-entered goals survive), and Saturdays without saved
// teams are skipped. Returns how many entries were created. Called by
// the in-server Saturday job and as catch-up on requests after the
// cutoff, so a server that wakes up late still records the match.
func MaterializeDueMatches(now time.Time) (int, error) {
	created := 0
	for _, date := range dueSaturdayDates(now) {
		made, err := materializeSaturday(date)
		if err != nil {
			return created, err
		}
		if made {
			created++
			log.Printf("Match history: materialized Saturday %s from saved teams", date)
		}
	}
	return created, nil
}

func materializeSaturday(matchDate string) (bool, error) {
	tx, err := DB.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var existing int
	q := fmt.Sprintf(`SELECT COUNT(*) FROM matches WHERE match_date = %s`, Placeholder(1))
	if err := tx.QueryRow(q, matchDate).Scan(&existing); err != nil {
		return false, err
	}
	if existing > 0 {
		return false, nil
	}

	var blueJSON, whiteJSON sql.NullString
	var createdBy sql.NullInt64
	dq := fmt.Sprintf(`SELECT blue_team, white_team, created_by FROM weekly_drafts WHERE match_date = %s`, Placeholder(1))
	err = tx.QueryRow(dq, matchDate).Scan(&blueJSON, &whiteJSON, &createdBy)
	if err == sql.ErrNoRows {
		return false, nil // no draft that week: no match, skip
	}
	if err != nil {
		return false, err
	}
	var blue, white []string
	if blueJSON.Valid {
		_ = json.Unmarshal([]byte(blueJSON.String), &blue)
	}
	if whiteJSON.Valid {
		_ = json.Unmarshal([]byte(whiteJSON.String), &white)
	}
	if len(blue) == 0 && len(white) == 0 {
		return false, nil // draft exists but no teams were saved: skip
	}

	nameToIDs, err := playerNameIndex(tx)
	if err != nil {
		return false, err
	}
	var creator interface{}
	if createdBy.Valid {
		creator = createdBy.Int64
	}
	// Initially no result, even if the draft somehow carries a score.
	matchID, err := insertMatch(tx, matchDate, nil, nil, "draft", creator)
	if err != nil {
		return false, err
	}
	seen := make(map[int]bool)
	for _, side := range []struct {
		team  string
		names []string
	}{{"blue", blue}, {"white", white}} {
		for _, name := range side.names {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			member := resolveMember(nameToIDs, TeamMember{Name: name})
			if member.ID > 0 {
				if seen[member.ID] {
					continue
				}
				seen[member.ID] = true
			}
			if err := insertMatchPlayer(tx, matchID, member, side.team); err != nil {
				return false, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// seedMatch is one of the six past Saturdays Din recorded on 2026-12-23,
// seeded automatically by migration 3 so the feed starts with real
// matches. First names only; guests stay name-only.
type seedMatch struct {
	date       string
	scoreWhite int
	scoreBlue  int
	white      []string
	blue       []string
}

var seedMatches = []seedMatch{
	{"2026-12-19", 10, 9,
		[]string{"Omri", "Din", "Alkabets", "Friend Yoav", "Omer C", "Farhi"},
		[]string{"Moti", "Friend Daniel", "Yona", "Liran", "Stav", "Ido"}},
	{"2026-12-12", 9, 7,
		[]string{"Alkabets", "Nir", "Din", "Stav", "Oded", "Hirsh"},
		[]string{"Moti", "Omer C", "Farhi", "Yona", "Liran", "Omri"}},
	{"2026-11-28", 12, 10,
		[]string{"Farhi", "Din", "Yarden Knafo", "Stav", "Liran", "Omri"},
		[]string{"Nir", "Omer C", "Yona", "Hirsh", "Alkabets", "Ido"}},
	{"2026-11-14", 7, 11,
		[]string{"Farhi", "Liran", "Omer K", "Omer C", "Ben", "Yarden Knafo"},
		[]string{"Ido", "Hirsh", "Omri", "Stav", "Tamir", "Moti"}},
	{"2026-10-31", 7, 10,
		[]string{"Farhi", "Michelle", "Yarden Knafo", "Tamir", "Omer C", "Ido"},
		[]string{"Liran", "Omer K", "Chen", "Yoni", "Daniel", "Stav"}},
	{"2026-10-24", 8, 8,
		[]string{"Stav", "Liran", "Yona", "Hirsh", "Omer K", "Moti"},
		[]string{"Farhi", "Ohad", "Omri", "Ido", "Yarden Knafo", "Tamir"}},
}

// seedPastMatches inserts the six recorded Saturdays (migration 3).
// Idempotent: dates that already have a match are skipped, so a Saturday
// already backfilled from drafts is never overwritten. Names link to a
// player only on a unique match; guests and ambiguous names stay
// name-only and are never linked later. If none of the seed names match
// a registered player this is not the group's database (fresh install
// or tests), so nothing is seeded.
func seedPastMatches(tx *sql.Tx) error {
	nameToIDs, err := playerNameIndex(tx)
	if err != nil {
		return err
	}
	recognised := 0
	for _, m := range seedMatches {
		for _, name := range append(append([]string{}, m.white...), m.blue...) {
			if len(nameToIDs[strings.ToLower(strings.TrimSpace(name))]) == 1 {
				recognised++
			}
		}
	}
	if recognised == 0 {
		log.Println("Match history seed: no seed names match registered players, skipping")
		return nil
	}

	created, linked, guests := 0, 0, 0
	for _, m := range seedMatches {
		var existing int
		q := fmt.Sprintf(`SELECT COUNT(*) FROM matches WHERE match_date = %s`, Placeholder(1))
		if err := tx.QueryRow(q, m.date).Scan(&existing); err != nil {
			return err
		}
		if existing > 0 {
			continue
		}
		matchID, err := insertMatch(tx, m.date, m.scoreBlue, m.scoreWhite, "played", nil)
		if err != nil {
			return err
		}
		created++
		seen := make(map[int]bool)
		for _, side := range []struct {
			team  string
			names []string
		}{{"white", m.white}, {"blue", m.blue}} {
			for _, name := range side.names {
				member := resolveMember(nameToIDs, TeamMember{Name: name})
				if member.ID > 0 {
					if seen[member.ID] {
						continue
					}
					seen[member.ID] = true
					linked++
				} else {
					guests++
				}
				if err := insertMatchPlayer(tx, matchID, member, side.team); err != nil {
					return err
				}
			}
		}
	}
	log.Printf("Match history seed: %d matches created, %d players linked by unique name, %d kept as guest names", created, linked, guests)
	return nil
}

// statsWindow returns the [from, to] match_date range for statistics:
// the last 365 days up to and including today.
func statsWindow() (string, string) {
	to := TodayIsrael()
	t, _ := time.Parse("2006-01-02", to)
	return t.AddDate(0, 0, -365).Format("2006-01-02"), to
}

// migrateMatchHistory creates matches + match_players and backfills them
// from weekly_drafts. Idempotent: tables use IF NOT EXISTS and backfill
// skips dates that already have a match.
func migrateMatchHistory(tx *sql.Tx) error {
	idType := "INTEGER PRIMARY KEY AUTOINCREMENT"
	if ActiveDriver == DriverPostgres {
		idType = "SERIAL PRIMARY KEY"
	}
	statements := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS matches (
			id %s,
			match_date TEXT UNIQUE NOT NULL,
			score_blue INTEGER,
			score_white INTEGER,
			status TEXT NOT NULL DEFAULT 'draft',
			created_by INTEGER REFERENCES players(id),
			score_updated_by INTEGER REFERENCES players(id),
			score_updated_at TIMESTAMP,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`, idType),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS match_players (
			id %s,
			match_id INTEGER NOT NULL REFERENCES matches(id),
			player_id INTEGER REFERENCES players(id),
			guest_name TEXT,
			team TEXT NOT NULL CHECK (team IN ('blue','white')),
			goals INTEGER,
			assists INTEGER,
			UNIQUE(match_id, player_id)
		)`, idType),
		`CREATE INDEX IF NOT EXISTS idx_matches_date ON matches(match_date)`,
		`CREATE INDEX IF NOT EXISTS idx_match_players_player ON match_players(player_id)`,
		`CREATE INDEX IF NOT EXISTS idx_match_players_match ON match_players(match_id)`,
	}
	for _, stmt := range statements {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return backfillMatchesFromDrafts(tx)
}

// backfillMatchesFromDrafts converts past weekly_drafts with saved teams
// into matches. Team names link to a player only on a unique
// case-insensitive name match; anything else is kept as a guest name, so
// nobody is silently attributed to the wrong person.
func backfillMatchesFromDrafts(tx *sql.Tx) error {
	nameToIDs, err := playerNameIndex(tx)
	if err != nil {
		return err
	}

	rows, err := tx.Query(`SELECT CAST(match_date AS TEXT), blue_team, white_team, score_blue, score_white, created_by
		FROM weekly_drafts WHERE blue_team IS NOT NULL AND white_team IS NOT NULL ORDER BY match_date`)
	if err != nil {
		return err
	}
	type draftRow struct {
		date       string
		blueJSON   sql.NullString
		whiteJSON  sql.NullString
		scoreBlue  sql.NullInt64
		scoreWhite sql.NullInt64
		createdBy  sql.NullInt64
	}
	var drafts []draftRow
	for rows.Next() {
		var d draftRow
		if err := rows.Scan(&d.date, &d.blueJSON, &d.whiteJSON, &d.scoreBlue, &d.scoreWhite, &d.createdBy); err != nil {
			rows.Close()
			return err
		}
		// Normalize a DATE value that may arrive with a time suffix.
		if len(d.date) > 10 {
			d.date = d.date[:10]
		}
		drafts = append(drafts, d)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	created, linked, guests := 0, 0, 0
	for _, d := range drafts {
		var blue, white []string
		if d.blueJSON.Valid {
			_ = json.Unmarshal([]byte(d.blueJSON.String), &blue)
		}
		if d.whiteJSON.Valid {
			_ = json.Unmarshal([]byte(d.whiteJSON.String), &white)
		}
		if len(blue) == 0 && len(white) == 0 {
			continue
		}
		var existing int
		q := fmt.Sprintf(`SELECT COUNT(*) FROM matches WHERE match_date = %s`, Placeholder(1))
		if err := tx.QueryRow(q, d.date).Scan(&existing); err != nil {
			return err
		}
		if existing > 0 {
			continue
		}
		status := "draft"
		var scoreBlue, scoreWhite interface{}
		if d.scoreBlue.Valid && d.scoreWhite.Valid {
			status = "played"
			scoreBlue, scoreWhite = d.scoreBlue.Int64, d.scoreWhite.Int64
		}
		var createdBy interface{}
		if d.createdBy.Valid {
			createdBy = d.createdBy.Int64
		}
		matchID, err := insertMatch(tx, d.date, scoreBlue, scoreWhite, status, createdBy)
		if err != nil {
			return err
		}
		created++
		for _, side := range []struct {
			team  string
			names []string
		}{{"blue", blue}, {"white", white}} {
			for _, name := range side.names {
				name = strings.TrimSpace(name)
				if name == "" {
					continue
				}
				member := resolveMember(nameToIDs, TeamMember{Name: name})
				if member.ID > 0 {
					linked++
				} else {
					guests++
				}
				if err := insertMatchPlayer(tx, matchID, member, side.team); err != nil {
					return err
				}
			}
		}
	}
	if created > 0 {
		log.Printf("Match history backfill: %d matches created, %d players linked by unique name, %d kept as guest names", created, linked, guests)
	}
	return nil
}

// playerNameIndex maps lowercased trimmed player names to player IDs.
func playerNameIndex(tx *sql.Tx) (map[string][]int, error) {
	rows, err := tx.Query(`SELECT id, name FROM players`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	index := make(map[string][]int)
	for rows.Next() {
		var id int
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		key := strings.ToLower(strings.TrimSpace(name))
		index[key] = append(index[key], id)
	}
	return index, rows.Err()
}

// resolveMember links a team member to a player record when possible:
// an explicit ID wins; otherwise a unique name match; otherwise guest.
func resolveMember(nameToIDs map[string][]int, m TeamMember) TeamMember {
	if m.ID > 0 {
		return m
	}
	if ids := nameToIDs[strings.ToLower(strings.TrimSpace(m.Name))]; len(ids) == 1 {
		return TeamMember{ID: ids[0], Name: m.Name}
	}
	return TeamMember{Name: strings.TrimSpace(m.Name)}
}

func insertMatch(tx *sql.Tx, date string, scoreBlue, scoreWhite interface{}, status string, createdBy interface{}) (int, error) {
	if ActiveDriver == DriverPostgres {
		var id int
		err := tx.QueryRow(`INSERT INTO matches (match_date, score_blue, score_white, status, created_by)
			VALUES ($1, $2, $3, $4, $5) RETURNING id`, date, scoreBlue, scoreWhite, status, createdBy).Scan(&id)
		return id, err
	}
	res, err := tx.Exec(`INSERT INTO matches (match_date, score_blue, score_white, status, created_by)
		VALUES (?, ?, ?, ?, ?)`, date, scoreBlue, scoreWhite, status, createdBy)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	return int(id), err
}

func insertMatchPlayer(tx *sql.Tx, matchID int, member TeamMember, team string) error {
	var playerID, guestName interface{}
	if member.ID > 0 {
		playerID = member.ID
	} else {
		guestName = member.Name
	}
	query := fmt.Sprintf(`INSERT INTO match_players (match_id, player_id, guest_name, team)
		VALUES (%s, %s, %s, %s)`, Placeholder(1), Placeholder(2), Placeholder(3), Placeholder(4))
	_, err := tx.Exec(query, matchID, playerID, guestName, team)
	return err
}

// SaveMatchTeams upserts the match for matchDate with the given teams.
// Used for an admin editing a historical Saturday's split; weekly team
// saving does not call this (it only updates the draft, and history
// materializes at the Saturday 19:30 cutoff). An existing score and
// self-entered goals are preserved. Members with ID 0 resolve by unique
// name or guest.
func SaveMatchTeams(matchDate string, blue, white []TeamMember, createdBy int) error {
	tx, err := DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	nameToIDs, err := playerNameIndex(tx)
	if err != nil {
		return err
	}

	var matchID int
	q := fmt.Sprintf(`SELECT id FROM matches WHERE match_date = %s`, Placeholder(1))
	err = tx.QueryRow(q, matchDate).Scan(&matchID)
	if err == sql.ErrNoRows {
		var creator interface{}
		if createdBy > 0 {
			creator = createdBy
		}
		matchID, err = insertMatch(tx, matchDate, nil, nil, "draft", creator)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}

	// Preserve self-entered goals across a team edit.
	savedGoals := make(map[int]int)
	gq := fmt.Sprintf(`SELECT player_id, goals FROM match_players
		WHERE match_id = %s AND player_id IS NOT NULL AND goals IS NOT NULL`, Placeholder(1))
	grows, err := tx.Query(gq, matchID)
	if err != nil {
		return err
	}
	for grows.Next() {
		var pid, goals int
		if err := grows.Scan(&pid, &goals); err != nil {
			grows.Close()
			return err
		}
		savedGoals[pid] = goals
	}
	if err := grows.Err(); err != nil {
		grows.Close()
		return err
	}
	grows.Close()

	del := fmt.Sprintf(`DELETE FROM match_players WHERE match_id = %s`, Placeholder(1))
	if _, err := tx.Exec(del, matchID); err != nil {
		return err
	}
	seen := make(map[int]bool)
	for _, side := range []struct {
		team    string
		members []TeamMember
	}{{"blue", blue}, {"white", white}} {
		for _, m := range side.members {
			m.Name = strings.TrimSpace(m.Name)
			if m.ID <= 0 && m.Name == "" {
				continue
			}
			member := resolveMember(nameToIDs, m)
			if member.ID > 0 {
				if seen[member.ID] {
					continue // same player listed twice; first team wins
				}
				seen[member.ID] = true
			}
			if err := insertMatchPlayer(tx, matchID, member, side.team); err != nil {
				return err
			}
			if member.ID > 0 {
				if goals, ok := savedGoals[member.ID]; ok {
					uq := fmt.Sprintf(`UPDATE match_players SET goals = %s
						WHERE match_id = %s AND player_id = %s`,
						Placeholder(1), Placeholder(2), Placeholder(3))
					if _, err := tx.Exec(uq, goals, matchID, member.ID); err != nil {
						return err
					}
				}
			}
		}
	}
	return tx.Commit()
}

// MatchExists reports whether a history entry exists for the date.
func MatchExists(matchDate string) (bool, error) {
	var count int
	q := fmt.Sprintf(`SELECT COUNT(*) FROM matches WHERE match_date = %s`, Placeholder(1))
	err := DB.QueryRow(q, matchDate).Scan(&count)
	return count > 0, err
}

// ErrNotParticipant is returned when a player tries to enter goals for a
// match they did not play in (including name-only guest entries, which
// have no account and can never enter goals).
var ErrNotParticipant = errors.New("player did not play in that match")

// SetMyGoals sets or clears (goals == nil) the signed-in player's own
// self-entered goals for a match. Only the player's own participant row
// can be touched; entered goals need not sum to the team score.
func SetMyGoals(matchDate string, playerID int, goals *int) error {
	var value interface{}
	if goals != nil {
		value = *goals
	}
	query := fmt.Sprintf(`UPDATE match_players SET goals = %s
		WHERE player_id = %s
		  AND match_id = (SELECT id FROM matches WHERE match_date = %s)`,
		Placeholder(1), Placeholder(2), Placeholder(3))
	res, err := DB.Exec(query, value, playerID, matchDate)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotParticipant
	}
	return err
}

// SetMatchScore records a result and marks the match played. Any
// signed-in player may do this (enforced by the caller). Returns
// sql.ErrNoRows if no match exists for the date.
func SetMatchScore(matchDate string, scoreBlue, scoreWhite, updatedBy int) error {
	query := fmt.Sprintf(`UPDATE matches
		SET score_blue = %s, score_white = %s, status = 'played',
		    score_updated_by = %s, score_updated_at = CURRENT_TIMESTAMP
		WHERE match_date = %s`,
		Placeholder(1), Placeholder(2), Placeholder(3), Placeholder(4))
	res, err := DB.Exec(query, scoreBlue, scoreWhite, updatedBy, matchDate)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}

// GetHistory returns matches newest first, optionally only those before
// the given date (YYYY-MM-DD, exclusive) for pagination.
func GetHistory(limit int, before string) ([]Match, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	query := `SELECT id, match_date, score_blue, score_white, status FROM matches`
	args := []interface{}{}
	if before != "" {
		query += fmt.Sprintf(` WHERE match_date < %s`, Placeholder(1))
		args = append(args, before)
	}
	query += fmt.Sprintf(` ORDER BY match_date DESC LIMIT %s`, Placeholder(len(args)+1))
	args = append(args, limit)

	rows, err := DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	matches := []Match{}
	byID := make(map[int]*Match)
	for rows.Next() {
		var m Match
		var sb, sw sql.NullInt64
		if err := rows.Scan(&m.ID, &m.MatchDate, &sb, &sw, &m.Status); err != nil {
			return nil, err
		}
		if sb.Valid {
			v := int(sb.Int64)
			m.ScoreBlue = &v
		}
		if sw.Valid {
			v := int(sw.Int64)
			m.ScoreWhite = &v
		}
		m.Blue = []MatchPlayer{}
		m.White = []MatchPlayer{}
		matches = append(matches, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return matches, nil
	}
	for i := range matches {
		byID[matches[i].ID] = &matches[i]
	}

	ids := make([]int, len(matches))
	for i, m := range matches {
		ids[i] = m.ID
	}
	placeholders, inArgs := BuildInClause(ids)
	pq := fmt.Sprintf(`SELECT mp.match_id, mp.player_id, COALESCE(p.name, mp.guest_name, ''),
			COALESCE(p.is_guest, 0), mp.team, mp.goals, mp.assists
		FROM match_players mp LEFT JOIN players p ON p.id = mp.player_id
		WHERE mp.match_id IN (%s) ORDER BY mp.id`, placeholders)
	prows, err := DB.Query(pq, inArgs...)
	if err != nil {
		return nil, err
	}
	defer prows.Close()
	for prows.Next() {
		var matchID int
		var pid, goals, assists sql.NullInt64
		var isGuest interface{}
		var mp MatchPlayer
		if err := prows.Scan(&matchID, &pid, &mp.Name, &isGuest, &mp.Team, &goals, &assists); err != nil {
			return nil, err
		}
		if pid.Valid {
			mp.PlayerID = int(pid.Int64)
		}
		mp.IsGuest = truthy(isGuest) || mp.PlayerID == 0
		if goals.Valid {
			v := int(goals.Int64)
			mp.Goals = &v
		}
		if assists.Valid {
			v := int(assists.Int64)
			mp.Assists = &v
		}
		if m := byID[matchID]; m != nil {
			if mp.Team == "blue" {
				m.Blue = append(m.Blue, mp)
			} else {
				m.White = append(m.White, mp)
			}
		}
	}
	return matches, prows.Err()
}

func truthy(v interface{}) bool {
	switch t := v.(type) {
	case bool:
		return t
	case int64:
		return t != 0
	case []byte:
		return string(t) == "t" || string(t) == "true" || string(t) == "1"
	}
	return false
}

// GetPlayerStats returns last-365-days stats for every player (including
// players with no appearances), keyed by player ID.
func GetPlayerStats() (map[int]*PlayerStats, error) {
	stats := make(map[int]*PlayerStats)
	rows, err := DB.Query(`SELECT id, name FROM players`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var s PlayerStats
		if err := rows.Scan(&s.PlayerID, &s.Name); err != nil {
			rows.Close()
			return nil, err
		}
		stats[s.PlayerID] = &s
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	from, to := statsWindow()
	query := fmt.Sprintf(`SELECT mp.player_id, mp.team, m.score_blue, m.score_white, mp.goals
		FROM match_players mp JOIN matches m ON m.id = mp.match_id
		WHERE mp.player_id IS NOT NULL AND m.match_date >= %s AND m.match_date <= %s`,
		Placeholder(1), Placeholder(2))
	mrows, err := DB.Query(query, from, to)
	if err != nil {
		return nil, err
	}
	defer mrows.Close()
	for mrows.Next() {
		var playerID int
		var team string
		var sb, sw, goals sql.NullInt64
		if err := mrows.Scan(&playerID, &team, &sb, &sw, &goals); err != nil {
			return nil, err
		}
		s := stats[playerID]
		if s == nil {
			continue
		}
		s.Played++
		if goals.Valid {
			s.Goals += int(goals.Int64)
		}
		if sb.Valid && sw.Valid {
			s.Scored++
			own, opp := sb.Int64, sw.Int64
			if team == "white" {
				own, opp = sw.Int64, sb.Int64
			}
			switch {
			case own > opp:
				s.Wins++
			case own < opp:
				s.Losses++
			default:
				s.Draws++
			}
		}
	}
	if err := mrows.Err(); err != nil {
		return nil, err
	}
	for _, s := range stats {
		if s.Scored > 0 {
			s.WinPercent = float64(s.Wins) / float64(s.Scored) * 100
		}
	}
	return stats, nil
}

// GetAttendanceCounts returns appearances in the last 365 days per player.
func GetAttendanceCounts() (map[int]int, error) {
	stats, err := GetPlayerStats()
	if err != nil {
		return nil, err
	}
	counts := make(map[int]int, len(stats))
	for id, s := range stats {
		counts[id] = s.Played
	}
	return counts, nil
}
