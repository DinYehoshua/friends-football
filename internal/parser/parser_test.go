package parser_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"friends-football/internal/database"
	"friends-football/internal/parser"
)

func TestParser(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Parser Suite")
}

// Sample chaotic WhatsApp chat with noise, increments, and cancellations
const sampleChaoticChat = `[20/05/2026, 20:05:32] Omer: Hey guys, registration for Saturday is open!
[20/05/2026, 20:06:15] Omer: 1
[20/05/2026, 20:08:45] Dan: 2
[20/05/2026, 20:10:22] System: Niv was added by Omer
[20/05/2026, 20:12:33] Niv: 3
[20/05/2026, 20:15:00] Yossi: 4
[20/05/2026, 20:18:45] Noam: 5
[20/05/2026, 20:20:11] Eyal: Anyone watching the game tonight?
[20/05/2026, 20:22:33] Dan: Yeah, should be a good one!
[20/05/2026, 20:25:00] Amit: my friend David 7
[20/05/2026, 20:30:15] Roi: 8
[20/05/2026, 20:35:22] Gal: 9
[20/05/2026, 20:40:00] Tomer: 10
[21/05/2026, 08:15:33] Noam: Sorry guys, I can't make it Saturday 9
[21/05/2026, 09:00:00] Oren: 10
[21/05/2026, 10:30:45] Ben: 11
[21/05/2026, 12:00:00] System: Omer changed the group description
[21/05/2026, 14:22:11] Lior: 12 - we're full!
[21/05/2026, 15:00:00] Shai: Too late? Put me on waitlist
[21/05/2026, 16:30:00] Omer: @Shai yes sorry, we're at 12
[22/05/2026, 09:00:00] Amit: Hey guys, David can't make it anymore 11
[22/05/2026, 09:05:00] Shai: Great, I'll take that spot! 12
[22/05/2026, 18:00:00] Eyal: Have fun tomorrow everyone!`

var expectedPlayers = []string{
	"Omer", "Dan", "Niv", "Yossi", "Amit", "Roi",
	"Gal", "Tomer", "Oren", "Ben", "Lior", "Shai",
}

var _ = Describe("Parser", func() {
	Context("IsRateLimitError", func() {
		It("detects 429 status code errors", func() {
			err := errors.New("googleapi: Error 429: You exceeded your current quota")
			Expect(parser.IsRateLimitError(err)).To(BeTrue())
		})

		It("detects quota exceeded errors", func() {
			err := errors.New("Quota exceeded for metric: generativelanguage.googleapis.com")
			Expect(parser.IsRateLimitError(err)).To(BeTrue())
		})

		It("detects rate limit text", func() {
			err := errors.New("rate limit exceeded, please retry")
			Expect(parser.IsRateLimitError(err)).To(BeTrue())
		})

		It("detects resource exhausted errors", func() {
			err := errors.New("Resource exhausted: too many requests")
			Expect(parser.IsRateLimitError(err)).To(BeTrue())
		})

		It("returns false for nil error", func() {
			Expect(parser.IsRateLimitError(nil)).To(BeFalse())
		})

		It("returns false for unrelated errors", func() {
			err := errors.New("connection refused")
			Expect(parser.IsRateLimitError(err)).To(BeFalse())
		})

		It("is case insensitive", func() {
			err := errors.New("QUOTA EXCEEDED")
			Expect(parser.IsRateLimitError(err)).To(BeTrue())
		})
	})

	Context("IsFatalError", func() {
		It("detects context canceled", func() {
			err := errors.New("context canceled")
			Expect(parser.IsFatalError(err)).To(BeTrue())
		})

		It("detects context deadline exceeded", func() {
			err := errors.New("context deadline exceeded")
			Expect(parser.IsFatalError(err)).To(BeTrue())
		})

		It("detects API key errors", func() {
			err := errors.New("invalid API key provided")
			Expect(parser.IsFatalError(err)).To(BeTrue())
		})

		It("detects unauthorized errors", func() {
			err := errors.New("unauthorized: invalid credentials")
			Expect(parser.IsFatalError(err)).To(BeTrue())
		})

		It("detects 403 forbidden errors", func() {
			err := errors.New("googleapi: Error 403: Permission denied")
			Expect(parser.IsFatalError(err)).To(BeTrue())
		})

		It("returns false for nil error", func() {
			Expect(parser.IsFatalError(nil)).To(BeFalse())
		})

		It("returns false for rate limit errors", func() {
			err := errors.New("429 rate limit exceeded")
			Expect(parser.IsFatalError(err)).To(BeFalse())
		})

		It("returns false for generic errors", func() {
			err := errors.New("some network error")
			Expect(parser.IsFatalError(err)).To(BeFalse())
		})

		It("is case insensitive", func() {
			err := errors.New("CONTEXT CANCELED")
			Expect(parser.IsFatalError(err)).To(BeTrue())
		})
	})

	Context("ErrAIOverloaded", func() {
		It("has the expected error message", func() {
			Expect(parser.ErrAIOverloaded).To(MatchError("ai_overloaded"))
		})
	})

	Context("ResolvePlayersFromDB", func() {
		BeforeEach(func() {
			err := database.Init(":memory:")
			Expect(err).NotTo(HaveOccurred())
			seedTestPlayers()
		})

		AfterEach(func() {
			database.Close()
		})

		When("all names match database players", func() {
			It("resolves all players correctly", func() {
				extractedNames := []string{
					"Omer", "Dan", "Niv", "Yossi", "Amit", "Roi",
					"Gal", "Tomer", "Oren", "Ben", "Lior", "Shai",
				}

				result, err := parser.ResolvePlayersFromDB(extractedNames)
				Expect(err).NotTo(HaveOccurred())
				Expect(result.Players).To(HaveLen(12))
				Expect(result.UnresolvedPlayers).To(BeEmpty())

				for _, p := range result.Players {
					Expect(p.ID).To(BeNumerically(">", 0))
				}
			})
		})

		When("names match via nickname aliases", func() {
			It("resolves players using their aliases", func() {
				extractedNames := []string{
					"Omeri", "Danny", "Niv", "Yossi", "Amit", "Roi",
					"Gal", "Tomer", "Oren", "Ben", "Lior", "Shai",
				}

				result, err := parser.ResolvePlayersFromDB(extractedNames)
				Expect(err).NotTo(HaveOccurred())
				Expect(result.UnresolvedPlayers).To(BeEmpty())
				Expect(result.Players[0].Name).To(Equal("Omer"))
				Expect(result.Players[1].Name).To(Equal("Dan"))
			})
		})

		When("some names cannot be resolved", func() {
			It("creates placeholder players for unresolved names", func() {
				extractedNames := []string{
					"Omer", "Dan", "Niv", "Yossi", "Amit", "Roi",
					"Gal", "Tomer", "Oren", "Ben", "UnknownPlayer1", "UnknownPlayer2",
				}

				result, err := parser.ResolvePlayersFromDB(extractedNames)
				Expect(err).NotTo(HaveOccurred())
				Expect(result.Players).To(HaveLen(12))
				Expect(result.UnresolvedPlayers).To(HaveLen(2))

				Expect(result.UnresolvedPlayers[0].ExtractedName).To(Equal("UnknownPlayer1"))
				Expect(result.UnresolvedPlayers[0].Index).To(Equal(10))
				Expect(result.Players[10].ID).To(Equal(-1))
				Expect(result.Players[11].ID).To(Equal(-1))
			})
		})

		When("names have different casing", func() {
			It("resolves names case-insensitively", func() {
				extractedNames := []string{
					"OMER", "dan", "NiV", "YOSSI", "amit", "ROI",
					"gal", "TOMER", "oren", "BEN", "lior", "SHAI",
				}

				result, err := parser.ResolvePlayersFromDB(extractedNames)
				Expect(err).NotTo(HaveOccurred())
				Expect(result.UnresolvedPlayers).To(BeEmpty())
			})
		})

		When("names have extra whitespace", func() {
			It("resolves names after trimming", func() {
				extractedNames := []string{
					"  Omer  ", "Dan ", " Niv", "Yossi", "Amit", "Roi",
					"Gal", "Tomer", "Oren", "Ben", "Lior", "Shai",
				}

				result, err := parser.ResolvePlayersFromDB(extractedNames)
				Expect(err).NotTo(HaveOccurred())
				Expect(result.UnresolvedPlayers).To(BeEmpty())
			})
		})

		When("matching by phone number", func() {
			It("resolves players by their phone number", func() {
				extractedNames := []string{
					"+972501111111", "Dan", "Niv", "Yossi", "Amit", "Roi",
					"Gal", "Tomer", "Oren", "Ben", "Lior", "Shai",
				}

				result, err := parser.ResolvePlayersFromDB(extractedNames)
				Expect(err).NotTo(HaveOccurred())
				Expect(result.UnresolvedPlayers).To(BeEmpty())
				Expect(result.Players[0].Name).To(Equal("Omer"))
			})
		})

		When("matching Hebrew names", func() {
			BeforeEach(func() {
				// Add Hebrew players
				database.DB.Exec(`
					INSERT INTO players (name, phone, nickname_aliases, base_skill_rating, base_fitness_rating)
					VALUES ('דין יוסף', '+972509876543', '["דין", "Din", "דיני"]', 7.0, 2.0)
				`)
				database.DB.Exec(`
					INSERT INTO players (name, phone, nickname_aliases, base_skill_rating, base_fitness_rating)
					VALUES ('גל כהן', '+972508765432', '["גל", "גלי", "Gal K"]', 6.0, 2.0)
				`)
				database.DB.Exec(`
					INSERT INTO players (name, phone, nickname_aliases, base_skill_rating, base_fitness_rating)
					VALUES ('אורן ברוידא', '+972507654321', '["אורן", "Oren B"]', 8.0, 3.0)
				`)
			})

			It("resolves exact Hebrew names", func() {
				extractedNames := []string{
					"דין יוסף", "גל כהן", "אורן ברוידא", "Yossi", "Amit", "Roi",
					"Gal", "Tomer", "Oren", "Ben", "Lior", "Shai",
				}

				result, err := parser.ResolvePlayersFromDB(extractedNames)
				Expect(err).NotTo(HaveOccurred())
				Expect(result.Players[0].Name).To(Equal("דין יוסף"))
				Expect(result.Players[1].Name).To(Equal("גל כהן"))
				Expect(result.Players[2].Name).To(Equal("אורן ברוידא"))
			})

			It("resolves Hebrew aliases", func() {
				extractedNames := []string{
					"דין", "גלי", "אורן", "Yossi", "Amit", "Roi",
					"Gal", "Tomer", "Oren", "Ben", "Lior", "Shai",
				}

				result, err := parser.ResolvePlayersFromDB(extractedNames)
				Expect(err).NotTo(HaveOccurred())
				Expect(result.Players[0].Name).To(Equal("דין יוסף"))
				Expect(result.Players[1].Name).To(Equal("גל כהן"))
				Expect(result.Players[2].Name).To(Equal("אורן ברוידא"))
			})

			It("never auto-selects a partial Hebrew name; it becomes a candidate", func() {
				extractedNames := []string{
					"דין יוסף הגדול", "Dan", "Niv", "Yossi", "Amit", "Roi",
					"Gal", "Tomer", "Oren", "Ben", "Lior", "Shai",
				}

				result, err := parser.ResolvePlayersFromDB(extractedNames)
				Expect(err).NotTo(HaveOccurred())
				// "דין יוסף הגדול" contains "דין יוסף", but partial
				// matches never auto-select (PR11) — a human picks.
				Expect(result.Players[0].ID).To(Equal(-1))
				Expect(result.UnresolvedPlayers).To(HaveLen(1))
				Expect(result.UnresolvedPlayers[0].Candidates).To(HaveLen(1))
				Expect(result.UnresolvedPlayers[0].Candidates[0].Name).To(Equal("דין יוסף"))
			})

			It("resolves mixed Hebrew and English aliases", func() {
				extractedNames := []string{
					"Din", "Gal K", "Oren B", "Yossi", "Amit", "Roi",
					"Gal", "Tomer", "Oren", "Ben", "Lior", "Shai",
				}

				result, err := parser.ResolvePlayersFromDB(extractedNames)
				Expect(err).NotTo(HaveOccurred())
				Expect(result.Players[0].Name).To(Equal("דין יוסף"))
				Expect(result.Players[1].Name).To(Equal("גל כהן"))
				Expect(result.Players[2].Name).To(Equal("אורן ברוידא"))
			})
		})
	})

	Context("Matching rules (PR11: unique exact only)", func() {
		BeforeEach(func() {
			err := database.Init(":memory:")
			Expect(err).NotTo(HaveOccurred())
			seedTestPlayers()
		})

		AfterEach(func() {
			database.Close()
		})

		insert := func(name string, phone interface{}, aliases string, isGuest int) int64 {
			res, err := database.DB.Exec(`
				INSERT INTO players (name, phone, nickname_aliases, base_skill_rating, base_fitness_rating, is_guest)
				VALUES (?, ?, ?, 6.0, 2.0, ?)`, name, phone, aliases, isGuest)
			Expect(err).NotTo(HaveOccurred())
			id, err := res.LastInsertId()
			Expect(err).NotTo(HaveOccurred())
			return id
		}

		candidateNames := func(u parser.UnresolvedPlayer) []string {
			names := []string{}
			for _, c := range u.Candidates {
				names = append(names, c.Name)
			}
			return names
		}

		It("auto-selects a unique exact alias (alias learning)", func() {
			insert("הדר חדד", "+972501234567", `["הדר"]`, 0)
			result, err := parser.ResolvePlayersFromDB([]string{"הדר"})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.UnresolvedPlayers).To(BeEmpty())
			Expect(result.Players[0].Name).To(Equal("הדר חדד"))
		})

		It("never auto-selects a first-name-only partial match", func() {
			insert("הדר חדד", "+972501234567", `[]`, 0)
			result, err := parser.ResolvePlayersFromDB([]string{"הדר"})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Players[0].ID).To(Equal(-1))
			Expect(result.UnresolvedPlayers).To(HaveLen(1))
			Expect(candidateNames(result.UnresolvedPlayers[0])).To(Equal([]string{"הדר חדד"}))
		})

		It("asks when a guest record and a regular's alias share the exact name (Hadar incident)", func() {
			guestID := insert("הדר", nil, `[]`, 1)
			regularID := insert("הדר חדד", "+972501234567", `["הדר"]`, 0)
			result, err := parser.ResolvePlayersFromDB([]string{"הדר"})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Players[0].ID).To(Equal(-1))
			Expect(result.UnresolvedPlayers).To(HaveLen(1))
			candidates := result.UnresolvedPlayers[0].Candidates
			Expect(candidates).To(HaveLen(2))
			byID := map[int]parser.Candidate{}
			for _, c := range candidates {
				byID[c.ID] = c
			}
			Expect(byID[int(guestID)].IsGuest).To(BeTrue())
			Expect(byID[int(regularID)].IsGuest).To(BeFalse())
		})

		It("asks on a shared alias (two Omers) instead of guessing", func() {
			insert("Yotam A", "+972501234561", `["יותם"]`, 0)
			insert("Yotam B", "+972501234562", `["יותם"]`, 0)
			result, err := parser.ResolvePlayersFromDB([]string{"יותם"})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Players[0].ID).To(Equal(-1))
			Expect(candidateNames(result.UnresolvedPlayers[0])).To(ConsistOf("Yotam A", "Yotam B"))

			// A first-name partial of both is likewise only candidates.
			result, err = parser.ResolvePlayersFromDB([]string{"Yotam"})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Players[0].ID).To(Equal(-1))
			Expect(candidateNames(result.UnresolvedPlayers[0])).To(ConsistOf("Yotam A", "Yotam B"))
		})

		It("does not capture Friend Omer onto Omer", func() {
			for _, label := range []string{"חבר עומר", "Friend Omer", "Omer Friend"} {
				result, err := parser.ResolvePlayersFromDB([]string{label})
				Expect(err).NotTo(HaveOccurred())
				Expect(result.Players[0].ID).To(Equal(-1), label)
				Expect(result.UnresolvedPlayers[0].Candidates).To(BeEmpty(), label)
			}
		})

		It("auto-selects an exact guest record named חבר עומר", func() {
			guestID := insert("חבר עומר", nil, `[]`, 1)
			result, err := parser.ResolvePlayersFromDB([]string{"חבר עומר"})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.UnresolvedPlayers).To(BeEmpty())
			Expect(result.Players[0].ID).To(Equal(int(guestID)))
			Expect(result.Players[0].IsGuest).To(BeTrue())
		})

		It("matches an unsaved contact by phone, +972 or 0 form", func() {
			// Omer is seeded with +972501111111.
			for _, phone := range []string{"+972501111111", "+972 50-111-1111", "0501111111", "972501111111"} {
				result, err := parser.ResolveEntriesFromDB([]parser.ExtractedEntry{
					{Name: phone, Phone: phone},
				})
				Expect(err).NotTo(HaveOccurred())
				Expect(result.UnresolvedPlayers).To(BeEmpty(), phone)
				Expect(result.Players[0].Name).To(Equal("Omer"), phone)
			}
		})

		It("carries phone and stripped profile name on unresolved entries", func() {
			result, err := parser.ResolveEntriesFromDB([]parser.ExtractedEntry{
				{Name: "~Stranger", Phone: "+972501234599", ProfileName: "~Stranger"},
			})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Players[0].ID).To(Equal(-1))
			u := result.UnresolvedPlayers[0]
			Expect(u.ExtractedName).To(Equal("Stranger"))
			Expect(u.Phone).To(Equal("+972501234599"))
			Expect(u.ProfileName).To(Equal("Stranger"))
			Expect(u.Candidates).To(BeEmpty())
		})

		It("includes last_played on candidates", func() {
			hadadID := insert("הדר חדד", "+972501234567", `[]`, 0)
			_, err := database.DB.Exec(`INSERT INTO matches (id, match_date) VALUES (1, '2026-12-19')`)
			Expect(err).NotTo(HaveOccurred())
			_, err = database.DB.Exec(`INSERT INTO match_players (match_id, player_id, team) VALUES (1, ?, 'blue')`, hadadID)
			Expect(err).NotTo(HaveOccurred())

			result, err := parser.ResolvePlayersFromDB([]string{"הדר"})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.UnresolvedPlayers[0].Candidates).To(HaveLen(1))
			Expect(result.UnresolvedPlayers[0].Candidates[0].LastPlayed).To(Equal("2026-12-19"))
		})

		It("ignores archived players entirely", func() {
			id := insert("Archived Guy", "+972501234563", `[]`, 0)
			_, err := database.DB.Exec(`UPDATE players SET archived_at = CURRENT_TIMESTAMP WHERE id = ?`, id)
			Expect(err).NotTo(HaveOccurred())
			result, err := parser.ResolvePlayersFromDB([]string{"Archived Guy"})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Players[0].ID).To(Equal(-1))
			Expect(result.UnresolvedPlayers[0].Candidates).To(BeEmpty())
		})
	})

	Context("ExtractChatFromZip", func() {
		When("given a valid zip with _chat.txt", func() {
			It("extracts the chat content", func() {
				zipData := createTestZip("_chat.txt", sampleChaoticChat)

				content, err := parser.ExtractChatFromZipBytes(zipData)
				Expect(err).NotTo(HaveOccurred())
				Expect(content).To(Equal(sampleChaoticChat))
			})
		})

		When("given a zip without _chat.txt", func() {
			It("returns ErrChatFileNotFound", func() {
				zipData := createTestZip("other.txt", "some content")

				_, err := parser.ExtractChatFromZipBytes(zipData)
				Expect(err).To(MatchError(parser.ErrChatFileNotFound))
			})
		})

		When("given invalid zip data", func() {
			It("returns ErrInvalidZip", func() {
				_, err := parser.ExtractChatFromZipBytes([]byte("not a zip"))
				Expect(err).To(MatchError(ContainSubstring("invalid zip file")))
			})
		})

		When("given a real WhatsApp export zip", func() {
			It("extracts chat content from the actual file", func() {
				zipPath := "/Users/i547928/dev/private/friends-football/WhatsApp Chat - כדורגל חברים⚽👨🏽_🤝_👨🏻.zip"

				if _, err := os.Stat(zipPath); os.IsNotExist(err) {
					Skip("WhatsApp export zip not found")
				}

				content, err := parser.ExtractChatFromZip(zipPath)
				Expect(err).NotTo(HaveOccurred())
				Expect(content).NotTo(BeEmpty())
				Expect(len(content)).To(BeNumerically(">", 1000))
			})
		})
	})

	Context("Chat content analysis", func() {
		It("sample chat contains expected registration patterns", func() {
			Expect(sampleChaoticChat).To(ContainSubstring("registration"))
			Expect(sampleChaoticChat).To(ContainSubstring("can't make it"))
			Expect(sampleChaoticChat).To(ContainSubstring("System:"))
		})

		It("expected players list has exactly 12 entries", func() {
			Expect(expectedPlayers).To(HaveLen(12))
		})
	})

	Context("Error constants", func() {
		It("defines expected error types", func() {
			Expect(parser.ErrNoAPIKey).To(MatchError("GEMINI_API_KEY environment variable not set"))
			Expect(parser.ErrInvalidResponse).To(MatchError("invalid response from Gemini"))
			Expect(parser.ErrPlayerCountInvalid).To(MatchError("expected exactly 12 players from chat"))
			Expect(parser.ErrChatFileNotFound).To(MatchError("_chat.txt not found in zip archive"))
			Expect(parser.ErrInvalidZip).To(MatchError("invalid zip file"))
		})
	})

	Context("Parser.New", func() {
		It("returns ErrNoAPIKey when GEMINI_API_KEY is not set", func() {
			// Save and clear existing key
			originalKey := os.Getenv("GEMINI_API_KEY")
			os.Unsetenv("GEMINI_API_KEY")
			defer func() {
				if originalKey != "" {
					os.Setenv("GEMINI_API_KEY", originalKey)
				}
			}()

			_, err := parser.New(context.Background())
			Expect(err).To(MatchError(parser.ErrNoAPIKey))
		})
	})

	// Integration tests - skipped unless GEMINI_API_KEY is set
	Context("ParseChat integration", func() {
		var p *parser.Parser
		var ctx context.Context

		BeforeEach(func() {
			if os.Getenv("GEMINI_API_KEY") == "" {
				Skip("GEMINI_API_KEY not set - skipping integration tests")
			}

			ctx = context.Background()
			var err error
			p, err = parser.New(ctx)
			Expect(err).NotTo(HaveOccurred())
		})

		AfterEach(func() {
			if p != nil {
				p.Close()
			}
		})

		It("parses sample chat and returns 12 players", func() {
			names, err := p.ParseChat(ctx, sampleChaoticChat)
			// May fail with rate limit - that's expected
			if err == parser.ErrAIOverloaded {
				Skip("AI overloaded - rate limit hit during test")
			}
			Expect(err).NotTo(HaveOccurred())
			Expect(names).To(HaveLen(12))
		})
	})

	Context("TrimChatHistory", func() {
		// Helper function to format date for tests
		formatTestDate := func(t time.Time) string {
			return t.Format("02/01/2006")
		}

		It("trims chat to last 8 days from current date", func() {
			now := time.Now()
			// Create dates relative to today
			oldDate := now.AddDate(0, 0, -20)   // 20 days ago - should be trimmed
			withinDate := now.AddDate(0, 0, -5) // 5 days ago - should be included
			recentDate := now.AddDate(0, 0, -1) // yesterday - should be included

			longChat := fmt.Sprintf(`[%s, 10:00:00] Omer: Old message
[%s, 10:00:00] Dan: Within 8 days
[%s, 10:00:00] Niv: Recent`,
				formatTestDate(oldDate),
				formatTestDate(withinDate),
				formatTestDate(recentDate))

			trimmed := parser.TrimChatHistory(longChat)

			// Cutoff is 8 days from NOW
			Expect(trimmed).NotTo(ContainSubstring("Old message"))
			Expect(trimmed).To(ContainSubstring("Within 8 days"))
			Expect(trimmed).To(ContainSubstring("Recent"))
		})

		It("returns original content when all messages are within 8 days", func() {
			now := time.Now()
			d1 := now.AddDate(0, 0, -3)
			d2 := now.AddDate(0, 0, -2)
			d3 := now.AddDate(0, 0, -1)

			shortChat := fmt.Sprintf(`[%s, 10:00:00] Omer: First
[%s, 10:00:00] Dan: Second
[%s, 10:00:00] Niv: Third`,
				formatTestDate(d1),
				formatTestDate(d2),
				formatTestDate(d3))

			trimmed := parser.TrimChatHistory(shortChat)

			Expect(trimmed).To(ContainSubstring("First"))
			Expect(trimmed).To(ContainSubstring("Second"))
			Expect(trimmed).To(ContainSubstring("Third"))
		})

		It("returns empty when no dates found", func() {
			noDateChat := `Random text without dates
Another line
More content`

			trimmed := parser.TrimChatHistory(noDateChat)

			Expect(trimmed).To(Equal(""))
		})

		It("handles empty input", func() {
			trimmed := parser.TrimChatHistory("")
			Expect(trimmed).To(Equal(""))
		})

		It("handles multiline messages correctly", func() {
			now := time.Now()
			oldDate := now.AddDate(0, 0, -15)
			withinDate := now.AddDate(0, 0, -5)
			recentDate := now.AddDate(0, 0, -2)

			chat := fmt.Sprintf(`[%s, 10:00:00] Omer: Old message
with continuation
[%s, 10:00:00] Dan: Within range
also has continuation
[%s, 10:00:00] Niv: Last`,
				formatTestDate(oldDate),
				formatTestDate(withinDate),
				formatTestDate(recentDate))

			trimmed := parser.TrimChatHistory(chat)

			// Old message AND its continuation should be trimmed
			Expect(trimmed).NotTo(ContainSubstring("Old message"))
			Expect(trimmed).NotTo(ContainSubstring("with continuation"))
			// Recent messages should be included
			Expect(trimmed).To(ContainSubstring("Within range"))
			Expect(trimmed).To(ContainSubstring("also has continuation"))
			Expect(trimmed).To(ContainSubstring("Last"))
		})

		It("handles real WhatsApp format with Hebrew", func() {
			now := time.Now()
			oldDate := now.AddDate(0, 0, -15)
			d1 := now.AddDate(0, 0, -5)
			d2 := now.AddDate(0, 0, -3)
			d3 := now.AddDate(0, 0, -1)

			hebrewChat := fmt.Sprintf(`[%s, 20:00:00] עומר כדורגל: מתחילים סבב חדש
[%s, 10:00:00] דין יהושע: 1
[%s, 14:00:00] סתיו הרשמן כדורגל: 2
[%s, 15:47:59] עודד שמיר: מבטל, 2`,
				formatTestDate(oldDate),
				formatTestDate(d1),
				formatTestDate(d2),
				formatTestDate(d3))

			trimmed := parser.TrimChatHistory(hebrewChat)

			// Old message should be trimmed, recent ones should remain
			Expect(trimmed).NotTo(ContainSubstring("מתחילים סבב חדש"))
			Expect(trimmed).To(ContainSubstring("דין יהושע: 1"))
			Expect(trimmed).To(ContainSubstring("עודד שמיר: מבטל"))
		})

		It("handles lines with Unicode control characters (RTL/LTR marks)", func() {
			now := time.Now()
			oldDate := now.AddDate(0, 0, -20)
			recentDate := now.AddDate(0, 0, -2)

			rtlChat := fmt.Sprintf("\u200E[%s, 10:00:00] Old: message\n\u200F[%s, 10:00:00] New: message",
				formatTestDate(oldDate),
				formatTestDate(recentDate))

			trimmed := parser.TrimChatHistory(rtlChat)

			Expect(trimmed).NotTo(ContainSubstring("Old"))
			Expect(trimmed).To(ContainSubstring("New"))
		})

		It("handles single-digit hours in timestamps", func() {
			now := time.Now()
			oldDate := now.AddDate(0, 0, -20)
			recentDate := now.AddDate(0, 0, -2)

			chat := fmt.Sprintf(`[%s, 8:00:00] Old: early morning
[%s, 9:30:00] New: also early`,
				formatTestDate(oldDate),
				formatTestDate(recentDate))

			trimmed := parser.TrimChatHistory(chat)

			Expect(trimmed).NotTo(ContainSubstring("Old"))
			Expect(trimmed).To(ContainSubstring("New"))
		})

		It("trims messages exactly at 8 days boundary", func() {
			now := time.Now()
			// 9 days ago should be trimmed
			nineAgo := now.AddDate(0, 0, -9)
			// 8 days ago should be included
			eightAgo := now.AddDate(0, 0, -8)
			// 7 days ago should be included
			sevenAgo := now.AddDate(0, 0, -7)

			chat := fmt.Sprintf(`[%s, 10:00:00] Omer: Nine days ago
[%s, 10:00:00] Dan: Eight days ago
[%s, 10:00:00] Niv: Seven days ago`,
				formatTestDate(nineAgo),
				formatTestDate(eightAgo),
				formatTestDate(sevenAgo))

			trimmed := parser.TrimChatHistory(chat)

			Expect(trimmed).NotTo(ContainSubstring("Nine days ago"))
			Expect(trimmed).To(ContainSubstring("Eight days ago"))
			Expect(trimmed).To(ContainSubstring("Seven days ago"))
		})

		It("returns empty when all messages are older than cutoff", func() {
			now := time.Now()
			veryOld := now.AddDate(0, 0, -30)
			alsoOld := now.AddDate(0, 0, -20)

			chat := fmt.Sprintf(`[%s, 10:00:00] Omer: Very old message
[%s, 10:00:00] Dan: Also old`,
				formatTestDate(veryOld),
				formatTestDate(alsoOld))

			trimmed := parser.TrimChatHistory(chat)

			Expect(trimmed).To(Equal(""))
		})
	})
})

// createTestZip creates an in-memory zip file with the given filename and content.
func createTestZip(filename, content string) []byte {
	buf := new(bytes.Buffer)
	w := zip.NewWriter(buf)

	f, _ := w.Create(filename)
	f.Write([]byte(content))
	w.Close()

	return buf.Bytes()
}

// seedTestPlayers populates the database with test players including aliases.
func seedTestPlayers() {
	players := []struct {
		name    string
		phone   string
		aliases []string
	}{
		{"Omer", "+972501111111", []string{"Omeri", "Omer K"}},
		{"Dan", "+972502222222", []string{"Danny", "Daniel"}},
		{"Niv", "+972503333333", []string{"Nivi"}},
		{"Yossi", "+972504444444", []string{"Yosef", "Joe"}},
		{"Amit", "+972505555555", []string{"Amiti"}},
		{"Roi", "+972506666666", []string{"Roy"}},
		{"Gal", "+972507777777", []string{"Gali"}},
		{"Tomer", "+972508888888", []string{"Tom"}},
		{"Oren", "+972509999999", []string{"Oreni"}},
		{"Ben", "+972500000000", []string{"Benny", "Benjamin"}},
		{"Lior", "+972501010101", []string{"Li"}},
		{"Shai", "+972502020202", []string{"Shay"}},
		{"Noam", "+972503030303", []string{"Noami"}},
		{"Eyal", "+972504040404", []string{"Eyali"}},
	}

	for _, p := range players {
		aliasesJSON, _ := json.Marshal(p.aliases)
		database.DB.Exec(`
			INSERT INTO players (name, phone, nickname_aliases, base_skill_rating, base_fitness_rating)
			VALUES (?, ?, ?, 6.0, 2.0)
		`, p.name, p.phone, string(aliasesJSON))
	}
}
