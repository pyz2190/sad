package builder

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

func TestMerge(t *testing.T) {
	at := time.Unix(100, 0)
	s := domain.Scope{RepoID: "r", TaskID: "t", AttemptID: "a", WorkingRevision: "w", RunID: "7", JobID: "integration", JobAttempt: "1", FailureRevision: "old", OperationID: "charge", TestID: "lock"}
	a := domain.Fact{Class: domain.Workspace, Scope: s, Field: "runtime.db_engine", Stream: "runtime", Value: "postgres", Sequence: 9, EvidenceRef: "e9"}
	b := a
	b.Value = "mysql"
	b.Sequence = 7
	get := func(ff ...domain.Fact) domain.ResolvedFact { return Build(s, at, ff, "").Fields[a.Field] }
	if v := get(a, b); !v.Verified || v.Value != "postgres" {
		t.Fatal(v)
	}
	b.Sequence = 9
	b.ExpiresAt = at.Add(time.Hour)
	if get(a, b).UnknownReason != "conflict" || !reflect.DeepEqual(get(a, b), get(b, a)) {
		t.Fatal("same sequence conflict")
	}
	b.Stream = "workspace"
	if get(a, b).UnknownReason != "conflict" {
		t.Fatal("peer disagreement")
	}
	b.Stream = a.Stream
	b.Sequence = 10
	b.ExpiresAt = at
	if get(b, a).UnknownReason != "expired" {
		t.Fatal("no fallback")
	}
	b.ExpiresAt = time.Time{}
	b.Withdrawn = true
	if get(a, b).UnknownReason != "expired" {
		t.Fatal("withdrawal")
	}
	b.ReceivedAt = at.Add(time.Second)
	if get(a, b).Value != "postgres" {
		t.Fatal("future")
	}
	for _, change := range []func(*domain.Fact){
		func(f *domain.Fact) { f.Scope.RepoID = "other" }, func(f *domain.Fact) { f.Scope.TaskID = "other" }, func(f *domain.Fact) { f.Scope.AttemptID = "other" }, func(f *domain.Fact) { f.Scope.Epoch++ }, func(f *domain.Fact) { f.Stream = "host" }, func(f *domain.Fact) { f.Class = domain.Failure },
	} {
		x := a
		change(&x)
		if get(x).Verified {
			t.Fatal("scope leak")
		}
	}
	a.Class = domain.Failure
	a.Field = "db.engine"
	a.Stream = "ci"
	b = a
	b.Scope.JobAttempt = "2"
	b.Value = "mysql"
	s.WorkingRevision = "new"
	if get(a, b).Value != "postgres" {
		t.Fatal("historical evidence lost")
	}
	b = a
	b.Stream = "mirror"
	a.Withdrawn = true
	if get(a, b).Verified {
		t.Fatal("lower priority resurrected")
	}
}
func TestProof(t *testing.T) {
	dir := t.TempDir()
	write := func(file, body string) {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("charge.go", "v1")
	sum := func(op string) string {
		h, err := DependencyDigest(dir, op, "lock", []string{"charge.go"})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	s := domain.Scope{RepoID: "r", OperationID: "charge", TestID: "lock"}
	f := domain.Fact{Scope: s, Stream: "proof", Class: domain.Verification, Field: "retry_safe", Value: "true", DependencyDigest: sum("charge"), EvidenceRef: "review"}
	check := func() bool {
		return Build(s, time.Now(), []domain.Fact{f}, sum(s.OperationID)).Fields[f.Field].Verified
	}
	write("notes", "not watched")
	if !check() {
		t.Fatal("unrelated change")
	}
	s.OperationID = "refund"
	if check() {
		t.Fatal("operation")
	}
	s.OperationID = "charge"
	s.TestID = "isolation"
	if check() {
		t.Fatal("test")
	}
	s.TestID = "lock"
	write("charge.go", "v2")
	if check() {
		t.Fatal("implementation")
	}
	if _, err := DependencyDigest(dir, "charge", "lock", []string{"../cross"}); err == nil {
		t.Fatal("cross repo")
	}
}
