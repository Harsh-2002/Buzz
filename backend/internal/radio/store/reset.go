package store

import (
	"context"
	"database/sql"
	"fmt"
)

// ContinueEpoch keeps the in-flight program and ballots on a new transport
// epoch. Media URLs and the durable SSE cursor still rotate on every restart.
func (s *Store) ContinueEpoch(ctx context.Context, epoch string) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			UPDATE rounds SET epoch = ?
			WHERE closed_at_ms IS NULL OR id IN (
				SELECT e.round_id FROM entries e JOIN slots s ON s.entry_id = e.id
				WHERE s.state IN ('playing', 'planned')
			)`, epoch); err != nil {
			return fmt.Errorf("store: continue rounds: %w", err)
		}
		if _, err := tx.ExecContext(ctx,
			"UPDATE slots SET epoch = ? WHERE state IN ('playing', 'planned')", epoch); err != nil {
			return fmt.Errorf("store: continue slots: %w", err)
		}
		return nil
	})
}

func (s *Store) SavePlayoutCheckpoint(ctx context.Context, slotID string, sample int64) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO playout_checkpoint (id, slot_id, sample)
			SELECT 1, id, ? FROM slots WHERE id = ? AND state = 'playing'
			ON CONFLICT(id) DO UPDATE SET slot_id = excluded.slot_id, sample = excluded.sample`,
			sample, slotID)
		return err
	})
}
