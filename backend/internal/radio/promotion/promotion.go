// Package promotion evaluates the open round at the sample cutoff and locks the
// winning entry as the next planned slot.
package promotion

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/eligibility"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

const (
	CutoffLeadSamples = 15 * 44100
	VoteHalfLife      = 10 * time.Minute
)

var (
	ErrNoCurrent  = errors.New("promotion: no playing slot")
	ErrNoRound    = errors.New("promotion: no open round")
	ErrNoEligible = errors.New("promotion: no eligible entries")
)

// Result describes the locked next slot and frozen decision.
type Result struct {
	RoundID        string
	CurrentSlotID  string
	PlannedSlotID  string
	WinnerEntryID  string
	WinnerTrackID  string
	WinnerRevision int64
	VoteCount      int64
	Weight         float64
	TieBreak       string
	FrozenOrder    []string
	ReasonJSON     string
	Events         []store.Event
}

type roundRow struct {
	ID           string
	CutoffAtMS   int64
	CutoffSample int64
	DetailsJSON  string
}

type slotRow struct {
	ID            string
	EntryID       sql.NullString
	TrackID       string
	StartSample   int64
	EndSample     int64
	StartAtMS     int64
	State         string
	MediaRevision sql.NullString
	DecisionJSON  string
	Title         string
	AlbumName     sql.NullString
	ArtistsJSON   string
	GenresJSON    string
	RuntimeMS     int64
}

type entryData struct {
	ID            string
	TrackID       string
	Rank          int
	Score         float64
	Revision      int64
	ReasonJSON    string
	Title         string
	AlbumName     sql.NullString
	ArtistsJSON   string
	GenresJSON    string
	RuntimeMS     int64
	MediaRevision string
	Active        bool
	Suppressed    bool
	Eligible      bool
	Votes         int64
	Weight        float64
	OldestVoteMS  int64
}

type voteAggregate struct {
	count  int64
	weight float64
	oldest int64
}

// Promote selects a winner and locks it as the next planned slot.
func Promote(ctx context.Context, st *store.Store, epoch string, nowMS int64) (*Result, error) {
	var result Result
	err := st.WithTx(ctx, func(tx *sql.Tx) error {
		current, round, err := loadCurrent(ctx, tx, epoch)
		if err != nil {
			return err
		}
		entries, err := loadEntries(ctx, tx, round.ID, current, epoch, nowMS)
		if err != nil {
			return err
		}
		if nowMS < round.CutoffAtMS {
			round.CutoffAtMS = nowMS
		}
		aggregates, err := loadVotes(ctx, tx, round.ID, round.CutoffAtMS)
		if err != nil {
			return err
		}
		for i := range entries {
			agg := aggregates[entries[i].ID]
			entries[i].Votes = agg.count
			entries[i].Weight = agg.weight
			entries[i].OldestVoteMS = agg.oldest
		}
		eligible := make([]entryData, 0, len(entries))
		for _, entry := range entries {
			if entry.Eligible {
				eligible = append(eligible, entry)
			}
		}
		if len(eligible) == 0 {
			return ErrNoEligible
		}
		sort.SliceStable(eligible, func(i, j int) bool {
			if eligible[i].Votes != eligible[j].Votes {
				return eligible[i].Votes > eligible[j].Votes
			}
			if eligible[i].Votes == 0 {
				return eligible[i].Rank < eligible[j].Rank
			}
			if eligible[i].OldestVoteMS != eligible[j].OldestVoteMS {
				return eligible[i].OldestVoteMS < eligible[j].OldestVoteMS
			}
			if eligible[i].Score != eligible[j].Score {
				return eligible[i].Score > eligible[j].Score
			}
			if eligible[i].Rank != eligible[j].Rank {
				return eligible[i].Rank < eligible[j].Rank
			}
			return eligible[i].TrackID < eligible[j].TrackID
		})
		winner := eligible[0]
		tieBreak := determineTieBreak(eligible)

		planned, err := existingPlanned(ctx, tx, epoch)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		startSample := current.EndSample
		startAtMS := nowMS
		if err == nil {
			startSample = planned.StartSample
			startAtMS = planned.StartAtMS
		}
		durationSamples := winner.RuntimeMS * 44100 / 1000
		if durationSamples <= 0 {
			return ErrNoEligible
		}
		endSample := startSample + durationSamples
		if err := tx.QueryRowContext(ctx,
			"UPDATE entries SET revision = revision + 1 WHERE id = ? RETURNING revision", winner.ID).
			Scan(&winner.Revision); err != nil {
			return fmt.Errorf("promotion: increment winner revision: %w", err)
		}
		for i := range entries {
			if entries[i].ID == winner.ID {
				entries[i].Revision = winner.Revision
			}
		}
		frozenOrder := make([]string, 0, len(eligible))
		for _, entry := range eligible {
			frozenOrder = append(frozenOrder, entry.ID)
		}
		reasonBody, _ := json.Marshal(map[string]any{
			"reason":       "Promoted at cutoff",
			"winnerReason": winnerReason(winner, tieBreak),
			"voteCount":    winner.Votes,
			"weight":       winner.Weight,
			"tieBreak":     tieBreak,
			"frozenOrder":  frozenOrder,
		})
		if err == nil {
			if _, err := tx.ExecContext(ctx, `
				UPDATE slots
				SET entry_id = ?, track_id = ?, media_revision = ?, end_sample = ?, decision_json = ?
				WHERE id = ? AND state = 'planned'`,
				winner.ID, winner.TrackID, nullString(winner.MediaRevision), endSample, string(reasonBody), planned.ID); err != nil {
				return fmt.Errorf("promotion: lock planned slot: %w", err)
			}
			result.PlannedSlotID = planned.ID
		} else {
			slotID := randomID("slt")
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO slots(
					id, epoch, start_sample, end_sample, start_at_ms, track_id,
					entry_id, media_revision, state, decision_json
				) VALUES(?, ?, ?, ?, ?, ?, ?, ?, 'planned', ?)`,
				slotID, epoch, startSample, endSample, startAtMS, winner.TrackID,
				winner.ID, nullString(winner.MediaRevision), string(reasonBody)); err != nil {
				return fmt.Errorf("promotion: insert planned slot: %w", err)
			}
			result.PlannedSlotID = slotID
		}

		details := mergePromotionDetails(round.DetailsJSON, map[string]any{
			"winner":       winner.ID,
			"winnerTrack":  winner.TrackID,
			"voteCount":    winner.Votes,
			"weight":       winner.Weight,
			"tieBreak":     tieBreak,
			"frozenOrder":  frozenOrder,
			"plannedSlot":  result.PlannedSlotID,
			"cutoffSample": round.CutoffSample,
			"cutoffAtMs":   round.CutoffAtMS,
		})
		if _, err := tx.ExecContext(ctx,
			"UPDATE rounds SET details_json = ?, cutoff_at_ms = ? WHERE id = ?",
			details, round.CutoffAtMS, round.ID); err != nil {
			return fmt.Errorf("promotion: record round decision: %w", err)
		}

		result = Result{
			RoundID:        round.ID,
			CurrentSlotID:  current.ID,
			PlannedSlotID:  result.PlannedSlotID,
			WinnerEntryID:  winner.ID,
			WinnerTrackID:  winner.TrackID,
			WinnerRevision: winner.Revision,
			VoteCount:      winner.Votes,
			Weight:         winner.Weight,
			TieBreak:       tieBreak,
			FrozenOrder:    frozenOrder,
			ReasonJSON:     string(reasonBody),
		}

		voteData, _ := json.Marshal(map[string]any{
			"entryId": winner.ID, "voteCount": winner.Votes, "revision": winner.Revision,
		})
		voteEvent, err := st.InsertEventTx(ctx, tx, epoch, "vote.changed", voteData, nowMS)
		if err != nil {
			return err
		}
		queueData, err := buildQueueEvent(ctx, tx, round, entries, winner.ID, nowMS)
		if err != nil {
			return err
		}
		queueEvent, err := st.InsertEventTx(ctx, tx, epoch, "queue.changed", queueData, nowMS)
		if err != nil {
			return err
		}
		programData, err := buildProgramEvent(current, winner, result.PlannedSlotID, startSample, endSample, startAtMS)
		if err != nil {
			return err
		}
		programEvent, err := st.InsertEventTx(ctx, tx, epoch, "program.changed", programData, nowMS)
		if err != nil {
			return err
		}
		result.Events = []store.Event{voteEvent, queueEvent, programEvent}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func loadCurrent(ctx context.Context, tx *sql.Tx, epoch string) (slotRow, roundRow, error) {
	var current slotRow
	err := tx.QueryRowContext(ctx, `
		SELECT s.id, s.entry_id, s.track_id, s.start_sample, s.end_sample, s.start_at_ms,
		       s.state, s.media_revision, s.decision_json,
		       t.title, t.album_name, t.artists_json, t.genres_json, t.runtime_ms
		FROM slots s
		JOIN tracks t ON t.id = s.track_id
		WHERE s.epoch = ? AND s.state = 'playing'
		LIMIT 1`, epoch).Scan(
		&current.ID, &current.EntryID, &current.TrackID, &current.StartSample, &current.EndSample,
		&current.StartAtMS, &current.State, &current.MediaRevision, &current.DecisionJSON,
		&current.Title, &current.AlbumName, &current.ArtistsJSON, &current.GenresJSON,
		&current.RuntimeMS,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return slotRow{}, roundRow{}, ErrNoCurrent
	}
	if err != nil {
		return slotRow{}, roundRow{}, fmt.Errorf("promotion: current slot: %w", err)
	}
	var round roundRow
	err = tx.QueryRowContext(ctx, `
		SELECT id, cutoff_at_ms, cutoff_sample, details_json
		FROM rounds WHERE epoch = ? AND closed_at_ms IS NULL
		ORDER BY opened_at_ms DESC LIMIT 1`, epoch).
		Scan(&round.ID, &round.CutoffAtMS, &round.CutoffSample, &round.DetailsJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return slotRow{}, roundRow{}, ErrNoRound
	}
	if err != nil {
		return slotRow{}, roundRow{}, fmt.Errorf("promotion: open round: %w", err)
	}
	return current, round, nil
}

func loadEntries(ctx context.Context, tx *sql.Tx, roundID string, current slotRow, epoch string, _ int64) ([]entryData, error) {
	used := make(map[string]bool)
	usedRows, err := tx.QueryContext(ctx, `
		SELECT entry_id FROM slots
		WHERE epoch = ? AND entry_id IS NOT NULL AND state IN ('playing','ended')`, epoch)
	if err != nil {
		return nil, fmt.Errorf("promotion: load used entries: %w", err)
	}
	for usedRows.Next() {
		var entryID string
		if err := usedRows.Scan(&entryID); err != nil {
			usedRows.Close()
			return nil, fmt.Errorf("promotion: scan used entry: %w", err)
		}
		used[entryID] = true
	}
	if err := usedRows.Err(); err != nil {
		usedRows.Close()
		return nil, fmt.Errorf("promotion: load used entries: %w", err)
	}
	usedRows.Close()

	rows, err := tx.QueryContext(ctx, `
		SELECT e.id, e.track_id, e.rank, e.score, e.revision, e.reason_json,
		       t.title, t.album_name, t.artists_json, t.genres_json, t.runtime_ms,
		       t.media_revision, t.catalog_active, t.suppressed_at_ms
		FROM entries e JOIN tracks t ON t.id = e.track_id
		WHERE e.round_id = ? AND e.invalidated_at_ms IS NULL
		ORDER BY e.rank ASC`, roundID)
	if err != nil {
		return nil, fmt.Errorf("promotion: load entries: %w", err)
	}
	defer rows.Close()
	out := make([]entryData, 0)
	for rows.Next() {
		var entry entryData
		var active int
		var suppressed sql.NullInt64
		if err := rows.Scan(
			&entry.ID, &entry.TrackID, &entry.Rank, &entry.Score, &entry.Revision, &entry.ReasonJSON,
			&entry.Title, &entry.AlbumName, &entry.ArtistsJSON, &entry.GenresJSON, &entry.RuntimeMS,
			&entry.MediaRevision, &active, &suppressed,
		); err != nil {
			return nil, fmt.Errorf("promotion: scan entry: %w", err)
		}
		entry.Active = active == 1
		entry.Suppressed = suppressed.Valid
		entry.Eligible = entry.Active && !entry.Suppressed && eligibility.Playable(entry.RuntimeMS) &&
			entry.MediaRevision != "" && !used[entry.ID] && entry.ID != current.EntryID.String
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("promotion: load entries: %w", err)
	}
	return out, nil
}

func loadVotes(ctx context.Context, tx *sql.Tx, roundID string, decisionAtMS int64) (map[string]voteAggregate, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT v.entry_id, v.first_cast_ms
		FROM votes v JOIN entries e ON e.id = v.entry_id
		WHERE e.round_id = ? AND v.invalidated_at_ms IS NULL
		  AND v.withdrawn_at_ms IS NULL AND v.expires_at_ms > ?`, roundID, decisionAtMS)
	if err != nil {
		return nil, fmt.Errorf("promotion: load votes: %w", err)
	}
	defer rows.Close()
	out := make(map[string]voteAggregate)
	for rows.Next() {
		var entryID string
		var firstCast int64
		if err := rows.Scan(&entryID, &firstCast); err != nil {
			return nil, fmt.Errorf("promotion: scan vote: %w", err)
		}
		agg := out[entryID]
		if agg.count == 0 || firstCast < agg.oldest {
			agg.oldest = firstCast
		}
		agg.count++
		age := decisionAtMS - firstCast
		if age < 0 {
			age = 0
		}
		agg.weight += math.Exp2(-float64(age) / float64(VoteHalfLife.Milliseconds()))
		out[entryID] = agg
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("promotion: load votes: %w", err)
	}
	return out, nil
}

func determineTieBreak(entries []entryData) string {
	if len(entries) < 2 {
		if entries[0].Votes == 0 {
			return "no_votes_rank"
		}
		return "votes"
	}
	first, second := entries[0], entries[1]
	switch {
	case first.Votes != second.Votes:
		return "votes"
	case first.Votes == 0:
		return "no_votes_rank"
	case first.OldestVoteMS != second.OldestVoteMS:
		return "oldest_vote"
	case first.Score != second.Score:
		return "score"
	case first.Rank != second.Rank:
		return "rank"
	default:
		return "track_id"
	}
}

func winnerReason(entry entryData, tieBreak string) string {
	if entry.Votes == 0 {
		return "Scheduler rank"
	}
	return fmt.Sprintf("%d vote(s); %s", entry.Votes, tieBreak)
}

func existingPlanned(ctx context.Context, tx *sql.Tx, epoch string) (slotRow, error) {
	var slot slotRow
	err := tx.QueryRowContext(ctx, `
		SELECT id, start_sample, end_sample, start_at_ms
		FROM slots WHERE epoch = ? AND state = 'planned'
		ORDER BY start_at_ms ASC LIMIT 1`, epoch).Scan(&slot.ID, &slot.StartSample, &slot.EndSample, &slot.StartAtMS)
	return slot, err
}

func mergePromotionDetails(raw string, promotion map[string]any) string {
	details := make(map[string]any)
	_ = json.Unmarshal([]byte(raw), &details)
	details["promotion"] = promotion
	body, _ := json.Marshal(details)
	return string(body)
}

func nullString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func randomID(prefix string) string {
	return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
}

type queueTrackWire struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Artist     string   `json:"artist"`
	Artists    []string `json:"artists,omitempty"`
	Album      *string  `json:"album"`
	DurationMs int64    `json:"durationMs"`
	Genres     []string `json:"genres,omitempty"`
}

type queueEntryWire struct {
	ID        string         `json:"id"`
	TrackID   string         `json:"trackId"`
	Track     queueTrackWire `json:"track"`
	Rank      int            `json:"rank"`
	Score     float64        `json:"score"`
	Reason    *string        `json:"reason"`
	VoteCount int64          `json:"voteCount"`
	VotedByMe bool           `json:"votedByMe"`
	Locked    bool           `json:"locked"`
	Revision  int64          `json:"revision"`
}

type queueRoundWire struct {
	ID               string           `json:"id"`
	CutoffAtMs       int64            `json:"cutoffAtMs"`
	CutoffSample     int64            `json:"cutoffSample"`
	Entries          []queueEntryWire `json:"entries"`
	AlgorithmVersion int64            `json:"algorithmVersion"`
	LockedEntryID    string           `json:"lockedEntryId,omitempty"`
}

type programSlotWire struct {
	ID          string         `json:"id"`
	TrackID     string         `json:"trackId"`
	Track       queueTrackWire `json:"track"`
	State       string         `json:"state"`
	StartSample int64          `json:"startSample"`
	EndSample   int64          `json:"endSample"`
	StartAtMs   int64          `json:"startAtMs"`
	EndAtMs     int64          `json:"endAtMs"`
	EntryID     *string        `json:"entryId"`
	Decision    *string        `json:"decision"`
}

func buildQueueEvent(ctx context.Context, tx *sql.Tx, round roundRow, entries []entryData, winnerID string, nowMS int64) ([]byte, error) {
	var algorithm int64
	if err := tx.QueryRowContext(ctx, "SELECT algorithm_version FROM rounds WHERE id = ?", round.ID).Scan(&algorithm); err != nil {
		return nil, fmt.Errorf("promotion: queue algorithm version: %w", err)
	}
	wire := queueRoundWire{
		ID:               round.ID,
		CutoffAtMs:       round.CutoffAtMS,
		CutoffSample:     round.CutoffSample,
		Entries:          make([]queueEntryWire, 0, len(entries)),
		AlgorithmVersion: algorithm,
		LockedEntryID:    winnerID,
	}
	for _, entry := range entries {
		wire.Entries = append(wire.Entries, queueEntryWire{
			ID:        entry.ID,
			TrackID:   entry.TrackID,
			Track:     makeQueueTrack(entry),
			Rank:      entry.Rank,
			Score:     entry.Score,
			Reason:    reasonFromJSON(entry.ReasonJSON),
			VoteCount: entry.Votes,
			VotedByMe: false,
			Locked:    entry.ID == winnerID,
			Revision:  entry.Revision,
		})
	}
	body, err := json.Marshal(map[string]any{"round": wire})
	if err != nil {
		return nil, fmt.Errorf("promotion: encode queue event: %w", err)
	}
	return body, nil
}

func buildProgramEvent(current slotRow, winner entryData, plannedSlotID string, startSample, endSample, startAtMS int64) ([]byte, error) {
	durationMS := (current.EndSample - current.StartSample) * 1000 / 44100
	var currentEntryID *string
	if current.EntryID.Valid {
		value := current.EntryID.String
		currentEntryID = &value
	}
	currentWire := programSlotWire{
		ID:          current.ID,
		TrackID:     current.TrackID,
		Track:       makeQueueTrackFromSlot(current),
		State:       "playing",
		StartSample: current.StartSample,
		EndSample:   current.EndSample,
		StartAtMs:   current.StartAtMS,
		EndAtMs:     current.StartAtMS + durationMS,
		EntryID:     currentEntryID,
		Decision:    reasonFromJSON(current.DecisionJSON),
	}
	entryID := winner.ID
	nextWire := programSlotWire{
		ID:          plannedSlotID,
		TrackID:     winner.TrackID,
		Track:       makeQueueTrack(winner),
		State:       "planned",
		StartSample: startSample,
		EndSample:   endSample,
		StartAtMs:   startAtMS,
		EndAtMs:     startAtMS + (endSample-startSample)*1000/44100,
		EntryID:     &entryID,
	}
	var onAir *programSlotWire
	if current.ID != "" {
		onAir = &currentWire
	}
	body, err := json.Marshal(map[string]any{"current": onAir, "next": nextWire})
	if err != nil {
		return nil, fmt.Errorf("promotion: encode program event: %w", err)
	}
	return body, nil
}

func makeQueueTrack(entry entryData) queueTrackWire {
	artists := parseStrings(entry.ArtistsJSON)
	genres := parseStrings(entry.GenresJSON)
	artist := ""
	if len(artists) > 0 {
		artist = artists[0]
	}
	var album *string
	if entry.AlbumName.Valid && entry.AlbumName.String != "" {
		value := entry.AlbumName.String
		album = &value
	}
	return queueTrackWire{
		ID: entry.TrackID, Title: entry.Title, Artist: artist, Artists: artists,
		Album: album, DurationMs: entry.RuntimeMS, Genres: genres,
	}
}

func makeQueueTrackFromSlot(slot slotRow) queueTrackWire {
	artists := parseStrings(slot.ArtistsJSON)
	genres := parseStrings(slot.GenresJSON)
	artist := ""
	if len(artists) > 0 {
		artist = artists[0]
	}
	var album *string
	if slot.AlbumName.Valid && slot.AlbumName.String != "" {
		value := slot.AlbumName.String
		album = &value
	}
	return queueTrackWire{
		ID: slot.TrackID, Title: slot.Title, Artist: artist, Artists: artists,
		Album: album, DurationMs: slot.RuntimeMS, Genres: genres,
	}
}

func parseStrings(raw string) []string {
	var values []string
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil
	}
	return values
}

func reasonFromJSON(raw string) *string {
	var object struct {
		Reason string `json:"reason"`
		Label  string `json:"label"`
	}
	if err := json.Unmarshal([]byte(raw), &object); err == nil {
		for _, value := range []string{object.Reason, object.Label} {
			if value != "" {
				return &value
			}
		}
	}
	var text string
	if err := json.Unmarshal([]byte(raw), &text); err == nil && text != "" {
		return &text
	}
	return nil
}

// Fallback replaces an invalid locked winner with the next eligible entry in
// the frozen order. It never considers late votes.
func Fallback(ctx context.Context, st *store.Store, epoch, plannedSlotID string, nowMS int64) (*Result, error) {
	var result Result
	err := st.WithTx(ctx, func(tx *sql.Tx) error {
		var slot slotRow
		var roundID, currentEntryID string
		err := tx.QueryRowContext(ctx, `
			SELECT s.id, s.start_sample, s.start_at_ms, s.entry_id, e.round_id
			FROM slots s JOIN entries e ON e.id = s.entry_id
			WHERE s.id = ? AND s.epoch = ? AND s.state = 'planned'`, plannedSlotID, epoch).
			Scan(&slot.ID, &slot.StartSample, &slot.StartAtMS, &currentEntryID, &roundID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNoCurrent
		}
		if err != nil {
			return fmt.Errorf("promotion: load planned slot: %w", err)
		}
		var detailsJSON string
		var cutoffAt, cutoffSample int64
		if err := tx.QueryRowContext(ctx, `
			SELECT details_json, cutoff_at_ms, cutoff_sample FROM rounds WHERE id = ?`, roundID).
			Scan(&detailsJSON, &cutoffAt, &cutoffSample); err != nil {
			return fmt.Errorf("promotion: load round details: %w", err)
		}
		var details struct {
			Promotion struct {
				FrozenOrder []string `json:"frozenOrder"`
			} `json:"promotion"`
		}
		_ = json.Unmarshal([]byte(detailsJSON), &details)
		if len(details.Promotion.FrozenOrder) == 0 {
			return ErrNoEligible
		}
		for _, entryID := range details.Promotion.FrozenOrder {
			if entryID == currentEntryID {
				continue
			}
			var winner entryData
			var active int
			var suppressed sql.NullInt64
			err := tx.QueryRowContext(ctx, `
				SELECT e.id, e.track_id, e.rank, e.score, e.revision, e.reason_json,
				       t.title, t.album_name, t.artists_json, t.genres_json, t.runtime_ms,
				       t.media_revision, t.catalog_active, t.suppressed_at_ms
				FROM entries e JOIN tracks t ON t.id = e.track_id
				WHERE e.id = ? AND e.invalidated_at_ms IS NULL`,
				entryID).Scan(
				&winner.ID, &winner.TrackID, &winner.Rank, &winner.Score, &winner.Revision, &winner.ReasonJSON,
				&winner.Title, &winner.AlbumName, &winner.ArtistsJSON, &winner.GenresJSON, &winner.RuntimeMS,
				&winner.MediaRevision, &active, &suppressed,
			)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return fmt.Errorf("promotion: fallback entry: %w", err)
			}
			if active != 1 || suppressed.Valid || !eligibility.Playable(winner.RuntimeMS) || winner.MediaRevision == "" {
				continue
			}
			duration := winner.RuntimeMS * 44100 / 1000
			if duration <= 0 {
				continue
			}
			endSample := slot.StartSample + duration
			if err := tx.QueryRowContext(ctx,
				"UPDATE entries SET revision = revision + 1 WHERE id = ? RETURNING revision", winner.ID).
				Scan(&winner.Revision); err != nil {
				return fmt.Errorf("promotion: fallback revision: %w", err)
			}
			reason, _ := json.Marshal(map[string]any{
				"reason":       "Fallback after locked winner became invalid",
				"winnerReason": "frozen_fallback",
				"frozenOrder":  details.Promotion.FrozenOrder,
			})
			if _, err := tx.ExecContext(ctx, `
				UPDATE slots
				SET entry_id = ?, track_id = ?, media_revision = ?, end_sample = ?, decision_json = ?
				WHERE id = ?`,
				winner.ID, winner.TrackID, nullString(winner.MediaRevision), endSample, string(reason), slot.ID); err != nil {
				return fmt.Errorf("promotion: fallback slot: %w", err)
			}
			result = Result{
				RoundID: roundID, PlannedSlotID: slot.ID, WinnerEntryID: winner.ID,
				WinnerTrackID: winner.TrackID, WinnerRevision: winner.Revision,
				TieBreak: "frozen_fallback", FrozenOrder: details.Promotion.FrozenOrder,
				ReasonJSON: string(reason),
			}
			current, _, err := loadCurrent(ctx, tx, epoch)
			if err != nil && !errors.Is(err, ErrNoCurrent) {
				return err
			}
			data, err := buildProgramEvent(current, winner, slot.ID, slot.StartSample, endSample, slot.StartAtMS)
			if err != nil {
				return err
			}
			if _, err := st.InsertEventTx(ctx, tx, epoch, "program.changed", data, nowMS); err != nil {
				return err
			}
			_ = cutoffAt
			_ = cutoffSample
			return nil
		}
		return ErrNoEligible
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}
