package server

import (
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"friends-football/internal/database"
)

var _ = Describe("POST /api/admin/players", func() {
	var adminCookie, regularCookie *http.Cookie

	BeforeEach(func() {
		adminCookie = loginAsPlayer("+972509090909")
		regularCookie = loginAsPlayer("+972501111111")
	})

	createPlayer := func(cookie *http.Cookie, body map[string]interface{}) *httptest.ResponseRecorder {
		req := makeJSONRequest("POST", "/api/admin/players", body)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		testServer.ServeHTTP(w, req)
		return w
	}

	It("rejects unauthenticated requests", func() {
		w := createPlayer(nil, map[string]interface{}{"name": "Guesty", "is_guest": true})
		Expect(w.Code).To(Equal(http.StatusUnauthorized))
	})

	It("rejects non-admin users with 403", func() {
		w := createPlayer(regularCookie, map[string]interface{}{"name": "Guesty", "is_guest": true})
		Expect(w.Code).To(Equal(http.StatusForbidden))

		var count int
		err := database.DB.QueryRow(`SELECT COUNT(*) FROM players WHERE name = 'Guesty'`).Scan(&count)
		Expect(err).NotTo(HaveOccurred())
		Expect(count).To(Equal(0))
	})

	It("lets an admin add a guest with name only", func() {
		w := createPlayer(adminCookie, map[string]interface{}{"name": "Guesty", "is_guest": true})
		Expect(w.Code).To(Equal(http.StatusCreated))

		var resp CreatePlayerResponse
		decodeResponse(w, &resp)
		Expect(resp.ID).To(BeNumerically(">", 0))
		Expect(resp.Name).To(Equal("Guesty"))
		Expect(resp.Tier).To(Equal(3))
		Expect(resp.IsGuest).To(BeTrue())

		var phone interface{}
		var isGuest int
		err := database.DB.QueryRow(`SELECT phone, is_guest FROM players WHERE id = ?`, resp.ID).Scan(&phone, &isGuest)
		Expect(err).NotTo(HaveOccurred())
		Expect(phone).To(BeNil())
		Expect(isGuest).To(Equal(1))
	})

	It("lets an admin add a regular player with a phone number", func() {
		w := createPlayer(adminCookie, map[string]interface{}{
			"name": "New Guy", "phone": "+972-52-123-4567", "tier": 2,
		})
		Expect(w.Code).To(Equal(http.StatusCreated))

		var resp CreatePlayerResponse
		decodeResponse(w, &resp)
		Expect(resp.Phone).To(Equal("0521234567")) // stored normalized
		Expect(resp.Tier).To(Equal(2))
		Expect(resp.IsGuest).To(BeFalse())

		// The new player can be found by phone for account claiming.
		player, err := getPlayerByPhone("0521234567")
		Expect(err).NotTo(HaveOccurred())
		Expect(player.Name).To(Equal("New Guy"))
	})

	It("requires a phone for regular players", func() {
		w := createPlayer(adminCookie, map[string]interface{}{"name": "No Phone"})
		Expect(w.Code).To(Equal(http.StatusBadRequest))
	})

	It("rejects an empty name and an invalid phone", func() {
		w := createPlayer(adminCookie, map[string]interface{}{"name": "  ", "is_guest": true})
		Expect(w.Code).To(Equal(http.StatusBadRequest))

		w = createPlayer(adminCookie, map[string]interface{}{"name": "Bad Phone", "phone": "123"})
		Expect(w.Code).To(Equal(http.StatusBadRequest))
	})

	It("rejects duplicate names case-insensitively with 409", func() {
		w := createPlayer(adminCookie, map[string]interface{}{"name": "omer", "is_guest": true})
		Expect(w.Code).To(Equal(http.StatusConflict))
	})

	It("rejects duplicate phone numbers in either format with 409", func() {
		// Omer is seeded as +972501111111.
		w := createPlayer(adminCookie, map[string]interface{}{
			"name": "Clone", "phone": "0501111111",
		})
		Expect(w.Code).To(Equal(http.StatusConflict))
	})

	It("shows the new guest in GET /api/players with is_guest", func() {
		w := createPlayer(adminCookie, map[string]interface{}{"name": "Guesty", "is_guest": true})
		Expect(w.Code).To(Equal(http.StatusCreated))

		req := httptest.NewRequest("GET", "/api/players", nil)
		req.AddCookie(regularCookie)
		rec := httptest.NewRecorder()
		testServer.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK))

		var players []PlayerResponse
		decodeResponse(rec, &players)
		found := false
		for _, p := range players {
			if p.Name == "Guesty" {
				found = true
				Expect(p.IsGuest).To(BeTrue())
			}
		}
		Expect(found).To(BeTrue())
	})
})
