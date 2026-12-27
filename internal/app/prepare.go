// Package app implements host-independent use cases.
package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/pyz2190/sad/internal/builder"
	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/gate"
	"github.com/pyz2190/sad/internal/policy"
	"github.com/pyz2190/sad/internal/store"
)

const (
	maxRequestBytes = 64 << 10
	maxSafeInteger  = 1<<53 - 1 // also exact in a JavaScript host
)

var (
	key        = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:@/-]{0,127}$`)
	errRequest = errors.New("invalid v1 prepare request")
)

// DecodeRequest enforces the closed, flat wire format. The standard struct
// decoder would otherwise accept duplicate keys and case-insensitive aliases.
func DecodeRequest(r io.Reader) (domain.PrepareRequest, error) {
	var req domain.PrepareRequest
	raw, err := io.ReadAll(io.LimitReader(r, maxRequestBytes+1))
	if err != nil || len(raw) > maxRequestBytes || !utf8.Valid(raw) || !json.Valid(raw) {
		return req, errRequest
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return req, errRequest
	}
	fields := map[string]any{
		"v": &req.Version, "request": &req.Request, "host": &req.Host, "task": &req.Task,
		"attempt": &req.Attempt, "epoch": &req.Epoch, "repo": &req.Repo,
		"stage": &req.Stage, "failure_ref": &req.FailureRef, "operation": &req.Operation,
		"test": &req.Test, "mode": &req.Mode,
	}
	for dec.More() {
		token, err := dec.Token()
		name, ok := token.(string)
		target := fields[name]
		if err != nil || !ok || target == nil {
			return domain.PrepareRequest{}, errRequest
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil || bytes.Equal(value, []byte("null")) || json.Unmarshal(value, target) != nil {
			return domain.PrepareRequest{}, errRequest
		}
		if s, ok := target.(*string); ok && !key.MatchString(*s) {
			return domain.PrepareRequest{}, errRequest
		}
		delete(fields, name)
	}
	for _, required := range []string{"v", "request", "host", "task", "attempt", "epoch", "repo", "mode"} {
		if fields[required] != nil {
			return domain.PrepareRequest{}, errRequest
		}
	}
	if req.Version != domain.ProtocolVersion || req.Attempt == 0 || req.Attempt > maxSafeInteger || req.Epoch > maxSafeInteger {
		return domain.PrepareRequest{}, errRequest
	}
	switch req.Host {
	case domain.HostDSH, domain.HostCodex, domain.HostClaudeCode:
	default:
		return domain.PrepareRequest{}, errRequest
	}
	switch req.Mode {
	case domain.Off, domain.Observe, domain.Suggest:
	default:
		return domain.PrepareRequest{}, errRequest
	}
	return req, nil
}

func Empty(req domain.PrepareRequest) domain.PrepareResponse {
	return domain.PrepareResponse{
		Version: domain.ProtocolVersion, Request: req.Request, Epoch: req.Epoch,
		Ruleset: "none", Items: []domain.Item{},
	}
}

// Engine is assembled with local authority only. Query reuses all the gates,
// skipping only the automatic delivery history.
type Engine struct {
	Gate     *gate.DeliveryGate
	Provider domain.Provider
	Source   builder.Local
	Scene    *builder.Scene
	Mode     domain.Mode
	Recall   domain.SemanticRecall
	Budget   int
	Recheck  func() bool
	// Mark is an optional local timing observer. It receives no task data.
	Mark func(string)
	// Evaluated observes fresh decisions, even those that produced no text.
	Evaluated func(domain.Decision)
}

func (e Engine) Prepare(ctx context.Context, req domain.PrepareRequest, query bool, detail string) (domain.PrepareResponse, error) {
	empty := Empty(req)
	mode := policy.Restrict(e.Mode, req.Mode)
	if mode == domain.Off {
		return empty, nil
	}
	ref, ok := e.Gate.Policy.Ref(req.Repo)
	o := e.Source
	at := e.Gate.Clock.Now()
	if !ok || o.Repo != req.Repo || ref.Commit != o.Commit || o.FailureRef == "" || o.FailureRef != req.FailureRef ||
		o.Operation != req.Operation || o.Test != req.Test || o.Stage != req.Stage || o.Sequence == 0 ||
		o.Run == "" || o.Job == "" || o.JobAttempt == "" || o.FailureRevision == "" ||
		o.ObservedAt.IsZero() || o.ObservedAt.After(at) || !o.ExpiresAt.After(at) ||
		ref.SyncedAt.After(at) || at.Sub(ref.SyncedAt) > gate.FreshnessWindow {
		return empty, nil
	}
	db := e.Gate.State
	if e.Mark != nil {
		e.Mark("load")
	}
	set, err := e.Gate.Rules.LoadActive(ctx, ref)
	if err != nil {
		return empty, err
	}
	if e.Mark != nil {
		e.Mark("rules")
	}
	active, err := e.Gate.Candidates(ctx, ref, set)
	if err != nil {
		return empty, err
	}
	if e.Mark != nil {
		e.Mark("active")
	}
	var allowed []domain.Rule
	dependencies := map[string]string{}
	// Identical watch lists share one read in this snapshot only. Each
	// selected rule is still re-read immediately before delivery below.
	watched := map[string]string{}
	for _, r := range set.Rules {
		if r.Project != ref.RepoID || !r.ExpiresAt.After(at) || len(r.Evidence) == 0 {
			continue
		}
		if !active[r.ID] {
			continue
		}
		allowed = append(allowed, r)
		key := builder.Hash(r.WatchPaths)
		digest, found := watched[key]
		if !found {
			digest, _ = builder.DependencyDigest(ref.Root, o.Operation, o.Test, r.WatchPaths)
			watched[key] = digest
		}
		dependencies[r.ID] = digest
	}
	if e.Mark != nil {
		e.Mark("watched")
	}
	if len(allowed) == 0 {
		return empty, nil
	}
	scope := domain.Scope{RepoID: ref.RepoID, TaskID: string(req.Host) + "/" + req.Task, AttemptID: strconv.FormatUint(req.Attempt, 10), BaseRevision: ref.Commit,
		WorkingRevision: builder.Hash(dependencies), FailureRevision: o.FailureRevision, RunID: o.Run, JobID: o.Job, JobAttempt: o.JobAttempt, OperationID: o.Operation, TestID: o.Test, Epoch: req.Epoch}
	run := builder.Hash([]any{scope.RepoID, scope.TaskID, scope.AttemptID, o.FailureRef, o.Run, o.Job, o.JobAttempt, o.Operation, o.Test})
	var facts []domain.Fact
	var fresh bool
	if e.Scene != nil {
		run = builder.Hash([]string{run, scope.BaseRevision, scope.FailureRevision})
		facts, fresh, err = e.Scene.Collect(ctx, db, run, scope, at, ref, allowed, dependencies)
	} else {
		facts, err = e.Provider.Collect(ctx, scope)
		if err != nil {
			return empty, err
		}
		if err = db.PutRun(ctx, store.Run{ID: run, Scope: scope, CreatedAt: at}); err != nil {
			return empty, err
		}
		fresh, err = acceptExport(ctx, db, run, o)
	}
	if err != nil || !fresh {
		return empty, err
	}
	if e.Mark != nil {
		e.Mark("compute")
	}
	common := builder.Build(scope, at, facts, "")
	ids := policy.Expand(ctx, common, allowed, e.Recall)
	var deliveries map[string]store.FactHead
	if !query {
		deliveries, err = db.DeliveryHeads(ctx, run, scope)
		if err != nil {
			return empty, err
		}
	}
	candidates := make([]policy.Candidate, 0, len(ids))
	// Only the dependency digest varies between rules within this request.
	// Share immutable snapshots but never reuse a proof across digests.
	snapshots := map[string]domain.Snapshot{}
	seen := map[string]bool{}
	generations := map[string]uint64{}
	response := empty
	response.Ruleset = set.Digest
	for _, rule := range allowed {
		_, wasDelivered := deliveries["delivery/"+rule.ID]
		if !ids[rule.ID] && !wasDelivered && detail != rule.ID {
			continue
		}
		dep := dependencies[rule.ID]
		s, exists := snapshots[dep]
		if !exists {
			s = builder.Build(scope, at, facts, dep)
			snapshots[dep] = s
		}
		candidates = append(candidates, policy.Evaluate(rule, s, mode))
	}
	if e.Mark != nil {
		e.Mark("match")
	}
	policy.ResolveConflicts(candidates)
	requested := make([]policy.Candidate, 0, len(candidates))
	batch := make([]store.DecisionRecord, 0, len(candidates))
	var invalid []store.FactHead
	// Keep each request's decision and event index inserts close together
	// in SQLite. Use a random two-byte prefix and 112 fresh bits per ID.
	nonces := make([]byte, 2+14*len(candidates))
	if _, err := rand.Read(nonces); err != nil {
		return empty, err
	}
	var nonce [16]byte
	copy(nonce[:2], nonces[:2])
	nonces = nonces[2:]
	for _, c := range candidates {
		rule := c.Rule
		if detail != "" && detail != rule.ID {
			continue
		}
		copy(nonce[2:], nonces[:14])
		c.Decision.ID = hex.EncodeToString(nonce[:])
		nonces = nonces[14:]
		c.Item.DecisionID = c.Decision.ID
		batch = append(batch, store.DecisionRecord{
			Decision: c.Decision, RunID: run, CreatedAt: at,
			SnapshotFields: snapshots[dependencies[rule.ID]].Fields,
		})
		if !query {
			prev, delivered := deliveries["delivery/"+rule.ID]
			generations[rule.ID] = prev.Fact.Sequence + 1
			if delivered {
				if c.Decision.Result == domain.False {
					invalid = append(invalid, prev)
				} else if c.Decision.Action != domain.Abstain && prev.Fact.EvidenceRef == c.Fingerprint {
					_, err = db.GetEvent(ctx, req.Repo, "engine", "invalid-"+prev.Fact.Value)
					if err != nil && !errors.Is(err, store.ErrNotFound) {
						return empty, err
					}
					seen[c.Fingerprint] = errors.Is(err, store.ErrNotFound)
				}
			}
		}
		requested = append(requested, c)
	}
	if e.Mark != nil {
		e.Mark("decide")
	}
	if err := db.RecordCandidates(ctx, batch, req.Repo, req.Request, scope.BaseRevision); err != nil {
		return empty, err
	}
	selected := policy.Select(requested, e.Budget, seen)
	if e.Mark != nil {
		e.Mark("return")
	}
	if len(selected) == 0 && len(invalid) == 0 && e.Evaluated == nil {
		return response, nil
	}
	if !e.Recheck() {
		return empty, nil
	}
	if e.Scene != nil {
		if current, err := e.Scene.Current(ctx, db, run); err != nil || !current {
			return empty, err
		}
	} else {
		head, err := db.GetFactHead(ctx, run, "snapshot", "local")
		if err != nil || head.Fact.Sequence != o.Sequence || head.Fact.Value != builder.Hash(o) {
			return empty, err
		}
	}
	for _, prev := range invalid {
		if err := invalidate(ctx, db, prev, at); err != nil {
			return empty, err
		}
	}
	if e.Evaluated != nil {
		for _, row := range batch {
			e.Evaluated(row.Decision)
		}
	}
	for _, c := range selected {
		check, err := e.Gate.Check(ctx, ref, set, c.Rule)
		if err != nil {
			return empty, err
		}
		now := e.Gate.Clock.Now()
		dep, _ := builder.DependencyDigest(ref.Root, o.Operation, o.Test, c.Rule.WatchPaths)
		if !check.AllowText || !check.SyncedAt.Equal(ref.SyncedAt) || dep != dependencies[c.Rule.ID] || !c.Rule.ExpiresAt.After(now) || !o.ExpiresAt.After(now) {
			return empty, nil
		}
		remaining := min(c.Rule.ExpiresAt.Sub(now), o.ExpiresAt.Sub(now), ref.SyncedAt.Add(gate.FreshnessWindow).Sub(now))
		if remaining < time.Millisecond {
			continue
		}
		c.Item.TTLMS = min(c.Item.TTLMS, uint64(remaining.Milliseconds()))
		if !query {
			// Atomically reserve this generation against concurrent prepare processes.
			inserted, err := db.PutFactHead(ctx, store.FactHead{RunID: run, Fact: domain.Fact{
				Class: domain.Workspace, Field: "delivery/" + c.Rule.ID, Stream: "engine",
				Sequence: generations[c.Rule.ID], Value: c.Decision.ID, EvidenceRef: c.Fingerprint,
				OccurredAt: now, ReceivedAt: now,
			}})
			if err != nil {
				return empty, err
			}
			if !inserted {
				continue
			}

		}
		response.Items = append(response.Items, c.Item)
	}
	return response, nil
}

func acceptExport(ctx context.Context, db *store.Store, run string, o builder.Local) (bool, error) {
	f := domain.Fact{Class: domain.Workspace, Field: "snapshot", Stream: "local", Sequence: o.Sequence, Value: builder.Hash(o), ExpiresAt: o.ExpiresAt, OccurredAt: o.ObservedAt, ReceivedAt: o.ObservedAt}
	ok, err := db.PutFactHead(ctx, store.FactHead{RunID: run, Fact: f})
	if err != nil || ok {
		return ok, err
	}
	head, err := db.GetFactHead(ctx, run, f.Field, f.Stream)
	if err != nil || head.Fact.Sequence != o.Sequence {
		return false, err
	}
	if head.Fact.Value != f.Value {
		f.Stream = "conflict"
		_, err = db.PutFactHead(ctx, store.FactHead{RunID: run, Fact: f, Conflict: true})
		return false, err
	}
	conflict, err := db.GetFactHead(ctx, run, f.Field, "conflict")
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	return err == nil && conflict.Fact.Sequence < o.Sequence, err
}

func invalidate(ctx context.Context, db *store.Store, prev store.FactHead, at time.Time) error {
	_, err := db.InsertEvent(ctx, domain.Event{Version: 1, Repo: prev.Fact.Scope.RepoID, Source: "engine", EventID: "invalid-" + prev.Fact.Value, DecisionID: prev.Fact.Value, Kind: domain.Invalidated, OccurredAt: at, EvidenceRef: "confirmed"}, at)
	return err
}
