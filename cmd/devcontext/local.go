package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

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
	if !json.Valid(raw) || gate.CheckDuplicateKeys(raw) != nil {
		return errors.New("invalid JSON")
	}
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

func prepare(ctx context.Context, home string, req domain.PrepareRequest, query bool, detail string, out io.Writer, history []string, control io.Writer) error {
	start := time.Now()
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
	evaluated := map[string]domain.Decision{}
	if len(history) > 0 {
		engine.Evaluated = func(d domain.Decision) { evaluated[d.RuleDigest] = d }
	}
	if len(history) == 0 && os.Getenv("DEVCONTEXT_TIMING") == "1" {
		marks := map[string]int64{}
		engine.Mark = func(name string) { marks[name] = time.Since(start).Microseconds() }
		defer func() { engine.Mark("end"); _ = json.NewEncoder(os.Stderr).Encode(marks) }()
	}
	if cfg.Collect {
		if cfg.Observation != (builder.Local{}) {
			return errors.New("ambiguous collection mode")
		}
		scene, err := builder.ReadScene(home)
		if errors.Is(err, os.ErrNotExist) {
			if len(history) > 0 {
				if err := historyReceipt(ctx, g, req, history, nil, empty, control); err != nil {
					return err
				}
			}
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
	if len(history) > 0 && engine.Recheck() {
		if err := historyReceipt(ctx, g, req, history, evaluated, response, control); err != nil {
			return err
		}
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
	if len(args) > 0 && args[0] == "check" {
		return check(ctx, args[1:], out, os.Stderr)
	}
	usage := errors.New("usage: devcontext init | doctor --host <host> | sync|pause|resume --repo <repo> | draft <action> --repo <repo> | collect ci|workspace|proof --repo <repo> | audit summary|trace|record|queue --repo <repo> | digest --repo <repo> --rule <id> --operation <op> --test <test> | prepare --json | query --json [--rule <id>] | propose --json | feedback --json [--replay] | feedback --preview --decision <id> | feedback --confirm --decision <id> --out <path>")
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
		var history []string
		if !query && len(args) == 4 && args[2] == "--history" {
			history, err = parseHistory(args[3])
			if err != nil {
				return err
			}
			args = args[:2]
		}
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
		if len(history) > 0 && req.Host != domain.HostDSH {
			return usage
		}
		err = prepare(ctx, home, req, query, detail, out, history, os.Stderr)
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
	if args[0] != "collect" && args[0] != "draft" && args[0] != "audit" && args[0] != "pause" && args[0] != "resume" && args[0] != "sync" && args[0] != "digest" && args[0] != "propose" && args[0] != "feedback" {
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
	switch args[0] {
	case "draft":
		return draftCommand(ctx, home, g, args[1:], in, out)
	case "audit":
		return auditCommand(ctx, g, args[1:], out)
	case "collect":
		return collectCommand(ctx, home, g, args[1:], out)
	}
	if args[0] == "feedback" {
		switch {
		case len(args) == 2 && args[1] == "--json":
			return recordFeedback(ctx, g, in, out, false)
		case len(args) == 3 && args[1] == "--json" && args[2] == "--replay":
			return recordFeedback(ctx, g, in, out, true)
		case len(args) == 4 && args[1] == "--preview" && args[2] == "--decision":
			preview, err := app.PreviewC48(ctx, g.State, args[3])
			if err != nil {
				return err
			}
			return write(preview.Case)
		case len(args) == 6 && args[1] == "--confirm" && args[2] == "--decision" && args[4] == "--out":
			if err := app.ConfirmExportC48(ctx, g.State, args[3], args[5], true); err != nil {
				return err
			}
			return write(map[string]any{"exported": true, "decision": args[3], "path": args[5]})
		default:
			return usage
		}
	}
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
		}
	}
	if len(args) < 3 || args[1] != "--repo" {
		return usage
	}
	ref, ok := p.Ref(args[2])
	if !ok || !inRepo(ref) {
		return errors.New("not authorized")
	}
	if (args[0] == "pause" || args[0] == "resume") && len(args) == 3 {
		paused := args[0] == "pause"
		if err := g.State.SetPaused(ctx, ref.RepoID, paused); err != nil {
			return err
		}
		if err := notifyDeliveryChange(home); err != nil {
			return err
		}
		return write(map[string]any{"repo": ref.RepoID, "paused": paused})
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
		if err := notifyDeliveryChange(home); err != nil {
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

func recordFeedback(ctx context.Context, g *gate.DeliveryGate, in io.Reader, out io.Writer, replay bool) error {
	event, err := app.DecodeFeedback(in)
	if err != nil {
		return err
	}
	if event.Kind == domain.Adopted && !replay {
		ref, ok := g.Policy.Ref(event.Repo)
		if !ok || event.EvidenceRef == "" || !allowDecision(ctx, g, event.DecisionID) || g.Rules.VerifyEvidence(ctx, ref, []string{event.EvidenceRef}) != nil {
			return errors.New("verified adoption evidence required")
		}
	}
	result, err := app.RecordFeedback(ctx, app.FeedbackDeps{Gate: g, InRepo: inRepo}, event, replay)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(map[string]bool{"inserted": result.Inserted})
}
