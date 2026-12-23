package database_test

import (
	"database/sql"
	"path/filepath"
	"time"

	_ "github.com/mattn/go-sqlite3"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"friends-football/internal/database"
)

func israelTime(year int, month time.Month, day, hour, minute int) time.Time {
	loc, err := time.LoadLocation("Asia/Jerusalem")
	Expect(err).NotTo(HaveOccurred())
	return time.Date(year, month, day, hour, minute, 0, 0, loc)
}

var _ = Describe("Match History cutoff, direct save, and seed", func() {
	BeforeEach(func() {
		Expect(database.Init(":memory:")).To(Succeed())
	})

	AfterEach(func() {
		database.Close()
	})

	insertPlayer := func(name, phone string) {
		_, err := database.DB.Exec(
			`INSERT INTO players (name, phone, nickname_aliases) VALUES (?, ?, '[]')`, name, phone)
		Expect(err).NotTo(HaveOccurred())
	}

	It("computes the latest due Saturday at the 19:30 Israel cutoff", func() {
		Expect(database.LatestDueSaturday(israelTime(2026, 12, 25, 23, 59))).To(Equal("2026-12-19"))
		Expect(database.LatestDueSaturday(israelTime(2026, 12, 26, 19, 29))).To(Equal("2026-12-19"))
		Expect(database.LatestDueSaturday(israelTime(2026, 12, 26, 19, 30))).To(Equal("2026-12-26"))
		Expect(database.LatestDueSaturday(israelTime(2026, 12, 26, 19, 31))).To(Equal("2026-12-26"))
		Expect(database.LatestDueSaturday(israelTime(2026, 12, 27, 0, 0))).To(Equal("2026-12-26"))
		Expect(database.LatestDueSaturday(israelTime(2026, 12, 30, 9, 0))).To(Equal("2026-12-26"))

		Expect(database.IsMatchDueAt("2026-12-26", israelTime(2026, 12, 26, 19, 29))).To(BeFalse())
		Expect(database.IsMatchDueAt("2026-12-26", israelTime(2026, 12, 26, 19, 30))).To(BeTrue())
		Expect(database.IsMatchDueAt("2026-12-26", israelTime(2026, 12, 27, 10, 0))).To(BeTrue())
	})

	It("saves draft and history snapshot together, hidden until cutoff", func() {
		insertPlayer("Omer", "+972501111111") // id 1
		insertPlayer("Dan", "+972502222222")  // id 2
		insertPlayer("Dan", "+972503333333")  // id 3: Dan is ambiguous
		insertPlayer("Niv", "+972504444444")  // id 4, creator

		wednesday := israelTime(2026, 12, 23, 12, 0)
		Expect(database.SaveTeamsAt(
			[]database.TeamMember{{Name: "Omer"}, {Name: "Dan"}},
			[]database.TeamMember{{ID: 4, Name: "Niv"}, {Name: "Guest Guy"}},
			4, wednesday)).To(Succeed())

		// Both stores were written immediately.
		var blueJSON, whiteJSON string
		var createdBy int
		err := database.DB.QueryRow(
			`SELECT blue_team, white_team, created_by FROM weekly_drafts WHERE match_date = '2026-12-26'`).
			Scan(&blueJSON, &whiteJSON, &createdBy)
		Expect(err).NotTo(HaveOccurred())
		Expect(blueJSON).To(Equal(`["Omer","Dan"]`))
		Expect(whiteJSON).To(Equal(`["Niv","Guest Guy"]`))
		Expect(createdBy).To(Equal(4))
		exists, err := database.MatchExists("2026-12-26")
		Expect(err).NotTo(HaveOccurred())
		Expect(exists).To(BeTrue())

		// Before Saturday 19:30: no history, no stats, no result/goals.
		beforeCutoff := israelTime(2026, 12, 26, 19, 29)
		matches, err := database.GetHistoryAt(20, "", beforeCutoff)
		Expect(err).NotTo(HaveOccurred())
		Expect(matches).To(BeEmpty())
		stats, err := database.GetPlayerStatsAt(beforeCutoff)
		Expect(err).NotTo(HaveOccurred())
		Expect(stats[1].Played).To(Equal(0))
		Expect(database.SetMatchScoreAt("2026-12-26", 5, 3, 1, beforeCutoff)).
			To(MatchError(database.ErrMatchNotDue))
		goals := 2
		Expect(database.SetMyGoalsAt("2026-12-26", 1, &goals, beforeCutoff)).
			To(MatchError(database.ErrMatchNotDue))

		// At the cutoff the already-saved row appears with no job/write.
		atCutoff := israelTime(2026, 12, 26, 19, 30)
		matches, err = database.GetHistoryAt(20, "", atCutoff)
		Expect(err).NotTo(HaveOccurred())
		Expect(matches).To(HaveLen(1))
		Expect(matches[0].MatchDate).To(Equal("2026-12-26"))
		Expect(matches[0].ScoreBlue).To(BeNil())
		Expect(matches[0].Blue[0].PlayerID).To(Equal(1)) // Omer: unique, linked
		Expect(matches[0].Blue[1].PlayerID).To(Equal(0))
		Expect(matches[0].Blue[1].IsGuest).To(BeTrue()) // Dan: ambiguous, guest name
		Expect(matches[0].White[0].PlayerID).To(Equal(4))
		Expect(matches[0].White[1].IsGuest).To(BeTrue())
		stats, err = database.GetPlayerStatsAt(atCutoff)
		Expect(err).NotTo(HaveOccurred())
		Expect(stats[1].Played).To(Equal(1))

		// Result/goals now work; a later re-save (last saved wins)
		// preserves score, goals, and assists.
		Expect(database.SetMatchScoreAt("2026-12-26", 5, 3, 1, atCutoff)).To(Succeed())
		Expect(database.SetMyGoalsAt("2026-12-26", 1, &goals, atCutoff)).To(Succeed())
		_, err = database.DB.Exec(
			`UPDATE match_players SET assists = 1 WHERE player_id = 1`)
		Expect(err).NotTo(HaveOccurred())

		saturdayEvening := israelTime(2026, 12, 26, 20, 0)
		Expect(database.SaveTeamsAt(
			[]database.TeamMember{{ID: 4, Name: "Niv"}, {ID: 1, Name: "Omer"}},
			[]database.TeamMember{{Name: "Dan"}, {Name: "Guest Guy"}},
			4, saturdayEvening)).To(Succeed())
		matches, err = database.GetHistoryAt(20, "", saturdayEvening)
		Expect(err).NotTo(HaveOccurred())
		Expect(matches).To(HaveLen(1))
		Expect(*matches[0].ScoreBlue).To(Equal(5))
		Expect(*matches[0].ScoreWhite).To(Equal(3))
		Expect(matches[0].Blue[0].Name).To(Equal("Niv"))
		Expect(matches[0].Blue[1].Name).To(Equal("Omer"))
		Expect(*matches[0].Blue[1].Goals).To(Equal(2))
		Expect(*matches[0].Blue[1].Assists).To(Equal(1))

		// Empty save after cutoff cannot delete due history or draft.
		sundayEarly := israelTime(2026, 12, 27, 5, 0) // upcoming is still 26.12
		Expect(database.SaveTeamsAt(nil, nil, 4, sundayEarly)).
			To(MatchError(database.ErrInvalidTeams))
		matches, err = database.GetHistoryAt(20, "", sundayEarly)
		Expect(err).NotTo(HaveOccurred())
		Expect(matches).To(HaveLen(1))
		Expect(*matches[0].ScoreBlue).To(Equal(5))
		err = database.DB.QueryRow(
			`SELECT blue_team FROM weekly_drafts WHERE match_date = '2026-12-26'`).Scan(&blueJSON)
		Expect(err).NotTo(HaveOccurred())
		Expect(blueJSON).To(Equal(`["Niv","Omer"]`))
	})

	It("empty save before cutoff cancels; one-sided/unknown teams change nothing", func() {
		insertPlayer("Omer", "+972501111111") // id 1
		insertPlayer("Dan", "+972502222222")  // id 2
		wednesday := israelTime(2026, 12, 23, 12, 0)

		// Unknown explicit ID: rejected, neither store is written.
		Expect(database.SaveTeamsAt(
			[]database.TeamMember{{ID: 999, Name: "Ghost"}},
			[]database.TeamMember{{ID: 2, Name: "Dan"}}, 1, wednesday)).
			To(MatchError(database.ErrInvalidTeams))
		exists, err := database.MatchExists("2026-12-26")
		Expect(err).NotTo(HaveOccurred())
		Expect(exists).To(BeFalse())

		Expect(database.SaveTeamsAt(
			[]database.TeamMember{{ID: 1, Name: "Omer"}},
			[]database.TeamMember{{ID: 2, Name: "Dan"}}, 1, wednesday)).To(Succeed())

		// One-sided save is rejected and leaves both stores untouched.
		Expect(database.SaveTeamsAt(
			[]database.TeamMember{{ID: 2, Name: "Dan"}}, nil, 1, wednesday)).
			To(MatchError(database.ErrInvalidTeams))
		var blueJSON string
		err = database.DB.QueryRow(
			`SELECT blue_team FROM weekly_drafts WHERE match_date = '2026-12-26'`).Scan(&blueJSON)
		Expect(err).NotTo(HaveOccurred())
		Expect(blueJSON).To(Equal(`["Omer"]`))
		exists, err = database.MatchExists("2026-12-26")
		Expect(err).NotTo(HaveOccurred())
		Expect(exists).To(BeTrue())

		// Both empty before cutoff cancels the scheduled match.
		Expect(database.SaveTeamsAt(nil, nil, 1, israelTime(2026, 12, 24, 12, 0))).To(Succeed())
		exists, err = database.MatchExists("2026-12-26")
		Expect(err).NotTo(HaveOccurred())
		Expect(exists).To(BeFalse())
		err = database.DB.QueryRow(
			`SELECT blue_team FROM weekly_drafts WHERE match_date = '2026-12-26'`).Scan(&blueJSON)
		Expect(err).NotTo(HaveOccurred())
		Expect(blueJSON).To(Equal(`[]`))
		matches, err := database.GetHistoryAt(20, "", israelTime(2026, 12, 27, 10, 0))
		Expect(err).NotTo(HaveOccurred())
		Expect(matches).To(BeEmpty())
	})

	It("seeds the six recorded Saturdays once, linking unique names only", func() {
		database.Close()
		dbPath := filepath.Join(GinkgoT().TempDir(), "seed.db")
		raw, err := sql.Open("sqlite3", dbPath)
		Expect(err).NotTo(HaveOccurred())
		_, err = raw.Exec(`
			CREATE TABLE players (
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
			);
			INSERT INTO players (name, phone) VALUES
				('Din', '+972500000001'),
				('Omri', '+972500000002'),
				('Moti', '+972500000003'),
				('Stav', '+972500000004'),
				('Stav', '+972500000005');
		`)
		Expect(err).NotTo(HaveOccurred())
		Expect(raw.Close()).To(Succeed())

		Expect(database.Init(dbPath)).To(Succeed())
		matches, err := database.GetHistoryAt(20, "", israelTime(2026, 12, 23, 12, 0))
		Expect(err).NotTo(HaveOccurred())
		Expect(matches).To(HaveLen(6))
		dates := []string{}
		for _, m := range matches {
			dates = append(dates, m.MatchDate)
			Expect(m.Status).To(Equal("played"))
			Expect(m.White).To(HaveLen(6))
			Expect(m.Blue).To(HaveLen(6))
		}
		Expect(dates).To(Equal([]string{
			"2026-12-19", "2026-12-12", "2026-11-28", "2026-11-14", "2026-10-31", "2026-10-24"}))
		// 19.12: Whites 10-9 Blues.
		Expect(*matches[0].ScoreWhite).To(Equal(10))
		Expect(*matches[0].ScoreBlue).To(Equal(9))
		// 14.11: Blues 11-7 Whites.
		Expect(*matches[3].ScoreWhite).To(Equal(7))
		Expect(*matches[3].ScoreBlue).To(Equal(11))
		// 31.10: Blues 10-7 Whites.
		Expect(*matches[4].ScoreWhite).To(Equal(7))
		Expect(*matches[4].ScoreBlue).To(Equal(10))

		byName := map[string]database.MatchPlayer{}
		for _, p := range append(matches[0].White, matches[0].Blue...) {
			byName[p.Name] = p
		}
		Expect(byName["Din"].PlayerID).NotTo(Equal(0))  // unique: linked
		Expect(byName["Omri"].PlayerID).NotTo(Equal(0)) // unique: linked
		Expect(byName["Moti"].PlayerID).NotTo(Equal(0)) // unique: linked
		Expect(byName["Stav"].PlayerID).To(Equal(0))    // two Stavs: guest name
		Expect(byName["Stav"].IsGuest).To(BeTrue())
		Expect(byName["Friend Yoav"].IsGuest).To(BeTrue()) // guest, name only
		Expect(byName["Alkabets"].IsGuest).To(BeTrue())    // not registered here

		// Next deploy: no duplicates, migration recorded once.
		database.Close()
		Expect(database.Init(dbPath)).To(Succeed())
		matches, err = database.GetHistoryAt(20, "", israelTime(2026, 12, 23, 12, 0))
		Expect(err).NotTo(HaveOccurred())
		Expect(matches).To(HaveLen(6))
		var applied int
		err = database.DB.QueryRow(
			`SELECT COUNT(*) FROM schema_migrations WHERE version = 3`).Scan(&applied)
		Expect(err).NotTo(HaveOccurred())
		Expect(applied).To(Equal(1))
	})

	It("does not seed into a database with none of the group's players", func() {
		insertPlayer("Zebra", "+972500000009")
		matches, err := database.GetHistoryAt(20, "", israelTime(2026, 12, 23, 12, 0))
		Expect(err).NotTo(HaveOccurred())
		Expect(matches).To(BeEmpty())
		// Migration 4 creates nothing either.
		var count, applied int
		Expect(database.DB.QueryRow(`SELECT COUNT(*) FROM matches`).Scan(&count)).To(Succeed())
		Expect(count).To(Equal(0))
		Expect(database.DB.QueryRow(
			`SELECT COUNT(*) FROM schema_migrations WHERE version = 4`).Scan(&applied)).To(Succeed())
		Expect(applied).To(Equal(1))
	})

	It("fills seed scores on Saturdays already backfilled without a result", func() {
		database.Close()
		dbPath := filepath.Join(GinkgoT().TempDir(), "seed-overlap.db")
		raw, err := sql.Open("sqlite3", dbPath)
		Expect(err).NotTo(HaveOccurred())
		_, err = raw.Exec(`
			CREATE TABLE players (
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
			);
			CREATE TABLE weekly_drafts (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				match_date DATE UNIQUE NOT NULL,
				player_ids TEXT,
				guest_names TEXT,
				status TEXT DEFAULT 'draft',
				blue_team TEXT,
				white_team TEXT,
				score_blue INTEGER,
				score_white INTEGER,
				created_by INTEGER REFERENCES players(id),
				updated_at TEXT DEFAULT CURRENT_TIMESTAMP
			);
			INSERT INTO players (name, phone) VALUES
				('Din', '+972500000001'), ('Omri', '+972500000002'), ('Moti', '+972500000003');
			INSERT INTO weekly_drafts (match_date, blue_team, white_team, score_blue, score_white) VALUES
				('2026-12-19', '["Moti", "Custom Blue"]', '["Din", "Custom White"]', NULL, NULL),
				('2026-12-12', '["Moti"]', '["Din"]', 3, 4),
				('2026-11-28', '["Moti"]', '["Din"]', 5, NULL);
		`)
		Expect(err).NotTo(HaveOccurred())
		Expect(raw.Close()).To(Succeed())

		Expect(database.Init(dbPath)).To(Succeed())
		matches, err := database.GetHistoryAt(20, "", israelTime(2026, 12, 23, 12, 0))
		Expect(err).NotTo(HaveOccurred())
		Expect(matches).To(HaveLen(6)) // 3 backfilled + 3 seeded, no duplicates
		byDate := map[string]database.Match{}
		for _, m := range matches {
			byDate[m.MatchDate] = m
		}

		// Backfilled without a result: recorded score filled, teams kept.
		dec19 := byDate["2026-12-19"]
		Expect(dec19.Status).To(Equal("played"))
		Expect(*dec19.ScoreWhite).To(Equal(10))
		Expect(*dec19.ScoreBlue).To(Equal(9))
		Expect(dec19.Blue[1].Name).To(Equal("Custom Blue"))
		Expect(dec19.White[1].Name).To(Equal("Custom White"))

		// Manual score in the draft is never overwritten by the seed.
		dec12 := byDate["2026-12-12"]
		Expect(dec12.Status).To(Equal("played"))
		Expect(*dec12.ScoreBlue).To(Equal(3))
		Expect(*dec12.ScoreWhite).To(Equal(4))

		// A partial draft score is dropped by the backfill (both NULL),
		// so the recorded seed score fills it.
		nov28 := byDate["2026-11-28"]
		Expect(nov28.Status).To(Equal("played"))
		Expect(*nov28.ScoreBlue).To(Equal(10))
		Expect(*nov28.ScoreWhite).To(Equal(12))

		// Seeded-only dates still created with their recorded scores.
		Expect(*byDate["2026-11-14"].ScoreBlue).To(Equal(11))
		Expect(*byDate["2026-11-14"].ScoreWhite).To(Equal(7))
	})

	It("migration 4 fills production-like v3 rows and is idempotent", func() {
		database.Close()
		dbPath := filepath.Join(GinkgoT().TempDir(), "prod-v3.db")
		raw, err := sql.Open("sqlite3", dbPath)
		Expect(err).NotTo(HaveOccurred())
		_, err = raw.Exec(`
			CREATE TABLE players (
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
			);
			CREATE TABLE matches (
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
			CREATE TABLE match_players (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				match_id INTEGER NOT NULL REFERENCES matches(id),
				player_id INTEGER REFERENCES players(id),
				guest_name TEXT,
				team TEXT NOT NULL CHECK (team IN ('blue','white')),
				goals INTEGER,
				assists INTEGER,
				UNIQUE(match_id, player_id)
			);
			CREATE TABLE schema_migrations (
				version INTEGER PRIMARY KEY,
				name TEXT NOT NULL,
				applied_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
			);
			INSERT INTO players (name, phone) VALUES
				('Din', '+972500000001'), ('Omri', '+972500000002'), ('Moti', '+972500000003');
			INSERT INTO schema_migrations (version, name) VALUES
				(1, 'players'), (2, 'backfill'), (3, 'seed');
			INSERT INTO matches (id, match_date, score_blue, score_white, status) VALUES
				(1, '2026-12-19', NULL, NULL, 'draft'),
				(2, '2026-12-12', NULL, NULL, 'draft'),
				(3, '2026-11-28', NULL, NULL, 'draft'),
				(4, '2026-11-14', 1, 2, 'played'),
				(5, '2026-10-31', 10, NULL, 'draft'),
				(6, '2026-10-03', NULL, NULL, 'draft');
			INSERT INTO match_players (match_id, guest_name, team, goals) VALUES
				(1, 'Friend Yoav', 'white', 2);
		`)
		Expect(err).NotTo(HaveOccurred())
		Expect(raw.Close()).To(Succeed())

		check := func() {
			type row struct {
				blue, white sql.NullInt64
				status      string
			}
			rows := map[string]row{}
			r, err := database.DB.Query(
				`SELECT match_date, score_blue, score_white, status FROM matches`)
			Expect(err).NotTo(HaveOccurred())
			defer r.Close()
			for r.Next() {
				var date string
				var v row
				Expect(r.Scan(&date, &v.blue, &v.white, &v.status)).To(Succeed())
				rows[date] = v
			}
			Expect(r.Err()).NotTo(HaveOccurred())
			Expect(rows).To(HaveLen(6)) // nothing created or deleted
			Expect(rows["2026-12-19"].blue.Int64).To(Equal(int64(9)))
			Expect(rows["2026-12-19"].white.Int64).To(Equal(int64(10)))
			Expect(rows["2026-12-19"].status).To(Equal("played"))
			Expect(rows["2026-12-12"].blue.Int64).To(Equal(int64(7)))
			Expect(rows["2026-12-12"].white.Int64).To(Equal(int64(9)))
			Expect(rows["2026-12-12"].status).To(Equal("played"))
			Expect(rows["2026-11-28"].blue.Int64).To(Equal(int64(10)))
			Expect(rows["2026-11-28"].white.Int64).To(Equal(int64(12)))
			Expect(rows["2026-11-28"].status).To(Equal("played"))
			// Manual and partial scores, and non-seed dates, untouched.
			Expect(rows["2026-11-14"].blue.Int64).To(Equal(int64(1)))
			Expect(rows["2026-11-14"].white.Int64).To(Equal(int64(2)))
			Expect(rows["2026-10-31"].blue.Int64).To(Equal(int64(10)))
			Expect(rows["2026-10-31"].white.Valid).To(BeFalse())
			Expect(rows["2026-10-31"].status).To(Equal("draft"))
			Expect(rows["2026-10-03"].blue.Valid).To(BeFalse())
			Expect(rows["2026-10-03"].status).To(Equal("draft"))
			// Participants/goals preserved.
			var goals int
			Expect(database.DB.QueryRow(
				`SELECT goals FROM match_players WHERE match_id = 1`).Scan(&goals)).To(Succeed())
			Expect(goals).To(Equal(2))
			var applied int
			Expect(database.DB.QueryRow(
				`SELECT COUNT(*) FROM schema_migrations WHERE version = 4`).Scan(&applied)).To(Succeed())
			Expect(applied).To(Equal(1))
		}

		Expect(database.Init(dbPath)).To(Succeed())
		check()
		// Next deploy: idempotent, no change.
		database.Close()
		Expect(database.Init(dbPath)).To(Succeed())
		check()
	})
})
