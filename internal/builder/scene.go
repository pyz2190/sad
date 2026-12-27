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
	home       string
	hasCI      bool
	hasTestRun bool
	ci         providers.CIObservation
	testRun    providers.TestRunObservation
	workspace  providers.WorkspaceObservation
	proof      providers.ProofObservation
}

func ReadScene(home string) (*Scene, error) {
	s := &Scene{home: home}
	c := s.sources()
	var err error
	if s.ci, err = c.CI.Read(); err == nil {
		s.hasCI = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if s.testRun, err = c.TestRun.Read(); err == nil {
		s.hasTestRun = true
	} else if !errors.Is(err, os.ErrNotExist) {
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
		TestRun:   &providers.TestRunProvider{File: filepath.Join(s.home, "testrun.json")},
		Workspace: &providers.WorkspaceProvider{File: filepath.Join(s.home, "workspace.json")},
		Proof:     &providers.ProofProvider{File: filepath.Join(s.home, "proof.json")},
	}
}

// Identity supplies only the keys and time limit needed to authorize the run.
// All values used in matching are read from the collector's persisted heads.
func (s *Scene) Identity(ref domain.TrustedRef, now time.Time) Local {
	w, p := s.workspace, s.proof
	if w.ObservedAt.After(now) {
		return Local{}
	}
	var base Local
	var expires time.Time
	if s.hasCI {
		ci := s.ci
		if ci.Repo != w.Repo || ci.Operation != w.Operation || ci.Test != w.Test || ci.ObservedAt.After(now) {
			return Local{}
		}
		expires = ci.ExpiresAt
		base = Local{Repo: ci.Repo, Commit: ref.Commit, FailureRef: ci.FailureRef, FailureRevision: ci.FailureRevision,
			Run: ci.RunID, Job: ci.JobID, JobAttempt: ci.JobAttempt, Operation: ci.Operation, Test: ci.Test,
			Stage: w.Stage, Sequence: ci.Sequence, ObservedAt: ci.ObservedAt}
		if s.hasTestRun {
			tr := s.testRun
			if tr.Repo != ci.Repo || tr.Operation != ci.Operation || tr.Test != ci.Test || tr.ObservedAt.After(now) {
				return Local{}
			}
			if tr.ExpiresAt.Before(expires) {
				expires = tr.ExpiresAt
			}
		}
	} else if s.hasTestRun {
		tr := s.testRun
		if tr.Repo != w.Repo || tr.Operation != w.Operation || tr.Test != w.Test || tr.ObservedAt.After(now) {
			return Local{}
		}
		expires = tr.ExpiresAt
		base = Local{Repo: tr.Repo, Commit: ref.Commit, FailureRef: tr.FailureRef, FailureRevision: tr.FailureRevision,
			Run: "local", Job: tr.Framework, JobAttempt: "1", Operation: tr.Operation, Test: tr.Test,
			Stage: w.Stage, Sequence: tr.Sequence, ObservedAt: tr.ObservedAt}
	} else {
		// Workspace-only mode: never fabricate CI or exception/traceback facts.
		expires = w.ExpiresAt
		base = Local{Repo: w.Repo, Commit: ref.Commit, FailureRef: "workspace-state", FailureRevision: ref.Commit,
			Run: "workspace", Job: "workspace", JobAttempt: "1", Operation: w.Operation, Test: w.Test,
			Stage: w.Stage, Sequence: w.Sequence, ObservedAt: w.ObservedAt}
	}
	if w.ExpiresAt.Before(expires) {
		expires = w.ExpiresAt
	}
	if p.Sequence != 0 {
		if p.Repo != base.Repo || p.Operation != base.Operation || p.Test != base.Test || p.ObservedAt.After(now) {
			return Local{}
		}
		if p.ExpiresAt.After(now) && p.ExpiresAt.Before(expires) {
			expires = p.ExpiresAt
		}
	}
	base.ExpiresAt = expires
	return base
}

// Track the complete export as well as each individual field. A newer file
// can omit a previously present value, even though its old field head remains.
func (s *Scene) stamps() []domain.Fact {
	makeStamp := func(class domain.FactClass, stream string, seq uint64, data any) domain.Fact {
		return domain.Fact{Class: class, Field: "snapshot", Stream: stream, Sequence: seq, Value: Hash(data)}
	}
	var stamps []domain.Fact
	if s.hasCI {
		stamps = append(stamps, makeStamp(domain.Failure, "ci", s.ci.Sequence, s.ci))
	}
	if s.hasTestRun {
		stamps = append(stamps, makeStamp(domain.Failure, "test_runner", s.testRun.Sequence, s.testRun))
	}
	stamps = append(stamps, makeStamp(domain.Workspace, "workspace", s.workspace.Sequence, s.workspace))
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
	project := domain.Fact{Scope: scope, Class: domain.Project, Field: "project", Stream: "git", Sequence: 1, Value: ref.RepoID, EvidenceRef: ref.Commit, OccurredAt: ref.SyncedAt, ReceivedAt: ref.SyncedAt}
	markers := append(s.stamps(), project)
	result, err := c.CollectWithMarkers(ctx, run, scope, markers)
	if err != nil || result.Scope != scope {
		return nil, false, err
	}
	for _, outcome := range result.Outcomes[:len(markers)] {
		if outcome.Result == store.FactStale || outcome.Result == store.FactConflict {
			return nil, false, nil
		}
	}
	if ok, err := s.Current(ctx, db, run); err != nil || !ok {
		return nil, false, err
	}
	if (s.hasCI && s.ci.Withdrawn) || (!s.hasCI && s.hasTestRun && s.testRun.Withdrawn) || s.workspace.Withdrawn {
		return nil, false, nil
	}
	facts := []domain.Fact{project}
	seq := map[string]uint64{"workspace": s.workspace.Sequence, "runtime": s.workspace.Sequence, "proof": s.proof.Sequence}
	if s.hasCI {
		seq["ci"] = s.ci.Sequence
	}
	if s.hasTestRun {
		seq["test_runner"] = s.testRun.Sequence
	}
	for _, f := range result.Facts {
		if !Known(f.Field) || seq[f.Stream] == 0 || f.Sequence != seq[f.Stream] {
			continue
		}
		if f.Stream == "ci" && f.EvidenceRef != s.ci.FailureRef {
			return nil, false, nil
		}
		if f.Stream == "test_runner" && f.EvidenceRef != s.testRun.FailureRef {
			return nil, false, nil
		}
		facts = append(facts, f)
	}
	return facts, true, nil
}
