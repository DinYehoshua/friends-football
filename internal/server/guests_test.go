package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"friends-football/internal/database"
)

// Seed IDs (seedTestPlayers): Omer=1, Dan=2, Admin=13.
var _ = Describe("Guests (PR11)", func() {
	var omerCookie, danCookie, adminCookie *http.Cookie

	BeforeEach(func() {
		omerCookie = loginAsPlayer("+972501111111")
		danCookie = loginAsPlayer("+972502222222")
		adminCookie = loginAsPlayer("+972509090909")
	})

	do := func(method, path string, cookie *http.Cookie, body interface{}) *httptest.ResponseRecorder {
		req := makeJSONRequest(method, path, body)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		testServer.ServeHTTP(w, req)
		return w
	}

	createGuest := func(cookie *http.Cookie, body map[string]interface{}) *httptest.ResponseRecorder {
		return do("POST", "/api/guests", cookie, body)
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

	Describe("POST /api/guests", func() {
		It("rejects unauthenticated requests", func() {
			w := createGuest(nil, map[string]interface{}{"name": "Moshe"})
			Expect(w.Code).To(Equal(http.StatusUnauthorized))
		})

		It("creates a guest record immediately with the adder's rating saved", func() {
			w := createGuest(omerCookie, map[string]interface{}{
				"name": "Moshe", "skill": 7, "fitness": 4,
				"phone": "+972-52-123-4567", "alias": "~Mosh",
			})
			Expect(w.Code).To(Equal(http.StatusCreated))
			var resp GuestResponse
			decodeResponse(w, &resp)
			Expect(resp.ID).To(BeNumerically(">", 0))
			Expect(resp.IsGuest).To(BeTrue())
			Expect(resp.Tier).To(Equal(3))
			Expect(resp.Phone).To(Equal("0521234567")) // stored normalized

			var isGuest, tier int
			var baseSkill, baseFitness float64
			var aliases string
			err := database.DB.QueryRow(
				`SELECT is_guest, tier, base_skill_rating, base_fitness_rating, nickname_aliases FROM players WHERE id = ?`,
				resp.ID).Scan(&isGuest, &tier, &baseSkill, &baseFitness, &aliases)
			Expect(err).NotTo(HaveOccurred())
			Expect(isGuest).To(Equal(1))
			Expect(tier).To(Equal(3))
			Expect(baseSkill).To(Equal(7.0))
			Expect(baseFitness).To(Equal(4.0))
			Expect(aliases).To(ContainSubstring("Mosh"))

			skill, fitness, found := ratingOf(1, resp.ID) // Omer rated his guest
			Expect(found).To(BeTrue())
			Expect(skill).To(Equal(7))
			Expect(fitness).To(Equal(4))
		})

		It("defaults skill 5 / fitness 2 for a name-only add", func() {
			w := createGuest(danCookie, map[string]interface{}{"name": "Quick Guest"})
			Expect(w.Code).To(Equal(http.StatusCreated))
			var resp GuestResponse
			decodeResponse(w, &resp)
			skill, fitness, found := ratingOf(2, resp.ID)
			Expect(found).To(BeTrue())
			Expect(skill).To(Equal(5))
			Expect(fitness).To(Equal(2))
		})

		It("shows the guest in GET /api/players with is_guest", func() {
			w := createGuest(omerCookie, map[string]interface{}{"name": "Visible Guest"})
			Expect(w.Code).To(Equal(http.StatusCreated))

			req := httptest.NewRequest("GET", "/api/players", nil)
			req.AddCookie(danCookie)
			rec := httptest.NewRecorder()
			testServer.ServeHTTP(rec, req)
			Expect(rec.Code).To(Equal(http.StatusOK))
			var players []PlayerResponse
			decodeResponse(rec, &players)
			found := false
			for _, p := range players {
				if p.Name == "Visible Guest" {
					found = true
					Expect(p.IsGuest).To(BeTrue())
				}
			}
			Expect(found).To(BeTrue())
		})

		It("409s on an exact name match with candidates; force creates anyway", func() {
			w := createGuest(omerCookie, map[string]interface{}{"name": "omer"})
			Expect(w.Code).To(Equal(http.StatusConflict))
			var resp map[string]interface{}
			decodeResponse(w, &resp)
			candidates := resp["candidates"].([]interface{})
			Expect(candidates).To(HaveLen(1))
			Expect(candidates[0].(map[string]interface{})["name"]).To(Equal("Omer"))
			Expect(candidates[0].(map[string]interface{})["is_guest"]).To(BeFalse())

			w = createGuest(omerCookie, map[string]interface{}{"name": "omer", "force": true})
			Expect(w.Code).To(Equal(http.StatusCreated))
		})

		It("409s on an exact alias match", func() {
			// Omer's alias is "Omeri".
			w := createGuest(omerCookie, map[string]interface{}{"name": "Someone", "alias": "Omeri"})
			Expect(w.Code).To(Equal(http.StatusConflict))
		})

		It("409s on a phone match even with force", func() {
			w := createGuest(omerCookie, map[string]interface{}{
				"name": "Clone", "phone": "0501111111", "force": true,
			})
			Expect(w.Code).To(Equal(http.StatusConflict))
			var count int
			err := database.DB.QueryRow(`SELECT COUNT(*) FROM players WHERE name = 'Clone'`).Scan(&count)
			Expect(err).NotTo(HaveOccurred())
			Expect(count).To(Equal(0))
		})

		It("rejects invalid phone, skill, and fitness", func() {
			Expect(createGuest(omerCookie, map[string]interface{}{
				"name": "Bad", "phone": "123",
			}).Code).To(Equal(http.StatusBadRequest))
			Expect(createGuest(omerCookie, map[string]interface{}{
				"name": "Bad", "skill": 11,
			}).Code).To(Equal(http.StatusBadRequest))
			Expect(createGuest(omerCookie, map[string]interface{}{
				"name": "Bad", "fitness": 6,
			}).Code).To(Equal(http.StatusBadRequest))
			Expect(createGuest(omerCookie, map[string]interface{}{
				"name": "  ",
			}).Code).To(Equal(http.StatusBadRequest))
		})
	})

	Describe("PATCH /api/guests/{id}", func() {
		It("lets a non-creator rename the guest and save their own rating", func() {
			w := createGuest(omerCookie, map[string]interface{}{
				"name": "Moshe, friend of David", "skill": 6, "fitness": 3,
			})
			Expect(w.Code).To(Equal(http.StatusCreated))
			var guest GuestResponse
			decodeResponse(w, &guest)

			w = do("PATCH", fmt.Sprintf("/api/guests/%d", guest.ID), danCookie, map[string]interface{}{
				"name": "Itamar, friend of David", "skill": 8, "fitness": 5,
			})
			Expect(w.Code).To(Equal(http.StatusOK))

			var name string
			err := database.DB.QueryRow(`SELECT name FROM players WHERE id = ?`, guest.ID).Scan(&name)
			Expect(err).NotTo(HaveOccurred())
			Expect(name).To(Equal("Itamar, friend of David"))

			skill, fitness, found := ratingOf(2, guest.ID) // Dan's rating
			Expect(found).To(BeTrue())
			Expect(skill).To(Equal(8))
			Expect(fitness).To(Equal(5))
			skill, _, found = ratingOf(1, guest.ID) // Omer's rating untouched
			Expect(found).To(BeTrue())
			Expect(skill).To(Equal(6))
		})

		It("409s when renaming onto an existing player's name", func() {
			w := createGuest(omerCookie, map[string]interface{}{"name": "New Guest"})
			var guest GuestResponse
			decodeResponse(w, &guest)

			w = do("PATCH", fmt.Sprintf("/api/guests/%d", guest.ID), danCookie, map[string]interface{}{
				"name": "Dan",
			})
			Expect(w.Code).To(Equal(http.StatusConflict))
			var resp map[string]interface{}
			decodeResponse(w, &resp)
			Expect(resp["candidates"]).NotTo(BeEmpty())
		})

		It("rejects editing a regular player, an archived guest, and a missing id", func() {
			w := do("PATCH", "/api/guests/1", danCookie, map[string]interface{}{"name": "Nope"})
			Expect(w.Code).To(Equal(http.StatusBadRequest))

			w = do("PATCH", "/api/guests/9999", danCookie, map[string]interface{}{"name": "Nope"})
			Expect(w.Code).To(Equal(http.StatusNotFound))

			w = createGuest(omerCookie, map[string]interface{}{"name": "Soon Archived"})
			var guest GuestResponse
			decodeResponse(w, &guest)
			_, err := database.DB.Exec(`UPDATE players SET archived_at = CURRENT_TIMESTAMP WHERE id = ?`, guest.ID)
			Expect(err).NotTo(HaveOccurred())
			w = do("PATCH", fmt.Sprintf("/api/guests/%d", guest.ID), danCookie, map[string]interface{}{
				"name": "Nope",
			})
			Expect(w.Code).To(Equal(http.StatusBadRequest))
		})
	})

	Describe("POST /api/admin/players/{id}/make-regular", func() {
		It("is admin-only and converts the guest in place", func() {
			w := createGuest(omerCookie, map[string]interface{}{
				"name": "Moshe", "skill": 7, "fitness": 4,
			})
			var guest GuestResponse
			decodeResponse(w, &guest)

			path := fmt.Sprintf("/api/admin/players/%d/make-regular", guest.ID)
			body := map[string]interface{}{"name": "Moshe Levi", "phone": "0521234567", "tier": 2}
			Expect(do("POST", path, omerCookie, body).Code).To(Equal(http.StatusForbidden))
			Expect(do("POST", path, nil, body).Code).To(Equal(http.StatusUnauthorized))

			w = do("POST", path, adminCookie, body)
			Expect(w.Code).To(Equal(http.StatusOK))
			var resp GuestResponse
			decodeResponse(w, &resp)
			Expect(resp.ID).To(Equal(guest.ID))
			Expect(resp.IsGuest).To(BeFalse())
			Expect(resp.Tier).To(Equal(2))
			Expect(resp.Phone).To(Equal("0521234567"))

			var isGuest int
			var name string
			err := database.DB.QueryRow(`SELECT is_guest, name FROM players WHERE id = ?`, guest.ID).
				Scan(&isGuest, &name)
			Expect(err).NotTo(HaveOccurred())
			Expect(isGuest).To(Equal(0))
			Expect(name).To(Equal("Moshe Levi"))

			// Ratings survive conversion; he can now claim by phone.
			_, _, found := ratingOf(1, guest.ID)
			Expect(found).To(BeTrue())
			player, err := getPlayerByPhone("0521234567")
			Expect(err).NotTo(HaveOccurred())
			Expect(player.ID).To(Equal(guest.ID))
		})

		It("409s on name/phone conflicts and 400s for a regular player", func() {
			w := createGuest(omerCookie, map[string]interface{}{"name": "Conflict Guest"})
			var guest GuestResponse
			decodeResponse(w, &guest)
			path := fmt.Sprintf("/api/admin/players/%d/make-regular", guest.ID)

			Expect(do("POST", path, adminCookie, map[string]interface{}{
				"name": "Omer", "phone": "0521234567", "tier": 2,
			}).Code).To(Equal(http.StatusConflict))
			Expect(do("POST", path, adminCookie, map[string]interface{}{
				"name": "Fine Name", "phone": "0501111111", "tier": 2,
			}).Code).To(Equal(http.StatusConflict))
			Expect(do("POST", path, adminCookie, map[string]interface{}{
				"name": "Fine Name", "tier": 2,
			}).Code).To(Equal(http.StatusBadRequest)) // phone required

			Expect(do("POST", "/api/admin/players/1/make-regular", adminCookie, map[string]interface{}{
				"name": "Omer", "phone": "0521234567", "tier": 2,
			}).Code).To(Equal(http.StatusBadRequest)) // already regular
		})
	})

	Describe("POST /api/admin/players vs existing guest", func() {
		It("409s with guest_id pointing at Make regular on name or phone match", func() {
			w := createGuest(omerCookie, map[string]interface{}{
				"name": "Guest Guy", "phone": "0521234567",
			})
			Expect(w.Code).To(Equal(http.StatusCreated))
			var guest GuestResponse
			decodeResponse(w, &guest)

			for _, body := range []map[string]interface{}{
				{"name": "Guest Guy", "phone": "0531234567"},
				{"name": "Other Name", "phone": "+972521234567"},
			} {
				w = do("POST", "/api/admin/players", adminCookie, body)
				Expect(w.Code).To(Equal(http.StatusConflict))
				var resp map[string]interface{}
				decodeResponse(w, &resp)
				Expect(resp["guest_id"]).To(BeEquivalentTo(guest.ID))
				Expect(resp["error"]).To(ContainSubstring("Make regular"))
			}

			var count int
			err := database.DB.QueryRow(`SELECT COUNT(*) FROM players WHERE name IN ('Guest Guy', 'Other Name')`).Scan(&count)
			Expect(err).NotTo(HaveOccurred())
			Expect(count).To(Equal(1)) // only the guest
		})
	})

	Describe("registered players for the upload sheet", func() {
		It("includes is_guest and last_played", func() {
			date := seedMatch(7,
				[]database.TeamMember{{ID: 1, Name: "Omer"}},
				[]database.TeamMember{{ID: 2, Name: "Dan"}}, nil, nil)
			w := createGuest(omerCookie, map[string]interface{}{"name": "Sheet Guest"})
			Expect(w.Code).To(Equal(http.StatusCreated))

			players, err := getAllRegisteredPlayers()
			Expect(err).NotTo(HaveOccurred())
			byName := map[string]RegisteredPlayer{}
			for _, p := range players {
				byName[p.Name] = p
			}
			Expect(byName["Omer"].LastPlayed).To(Equal(date))
			Expect(byName["Omer"].IsGuest).To(BeFalse())
			Expect(byName["Sheet Guest"].IsGuest).To(BeTrue())
			Expect(byName["Sheet Guest"].LastPlayed).To(Equal(""))
		})
	})
})

var _ = Describe("Draft selection (PR11: player IDs only)", func() {
	var cookie *http.Cookie

	BeforeEach(func() {
		cookie = loginAsPlayer("+972501111111")
	})

	save := func(body map[string]interface{}) *httptest.ResponseRecorder {
		req := makeJSONRequest("POST", "/api/draft/current", body)
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		testServer.ServeHTTP(w, req)
		return w
	}

	It("saves and returns player IDs with no guest_names anywhere", func() {
		// Create a guest and select him by ID like everyone else.
		req := makeJSONRequest("POST", "/api/guests", map[string]interface{}{"name": "Draft Guest"})
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		testServer.ServeHTTP(w, req)
		Expect(w.Code).To(Equal(http.StatusCreated))
		var guest GuestResponse
		decodeResponse(w, &guest)

		w = save(map[string]interface{}{
			"player_ids":  []int{1, 2, guest.ID},
			"guest_names": []string{"Ignored Name"}, // legacy field: ignored
		})
		Expect(w.Code).To(Equal(http.StatusOK))

		req = httptest.NewRequest("GET", "/api/draft/current", nil)
		req.AddCookie(cookie)
		w = httptest.NewRecorder()
		testServer.ServeHTTP(w, req)
		Expect(w.Code).To(Equal(http.StatusOK))
		var draft map[string]interface{}
		decodeResponse(w, &draft)
		Expect(draft).NotTo(HaveKey("guest_names"))
		Expect(draft["player_ids"]).To(Equal([]interface{}{float64(1), float64(2), float64(guest.ID)}))
	})

	It("rejects more than 12, duplicates, missing, and archived players", func() {
		Expect(save(map[string]interface{}{
			"player_ids": []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13},
		}).Code).To(Equal(http.StatusBadRequest))
		Expect(save(map[string]interface{}{
			"player_ids": []int{1, 1},
		}).Code).To(Equal(http.StatusBadRequest))
		Expect(save(map[string]interface{}{
			"player_ids": []int{9999},
		}).Code).To(Equal(http.StatusBadRequest))

		_, err := database.DB.Exec(`UPDATE players SET archived_at = CURRENT_TIMESTAMP WHERE id = 3`)
		Expect(err).NotTo(HaveOccurred())
		Expect(save(map[string]interface{}{
			"player_ids": []int{1, 3},
		}).Code).To(Equal(http.StatusBadRequest))

		// Empty selection is fine (start of week / everyone cancelled).
		Expect(save(map[string]interface{}{
			"player_ids": []int{},
		}).Code).To(Equal(http.StatusOK))
	})
})
