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
// in match_players. weekly_drafts stays the current-week Generate
// workspace; an admin Save/Share synchronizes it with the normalized
// matches/match_players snapshot immediately. Saturday 19:30 Israel time
// is only a cutoff: before it the saved match is hidden from history and
// statistics and cannot receive a result or goals; after it the same row
// becomes visible/countable with no timed job or catch-up write.
// Migration 2 backfills existing drafts; migration 3 seeds the six past
// Saturdays Din recorded. Attendance/statistics count due matches from
// the last 365 days. Per-player ratings are sensitive: they are never
// stored in, or returned from, match history.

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
	// Guest marks an explicit name-only guest entry. Such a member is
	// never linked to a player record, even if the name happens to
	// match one (guests stay guests; Din, 2026-12-23).
	Guest bool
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

// History cutoff: Saturday 19:30 Israel time. Admin Save/Share writes
// the normalized match immediately, but it is visible, countable, and
// editable for result/goals only once its Saturday's cutoff has passed.
const (
	historyCutoffHour   = 19
	historyCutoffMinute = 30
)

var (
	// ErrMatchNotDue is returned when a result, goals, or historical team
	// edit targets a Saturday whose 19:30 Israel-time cutoff has not passed.
	ErrMatchNotDue = errors.New("match is not due yet")
	// ErrInvalidTeams is returned for one-sided teams, unknown player IDs,
	// or an empty save after the cutoff (which must not delete history).
	ErrInvalidTeams = errors.New("invalid teams")
)

// LatestDueSaturday returns the newest Saturday date (YYYY-MM-DD) whose
// 19:30 Asia/Jerusalem cutoff has passed at now.
func LatestDueSaturday(now time.Time) string {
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
	return saturday.Format("2006-01-02")
}

// IsMatchDueAt reports whether matchDate is on or before the latest
// Saturday whose cutoff has passed at now.
func IsMatchDueAt(matchDate string, now time.Time) bool {
	if _, err := time.Parse("2006-01-02", matchDate); err != nil {
		return false
	}
	return matchDate <= LatestDueSaturday(now)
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

// recognisedSeedNames counts seed names that match exactly one
// registered player. Zero means this is not the group's database
// (fresh install or tests), so seed data must not be applied.
func recognisedSeedNames(nameToIDs map[string][]int) int {
	recognised := 0
	for _, m := range seedMatches {
		for _, name := range append(append([]string{}, m.white...), m.blue...) {
			if len(nameToIDs[strings.ToLower(strings.TrimSpace(name))]) == 1 {
				recognised++
			}
		}
	}
	return recognised
}

// fillSeedScore applies the recorded seed score to an existing match
// for that Saturday, but only when both scores are still NULL (e.g. the
// match was backfilled from weekly_drafts, which carried no result).
// A manual/non-null score is never overwritten, and a partial score is
// left untouched rather than guessed. Teams and goals are not touched.
func fillSeedScore(tx *sql.Tx, m seedMatch) (bool, error) {
	q := fmt.Sprintf(`UPDATE matches
		SET score_blue = %s, score_white = %s, status = 'played'
		WHERE match_date = %s AND score_blue IS NULL AND score_white IS NULL`,
		Placeholder(1), Placeholder(2), Placeholder(3))
	res, err := tx.Exec(q, m.scoreBlue, m.scoreWhite, m.date)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return err == nil && n > 0, err
}

// reconcileSeededScores is migration 4. Production deployed migrations
// 2+3 before the seed-overlap fix: the backfill created three of the
// seeded Saturdays (2026-11-28, 2026-12-12, 2026-12-19) with NULL
// scores, and the seed then skipped those dates, losing the recorded
// results. This fills both-NULL scores on existing seeded Saturdays
// only; it creates no matches, so a fresh/test database where the seed
// was skipped stays empty. Idempotent.
func reconcileSeededScores(tx *sql.Tx) error {
	nameToIDs, err := playerNameIndex(tx)
	if err != nil {
		return err
	}
	if recognisedSeedNames(nameToIDs) == 0 {
		log.Println("Match history seed score reconciliation: no seed names match registered players, skipping")
		return nil
	}
	filled := 0
	for _, m := range seedMatches {
		ok, err := fillSeedScore(tx, m)
		if err != nil {
			return err
		}
		if ok {
			filled++
		}
	}
	log.Printf("Match history seed score reconciliation: %d existing matches filled with recorded scores", filled)
	return nil
}

// seedPastMatches inserts the six recorded Saturdays (migration 3).
// Idempotent: a date that already has a match (e.g. backfilled from
// drafts) keeps its teams, but a both-NULL score is filled from the
// recorded result. Names link to a player only on a unique match;
// guests and ambiguous names stay name-only and are never linked
// later. If none of the seed names match a registered player this is
// not the group's database (fresh install or tests), so nothing is
// seeded.
func seedPastMatches(tx *sql.Tx) error {
	nameToIDs, err := playerNameIndex(tx)
	if err != nil {
		return err
	}
	if recognisedSeedNames(nameToIDs) == 0 {
		log.Println("Match history seed: no seed names match registered players, skipping")
		return nil
	}

	created, linked, guests, filled := 0, 0, 0, 0
	for _, m := range seedMatches {
		var existing int
		q := fmt.Sprintf(`SELECT COUNT(*) FROM matches WHERE match_date = %s`, Placeholder(1))
		if err := tx.QueryRow(q, m.date).Scan(&existing); err != nil {
			return err
		}
		if existing > 0 {
			ok, err := fillSeedScore(tx, m)
			if err != nil {
				return err
			}
			if ok {
				filled++
			}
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
	log.Printf("Match history seed: %d matches created, %d players linked by unique name, %d kept as guest names, %d existing scores filled", created, linked, guests, filled)
	return nil
}

// statsWindowAt returns the [from, to] match_date range for statistics:
// due matches from the last 365 days, ending at the latest Saturday whose
// 19:30 cutoff has passed. A match saved for today therefore does not
// count on Saturday morning or afternoon.
func statsWindowAt(now time.Time) (string, string) {
	to := LatestDueSaturday(now)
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

// backfillMatchesFromDrafts converts existing weekly_drafts with saved teams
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
		blue = cleanTeamNames(blue)
		white = cleanTeamNames(white)
		if len(blue) == 0 || len(white) == 0 {
			continue // team-less or one-sided draft: no history entry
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
		seen := make(map[string]bool)
		for _, side := range []struct {
			team  string
			names []string
		}{{"blue", blue}, {"white", white}} {
			for _, name := range side.names {
				member := resolveMember(nameToIDs, TeamMember{Name: name})
				key := memberIdentityKey(member)
				if seen[key] {
					continue
				}
				seen[key] = true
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
	nameToIDs, _, err := playerIndexes(tx)
	return nameToIDs, err
}

// playerIndexes maps player names to IDs (for unique-name linking) and
// player IDs to canonical names (for validating/filling explicit IDs).
func playerIndexes(tx *sql.Tx) (map[string][]int, map[int]string, error) {
	rows, err := tx.Query(`SELECT id, name FROM players`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	nameToIDs := make(map[string][]int)
	idToName := make(map[int]string)
	for rows.Next() {
		var id int
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, nil, err
		}
		key := strings.ToLower(strings.TrimSpace(name))
		nameToIDs[key] = append(nameToIDs[key], id)
		idToName[id] = name
	}
	return nameToIDs, idToName, rows.Err()
}

func cleanTeamNames(names []string) []string {
	cleaned := make([]string, 0, len(names))
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" {
			cleaned = append(cleaned, name)
		}
	}
	return cleaned
}

func memberIdentityKey(member TeamMember) string {
	if member.ID > 0 {
		return fmt.Sprintf("player:%d", member.ID)
	}
	return "guest:" + strings.ToLower(strings.TrimSpace(member.Name))
}

// normalizeTeamMembers trims names, drops blank guest entries, validates
// explicit player IDs, fills canonical names for ID members, and removes
// duplicate identities (first occurrence wins, blue before white).
func normalizeTeamMembers(tx *sql.Tx, blue, white []TeamMember) ([]TeamMember, []TeamMember, error) {
	nameToIDs, idToName, err := playerIndexes(tx)
	if err != nil {
		return nil, nil, err
	}
	seen := make(map[string]bool)
	normalize := func(members []TeamMember) ([]TeamMember, error) {
		normalized := make([]TeamMember, 0, len(members))
		for _, member := range members {
			member.Name = strings.TrimSpace(member.Name)
			if member.Guest && member.ID > 0 {
				return nil, ErrInvalidTeams
			}
			if member.ID > 0 {
				name, ok := idToName[member.ID]
				if !ok {
					return nil, ErrInvalidTeams
				}
				member.Name = name
			} else if member.Name == "" {
				continue
			} else if !member.Guest {
				if ids := nameToIDs[strings.ToLower(member.Name)]; len(ids) == 1 {
					member.ID = ids[0]
					member.Name = idToName[member.ID]
				}
			}
			key := memberIdentityKey(member)
			if seen[key] {
				continue
			}
			seen[key] = true
			normalized = append(normalized, member)
		}
		return normalized, nil
	}
	blue, err = normalize(blue)
	if err != nil {
		return nil, nil, err
	}
	white, err = normalize(white)
	if err != nil {
		return nil, nil, err
	}
	return blue, white, nil
}

func teamMemberNames(members []TeamMember) []string {
	names := make([]string, 0, len(members))
	for _, member := range members {
		names = append(names, member.Name)
	}
	return names
}

// resolveMember links a team member to a player record when possible:
// an explicit ID wins; otherwise a unique name match; otherwise guest.
func resolveMember(nameToIDs map[string][]int, m TeamMember) TeamMember {
	if m.Guest {
		return TeamMember{Name: strings.TrimSpace(m.Name), Guest: true}
	}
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

// upsertMatchTeamsTx upserts the normalized match for matchDate inside
// the caller's transaction. An existing score is untouched, and each
// remaining player's self-entered goals/assists are preserved across a
// split change. Members with ID 0 resolve by unique name or stay guests.
func upsertMatchTeamsTx(tx *sql.Tx, matchDate string, blue, white []TeamMember, createdBy int) error {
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

	type playerData struct {
		goals   sql.NullInt64
		assists sql.NullInt64
	}
	savedData := make(map[int]playerData)
	gq := fmt.Sprintf(`SELECT player_id, goals, assists FROM match_players
		WHERE match_id = %s AND player_id IS NOT NULL
		  AND (goals IS NOT NULL OR assists IS NOT NULL)`, Placeholder(1))
	grows, err := tx.Query(gq, matchID)
	if err != nil {
		return err
	}
	for grows.Next() {
		var pid int
		var data playerData
		if err := grows.Scan(&pid, &data.goals, &data.assists); err != nil {
			grows.Close()
			return err
		}
		savedData[pid] = data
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
	seen := make(map[string]bool)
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
			key := memberIdentityKey(member)
			if seen[key] {
				continue // same identity listed twice; first team wins
			}
			seen[key] = true
			if err := insertMatchPlayer(tx, matchID, member, side.team); err != nil {
				return err
			}
			if member.ID > 0 {
				if data, ok := savedData[member.ID]; ok {
					var goals, assists interface{}
					if data.goals.Valid {
						goals = data.goals.Int64
					}
					if data.assists.Valid {
						assists = data.assists.Int64
					}
					uq := fmt.Sprintf(`UPDATE match_players SET goals = %s, assists = %s
						WHERE match_id = %s AND player_id = %s`,
						Placeholder(1), Placeholder(2), Placeholder(3), Placeholder(4))
					if _, err := tx.Exec(uq, goals, assists, matchID, member.ID); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// SaveMatchTeams upserts the match for matchDate with the given teams.
// The HTTP historical-edit handler restricts this to due matches; the
// weekly Save/Share path uses SaveTeams, which also updates the draft.
func SaveMatchTeams(matchDate string, blue, white []TeamMember, createdBy int) error {
	tx, err := DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	blue, white, err = normalizeTeamMembers(tx, blue, white)
	if err != nil {
		return err
	}
	if len(blue) == 0 || len(white) == 0 {
		return ErrInvalidTeams
	}
	if err := upsertMatchTeamsTx(tx, matchDate, blue, white, createdBy); err != nil {
		return err
	}
	return tx.Commit()
}

// SaveTeamsAt atomically saves the admin's teams for the upcoming
// Saturday to both the Generate workspace (weekly_drafts) and the
// normalized history snapshot (matches/match_players). The match is
// hidden from history/statistics until Saturday 19:30 Israel time; no
// timed job copies it later. Last saved teams win and preserve any
// existing score/goals/assists.
//
// Saving both teams empty before the cutoff cancels that Saturday: the
// draft teams are cleared and the scheduled match is removed. An empty
// save after the cutoff is rejected so it cannot delete due history.
// One-sided teams are rejected without changing either store.
func SaveTeamsAt(blue, white []TeamMember, createdBy int, now time.Time) error {
	matchDate := UpcomingSaturdayAt(now)

	tx, err := DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	blue, white, err = normalizeTeamMembers(tx, blue, white)
	if err != nil {
		return err
	}
	empty := len(blue) == 0 && len(white) == 0
	if !empty && (len(blue) == 0 || len(white) == 0) {
		return ErrInvalidTeams
	}
	if empty && IsMatchDueAt(matchDate, now) {
		return ErrInvalidTeams
	}

	blueJSON, err := json.Marshal(teamMemberNames(blue))
	if err != nil {
		return fmt.Errorf("failed to marshal blue_team: %w", err)
	}
	whiteJSON, err := json.Marshal(teamMemberNames(white))
	if err != nil {
		return fmt.Errorf("failed to marshal white_team: %w", err)
	}
	var creator interface{}
	if createdBy > 0 {
		creator = createdBy
	}
	var draftQuery string
	if ActiveDriver == DriverPostgres {
		draftQuery = `INSERT INTO weekly_drafts (match_date, blue_team, white_team, created_by, updated_at)
			VALUES ($1, $2, $3, $4, CURRENT_TIMESTAMP)
			ON CONFLICT (match_date)
			DO UPDATE SET blue_team = $2, white_team = $3, created_by = $4, updated_at = CURRENT_TIMESTAMP`
	} else {
		draftQuery = `INSERT INTO weekly_drafts (match_date, blue_team, white_team, created_by, updated_at)
			VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP)
			ON CONFLICT (match_date)
			DO UPDATE SET blue_team = excluded.blue_team, white_team = excluded.white_team,
				created_by = excluded.created_by, updated_at = CURRENT_TIMESTAMP`
	}
	if _, err := tx.Exec(draftQuery, matchDate, string(blueJSON), string(whiteJSON), creator); err != nil {
		return fmt.Errorf("failed to save draft teams: %w", err)
	}

	if empty {
		delPlayers := fmt.Sprintf(`DELETE FROM match_players
			WHERE match_id IN (SELECT id FROM matches WHERE match_date = %s)`, Placeholder(1))
		if _, err := tx.Exec(delPlayers, matchDate); err != nil {
			return err
		}
		delMatch := fmt.Sprintf(`DELETE FROM matches WHERE match_date = %s`, Placeholder(1))
		if _, err := tx.Exec(delMatch, matchDate); err != nil {
			return err
		}
	} else if err := upsertMatchTeamsTx(tx, matchDate, blue, white, createdBy); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	log.Printf("Saved teams for %s: %d blue, %d white", matchDate, len(blue), len(white))
	return nil
}

// SaveTeams saves the admin's teams for the upcoming Saturday to both
// weekly_drafts and the normalized history snapshot.
func SaveTeams(blue, white []TeamMember, createdBy int) error {
	return SaveTeamsAt(blue, white, createdBy, time.Now())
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
	return SetMyGoalsAt(matchDate, playerID, goals, time.Now())
}

// SetMyGoalsAt is SetMyGoals with a supplied time for cutoff tests.
func SetMyGoalsAt(matchDate string, playerID int, goals *int, now time.Time) error {
	if !IsMatchDueAt(matchDate, now) {
		return ErrMatchNotDue
	}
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
	return SetMatchScoreAt(matchDate, scoreBlue, scoreWhite, updatedBy, time.Now())
}

// SetMatchScoreAt is SetMatchScore with a supplied time for cutoff tests.
func SetMatchScoreAt(matchDate string, scoreBlue, scoreWhite, updatedBy int, now time.Time) error {
	if !IsMatchDueAt(matchDate, now) {
		return ErrMatchNotDue
	}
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

// historyPlayersQuery loads participants for a set of matches. The
// guest flag uses CASE, not COALESCE(p.is_guest, 0): players.is_guest
// is BOOLEAN on Postgres and INTEGER on SQLite, and Postgres rejects
// COALESCE(boolean, integer) — that broke the production History
// screen while SQLite tests stayed green. CASE WHEN works on both
// (NULL from the LEFT JOIN falls to ELSE 0).
func historyPlayersQuery(placeholders string) string {
	return fmt.Sprintf(`SELECT mp.match_id, mp.player_id, COALESCE(p.name, mp.guest_name, ''),
			CASE WHEN p.is_guest THEN 1 ELSE 0 END, mp.team, mp.goals, mp.assists
		FROM match_players mp LEFT JOIN players p ON p.id = mp.player_id
		WHERE mp.match_id IN (%s) ORDER BY mp.id`, placeholders)
}

// GetHistory returns due matches newest first, optionally only those
// before the given date (YYYY-MM-DD, exclusive) for pagination. A match
// saved for the upcoming Saturday stays hidden until its 19:30 cutoff.
func GetHistory(limit int, before string) ([]Match, error) {
	return GetHistoryAt(limit, before, time.Now())
}

// GetHistoryAt is GetHistory with a supplied time for cutoff tests.
func GetHistoryAt(limit int, before string, now time.Time) ([]Match, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	query := fmt.Sprintf(`SELECT id, match_date, score_blue, score_white, status
		FROM matches WHERE match_date <= %s`, Placeholder(1))
	args := []interface{}{LatestDueSaturday(now)}
	if before != "" {
		query += fmt.Sprintf(` AND match_date < %s`, Placeholder(2))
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
	pq := historyPlayersQuery(placeholders)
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
	return GetPlayerStatsAt(time.Now())
}

// GetPlayerStatsAt is GetPlayerStats with a supplied time for cutoff tests.
func GetPlayerStatsAt(now time.Time) (map[int]*PlayerStats, error) {
	stats := make(map[int]*PlayerStats)
	rows, err := DB.Query(`SELECT id, name FROM players WHERE archived_at IS NULL`)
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

	from, to := statsWindowAt(now)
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
	return GetAttendanceCountsAt(time.Now())
}

// GetAttendanceCountsAt is GetAttendanceCounts with a supplied time.
func GetAttendanceCountsAt(now time.Time) (map[int]int, error) {
	stats, err := GetPlayerStatsAt(now)
	if err != nil {
		return nil, err
	}
	counts := make(map[int]int, len(stats))
	for id, s := range stats {
		counts[id] = s.Played
	}
	return counts, nil
}

// LatestMatchPlayerIDs returns the player IDs who played in the most
// recent due match (the latest Saturday whose 19:30 cutoff has passed
// and that actually has a saved match; skipped Saturdays have no match
// row). Ratings uses it to keep last Saturday's guests in the main flow
// (PR12). It exposes membership only, never counts or ratings.
func LatestMatchPlayerIDs() (map[int]bool, error) {
	return LatestMatchPlayerIDsAt(time.Now())
}

// LatestMatchPlayerIDsAt is LatestMatchPlayerIDs with a supplied time.
func LatestMatchPlayerIDsAt(now time.Time) (map[int]bool, error) {
	ids := map[int]bool{}
	query := fmt.Sprintf(`
		SELECT mp.player_id
		FROM match_players mp
		JOIN matches m ON m.id = mp.match_id
		WHERE mp.player_id IS NOT NULL
		  AND m.match_date = (
			SELECT MAX(match_date) FROM matches WHERE match_date <= %s
		  )`, Placeholder(1))
	rows, err := DB.Query(query, LatestDueSaturday(now))
	if err != nil {
		return ids, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return ids, err
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

// RecentMatchTeams is one due match's final teams by linked player ID.
type RecentMatchTeams struct {
	MatchDate string
	WhiteIDs  []int
	BlueIDs   []int
}

// RecentDueMatchTeams returns the last limit due matches (newest
// first) with their final saved teams, linked players only. Due
// means on/before LatestDueSaturday, so the upcoming Saturday's own
// saved draft is never included: Regenerate must not avoid the
// teams currently on screen. Name-only guest entries have no
// player_id and are excluded.
func RecentDueMatchTeams(limit int, now time.Time) ([]RecentMatchTeams, error) {
	if limit <= 0 {
		return nil, nil
	}
	query := fmt.Sprintf(`SELECT id, match_date FROM matches
		WHERE match_date <= %s ORDER BY match_date DESC LIMIT %s`,
		Placeholder(1), Placeholder(2))
	rows, err := DB.Query(query, LatestDueSaturday(now), limit)
	if err != nil {
		return nil, err
	}
	var matches []RecentMatchTeams
	var ids []int
	for rows.Next() {
		var id int
		var m RecentMatchTeams
		if err := rows.Scan(&id, &m.MatchDate); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
		matches = append(matches, m)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(ids) == 0 {
		return matches, nil
	}
	placeholders, args := BuildInClause(ids)
	pq := fmt.Sprintf(`SELECT match_id, player_id, team FROM match_players
		WHERE player_id IS NOT NULL AND match_id IN (%s)`, placeholders)
	prows, err := DB.Query(pq, args...)
	if err != nil {
		return nil, err
	}
	defer prows.Close()
	byID := make(map[int]*RecentMatchTeams, len(ids))
	for i, id := range ids {
		byID[id] = &matches[i]
	}
	for prows.Next() {
		var matchID, playerID int
		var team string
		if err := prows.Scan(&matchID, &playerID, &team); err != nil {
			return nil, err
		}
		m := byID[matchID]
		if m == nil {
			continue
		}
		if team == "white" {
			m.WhiteIDs = append(m.WhiteIDs, playerID)
		} else if team == "blue" {
			m.BlueIDs = append(m.BlueIDs, playerID)
		}
	}
	return matches, prows.Err()
}
