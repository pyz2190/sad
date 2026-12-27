// Package builder resolves authorized observations at a fixed point in time.
package builder

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

type Field struct {
	Class   domain.FactClass
	Sources map[string]int
}

var registry = map[string]Field{
	"project":           {domain.Project, map[string]int{"git": 2}},
	"ci.job":            {domain.Failure, map[string]int{"ci": 2, "mirror": 1}},
	"db.engine":         {domain.Failure, map[string]int{"ci": 2, "mirror": 1}},
	"error.code":        {domain.Failure, map[string]int{"ci": 2, "test_runner": 2, "mirror": 1}},
	"stack_tag":         {domain.Failure, map[string]int{"ci": 2, "test_runner": 2, "mirror": 1}},
	"test.framework":    {domain.Failure, map[string]int{"test_runner": 2, "ci": 2}},
	"test.node":         {domain.Failure, map[string]int{"test_runner": 2, "ci": 2}},
	"error.type":        {domain.Failure, map[string]int{"test_runner": 2, "ci": 2}},
	"error.signature":   {domain.Failure, map[string]int{"test_runner": 2, "ci": 2}},
	"traceback.path":    {domain.Failure, map[string]int{"test_runner": 2, "ci": 2}},
	"runtime.db_engine": {domain.Workspace, map[string]int{"runtime": 2, "workspace": 2}},
	"runtime.python":    {domain.Workspace, map[string]int{"runtime": 2, "workspace": 2}},
	"runtime.env":       {domain.Workspace, map[string]int{"runtime": 2, "workspace": 2}},
	"path":              {domain.Workspace, map[string]int{"workspace": 2}},
	"changed_paths":     {domain.Workspace, map[string]int{"workspace": 2}},
	"stage":             {domain.Workspace, map[string]int{"workspace": 2}},
	"retry_safe":        {domain.Verification, map[string]int{"proof": 2}},
}

func Known(field string) bool { _, ok := registry[field]; return ok }

func Hash(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// DependencyDigest binds a proof to the operation, test, canonical list of
// watched files and their actual bytes (including uncommitted changes).
func DependencyDigest(root, operation, test string, paths []string) (string, error) {
	if operation == "" || test == "" || len(paths) == 0 {
		return "", fmt.Errorf("incomplete proof scope")
	}
	paths = slices.Clone(paths)
	slices.Sort(paths)
	parts := []string{operation, test}
	for _, p := range slices.Compact(paths) {
		if !filepath.IsLocal(p) || filepath.ToSlash(filepath.Clean(p)) != p || strings.ContainsAny(p, "\\:") {
			return "", fmt.Errorf("unsafe dependency")
		}
		path := root
		for _, part := range strings.Split(p, "/") {
			path = filepath.Join(path, part)
			st, err := os.Lstat(path)
			if err != nil || st.Mode()&os.ModeSymlink != 0 {
				return "", fmt.Errorf("unavailable dependency")
			}
		}
		st, err := os.Stat(path)
		if err != nil || !st.Mode().IsRegular() || st.Size() > 32<<20 {
			return "", fmt.Errorf("unavailable dependency")
		}
		file, err := os.Open(path)
		if err != nil {
			return "", err
		}
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(file, (32<<20)+1))
		file.Close()
		if err != nil || n != st.Size() {
			return "", fmt.Errorf("unstable dependency")
		}
		parts = append(parts, p, fmt.Sprintf("%x", h.Sum(nil)))
	}
	return Hash(parts), nil
}

func inScope(f domain.Fact, s domain.Scope) bool {
	a := f.Scope
	if a.RepoID == "" || a.RepoID != s.RepoID || a.BaseRevision != s.BaseRevision {
		return false
	}
	if f.Class == domain.Project {
		return true
	}
	if a.TaskID != s.TaskID || a.AttemptID != s.AttemptID {
		return false
	}
	if f.Class == domain.Failure {
		return a.FailureRevision != "" && a.FailureRevision == s.FailureRevision && a.RunID != "" && a.RunID == s.RunID && a.JobID != "" && a.JobID == s.JobID && a.JobAttempt != "" && a.JobAttempt == s.JobAttempt
	}
	return a.Epoch == s.Epoch && a.WorkingRevision == s.WorkingRevision && a.OperationID == s.OperationID && a.TestID == s.TestID
}

type head struct {
	fact     domain.Fact
	conflict bool
}

func Build(s domain.Scope, at time.Time, observations []domain.Fact, dependency string) domain.Snapshot {
	heads := map[string]map[string]head{}
	for _, f := range observations {
		field, ok := registry[f.Field]
		if !ok || field.Class != f.Class || field.Sources[f.Stream] == 0 || !inScope(f, s) || f.OccurredAt.After(at) || f.ReceivedAt.After(at) {
			continue
		}
		if heads[f.Field] == nil {
			heads[f.Field] = map[string]head{}
		}
		streams := heads[f.Field]
		old, exists := streams[f.Stream]
		if !exists || f.Sequence > old.fact.Sequence {
			streams[f.Stream] = head{fact: f}
			continue
		}
		if f.Sequence == old.fact.Sequence {
			a := old.fact
			if a.Value != f.Value || a.Withdrawn != f.Withdrawn || a.DependencyDigest != f.DependencyDigest || !a.ExpiresAt.Equal(f.ExpiresAt) || a.EvidenceRef != f.EvidenceRef {
				old.conflict = true
				streams[f.Stream] = old
			}
		}
	}
	snapshot := domain.Snapshot{Scope: s, AsOf: at, Fields: map[string]domain.ResolvedFact{}, BuilderVersion: "v1", ParserVersion: "v1"}
	for key, field := range registry {
		streams := heads[key]
		best := 0
		for k := range streams {
			best = max(best, field.Sources[k])
		}
		v := domain.ResolvedFact{UnknownReason: "missing"}
		if best != 0 {
			v = resolve(field, streams, best, dependency, at)
		}
		snapshot.Fields[key] = v
	}
	snapshot.Digest = Hash(struct {
		Scope           domain.Scope
		Fields          map[string]domain.ResolvedFact
		Builder, Parser string
	}{s, snapshot.Fields, snapshot.BuilderVersion, snapshot.ParserVersion})
	return snapshot
}

func resolve(field Field, streams map[string]head, best int, dependency string, at time.Time) domain.ResolvedFact {
	var r domain.ResolvedFact
	var expired, conflict, unbound bool
	for name, h := range streams {
		if field.Sources[name] != best {
			continue
		}
		f := h.fact
		expired = expired || f.Withdrawn || (!f.ExpiresAt.IsZero() && !f.ExpiresAt.After(at))
		conflict = conflict || h.conflict || f.Value == "" || f.EvidenceRef == "" || (r.Value != "" && r.Value != f.Value)
		if f.Class == domain.Verification && (dependency == "" || f.DependencyDigest != dependency || (f.Value != "true" && f.Value != "false")) {
			unbound = true
		}
		r.Value = f.Value
		if !h.conflict {
			r.Refs = append(r.Refs, f.EvidenceRef)
		}
		if !f.ExpiresAt.IsZero() && (r.ExpiresAt.IsZero() || f.ExpiresAt.Before(r.ExpiresAt)) {
			r.ExpiresAt = f.ExpiresAt
		}
	}
	slices.Sort(r.Refs)
	switch {
	case conflict:
		return domain.ResolvedFact{UnknownReason: "conflict"}
	case expired:
		r.UnknownReason = "expired"
	case unbound:
		r.UnknownReason = "unbound"
	default:
		r.Verified = true
	}
	if !r.Verified {
		r.Value = ""
	}
	return r
}
