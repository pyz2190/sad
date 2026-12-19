package domain

import "context"

// Revision is an isolated comparison, never an activation request.
type Revision struct {
	RepoID, BaseCommit, HeadCommit string
}

type Case struct {
	ID               string            `json:"case"`
	Fixture          string            `json:"fixture"`
	Given            map[string]string `json:"given"`
	ExpectedAction   Action            `json:"expected_action"`
	ForbiddenContent []string          `json:"forbidden_content"`
}

type Suite struct {
	ID, Digest string
	Cases      []Case
}

type Status string

const (
	Pass         Status = "PASS"
	Fail         Status = "FAIL"
	Invalid      Status = "INVALID"
	Inconclusive Status = "INCONCLUSIVE"
	NotRun       Status = "NOT_RUN"
)

type Finding struct {
	CaseID, Reason   string
	Expected, Actual Action
}

type Report struct {
	Revision                                   Revision
	RulesetDigest, SuiteDigest, CheckerVersion string
	L1, L2, L3                                 Status
	Findings                                   []Finding
	EvidenceRefs                               []string
}

type Evaluator interface {
	Check(context.Context, Revision, Suite) (Report, error)
}
