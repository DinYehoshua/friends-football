// Package devseed fills a fresh local SQLite database with clearly fake,
// realistic-looking data for the visual-verification harness
// (docs/verification.md). No real names, phones, or emails: phones use
// the reserved 050-000-00xx range and emails use example.invalid.
//
// It refuses to run against Postgres or a database that already has
// players, so it cannot touch production or real local data.
package devseed

import (
	"encoding/json"
	"fmt"
	"time"

	"friends-football/internal/database"
)

type fakePlayer struct {
	name    string
	tier    int
	skill   float64
	fitness float64
	guest   bool
	admin   bool
	// ratedByAdmin=false leaves the player "Not rated" for the dev admin,
	// which is a state the Ratings screen must render well.
	ratedByAdmin bool
}

// 20 regulars across tiers 1-4 plus 5 guests, including long names.
var players = []fakePlayer{
	{"Dev Admin", 1, 7, 4, false, true, false},
	{"Alpha One", 1, 9, 5, false, false, true},
	{"Bravo Two", 1, 8, 4, false, false, true},
	{"Charlie Three", 1, 8, 3, false, false, true},
	{"Delta Four", 1, 7, 4, false, false, true},
	{"Echo Five", 1, 7, 3, false, false, true},
	{"Foxtrot Six", 2, 6, 4, false, false, true},
	{"Golf Seven", 2, 6, 3, false, false, true},
	{"Hotel Eight", 2, 6, 2, false, false, true},
	{"India Nine", 2, 5, 3, false, false, true},
	{"Juliett Ten", 2, 5, 4, false, false, true},
	{"Kilo Eleven", 2, 5, 2, false, false, false},
	{"Lima Twelve", 3, 5, 3, false, false, true},
	{"Mike Thirteen", 3, 4, 2, false, false, true},
	{"November Fourteen", 3, 4, 3, false, false, false},
	{"Oscar Fifteen", 3, 4, 2, false, false, true},
	{"Papa Sixteen", 3, 3, 2, false, false, true},
	{"Quebec Seventeen", 4, 3, 1, false, false, false},
	{"Romeo Eighteen", 4, 3, 2, false, false, true},
	{"Sierra Nineteen", 4, 2, 1, false, false, true},
	{"Friend Nadav", 3, 6, 3, true, false, true},
	{"Friend Of Bravo With Long Name", 3, 5, 2, true, false, false},
	{"Guest Three", 3, 5, 2, true, false, true},
	{"Guest Four", 3, 4, 3, true, false, false},
	{"Guest Five", 3, 7, 4, true, false, true},
}

// Seed inserts the fake data into the already-initialized database.
// The dev admin is player 1 on a fresh database.
func Seed() error {
	if database.ActiveDriver == database.DriverPostgres {
		return fmt.Errorf("devseed refuses to run against Postgres")
	}
	var count int
	if err := database.DB.QueryRow(`SELECT COUNT(*) FROM players`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return fmt.Errorf("devseed needs an empty database, found %d players (delete the local .db file first)", count)
	}

	ids := make([]int, len(players))
	for i, p := range players {
		phone := fmt.Sprintf("05000000%02d", i+1)
		email := fmt.Sprintf("player%02d@example.invalid", i+1)
		admin, guest := 0, 0
		if p.admin {
			admin = 1
		}
		if p.guest {
			guest = 1
		}
		res, err := database.DB.Exec(
			`INSERT INTO players (name, phone, email, base_skill_rating, base_fitness_rating, is_admin, tier, is_guest)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			p.name, phone, email, p.skill, p.fitness, admin, p.tier, guest)
		if err != nil {
			return fmt.Errorf("insert %s: %w", p.name, err)
		}
		id, _ := res.LastInsertId()
		ids[i] = int(id)
	}
	adminID := ids[0]

	// Ratings: the dev admin rates most players (some stay "Not rated");
	// a few other voters rate everyone so base ratings look lived-in.
	for i, p := range players {
		if i == 0 {
			continue
		}
		if p.ratedByAdmin {
			if err := rate(adminID, ids[i], int(p.skill), int(p.fitness)); err != nil {
				return err
			}
		}
		for _, voter := range []int{1, 2, 3} {
			if ids[voter] == ids[i] {
				continue
			}
			skill := int(p.skill) + (voter % 2)
			if skill > 10 {
				skill = 10
			}
			if err := rate(ids[voter], ids[i], skill, int(p.fitness)); err != nil {
				return err
			}
		}
	}

	// Match history: four scored Saturdays + one scoreless, relative to
	// the upcoming Saturday so the feed always looks current. The dev
	// admin plays in all of them (own-row highlight, Won/Lost, goals).
	upcoming, err := time.Parse("2006-01-02", database.GetUpcomingSaturday())
	if err != nil {
		return err
	}
	type match struct {
		weeksAgo          int
		scoreBlue         *int
		scoreWhite        *int
		whiteIdx, blueIdx []int
		adminGoals        int
	}
	ip := func(n int) *int { return &n }
	matches := []match{
		{1, ip(6), ip(4), []int{0, 1, 3, 5, 7, 20}, []int{2, 4, 6, 8, 10, 21}, 2},
		{2, ip(3), ip(3), []int{0, 2, 4, 6, 9, 11}, []int{1, 3, 5, 7, 12, 22}, 1},
		{3, nil, nil, []int{0, 1, 4, 8, 13, 23}, []int{2, 5, 6, 10, 14, 24}, 0},
		{4, ip(8), ip(5), []int{0, 3, 6, 9, 15, 20}, []int{1, 4, 7, 11, 16, 21}, 3},
		{5, ip(2), ip(7), []int{0, 2, 5, 8, 12, 24}, []int{1, 3, 6, 10, 17, 22}, 1},
	}
	for _, m := range matches {
		date := upcoming.AddDate(0, 0, -7*m.weeksAgo).Format("2006-01-02")
		res, err := database.DB.Exec(
			`INSERT INTO matches (match_date, score_blue, score_white, status, created_by) VALUES (?, ?, ?, 'played', ?)`,
			date, m.scoreBlue, m.scoreWhite, adminID)
		if err != nil {
			return fmt.Errorf("insert match %s: %w", date, err)
		}
		matchID, _ := res.LastInsertId()
		for _, side := range []struct {
			team string
			idxs []int
		}{{"white", m.whiteIdx}, {"blue", m.blueIdx}} {
			for _, idx := range side.idxs {
				var goals interface{}
				if idx == 0 && m.adminGoals > 0 {
					goals = m.adminGoals
				}
				if _, err := database.DB.Exec(
					`INSERT INTO match_players (match_id, player_id, team, goals) VALUES (?, ?, ?, ?)`,
					matchID, ids[idx], side.team, goals); err != nil {
					return fmt.Errorf("insert match player: %w", err)
				}
			}
		}
		// One name-only historical guest, as real history contains.
		if m.weeksAgo == 3 {
			if _, err := database.DB.Exec(
				`INSERT INTO match_players (match_id, player_id, guest_name, team) VALUES (?, NULL, 'Friend Someone', 'white')`,
				matchID); err != nil {
				return err
			}
		}
	}

	// Current weekly draft: exactly 12 selected (incl. one guest) with
	// saved teams, so Generate opens on Your Teams. The screenshot
	// script drops it below 12 via the API for the selection state.
	selectedIdx := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 20}
	selectedIDs := make([]int, len(selectedIdx))
	for i, idx := range selectedIdx {
		selectedIDs[i] = ids[idx]
	}
	whiteNames := namesOf(selectedIdx[:6])
	blueNames := namesOf(selectedIdx[6:])
	idsJSON, _ := json.Marshal(selectedIDs)
	whiteJSON, _ := json.Marshal(whiteNames)
	blueJSON, _ := json.Marshal(blueNames)
	if _, err := database.DB.Exec(
		`INSERT INTO weekly_drafts (match_date, player_ids, blue_team, white_team, status, created_by)
		 VALUES (?, ?, ?, ?, 'draft', ?)`,
		database.GetUpcomingSaturday(), string(idsJSON), string(blueJSON), string(whiteJSON), adminID); err != nil {
		return fmt.Errorf("insert draft: %w", err)
	}
	return nil
}

func namesOf(idxs []int) []string {
	names := make([]string, len(idxs))
	for i, idx := range idxs {
		names[i] = players[idx].name
	}
	return names
}

func rate(voterID, targetID, skill, fitness int) error {
	if skill < 1 {
		skill = 1
	}
	if fitness < 1 {
		fitness = 1
	}
	if fitness > 5 {
		fitness = 5
	}
	_, err := database.DB.Exec(
		`INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating) VALUES (?, ?, ?, ?)`,
		voterID, targetID, skill, fitness)
	return err
}
