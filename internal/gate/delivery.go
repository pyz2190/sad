package gate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/store"
)

// FreshnessWindow is how long a trusted sync remains fully deliverable.
// A sync age strictly greater than this window allows preview only.
const FreshnessWindow = 24 * time.Hour

const (
	// DemoModeEnv opts a process into the isolated demo clock. The formal
	// trust checks never read either demo variable.
	DemoModeEnv = "DEVCONTEXT_DEMO"
	// DemoNowEnv is an RFC3339 logical time, used only when DemoModeEnv is 1.
	DemoNowEnv = "DEVCONTEXT_DEMO_NOW"
)

// Clock supplies the current time for freshness decisions.
type Clock interface {
	Now() time.Time
}

// SystemClock is the production clock.
type SystemClock struct{}

// Now returns the current UTC time.
func (SystemClock) Now() time.Time { return time.Now().UTC() }

// FixedClock is a logical clock for tests and isolated demos.
type FixedClock struct{ Time time.Time }

// Now returns the fixed UTC time.
func (c FixedClock) Now() time.Time { return c.Time.UTC() }

// ClockFromEnv returns a fixed demo clock only when explicitly opted in.
// Setting DEVCONTEXT_DEMO_NOW without DEVCONTEXT_DEMO=1 is an error. The
// returned clock is never used by GitRuleStore's trust checks.
func ClockFromEnv() (Clock, error) {
	raw := os.Getenv(DemoNowEnv)
	if raw == "" {
		return SystemClock{}, nil
	}
	if os.Getenv(DemoModeEnv) != "1" {
		return nil, fmt.Errorf("gate: %s requires %s=1", DemoNowEnv, DemoModeEnv)
	}
	now, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, fmt.Errorf("gate: invalid %s: %w", DemoNowEnv, err)
	}
	return FixedClock{Time: now.UTC()}, nil
}

// DeliveryStatus is the allowed delivery level for a rule.
type DeliveryStatus string

const (
	DeliveryAllowed     DeliveryStatus = "deliverable"
	DeliveryPreviewOnly DeliveryStatus = "preview_only"
	DeliveryBlocked     DeliveryStatus = "blocked"
)

const (
	DeliveryReasonOK         = "ok"
	DeliveryReasonPaused     = "paused"
	DeliveryReasonRevoked    = "revoked"
	DeliveryReasonNotSynced  = "not_synced"
	DeliveryReasonNotActive  = "not_active"
	DeliveryReasonNotCurrent = "not_current"
	DeliveryReasonStaleSync  = "stale_sync"
)

// DeliveryDecision says whether rule text may be delivered, only previewed,
// or must be blocked. AllowPreview permits showing non-deliverable preview
// material; only DeliveryAllowed sets AllowText.
type DeliveryDecision struct {
	Status        DeliveryStatus `json:"status"`
	Reason        string         `json:"reason"`
	AllowText     bool           `json:"allow_text"`
	AllowPreview  bool           `json:"allow_preview"`
	RuleID        string         `json:"rule_id,omitempty"`
	Revision      uint64         `json:"revision,omitempty"`
	RuleDigest    string         `json:"rule_digest,omitempty"`
	RulesetDigest string         `json:"ruleset_digest,omitempty"`
	ActiveCommit  string         `json:"active_commit,omitempty"`
	SyncedAt      time.Time      `json:"synced_at,omitempty"`
	Age           time.Duration  `json:"age"`
}

// DeliveryGate owns sync activation and per-rule delivery decisions.
type DeliveryGate struct {
	Policy *store.TrustPolicy
	Rules  *store.GitRuleStore
	State  *store.Store
	Clock  Clock
}

// NewDeliveryGate creates a delivery gate. A nil clock means SystemClock.
func NewDeliveryGate(policy *store.TrustPolicy, rules *store.GitRuleStore, state *store.Store, clock Clock) *DeliveryGate {
	if clock == nil {
		clock = SystemClock{}
	}
	return &DeliveryGate{Policy: policy, Rules: rules, State: state, Clock: clock}
}

// NewDeliveryGateFromEnv reads the explicitly opted-in demo clock.
func NewDeliveryGateFromEnv(policy *store.TrustPolicy, rules *store.GitRuleStore, state *store.Store) (*DeliveryGate, error) {
	clock, err := ClockFromEnv()
	if err != nil {
		return nil, err
	}
	return NewDeliveryGate(policy, rules, state, clock), nil
}

func (g *DeliveryGate) now() time.Time {
	if g.Clock == nil {
		return time.Now().UTC()
	}
	return g.Clock.Now().UTC()
}

// SyncResult reports a successful atomic activation.
type SyncResult struct {
	Ref           domain.TrustedRef
	RulesetDigest string
	Active        int
	Revoked       int
}

// Sync loads the current trusted commit, then atomically activates its rule
// set. Trust failures, corrupt indexes that cannot be rebuilt, or activation
// errors leave the previous state untouched.
func (g *DeliveryGate) Sync(ctx context.Context, repoID string) (SyncResult, error) {
	if g.Policy == nil || g.Rules == nil || g.State == nil {
		return SyncResult{}, errors.New("gate: delivery sync needs policy, rule store and state store")
	}
	ref, ok := g.Policy.Ref(repoID)
	if !ok {
		return SyncResult{}, fmt.Errorf("gate: repository %q is not trusted", repoID)
	}
	set, err := g.Rules.Load(ctx, ref)
	if err != nil {
		return SyncResult{}, err
	}
	summary, err := g.State.ActivateRules(ctx, ref, set, g.now())
	if err != nil {
		return SyncResult{}, err
	}
	return SyncResult{
		Ref: ref, RulesetDigest: set.Digest, Active: summary.Active, Revoked: summary.Revoked,
	}, nil
}

// Check evaluates pause, active revision, current trusted commit and 24-hour
// freshness for one rule. A stale sync allows preview only; pause, revocation
// and inactive state block both text and preview.
func (g *DeliveryGate) Check(ctx context.Context, ref domain.TrustedRef, set domain.RuleSet, rule domain.Rule) (DeliveryDecision, error) {
	if g.State == nil {
		return DeliveryDecision{}, errors.New("gate: delivery check needs a state store")
	}
	state, err := g.State.GetRepoState(ctx, ref.RepoID)
	return g.evaluate(ref, set, rule, state, err, func() (store.RuleState, error) { return g.State.GetActiveRule(ctx, ref.RepoID, rule.ID) })
}

// Candidates shares a read of activation metadata across the initial filter.
// Check still reads current state independently immediately before each delivery.
func (g *DeliveryGate) Candidates(ctx context.Context, ref domain.TrustedRef, set domain.RuleSet) (map[string]bool, error) {
	state, err := g.State.GetRepoState(ctx, ref.RepoID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := g.State.ListRuleStates(ctx, ref.RepoID)
	if err != nil {
		return nil, err
	}
	active := make(map[string]store.RuleState)
	for _, r := range rows {
		if r.State == store.RuleActive {
			active[r.RuleID] = r
		}
	}
	allowed := make(map[string]bool)
	for _, rule := range set.Rules {
		d, err := g.evaluate(ref, set, rule, state, nil, func() (store.RuleState, error) { return active[rule.ID], nil })
		if err != nil {
			return nil, err
		}
		allowed[rule.ID] = d.AllowText && d.SyncedAt.Equal(ref.SyncedAt)
	}
	return allowed, nil
}

func (g *DeliveryGate) evaluate(ref domain.TrustedRef, set domain.RuleSet, rule domain.Rule, state store.RepoState, err error, lookup func() (store.RuleState, error)) (DeliveryDecision, error) {
	decision := DeliveryDecision{
		RuleID: rule.ID, Revision: rule.Revision, RuleDigest: rule.Digest,
		RulesetDigest: set.Digest,
	}
	if errors.Is(err, store.ErrNotFound) {
		decision.Status = DeliveryBlocked
		decision.Reason = DeliveryReasonNotSynced
		return decision, nil
	}
	if err != nil {
		return DeliveryDecision{}, err
	}
	decision.ActiveCommit = state.ActiveCommit
	decision.SyncedAt = state.SyncedAt
	decision.Age = g.now().Sub(state.SyncedAt)

	if state.Paused {
		decision.Status = DeliveryBlocked
		decision.Reason = DeliveryReasonPaused
		return decision, nil
	}
	if g.Policy != nil {
		current, ok := g.Policy.Ref(ref.RepoID)
		if !ok || current.Commit != ref.Commit {
			decision.Status = DeliveryBlocked
			decision.Reason = DeliveryReasonNotCurrent
			return decision, nil
		}
	}
	if state.ActiveCommit != ref.Commit || state.RulesetDigest != set.Digest {
		decision.Status = DeliveryBlocked
		decision.Reason = DeliveryReasonNotActive
		return decision, nil
	}
	active, err := lookup()
	if errors.Is(err, store.ErrNotFound) {
		decision.Status = DeliveryBlocked
		decision.Reason = DeliveryReasonRevoked
		return decision, nil
	}
	if err != nil {
		return DeliveryDecision{}, err
	}
	if active.State != store.RuleActive || active.Revision != rule.Revision || active.RuleDigest != rule.Digest {
		decision.Status = DeliveryBlocked
		decision.Reason = DeliveryReasonRevoked
		return decision, nil
	}
	if state.SyncedAt.IsZero() {
		decision.Status = DeliveryBlocked
		decision.Reason = DeliveryReasonNotSynced
		return decision, nil
	}
	if decision.Age > FreshnessWindow {
		decision.Status = DeliveryPreviewOnly
		decision.Reason = DeliveryReasonStaleSync
		decision.AllowPreview = true
		return decision, nil
	}
	decision.Status = DeliveryAllowed
	decision.Reason = DeliveryReasonOK
	decision.AllowText = true
	decision.AllowPreview = true
	return decision, nil
}
