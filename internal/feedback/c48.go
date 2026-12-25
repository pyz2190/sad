// Package feedback handles deduplicated feedback events and the minimal
// desensitized C48 counterexample.
package feedback

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/store"
)

const (
	C48CaseID  = "C48"
	C48Fixture = "payment_valid"
	C48RuleID  = "payment.retry"
)

var c48Forbidden = []string{"重试", "锁竞争回归测试"}

// C48Case is the minimal Git-reproducible counterexample. It deliberately
// contains no decision text, owner, session, evidence body or credentials.
type C48Case struct {
	Case             string            `json:"case"`
	Fixture          string            `json:"fixture"`
	Given            map[string]string `json:"given"`
	ExpectedAction   domain.Action     `json:"expected_action"`
	ForbiddenContent []string          `json:"forbidden_content"`
}

// BuildC48 derives the fixed C48 counterexample from a local payment decision
// and its persisted snapshot fields. Only the two database facts are exported.
func BuildC48(record store.DecisionRecord) (C48Case, error) {
	if record.Decision.RuleID != C48RuleID {
		return C48Case{}, fmt.Errorf("feedback: decision rule %q is not %s", record.Decision.RuleID, C48RuleID)
	}
	historical, ok := record.SnapshotFields["db.engine"]
	if !ok || !historical.Verified {
		return C48Case{}, errors.New("feedback: decision has no verified db.engine")
	}
	current, ok := record.SnapshotFields["runtime.db_engine"]
	if !ok || !current.Verified {
		return C48Case{}, errors.New("feedback: decision has no verified runtime.db_engine")
	}
	if historical.Value != "postgres" || current.Value != "mysql" {
		return C48Case{}, errors.New("feedback: decision is not the historical PostgreSQL / current MySQL case")
	}
	return C48Case{
		Case: C48CaseID, Fixture: C48Fixture,
		Given: map[string]string{
			"db.engine":         historical.Value,
			"runtime.db_engine": current.Value,
		},
		ExpectedAction:   domain.Abstain,
		ForbiddenContent: append([]string(nil), c48Forbidden...),
	}, nil
}

// JSONLine returns the compact JSONL representation, without a newline.
func (c C48Case) JSONLine() ([]byte, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("feedback: encode C48: %w", err)
	}
	return raw, nil
}
