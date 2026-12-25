package providers

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

// WorkspaceObservation is one complete current-workspace observation. It is
// intentionally separate from CIObservation: runtime.db_engine never replaces
// the historical db.engine.
type WorkspaceObservation struct {
	Version         int       `json:"v"`
	Repo            string    `json:"repo"`
	Operation       string    `json:"operation"`
	Test            string    `json:"test"`
	RuntimeDBEngine string    `json:"runtime_db_engine"`
	Path            string    `json:"path"`
	Stage           string    `json:"stage"`
	Sequence        uint64    `json:"sequence"`
	ObservedAt      time.Time `json:"observed_at"`
	ExpiresAt       time.Time `json:"expires_at"`
	Withdrawn       bool      `json:"withdrawn"`
}

// WorkspaceProvider reads the current workspace observation file. File is
// optional; when empty it defaults to <Root>/.devcontext/workspace.json.
type WorkspaceProvider struct {
	Root string
	File string
}

func (p WorkspaceProvider) path() string {
	if p.File != "" {
		return p.File
	}
	return filepath.Join(p.Root, ".devcontext", "workspace.json")
}

// Read loads and validates the workspace observation.
func (p WorkspaceProvider) Read() (WorkspaceObservation, error) {
	path := p.path()
	if path == "" {
		return WorkspaceObservation{}, errors.New("providers: workspace observation path is empty")
	}
	var observation WorkspaceObservation
	if err := readStrictFile(path, &observation); err != nil {
		return WorkspaceObservation{}, err
	}
	if observation.Version != 1 {
		return WorkspaceObservation{}, fmt.Errorf("providers: unsupported workspace observation version %d", observation.Version)
	}
	if observation.Repo == "" || observation.Operation == "" || observation.Test == "" {
		return WorkspaceObservation{}, errors.New("providers: workspace observation is missing identity fields")
	}
	if observation.Sequence == 0 {
		return WorkspaceObservation{}, errors.New("providers: workspace observation sequence must be positive")
	}
	if observation.ObservedAt.IsZero() || observation.ExpiresAt.IsZero() ||
		!observation.ExpiresAt.After(observation.ObservedAt) {
		return WorkspaceObservation{}, errors.New("providers: workspace observation has invalid timestamps")
	}
	return observation, nil
}

func (o WorkspaceObservation) matches(scope domain.Scope) bool {
	return o.Repo == scope.RepoID && o.Operation == scope.OperationID && o.Test == scope.TestID
}

func validRepoPath(path string) bool {
	if path == "" || path == "." || strings.ContainsAny(path, "\\:") {
		return false
	}
	for _, r := range path {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return fs.ValidPath(path) && pathpkg.Clean(path) == path
}

func (o WorkspaceObservation) facts(scope domain.Scope) []domain.Fact {
	fields := []struct {
		field  string
		stream string
		value  string
	}{
		{"runtime.db_engine", "runtime", o.RuntimeDBEngine},
		{"path", "workspace", o.Path},
		{"stage", "workspace", o.Stage},
	}
	facts := make([]domain.Fact, 0, len(fields))
	for _, field := range fields {
		if !o.Withdrawn {
			if field.value == "" {
				continue
			}
			if field.field == "path" && !validRepoPath(field.value) {
				continue
			}
		}
		facts = append(facts, domain.Fact{
			Scope: scope, Class: domain.Workspace, Field: field.field, Stream: field.stream,
			Sequence: o.Sequence, OccurredAt: o.ObservedAt, ReceivedAt: o.ObservedAt,
			ExpiresAt: o.ExpiresAt, Withdrawn: o.Withdrawn, Value: field.value,
			EvidenceRef: fmt.Sprintf("workspace:%d", o.Sequence),
		})
	}
	return facts
}

// Collect returns whitelisted current-workspace facts for a matching scope.
func (p WorkspaceProvider) Collect(ctx context.Context, scope domain.Scope) ([]domain.Fact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	observation, err := p.Read()
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !observation.matches(scope) {
		return nil, nil
	}
	return observation.facts(scope), nil
}
