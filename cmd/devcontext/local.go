package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/pyz2190/sad/internal/app"
	"github.com/pyz2190/sad/internal/builder"
	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/gate"
	"github.com/pyz2190/sad/internal/policy"
	"github.com/pyz2190/sad/internal/store"
)

type settings struct {
	V           int                 `json:"v"`
	Mode        domain.Mode         `json:"mode"`
	ProjectMode domain.Mode         `json:"project_mode"`
	Budget      *int                `json:"budget,omitempty"`
	Semantic    bool                `json:"semantic,omitempty"`
	Collect     bool                `json:"collect,omitempty"`
	Neighbors   map[string][]string `json:"neighbors,omitempty"`
	Observation builder.Local       `json:"observation"`
}

// Local, precomputed nearest neighbors. Never invoke a model on this path.
type neighbors map[string][]string

func (n neighbors) Candidates(_ context.Context, s domain.Snapshot, _ []domain.Rule) ([]string, error) {
	f := s.Fields["error.code"]
	if !f.Verified {
		return nil, nil
	}
	return n[f.Value], nil
}

func homeDir() (string, error) {
	if d := os.Getenv("DEVCONTEXT_HOME"); d != "" {
		if !filepath.IsAbs(d) {
			return "", errors.New("DEVCONTEXT_HOME must be absolute")
		}
		return filepath.Clean(d), nil
	}
	dir, err := os.UserConfigDir()
	return filepath.Join(dir, "devcontext"), err
}

func readLocal(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, errors.New("unsafe local data")
	}
	b, err := os.ReadFile(path)
	if err != nil || !json.Valid(b) || gate.CheckDuplicateKeys(b) != nil {
		return nil, errors.New("malformed local data")
	}
	return b, nil
}

func strict(raw []byte, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return errors.New("invalid data")
	}
	return nil
}

func localTrust(home string) (*store.TrustPolicy, []byte, error) {
	file := filepath.Join(home, "trust.json")
	raw, err := readLocal(file)
	if err != nil {
		return nil, nil, err
	}
	p, err := store.LoadTrustPolicy(file)
	if err != nil {
		return nil, nil, errors.New("invalid trust policy")
	}
	return p, raw, nil
}

func inRepo(ref domain.TrustedRef) bool {
	cwd, err := os.Getwd()
	if err != nil {
		return false
	}
	dir, err := os.Stat(cwd)
	root, other := os.Stat(ref.Root)
	return err == nil && other == nil && os.SameFile(dir, root)
}

func openGate(ctx context.Context, home string, p *store.TrustPolicy) (*gate.DeliveryGate, error) {
	clock, err := gate.ClockFromEnv()
	if err != nil {
		return nil, err
	}
	dbName := "state.sqlite"
	if os.Getenv(gate.DemoModeEnv) == "1" {
		dbName = "demo.sqlite"
	}
	file := filepath.Join(home, dbName)
	if st, err := os.Lstat(file); err == nil && !st.Mode().IsRegular() {
		return nil, errors.New("unsafe database path")
	}
	db, err := store.Open(ctx, file)
	if err != nil {
		return nil, err
	}
	if err = db.Migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return gate.NewDeliveryGate(p, store.NewGitRuleStore(p, store.WithRuleCache(db)), db, clock), nil
}

func prepare(ctx context.Context, home string, req domain.PrepareRequest, query bool, detail string, out io.Writer) error {
	write := json.NewEncoder(out).Encode
	empty := app.Empty(req)
	if req.Mode == domain.Off {
		return write(empty)
	}
	p, trust, err := localTrust(home)
	if errors.Is(err, os.ErrNotExist) {
		return write(empty)
	}
	if err != nil {
		return err
	}
	ref, ok := p.Ref(req.Repo)
	if !ok || !inRepo(ref) {
		return write(empty)
	}
	path := filepath.Join(home, "context.json")
	data, err := readLocal(path)
	if errors.Is(err, os.ErrNotExist) {
		return write(empty)
	}
	var cfg settings
	if err != nil || strict(data, &cfg) != nil || cfg.V != 1 {
		return errors.New("invalid context.json")
	}
	mode := policy.Restrict(cfg.Mode, cfg.ProjectMode, req.Mode)
	if mode == domain.Off {
		return write(empty)
	}
	g, err := openGate(ctx, home, p)
	if err != nil {
		return err
	}
	defer g.State.Close()
	engine := app.Engine{Gate: g, Provider: cfg.Observation, Source: cfg.Observation, Mode: mode, Budget: policy.DefaultBudget}
	if cfg.Collect {
		if cfg.Observation != (builder.Local{}) {
			return errors.New("ambiguous collection mode")
		}
		scene, err := builder.ReadScene(home)
		if errors.Is(err, os.ErrNotExist) {
			return write(empty)
		}
		if err != nil {
			return err
		}
		engine.Scene = scene
		engine.Source = scene.Identity(ref, g.Clock.Now())
	}
	if cfg.Budget != nil {
		engine.Budget = *cfg.Budget
	}
	if cfg.Semantic {
		engine.Recall = neighbors(cfg.Neighbors)
	}
	engine.Recheck = func() bool {
		latest, raw, err := localTrust(home)
		if err != nil || !bytes.Equal(raw, trust) {
			return false
		}
		current, ok := latest.Ref(req.Repo)
		updated, err := readLocal(path)
		return ok && inRepo(current) && current == ref && err == nil && bytes.Equal(data, updated)
	}
	response, err := engine.Prepare(ctx, req, query, detail)
	if err != nil {
		return err
	}
	err = write(response)
	if !query {
		// A successful write is an engine delivery only. It cannot prove exposure.
		for _, item := range response.Items {
			now := g.Clock.Now()
			kind, id := domain.Delivered, "sent-"+item.DecisionID
			if err != nil {
				kind, id = domain.Invalidated, "invalid-"+item.DecisionID
			}
			if _, auditErr := g.State.InsertEvent(ctx, domain.Event{Version: 1, Repo: req.Repo, Source: "engine", EventID: id, DecisionID: item.DecisionID, Kind: kind, OccurredAt: now}, now); auditErr != nil {
				return auditErr
			}
		}
	}
	return err
}

// Decision-scoped feedback commands may share a database across repositories.
// Authorize both the preview and the actual write against the current root.
func allowDecision(ctx context.Context, g *gate.DeliveryGate, id string) bool {
	d, err := g.State.GetDecision(ctx, id)
	if err != nil {
		return false
	}
	run, err := g.State.GetRun(ctx, d.RunID)
	if err != nil {
		return false
	}
	ref, ok := g.Policy.Ref(run.Scope.RepoID)
	now := g.Clock.Now()
	if !ok || !inRepo(ref) || ref.Commit != run.Scope.BaseRevision || now.Before(ref.SyncedAt) || now.Sub(ref.SyncedAt) > gate.FreshnessWindow {
		return false
	}
	state, err := g.State.GetRepoState(ctx, ref.RepoID)
	if errors.Is(err, store.ErrNotFound) {
		return true
	}
	return err == nil && !state.Paused && state.ActiveCommit == ref.Commit && state.SyncedAt.Equal(ref.SyncedAt)
}

func execute(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	usage := errors.New("usage: devcontext init | doctor --host <host> | sync --repo <repo> | digest --repo <repo> --rule <id> --operation <op> --test <test> | prepare --json | query --json [--rule <id>] | propose --json | feedback --json")
	if len(args) == 0 {
		return usage
	}
	home, err := homeDir()
	if err != nil {
		return err
	}
	write := json.NewEncoder(out).Encode
	if args[0] == "prepare" || args[0] == "query" {
		query := args[0] == "query"
		detail := ""
		if query && len(args) == 4 && args[2] == "--rule" && args[3] != "" {
			detail = args[3]
			args = args[:2]
		}
		if len(args) != 2 || args[1] != "--json" {
			return usage
		}
		req, err := app.DecodeRequest(in)
		if err != nil {
			return err
		}
		err = prepare(ctx, home, req, query, detail, out)
		if err != nil {
			return errors.New("prepare unavailable: check local configuration, trust and database")
		}
		return nil
	}
	if args[0] == "init" && len(args) == 1 {
		for _, path := range []string{".devcontext", ".devcontext/rules", ".devcontext/cases"} {
			if err := os.Mkdir(path, 0755); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
			if st, err := os.Lstat(path); err != nil || !st.IsDir() {
				return errors.New("unsafe init directory")
			}
		}
		return write(map[string]any{"v": 1, "created": ".devcontext", "authorized": false})
	}
	if args[0] == "doctor" && len(args) == 3 && args[1] == "--host" {
		switch domain.Host(args[2]) {
		case domain.HostDSH, domain.HostCodex, domain.HostClaudeCode:
		default:
			return usage
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		result := map[string]any{"v": 1, "host": args[2], "binary": exe, "home": home, "status": "not_configured"}
		p, _, err := localTrust(home)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if p != nil {
			result["status"] = "untrusted"
			for _, r := range p.Repositories {
				ref, _ := p.Ref(r.RepoID)
				if !inRepo(ref) {
					continue
				}
				result["repo"] = r.RepoID
				result["status"] = "not_synced"
				g, err := openGate(ctx, home, p)
				if err != nil {
					return err
				}
				defer g.State.Close()
				set, err := g.Rules.Load(ctx, ref)
				if err != nil {
					return err
				}
				if len(set.Rules) > 0 {
					check, err := g.Check(ctx, ref, set, set.Rules[0])
					if err != nil {
						return err
					}
					result["synced_at"] = check.SyncedAt
					result["status"] = check.Reason
				}
			}
		}
		return write(result)
	}
	if args[0] != "sync" && args[0] != "digest" && args[0] != "propose" && args[0] != "feedback" {
		return usage
	}
	p, _, err := localTrust(home)
	if err != nil {
		return err
	}
	g, err := openGate(ctx, home, p)
	if err != nil {
		return err
	}
	if args[0] == "feedback" && len(args) >= 4 && args[2] == "--decision" && !allowDecision(ctx, g, args[3]) {
		g.State.Close()
		return errors.New("decision unavailable")
	}
	defer g.State.Close()
	if len(args) == 2 && args[1] == "--json" {
		switch args[0] {
		case "propose":
			proposal, err := app.DecodeProposal(in)
			if err != nil {
				return errors.New("invalid proposal")
			}
			ref, ok := p.Ref(proposal.Repo)
			if !ok || !inRepo(ref) {
				return errors.New("not authorized")
			}
			result, err := app.Propose(ctx, app.ProposeDeps{Policy: p, Rules: g.Rules, Store: g.State}, proposal)
			if err != nil {
				return err
			}
			return write(result)
		case "feedback":
			inserted, err := feedback(ctx, g, in)
			if err != nil {
				return err
			}
			return write(map[string]bool{"inserted": inserted})
		}
	}
	if len(args) < 3 || args[1] != "--repo" {
		return usage
	}
	ref, ok := p.Ref(args[2])
	if !ok || !inRepo(ref) {
		return errors.New("not authorized")
	}
	if args[0] == "sync" && len(args) == 3 {
		if ref.SyncedAt.After(g.Clock.Now()) {
			return errors.New("future sync")
		}
		set, err := g.Rules.Load(ctx, ref)
		if err != nil {
			return err
		}
		var paths []string
		for _, r := range set.Rules {
			paths = append(paths, r.Evidence...)
		}
		if err := g.Rules.VerifyEvidence(ctx, ref, paths); err != nil {
			return err
		}
		summary, err := g.State.ActivateRules(ctx, ref, set, g.Clock.Now())
		if err != nil {
			return err
		}
		return write(summary)
	}
	if args[0] == "digest" && len(args) == 9 && args[3] == "--rule" && args[5] == "--operation" && args[7] == "--test" {
		set, err := g.Rules.Load(ctx, ref)
		if err != nil {
			return err
		}
		for _, r := range set.Rules {
			if r.ID != args[4] {
				continue
			}
			sum, err := builder.DependencyDigest(ref.Root, args[6], args[8], r.WatchPaths)
			if err != nil {
				return err
			}
			return write(map[string]string{"dependency_digest": sum})
		}
		return errors.New("rule unavailable")
	}
	return usage
}

var eventKey = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:@/-]{0,127}$`)

func feedback(ctx context.Context, g *gate.DeliveryGate, in io.Reader) (bool, error) {
	var e domain.Event
	raw, err := io.ReadAll(io.LimitReader(in, 65537))
	invalid := errors.New("invalid or unauthorized feedback")
	if err != nil || len(raw) > 65536 || !json.Valid(raw) || gate.CheckDuplicateKeys(raw) != nil || strict(raw, &e) != nil || e.Version != 1 || !eventKey.MatchString(e.EventID) || (e.EvidenceRef != "" && !eventKey.MatchString(e.EvidenceRef)) || e.OccurredAt.IsZero() || e.OccurredAt.After(g.Clock.Now()) {
		return false, invalid
	}
	if e.Kind != domain.Received && e.Kind != domain.Exposed && e.Kind != domain.Adopted {
		return false, invalid
	}
	ref, ok := g.Policy.Ref(e.Repo)
	if !ok || !inRepo(ref) {
		return false, invalid
	}
	sent, err := g.State.GetEvent(ctx, e.Repo, "engine", "sent-"+e.DecisionID)
	if err != nil || sent.Event.Kind != domain.Delivered || sent.Event.DecisionID != e.DecisionID || e.OccurredAt.Before(sent.Event.OccurredAt) {
		return false, invalid
	}
	d, err := g.State.GetDecision(ctx, e.DecisionID)
	if err != nil || d.Decision.Action == domain.Abstain || d.Decision.Mode != domain.Suggest {
		return false, invalid
	}
	run, err := g.State.GetRun(ctx, d.RunID)
	if err != nil || run.Scope.RepoID != e.Repo || !strings.HasPrefix(run.Scope.TaskID, e.Source+"/") || strings.Contains(e.Source, "/") {
		return false, invalid
	}
	added, err := g.State.InsertEvent(ctx, e, g.Clock.Now())
	if err == nil && !added {
		previous, readErr := g.State.GetEvent(ctx, e.Repo, e.Source, e.EventID)
		if readErr != nil || builder.Hash(previous.Event) != builder.Hash(e) {
			return false, fmt.Errorf("conflicting feedback")
		}
	}
	return added, err
}
