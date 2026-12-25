package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"friends-football/internal/database"
)

// pastDate returns a YYYY-MM-DD date n days before today (Israel).
func pastDate(daysAgo int) string {
	t, _ := time.Parse("2006-01-02", database.TodayIsrael())
	return t.AddDate(0, 0, -daysAgo).Format("2006-01-02")
}

// seedMatch saves teams for a past date and optionally a score.
// Player IDs from seedTestPlayers: Omer=1, Dan=2, Niv=3, Ben=10, Admin=13.
func seedMatch(daysAgo int, blue, white []database.TeamMember, scoreBlue, scoreWhite *int) string {
	date := pastDate(daysAgo)
	Expect(database.SaveMatchTeams(date, blue, white, 13)).To(Succeed())
	if scoreBlue != nil {
		Expect(database.SetMatchScore(date, *scoreBlue, *scoreWhite, 13)).To(Succeed())
	}
	return date
}

func intPtr(v int) *int { return &v }

var _ = Describe("Match History", func() {
	Describe("POST /api/draft/teams (admin-only, draft + history snapshot)", func() {
		It("rejects non-admins; admin save updates draft and scheduled match", func() {
			body := map[string]interface{}{
				"blue_team":      []string{"Omer", "Niv"},
				"white_team":     []string{"Dan", "Guest Guy"},
				"blue_team_ids":  []int{1, 3},
				"white_team_ids": []int{2, 0},
			}
			req := makeJSONRequest("POST", "/api/draft/teams", body)
			req.AddCookie(loginAsPlayer("+972501111111")) // Omer, not admin
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusForbidden))

			admin := loginAsPlayer("+972509090909")
			req = makeJSONRequest("POST", "/api/draft/teams", body)
			req.AddCookie(admin)
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))

			// The draft holds the teams...
			req = httptest.NewRequest("GET", "/api/draft/current", nil)
			req.AddCookie(admin)
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))
			var draft map[string]interface{}
			decodeResponse(w, &draft)
			Expect(draft["blue_team"]).To(Equal([]interface{}{"Omer", "Niv"}))
			Expect(draft["white_team"]).To(Equal([]interface{}{"Dan", "Guest Guy"}))

			// The normalized match exists immediately, but GetHistory
			// hides it until Saturday 19:30.
			upcoming := database.GetUpcomingSaturday()
			exists, err := database.MatchExists(upcoming)
			Expect(err).NotTo(HaveOccurred())
			Expect(exists).To(BeTrue())
			matches, err := database.GetHistory(20, "")
			Expect(err).NotTo(HaveOccurred())
			if database.IsMatchDueAt(upcoming, time.Now()) {
				Expect(matches).To(HaveLen(1))
				Expect(matches[0].MatchDate).To(Equal(upcoming))
			} else {
				Expect(matches).To(BeEmpty())
			}

			// Re-saving through the same endpoint admin Share uses
			// replaces both stores (last saved wins).
			req = makeJSONRequest("POST", "/api/draft/teams", map[string]interface{}{
				"blue_team":  []string{"Dan"},
				"white_team": []string{"Omer"},
			})
			req.AddCookie(admin)
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))
			d, err := database.GetCurrentDraft()
			Expect(err).NotTo(HaveOccurred())
			Expect(d.BlueTeam).To(Equal([]string{"Dan"}))
			Expect(d.WhiteTeam).To(Equal([]string{"Omer"}))
			rows, err := database.DB.Query(
				`SELECT mp.team, COALESCE(p.name, mp.guest_name)
				 FROM match_players mp JOIN matches m ON m.id = mp.match_id LEFT JOIN players p ON p.id = mp.player_id
				 WHERE m.match_date = ? ORDER BY mp.team, mp.id`, upcoming)
			Expect(err).NotTo(HaveOccurred())
			defer rows.Close()
			split := []string{}
			for rows.Next() {
				var team, name string
				Expect(rows.Scan(&team, &name)).To(Succeed())
				split = append(split, team+":"+name)
			}
			Expect(rows.Err()).NotTo(HaveOccurred())
			Expect(split).To(Equal([]string{"blue:Dan", "white:Omer"}))
		})

		It("rejects one-sided teams; empty save cancels only before cutoff", func() {
			admin := loginAsPlayer("+972509090909")
			save := func(body map[string]interface{}) int {
				req := makeJSONRequest("POST", "/api/draft/teams", body)
				req.AddCookie(admin)
				w := httptest.NewRecorder()
				testServer.ServeHTTP(w, req)
				return w.Code
			}
			Expect(save(map[string]interface{}{
				"blue_team": []string{"Omer"}, "white_team": []string{"Dan"},
			})).To(Equal(http.StatusOK))
			Expect(save(map[string]interface{}{
				"blue_team": []string{"Dan"}, "white_team": []string{},
			})).To(Equal(http.StatusBadRequest))
			d, err := database.GetCurrentDraft()
			Expect(err).NotTo(HaveOccurred())
			Expect(d.BlueTeam).To(Equal([]string{"Omer"}))
			Expect(d.WhiteTeam).To(Equal([]string{"Dan"}))

			upcoming := database.GetUpcomingSaturday()
			code := save(map[string]interface{}{
				"blue_team": []string{}, "white_team": []string{},
			})
			exists, err := database.MatchExists(upcoming)
			Expect(err).NotTo(HaveOccurred())
			if database.IsMatchDueAt(upcoming, time.Now()) {
				Expect(code).To(Equal(http.StatusBadRequest))
				Expect(exists).To(BeTrue()) // due history cannot be deleted
			} else {
				Expect(code).To(Equal(http.StatusOK))
				Expect(exists).To(BeFalse()) // cancelled before cutoff
			}
		})
	})

	Describe("PUT /api/history/{date}/score", func() {
		It("lets any signed-in player enter and edit a result", func() {
			date := seedMatch(7,
				[]database.TeamMember{{ID: 1, Name: "Omer"}},
				[]database.TeamMember{{ID: 2, Name: "Dan"}}, nil, nil)

			// Non-admin player edits the result.
			req := makeJSONRequest("PUT", "/api/history/"+date+"/score",
				map[string]int{"score_blue": 5, "score_white": 3})
			req.AddCookie(loginAsPlayer("+972501111111")) // Omer
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))

			// Another non-admin corrects it.
			req = makeJSONRequest("PUT", "/api/history/"+date+"/score",
				map[string]int{"score_blue": 6, "score_white": 3})
			req.AddCookie(loginAsPlayer("+972502222222")) // Dan
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))

			matches, err := database.GetHistory(20, "")
			Expect(err).NotTo(HaveOccurred())
			Expect(*matches[0].ScoreBlue).To(Equal(6))
			Expect(matches[0].Status).To(Equal("played"))

			// Signed out: rejected.
			req = makeJSONRequest("PUT", "/api/history/"+date+"/score",
				map[string]int{"score_blue": 1, "score_white": 1})
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusUnauthorized))
		})

		It("validates scores and unknown dates", func() {
			cookie := loginAsPlayer("+972501111111")
			for _, body := range []map[string]int{
				{"score_blue": -1, "score_white": 0},
				{"score_blue": 100, "score_white": 0},
			} {
				req := makeJSONRequest("PUT", "/api/history/"+pastDate(7)+"/score", body)
				req.AddCookie(cookie)
				w := httptest.NewRecorder()
				testServer.ServeHTTP(w, req)
				Expect(w.Code).To(Equal(http.StatusBadRequest))
			}
			req := makeJSONRequest("PUT", "/api/history/"+pastDate(30)+"/score",
				map[string]int{"score_blue": 1, "score_white": 1})
			req.AddCookie(cookie)
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusNotFound))
		})
	})

	Describe("PUT /api/history/{date}/teams (admin-only historical edit)", func() {
		It("rejects non-admins; admin edit preserves score and goals", func() {
			date := seedMatch(7,
				[]database.TeamMember{{ID: 1, Name: "Omer"}},
				[]database.TeamMember{{ID: 2, Name: "Dan"}},
				intPtr(5), intPtr(3))
			// Omer entered his goals before the correction.
			req := makeJSONRequest("PUT", "/api/history/"+date+"/my-goals",
				map[string]int{"goals": 2})
			req.AddCookie(loginAsPlayer("+972501111111"))
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))

			body := map[string]interface{}{
				"blue_team":      []string{"Dan"},
				"white_team":     []string{"Omer", "Guest Guy"},
				"blue_team_ids":  []int{2},
				"white_team_ids": []int{1, 0},
			}
			req = makeJSONRequest("PUT", "/api/history/"+date+"/teams", body)
			req.AddCookie(loginAsPlayer("+972501111111")) // Omer, not admin
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusForbidden))

			req = makeJSONRequest("PUT", "/api/history/"+date+"/teams", body)
			req.AddCookie(loginAsPlayer("+972509090909")) // Admin
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))

			matches, err := database.GetHistory(20, "")
			Expect(err).NotTo(HaveOccurred())
			Expect(matches).To(HaveLen(1))
			Expect(*matches[0].ScoreBlue).To(Equal(5)) // score preserved
			Expect(matches[0].Blue[0].Name).To(Equal("Dan"))
			Expect(matches[0].White[0].Name).To(Equal("Omer"))
			Expect(matches[0].White[0].Goals).NotTo(BeNil())
			Expect(*matches[0].White[0].Goals).To(Equal(2)) // goals preserved
			Expect(matches[0].White[1].IsGuest).To(BeTrue())
		})

		It("404s for a date with no history entry and validates teams", func() {
			admin := loginAsPlayer("+972509090909")
			req := makeJSONRequest("PUT", "/api/history/"+pastDate(30)+"/teams",
				map[string]interface{}{"blue_team": []string{"Omer"}, "white_team": []string{"Dan"}})
			req.AddCookie(admin)
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusNotFound))

			date := seedMatch(7,
				[]database.TeamMember{{ID: 1, Name: "Omer"}},
				[]database.TeamMember{{ID: 2, Name: "Dan"}}, nil, nil)
			req = makeJSONRequest("PUT", "/api/history/"+date+"/teams",
				map[string]interface{}{"blue_team": []string{}, "white_team": []string{"Dan"}})
			req.AddCookie(admin)
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusBadRequest))
		})
	})

	Describe("PUT /api/history/{date}/teams picker payload validation", func() {
		It("accepts player IDs + explicit guest; guest never links by name", func() {
			date := seedMatch(7,
				[]database.TeamMember{{ID: 1, Name: "Omer"}},
				[]database.TeamMember{{ID: 2, Name: "Dan"}}, nil, nil)
			admin := loginAsPlayer("+972509090909")
			// Guest named exactly like a registered player (Dan) must stay
			// a name-only guest, not silently link to Dan's record.
			req := makeJSONRequest("PUT", "/api/history/"+date+"/teams",
				map[string]interface{}{
					"blue":  []map[string]interface{}{{"player_id": 1}, {"guest_name": "Dan"}},
					"white": []map[string]interface{}{{"player_id": 3}},
				})
			req.AddCookie(admin)
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))

			matches, err := database.GetHistory(20, "")
			Expect(err).NotTo(HaveOccurred())
			Expect(matches[0].Blue).To(HaveLen(2))
			Expect(matches[0].Blue[1].Name).To(Equal("Dan"))
			Expect(matches[0].Blue[1].IsGuest).To(BeTrue())
			Expect(matches[0].Blue[1].PlayerID).To(Equal(0))
		})

		It("rejects unknown IDs, duplicates, and ambiguous slots", func() {
			date := seedMatch(7,
				[]database.TeamMember{{ID: 1, Name: "Omer"}},
				[]database.TeamMember{{ID: 2, Name: "Dan"}}, nil, nil)
			admin := loginAsPlayer("+972509090909")
			put := func(body map[string]interface{}) int {
				req := makeJSONRequest("PUT", "/api/history/"+date+"/teams", body)
				req.AddCookie(admin)
				w := httptest.NewRecorder()
				testServer.ServeHTTP(w, req)
				return w.Code
			}
			// Unknown player ID.
			Expect(put(map[string]interface{}{
				"blue":  []map[string]interface{}{{"player_id": 99999}},
				"white": []map[string]interface{}{{"player_id": 2}},
			})).To(Equal(http.StatusBadRequest))
			// Same player on both teams.
			Expect(put(map[string]interface{}{
				"blue":  []map[string]interface{}{{"player_id": 1}},
				"white": []map[string]interface{}{{"player_id": 1}},
			})).To(Equal(http.StatusBadRequest))
			// Slot with both a player and a guest name.
			Expect(put(map[string]interface{}{
				"blue":  []map[string]interface{}{{"player_id": 1, "guest_name": "X"}},
				"white": []map[string]interface{}{{"player_id": 2}},
			})).To(Equal(http.StatusBadRequest))
			// Empty slot / empty team.
			Expect(put(map[string]interface{}{
				"blue":  []map[string]interface{}{{}},
				"white": []map[string]interface{}{{"player_id": 2}},
			})).To(Equal(http.StatusBadRequest))
			Expect(put(map[string]interface{}{
				"blue":  []map[string]interface{}{},
				"white": []map[string]interface{}{{"player_id": 2}},
			})).To(Equal(http.StatusBadRequest))
		})
	})

	Describe("PUT /api/history/{date}/my-goals", func() {
		It("lets a participant enter, edit and clear only their own goals", func() {
			date := seedMatch(7,
				[]database.TeamMember{{ID: 1, Name: "Omer"}},
				[]database.TeamMember{{ID: 2, Name: "Dan"}},
				intPtr(5), intPtr(3))
			omer := loginAsPlayer("+972501111111")

			req := makeJSONRequest("PUT", "/api/history/"+date+"/my-goals",
				map[string]int{"goals": 3})
			req.AddCookie(omer)
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))

			// History shows the goals in Omer's circle data and flags
			// participation; Dan's stay unentered.
			req = httptest.NewRequest("GET", "/api/history", nil)
			req.AddCookie(omer)
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))
			var history []map[string]interface{}
			decodeResponse(w, &history)
			Expect(history[0]["is_participant"]).To(BeTrue())
			Expect(history[0]["my_goals"]).To(BeNumerically("==", 3))
			blue := history[0]["blue"].([]interface{})
			Expect(blue[0].(map[string]interface{})["goals"]).To(BeNumerically("==", 3))
			white := history[0]["white"].([]interface{})
			Expect(white[0].(map[string]interface{})["goals"]).To(BeNil())

			// Edit, then clear.
			req = makeJSONRequest("PUT", "/api/history/"+date+"/my-goals",
				map[string]int{"goals": 4})
			req.AddCookie(omer)
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))
			req = makeJSONRequest("PUT", "/api/history/"+date+"/my-goals",
				map[string]interface{}{"goals": nil})
			req.AddCookie(omer)
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))
			matches, err := database.GetHistory(20, "")
			Expect(err).NotTo(HaveOccurred())
			Expect(matches[0].Blue[0].Goals).To(BeNil())
		})

		It("accumulates goals into My Stats", func() {
			for i, goals := range []int{2, 3} {
				date := seedMatch(7+i*7,
					[]database.TeamMember{{ID: 1, Name: "Omer"}},
					[]database.TeamMember{{ID: 2, Name: "Dan"}},
					intPtr(5), intPtr(3))
				req := makeJSONRequest("PUT", "/api/history/"+date+"/my-goals",
					map[string]int{"goals": goals})
				req.AddCookie(loginAsPlayer("+972501111111"))
				w := httptest.NewRecorder()
				testServer.ServeHTTP(w, req)
				Expect(w.Code).To(Equal(http.StatusOK))
			}
			req := httptest.NewRequest("GET", "/api/stats/me", nil)
			req.AddCookie(loginAsPlayer("+972501111111"))
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))
			var stats map[string]interface{}
			decodeResponse(w, &stats)
			Expect(stats["played"]).To(BeNumerically("==", 2))
			Expect(stats["goals"]).To(BeNumerically("==", 5))
		})

		It("rejects non-participants, guest entries, bad values, signed-out", func() {
			date := seedMatch(7,
				[]database.TeamMember{{ID: 1, Name: "Omer"}},
				[]database.TeamMember{{ID: 2, Name: "Dan"}}, nil, nil)

			// Niv did not play.
			req := makeJSONRequest("PUT", "/api/history/"+date+"/my-goals",
				map[string]int{"goals": 1})
			req.AddCookie(loginAsPlayer("+972503333333")) // Niv
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusForbidden))

			// Out-of-range values from a participant.
			for _, goals := range []int{-1, 31} {
				req = makeJSONRequest("PUT", "/api/history/"+date+"/my-goals",
					map[string]int{"goals": goals})
				req.AddCookie(loginAsPlayer("+972501111111"))
				w = httptest.NewRecorder()
				testServer.ServeHTTP(w, req)
				Expect(w.Code).To(Equal(http.StatusBadRequest))
			}

			// Signed out.
			req = makeJSONRequest("PUT", "/api/history/"+date+"/my-goals",
				map[string]int{"goals": 1})
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusUnauthorized))

			// A name-only guest entry cannot receive goals, even from
			// a signed-in player with the same name: with two Dans,
			// "Dan" in the teams stays a guest, unlinked.
			addTestPlayer("Dan", "+972505050505", `[]`)
			guestDate := seedMatch(14,
				[]database.TeamMember{{ID: 1, Name: "Omer"}},
				[]database.TeamMember{{Name: "Dan"}}, nil, nil)
			matches, err := database.GetHistory(20, "")
			Expect(err).NotTo(HaveOccurred())
			Expect(matches[1].White[0].IsGuest).To(BeTrue())
			Expect(matches[1].White[0].PlayerID).To(Equal(0))
			req = makeJSONRequest("PUT", "/api/history/"+guestDate+"/my-goals",
				map[string]int{"goals": 1})
			req.AddCookie(loginAsPlayer("+972502222222")) // Dan (id 2)
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusForbidden))
		})
	})

	Describe("Saturday 19:30 cutoff gates", func() {
		It("hides a future match and rejects score/goals/team edits", func() {
			date := seedMatch(-7, // next week: saved, not due
				[]database.TeamMember{{ID: 1, Name: "Omer"}},
				[]database.TeamMember{{ID: 2, Name: "Dan"}}, nil, nil)
			omer := loginAsPlayer("+972501111111")
			admin := loginAsPlayer("+972509090909")

			req := httptest.NewRequest("GET", "/api/history", nil)
			req.AddCookie(omer)
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))
			var history []map[string]interface{}
			decodeResponse(w, &history)
			Expect(history).To(BeEmpty())

			req = makeJSONRequest("PUT", "/api/history/"+date+"/score",
				map[string]int{"score_blue": 5, "score_white": 3})
			req.AddCookie(omer)
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusConflict))

			req = makeJSONRequest("PUT", "/api/history/"+date+"/my-goals",
				map[string]int{"goals": 2})
			req.AddCookie(omer)
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusConflict))

			req = makeJSONRequest("PUT", "/api/history/"+date+"/teams",
				map[string]interface{}{"blue_team": []string{"Dan"}, "white_team": []string{"Omer"}})
			req.AddCookie(admin)
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusConflict))
		})
	})

	Describe("ratings privacy", func() {
		It("history and stats responses contain no per-player ratings", func() {
			seedMatch(7,
				[]database.TeamMember{{ID: 1, Name: "Omer"}},
				[]database.TeamMember{{ID: 2, Name: "Dan"}},
				intPtr(5), intPtr(3))
			cookie := loginAsPlayer("+972509090909") // admin: /api/stats/players is admin-only
			for _, path := range []string{"/api/history", "/api/stats/me", "/api/stats/players"} {
				req := httptest.NewRequest("GET", path, nil)
				req.AddCookie(cookie)
				w := httptest.NewRecorder()
				testServer.ServeHTTP(w, req)
				Expect(w.Code).To(Equal(http.StatusOK))
				body := strings.ToLower(w.Body.String())
				for _, forbidden := range []string{"rating", "skill", "fitness", "tier"} {
					Expect(body).NotTo(ContainSubstring(forbidden),
						"%s must not expose %s", path, forbidden)
				}
			}
		})
	})

	Describe("statistics", func() {
		BeforeEach(func() {
			// Omer (blue) beats Dan (white) twice, draws once; one
			// unscored appearance; one future match must not count.
			for _, daysAgo := range []int{7, 14} {
				seedMatch(daysAgo,
					[]database.TeamMember{{ID: 1, Name: "Omer"}},
					[]database.TeamMember{{ID: 2, Name: "Dan"}},
					intPtr(4), intPtr(2))
			}
			seedMatch(21,
				[]database.TeamMember{{ID: 1, Name: "Omer"}},
				[]database.TeamMember{{ID: 2, Name: "Dan"}},
				intPtr(3), intPtr(3))
			seedMatch(28,
				[]database.TeamMember{{ID: 1, Name: "Omer"}},
				[]database.TeamMember{{ID: 2, Name: "Dan"}}, nil, nil)
			seedMatch(-7, // next week: teams saved, not played yet
				[]database.TeamMember{{ID: 1, Name: "Omer"}},
				[]database.TeamMember{{ID: 2, Name: "Dan"}}, nil, nil)
			// Older than a year: outside the window.
			seedMatch(400,
				[]database.TeamMember{{ID: 1, Name: "Omer"}},
				[]database.TeamMember{{ID: 2, Name: "Dan"}},
				intPtr(9), intPtr(0))
		})

		It("computes played/W-D-L/win% for me", func() {
			req := httptest.NewRequest("GET", "/api/stats/me", nil)
			req.AddCookie(loginAsPlayer("+972501111111")) // Omer
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))
			var stats map[string]interface{}
			decodeResponse(w, &stats)
			Expect(stats["played"]).To(BeNumerically("==", 4))
			Expect(stats["wins"]).To(BeNumerically("==", 2))
			Expect(stats["draws"]).To(BeNumerically("==", 1))
			Expect(stats["losses"]).To(BeNumerically("==", 0))
			Expect(stats["scored_matches"]).To(BeNumerically("==", 3))
			Expect(stats["win_percent"]).To(BeNumerically("~", 66.67, 0.1))
			Expect(stats["goals"]).To(BeNumerically("==", 0))
		})

		It("computes the mirror record for the opponent in /api/stats/players", func() {
			// All-players attendance is admin-only.
			req := httptest.NewRequest("GET", "/api/stats/players", nil)
			req.AddCookie(loginAsPlayer("+972501111111")) // Omer, not admin
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusForbidden))

			req = httptest.NewRequest("GET", "/api/stats/players", nil)
			req.AddCookie(loginAsPlayer("+972509090909")) // Admin
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))
			var all []map[string]interface{}
			decodeResponse(w, &all)
			Expect(all[0]["played"]).To(BeNumerically("==", 4)) // most appearances first
			for _, s := range all {
				if s["name"] == "Dan" {
					Expect(s["wins"]).To(BeNumerically("==", 0))
					Expect(s["losses"]).To(BeNumerically("==", 2))
					Expect(s["draws"]).To(BeNumerically("==", 1))
				}
			}
		})

		It("sorts /api/players by attendance first, tier second", func() {
			// Ben (tier 4, id 10) plays 5 recent matches; Omer (tier 1)
			// has 4. Ben must come before Omer despite the worse tier.
			for i := 0; i < 5; i++ {
				seedMatch(35+i*7,
					[]database.TeamMember{{ID: 10, Name: "Ben"}},
					[]database.TeamMember{{Name: "Guest"}},
					intPtr(1), intPtr(0))
			}
			req := httptest.NewRequest("GET", "/api/players", nil)
			req.AddCookie(loginAsPlayer("+972509090909"))
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))
			var players []map[string]interface{}
			decodeResponse(w, &players)
			Expect(players[0]["name"]).To(Equal("Ben"))
			// Attendance counts are never exposed, not even to admins
			// (PR11); they only order the list server-side.
			for _, p := range players {
				_, leaked := p["attendance"]
				Expect(leaked).To(BeFalse(), "attendance must be omitted for admins too")
			}
			names := []string{}
			for _, p := range players {
				names = append(names, fmt.Sprint(p["name"]))
			}
			// Zero-attendance players follow, ordered by tier then name:
			// Admin (tier 1) before the tier-2 group.
			adminIdx, yossiIdx := -1, -1
			for i, n := range names {
				if n == "Admin" {
					adminIdx = i
				}
				if n == "Yossi" {
					yossiIdx = i
				}
			}
			Expect(adminIdx).To(BeNumerically("<", yossiIdx))

			// Non-admins get the same attendance-first order, and the
			// counts are omitted for them as well.
			req = httptest.NewRequest("GET", "/api/players", nil)
			req.AddCookie(loginAsPlayer("+972501111111")) // Omer, not admin
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))
			var regular []map[string]interface{}
			decodeResponse(w, &regular)
			Expect(regular).To(HaveLen(len(players)))
			for i, p := range regular {
				Expect(p["name"]).To(Equal(players[i]["name"]))
				_, leaked := p["attendance"]
				Expect(leaked).To(BeFalse(), "attendance must be omitted for everyone")
			}
		})
	})

	Describe("GET /api/history pagination", func() {
		It("pages with before cursor, newest first, excluding future matches", func() {
			seedMatch(-7,
				[]database.TeamMember{{ID: 1, Name: "Omer"}},
				[]database.TeamMember{{ID: 2, Name: "Dan"}}, nil, nil)
			for _, daysAgo := range []int{7, 14, 21} {
				seedMatch(daysAgo,
					[]database.TeamMember{{ID: 1, Name: "Omer"}},
					[]database.TeamMember{{ID: 2, Name: "Dan"}}, nil, nil)
			}
			cookie := loginAsPlayer("+972501111111")
			req := httptest.NewRequest("GET", "/api/history?limit=2", nil)
			req.AddCookie(cookie)
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			var page []map[string]interface{}
			decodeResponse(w, &page)
			Expect(page).To(HaveLen(2))
			Expect(page[0]["match_date"]).To(Equal(pastDate(7)))

			req = httptest.NewRequest("GET", "/api/history?limit=2&before="+pastDate(14), nil)
			req.AddCookie(cookie)
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			decodeResponse(w, &page)
			Expect(page).To(HaveLen(1))
			Expect(page[0]["match_date"]).To(Equal(pastDate(21)))
		})

		It("requires authentication", func() {
			req := httptest.NewRequest("GET", "/api/history", nil)
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusUnauthorized))
		})
	})
})
