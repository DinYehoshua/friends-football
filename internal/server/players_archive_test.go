package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"friends-football/internal/database"
)

var _ = Describe("Archive players (admin only)", func() {
	var adminCookie, regularCookie *http.Cookie
	var danID int

	BeforeEach(func() {
		adminCookie = loginAsPlayer("+972509090909")
		regularCookie = loginAsPlayer("+972501111111")
		err := database.DB.QueryRow(`SELECT id FROM players WHERE name = 'Dan'`).Scan(&danID)
		Expect(err).NotTo(HaveOccurred())
		// Dan played a past match and scored.
		_, err = database.DB.Exec(`INSERT INTO matches (match_date, score_blue, score_white, status)
			VALUES ('2026-12-19', 9, 10, 'played')`)
		Expect(err).NotTo(HaveOccurred())
		var matchID int
		err = database.DB.QueryRow(`SELECT id FROM matches WHERE match_date = '2026-12-19'`).Scan(&matchID)
		Expect(err).NotTo(HaveOccurred())
		_, err = database.DB.Exec(`INSERT INTO match_players (match_id, player_id, team, goals)
			VALUES (?, ?, 'white', 2)`, matchID, danID)
		Expect(err).NotTo(HaveOccurred())
	})

	do := func(cookie *http.Cookie, method, path string, body map[string]interface{}) *httptest.ResponseRecorder {
		req := makeJSONRequest(method, path, body)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		testServer.ServeHTTP(w, req)
		return w
	}
	archiveDan := func(cookie *http.Cookie) *httptest.ResponseRecorder {
		return do(cookie, "POST", fmt.Sprintf("/api/admin/players/%d/archive", danID), nil)
	}

	It("rejects non-admin and unauthenticated archive/restore/list", func() {
		Expect(archiveDan(regularCookie).Code).To(Equal(http.StatusForbidden))
		Expect(archiveDan(nil).Code).To(Equal(http.StatusUnauthorized))
		Expect(do(regularCookie, "GET", "/api/admin/archived-players", nil).Code).To(Equal(http.StatusForbidden))
	})

	It("hides archived players from /api/players but keeps history intact", func() {
		Expect(archiveDan(adminCookie).Code).To(Equal(http.StatusOK))

		w := do(adminCookie, "GET", "/api/players", nil)
		Expect(w.Code).To(Equal(http.StatusOK))
		var players []PlayerResponse
		decodeResponse(w, &players)
		for _, p := range players {
			Expect(p.Name).NotTo(Equal("Dan"))
		}

		w = do(adminCookie, "GET", "/api/history", nil)
		Expect(w.Code).To(Equal(http.StatusOK))
		Expect(w.Body.String()).To(ContainSubstring("Dan"))

		// Archived list for the restore UI (no attendance counts).
		w = do(adminCookie, "GET", "/api/admin/archived-players", nil)
		Expect(w.Code).To(Equal(http.StatusOK))
		var archived []ArchivedPlayer
		decodeResponse(w, &archived)
		Expect(archived).To(HaveLen(1))
		Expect(archived[0].Name).To(Equal("Dan"))
		Expect(w.Body.String()).NotTo(ContainSubstring("appearances"))
	})

	It("blocks sign-in while archived and re-enables on restore", func() {
		danCookie := loginAsPlayer("+972502222222")
		Expect(archiveDan(adminCookie).Code).To(Equal(http.StatusOK))
		Expect(do(danCookie, "GET", "/api/auth/me", nil).Code).To(Equal(http.StatusUnauthorized))
		_, err := getPlayerByPhone("0502222222")
		Expect(err).To(HaveOccurred())

		w := do(adminCookie, "POST", fmt.Sprintf("/api/admin/players/%d/restore", danID), nil)
		Expect(w.Code).To(Equal(http.StatusOK))
		Expect(do(danCookie, "GET", "/api/auth/me", nil).Code).To(Equal(http.StatusOK))
	})

	It("restores in place when re-added with the same phone", func() {
		Expect(archiveDan(adminCookie).Code).To(Equal(http.StatusOK))
		w := do(adminCookie, "POST", "/api/admin/players", map[string]interface{}{
			"name": "Dan", "phone": "0502222222", "tier": 2,
		})
		Expect(w.Code).To(Equal(http.StatusCreated))
		var resp CreatePlayerResponse
		decodeResponse(w, &resp)
		Expect(resp.ID).To(Equal(danID)) // same record, history preserved
		Expect(resp.Restored).To(BeTrue())

		var count int
		err := database.DB.QueryRow(`SELECT COUNT(*) FROM match_players WHERE player_id = ?`, danID).Scan(&count)
		Expect(err).NotTo(HaveOccurred())
		Expect(count).To(Equal(1))
	})

	It("refuses self-archive and double-archive", func() {
		var adminID int
		err := database.DB.QueryRow(`SELECT id FROM players WHERE name = 'Admin'`).Scan(&adminID)
		Expect(err).NotTo(HaveOccurred())
		w := do(adminCookie, "POST", fmt.Sprintf("/api/admin/players/%d/archive", adminID), nil)
		Expect(w.Code).To(Equal(http.StatusBadRequest))

		Expect(archiveDan(adminCookie).Code).To(Equal(http.StatusOK))
		Expect(archiveDan(adminCookie).Code).To(Equal(http.StatusNotFound))
	})
	It("warns before restoring into an active exact-name duplicate, force restores", func() {
		// Archive Dan, then a guest Dan is created (creation checks
		// active players only). Restoring Dan would make two active
		// Dans: 409 first, force=1 restores anyway.
		Expect(archiveDan(adminCookie).Code).To(Equal(http.StatusOK))
		_, err := database.DB.Exec(`
			INSERT INTO players (name, base_skill_rating, base_fitness_rating, is_admin, tier, is_guest)
			VALUES ('Dan', 5.0, 2.0, 0, 3, 1)`)
		Expect(err).NotTo(HaveOccurred())

		w := do(adminCookie, "POST", fmt.Sprintf("/api/admin/players/%d/restore", danID), nil)
		Expect(w.Code).To(Equal(http.StatusConflict))
		Expect(w.Body.String()).To(ContainSubstring("already active"))
		var archivedCount int
		Expect(database.DB.QueryRow(
			`SELECT COUNT(*) FROM players WHERE id = ? AND archived_at IS NOT NULL`, danID).
			Scan(&archivedCount)).To(Succeed())
		Expect(archivedCount).To(Equal(1))

		w = do(adminCookie, "POST", fmt.Sprintf("/api/admin/players/%d/restore?force=1", danID), nil)
		Expect(w.Code).To(Equal(http.StatusOK))
	})
})
