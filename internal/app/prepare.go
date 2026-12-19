// Package app implements host-independent use cases.
package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"unicode/utf8"

	"github.com/pyz2190/sad/internal/domain"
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

// Prepare is the safe no-ruleset path. Until trusted loading and policy are
// wired, never synthesize a recommendation from host-supplied identifiers.
func Prepare(req domain.PrepareRequest) domain.PrepareResponse {
	return domain.PrepareResponse{
		Version: domain.ProtocolVersion, Request: req.Request, Epoch: req.Epoch,
		Ruleset: "none", Items: []domain.Item{},
	}
}
