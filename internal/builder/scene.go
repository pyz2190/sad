package builder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/providers"
	"github.com/pyz2190/sad/internal/store"
)

// Scene binds a request to independently versioned exports in the operator's
// trust directory. None of the paths or identity fields come from tool output.
type Scene struct {
	home      string
	ci        providers.CIObservation
	workspace providers.WorkspaceObservation
	proof     providers.ProofObservation
}

func ReadScene(home string) (*Scene, error) {
	s := &Scene{home: home}
	c := s.sources()
	var err error
	if s.ci, err = c.CI.Read(); err != nil {
		return nil, err
	}
	if s.workspace, err = c.Workspace.Read(); err != nil {
		return nil, err
	}
	if s.proof, err = c.Proof.Read(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return s, nil
}

func (s *Scene) sources() providers.Collector {
	return providers.Collector{
		CI:        &providers.CIProvider{File: filepath.Join(s.home, "ci.json")},
		Workspace: &providers.WorkspaceProvider{File: filepath.Join(s.home, "workspace.json")},
		Proof:     &providers.ProofProvider{File: filepath.Join(s.home, "proof.json")},
	}
}

// Identity supplies only the keys and time limit needed to authorize the run.
// All values used in matching are read from the collector's persisted heads.
func (s *Scene) Identity(ref domain.TrustedRef, now time.Time) Local {
	ci, w, p := s.ci, s.workspace, s.proof
	if ci.Repo != w.Repo || ci.Operation != w.Operation || ci.Test != w.Test || ci.ObservedAt.After(now) || w.ObservedAt.After(now) {
		return Local{}
	}
	expires := ci.ExpiresAt
	if w.ExpiresAt.Before(expires) {
		expires = w.ExpiresAt
	}
	if p.Sequence != 0 {
		if p.Repo != ci.Repo || p.Operation != ci.Operation || p.Test != ci.Test || p.ObservedAt.After(now) {
			return Local{}
		}
		if p.ExpiresAt.After(now) && p.ExpiresAt.Before(expires) {
			expires = p.ExpiresAt
		}
	}
	return Local{Repo: ci.Repo, Commit: ref.Commit, FailureRef: ci.FailureRef, FailureRevision: ci.FailureRevision,
		Run: ci.RunID, Job: ci.JobID, JobAttempt: ci.JobAttempt, Operation: ci.Operation, Test: ci.Test,
		Stage: w.Stage, Sequence: ci.Sequence, ObservedAt: ci.ObservedAt, ExpiresAt: expires}
}

// Track the complete export as well as each individual field. A newer file
// can omit a previously present value, even though its old field head remains.
func (s *Scene) stamps() []domain.Fact {
	makeStamp := func(class domain.FactClass, stream string, seq uint64, data any) domain.Fact {
		return domain.Fact{Class: class, Field: "snapshot", Stream: stream, Sequence: seq, Value: Hash(data)}
	}
	stamps := []domain.Fact{
		makeStamp(domain.Failure, "ci", s.ci.Sequence, s.ci),
		makeStamp(domain.Workspace, "workspace", s.workspace.Sequence, s.workspace),
	}
	if s.proof.Sequence > 0 {
		stamps = append(stamps, makeStamp(domain.Verification, "proof", s.proof.Sequence, s.proof))
	}
	return stamps
}

func (s *Scene) Current(ctx context.Context, db *store.Store, run string) (bool, error) {
	next, err := ReadScene(s.home)
	if err != nil || !reflect.DeepEqual(next, s) {
		return false, err
	}
	for _, f := range s.stamps() {
		head, err := db.GetFactHead(ctx, run, f.Field, f.Stream)
		if err != nil || head.Conflict || head.Fact.Sequence != f.Sequence || head.Fact.Value != f.Value {
			return false, err
		}
	}
	return true, nil
}

// Collect consumes only the authorized ruleset. The caller has already
// verified the Git anchor by loading this pinned set, so reuse its project
// identity instead of starting a second series of Git processes.
func (s *Scene) Collect(ctx context.Context, db *store.Store, run string, scope domain.Scope, at time.Time, ref domain.TrustedRef, rules []domain.Rule, digests map[string]string) ([]domain.Fact, bool, error) {
	c := s.sources()
	c.Store = db
	c.Now = func() time.Time { return at }
	c.Proof.Root = ref.Root
	for _, r := range rules {
		if s.proof.Digest != "" && digests[r.ID] == s.proof.Digest {
			c.Proof.WatchPaths = r.WatchPaths
			break
		}
	}
	result, err := c.Collect(ctx, run, scope)
	if err != nil || result.Scope != scope {
		return nil, false, err
	}
	for _, f := range s.stamps() {
		status, err := db.IngestFactHead(ctx, store.FactHead{RunID: run, Fact: f, UpdatedAt: at})
		if err != nil || status == store.FactStale || status == store.FactConflict {
			return nil, false, err
		}
	}
	if ok, err := s.Current(ctx, db, run); err != nil || !ok {
		return nil, false, err
	}
	if s.ci.Withdrawn || s.workspace.Withdrawn {
		return nil, false, nil
	}
	project := domain.Fact{Scope: scope, Class: domain.Project, Field: "project", Stream: "git", Sequence: 1, Value: ref.RepoID, EvidenceRef: ref.Commit, OccurredAt: ref.SyncedAt, ReceivedAt: ref.SyncedAt}
	status, err := db.IngestFactHead(ctx, store.FactHead{RunID: run, Fact: project, UpdatedAt: at})
	if err != nil || status == store.FactConflict || status == store.FactStale {
		return nil, false, err
	}
	facts := []domain.Fact{project}
	seq := map[string]uint64{"ci": s.ci.Sequence, "workspace": s.workspace.Sequence, "runtime": s.workspace.Sequence, "proof": s.proof.Sequence}
	for _, f := range result.Facts {
		if !Known(f.Field) || seq[f.Stream] == 0 || f.Sequence != seq[f.Stream] {
			continue
		}
		if f.Stream == "ci" && f.EvidenceRef != s.ci.FailureRef {
			return nil, false, nil
		}
		facts = append(facts, f)
	}
	return facts, true, nil
}
