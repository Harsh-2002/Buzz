package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

const maxEventDataBytes = 64 << 10

var eventTypePattern = regexp.MustCompile(`^[a-z][a-z0-9.]{0,63}$`)

// InsertEventTx appends an event to the durable SSE outbox inside the same
// transaction as the durable change that produced it.
func (s *Store) InsertEventTx(ctx context.Context, tx *sql.Tx, epoch, eventType string, data json.RawMessage, atMS int64) (Event, error) {
	if tx == nil {
		return Event{}, errors.New("store: insert event: nil transaction")
	}
	if epoch == "" {
		return Event{}, errors.New("store: insert event: epoch is required")
	}
	if !eventTypePattern.MatchString(eventType) {
		return Event{}, fmt.Errorf("store: insert event: invalid type %q", eventType)
	}
	if atMS <= 0 {
		return Event{}, errors.New("store: insert event: at_ms must be positive")
	}
	if len(data) == 0 {
		data = json.RawMessage(`{}`)
	}
	if len(data) > maxEventDataBytes {
		return Event{}, fmt.Errorf("store: insert event: data exceeds %d bytes", maxEventDataBytes)
	}
	if !json.Valid(data) {
		return Event{}, errors.New("store: insert event: data is not valid JSON")
	}
	result, err := tx.ExecContext(ctx,
		"INSERT INTO events(epoch, type, data_json, at_ms) VALUES(?, ?, ?, ?)",
		epoch, eventType, string(data), atMS)
	if err != nil {
		return Event{}, fmt.Errorf("store: insert event: %w", err)
	}
	seq, err := result.LastInsertId()
	if err != nil {
		return Event{}, fmt.Errorf("store: insert event: %w", err)
	}
	return Event{Seq: seq, Epoch: epoch, Type: eventType, DataJSON: append([]byte(nil), data...), AtMS: atMS}, nil
}

// PublishEvent appends an event in its own short transaction. Durable changes
// should use InsertEventTx instead so the change and event commit together.
func (s *Store) PublishEvent(ctx context.Context, epoch, eventType string, data any, atMS int64) (Event, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return Event{}, fmt.Errorf("store: publish event: encode data: %w", err)
	}
	var event Event
	err = s.WithTx(ctx, func(tx *sql.Tx) error {
		created, err := s.InsertEventTx(ctx, tx, epoch, eventType, raw, atMS)
		if err != nil {
			return err
		}
		event = created
		return nil
	})
	return event, err
}

// EventsAfter returns committed events with seq greater than afterSeq for one
// epoch, oldest first.
func (s *Store) EventsAfter(ctx context.Context, epoch string, afterSeq int64, limit int) ([]Event, error) {
	if epoch == "" {
		return nil, errors.New("store: events after: epoch is required")
	}
	if afterSeq < 0 {
		return nil, errors.New("store: events after: sequence must not be negative")
	}
	if limit < 1 || limit > 4096 {
		return nil, fmt.Errorf("store: events after: limit must be between 1 and 4096")
	}
	rows, err := s.read.QueryContext(ctx, `
		SELECT seq, epoch, type, data_json, at_ms
		FROM events
		WHERE epoch = ? AND seq > ?
		ORDER BY seq ASC
		LIMIT ?`, epoch, afterSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("store: events after: %w", err)
	}
	defer rows.Close()
	var events []Event
	for rows.Next() {
		var event Event
		var data string
		if err := rows.Scan(&event.Seq, &event.Epoch, &event.Type, &data, &event.AtMS); err != nil {
			return nil, fmt.Errorf("store: events after: %w", err)
		}
		event.DataJSON = []byte(data)
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: events after: %w", err)
	}
	return events, nil
}

// EventBounds returns the oldest/latest sequence and row count for an epoch.
func (s *Store) EventBounds(ctx context.Context, epoch string) (oldest, latest, count int64, err error) {
	err = s.read.QueryRowContext(ctx, `
		SELECT COALESCE(MIN(seq), 0), COALESCE(MAX(seq), 0), COUNT(*)
		FROM events WHERE epoch = ?`, epoch).Scan(&oldest, &latest, &count)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("store: event bounds: %w", err)
	}
	return oldest, latest, count, nil
}

// LatestEventSeq returns the newest committed sequence for an epoch, or zero.
func (s *Store) LatestEventSeq(ctx context.Context, epoch string) (int64, error) {
	var seq int64
	if err := s.read.QueryRowContext(ctx,
		"SELECT COALESCE(MAX(seq), 0) FROM events WHERE epoch = ?", epoch,
	).Scan(&seq); err != nil {
		return 0, fmt.Errorf("store: latest event seq: %w", err)
	}
	return seq, nil
}
