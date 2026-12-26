package store

import (
	"context"
	"database/sql"
	"fmt"
)

// SchemaVersion is the PRAGMA user_version written by Migrate.
const SchemaVersion = 6

var migrations = []string{
	schemaV1,
	schemaV2,
	schemaV3,
	schemaV4,
	schemaV5,
	schemaV6,
}

const schemaV1 = `
CREATE TABLE run (
	id TEXT PRIMARY KEY,
	repo_id TEXT NOT NULL,
	task_id TEXT NOT NULL,
	attempt_id TEXT NOT NULL,
	base_revision TEXT NOT NULL,
	working_revision TEXT NOT NULL,
	failure_revision TEXT NOT NULL,
	run_id TEXT NOT NULL,
	job_id TEXT NOT NULL,
	job_attempt TEXT NOT NULL,
	operation_id TEXT NOT NULL,
	test_id TEXT NOT NULL,
	epoch INTEGER NOT NULL CHECK (epoch >= 0),
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE decision (
	id TEXT PRIMARY KEY,
	run_id TEXT NOT NULL REFERENCES run(id),
	rule_id TEXT NOT NULL,
	rule_digest TEXT NOT NULL,
	snapshot_digest TEXT NOT NULL,
	policy_version TEXT NOT NULL,
	revision INTEGER NOT NULL CHECK (revision >= 0),
	mode TEXT NOT NULL CHECK (mode IN ('off', 'observe', 'suggest')),
	result INTEGER NOT NULL CHECK (result IN (0, 1, 2)),
	action TEXT NOT NULL CHECK (action IN ('abstain', 'caution', 'apply')),
	reason TEXT NOT NULL,
	missing_json TEXT NOT NULL,
	evidence_refs_json TEXT NOT NULL,
	created_at TEXT NOT NULL
);

CREATE INDEX decision_run ON decision(run_id);

CREATE TABLE fact_head (
	run_id TEXT NOT NULL REFERENCES run(id),
	field TEXT NOT NULL,
	stream TEXT NOT NULL,
	class TEXT NOT NULL CHECK (class IN ('project', 'failure', 'workspace', 'verification')),
	sequence INTEGER NOT NULL CHECK (sequence >= 0),
	occurred_at TEXT NOT NULL,
	received_at TEXT NOT NULL,
	expires_at TEXT NOT NULL,
	withdrawn INTEGER NOT NULL CHECK (withdrawn IN (0, 1)),
	value TEXT NOT NULL,
	evidence_ref TEXT NOT NULL,
	dependency_digest TEXT NOT NULL,
	conflict INTEGER NOT NULL DEFAULT 0 CHECK (conflict IN (0, 1)),
	updated_at TEXT NOT NULL,
	PRIMARY KEY (run_id, field, stream)
);

CREATE TABLE event (
	version INTEGER NOT NULL,
	repo TEXT NOT NULL,
	source TEXT NOT NULL,
	event_id TEXT NOT NULL,
	decision_id TEXT NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN (
		'eligible', 'retrieved', 'delivered', 'outcome_observed',
		'received', 'exposed', 'adopted', 'invalidated'
	)),
	occurred_at TEXT NOT NULL,
	evidence_ref TEXT NOT NULL,
	received_at TEXT NOT NULL,
	PRIMARY KEY (repo, source, event_id)
);

CREATE INDEX event_decision ON event(decision_id);

CREATE TABLE rule_index (
	repo_id TEXT NOT NULL,
	commit_sha TEXT NOT NULL,
	parser_version TEXT NOT NULL,
	rule_id TEXT NOT NULL,
	ruleset_digest TEXT NOT NULL,
	revision INTEGER NOT NULL CHECK (revision >= 0),
	rule_digest TEXT NOT NULL,
	rule_json TEXT NOT NULL,
	indexed_at TEXT NOT NULL,
	PRIMARY KEY (repo_id, commit_sha, parser_version, rule_id)
);
`

const schemaV2 = `
CREATE TABLE draft (
	id TEXT PRIMARY KEY,
	repo_id TEXT NOT NULL,
	fingerprint TEXT NOT NULL,
	project TEXT NOT NULL,
	failure TEXT NOT NULL,
	operation TEXT NOT NULL,
	summary TEXT NOT NULL,
	rule_json TEXT NOT NULL,
	source_kind TEXT NOT NULL,
	source_ref TEXT NOT NULL,
	status TEXT NOT NULL CHECK (status IN ('pending_review', 'approved', 'rejected')),
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE INDEX draft_fingerprint ON draft(repo_id, fingerprint);
CREATE INDEX draft_status ON draft(repo_id, status);

CREATE TABLE proposal_gate (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id TEXT NOT NULL,
	fingerprint TEXT NOT NULL,
	outcome TEXT NOT NULL,
	reason TEXT NOT NULL,
	duplicate_of TEXT NOT NULL,
	draft_id TEXT NOT NULL,
	created_at TEXT NOT NULL
);

CREATE INDEX proposal_gate_fingerprint ON proposal_gate(repo_id, fingerprint);
`

const schemaV3 = `
CREATE TABLE repo_state (
	repo_id TEXT PRIMARY KEY,
	paused INTEGER NOT NULL DEFAULT 0 CHECK (paused IN (0, 1)),
	active_commit TEXT NOT NULL DEFAULT '',
	ruleset_digest TEXT NOT NULL DEFAULT '',
	synced_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE rule_state (
	repo_id TEXT NOT NULL,
	rule_id TEXT NOT NULL,
	revision INTEGER NOT NULL CHECK (revision >= 0),
	rule_digest TEXT NOT NULL,
	state TEXT NOT NULL CHECK (state IN ('active', 'revoked')),
	commit_sha TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	PRIMARY KEY (repo_id, rule_id, revision, rule_digest)
);

CREATE UNIQUE INDEX rule_state_one_active ON rule_state(repo_id, rule_id) WHERE state = 'active';
`

const schemaV4 = `
ALTER TABLE decision ADD COLUMN snapshot_fields_json TEXT NOT NULL DEFAULT '';

ALTER TABLE event ADD COLUMN payload_digest TEXT NOT NULL DEFAULT '';
ALTER TABLE event ADD COLUMN replay INTEGER NOT NULL DEFAULT 0 CHECK (replay IN (0, 1));
ALTER TABLE event ADD COLUMN conflict INTEGER NOT NULL DEFAULT 0 CHECK (conflict IN (0, 1));

CREATE TABLE event_conflict (
	repo TEXT NOT NULL,
	source TEXT NOT NULL,
	event_id TEXT NOT NULL,
	decision_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	occurred_at TEXT NOT NULL,
	evidence_ref TEXT NOT NULL,
	received_at TEXT NOT NULL,
	payload_digest TEXT NOT NULL,
	replay INTEGER NOT NULL DEFAULT 0 CHECK (replay IN (0, 1)),
	PRIMARY KEY (repo, source, event_id, payload_digest)
);

CREATE INDEX event_conflict_repo ON event_conflict(repo);
`

const schemaV5 = `
ALTER TABLE decision ADD COLUMN request_id TEXT NOT NULL DEFAULT '';
ALTER TABLE decision ADD COLUMN code_sha TEXT NOT NULL DEFAULT '';
CREATE TABLE review_log (
 id INTEGER PRIMARY KEY, repo TEXT NOT NULL, draft TEXT NOT NULL, action TEXT NOT NULL,
 previous_digest TEXT NOT NULL, digest TEXT NOT NULL, base_commit TEXT NOT NULL, at TEXT NOT NULL
);
CREATE INDEX review_lookup ON review_log(repo,draft,id);
CREATE TABLE export_head (
 repo TEXT NOT NULL, stream TEXT NOT NULL, sequence INTEGER NOT NULL,
 PRIMARY KEY(repo,stream)
);
`

const schemaV6 = `
ALTER TABLE repo_state ADD COLUMN git_anchor TEXT NOT NULL DEFAULT '';
ALTER TABLE decision ADD COLUMN snapshot_ref TEXT REFERENCES decision(id);
`

// Migrate applies pending schema migrations in order. It is idempotent and
// safe across processes: the version is rechecked inside an immediate write
// transaction, so two concurrent first starts cannot both apply a migration.
func (s *Store) Migrate(ctx context.Context) error {
	for {
		var version int
		if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return fmt.Errorf("store: read schema version: %w", err)
		}
		if version > SchemaVersion {
			return fmt.Errorf("%w: database=%d binary=%d", ErrSchemaTooNew, version, SchemaVersion)
		}
		if version == SchemaVersion {
			return nil
		}
		target := version + 1
		err := s.writeTx(ctx, "migrate", "schema", func(tx *sql.Tx) error {
			var current int
			if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
				return err
			}
			if current >= target {
				return nil
			}
			if current != target-1 {
				return fmt.Errorf("store: unexpected schema version %d while migrating to %d", current, target)
			}
			if _, err := tx.ExecContext(ctx, migrations[target-1]); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", target)); err != nil {
				return err
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
}
