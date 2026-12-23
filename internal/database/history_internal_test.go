package database

import (
	"strings"
	"testing"
)

// Regression: production History failed to load because
// COALESCE(p.is_guest, 0) mixes BOOLEAN (Postgres) with integer;
// Postgres rejects it while SQLite accepts it. The query must stay
// portable across both drivers.
func TestHistoryPlayersQueryPostgresSafe(t *testing.T) {
	q := historyPlayersQuery("$1,$2")
	if strings.Contains(q, "COALESCE(p.is_guest") {
		t.Fatalf("history players query must not COALESCE boolean is_guest with integer: %s", q)
	}
	if !strings.Contains(q, "CASE WHEN p.is_guest THEN 1 ELSE 0 END") {
		t.Fatalf("history players query must use portable CASE for is_guest: %s", q)
	}
}
