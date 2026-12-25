package database_test

import (
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"friends-football/internal/database"
)

func TestDatabase(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Database Suite")
}

var _ = Describe("Database", func() {
	BeforeEach(func() {
		// Use in-memory database for each test
		err := database.Init(":memory:")
		Expect(err).NotTo(HaveOccurred())
	})

	AfterEach(func() {
		database.Close()
	})

	Context("Init", func() {
		It("creates tables with correct schema", func() {
			// Verify players table exists with correct columns
			_, err := database.DB.Exec(`
				INSERT INTO players (name, phone, base_skill_rating, base_fitness_rating)
				VALUES ('Test', '+1234567890', 7.5, 2.0)
			`)
			Expect(err).NotTo(HaveOccurred())

			// Verify anonymous_ratings table exists with correct constraints
			_, err = database.DB.Exec(`
				INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating)
				VALUES (1, 1, 8, 2)
			`)
			Expect(err).NotTo(HaveOccurred())
		})

		It("enforces fitness_rating constraint (1-3)", func() {
			database.DB.Exec(`INSERT INTO players (name, phone) VALUES ('A', '+1'), ('B', '+2')`)

			// Valid fitness ratings
			_, err := database.DB.Exec(`INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating) VALUES (1, 2, 5, 1)`)
			Expect(err).NotTo(HaveOccurred())

			_, err = database.DB.Exec(`INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating) VALUES (2, 1, 5, 3)`)
			Expect(err).NotTo(HaveOccurred())

			// Invalid fitness rating (too high)
			_, err = database.DB.Exec(`INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating) VALUES (1, 2, 5, 4)`)
			Expect(err).To(HaveOccurred())

			// Invalid fitness rating (too low)
			_, err = database.DB.Exec(`INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating) VALUES (1, 2, 5, 0)`)
			Expect(err).To(HaveOccurred())
		})

		It("enforces skill_rating constraint (1-10)", func() {
			database.DB.Exec(`INSERT INTO players (name, phone) VALUES ('A', '+1'), ('B', '+2')`)

			// Invalid skill rating (too high)
			_, err := database.DB.Exec(`INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating) VALUES (1, 2, 11, 2)`)
			Expect(err).To(HaveOccurred())

			// Invalid skill rating (too low)
			_, err = database.DB.Exec(`INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating) VALUES (1, 2, 0, 2)`)
			Expect(err).To(HaveOccurred())
		})
	})

	Context("GetPlayersByIDs", func() {
		BeforeEach(func() {
			database.DB.Exec(`INSERT INTO players (id, name, phone, base_skill_rating, base_fitness_rating) VALUES
				(1, 'Alice', '+1111', 8.0, 3.0),
				(2, 'Bob', '+2222', 6.5, 2.0),
				(3, 'Charlie', '+3333', 7.0, 1.0)`)
		})

		It("retrieves players by their IDs", func() {
			players, err := database.GetPlayersByIDs([]int{1, 3})
			Expect(err).NotTo(HaveOccurred())
			Expect(players).To(HaveLen(2))

			names := make(map[string]bool)
			for _, p := range players {
				names[p.Name] = true
			}
			Expect(names).To(HaveKey("Alice"))
			Expect(names).To(HaveKey("Charlie"))
		})

		It("returns empty slice for empty input", func() {
			players, err := database.GetPlayersByIDs([]int{})
			Expect(err).NotTo(HaveOccurred())
			Expect(players).To(BeNil())
		})

		It("returns correct ratings", func() {
			players, err := database.GetPlayersByIDs([]int{1})
			Expect(err).NotTo(HaveOccurred())
			Expect(players).To(HaveLen(1))
			Expect(players[0].BaseSkillRating).To(Equal(8.0))
			Expect(players[0].BaseFitnessRating).To(Equal(3.0))
		})
	})

	Context("ComputeAverageRatings", func() {
		BeforeEach(func() {
			// Create players
			database.DB.Exec(`INSERT INTO players (id, name, phone) VALUES
				(1, 'Alice', '+1111'),
				(2, 'Bob', '+2222'),
				(3, 'Charlie', '+3333'),
				(4, 'Diana', '+4444')`)

			// Add ratings for player 1 (Alice): skill avg=7, fitness avg=2
			database.DB.Exec(`INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating) VALUES
				(2, 1, 6, 1),
				(3, 1, 8, 3),
				(4, 1, 7, 2)`)

			// Add ratings for player 2 (Bob): skill avg=5, fitness avg=3
			database.DB.Exec(`INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating) VALUES
				(1, 2, 4, 3),
				(3, 2, 6, 3)`)
		})

		It("computes correct averages for players with ratings", func() {
			avgs, err := database.ComputeAverageRatings([]int{1, 2})
			Expect(err).NotTo(HaveOccurred())
			Expect(avgs).To(HaveLen(2))

			// Alice: (6+8+7)/3 = 7, (1+3+2)/3 = 2
			Expect(avgs[1].AvgSkillRating).To(Equal(7.0))
			Expect(avgs[1].AvgFitnessRating).To(Equal(2.0))
			Expect(avgs[1].RatingCount).To(Equal(3))

			// Bob: (4+6)/2 = 5, (3+3)/2 = 3
			Expect(avgs[2].AvgSkillRating).To(Equal(5.0))
			Expect(avgs[2].AvgFitnessRating).To(Equal(3.0))
			Expect(avgs[2].RatingCount).To(Equal(2))
		})

		It("excludes players with no ratings", func() {
			avgs, err := database.ComputeAverageRatings([]int{1, 3}) // Charlie has no ratings
			Expect(err).NotTo(HaveOccurred())
			Expect(avgs).To(HaveLen(1))
			Expect(avgs).To(HaveKey(1))
			Expect(avgs).NotTo(HaveKey(3))
		})

		It("returns empty map for players with no ratings", func() {
			avgs, err := database.ComputeAverageRatings([]int{3, 4})
			Expect(err).NotTo(HaveOccurred())
			Expect(avgs).To(BeEmpty())
		})
	})

	Context("RecalculateAllBaseRatings", func() {
		BeforeEach(func() {
			// Create players with default ratings
			database.DB.Exec(`INSERT INTO players (id, name, phone, base_skill_rating, base_fitness_rating) VALUES
				(1, 'Alice', '+1111', 5.0, 2.0),
				(2, 'Bob', '+2222', 5.0, 2.0),
				(3, 'Charlie', '+3333', 5.0, 2.0),
				(4, 'Diana', '+4444', 5.0, 2.0)`)
		})

		It("updates all players with ratings", func() {
			// Add ratings for Alice and Bob
			database.DB.Exec(`INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating) VALUES
				(2, 1, 8, 3),
				(3, 1, 10, 3),
				(1, 2, 4, 1),
				(3, 2, 6, 1)`)

			count, err := database.RecalculateAllBaseRatings()
			Expect(err).NotTo(HaveOccurred())
			Expect(count).To(Equal(2)) // Alice and Bob have ratings

			players, _ := database.GetPlayersByIDs([]int{1, 2, 3, 4})
			playerMap := make(map[int]database.Player)
			for _, p := range players {
				playerMap[p.ID] = p
			}

			// Alice: (8+10)/2 = 9, (3+3)/2 = 3
			Expect(playerMap[1].BaseSkillRating).To(Equal(9.0))
			Expect(playerMap[1].BaseFitnessRating).To(Equal(3.0))

			// Bob: (4+6)/2 = 5, (1+1)/2 = 1
			Expect(playerMap[2].BaseSkillRating).To(Equal(5.0))
			Expect(playerMap[2].BaseFitnessRating).To(Equal(1.0))

			// Charlie and Diana unchanged (no ratings)
			Expect(playerMap[3].BaseSkillRating).To(Equal(5.0))
			Expect(playerMap[3].BaseFitnessRating).To(Equal(2.0))
			Expect(playerMap[4].BaseSkillRating).To(Equal(5.0))
			Expect(playerMap[4].BaseFitnessRating).To(Equal(2.0))
		})

		It("returns 0 when no ratings exist", func() {
			count, err := database.RecalculateAllBaseRatings()
			Expect(err).NotTo(HaveOccurred())
			Expect(count).To(Equal(0))
		})

		It("handles single rating per player", func() {
			database.DB.Exec(`INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating) VALUES
				(2, 1, 7, 2)`)

			count, err := database.RecalculateAllBaseRatings()
			Expect(err).NotTo(HaveOccurred())
			Expect(count).To(Equal(1))

			players, _ := database.GetPlayersByIDs([]int{1})
			Expect(players[0].BaseSkillRating).To(Equal(7.0))
			Expect(players[0].BaseFitnessRating).To(Equal(2.0))
		})

		It("processes all players with ratings in one transaction", func() {
			// Add ratings for all 4 players
			database.DB.Exec(`INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating) VALUES
				(2, 1, 8, 3),
				(1, 2, 6, 2),
				(1, 3, 4, 1),
				(1, 4, 10, 3)`)

			count, err := database.RecalculateAllBaseRatings()
			Expect(err).NotTo(HaveOccurred())
			Expect(count).To(Equal(4))
		})
	})

	Context("Fitness constants", func() {
		It("defines correct categorical values", func() {
			Expect(database.FitnessLow).To(Equal(1))
			Expect(database.FitnessOk).To(Equal(2))
			Expect(database.FitnessGood).To(Equal(3))
			Expect(database.FitnessGreat).To(Equal(4))
			Expect(database.FitnessExcellent).To(Equal(5))
		})
	})

	Context("Versioned migrations", func() {
		It("migrates an existing pre-guest database without losing data", func() {
			// Build a database with the old schema (phone UNIQUE NOT NULL,
			// no is_guest, no schema_migrations) and real data in it.
			database.Close()
			dbPath := filepath.Join(GinkgoT().TempDir(), "old.db")
			raw, err := sql.Open("sqlite3", dbPath)
			Expect(err).NotTo(HaveOccurred())
			_, err = raw.Exec(`
				CREATE TABLE players (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					name TEXT NOT NULL,
					phone TEXT UNIQUE NOT NULL,
					email TEXT UNIQUE,
					nickname_aliases TEXT,
					base_skill_rating REAL DEFAULT 5.0,
					base_fitness_rating REAL DEFAULT 3.0,
					is_admin INTEGER DEFAULT 0,
					tier INTEGER DEFAULT 3
				);
				CREATE TABLE anonymous_ratings (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					voter_id INTEGER REFERENCES players(id),
					target_id INTEGER REFERENCES players(id),
					skill_rating INTEGER CHECK (skill_rating BETWEEN 1 AND 10),
					fitness_rating INTEGER CHECK (fitness_rating BETWEEN 1 AND 5),
					UNIQUE(voter_id, target_id)
				);
				INSERT INTO players (id, name, phone, email, is_admin, tier)
					VALUES (1, 'Omer', '+972501111111', 'omer@example.com', 1, 1),
					       (2, 'Dan', '+972502222222', NULL, 0, 2);
				INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating)
					VALUES (1, 2, 8, 4);
			`)
			Expect(err).NotTo(HaveOccurred())
			Expect(raw.Close()).To(Succeed())

			// Init runs the versioned migrations.
			Expect(database.Init(dbPath)).To(Succeed())

			// Existing data survived, with is_guest defaulting to false.
			var name, email string
			var isGuest int
			err = database.DB.QueryRow(
				`SELECT name, email, is_guest FROM players WHERE id = 1`).Scan(&name, &email, &isGuest)
			Expect(err).NotTo(HaveOccurred())
			Expect(name).To(Equal("Omer"))
			Expect(email).To(Equal("omer@example.com"))
			Expect(isGuest).To(Equal(0))

			var ratingCount int
			err = database.DB.QueryRow(`SELECT COUNT(*) FROM anonymous_ratings`).Scan(&ratingCount)
			Expect(err).NotTo(HaveOccurred())
			Expect(ratingCount).To(Equal(1))

			// Guests can now be inserted without a phone, more than once
			// (NULLs do not collide under UNIQUE).
			_, err = database.DB.Exec(
				`INSERT INTO players (name, phone, is_guest) VALUES ('Guest A', NULL, 1), ('Guest B', NULL, 1)`)
			Expect(err).NotTo(HaveOccurred())

			// Migration 1 is recorded exactly once, and re-running Init
			// (next deploy) is a no-op.
			var applied int
			err = database.DB.QueryRow(
				`SELECT COUNT(*) FROM schema_migrations WHERE version = 1`).Scan(&applied)
			Expect(err).NotTo(HaveOccurred())
			Expect(applied).To(Equal(1))

			database.Close()
			Expect(database.Init(dbPath)).To(Succeed())
			var playerCount int
			err = database.DB.QueryRow(`SELECT COUNT(*) FROM players`).Scan(&playerCount)
			Expect(err).NotTo(HaveOccurred())
			Expect(playerCount).To(Equal(4))
		})

		It("backfills match history from weekly_drafts on unique name match only", func() {
			database.Close()
			dbPath := filepath.Join(GinkgoT().TempDir(), "pre-history.db")
			raw, err := sql.Open("sqlite3", dbPath)
			Expect(err).NotTo(HaveOccurred())
			_, err = raw.Exec(`
				CREATE TABLE players (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					name TEXT NOT NULL,
					phone TEXT UNIQUE NOT NULL,
					email TEXT UNIQUE,
					nickname_aliases TEXT,
					base_skill_rating REAL DEFAULT 5.0,
					base_fitness_rating REAL DEFAULT 3.0,
					is_admin INTEGER DEFAULT 0,
					tier INTEGER DEFAULT 3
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
					('Omer', '+972501111111'), ('Dan', '+972502222222'), ('Dan', '+972503333333');
				INSERT INTO weekly_drafts (match_date, blue_team, white_team, score_blue, score_white) VALUES
					('2027-01-02', '["Omer"]', '["Stranger"]', NULL, NULL),
					('2026-12-05', '["Omer", "Dan"]', '["Stranger"]', 4, 2),
					('2026-11-28', '["Omer"]', '["Dan"]', NULL, NULL),
					('2026-11-21', NULL, NULL, NULL, NULL),
					('2026-11-14', '["Omer"]', NULL, NULL, NULL);
			`)
			Expect(err).NotTo(HaveOccurred())
			Expect(raw.Close()).To(Succeed())

			Expect(database.Init(dbPath)).To(Succeed())

			matches, err := database.GetHistoryAt(20, "", israelTime(2026, 12, 30, 9, 0))
			Expect(err).NotTo(HaveOccurred())
			Expect(matches).To(HaveLen(2)) // team-less/one-sided skipped; upcoming hidden until cutoff

			dec5 := matches[0]
			Expect(dec5.MatchDate).To(Equal("2026-12-05"))
			Expect(dec5.Status).To(Equal("played"))
			Expect(*dec5.ScoreBlue).To(Equal(4))
			Expect(dec5.Blue[0].PlayerID).To(Equal(1)) // Omer: unique match, linked
			Expect(dec5.Blue[1].PlayerID).To(Equal(0)) // Dan: two Dans, kept as guest
			Expect(dec5.Blue[1].Name).To(Equal("Dan"))
			Expect(dec5.White[0].IsGuest).To(BeTrue()) // Stranger

			Expect(matches[1].Status).To(Equal("draft"))
			Expect(matches[1].ScoreBlue).To(BeNil())

			// Re-running Init (next deploy) does not duplicate the backfill.
			database.Close()
			Expect(database.Init(dbPath)).To(Succeed())
			matches, err = database.GetHistoryAt(20, "", israelTime(2026, 12, 30, 9, 0))
			Expect(err).NotTo(HaveOccurred())
			Expect(matches).To(HaveLen(2))
			matches, err = database.GetHistoryAt(20, "", israelTime(2027, 1, 2, 19, 30))
			Expect(err).NotTo(HaveOccurred())
			Expect(matches).To(HaveLen(3)) // backfilled upcoming draft appears at cutoff
			Expect(matches[0].MatchDate).To(Equal("2027-01-02"))
			var applied int
			err = database.DB.QueryRow(
				`SELECT COUNT(*) FROM schema_migrations WHERE version = 2`).Scan(&applied)
			Expect(err).NotTo(HaveOccurred())
			Expect(applied).To(Equal(1))
		})

		It("converts draft guest_names to guest records (migration 6)", func() {
			database.Close()
			dbPath := filepath.Join(GinkgoT().TempDir(), "pre-guest-draft.db")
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
					is_guest INTEGER DEFAULT 0,
					archived_at TIMESTAMP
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
				INSERT INTO players (id, name, phone, is_guest) VALUES
					(1, 'Omer', '+972501111111', 0), (2, 'Guest A', NULL, 1);
				INSERT INTO weekly_drafts (match_date, player_ids, guest_names) VALUES
					('2027-01-02', '[1]', '["Guest A", "Brand New"]'),
					('2027-01-09', '[1]', NULL);
			`)
			Expect(err).NotTo(HaveOccurred())
			Expect(raw.Close()).To(Succeed())

			Expect(database.Init(dbPath)).To(Succeed())

			var playerIDs, guestNames string
			err = database.DB.QueryRow(
				`SELECT player_ids, guest_names FROM weekly_drafts WHERE match_date = '2027-01-02'`).
				Scan(&playerIDs, &guestNames)
			Expect(err).NotTo(HaveOccurred())
			Expect(guestNames).To(Equal("[]"))

			var brandNewID int
			err = database.DB.QueryRow(
				`SELECT id FROM players WHERE name = 'Brand New' AND is_guest = 1`).Scan(&brandNewID)
			Expect(err).NotTo(HaveOccurred())
			Expect(playerIDs).To(Equal("[1,2," + strconv.Itoa(brandNewID) + "]"))

			// Guest A was reused, not duplicated; migration recorded once.
			var count, applied int
			err = database.DB.QueryRow(`SELECT COUNT(*) FROM players WHERE name = 'Guest A'`).Scan(&count)
			Expect(err).NotTo(HaveOccurred())
			Expect(count).To(Equal(1))
			err = database.DB.QueryRow(
				`SELECT COUNT(*) FROM schema_migrations WHERE version = 6`).Scan(&applied)
			Expect(err).NotTo(HaveOccurred())
			Expect(applied).To(Equal(1))

			// Re-running Init (next deploy) changes nothing.
			database.Close()
			Expect(database.Init(dbPath)).To(Succeed())
			err = database.DB.QueryRow(`SELECT COUNT(*) FROM players`).Scan(&count)
			Expect(err).NotTo(HaveOccurred())
			Expect(count).To(Equal(3))
		})
	})
})
