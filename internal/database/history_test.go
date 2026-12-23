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

var _ = Describe("Match History materialization and seed", func() {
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
	insertDraft := func(date, blue, white string) {
		var b, w interface{}
		if blue != "" {
			b = blue
		}
		if white != "" {
			w = white
		}
		_, err := database.DB.Exec(
			`INSERT INTO weekly_drafts (match_date, blue_team, white_team) VALUES (?, ?, ?)`,
			date, b, w)
		Expect(err).NotTo(HaveOccurred())
	}

	It("materializes at Saturday 19:30, skips team-less Saturdays, is idempotent", func() {
		insertPlayer("Omer", "+972501111111") // id 1
		insertPlayer("Dan", "+972502222222")  // id 2
		insertPlayer("Dan", "+972503333333")  // id 3: Dan is ambiguous
		insertPlayer("Niv", "+972504444444")  // id 4

		insertDraft("2026-12-26", `["Omer", "Dan"]`, `["Niv"]`) // today, not yet due at 19:29
		insertDraft("2026-12-19", `["Omer"]`, `["Dan"]`)        // due
		// 2026-12-12: no draft at all -> skipped
		insertDraft("2026-12-05", "", "")                // draft without teams -> skipped
		insertDraft("2026-11-28", `["Niv"]`, `["Omer"]`) // due
		// A score sitting in the draft must not leak into history:
		// materialized matches start without a result.
		_, err := database.DB.Exec(
			`UPDATE weekly_drafts SET score_blue = 9, score_white = 9 WHERE match_date = '2026-11-28'`)
		Expect(err).NotTo(HaveOccurred())

		created, err := database.MaterializeDueMatches(israelTime(2026, 12, 26, 19, 29))
		Expect(err).NotTo(HaveOccurred())
		Expect(created).To(Equal(2)) // catch-up for 19.12 + 28.11 only

		matches, err := database.GetHistory(20, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(matches).To(HaveLen(2))
		Expect(matches[0].MatchDate).To(Equal("2026-12-19"))
		Expect(matches[0].ScoreBlue).To(BeNil())
		Expect(matches[0].Blue[0].PlayerID).To(Equal(1)) // Omer: unique, linked
		Expect(matches[0].White[0].PlayerID).To(Equal(0))
		Expect(matches[0].White[0].IsGuest).To(BeTrue()) // Dan: ambiguous, guest name
		Expect(matches[1].MatchDate).To(Equal("2026-11-28"))
		Expect(matches[1].ScoreBlue).To(BeNil())

		// Last saved teams win: change today's draft before the cutoff.
		_, err = database.DB.Exec(
			`UPDATE weekly_drafts SET blue_team = '["Niv"]', white_team = '["Omer"]'
			 WHERE match_date = '2026-12-26'`)
		Expect(err).NotTo(HaveOccurred())

		created, err = database.MaterializeDueMatches(israelTime(2026, 12, 26, 19, 31))
		Expect(err).NotTo(HaveOccurred())
		Expect(created).To(Equal(1))

		matches, err = database.GetHistory(20, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(matches).To(HaveLen(3))
		Expect(matches[0].MatchDate).To(Equal("2026-12-26"))
		Expect(matches[0].Blue[0].Name).To(Equal("Niv"))
		Expect(matches[0].White[0].Name).To(Equal("Omer"))

		// Idempotent: running again creates nothing and keeps entries.
		created, err = database.MaterializeDueMatches(israelTime(2026, 12, 27, 10, 0))
		Expect(err).NotTo(HaveOccurred())
		Expect(created).To(Equal(0))
		matches, err = database.GetHistory(20, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(matches).To(HaveLen(3))
	})

	It("catches up several missed Saturdays in one pass", func() {
		insertPlayer("Omer", "+972501111111")
		insertDraft("2026-12-19", `["Omer"]`, `["Guest"]`)
		insertDraft("2026-12-12", `["Guest"]`, `["Omer"]`)

		// Server was down over both cutoffs; first check is Wednesday.
		created, err := database.MaterializeDueMatches(israelTime(2026, 12, 30, 9, 0))
		Expect(err).NotTo(HaveOccurred())
		Expect(created).To(Equal(2))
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
		matches, err := database.GetHistory(20, "")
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
		matches, err = database.GetHistory(20, "")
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
		matches, err := database.GetHistory(20, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(matches).To(BeEmpty())
	})
})
