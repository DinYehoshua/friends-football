package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"friends-football/internal/database"
)

var _ = Describe("POST /api/teams/balance", func() {
	It("returns aggregate shares only, never per-player ratings", func() {
		// Make Whites clearly stronger on skill, weaker on fitness.
		_, err := database.DB.Exec(`UPDATE players SET base_skill_rating = 9, base_fitness_rating = 1 WHERE id IN (1,2,3,4,5,6)`)
		Expect(err).NotTo(HaveOccurred())
		_, err = database.DB.Exec(`UPDATE players SET base_skill_rating = 3, base_fitness_rating = 5 WHERE id IN (7,8,9,10,11,12)`)
		Expect(err).NotTo(HaveOccurred())

		ids := func(from, to int) []map[string]interface{} {
			out := []map[string]interface{}{}
			for i := from; i <= to; i++ {
				out = append(out, map[string]interface{}{"id": i})
			}
			return out
		}
		req := makeJSONRequest("POST", "/api/teams/balance", map[string]interface{}{
			"white": ids(1, 6),
			"blue":  ids(7, 12),
		})
		req.AddCookie(loginAsPlayer("+972501111111"))
		w := httptest.NewRecorder()
		testServer.ServeHTTP(w, req)
		Expect(w.Code).To(Equal(http.StatusOK))

		body := w.Body.String()
		var resp TeamsBalance
		Expect(json.Unmarshal([]byte(body), &resp)).To(Succeed())
		// Skill: 54 vs 18 -> 75%. Fitness: 6 vs 30 -> 17%.
		Expect(resp.Skill.WhitePercent).To(Equal(75))
		Expect(resp.Fitness.WhitePercent).To(Equal(17))
		// Secrecy: no sums, averages, or per-player fields.
		for _, banned := range []string{"skill_rating", "fitness_rating", "total", "avg", "54", "18"} {
			Expect(strings.Contains(body, banned)).To(BeFalse(), "response leaks %q: %s", banned, body)
		}
	})

	It("requires auth and both teams", func() {
		req := makeJSONRequest("POST", "/api/teams/balance", map[string]interface{}{
			"white": []map[string]interface{}{{"id": 1}},
			"blue":  []map[string]interface{}{{"id": 2}},
		})
		w := httptest.NewRecorder()
		testServer.ServeHTTP(w, req)
		Expect(w.Code).To(Equal(http.StatusUnauthorized))

		req = makeJSONRequest("POST", "/api/teams/balance", map[string]interface{}{
			"white": []map[string]interface{}{{"id": 1}},
			"blue":  []map[string]interface{}{},
		})
		req.AddCookie(loginAsPlayer("+972501111111"))
		w = httptest.NewRecorder()
		testServer.ServeHTTP(w, req)
		Expect(w.Code).To(Equal(http.StatusBadRequest))
	})

	It("generate-teams response carries balance shares and no ratings", func() {
		req := makeJSONRequest("POST", "/api/admin/generate-teams", map[string]interface{}{
			"players": makePlayerInputs(12, true),
		})
		req.AddCookie(loginAsPlayer("+972509090909"))
		w := httptest.NewRecorder()
		testServer.ServeHTTP(w, req)
		Expect(w.Code).To(Equal(http.StatusOK))
		body := w.Body.String()
		Expect(body).To(ContainSubstring(`"balance"`))
		Expect(body).To(ContainSubstring(`"white_percent"`))
		Expect(body).NotTo(ContainSubstring("skill_rating"))
		Expect(body).NotTo(ContainSubstring("fitness_rating"))
	})
})

var _ = Describe("balancing algorithm secrecy and shrinkage", func() {
	It("generate-teams response has exactly the pre-algorithm key set", func() {
		req := makeJSONRequest("POST", "/api/admin/generate-teams", map[string]interface{}{
			"players": makePlayerInputs(12, true),
		})
		req.AddCookie(loginAsPlayer("+972509090909"))
		w := httptest.NewRecorder()
		testServer.ServeHTTP(w, req)
		Expect(w.Code).To(Equal(http.StatusOK))
		var resp map[string]interface{}
		Expect(json.Unmarshal(w.Body.Bytes(), &resp)).To(Succeed())
		keys := []string{}
		for k := range resp {
			keys = append(keys, k)
		}
		Expect(keys).To(ConsistOf("home", "away", "balance"))
		balance := resp["balance"].(map[string]interface{})
		bkeys := []string{}
		for k := range balance {
			bkeys = append(bkeys, k)
		}
		Expect(bkeys).To(ConsistOf("skill", "fitness"))
		for _, banned := range []string{"cost", "pool", "pair", "prior", "total", "avg", "rating"} {
			Expect(strings.Contains(w.Body.String(), banned)).To(BeFalse(), "leaks %q", banned)
		}
	})

	It("shrinks a single-rating player toward the squad prior", func() {
		rate := func(voter, target, skill, fitness int) {
			_, err := database.DB.Exec(
				`INSERT INTO anonymous_ratings (voter_id, target_id, skill_rating, fitness_rating) VALUES (?, ?, ?, ?)`,
				voter, target, skill, fitness)
			Expect(err).NotTo(HaveOccurred())
		}
		// Well-rated prior squad: targets 5,6,7 average skill 6.
		for _, target := range []int{5, 6, 7} {
			for _, voter := range []int{1, 2, 3} {
				rate(voter, target, 6, 3)
			}
		}
		rate(1, 12, 8, 5) // guest-like: one rating
		players, err := effectiveBalancerPlayers([]database.Player{
			{ID: 5, Name: "Amit"}, {ID: 6, Name: "Roi"},
			{ID: 7, Name: "Gal"}, {ID: 12, Name: "Shai"},
		})
		Expect(err).NotTo(HaveOccurred())
		// (1*8 + 6) / 2 = 7, not the face-value 8.
		Expect(players[3].SkillRating).To(BeNumerically("~", 7.0, 0.001))
	})
})
