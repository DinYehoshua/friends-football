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
