package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"

	"friends-football/internal/database"
)

// Merge guests (PR12, extended 2026-12-27): the same person can end up
// as two guest records (added under two names, or once from screenshots
// and once by hand) — or as a guest record plus a regular player record
// (added as a regular while the guest record already existed). The
// merged-away record must be a guest; the survivor may be a guest or a
// regular player. A regular is never merged away: it carries the phone,
// sign-in identity, admin flag and tier, all of which the survivor keeps
// untouched.
// An admin merges them from the hidden #/admin/merge page; there is no
// visible link to it anywhere. The endpoint is admin-only server-side
// (requireAdmin) and returns no ratings — ratings secrecy is absolute,
// merging moves rating rows without ever exposing them.
//
// Merge semantics, all in one transaction:
//   - Ratings targeting the merged guest move to the survivor. If the
//     same voter rated both records, the survivor's rating wins and
//     the merged record's is dropped (ratings carry no timestamp, so
//     "latest" is unknowable; the survivor is the chosen identity).
//     Ratings the merged guest somehow cast move the same way, and
//     anything that would become a self-rating is dropped.
//   - Nickname aliases union onto the survivor, plus the merged
//     record's name as an alias, so future screenshots using either
//     name resolve to the survivor. The merged phone moves over when
//     the survivor has none (phone is exact identity).
//   - Match history links move; if both records played the same
//     match, one link stays (the survivor's team; goals coalesce).
//   - Draft selections (weekly_drafts player_ids and saved team name
//     lists) point at the survivor, de-duplicated.
//   - The merged record is then deleted — not archived — so it can
//     never reappear or be restored from the Archived section. All of
//     its data has moved by then; nothing else references it.

// MergeGuestsRequest is the body of POST /api/admin/players/merge.
type MergeGuestsRequest struct {
	SurvivorID int `json:"survivor_id"`
	MergedID   int `json:"merged_id"`
}

// MergeGuestsResponse confirms the merge. No ratings, ever.
type MergeGuestsResponse struct {
	SurvivorID   int    `json:"survivor_id"`
	SurvivorName string `json:"survivor_name"`
	MergedID     int    `json:"merged_id"`
	MergedName   string `json:"merged_name"`
}

type mergePlayer struct {
	id         int
	name       string
	phone      sql.NullString
	aliases    sql.NullString
	isGuest    bool
	archivedAt sql.NullTime
}

func loadMergePlayer(tx *sql.Tx, id int) (*mergePlayer, error) {
	p := &mergePlayer{id: id}
	query := fmt.Sprintf(`SELECT name, phone, nickname_aliases, is_guest, archived_at
		FROM players WHERE id = %s`, database.Placeholder(1))
	err := tx.QueryRow(query, id).Scan(&p.name, &p.phone, &p.aliases, &p.isGuest, &p.archivedAt)
	if err != nil {
		return nil, err
	}
	return p, nil
}

func parseAliases(raw sql.NullString) []string {
	if !raw.Valid || strings.TrimSpace(raw.String) == "" {
		return nil
	}
	var aliases []string
	if err := json.Unmarshal([]byte(raw.String), &aliases); err != nil {
		return nil
	}
	return aliases
}

// handleMergeGuests merges a guest record into a guest or regular
// survivor record (admin only).
//
//	POST /api/admin/players/merge
//	Body: {"survivor_id": 21, "merged_id": 34}
func (s *Server) handleMergeGuests(w http.ResponseWriter, r *http.Request) {
	adminID, _ := getSessionPlayerID(r)

	var req MergeGuestsRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.SurvivorID <= 0 || req.MergedID <= 0 {
		writeError(w, http.StatusBadRequest, "survivor_id and merged_id are required")
		return
	}
	if req.SurvivorID == req.MergedID {
		writeError(w, http.StatusBadRequest, "a record cannot be merged into itself")
		return
	}

	tx, err := database.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to merge guests")
		return
	}
	defer tx.Rollback()

	survivor, err := loadMergePlayer(tx, req.SurvivorID)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "survivor player not found")
		return
	}
	if err != nil {
		log.Printf("[Merge] load survivor failed: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to merge guests")
		return
	}
	merged, err := loadMergePlayer(tx, req.MergedID)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "guest to merge not found")
		return
	}
	if err != nil {
		log.Printf("[Merge] load merged failed: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to merge guests")
		return
	}
	if !merged.isGuest {
		writeError(w, http.StatusBadRequest, "only a guest record can be merged away; a regular player stays")
		return
	}
	if survivor.archivedAt.Valid || merged.archivedAt.Valid {
		writeError(w, http.StatusBadRequest, "archived records cannot be merged")
		return
	}

	if err := mergeGuestRecords(tx, survivor, merged); err != nil {
		log.Printf("[Merge] merging %d into %d failed: %v", merged.id, survivor.id, err)
		writeError(w, http.StatusInternalServerError, "failed to merge guests")
		return
	}
	if err := tx.Commit(); err != nil {
		log.Printf("[Merge] commit failed: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to merge guests")
		return
	}

	log.Printf("[Merge] %s merged guest %s (id=%d) into %s (id=%d)",
		getPlayerName(adminID), merged.name, merged.id, survivor.name, survivor.id)
	writeJSON(w, http.StatusOK, MergeGuestsResponse{
		SurvivorID:   survivor.id,
		SurvivorName: survivor.name,
		MergedID:     merged.id,
		MergedName:   merged.name,
	})
}

func mergeGuestRecords(tx *sql.Tx, survivor, merged *mergePlayer) error {
	ph := database.Placeholder
	exec := func(query string, args ...interface{}) error {
		_, err := tx.Exec(query, args...)
		return err
	}

	// --- Ratings targeting the merged guest -> survivor.
	// Same voter rated both: survivor's rating wins.
	if err := exec(fmt.Sprintf(`DELETE FROM anonymous_ratings
		WHERE target_id = %s
		  AND voter_id IN (SELECT voter_id FROM anonymous_ratings WHERE target_id = %s)`,
		ph(1), ph(2)), merged.id, survivor.id); err != nil {
		return err
	}
	// Would become a self-rating.
	if err := exec(fmt.Sprintf(`DELETE FROM anonymous_ratings
		WHERE target_id = %s AND voter_id = %s`, ph(1), ph(2)),
		merged.id, survivor.id); err != nil {
		return err
	}
	if err := exec(fmt.Sprintf(`UPDATE anonymous_ratings SET target_id = %s
		WHERE target_id = %s`, ph(1), ph(2)), survivor.id, merged.id); err != nil {
		return err
	}
	// --- Ratings cast by the merged guest (guests cannot sign in, so
	// normally none; move them the same way for completeness).
	if err := exec(fmt.Sprintf(`DELETE FROM anonymous_ratings
		WHERE voter_id = %s AND target_id = %s`, ph(1), ph(2)),
		merged.id, survivor.id); err != nil {
		return err
	}
	if err := exec(fmt.Sprintf(`DELETE FROM anonymous_ratings
		WHERE voter_id = %s
		  AND target_id IN (SELECT target_id FROM anonymous_ratings WHERE voter_id = %s)`,
		ph(1), ph(2)), merged.id, survivor.id); err != nil {
		return err
	}
	if err := exec(fmt.Sprintf(`UPDATE anonymous_ratings SET voter_id = %s
		WHERE voter_id = %s`, ph(1), ph(2)), survivor.id, merged.id); err != nil {
		return err
	}

	// --- Match history links. Both in the same match: keep the
	// survivor's link (and team), coalescing goals.
	if err := exec(fmt.Sprintf(`UPDATE match_players
		SET goals = (SELECT mp2.goals FROM match_players mp2
			WHERE mp2.match_id = match_players.match_id AND mp2.player_id = %s)
		WHERE player_id = %s AND goals IS NULL
		  AND EXISTS (SELECT 1 FROM match_players mp2
			WHERE mp2.match_id = match_players.match_id AND mp2.player_id = %s
			  AND mp2.goals IS NOT NULL)`, ph(1), ph(2), ph(3)),
		merged.id, survivor.id, merged.id); err != nil {
		return err
	}
	if err := exec(fmt.Sprintf(`DELETE FROM match_players
		WHERE player_id = %s
		  AND match_id IN (SELECT match_id FROM match_players WHERE player_id = %s)`,
		ph(1), ph(2)), merged.id, survivor.id); err != nil {
		return err
	}
	if err := exec(fmt.Sprintf(`UPDATE match_players SET player_id = %s
		WHERE player_id = %s`, ph(1), ph(2)), survivor.id, merged.id); err != nil {
		return err
	}

	// --- Draft selections and saved team name lists.
	if err := mergeDraftReferences(tx, survivor, merged); err != nil {
		return err
	}

	// --- Creator/editor references (guests should not have any, but
	// the foreign keys must not block deleting the merged record).
	for _, stmt := range []string{
		`UPDATE weekly_drafts SET created_by = %s WHERE created_by = %s`,
		`UPDATE matches SET created_by = %s WHERE created_by = %s`,
		`UPDATE matches SET score_updated_by = %s WHERE score_updated_by = %s`,
	} {
		if err := exec(fmt.Sprintf(stmt, ph(1), ph(2)), survivor.id, merged.id); err != nil {
			return err
		}
	}

	// --- Aliases union (+ merged name) and phone onto the survivor.
	seen := map[string]bool{strings.ToLower(strings.TrimSpace(survivor.name)): true}
	var aliases []string
	for _, alias := range append(parseAliases(survivor.aliases),
		append(parseAliases(merged.aliases), merged.name)...) {
		alias = strings.TrimSpace(alias)
		key := strings.ToLower(alias)
		if alias == "" || seen[key] {
			continue
		}
		seen[key] = true
		aliases = append(aliases, alias)
	}
	aliasesJSON, err := json.Marshal(aliases)
	if err != nil {
		return err
	}
	if aliases == nil {
		aliasesJSON = []byte("[]")
	}
	phone := survivor.phone
	if (!phone.Valid || phone.String == "") && merged.phone.Valid && merged.phone.String != "" {
		// Free the unique phone on the merged record first.
		if err := exec(fmt.Sprintf(`UPDATE players SET phone = NULL WHERE id = %s`, ph(1)),
			merged.id); err != nil {
			return err
		}
		phone = merged.phone
	}
	if err := exec(fmt.Sprintf(`UPDATE players SET nickname_aliases = %s, phone = %s
		WHERE id = %s`, ph(1), ph(2), ph(3)),
		string(aliasesJSON), phone, survivor.id); err != nil {
		return err
	}

	// --- Survivor base ratings follow the merged anonymous ratings.
	var avgSkill, avgFitness sql.NullFloat64
	avgQuery := fmt.Sprintf(`SELECT AVG(skill_rating), AVG(fitness_rating)
		FROM anonymous_ratings WHERE target_id = %s`, ph(1))
	if err := tx.QueryRow(avgQuery, survivor.id).Scan(&avgSkill, &avgFitness); err != nil {
		return err
	}
	if avgSkill.Valid && avgFitness.Valid {
		if err := exec(fmt.Sprintf(`UPDATE players
			SET base_skill_rating = %s, base_fitness_rating = %s WHERE id = %s`,
			ph(1), ph(2), ph(3)), avgSkill.Float64, avgFitness.Float64, survivor.id); err != nil {
			return err
		}
	}

	// --- The merged record itself: deleted, never to reappear.
	return exec(fmt.Sprintf(`DELETE FROM players WHERE id = %s`, ph(1)), merged.id)
}

// mergeDraftReferences rewrites weekly_drafts player_ids (merged ->
// survivor, de-duplicated) and the saved blue/white team name lists
// (merged name -> survivor name, de-duplicated within a team).
func mergeDraftReferences(tx *sql.Tx, survivor, merged *mergePlayer) error {
	rows, err := tx.Query(`SELECT id, CAST(player_ids AS TEXT),
		CAST(blue_team AS TEXT), CAST(white_team AS TEXT) FROM weekly_drafts`)
	if err != nil {
		return err
	}
	type draftRow struct {
		id                     int
		playerIDs, blue, white sql.NullString
	}
	var drafts []draftRow
	for rows.Next() {
		var d draftRow
		if err := rows.Scan(&d.id, &d.playerIDs, &d.blue, &d.white); err != nil {
			rows.Close()
			return err
		}
		drafts = append(drafts, d)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	ph := database.Placeholder
	for _, d := range drafts {
		changed := false
		playerIDs := d.playerIDs
		if d.playerIDs.Valid && strings.TrimSpace(d.playerIDs.String) != "" {
			var ids []int
			if err := json.Unmarshal([]byte(d.playerIDs.String), &ids); err == nil {
				seen := map[int]bool{}
				next := make([]int, 0, len(ids))
				for _, id := range ids {
					if id == merged.id {
						id = survivor.id
						changed = true
					}
					if seen[id] {
						changed = true
						continue
					}
					seen[id] = true
					next = append(next, id)
				}
				if changed {
					encoded, err := json.Marshal(next)
					if err != nil {
						return err
					}
					playerIDs = sql.NullString{String: string(encoded), Valid: true}
				}
			}
		}
		rewriteTeam := func(raw sql.NullString) (sql.NullString, bool) {
			if !raw.Valid || strings.TrimSpace(raw.String) == "" {
				return raw, false
			}
			var names []string
			if err := json.Unmarshal([]byte(raw.String), &names); err != nil {
				return raw, false
			}
			seen := map[string]bool{}
			next := make([]string, 0, len(names))
			teamChanged := false
			for _, name := range names {
				if name == merged.name {
					name = survivor.name
					teamChanged = true
				}
				if seen[name] {
					teamChanged = true
					continue
				}
				seen[name] = true
				next = append(next, name)
			}
			if !teamChanged {
				return raw, false
			}
			encoded, err := json.Marshal(next)
			if err != nil {
				return raw, false
			}
			return sql.NullString{String: string(encoded), Valid: true}, true
		}
		blue, blueChanged := rewriteTeam(d.blue)
		white, whiteChanged := rewriteTeam(d.white)
		if !changed && !blueChanged && !whiteChanged {
			continue
		}
		query := fmt.Sprintf(`UPDATE weekly_drafts
			SET player_ids = %s, blue_team = %s, white_team = %s WHERE id = %s`,
			ph(1), ph(2), ph(3), ph(4))
		if _, err := tx.Exec(query, playerIDs, blue, white, d.id); err != nil {
			return err
		}
	}
	return nil
}
