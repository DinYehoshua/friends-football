package server

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Test RSA key used to sign JWTs the way Google would. verifyGoogleIDToken
// resolves keys through googlePublicKeyForKid, which tests point at this key.
var (
	testGoogleKeyOnce sync.Once
	testGoogleKey     *rsa.PrivateKey
)

func getTestGoogleKey() *rsa.PrivateKey {
	testGoogleKeyOnce.Do(func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		testGoogleKey = key
	})
	return testGoogleKey
}

func signTestSegments(headerB64, payloadB64 string, key *rsa.PrivateKey) string {
	signingInput := headerB64 + "." + payloadB64
	hashed := sha256.Sum256([]byte(signingInput))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hashed[:])
	Expect(err).NotTo(HaveOccurred())
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(signature)
}

// createTestJWT creates a properly signed JWT for testing.
func createTestJWT(claims GoogleClaims) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT","kid":"test-kid"}`))
	payload, _ := json.Marshal(claims)
	payloadB64 := base64.RawURLEncoding.EncodeToString(payload)
	return signTestSegments(header, payloadB64, getTestGoogleKey())
}

var _ = Describe("Auth Handlers Unit Tests", func() {
	Describe("verifyGoogleIDToken", func() {
		var originalClientID string
		var originalKeyFunc func(string) (*rsa.PublicKey, error)

		BeforeEach(func() {
			// Save and set test client ID
			originalClientID = googleClientID
			googleClientID = "test-client-id.apps.googleusercontent.com"
			originalKeyFunc = googlePublicKeyForKid
			googlePublicKeyForKid = func(kid string) (*rsa.PublicKey, error) {
				if kid != "test-kid" {
					return nil, fmt.Errorf("unknown Google signing key %q", kid)
				}
				return &getTestGoogleKey().PublicKey, nil
			}
		})

		AfterEach(func() {
			// Restore original client ID and key resolver
			googleClientID = originalClientID
			googlePublicKeyForKid = originalKeyFunc
		})

		It("rejects when GOOGLE_CLIENT_ID is not configured", func() {
			googleClientID = ""
			token := createTestJWT(GoogleClaims{
				Email:         "test@example.com",
				EmailVerified: true,
				Name:          "Test User",
				Sub:           "123456",
				Aud:           "test-client-id.apps.googleusercontent.com",
				Iss:           "accounts.google.com",
				Exp:           time.Now().Add(1 * time.Hour).Unix(),
			})

			_, err := verifyGoogleIDToken(token)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("GOOGLE_CLIENT_ID not configured"))
		})

		It("rejects invalid token format (not 3 parts)", func() {
			_, err := verifyGoogleIDToken("invalid-token")
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("invalid token format"))
		})

		It("rejects invalid base64 payload", func() {
			header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT","kid":"test-kid"}`))
			token := signTestSegments(header, "!!!invalid-base64!!!", getTestGoogleKey())
			_, err := verifyGoogleIDToken(token)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("failed to decode payload"))
		})

		It("rejects invalid JSON payload", func() {
			header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT","kid":"test-kid"}`))
			invalidPayload := base64.RawURLEncoding.EncodeToString([]byte("not-json"))
			token := signTestSegments(header, invalidPayload, getTestGoogleKey())
			_, err := verifyGoogleIDToken(token)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("failed to parse claims"))
		})

		It("rejects a forged signature", func() {
			otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
			Expect(err).NotTo(HaveOccurred())
			header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT","kid":"test-kid"}`))
			payload, _ := json.Marshal(GoogleClaims{
				Email:         "victim@example.com",
				EmailVerified: true,
				Name:          "Victim",
				Sub:           "victim-123",
				Aud:           "test-client-id.apps.googleusercontent.com",
				Iss:           "accounts.google.com",
				Exp:           time.Now().Add(1 * time.Hour).Unix(),
			})
			token := signTestSegments(header, base64.RawURLEncoding.EncodeToString(payload), otherKey)

			_, err = verifyGoogleIDToken(token)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("invalid token signature"))
		})

		It("rejects an unknown key id", func() {
			header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT","kid":"unknown-kid"}`))
			payload, _ := json.Marshal(GoogleClaims{
				Email:         "test@example.com",
				EmailVerified: true,
				Aud:           "test-client-id.apps.googleusercontent.com",
				Iss:           "accounts.google.com",
				Exp:           time.Now().Add(1 * time.Hour).Unix(),
			})
			token := signTestSegments(header, base64.RawURLEncoding.EncodeToString(payload), getTestGoogleKey())

			_, err := verifyGoogleIDToken(token)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("unknown Google signing key"))
		})

		It("rejects a non-RS256 algorithm", func() {
			header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT","kid":"test-kid"}`))
			payload, _ := json.Marshal(GoogleClaims{
				Email:         "test@example.com",
				EmailVerified: true,
				Aud:           "test-client-id.apps.googleusercontent.com",
				Iss:           "accounts.google.com",
				Exp:           time.Now().Add(1 * time.Hour).Unix(),
			})
			token := signTestSegments(header, base64.RawURLEncoding.EncodeToString(payload), getTestGoogleKey())

			_, err := verifyGoogleIDToken(token)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("unexpected signing algorithm"))
		})

		It("rejects wrong audience (confused deputy attack)", func() {
			token := createTestJWT(GoogleClaims{
				Email:         "attacker@example.com",
				EmailVerified: true,
				Name:          "Attacker",
				Sub:           "attacker-123",
				Aud:           "different-app-client-id.apps.googleusercontent.com", // Wrong client ID
				Iss:           "accounts.google.com",
				Exp:           time.Now().Add(1 * time.Hour).Unix(),
			})

			_, err := verifyGoogleIDToken(token)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("invalid audience"))
		})

		It("rejects invalid issuer", func() {
			token := createTestJWT(GoogleClaims{
				Email:         "test@example.com",
				EmailVerified: true,
				Name:          "Test User",
				Sub:           "123456",
				Aud:           "test-client-id.apps.googleusercontent.com",
				Iss:           "malicious-issuer.com", // Wrong issuer
				Exp:           time.Now().Add(1 * time.Hour).Unix(),
			})

			_, err := verifyGoogleIDToken(token)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("invalid issuer"))
		})

		It("rejects expired token", func() {
			token := createTestJWT(GoogleClaims{
				Email:         "test@example.com",
				EmailVerified: true,
				Name:          "Test User",
				Sub:           "123456",
				Aud:           "test-client-id.apps.googleusercontent.com",
				Iss:           "accounts.google.com",
				Exp:           time.Now().Add(-1 * time.Hour).Unix(), // Expired
			})

			_, err := verifyGoogleIDToken(token)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("token expired"))
		})

		It("rejects token without email", func() {
			token := createTestJWT(GoogleClaims{
				Email:         "", // No email
				EmailVerified: true,
				Name:          "Test User",
				Sub:           "123456",
				Aud:           "test-client-id.apps.googleusercontent.com",
				Iss:           "accounts.google.com",
				Exp:           time.Now().Add(1 * time.Hour).Unix(),
			})

			_, err := verifyGoogleIDToken(token)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("no email in token"))
		})

		It("accepts valid token with accounts.google.com issuer", func() {
			token := createTestJWT(GoogleClaims{
				Email:         "test@example.com",
				EmailVerified: true,
				Name:          "Test User",
				Sub:           "123456",
				Aud:           "test-client-id.apps.googleusercontent.com",
				Iss:           "accounts.google.com",
				Exp:           time.Now().Add(1 * time.Hour).Unix(),
			})

			claims, err := verifyGoogleIDToken(token)
			Expect(err).NotTo(HaveOccurred())
			Expect(claims.Email).To(Equal("test@example.com"))
			Expect(claims.Name).To(Equal("Test User"))
		})

		It("accepts valid token with https://accounts.google.com issuer", func() {
			token := createTestJWT(GoogleClaims{
				Email:         "test@example.com",
				EmailVerified: true,
				Name:          "Test User",
				Sub:           "123456",
				Aud:           "test-client-id.apps.googleusercontent.com",
				Iss:           "https://accounts.google.com",
				Exp:           time.Now().Add(1 * time.Hour).Unix(),
			})

			claims, err := verifyGoogleIDToken(token)
			Expect(err).NotTo(HaveOccurred())
			Expect(claims.Email).To(Equal("test@example.com"))
		})
	})

	Describe("generateClaimToken", func() {
		It("generates unique tokens", func() {
			token1 := generateClaimToken()
			token2 := generateClaimToken()

			Expect(token1).NotTo(BeEmpty())
			Expect(token2).NotTo(BeEmpty())
			Expect(token1).NotTo(Equal(token2))
		})

		It("generates URL-safe tokens", func() {
			token := generateClaimToken()
			// Should be valid base64url
			_, err := base64.URLEncoding.DecodeString(token)
			Expect(err).NotTo(HaveOccurred())
		})
	})

	Describe("cleanExpiredClaimTokens", func() {
		It("removes expired tokens", func() {
			expiredToken := "expired-token"
			validToken := "valid-token"

			claimTokens[expiredToken] = claimTokenData{
				Email:     "expired@example.com",
				Name:      "Expired",
				ExpiresAt: time.Now().Add(-1 * time.Minute),
			}
			claimTokens[validToken] = claimTokenData{
				Email:     "valid@example.com",
				Name:      "Valid",
				ExpiresAt: time.Now().Add(10 * time.Minute),
			}

			cleanExpiredClaimTokens()

			_, expiredExists := claimTokens[expiredToken]
			_, validExists := claimTokens[validToken]

			Expect(expiredExists).To(BeFalse())
			Expect(validExists).To(BeTrue())

			// Clean up
			delete(claimTokens, validToken)
		})
	})

	Describe("mapFitnessCategory", func() {
		It("maps all valid categories", func() {
			cases := []struct {
				input    string
				expected int
			}{
				{"Low", 1},
				{"low", 1},
				{"LOW", 1},
				{"Ok", 2},
				{"ok", 2},
				{"Good", 3},
				{"good", 3},
				{"Great", 4},
				{"great", 4},
				{"Excellent", 5},
				{"excellent", 5},
			}

			for _, tc := range cases {
				result, err := mapFitnessCategory(tc.input)
				Expect(err).NotTo(HaveOccurred(), "Input: %s", tc.input)
				Expect(result).To(Equal(tc.expected), "Input: %s", tc.input)
			}
		})

		It("handles whitespace", func() {
			result, err := mapFitnessCategory("  Good  ")
			Expect(err).NotTo(HaveOccurred())
			Expect(result).To(Equal(3))
		})

		It("rejects invalid category", func() {
			_, err := mapFitnessCategory("Super")
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("Low"))
		})
	})

	Describe("mapFitnessToCategory", func() {
		It("maps all valid integers", func() {
			cases := []struct {
				input    int
				expected string
			}{
				{1, "Low"},
				{2, "Ok"},
				{3, "Good"},
				{4, "Great"},
				{5, "Excellent"},
			}

			for _, tc := range cases {
				result := mapFitnessToCategory(tc.input)
				Expect(result).To(Equal(tc.expected), "Input: %d", tc.input)
			}
		})

		It("defaults to Ok for unknown values", func() {
			result := mapFitnessToCategory(99)
			Expect(result).To(Equal("Ok"))
		})
	})

	Describe("session token functions", func() {
		It("creates and validates session token", func() {
			playerID := 42
			token := createSessionToken(playerID)

			Expect(token).NotTo(BeEmpty())

			validatedID, err := validateSessionToken(token)
			Expect(err).NotTo(HaveOccurred())
			Expect(validatedID).To(Equal(playerID))
		})

		It("rejects tampered token", func() {
			token := createSessionToken(42)
			// Tamper with the token
			tamperedToken := token[:len(token)-5] + "XXXXX"

			_, err := validateSessionToken(tamperedToken)
			Expect(err).To(HaveOccurred())
		})

		It("rejects invalid base64", func() {
			_, err := validateSessionToken("not-valid-base64!!!")
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("invalid token encoding"))
		})

		It("rejects token without signature", func() {
			data := base64.URLEncoding.EncodeToString([]byte("1:12345"))
			_, err := validateSessionToken(data)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("invalid token format"))
		})

		It("accepts a token issued weeks ago", func() {
			token := createSessionTokenAt(42, time.Now().Add(-30*24*time.Hour))
			playerID, err := validateSessionToken(token)
			Expect(err).NotTo(HaveOccurred())
			Expect(playerID).To(Equal(42))
		})

		It("rejects a token older than the session max age", func() {
			token := createSessionTokenAt(42, time.Now().Add(-sessionTokenMaxAge-time.Hour))
			_, err := validateSessionToken(token)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("session expired"))
		})
	})

	Describe("setSessionCookie", func() {
		It("sets a 180-day HttpOnly cookie, Secure behind HTTPS proxy", func() {
			req := httptest.NewRequest("GET", "/api/auth/me", nil)
			req.Header.Set("X-Forwarded-Proto", "https")
			rec := httptest.NewRecorder()

			setSessionCookie(rec, req, 42)

			cookies := rec.Result().Cookies()
			Expect(cookies).To(HaveLen(1))
			cookie := cookies[0]
			Expect(cookie.Name).To(Equal(sessionCookieName))
			Expect(cookie.MaxAge).To(Equal(86400 * 180))
			Expect(cookie.HttpOnly).To(BeTrue())
			Expect(cookie.Secure).To(BeTrue())
			Expect(cookie.SameSite).To(Equal(http.SameSiteLaxMode))
			Expect(cookie.Path).To(Equal("/"))
			playerID, err := validateSessionToken(cookie.Value)
			Expect(err).NotTo(HaveOccurred())
			Expect(playerID).To(Equal(42))
		})

		It("does not set Secure on plain HTTP (local dev)", func() {
			req := httptest.NewRequest("GET", "/api/auth/me", nil)
			rec := httptest.NewRecorder()

			setSessionCookie(rec, req, 42)

			Expect(rec.Result().Cookies()[0].Secure).To(BeFalse())
		})
	})

	Describe("normalizePhoneNumber", func() {
		It("normalizes Israeli formats to local form", func() {
			cases := map[string]string{
				"0501234567":       "0501234567",
				"050-1234567":      "0501234567",
				"050 123 4567":     "0501234567",
				"+972501234567":    "0501234567",
				"+972-50-123-4567": "0501234567",
				"972501234567":     "0501234567",
			}
			for input, expected := range cases {
				normalized, err := normalizePhoneNumber(input)
				Expect(err).NotTo(HaveOccurred(), "Input: %s", input)
				Expect(normalized).To(Equal(expected), "Input: %s", input)
			}
		})

		It("rejects invalid numbers", func() {
			for _, input := range []string{"", "123", "05012345678", "abcdefghij", "+1234567890"} {
				_, err := normalizePhoneNumber(input)
				Expect(err).To(HaveOccurred(), "Input: %s", input)
			}
		})
	})
})
