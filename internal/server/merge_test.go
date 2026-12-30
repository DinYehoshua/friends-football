package server

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"friends-football/internal/database"
)

// Seed IDs (seedTestPlayers): Omer=1, Dan=2, Niv=3, Admin=13.
var _ = Describe("Merge guests (PR12, guest-into-regular 2026-12-27)", func() {
	var adminCookie, danCookie *http.Cookie

	BeforeEach(func() {
		adminCookie = loginAsPlayer("+972509090909")
		danCookie = loginAsPlayer("+972502222222")
	})

	insertGuest := func(name, phone, aliases string) int {
		var phoneArg interface{}
		if phone != "" {
			phoneArg = phone
		}
		res, err := database.DB.Exec(`
			INSERT INTO players (name, phone, nickname_aliases, base_skill_rating, base_fitness_rating, is_admin, tier, is_guest)
			VALUES (?, ?, ?, 5.0, 2.0, 0, 3, 1)`, name, phoneArg, aliases)
		Expect(err).NotTo(HaveOccurred())
		id, err := res.LastInsertId()
		Expect(err).NotTo(HaveOccurred())
		return int(id)
	}

	insertRating := func(voterID, targetID, skill, fitness int) {
		_, err := database.DB.Exec(`
			INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating)
			VALUES (?, ?, ?, ?)`, voterID, targetID, skill, fitness)
		Expect(err).NotTo(HaveOccurred())
	}

	ratingOf := func(voterID, targetID int) (int, int, bool) {
		var skill, fitness int
		err := database.DB.QueryRow(
			`SELECT skill_rating, fitness_rating FROM anonymous_ratings WHERE voter_id = ? AND target_id = ?`,
			voterID, targetID).Scan(&skill, &fitness)
		if err != nil {
			return 0, 0, false
		}
		return skill, fitness, true
	}

	insertMatch := func(date string) int {
		res, err := database.DB.Exec(
			`INSERT INTO matches (match_date, status) VALUES (?, 'played')`, date)
		Expect(err).NotTo(HaveOccurred())
		id, err := res.LastInsertId()
		Expect(err).NotTo(HaveOccurred())
		return int(id)
	}

	insertMatchPlayer := func(matchID, playerID int, team string, goals interface{}) {
		_, err := database.DB.Exec(`
			INSERT INTO match_players (match_id, player_id, team, goals)
			VALUES (?, ?, ?, ?)`, matchID, playerID, team, goals)
		Expect(err).NotTo(HaveOccurred())
	}

	merge := func(cookie *http.Cookie, survivorID, mergedID int) *httptest.ResponseRecorder {
		req := makeJSONRequest("POST", "/api/admin/players/merge", map[string]interface{}{
			"survivor_id": survivorID, "merged_id": mergedID,
		})
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		testServer.ServeHTTP(w, req)
		return w
	}

	It("rejects unauthenticated and non-admin requests", func() {
		s := insertGuest("Survivor Guest", "", `[]`)
		m := insertGuest("Merged Guest", "", `[]`)
		Expect(merge(nil, s, m).Code).To(Equal(http.StatusUnauthorized))
		Expect(merge(danCookie, s, m).Code).To(Equal(http.StatusForbidden))
	})

	It("guards self-merge, regular merged away, archived and missing records", func() {
		s := insertGuest("Survivor Guest", "", `[]`)
		m := insertGuest("Merged Guest", "", `[]`)
		Expect(merge(adminCookie, s, s).Code).To(Equal(http.StatusBadRequest))
		// Dan (2) is a regular player: never merged away.
		Expect(merge(adminCookie, s, 2).Code).To(Equal(http.StatusBadRequest))
		Expect(merge(adminCookie, s, 99999).Code).To(Equal(http.StatusNotFound))
		Expect(merge(adminCookie, 99999, m).Code).To(Equal(http.StatusNotFound))

		_, err := database.DB.Exec(
			`UPDATE players SET archived_at = CURRENT_TIMESTAMP WHERE id = ?`, m)
		Expect(err).NotTo(HaveOccurred())
		Expect(merge(adminCookie, s, m).Code).To(Equal(http.StatusBadRequest))
		Expect(merge(adminCookie, 2, m).Code).To(Equal(http.StatusBadRequest))
	})

	It("merges a guest into a regular survivor (the two-Hirsh case)", func() {
		// Dan (2) is the regular survivor; the guest shares his name.
		var danPhone string
		var danTier int
		var danAdmin bool
		Expect(database.DB.QueryRow(
			`SELECT COALESCE(phone, ''), tier, is_admin FROM players WHERE id = 2`).
			Scan(&danPhone, &danTier, &danAdmin)).To(Succeed())
		guest := insertGuest("Dan", "0529999999", `["Danny"]`)

		// Omer rated both: the regular survivor's rating wins.
		insertRating(1, 2, 7, 4)
		insertRating(1, guest, 3, 2)
		// Niv rated only the guest: his rating moves to Dan.
		insertRating(3, guest, 8, 5)
		// Dan rated the guest: would become a self-rating, dropped.
		insertRating(2, guest, 6, 3)

		match := insertMatch("2026-12-19")
		insertMatchPlayer(match, guest, "blue", 1)
		_, err := database.DB.Exec(`
			INSERT INTO weekly_drafts (match_date, player_ids, blue_team, white_team)
			VALUES ('2026-12-26', ?, ?, ?)`,
			"[1,"+strconv.Itoa(guest)+"]", `["Omer","Dan"]`, `["Niv"]`)
		Expect(err).NotTo(HaveOccurred())

		w := merge(adminCookie, 2, guest)
		Expect(w.Code).To(Equal(http.StatusOK))
		Expect(w.Body.String()).NotTo(ContainSubstring("skill"))
		Expect(w.Body.String()).NotTo(ContainSubstring("fitness"))

		// Survivor identity untouched: phone, tier, admin, not a guest.
		var phone, aliases string
		var tier int
		var isAdmin, isGuest bool
		Expect(database.DB.QueryRow(
			`SELECT COALESCE(phone, ''), COALESCE(nickname_aliases, ''), tier, is_admin, is_guest
			 FROM players WHERE id = 2`).
			Scan(&phone, &aliases, &tier, &isAdmin, &isGuest)).To(Succeed())
		Expect(phone).To(Equal(danPhone))
		Expect(tier).To(Equal(danTier))
		Expect(isAdmin).To(Equal(danAdmin))
		Expect(isGuest).To(BeFalse())
		// Guest alias unioned; the shared name needs no alias entry.
		Expect(aliases).To(ContainSubstring("Danny"))
		Expect(strings.Count(aliases, `"Dan"`)).To(Equal(0))

		skill, fitness, found := ratingOf(1, 2)
		Expect(found).To(BeTrue())
		Expect(skill).To(Equal(7))
		Expect(fitness).To(Equal(4))
		skill, fitness, found = ratingOf(3, 2)
		Expect(found).To(BeTrue())
		Expect(skill).To(Equal(8))
		Expect(fitness).To(Equal(5))
		_, _, found = ratingOf(2, 2)
		Expect(found).To(BeFalse())

		var links int
		Expect(database.DB.QueryRow(
			`SELECT COUNT(*) FROM match_players WHERE match_id = ? AND player_id = 2`,
			match).Scan(&links)).To(Succeed())
		Expect(links).To(Equal(1))
		var playerIDs string
		Expect(database.DB.QueryRow(
			`SELECT CAST(player_ids AS TEXT) FROM weekly_drafts WHERE match_date = '2026-12-26'`).
			Scan(&playerIDs)).To(Succeed())
		Expect(playerIDs).To(Equal("[1,2]"))

		var count int
		Expect(database.DB.QueryRow(
			`SELECT COUNT(*) FROM players WHERE id = ?`, guest).Scan(&count)).To(Succeed())
		Expect(count).To(Equal(0))
	})

	It("moves ratings, aliases, phone, history and draft to the survivor", func() {
		survivor := insertGuest("Moshe Levi", "", `["Suri"]`)
		merged := insertGuest("Mosh", "0521234567", `["Moshik", "Suri"]`)

		// Omer rated both: the survivor's rating wins.
		insertRating(1, survivor, 7, 4)
		insertRating(1, merged, 3, 2)
		// Dan rated only the merged record: his rating moves.
		insertRating(2, merged, 8, 5)
		// Niv rated only the survivor: untouched.
		insertRating(3, survivor, 6, 3)

		// Both played the same match (survivor white, no goals;
		// merged blue, 2 goals): one link stays, survivor's team,
		// goals coalesce. A second match has only the merged guest.
		both := insertMatch("2026-12-19")
		insertMatchPlayer(both, survivor, "white", nil)
		insertMatchPlayer(both, merged, "blue", 2)
		onlyMerged := insertMatch("2026-12-12")
		insertMatchPlayer(onlyMerged, merged, "blue", 1)

		// Draft selection + saved team names reference both records.
		_, err := database.DB.Exec(`
			INSERT INTO weekly_drafts (match_date, player_ids, blue_team, white_team)
			VALUES ('2026-12-26', ?, ?, ?)`,
			"[1,"+strconv.Itoa(survivor)+","+strconv.Itoa(merged)+",2]",
			`["Omer","Mosh"]`, `["Moshe Levi","Mosh"]`)
		Expect(err).NotTo(HaveOccurred())

		w := merge(adminCookie, survivor, merged)
		Expect(w.Code).To(Equal(http.StatusOK))
		// The response must never carry ratings.
		Expect(w.Body.String()).NotTo(ContainSubstring("skill"))
		Expect(w.Body.String()).NotTo(ContainSubstring("fitness"))
		var resp MergeGuestsResponse
		decodeResponse(w, &resp)
		Expect(resp.SurvivorID).To(Equal(survivor))
		Expect(resp.MergedID).To(Equal(merged))

		// Ratings: conflict kept survivor's, Dan's moved, Niv's stays.
		skill, fitness, found := ratingOf(1, survivor)
		Expect(found).To(BeTrue())
		Expect(skill).To(Equal(7))
		Expect(fitness).To(Equal(4))
		skill, fitness, found = ratingOf(2, survivor)
		Expect(found).To(BeTrue())
		Expect(skill).To(Equal(8))
		Expect(fitness).To(Equal(5))
		skill, _, found = ratingOf(3, survivor)
		Expect(found).To(BeTrue())
		Expect(skill).To(Equal(6))
		var mergedRatings int
		Expect(database.DB.QueryRow(
			`SELECT COUNT(*) FROM anonymous_ratings WHERE target_id = ? OR voter_id = ?`,
			merged, merged).Scan(&mergedRatings)).To(Succeed())
		Expect(mergedRatings).To(Equal(0))

		// History: one link in the shared match, moved link in the other.
		var team string
		var goals *int
		Expect(database.DB.QueryRow(
			`SELECT team, goals FROM match_players WHERE match_id = ? AND player_id = ?`,
			both, survivor).Scan(&team, &goals)).To(Succeed())
		Expect(team).To(Equal("white"))
		Expect(goals).NotTo(BeNil())
		Expect(*goals).To(Equal(2))
		var links int
		Expect(database.DB.QueryRow(
			`SELECT COUNT(*) FROM match_players WHERE player_id = ?`,
			survivor).Scan(&links)).To(Succeed())
		Expect(links).To(Equal(2))
		Expect(database.DB.QueryRow(
			`SELECT COUNT(*) FROM match_players WHERE player_id = ?`,
			merged).Scan(&links)).To(Succeed())
		Expect(links).To(Equal(0))

		// Draft: selection de-duplicated onto the survivor, team
		// names rewritten and de-duplicated.
		var playerIDs, blue, white string
		Expect(database.DB.QueryRow(
			`SELECT CAST(player_ids AS TEXT), CAST(blue_team AS TEXT), CAST(white_team AS TEXT)
			 FROM weekly_drafts WHERE match_date = '2026-12-26'`).
			Scan(&playerIDs, &blue, &white)).To(Succeed())
		Expect(playerIDs).To(Equal("[1," + strconv.Itoa(survivor) + ",2]"))
		Expect(blue).To(Equal(`["Omer","Moshe Levi"]`))
		Expect(white).To(Equal(`["Moshe Levi"]`))

		// Survivor gained the aliases (union + merged name), the
		// phone, and base ratings averaged from the merged ratings.
		var aliases, phone string
		var baseSkill, baseFitness float64
		Expect(database.DB.QueryRow(
			`SELECT nickname_aliases, COALESCE(phone, ''), base_skill_rating, base_fitness_rating
			 FROM players WHERE id = ?`, survivor).
			Scan(&aliases, &phone, &baseSkill, &baseFitness)).To(Succeed())
		Expect(aliases).To(ContainSubstring("Suri"))
		Expect(aliases).To(ContainSubstring("Moshik"))
		Expect(aliases).To(ContainSubstring(`"Mosh"`))
		Expect(strings.Count(aliases, "Suri")).To(Equal(1))
		Expect(phone).To(Equal("0521234567"))
		Expect(baseSkill).To(BeNumerically("~", 7.0, 0.001))   // (7+8+6)/3
		Expect(baseFitness).To(BeNumerically("~", 4.0, 0.001)) // (4+5+3)/3

		// The merged record is gone and never reappears in the list.
		var count int
		Expect(database.DB.QueryRow(
			`SELECT COUNT(*) FROM players WHERE id = ?`, merged).Scan(&count)).To(Succeed())
		Expect(count).To(Equal(0))

		req := httptest.NewRequest("GET", "/api/players", nil)
		req.AddCookie(danCookie)
		rec := httptest.NewRecorder()
		testServer.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK))
		var players []PlayerResponse
		decodeResponse(rec, &players)
		for _, p := range players {
			Expect(p.ID).NotTo(Equal(merged))
		}
	})

	It("keeps the survivor's phone when both records have one", func() {
		survivor := insertGuest("Keeper", "0501111111", `[]`)
		merged := insertGuest("Keeper Two", "0502222222", `[]`)
		Expect(merge(adminCookie, survivor, merged).Code).To(Equal(http.StatusOK))
		var phone string
		Expect(database.DB.QueryRow(
			`SELECT COALESCE(phone, '') FROM players WHERE id = ?`, survivor).
			Scan(&phone)).To(Succeed())
		Expect(phone).To(Equal("0501111111"))
	})

	It("flags last-match and current-draft guests in GET /api/players (Ratings grouping)", func() {
		recent := insertGuest("Recent Guest", "", `[]`)
		older := insertGuest("Older Guest", "", `[]`)
		drafted := insertGuest("Drafted Guest", "", `[]`)

		latest := database.LatestDueSaturday(time.Now())
		latestTime, err := time.Parse("2006-01-02", latest)
		Expect(err).NotTo(HaveOccurred())
		insertMatchPlayer(insertMatch(latest), recent, "white", nil)
		insertMatchPlayer(
			insertMatch(latestTime.AddDate(0, 0, -7).Format("2006-01-02")),
			older, "blue", nil)
		Expect(database.SaveCurrentDraft([]int{drafted})).To(Succeed())

		req := httptest.NewRequest("GET", "/api/players", nil)
		req.AddCookie(danCookie)
		rec := httptest.NewRecorder()
		testServer.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK))
		var players []PlayerResponse
		decodeResponse(rec, &players)
		byID := map[int]PlayerResponse{}
		for _, p := range players {
			byID[p.ID] = p
		}
		Expect(byID[recent].PlayedLastMatch).To(BeTrue())
		Expect(byID[recent].InCurrentDraft).To(BeFalse())
		Expect(byID[older].PlayedLastMatch).To(BeFalse())
		Expect(byID[older].InCurrentDraft).To(BeFalse())
		Expect(byID[drafted].InCurrentDraft).To(BeTrue())
		Expect(byID[drafted].PlayedLastMatch).To(BeFalse())
	})
})
