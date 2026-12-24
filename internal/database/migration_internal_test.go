package database

import (
	"encoding/json"
	"testing"
)

// Migration v6 converts weekly_drafts.guest_names into guest player
// records. Running the apply function twice must be a no-op the second
// time (guest_names already cleared), and NULL/empty guest_names drafts
// are left alone.
func TestMigrateDraftGuestNamesIdempotent(t *testing.T) {
	if err := Init(":memory:"); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer Close()

	// An existing active guest to reuse, a regular, and an archived
	// guest whose name must NOT be reused.
	if _, err := DB.Exec(`INSERT INTO players (id, name, is_guest, tier) VALUES
		(1, 'Regular', 0, 1), (2, 'Guest A', 1, 3), (3, 'Old Guest', 1, 3)`); err != nil {
		t.Fatal(err)
	}
	if _, err := DB.Exec(`UPDATE players SET archived_at = CURRENT_TIMESTAMP WHERE id = 3`); err != nil {
		t.Fatal(err)
	}
	if _, err := DB.Exec(`INSERT INTO weekly_drafts (match_date, player_ids, guest_names) VALUES
		('2027-01-02', '[1, 2]', '["Guest A", "New Guest", "New Guest"]'),
		('2027-01-09', NULL, '["Old Guest"]'),
		('2027-01-16', '[1]', NULL),
		('2027-01-23', '[]', '[]'),
		('2027-01-30', NULL, '')`); err != nil {
		t.Fatal(err)
	}

	apply := func() {
		tx, err := DB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := migrateDraftGuestNames(tx); err != nil {
			tx.Rollback()
			t.Fatalf("migrateDraftGuestNames: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	apply()
	apply() // second run: guest_names cleared, must change nothing

	// Draft 1: existing IDs kept, Guest A reused (already selected),
	// New Guest created once and appended.
	var playerIDsJSON, guestNames string
	err := DB.QueryRow(`SELECT player_ids, guest_names FROM weekly_drafts WHERE match_date = '2027-01-02'`).
		Scan(&playerIDsJSON, &guestNames)
	if err != nil {
		t.Fatal(err)
	}
	var playerIDs []int
	if err := json.Unmarshal([]byte(playerIDsJSON), &playerIDs); err != nil {
		t.Fatal(err)
	}
	if guestNames != "[]" {
		t.Errorf("guest_names = %q, want []", guestNames)
	}
	var newGuestID int
	if err := DB.QueryRow(`SELECT id FROM players WHERE name = 'New Guest' AND is_guest = 1 AND archived_at IS NULL`).
		Scan(&newGuestID); err != nil {
		t.Fatalf("new guest not created: %v", err)
	}
	want := []int{1, 2, newGuestID}
	if len(playerIDs) != len(want) {
		t.Fatalf("player_ids = %v, want %v", playerIDs, want)
	}
	for i := range want {
		if playerIDs[i] != want[i] {
			t.Fatalf("player_ids = %v, want %v", playerIDs, want)
		}
	}

	// Exactly one New Guest and one active Guest A after both runs.
	var count int
	if err := DB.QueryRow(`SELECT COUNT(*) FROM players WHERE name IN ('New Guest', 'Guest A')`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Errorf("guest records = %d, want 2 (no duplicates from second run)", count)
	}

	// New guest shape: tier 3, base skill 5 / fitness 2, no phone.
	var tier int
	var skill, fitness float64
	var phone *string
	if err := DB.QueryRow(`SELECT tier, base_skill_rating, base_fitness_rating, phone FROM players WHERE id = ?`, newGuestID).
		Scan(&tier, &skill, &fitness, &phone); err != nil {
		t.Fatal(err)
	}
	if tier != 3 || skill != 5.0 || fitness != 2.0 || phone != nil {
		t.Errorf("new guest = tier %d skill %v fitness %v phone %v", tier, skill, fitness, phone)
	}

	// Archived guest not reused: a fresh active Old Guest was created
	// and selected in draft 2.
	var activeOld int
	if err := DB.QueryRow(`SELECT COUNT(*) FROM players WHERE name = 'Old Guest' AND archived_at IS NULL`).Scan(&activeOld); err != nil {
		t.Fatal(err)
	}
	if activeOld != 1 {
		t.Errorf("active Old Guest count = %d, want 1", activeOld)
	}
	var draft2IDs string
	if err := DB.QueryRow(`SELECT player_ids FROM weekly_drafts WHERE match_date = '2027-01-09'`).Scan(&draft2IDs); err != nil {
		t.Fatal(err)
	}
	var ids2 []int
	if err := json.Unmarshal([]byte(draft2IDs), &ids2); err != nil || len(ids2) != 1 || ids2[0] == 3 {
		t.Errorf("draft2 player_ids = %s, want one new guest id (not archived 3)", draft2IDs)
	}

	// NULL/empty guest_names drafts untouched.
	var draft3IDs string
	if err := DB.QueryRow(`SELECT player_ids FROM weekly_drafts WHERE match_date = '2027-01-16'`).Scan(&draft3IDs); err != nil {
		t.Fatal(err)
	}
	if draft3IDs != "[1]" {
		t.Errorf("draft3 player_ids = %s, want [1]", draft3IDs)
	}
}
