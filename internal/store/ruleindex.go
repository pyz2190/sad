package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// RuleIndex is a parsed rule set bound to a repo, commit and parser version.
type RuleIndex struct {
	RepoID        string
	Commit        string
	ParserVersion string
	RulesetDigest string
	Rules         []RuleIndexEntry
	IndexedAt     time.Time
}

// RuleIndexEntry is one cached rule. RuleJSON is an opaque, parser-owned
// representation; RuleDigest lets the parser detect corruption.
type RuleIndexEntry struct {
	RuleID     string
	Revision   uint64
	RuleDigest string
	RuleJSON   string
}

// ReplaceRuleIndex atomically replaces all cached rules for one
// (repo, commit, parser version). Older digests for that scope are removed.
func (s *Store) ReplaceRuleIndex(ctx context.Context, index RuleIndex) error {
	if index.RepoID == "" || index.Commit == "" || index.ParserVersion == "" {
		return errors.New("store: rule index needs repo, commit and parser version")
	}
	if index.RulesetDigest == "" {
		return errors.New("store: rule index needs a ruleset digest")
	}
	if index.IndexedAt.IsZero() {
		index.IndexedAt = s.now()
	}
	seen := make(map[string]bool, len(index.Rules))
	revisions := make([]int64, len(index.Rules))
	for i, entry := range index.Rules {
		if entry.RuleID == "" {
			return errors.New("store: rule index entry has an empty rule id")
		}
		if seen[entry.RuleID] {
			return fmt.Errorf("store: duplicate rule index entry %q", entry.RuleID)
		}
		seen[entry.RuleID] = true
		revision, err := uint64ToInt64(entry.Revision, "rule index revision")
		if err != nil {
			return err
		}
		revisions[i] = revision
	}

	return s.writeTx(ctx, "replace_rule_index", "rule_index", func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM rule_index
			WHERE repo_id = ? AND commit_sha = ? AND parser_version = ?`,
			index.RepoID, index.Commit, index.ParserVersion); err != nil {
			return err
		}
		// Bind the repository, pin, parser, digest and timestamp once per
		// chunk. The SQL text depends only on the bounded row count.
		const chunk = 100
		values := make([]any, 0, 4*min(len(index.Rules), chunk)+5)
		at := encodeTime(index.IndexedAt)
		for i, entry := range index.Rules {
			values = append(values, entry.RuleID, revisions[i], entry.RuleDigest, entry.RuleJSON)
			if len(values) < 4*chunk && i+1 < len(index.Rules) {
				continue
			}
			rows := placeholders(4, len(values)/4)
			values = append(values, index.RepoID, index.Commit, index.ParserVersion, index.RulesetDigest, at)
			if _, err := tx.ExecContext(ctx, `WITH batch(id, rev, digest, body) AS (VALUES `+rows+`)
				INSERT INTO rule_index (repo_id,commit_sha,parser_version,rule_id,ruleset_digest,
					revision,rule_digest,rule_json,indexed_at)
				SELECT ?,?,?,id,?,rev,digest,body,? FROM batch`, values...); err != nil {
				return err
			}
			values = values[:0]
		}
		return nil
	})
}

// GetRuleIndex reads the cached rule set for one repo, commit and parser
// version. It returns ok=false when no rows exist. A mix of ruleset digests
// for the same scope is reported as ErrIndexCorrupt.
func (s *Store) GetRuleIndex(ctx context.Context, repoID, commit, parserVersion string) (RuleIndex, bool, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT rule_id, ruleset_digest, revision, rule_digest, rule_json, indexed_at
		FROM rule_index
		WHERE repo_id = ? AND commit_sha = ? AND parser_version = ?
		ORDER BY rule_id`,
		repoID, commit, parserVersion)
	if err != nil {
		return RuleIndex{}, false, fmt.Errorf("store: read rule index: %w", err)
	}
	defer rows.Close()

	index := RuleIndex{RepoID: repoID, Commit: commit, ParserVersion: parserVersion}
	found := false
	for rows.Next() {
		var (
			entry         RuleIndexEntry
			rulesetDigest string
			revision      int64
			indexedAt     string
		)
		if err := rows.Scan(
			&entry.RuleID,
			&rulesetDigest,
			&revision,
			&entry.RuleDigest,
			&entry.RuleJSON,
			&indexedAt,
		); err != nil {
			return RuleIndex{}, false, fmt.Errorf("store: scan rule index: %w", err)
		}
		if !found {
			found = true
			index.RulesetDigest = rulesetDigest
			if index.IndexedAt, err = decodeTime(indexedAt); err != nil {
				return RuleIndex{}, false, err
			}
		} else if index.RulesetDigest != rulesetDigest {
			return RuleIndex{}, false, ErrIndexCorrupt
		}
		entry.Revision = uint64(revision)
		index.Rules = append(index.Rules, entry)
	}
	if err := rows.Err(); err != nil {
		return RuleIndex{}, false, fmt.Errorf("store: read rule index: %w", err)
	}
	if !found {
		return RuleIndex{}, false, nil
	}
	return index, true, nil
}
