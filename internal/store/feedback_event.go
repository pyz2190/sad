package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

// EventApplyResult describes how one feedback event affected its unique key.
type EventApplyResult string

const (
	EventInserted  EventApplyResult = "inserted"
	EventDuplicate EventApplyResult = "duplicate"
	EventConflict  EventApplyResult = "conflict"
)

// EventConflictRecord is one isolated same-key different-payload event.
type EventConflictRecord struct {
	Repo          string
	Source        string
	EventID       string
	DecisionID    string
	Kind          domain.EventKind
	OccurredAt    time.Time
	ReceivedAt    time.Time
	EvidenceRef   string
	PayloadDigest string
	Replay        bool
}

func feedbackEventDigest(event domain.Event, replay bool) string {
	normalized := event
	normalized.OccurredAt = event.OccurredAt.UTC()
	raw, err := json.Marshal(struct {
		Event  domain.Event
		Replay bool
	}{normalized, replay})
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// IngestFeedbackEvent stores feedback keyed by (repo, source, event_id).
// A duplicate identical event returns EventDuplicate. A same-key event with a
// different payload (or replay flag) is isolated in event_conflict, marks the
// original key conflicted, and returns EventConflict without overwriting it.
func (s *Store) IngestFeedbackEvent(ctx context.Context, event domain.Event, receivedAt time.Time, replay bool) (EventApplyResult, error) {
	if event.Repo == "" || event.Source == "" || event.EventID == "" || event.DecisionID == "" {
		return "", errors.New("store: feedback event needs repo, source, event id and decision id")
	}
	if receivedAt.IsZero() {
		receivedAt = s.now()
	}
	digest := feedbackEventDigest(event, replay)
	result := EventInserted
	err := s.writeTx(ctx, "ingest_feedback_event", "event", func(tx *sql.Tx) error {
		var existingDigest string
		err := tx.QueryRowContext(ctx, `
			SELECT payload_digest FROM event
			WHERE repo = ? AND source = ? AND event_id = ?`,
			event.Repo, event.Source, event.EventID).Scan(&existingDigest)
		if errors.Is(err, sql.ErrNoRows) {
			_, err = tx.ExecContext(ctx, `
				INSERT INTO event (
					version, repo, source, event_id, decision_id, kind,
					occurred_at, evidence_ref, received_at,
					payload_digest, replay, conflict
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0)`,
				event.Version, event.Repo, event.Source, event.EventID, event.DecisionID,
				string(event.Kind), encodeTime(event.OccurredAt), event.EvidenceRef,
				encodeTime(receivedAt), digest, boolToInt(replay))
			if err != nil {
				return err
			}
			result = EventInserted
			return nil
		}
		if err != nil {
			return err
		}
		if existingDigest == digest {
			result = EventDuplicate
			return nil
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO event_conflict (
				repo, source, event_id, decision_id, kind, occurred_at,
				evidence_ref, received_at, payload_digest, replay
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(repo, source, event_id, payload_digest) DO NOTHING`,
			event.Repo, event.Source, event.EventID, event.DecisionID,
			string(event.Kind), encodeTime(event.OccurredAt), event.EvidenceRef,
			encodeTime(receivedAt), digest, boolToInt(replay)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE event SET conflict = 1
			WHERE repo = ? AND source = ? AND event_id = ?`,
			event.Repo, event.Source, event.EventID); err != nil {
			return err
		}
		result = EventConflict
		return nil
	})
	if err != nil {
		return "", err
	}
	return result, nil
}

// ListEvents returns all events for repoID (or all repos when empty).
func (s *Store) ListEvents(ctx context.Context, repoID string) ([]EventRecord, error) {
	query := `SELECT ` + eventColumns + ` FROM event`
	var args []any
	if repoID != "" {
		query += ` WHERE repo = ?`
		args = append(args, repoID)
	}
	query += ` ORDER BY received_at, source, event_id`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list events: %w", err)
	}
	defer rows.Close()
	var events []EventRecord
	for rows.Next() {
		record, err := scanEvent(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan event: %w", err)
		}
		events = append(events, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list events: %w", err)
	}
	return events, nil
}

// ListEventConflicts returns isolated same-key different-payload events.
func (s *Store) ListEventConflicts(ctx context.Context, repoID string) ([]EventConflictRecord, error) {
	query := `SELECT repo, source, event_id, decision_id, kind, occurred_at,
		evidence_ref, received_at, payload_digest, replay FROM event_conflict`
	var args []any
	if repoID != "" {
		query += ` WHERE repo = ?`
		args = append(args, repoID)
	}
	query += ` ORDER BY received_at, source, event_id, payload_digest`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list event conflicts: %w", err)
	}
	defer rows.Close()
	var conflicts []EventConflictRecord
	for rows.Next() {
		var (
			conflict               EventConflictRecord
			kind                   string
			occurredAt, receivedAt string
			replay                 int
		)
		if err := rows.Scan(
			&conflict.Repo, &conflict.Source, &conflict.EventID, &conflict.DecisionID,
			&kind, &occurredAt, &conflict.EvidenceRef, &receivedAt,
			&conflict.PayloadDigest, &replay,
		); err != nil {
			return nil, fmt.Errorf("store: scan event conflict: %w", err)
		}
		conflict.Kind = domain.EventKind(kind)
		conflict.Replay = replay != 0
		if conflict.OccurredAt, err = decodeTime(occurredAt); err != nil {
			return nil, err
		}
		if conflict.ReceivedAt, err = decodeTime(receivedAt); err != nil {
			return nil, err
		}
		conflicts = append(conflicts, conflict)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list event conflicts: %w", err)
	}
	return conflicts, nil
}
