package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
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
	Describe("POST /api/draft/teams creates the history entry", func() {
		It("saves teams with IDs and shows them in history; re-saving replaces", func() {
			cookie := loginAsPlayer("+972501111111") // Omer
			req := makeJSONRequest("POST", "/api/draft/teams", map[string]interface{}{
				"blue_team":      []string{"Omer", "Niv"},
				"white_team":     []string{"Dan", "Guest Guy"},
				"blue_team_ids":  []int{1, 3},
				"white_team_ids": []int{2, 0},
			})
			req.AddCookie(cookie)
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))

			req = httptest.NewRequest("GET", "/api/history", nil)
			req.AddCookie(cookie)
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))
			var history []map[string]interface{}
			decodeResponse(w, &history)
			Expect(history).To(HaveLen(1))
			Expect(history[0]["match_date"]).To(Equal(database.GetUpcomingSaturday()))
			Expect(history[0]["score_blue"]).To(BeNil())
			blue := history[0]["blue"].([]interface{})
			Expect(blue[0].(map[string]interface{})["name"]).To(Equal("Omer"))
			Expect(blue[0].(map[string]interface{})["player_id"]).To(BeNumerically("==", 1))
			white := history[0]["white"].([]interface{})
			Expect(white[1].(map[string]interface{})["name"]).To(Equal("Guest Guy"))
			Expect(white[1].(map[string]interface{})["is_guest"]).To(BeTrue())

			// Re-saving with different teams replaces, not duplicates.
			req = makeJSONRequest("POST", "/api/draft/teams", map[string]interface{}{
				"blue_team":      []string{"Dan"},
				"white_team":     []string{"Omer"},
				"blue_team_ids":  []int{2},
				"white_team_ids": []int{1},
			})
			req.AddCookie(cookie)
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))

			matches, err := database.GetHistory(20, "")
			Expect(err).NotTo(HaveOccurred())
			Expect(matches).To(HaveLen(1))
			Expect(matches[0].Blue).To(HaveLen(1))
			Expect(matches[0].Blue[0].Name).To(Equal("Dan"))
		})

		It("resolves names without IDs only on a unique match", func() {
			addTestPlayer("Dan", "+972505050505", `[]`) // second Dan -> ambiguous
			cookie := loginAsPlayer("+972501111111")
			req := makeJSONRequest("POST", "/api/draft/teams", map[string]interface{}{
				"blue_team":  []string{"Omer", "Dan"},
				"white_team": []string{"Niv"},
			})
			req.AddCookie(cookie)
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))

			matches, err := database.GetHistory(20, "")
			Expect(err).NotTo(HaveOccurred())
			Expect(matches[0].Blue[0].PlayerID).To(Equal(1)) // Omer linked
			Expect(matches[0].Blue[1].PlayerID).To(Equal(0)) // Dan ambiguous -> guest
			Expect(matches[0].Blue[1].IsGuest).To(BeTrue())
		})
	})

	Describe("PUT /api/history/{date}/score", func() {
		It("lets an admin enter a result and rejects non-admins", func() {
			date := seedMatch(7,
				[]database.TeamMember{{ID: 1, Name: "Omer"}},
				[]database.TeamMember{{ID: 2, Name: "Dan"}}, nil, nil)

			nonAdmin := loginAsPlayer("+972501111111")
			req := makeJSONRequest("PUT", "/api/history/"+date+"/score",
				map[string]int{"score_blue": 5, "score_white": 3})
			req.AddCookie(nonAdmin)
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusForbidden))

			admin := loginAsPlayer("+972509090909")
			req = makeJSONRequest("PUT", "/api/history/"+date+"/score",
				map[string]int{"score_blue": 5, "score_white": 3})
			req.AddCookie(admin)
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusOK))

			matches, err := database.GetHistory(20, "")
			Expect(err).NotTo(HaveOccurred())
			Expect(*matches[0].ScoreBlue).To(Equal(5))
			Expect(matches[0].Status).To(Equal("played"))
		})

		It("validates scores and unknown dates", func() {
			admin := loginAsPlayer("+972509090909")
			for _, body := range []map[string]int{
				{"score_blue": -1, "score_white": 0},
				{"score_blue": 100, "score_white": 0},
			} {
				req := makeJSONRequest("PUT", "/api/history/"+pastDate(7)+"/score", body)
				req.AddCookie(admin)
				w := httptest.NewRecorder()
				testServer.ServeHTTP(w, req)
				Expect(w.Code).To(Equal(http.StatusBadRequest))
			}
			req := makeJSONRequest("PUT", "/api/history/"+pastDate(30)+"/score",
				map[string]int{"score_blue": 1, "score_white": 1})
			req.AddCookie(admin)
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusNotFound))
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
		})

		It("computes the mirror record for the opponent in /api/stats/players", func() {
			req := httptest.NewRequest("GET", "/api/stats/players", nil)
			req.AddCookie(loginAsPlayer("+972501111111"))
			w := httptest.NewRecorder()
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
			Expect(players[0]["attendance"]).To(BeNumerically("==", 5))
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
		})
	})

	Describe("GET /api/history pagination", func() {
		It("pages with before cursor, newest first", func() {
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
	Describe("POST /api/admin/history (manual past match)", func() {
		It("lets an admin enter teams+score, rejects non-admins and future dates", func() {
			body := map[string]interface{}{
				"match_date":  pastDate(35),
				"blue_team":   []string{"Omer", "Unknown Guy"},
				"white_team":  []string{"Dan"},
				"score_blue":  6,
				"score_white": 4,
			}
			req := makeJSONRequest("POST", "/api/admin/history", body)
			req.AddCookie(loginAsPlayer("+972501111111")) // Omer, not admin
			w := httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusForbidden))

			req = makeJSONRequest("POST", "/api/admin/history", body)
			req.AddCookie(loginAsPlayer("+972509090909")) // Admin
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusCreated))

			matches, err := database.GetHistory(20, "")
			Expect(err).NotTo(HaveOccurred())
			Expect(matches).To(HaveLen(1))
			Expect(matches[0].Blue[0].PlayerID).To(Equal(1))
			Expect(matches[0].Blue[1].IsGuest).To(BeTrue())
			Expect(*matches[0].ScoreBlue).To(Equal(6))

			body["match_date"] = pastDate(-7)
			req = makeJSONRequest("POST", "/api/admin/history", body)
			req.AddCookie(loginAsPlayer("+972509090909"))
			w = httptest.NewRecorder()
			testServer.ServeHTTP(w, req)
			Expect(w.Code).To(Equal(http.StatusBadRequest))
		})
	})

})
