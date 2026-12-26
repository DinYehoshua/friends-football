package parser

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/generative-ai-go/genai"
	"google.golang.org/api/option"

	"friends-football/internal/database"
)

const (
	apiKeyEnvVar    = "GEMINI_API_KEY"
	expectedCount   = 12
	chatFileName    = "_chat.txt"
	chatHistoryDays = 8 // Number of days of chat history to keep
)

// WhatsApp date pattern: [DD/MM/YYYY, HH:MM:SS] (with optional Unicode control chars at start)
// The \p{Cf} matches Unicode "format" characters like U+200E (LTR mark), U+200F (RTL mark)
var whatsappDateRegex = regexp.MustCompile(`^[\p{Cf}\s]*\[(\d{2}/\d{2}/\d{4}), \d{1,2}:\d{2}:\d{2}\]`)

// Models to try in order (fallback on rate limit errors)
var modelFallbackOrder = []string{
	"gemini-3.1-flash-lite", // Primary - auto-updates to newest
	"gemini-flash-latest",   // First fallback
	"gemini-2.5-flash",      // Second fallback
	"gemini-2.5-flash-lite", // Final fallback
}

var (
	ErrNoAPIKey           = errors.New("GEMINI_API_KEY environment variable not set")
	ErrInvalidResponse    = errors.New("invalid response from Gemini")
	ErrPlayerCountInvalid = errors.New("expected exactly 12 players from chat")
	ErrChatFileNotFound   = errors.New("_chat.txt not found in zip archive")
	ErrInvalidZip         = errors.New("invalid zip file")
	ErrAIOverloaded       = errors.New("ai_overloaded") // All models rate limited
)

// Parser handles WhatsApp chat parsing using Gemini LLM.
type Parser struct {
	client *genai.Client
}

// ExtractedEntry is one attendee as extracted by Gemini: the displayed
// name, plus a phone number and/or WhatsApp profile name ("~Name") when
// the sender is an unsaved contact and those are shown instead of (or
// alongside) a saved contact name.
type ExtractedEntry struct {
	Name        string `json:"name"`
	Phone       string `json:"phone,omitempty"`
	ProfileName string `json:"profile_name,omitempty"`
}

// Candidate is a possible player for an unresolved entry, shown in the
// "Who is 'X'?" sheet for a human to pick. LastPlayed is YYYY-MM-DD or
// "" when the player has no recorded match.
type Candidate struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	IsGuest    bool   `json:"is_guest"`
	LastPlayed string `json:"last_played"`
}

// UnresolvedPlayer is an extracted entry that could not be auto-selected:
// either nothing matched exactly, or more than one player matched exactly
// (ambiguity always asks — the system never guesses between two Hadars).
// Candidates holds exact-multiple matches first, then partial/first-token
// matches, for the human to choose from.
type UnresolvedPlayer struct {
	ExtractedName string
	Index         int
	Phone         string
	ProfileName   string
	Candidates    []Candidate
}

// ParseResult contains the parsing outcome with resolved and unresolved players.
// Players always has one entry per extracted entry, with ID=-1 placeholders
// for unresolved ones.
type ParseResult struct {
	Players           []database.Player
	UnresolvedPlayers []UnresolvedPlayer
	ExtractedNames    []string
	ExtractedEntries  []ExtractedEntry
}

// normalizeEntry trims an extracted entry and strips the "~" WhatsApp
// puts in front of profile names.
func normalizeEntry(e ExtractedEntry) ExtractedEntry {
	e.Name = strings.TrimSpace(e.Name)
	e.Phone = strings.TrimSpace(e.Phone)
	e.ProfileName = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(e.ProfileName), "~"))
	if strings.HasPrefix(e.Name, "~") {
		// The displayed label itself was a profile name.
		if e.ProfileName == "" {
			e.ProfileName = strings.TrimSpace(strings.TrimPrefix(e.Name, "~"))
		}
		e.Name = e.ProfileName
	}
	return e
}

// displayName is the label to show for an entry.
func (e ExtractedEntry) displayName() string {
	if e.Name != "" {
		return e.Name
	}
	if e.ProfileName != "" {
		return e.ProfileName
	}
	return e.Phone
}

// New creates a new Parser with Gemini client.
func New(ctx context.Context) (*Parser, error) {
	apiKey := os.Getenv(apiKeyEnvVar)
	if apiKey == "" {
		return nil, ErrNoAPIKey
	}

	client, err := genai.NewClient(ctx, option.WithAPIKey(apiKey))
	if err != nil {
		return nil, fmt.Errorf("failed to create Gemini client: %w", err)
	}

	return &Parser{
		client: client,
	}, nil
}

// NewWithClient creates a Parser with a pre-configured client (for testing).
func NewWithClient(client *genai.Client) *Parser {
	return &Parser{
		client: client,
	}
}

// createModel creates and configures a model by name.
func (p *Parser) createModel(modelName string) *genai.GenerativeModel {
	model := p.client.GenerativeModel(modelName)
	model.ResponseMIMEType = "application/json"
	model.ResponseSchema = &genai.Schema{
		Type: genai.TypeArray,
		Items: &genai.Schema{
			Type: genai.TypeObject,
			Properties: map[string]*genai.Schema{
				"name": {
					Type:        genai.TypeString,
					Description: "Attendee name/nickname exactly as shown (saved contact name, or the phone number / profile name if that is all that is shown)",
				},
				"phone": {
					Type:        genai.TypeString,
					Description: "Phone number exactly as shown, only when a number is displayed for an unsaved contact; omit otherwise",
				},
				"profile_name": {
					Type:        genai.TypeString,
					Description: "WhatsApp profile name shown after a ~ for an unsaved contact, without the ~; omit otherwise",
				},
			},
			Required: []string{"name"},
		},
		Description: "Array of exactly 12 attendees of the match, each with a name and optionally a phone number and/or WhatsApp profile name",
	}
	temp := float32(0.1) // Low temperature for consistent parsing
	model.Temperature = &temp
	return model
}

// Close releases the Gemini client resources.
func (p *Parser) Close() error {
	if p.client != nil {
		return p.client.Close()
	}
	return nil
}

// ExtractChatFromZip reads a WhatsApp export zip file and extracts the _chat.txt content.
func ExtractChatFromZip(zipPath string) (string, error) {
	zipData, err := os.ReadFile(zipPath)
	if err != nil {
		return "", fmt.Errorf("failed to read zip file: %w", err)
	}
	return ExtractChatFromZipBytes(zipData)
}

// ExtractChatFromZipBytes extracts _chat.txt content from zip file bytes.
// This is useful when receiving the zip as an upload ([]byte).
func ExtractChatFromZipBytes(zipData []byte) (string, error) {
	reader, err := zip.NewReader(bytes.NewReader(zipData), int64(len(zipData)))
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidZip, err)
	}

	for _, file := range reader.File {
		if file.Name == chatFileName || strings.HasSuffix(file.Name, chatFileName) {
			rc, err := file.Open()
			if err != nil {
				return "", fmt.Errorf("failed to open %s: %w", chatFileName, err)
			}
			defer rc.Close()

			content, err := io.ReadAll(rc)
			if err != nil {
				return "", fmt.Errorf("failed to read %s: %w", chatFileName, err)
			}

			return string(content), nil
		}
	}

	return "", ErrChatFileNotFound
}

// TrimChatHistory trims a WhatsApp chat export to only include the last N days
// of messages (default 8 days) from the CURRENT system date. This prevents
// token limit issues when parsing long chat histories.
//
// The function iterates from the END of the chat (most efficient for large histories)
// to find the cutoff point, properly handling multiline messages.
func TrimChatHistory(chatContent string) string {
	lines := strings.Split(chatContent, "\n")
	if len(lines) == 0 {
		return chatContent
	}

	// Calculate cutoff date (8 days before TODAY), truncated to midnight for proper comparison
	now := time.Now()
	cutoffDate := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -chatHistoryDays)
	log.Printf("[Parser] Trimming chat: today=%s, cutoff=%s", now.Format("02/01/2006"), cutoffDate.Format("02/01/2006"))

	// Iterate backwards from the end to find where the cutoff starts
	// This is O(recent_messages) instead of O(total_messages)
	// Track the index of the first valid (within range) message we've seen
	firstValidMessageIndex := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if date, ok := parseWhatsAppDate(lines[i]); ok {
			if date.Before(cutoffDate) {
				// Found message BEFORE cutoff - stop here
				break
			}
			// This message is within range - remember it
			firstValidMessageIndex = i
		}
	}

	// No valid messages found: either no dates at all, or all messages too old
	if firstValidMessageIndex == -1 {
		log.Println("[Parser] No messages within cutoff period")
		return ""
	}

	// Join from the first valid message to end
	trimmedLines := lines[firstValidMessageIndex:]
	trimmedContent := strings.Join(trimmedLines, "\n")

	log.Printf("[Parser] Trimmed chat from %d to %d lines", len(lines), len(trimmedLines))
	return trimmedContent
}

// parseWhatsAppDate extracts the date from a WhatsApp message line.
// Returns the parsed date and true if successful, zero time and false otherwise.
func parseWhatsAppDate(line string) (time.Time, bool) {
	matches := whatsappDateRegex.FindStringSubmatch(line)
	if len(matches) < 2 {
		return time.Time{}, false
	}

	// Parse DD/MM/YYYY format
	date, err := time.Parse("02/01/2006", matches[1])
	if err != nil {
		return time.Time{}, false
	}

	return date, true
}

// systemPrompt returns the specialized prompt for WhatsApp chat parsing.
func systemPrompt() string {
	return `You are a WhatsApp football group chat analyzer. Your task is to extract exactly 12 players who are confirmed to attend the upcoming Saturday match.

LANGUAGE: The chat is primarily in HEBREW, but output names in ENGLISH. Transliterate every Hebrew name to its common English spelling (e.g. "פרחי" -> "Farhi", "עומר" -> "Omer", "מתן" -> "Matan", "דין" -> "Din"). The extracted name becomes the player's record name, so it must be clean English. Put the name exactly as shown in the chat (original Hebrew) in "profile_name" whenever it differs from the English "name", so the app can still match existing records.

MOST IMPORTANT - THE RUNNING COUNT SYSTEM:
Players track attendance by posting a running count number. This number represents the TOTAL registered players after their message:
- "עומר: 1" = Omer registers, total is now 1
- "דן: 2" = Dan registers, total is now 2
- "ניב: 3" = Niv registers, total is now 3
- "דין: דוד מגיע 7" = Din brings his friend David, total is now 7 (Din was already counted, David is new)
- "משה 11" = Moshe registers, total is now 11
- "סורי נפצעתי 11" = Someone cancels, count drops back to 11 (was 12)
- "לא יכול 10" = Another cancellation, count drops to 10

The number ALWAYS reflects the new total after that action. When count goes UP = registration. When count goes DOWN = cancellation.

HANDLING FRIENDS/GUESTS - CRITICAL:
When someone brings a friend without specifying a name, create a name in the format "X Friend" (English, bringer first):
- "דין: מביא חבר 7" or "דין: חבר 7" → extract "Din Friend"
- "עומר: +1 8" → extract "Omer Friend"
- "מתן: חבר שלי מגיע 9" → extract "Matan Friend"
- If a friend's name IS given: "דין: יוסי מגיע 7" → extract "Yossi" (the actual name, in English)

HANDLING EDGE CASES & HUMAN ERRORS:
People often forget to write numbers or make mistakes. You must use context to understand intent:
- "אני בפנים" or "נרשם" without a number = registration (infer from message order)
- "סורי לא יכול" without a number = cancellation (identify who sent it)
- Wrong numbers (e.g., someone writes "5" when it should be "6") = use message flow to determine actual count
- Typos and informal language are common - interpret the intent
- If the count seems off, trust the flow of registrations/cancellations over the stated number

ADDITIONAL RULES:
1. Focus ONLY on the most recent registration cycle. Registration resets every Saturday at 20:00.
2. IGNORE completely:
   - System messages ("X added Y to the group", "X changed the group description")
   - General banter, jokes, and off-topic messages
   - Old registration cycles (before the most recent Saturday 20:00)
3. If someone registers and later cancels, they are OUT
4. If someone cancels and later re-registers, they are IN
5. Return EXACTLY 12 attendees - the FINAL confirmed list only
6. Output every name in English (transliterate Hebrew names); keep the original spelling in "profile_name"
7. Use the name/nickname as written in the chat (may be first name or nickname), transliterated

MESSY THREADS - ARGUMENTS, CORRECTIONS, REPLACEMENTS:
Registration threads get messy: people argue about the count, correct each other, cancel and are replaced, or register a friend and later swap who is coming. Rules:
- Only the FINAL state counts. Replay the whole thread in order; a later message overrides an earlier one about the same person/spot.
- "X לא מגיע, Y במקומו" / "Y מחליף את X" = X is OUT, Y is IN (same spot, count unchanged).
- Arguments about who was first / whether the count is right do not register anyone by themselves; the last agreed list wins.
- If someone cancels and a waitlisted person takes the spot, only the replacement is in.
- Example: "עומר 12" ... "סורי לא יכול 11" ... "אני נכנס 12" (from דן) → Omer OUT, Dan IN, total stays 12.
- Example: "פרחי: מביא חבר 10" ... "פרחי: החבר לא יכול, מתן מגיע במקומו" → extract "Matan", not "Farhi Friend".

UNSAVED CONTACTS - PHONE NUMBERS AND PROFILE NAMES:
A sender who is not saved in the uploader's contacts is shown as a phone number, sometimes with a WhatsApp profile name after a tilde, e.g. "+972 50-123-4567" or "~Moshe Levi" or "+972501234567 ~Moshe". For such a sender:
- Put the number exactly as shown in "phone" (keep the +972 / 0 prefix as displayed).
- Put the profile name in "profile_name" WITHOUT the leading ~.
- "name" is the profile name if one is shown, otherwise the phone number as shown.
For a saved contact (a regular name is shown), put that name in "name" and omit "phone" and "profile_name". Never invent a phone number or profile name that is not shown.

OUTPUT: Return a JSON array of exactly 12 objects - the final confirmed attendees, names in English. Each object: {"name": "English Name"} plus "profile_name" with the original name as shown whenever it differs, and "phone" only when shown for an unsaved contact.`
}

// IsRateLimitError checks if the error is a rate limit (429), quota, or 403 error.
func IsRateLimitError(err error) bool {
	if err == nil {
		return false
	}
	errStr := strings.ToLower(err.Error())
	return strings.Contains(errStr, "429") ||
		strings.Contains(errStr, "403") ||
		strings.Contains(errStr, "quota") ||
		strings.Contains(errStr, "rate limit") ||
		strings.Contains(errStr, "resource exhausted")
}

// IsFatalError checks if the error should stop all retries immediately.
func IsFatalError(err error) bool {
	if err == nil {
		return false
	}
	errStr := strings.ToLower(err.Error())
	// Context cancelled/deadline exceeded - no point retrying
	if strings.Contains(errStr, "context canceled") ||
		strings.Contains(errStr, "context deadline exceeded") {
		return true
	}
	// Invalid API key / permission denied - all models will fail
	if strings.Contains(errStr, "api key") ||
		strings.Contains(errStr, "invalid key") ||
		strings.Contains(errStr, "unauthorized") ||
		strings.Contains(errStr, "permission denied") ||
		strings.Contains(errStr, "403 forbidden") {
		return true
	}
	return false
}

// Screenshot is one registration screenshot for Gemini vision parsing.
type Screenshot struct {
	MIMEType string // image/png, image/jpeg, or image/webp
	Data     []byte
}

// screenshotPrompt adapts the chat prompt to screenshot input.
func screenshotPrompt() string {
	return systemPrompt() + `

INPUT FORMAT - SCREENSHOTS:
The input is one or more screenshots of the WhatsApp group, in chronological order. Read the sender name shown above each message bubble (the sender of the registration is who registered, unless the message registers someone else). Hebrew text may render right-to-left; read names exactly as shown, then transliterate them to English in "name" and keep the original in "profile_name". Ignore the phone status bar, timestamps, and any messages unrelated to registration. Apply the same running-count logic across all screenshots together.
In screenshots an unsaved contact's bubble header shows a phone number (e.g. "+972 50-123-4567") and/or a WhatsApp profile name prefixed with ~ (e.g. "~Moshe Levi"). Extract the number into "phone" and the profile name (without the ~) into "profile_name" exactly as shown; do not guess a saved-contact name for them.`
}

// ParseScreenshots extracts 12 attending players from registration
// screenshots via Gemini vision. Images are sent to Gemini only for
// this call; nothing is stored.
func (p *Parser) ParseScreenshots(ctx context.Context, shots []Screenshot) ([]ExtractedEntry, error) {
	return p.parseParts(ctx, buildScreenshotParts(shots))
}

// buildScreenshotParts is the exact Gemini request payload: prompt
// text first, then one image Blob per screenshot, in order.
func buildScreenshotParts(shots []Screenshot) []genai.Part {
	parts := []genai.Part{genai.Text(screenshotPrompt())}
	for _, shot := range shots {
		parts = append(parts, genai.Blob{MIMEType: shot.MIMEType, Data: shot.Data})
	}
	return parts
}

// ParseChat extracts 12 attending players from a WhatsApp chat text content.
// It tries multiple models in order, falling back only on rate limit errors.
func (p *Parser) ParseChat(ctx context.Context, chatContent string) ([]ExtractedEntry, error) {
	// Trim chat history to last 8 days to avoid token limit issues
	trimmedContent := TrimChatHistory(chatContent)
	prompt := fmt.Sprintf("%s\n\nWhatsApp Chat Content:\n%s", systemPrompt(), trimmedContent)
	return p.parseParts(ctx, []genai.Part{genai.Text(prompt)})
}

// parseParts runs the model fallback loop for one prompt (text or
// text+images) and validates the exactly-12 JSON entry array.
func (p *Parser) parseParts(ctx context.Context, parts []genai.Part) ([]ExtractedEntry, error) {

	var lastErr error

	for _, modelName := range modelFallbackOrder {
		log.Printf("[Parser] Trying model: %s", modelName)
		model := p.createModel(modelName)

		resp, err := model.GenerateContent(ctx, parts...)
		if err != nil {
			lastErr = err

			// Fatal errors - stop immediately, no point trying other models
			if IsFatalError(err) {
				log.Printf("[Parser] Fatal error on %s: %v", modelName, err)
				return nil, ErrAIOverloaded
			}

			// Rate limit - try next model
			if IsRateLimitError(err) {
				log.Printf("[Parser] Rate limit/403 on %s: %v, trying next model...", modelName, err)
				continue
			}

			// Other errors - also try next model (might be model-specific issue)
			log.Printf("[Parser] Error on %s: %v, trying next model...", modelName, err)
			continue
		}

		if len(resp.Candidates) == 0 || len(resp.Candidates[0].Content.Parts) == 0 {
			return nil, ErrInvalidResponse
		}

		// Extract text from response
		textPart, ok := resp.Candidates[0].Content.Parts[0].(genai.Text)
		if !ok {
			return nil, ErrInvalidResponse
		}

		// Parse JSON array of entries (tolerate a bare string array
		// from a model that ignored the schema).
		var entries []ExtractedEntry
		if err := json.Unmarshal([]byte(textPart), &entries); err != nil {
			var names []string
			if err2 := json.Unmarshal([]byte(textPart), &names); err2 != nil {
				return nil, fmt.Errorf("failed to parse JSON response: %w", err)
			}
			for _, name := range names {
				entries = append(entries, ExtractedEntry{Name: name})
			}
		}
		for i := range entries {
			entries[i] = normalizeEntry(entries[i])
		}

		if len(entries) != expectedCount {
			return nil, fmt.Errorf("%w: got %d", ErrPlayerCountInvalid, len(entries))
		}

		log.Printf("[Parser] Successfully extracted %d players using model %s", len(entries), modelName)
		return entries, nil
	}

	// All models failed
	log.Printf("[Parser] All models failed, last error: %v", lastErr)
	return nil, ErrAIOverloaded
}

// ParseChatFromZip extracts chat from zip file and parses it.
func (p *Parser) ParseChatFromZip(ctx context.Context, zipPath string) ([]ExtractedEntry, error) {
	chatContent, err := ExtractChatFromZip(zipPath)
	if err != nil {
		return nil, err
	}
	return p.ParseChat(ctx, chatContent)
}

// ParseChatFromZipBytes extracts chat from zip bytes and parses it.
func (p *Parser) ParseChatFromZipBytes(ctx context.Context, zipData []byte) ([]ExtractedEntry, error) {
	chatContent, err := ExtractChatFromZipBytes(zipData)
	if err != nil {
		return nil, err
	}
	return p.ParseChat(ctx, chatContent)
}

// ResolvePlayersFromDB matches extracted names against database players.
// Kept for name-only callers (generate-teams resolve-by-name); matching
// uses the same unique-exact rules as upload resolution.
func ResolvePlayersFromDB(extractedNames []string) (*ParseResult, error) {
	entries := make([]ExtractedEntry, len(extractedNames))
	for i, name := range extractedNames {
		entries[i] = ExtractedEntry{Name: name}
	}
	return ResolveEntriesFromDB(entries)
}

// ResolveEntriesFromDB matches extracted entries against database players.
//
// Auto-select happens ONLY on a unique exact match: full name, nickname
// alias, or phone number (with +972/0 normalization), considering the
// entry's name, profile name, and phone. Partial/first-name matches never
// auto-select, and an exact match shared by two players (two Omers with
// alias "עומר", a guest הדר next to Hadar Hadad's alias הדר) is ambiguous.
// Everything not auto-selected is returned unresolved with candidates
// (exact-multiple first, then partial/first-token matches) for a human
// to pick in the "Who is 'X'?" sheet.
func ResolveEntriesFromDB(entries []ExtractedEntry) (*ParseResult, error) {
	allPlayers, err := getAllPlayers()
	if err != nil {
		return nil, fmt.Errorf("failed to fetch players: %w", err)
	}

	result := &ParseResult{
		Players:          make([]database.Player, 0, len(entries)),
		ExtractedNames:   make([]string, 0, len(entries)),
		ExtractedEntries: make([]ExtractedEntry, 0, len(entries)),
	}

	for i, raw := range entries {
		entry := normalizeEntry(raw)
		result.ExtractedEntries = append(result.ExtractedEntries, entry)
		result.ExtractedNames = append(result.ExtractedNames, entry.displayName())

		exact := exactMatches(entry, allPlayers)
		if len(exact) == 1 {
			result.Players = append(result.Players, exact[0])
			continue
		}

		candidates := candidatesFor(entry, allPlayers, exact)
		result.UnresolvedPlayers = append(result.UnresolvedPlayers, UnresolvedPlayer{
			ExtractedName: entry.displayName(),
			Index:         i,
			Phone:         entry.Phone,
			ProfileName:   entry.ProfileName,
			Candidates:    candidates,
		})
		// Placeholder keeps Players at one entry per extracted entry.
		result.Players = append(result.Players, database.Player{
			ID:                -1,
			Name:              entry.displayName(),
			Phone:             "UNRESOLVED",
			BaseSkillRating:   5.0,
			BaseFitnessRating: 3.0,
		})
	}

	if len(result.UnresolvedPlayers) > 0 {
		log.Printf("Warning: %d players could not be resolved from database", len(result.UnresolvedPlayers))
	}

	return result, nil
}

// getAllPlayers fetches all active (non-archived) players, guests
// included, with each player's last played date for candidate display.
func getAllPlayers() ([]database.Player, error) {
	rows, err := database.DB.Query(`
		SELECT p.id, p.name, COALESCE(p.phone, ''), p.email, p.nickname_aliases,
		       p.base_skill_rating, p.base_fitness_rating, p.is_admin, p.tier, p.is_guest,
		       COALESCE((SELECT MAX(m.match_date) FROM match_players mp
		                 JOIN matches m ON m.id = mp.match_id
		                 WHERE mp.player_id = p.id), '')
		FROM players p WHERE p.archived_at IS NULL
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var players []database.Player
	for rows.Next() {
		var p database.Player
		if err := rows.Scan(&p.ID, &p.Name, &p.Phone, &p.Email, &p.NicknameAliases,
			&p.BaseSkillRating, &p.BaseFitnessRating, &p.IsAdmin, &p.Tier, &p.IsGuest,
			&p.LastPlayed); err != nil {
			return nil, err
		}
		if len(p.LastPlayed) > 10 {
			p.LastPlayed = p.LastPlayed[:10]
		}
		players = append(players, p)
	}

	return players, rows.Err()
}

// playerLabels returns the player's name plus nickname aliases.
func playerLabels(player database.Player) []string {
	labels := []string{player.Name}
	if player.NicknameAliases.Valid && player.NicknameAliases.String != "" {
		var aliases []string
		if err := json.Unmarshal([]byte(player.NicknameAliases.String), &aliases); err == nil {
			labels = append(labels, aliases...)
		}
	}
	return labels
}

// exactMatches returns every player the entry matches exactly: by full
// name or alias (entry name or profile name), or by phone number (entry
// phone, or entry name when the name itself is a number).
func exactMatches(entry ExtractedEntry, players []database.Player) []database.Player {
	names := map[string]bool{}
	for _, n := range []string{entry.Name, entry.ProfileName} {
		if normalized := normalizeString(n); normalized != "" && normalizePhone(n) == "" {
			names[normalized] = true
		}
	}
	phones := map[string]bool{}
	for _, ph := range []string{entry.Phone, entry.Name} {
		if normalized := normalizePhone(ph); normalized != "" {
			phones[normalized] = true
		}
	}

	var matches []database.Player
	for _, player := range players {
		matched := false
		for _, label := range playerLabels(player) {
			if names[normalizeString(label)] {
				matched = true
				break
			}
		}
		if !matched && player.Phone != "" && phones[normalizePhone(player.Phone)] {
			matched = true
		}
		if matched {
			matches = append(matches, player)
		}
	}
	return matches
}

// candidatesFor builds the candidate list for an unresolved entry: the
// exact-multiple matches first (ambiguity), then partial/first-token
// matches, each group ordered by name. "חבר עומר" / "Friend Omer" never
// partial-matches Omer — a friend-of label is its own identity, matched
// only exactly (e.g. against a guest record with that exact name).
func candidatesFor(entry ExtractedEntry, players []database.Player, exact []database.Player) []Candidate {
	seen := make(map[int]bool)
	var candidates []Candidate
	add := func(group []database.Player) {
		sorted := append([]database.Player(nil), group...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
		for _, player := range sorted {
			if seen[player.ID] {
				continue
			}
			seen[player.ID] = true
			candidates = append(candidates, Candidate{
				ID:         player.ID,
				Name:       player.Name,
				IsGuest:    player.IsGuest,
				LastPlayed: player.LastPlayed,
			})
		}
	}
	add(exact)

	queries := []string{}
	for _, q := range []string{entry.Name, entry.ProfileName} {
		if normalized := normalizeString(q); normalized != "" && normalizePhone(q) == "" {
			queries = append(queries, normalized)
		}
	}
	var partial []database.Player
	for _, player := range players {
		if seen[player.ID] {
			continue
		}
		for _, query := range queries {
			if isPartialMatch(query, player) {
				partial = append(partial, player)
				break
			}
		}
	}
	add(partial)

	if candidates == nil {
		candidates = []Candidate{}
	}
	return candidates
}

// isPartialMatch reports whether the normalized query plausibly refers to
// the player without being an exact match: a single-token query equal to
// any token of the player's name/alias (first name "הדר" for הדר חדד,
// last name likewise), or one side being a whole-phrase prefix of the
// other ("דין יוסף הגדול" vs דין יוסף). Friend-of labels never partial-match.
func isPartialMatch(query string, player database.Player) bool {
	if isFriendLabel(query) {
		return false
	}
	queryTokens := strings.Fields(query)
	for _, label := range playerLabels(player) {
		normalized := normalizeString(label)
		if normalized == "" || normalized == query {
			continue
		}
		if strings.HasPrefix(normalized, query+" ") || strings.HasPrefix(query, normalized+" ") {
			return true
		}
		if len(queryTokens) == 1 {
			for _, token := range strings.Fields(normalized) {
				if token == query {
					return true
				}
			}
		}
	}
	return false
}

// isFriendLabel reports whether a normalized label is a "friend of X"
// guest label ("חבר עומר", "Friend Omer", "חבר של עומר", or the current
// English convention "Omer Friend").
func isFriendLabel(normalized string) bool {
	fields := strings.Fields(normalized)
	if len(fields) < 2 {
		return false
	}
	return fields[0] == "חבר" || fields[0] == "friend" ||
		fields[len(fields)-1] == "חבר" || fields[len(fields)-1] == "friend"
}

// normalizePhone converts an Israeli number to canonical local form
// (05XXXXXXXX), accepting +972..., 972..., and 05... with spaces/dashes.
// Returns "" when the input is not a plausible Israeli phone number.
func normalizePhone(raw string) string {
	phone := strings.NewReplacer(" ", "", "-", "", "(", "", ")", "", ".", "").Replace(strings.TrimSpace(raw))
	switch {
	case strings.HasPrefix(phone, "+972"):
		phone = "0" + phone[len("+972"):]
	case strings.HasPrefix(phone, "972") && len(phone) == 12:
		phone = "0" + phone[len("972"):]
	}
	if len(phone) != 10 || phone[0] != '0' {
		return ""
	}
	for _, c := range phone {
		if c < '0' || c > '9' {
			return ""
		}
	}
	return phone
}

// normalizeString prepares a string for comparison: lowercase, trimmed,
// internal whitespace collapsed, leading "~" (profile-name marker) removed.
func normalizeString(s string) string {
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "~"))
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// ParseAndResolve parses chat content and resolves players in one call.
func (p *Parser) ParseAndResolve(ctx context.Context, chatContent string) (*ParseResult, error) {
	entries, err := p.ParseChat(ctx, chatContent)
	if err != nil {
		return nil, err
	}
	return ResolveEntriesFromDB(entries)
}

// ParseScreenshotsAndResolve parses registration screenshots and
// resolves players in one call (same downstream flow as chat export).
func (p *Parser) ParseScreenshotsAndResolve(ctx context.Context, shots []Screenshot) (*ParseResult, error) {
	entries, err := p.ParseScreenshots(ctx, shots)
	if err != nil {
		return nil, err
	}
	return ResolveEntriesFromDB(entries)
}
