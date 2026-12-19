// Package domain holds the shared types. It has no dependency on any host SDK.
package domain

import "time"

const ProtocolVersion = 1

type Host string

const (
	HostDSH        Host = "dsh"
	HostCodex      Host = "codex"
	HostClaudeCode Host = "claude-code"
)

type Mode string

const (
	Off     Mode = "off"
	Observe Mode = "observe"
	Suggest Mode = "suggest"
)

// PrepareRequest contains lookup keys and preferences only. Trusted providers
// resolve the actual repository, evidence, current environment and permissions.
type PrepareRequest struct {
	Version    int    `json:"v"`
	Request    string `json:"request"`
	Host       Host   `json:"host"`
	Task       string `json:"task"`
	Attempt    uint64 `json:"attempt"`
	Epoch      uint64 `json:"epoch"`
	Repo       string `json:"repo"`
	Stage      string `json:"stage,omitempty"`
	FailureRef string `json:"failure_ref,omitempty"`
	Operation  string `json:"operation,omitempty"`
	Test       string `json:"test,omitempty"`
	Mode       Mode   `json:"mode"`
}

type Action string

const (
	Abstain Action = "abstain"
	Caution Action = "caution"
	Apply   Action = "apply"
)

type PrepareResponse struct {
	Version int    `json:"v"`
	Request string `json:"request"`
	Epoch   uint64 `json:"epoch"`
	Ruleset string `json:"ruleset"`
	Items   []Item `json:"items"`
}

// Item is a deliverable. Abstentions are stored as decisions only.
type Item struct {
	DecisionID  string   `json:"decision_id"`
	RuleID      string   `json:"rule_id"`
	Revision    uint64   `json:"revision"`
	Action      Action   `json:"action"`
	Reason      string   `json:"reason"`
	TTLMS       uint64   `json:"ttl_ms"`
	Missing     []string `json:"missing"`
	EvidenceRef string   `json:"evidence_ref"`
	Text        string   `json:"text"`
}

type EventKind string

const (
	Eligible        EventKind = "eligible"
	Retrieved       EventKind = "retrieved"
	Delivered       EventKind = "delivered"
	OutcomeObserved EventKind = "outcome_observed"
	Received        EventKind = "received"
	Exposed         EventKind = "exposed"
	Adopted         EventKind = "adopted"
	Invalidated     EventKind = "invalidated"
)

// Event is the interchange format for an individual event. Its source and
// allowed kind must be checked against local authority before persistence.
// ReceivedAt is always assigned locally, never supplied by a host.
type Event struct {
	Version     int       `json:"v"`
	Repo        string    `json:"repo"`
	Source      string    `json:"source"`
	EventID     string    `json:"event_id"`
	DecisionID  string    `json:"decision_id"`
	Kind        EventKind `json:"kind"`
	OccurredAt  time.Time `json:"occurred_at"`
	EvidenceRef string    `json:"evidence_ref,omitempty"`
}
