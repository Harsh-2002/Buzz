package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"
)

const (
	voteCap      = 3
	recentWindow = 24 * time.Hour
)

var (
	ErrRoundClosed     = errors.New("store: round closed")
	ErrStaleEntry      = errors.New("store: stale entry")
	ErrVoteCap         = errors.New("store: vote cap reached")
	ErrVoteExpired     = errors.New("store: vote expired")
	ErrUnknownTrack    = errors.New("store: unknown track")
	ErrReactionHidden  = errors.New("store: reaction hidden")
	ErrSlotUnavailable = errors.New("store: slot unavailable")
	ErrFeedbackStale   = errors.New("store: feedback stale")
	ErrFeedbackInvalid = errors.New("store: feedback invalid")
	ErrFeedbackHandle  = errors.New("store: feedback handle mismatch")
)

// VoteParams applies or withdraws one vote.
type VoteParams struct {
	EntryID string
	UserID  string
	Epoch   string
	Add     bool
	NowMS   int64
}

// VoteState is the resulting caller ballot and aggregate entry state.
type VoteState struct {
	EntryID   string
	Active    bool
	VoteCount int64
	Revision  int64
	VotesUsed int64
	Changed   bool
	Event     *Event
}

// ApplyVote adds or withdraws a vote in one transaction.
func (s *Store) ApplyVote(ctx context.Context, p VoteParams) (VoteState, error) {
	if wall := time.Now().UnixMilli(); wall > p.NowMS {
		p.NowMS = wall
	}
	var result VoteState
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		var roundID, epoch string
		var invalidated, closed sql.NullInt64
		var cutoffAt, revision int64
		var lockedEntry sql.NullString
		err := tx.QueryRowContext(ctx, `
			SELECT e.round_id, e.invalidated_at_ms, e.revision, r.epoch,
			       r.closed_at_ms, r.cutoff_at_ms,
			       (SELECT s.entry_id FROM slots s JOIN entries selected ON selected.id = s.entry_id
			        WHERE s.epoch = r.epoch AND s.state = 'planned' AND selected.round_id = r.id
			          AND json_extract(s.decision_json, '$.winnerReason') IS NOT NULL)
			FROM entries e JOIN rounds r ON r.id = e.round_id
			WHERE e.id = ?`, p.EntryID).
			Scan(&roundID, &invalidated, &revision, &epoch, &closed, &cutoffAt, &lockedEntry)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrStaleEntry
		}
		if err != nil {
			return fmt.Errorf("store: vote entry: %w", err)
		}
		if epoch != p.Epoch || invalidated.Valid {
			return ErrStaleEntry
		}
		if closed.Valid || lockedEntry.String == p.EntryID || (cutoffAt <= p.NowMS && !lockedEntry.Valid) {
			return ErrRoundClosed
		}

		var firstCast, expires int64
		var withdrawn sql.NullInt64
		hasVote := true
		err = tx.QueryRowContext(ctx, `
			SELECT first_cast_ms, expires_at_ms, withdrawn_at_ms
			FROM votes WHERE entry_id = ? AND user_id = ?`, p.EntryID, p.UserID).
			Scan(&firstCast, &expires, &withdrawn)
		if errors.Is(err, sql.ErrNoRows) {
			hasVote = false
		} else if err != nil {
			return fmt.Errorf("store: vote lookup: %w", err)
		}

		changed := false
		active := false
		if p.Add {
			if hasVote {
				if !withdrawn.Valid && expires <= p.NowMS {
					return ErrVoteExpired
				}
				if withdrawn.Valid {
					if expires <= p.NowMS {
						return ErrVoteExpired
					}
					used, err := activeVotesInRound(ctx, tx, p.UserID, roundID, p.NowMS)
					if err != nil {
						return err
					}
					if used >= voteCap {
						return ErrVoteCap
					}
					if _, err := tx.ExecContext(ctx, `
						UPDATE votes SET withdrawn_at_ms = NULL
						WHERE entry_id = ? AND user_id = ?`, p.EntryID, p.UserID); err != nil {
						return fmt.Errorf("store: reactivate vote: %w", err)
					}
					changed = true
				}
			} else {
				used, err := activeVotesInRound(ctx, tx, p.UserID, roundID, p.NowMS)
				if err != nil {
					return err
				}
				if used >= voteCap {
					return ErrVoteCap
				}
				firstCast = p.NowMS
				expires = math.MaxInt64 // The ballot ends when the track leaves the queue.
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO votes(entry_id, user_id, first_cast_ms, expires_at_ms)
					VALUES(?, ?, ?, ?)`, p.EntryID, p.UserID, firstCast, expires); err != nil {
					return fmt.Errorf("store: insert vote: %w", err)
				}
				changed = true
			}
			active = true
		} else {
			if !hasVote {
				active = false
			} else if withdrawn.Valid {
				active = false
			} else if expires <= p.NowMS {
				return ErrVoteExpired
			} else {
				if _, err := tx.ExecContext(ctx, `
					UPDATE votes SET withdrawn_at_ms = ?
					WHERE entry_id = ? AND user_id = ?`, p.NowMS, p.EntryID, p.UserID); err != nil {
					return fmt.Errorf("store: withdraw vote: %w", err)
				}
				active = false
				changed = true
			}
		}

		if changed {
			if _, err := tx.ExecContext(ctx,
				"UPDATE entries SET revision = revision + 1 WHERE id = ?", p.EntryID); err != nil {
				return fmt.Errorf("store: increment entry revision: %w", err)
			}
		}
		if err := tx.QueryRowContext(ctx,
			"SELECT revision FROM entries WHERE id = ?", p.EntryID).Scan(&revision); err != nil {
			return fmt.Errorf("store: read entry revision: %w", err)
		}
		count, err := activeVoteCount(ctx, tx, p.EntryID, p.NowMS)
		if err != nil {
			return err
		}
		used, err := activeVotesInRound(ctx, tx, p.UserID, roundID, p.NowMS)
		if err != nil {
			return err
		}
		result = VoteState{
			EntryID:   p.EntryID,
			Active:    active,
			VoteCount: count,
			Revision:  revision,
			VotesUsed: used,
			Changed:   changed,
		}
		if changed {
			data, err := json.Marshal(map[string]any{
				"entryId":   p.EntryID,
				"voteCount": count,
				"revision":  revision,
			})
			if err != nil {
				return err
			}
			event, err := s.InsertEventTx(ctx, tx, p.Epoch, "vote.changed", data, p.NowMS)
			if err != nil {
				return err
			}
			result.Event = &event
		}
		return nil
	})
	return result, err
}

func activeVotesInRound(ctx context.Context, tx *sql.Tx, userID, roundID string, nowMS int64) (int64, error) {
	var count int64
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM votes v
		JOIN entries e ON e.id = v.entry_id
		WHERE v.user_id = ? AND e.round_id = ?
		  AND v.invalidated_at_ms IS NULL AND v.withdrawn_at_ms IS NULL
		  AND v.expires_at_ms > ?`, userID, roundID, nowMS).Scan(&count); err != nil {
		return 0, fmt.Errorf("store: count votes: %w", err)
	}
	return count, nil
}

func activeVoteCount(ctx context.Context, tx *sql.Tx, entryID string, nowMS int64) (int64, error) {
	var count int64
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM votes
		WHERE entry_id = ? AND invalidated_at_ms IS NULL
		  AND withdrawn_at_ms IS NULL AND expires_at_ms > ?`, entryID, nowMS).Scan(&count); err != nil {
		return 0, fmt.Errorf("store: count entry votes: %w", err)
	}
	return count, nil
}

// LikeState is the resulting durable like state.
type LikeState struct {
	TrackID string
	Liked   bool
}

// SetLike adds or withdraws a like and preserves the first credit timestamp.
func (s *Store) SetLike(ctx context.Context, trackID, userID string, liked bool, nowMS int64) (LikeState, error) {
	var result LikeState
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `
			SELECT 1 FROM tracks t
			WHERE t.id = ? AND t.suppressed_at_ms IS NULL AND (
				t.catalog_active = 1 OR EXISTS(
					SELECT 1 FROM slots s
					WHERE s.track_id = t.id AND s.start_at_ms >= ?
				)
			)`, trackID, nowMS-int64(recentWindow/time.Millisecond)).Scan(&exists); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrUnknownTrack
			}
			return fmt.Errorf("store: like track: %w", err)
		}

		var withdrawn, credited sql.NullInt64
		hasLike := true
		err := tx.QueryRowContext(ctx, `
			SELECT withdrawn_at_ms, first_credited_at_ms
			FROM likes WHERE user_id = ? AND track_id = ?`, userID, trackID).
			Scan(&withdrawn, &credited)
		if errors.Is(err, sql.ErrNoRows) {
			hasLike = false
		} else if err != nil {
			return fmt.Errorf("store: like lookup: %w", err)
		}

		if liked {
			if !hasLike {
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO likes(user_id, track_id, created_at_ms, first_credited_at_ms)
					VALUES(?, ?, ?, ?)`, userID, trackID, nowMS, nowMS); err != nil {
					return fmt.Errorf("store: insert like: %w", err)
				}
			} else if withdrawn.Valid {
				credit := creditTime(credited, nowMS)
				if _, err := tx.ExecContext(ctx, `
					UPDATE likes SET withdrawn_at_ms = NULL, first_credited_at_ms = ?
					WHERE user_id = ? AND track_id = ?`, credit, userID, trackID); err != nil {
					return fmt.Errorf("store: reactivate like: %w", err)
				}
			}
		} else if hasLike && !withdrawn.Valid {
			if _, err := tx.ExecContext(ctx, `
				UPDATE likes SET withdrawn_at_ms = ?
				WHERE user_id = ? AND track_id = ?`, nowMS, userID, trackID); err != nil {
				return fmt.Errorf("store: withdraw like: %w", err)
			}
		}
		result = LikeState{TrackID: trackID, Liked: liked}
		return nil
	})
	return result, err
}

func creditTime(existing sql.NullInt64, nowMS int64) int64 {
	if existing.Valid {
		return existing.Int64
	}
	return nowMS
}

// ReactionParams adds or refreshes one reaction.
type ReactionParams struct {
	SlotID    string
	UserID    string
	Epoch     string
	Kind      string
	CueSample int64
	NowMS     int64
}

// ReactionState is the resulting anonymous aggregate.
type ReactionState struct {
	SlotID    string
	Counts    map[string]int64
	Mine      []string
	LatestCue int64
	Changed   bool
	Event     *Event
}

// AddReaction inserts a reaction and its reaction.batch event atomically.
func (s *Store) AddReaction(ctx context.Context, p ReactionParams) (ReactionState, error) {
	if !validReactionKind(p.Kind) {
		return ReactionState{}, fmt.Errorf("store: invalid reaction kind %q", p.Kind)
	}
	if p.CueSample < 0 {
		return ReactionState{}, fmt.Errorf("store: invalid reaction cue")
	}
	var result ReactionState
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		var epoch, state string
		var startSample, endSample int64
		err := tx.QueryRowContext(ctx, `
			SELECT epoch, state, start_sample, end_sample
			FROM slots WHERE id = ?`, p.SlotID).
			Scan(&epoch, &state, &startSample, &endSample)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrSlotUnavailable
		}
		if err != nil {
			return fmt.Errorf("store: reaction slot: %w", err)
		}
		if epoch != p.Epoch || state != "playing" {
			return ErrSlotUnavailable
		}
		cue := p.CueSample
		if cue < startSample {
			cue = startSample
		}
		if cue > endSample {
			cue = endSample
		}

		var hidden sql.NullInt64
		err = tx.QueryRowContext(ctx, `
			SELECT hidden_at_ms FROM reactions
			WHERE slot_id = ? AND user_id = ? AND kind = ?`, p.SlotID, p.UserID, p.Kind).
			Scan(&hidden)
		if errors.Is(err, sql.ErrNoRows) {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO reactions(slot_id, user_id, kind, cue_sample, at_ms)
				VALUES(?, ?, ?, ?, ?)`, p.SlotID, p.UserID, p.Kind, cue, p.NowMS); err != nil {
				return fmt.Errorf("store: insert reaction: %w", err)
			}
		} else if err != nil {
			return fmt.Errorf("store: reaction lookup: %w", err)
		} else {
			if hidden.Valid {
				return ErrReactionHidden
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE reactions SET cue_sample = ?, at_ms = ?
				WHERE slot_id = ? AND user_id = ? AND kind = ?`,
				cue, p.NowMS, p.SlotID, p.UserID, p.Kind); err != nil {
				return fmt.Errorf("store: update reaction: %w", err)
			}
		}

		counts, latest, err := reactionCounts(ctx, tx, p.SlotID)
		if err != nil {
			return err
		}
		mine, err := userReactions(ctx, tx, p.SlotID, p.UserID)
		if err != nil {
			return err
		}
		result = ReactionState{
			SlotID:    p.SlotID,
			Counts:    counts,
			Mine:      mine,
			LatestCue: latest,
			Changed:   true,
		}
		data, err := json.Marshal(map[string]any{
			"slotId":          p.SlotID,
			"counts":          counts,
			"latestCueSample": latest,
		})
		if err != nil {
			return err
		}
		event, err := s.InsertEventTx(ctx, tx, p.Epoch, "reaction.batch", data, p.NowMS)
		if err != nil {
			return err
		}
		result.Event = &event
		return nil
	})
	return result, err
}

func validReactionKind(kind string) bool {
	switch kind {
	case "fire", "heart", "dance", "wow":
		return true
	default:
		return false
	}
}

func reactionCounts(ctx context.Context, tx *sql.Tx, slotID string) (map[string]int64, int64, error) {
	counts := map[string]int64{"fire": 0, "heart": 0, "dance": 0, "wow": 0}
	var latest sql.NullInt64
	rows, err := tx.QueryContext(ctx, `
		SELECT kind, COUNT(*), MAX(cue_sample)
		FROM reactions
		WHERE slot_id = ? AND hidden_at_ms IS NULL
		GROUP BY kind`, slotID)
	if err != nil {
		return nil, 0, fmt.Errorf("store: reaction counts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		var count int64
		var maxCue sql.NullInt64
		if err := rows.Scan(&kind, &count, &maxCue); err != nil {
			return nil, 0, fmt.Errorf("store: scan reaction count: %w", err)
		}
		counts[kind] = count
		if maxCue.Valid && (!latest.Valid || maxCue.Int64 > latest.Int64) {
			latest = maxCue
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("store: reaction counts: %w", err)
	}
	return counts, latest.Int64, nil
}

func userReactions(ctx context.Context, tx *sql.Tx, slotID, userID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT kind FROM reactions
		WHERE slot_id = ? AND user_id = ? AND hidden_at_ms IS NULL
		ORDER BY at_ms ASC`, slotID, userID)
	if err != nil {
		return nil, fmt.Errorf("store: own reactions: %w", err)
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var kind string
		if err := rows.Scan(&kind); err != nil {
			return nil, fmt.Errorf("store: scan own reaction: %w", err)
		}
		out = append(out, kind)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: own reactions: %w", err)
	}
	return out, nil
}

// FeedbackParams is one playback heartbeat.
type FeedbackParams struct {
	SlotID     string
	UserID     string
	Epoch      string
	Handle     string
	Sequence   int64
	PositionMS int64
	Completed  bool
	Skipped    bool
	NowMS      int64
}

// RecordFeedback validates and upserts one playback heartbeat.
func (s *Store) RecordFeedback(ctx context.Context, p FeedbackParams) error {
	if p.Sequence < 0 || p.PositionMS < 0 || p.Handle == "" {
		return ErrFeedbackInvalid
	}
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		var epoch, state string
		var startSample, endSample int64
		var startAtMS int64
		err := tx.QueryRowContext(ctx, `
			SELECT epoch, state, start_sample, end_sample, start_at_ms
			FROM slots WHERE id = ?`, p.SlotID).
			Scan(&epoch, &state, &startSample, &endSample, &startAtMS)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrSlotUnavailable
		}
		if err != nil {
			return fmt.Errorf("store: feedback slot: %w", err)
		}
		if epoch != p.Epoch || (state != "playing" && state != "ended") {
			return ErrSlotUnavailable
		}
		durationMS := (endSample - startSample) * 1000 / 44100
		if durationMS <= 0 {
			return ErrFeedbackInvalid
		}
		if p.PositionMS > durationMS+1000 {
			return ErrFeedbackInvalid
		}
		endAtMS := startAtMS + durationMS
		if p.NowMS > endAtMS+45_000 {
			return ErrFeedbackStale
		}

		var handle string
		var lastSeq, lastPos, heard int64
		var joinedEarly, completed, skipped int
		hasRow := true
		err = tx.QueryRowContext(ctx, `
			SELECT handle_id, last_seq, last_position_ms, heard_ms,
			       joined_early, completed, skipped
			FROM feedback WHERE slot_id = ? AND user_id = ?`, p.SlotID, p.UserID).
			Scan(&handle, &lastSeq, &lastPos, &heard, &joinedEarly, &completed, &skipped)
		if errors.Is(err, sql.ErrNoRows) {
			hasRow = false
		} else if err != nil {
			return fmt.Errorf("store: feedback lookup: %w", err)
		}

		if hasRow {
			if handle != p.Handle {
				return ErrFeedbackHandle
			}
			if p.Sequence < lastSeq || p.PositionMS < lastPos {
				return ErrFeedbackStale
			}
		}
		if p.PositionMS > durationMS {
			p.PositionMS = durationMS
		}
		heardNew := heard
		if p.PositionMS > heardNew {
			heardNew = p.PositionMS
		}
		completedNew := completed
		if p.Completed {
			completedNew = 1
		}
		skippedNew := skipped
		if p.Skipped {
			skippedNew = 1
		}
		if hasRow {
			if _, err := tx.ExecContext(ctx, `
				UPDATE feedback
				SET heard_ms = ?, completed = ?, skipped = ?,
				    last_seq = ?, last_position_ms = ?, last_heartbeat_at_ms = ?
				WHERE slot_id = ? AND user_id = ?`,
				heardNew, completedNew, skippedNew, p.Sequence, p.PositionMS, p.NowMS,
				p.SlotID, p.UserID); err != nil {
				return fmt.Errorf("store: update feedback: %w", err)
			}
		} else {
			joined := 0
			if p.PositionMS <= durationMS/5 {
				joined = 1
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO feedback(
					slot_id, user_id, handle_id, heard_ms, joined_early,
					completed, skipped, last_seq, last_position_ms, last_heartbeat_at_ms
				) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				p.SlotID, p.UserID, p.Handle, heardNew, joined,
				completedNew, skippedNew, p.Sequence, p.PositionMS, p.NowMS); err != nil {
				return fmt.Errorf("store: insert feedback: %w", err)
			}
		}
		return nil
	})
}

// ReactionKinds returns the supported reaction kinds in a stable order.
func ReactionKinds() []string {
	return []string{"fire", "heart", "dance", "wow"}
}
