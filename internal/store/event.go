package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

// EventRecord is an event plus the local receive time. ReceivedAt is always
// assigned locally and is never taken from the host-supplied Event.
type EventRecord struct {
	Event         domain.Event
	ReceivedAt    time.Time
	PayloadDigest string
	Replay        bool
	Conflict      bool
}

const eventColumns = `version, repo, source, event_id, decision_id, kind,
	occurred_at, evidence_ref, received_at, payload_digest, replay, conflict`

// InsertEvent stores an event keyed by (repo, source, event_id). A duplicate
// key is not an error and returns inserted=false without modifying the row.
func (s *Store) InsertEvent(ctx context.Context, event domain.Event, receivedAt time.Time) (bool, error) {
	if event.Repo == "" || event.Source == "" || event.EventID == "" {
		return false, errors.New("store: event needs repo, source and event id")
	}
	if receivedAt.IsZero() {
		receivedAt = s.now()
	}
	inserted := false
	err := s.writeTx(ctx, "insert_event", "event", func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `
			INSERT INTO event (
				version, repo, source, event_id, decision_id, kind,
				occurred_at, evidence_ref, received_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(repo, source, event_id) DO NOTHING`,
			event.Version,
			event.Repo,
			event.Source,
			event.EventID,
			event.DecisionID,
			string(event.Kind),
			encodeTime(event.OccurredAt),
			event.EvidenceRef,
			encodeTime(receivedAt),
		)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		inserted = affected > 0
		return nil
	})
	return inserted, err
}

func scanEvent(scanner interface{ Scan(...any) error }) (EventRecord, error) {
	var (
		record                 EventRecord
		kind                   string
		occurredAt, receivedAt string
		replay, conflict       int
	)
	err := scanner.Scan(
		&record.Event.Version,
		&record.Event.Repo,
		&record.Event.Source,
		&record.Event.EventID,
		&record.Event.DecisionID,
		&kind,
		&occurredAt,
		&record.Event.EvidenceRef,
		&receivedAt,
		&record.PayloadDigest,
		&replay,
		&conflict,
	)
	if err != nil {
		return EventRecord{}, err
	}
	record.Event.Kind = domain.EventKind(kind)
	record.Replay = replay != 0
	record.Conflict = conflict != 0
	if record.Event.OccurredAt, err = decodeTime(occurredAt); err != nil {
		return EventRecord{}, err
	}
	if record.ReceivedAt, err = decodeTime(receivedAt); err != nil {
		return EventRecord{}, err
	}
	return record, nil
}

// GetEvent returns one event or ErrNotFound.
func (s *Store) GetEvent(ctx context.Context, repo, source, eventID string) (EventRecord, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+eventColumns+`
		FROM event WHERE repo = ? AND source = ? AND event_id = ?`, repo, source, eventID)
	record, err := scanEvent(row)
	if errors.Is(err, sql.ErrNoRows) {
		return EventRecord{}, ErrNotFound
	}
	if err != nil {
		return EventRecord{}, fmt.Errorf("store: get event: %w", err)
	}
	return record, nil
}
