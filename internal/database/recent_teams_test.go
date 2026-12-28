package database_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"friends-football/internal/database"
)

var _ = Describe("RecentDueMatchTeams", func() {
	BeforeEach(func() {
		Expect(database.Init(":memory:")).To(Succeed())
	})
	AfterEach(func() { database.Close() })

	It("returns due matches newest first, linked players only, excluding the upcoming Saturday", func() {
		for _, name := range []string{"One", "Two"} {
			_, err := database.DB.Exec(`INSERT INTO players (name, nickname_aliases) VALUES (?, '[]')`, name)
			Expect(err).NotTo(HaveOccurred())
		}
		insertMatch := func(date string) int64 {
			res, err := database.DB.Exec(`INSERT INTO matches (match_date) VALUES (?)`, date)
			Expect(err).NotTo(HaveOccurred())
			id, err := res.LastInsertId()
			Expect(err).NotTo(HaveOccurred())
			return id
		}
		add := func(matchID int64, playerID, guest interface{}, team string) {
			_, err := database.DB.Exec(
				`INSERT INTO match_players (match_id, player_id, guest_name, team) VALUES (?, ?, ?, ?)`,
				matchID, playerID, guest, team)
			Expect(err).NotTo(HaveOccurred())
		}
		older := insertMatch("2027-01-02")
		add(older, 1, nil, "white")
		add(older, 2, nil, "blue")
		add(older, nil, "Friend Yoav", "white") // name-only: excluded
		upcoming := insertMatch("2027-01-09")
		add(upcoming, 1, nil, "white")
		add(upcoming, 2, nil, "white")

		// Wednesday before the 26th: latest due is the 19th.
		now := israelTime(2027, 1, 6, 12, 0)
		recent, err := database.RecentDueMatchTeams(4, now)
		Expect(err).NotTo(HaveOccurred())
		Expect(recent[0].MatchDate).To(Equal("2027-01-02"))
		for _, m := range recent {
			Expect(m.MatchDate).NotTo(Equal("2027-01-09"))
		}
		Expect(recent[0].WhiteIDs).To(Equal([]int{1}))
		Expect(recent[0].BlueIDs).To(Equal([]int{2}))

		// After the cutoff both are due, newest first, limit respected.
		after := israelTime(2027, 1, 10, 10, 0)
		recent, err = database.RecentDueMatchTeams(1, after)
		Expect(err).NotTo(HaveOccurred())
		Expect(recent).To(HaveLen(1))
		Expect(recent[0].MatchDate).To(Equal("2027-01-09"))
	})
})
