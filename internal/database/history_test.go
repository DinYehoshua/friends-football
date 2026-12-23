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
	})
})
