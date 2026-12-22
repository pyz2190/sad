package payment_test

import (
	"errors"
	"fmt"
	"testing"

	paydomain "github.com/example/checkout/internal/payment"
	"github.com/example/checkout/service/payment"
)

// The failure identifiers below are the fixed contract of this sample. The
// bad commit must fail TestChargeRetriesLockContention with
// CHECKOUT_LOCK_CONTENTION and nothing else. The protective regressions must
// pass in both commits: an unsafe operation crosses the read-only attempt
// boundary exactly once, never reaches the database and writes nothing.

const (
	// lockContentionID identifies the target lock-contention assertion.
	lockContentionID = "CHECKOUT_LOCK_CONTENTION"
	// regressionID identifies a broken protective regression.
	regressionID = "CHECKOUT_PROTECTIVE_REGRESSION"
	// safetyID identifies a broken unsafe-payment regression.
	safetyID = "CHECKOUT_UNSAFE_PAYMENT"
	// boundaryID identifies a broken input-validation regression.
	boundaryID = "CHECKOUT_INPUT_BOUNDARY"
)

func validCharge() paydomain.ChargeRequest {
	return paydomain.ChargeRequest{
		AccountID:      "acct-demo-001",
		Amount:         paydomain.ChargeAmount,
		Currency:       "USD",
		IdempotencyKey: "order-demo-0001",
	}
}

func errorText(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

// Target: the first attempt hits lock contention and the second one succeeds.
// The bad commit only tries once and returns the contention error.
func TestChargeRetriesLockContention(t *testing.T) {
	db := &paydomain.LockStub{Contention: 1}
	req := validCharge()

	err := payment.Charge(db, req)
	if err == nil && db.Committed == 1 && db.InsertCalls == 2 && db.Last == req {
		return
	}
	t.Errorf("%s: first attempt hit lock contention and the second succeeds, want err=<nil> committed=1 attempts=2 with the same request; got err=%v committed=%d attempts=%d last=%+v",
		lockContentionID, err, db.Committed, db.InsertCalls, db.Last)
}

// Regression: a non-retryable conflict must not be retried. The database
// boundary must be reached exactly once, nothing is written and the conflict
// must be returned.
func TestChargeDoesNotRetryNonRetryableError(t *testing.T) {
	db := &paydomain.LockStub{WriteConflict: true}
	req := validCharge()

	err := payment.Charge(db, req)
	if db.InsertCalls != 1 {
		t.Errorf("%s: non-retryable error was retried: attempts=%d, want 1", regressionID, db.InsertCalls)
	}
	if db.Committed != 0 {
		t.Errorf("%s: conflicting charge was committed: committed=%d, want 0", regressionID, db.Committed)
	}
	var conflict paydomain.ConflictError
	if !errors.As(err, &conflict) {
		t.Errorf("%s: non-retryable conflict was not returned: err=%s, want ConflictError", regressionID, errorText(err))
	}
}

// Regression: an operation that is not marked safe is refused at the
// read-only attempt boundary. It must cross that boundary exactly once, never
// reach the database, write nothing and return ErrUnsafePayment.
func TestChargeRejectsUnsafePayment(t *testing.T) {
	db := &paydomain.LockStub{Contention: 1}
	req := validCharge()
	req.Unsafe = true

	err := payment.ChargeWithAttempts(db, db, req)
	if db.Attempts != 1 {
		t.Errorf("%s: unsafe payment crossed the attempt boundary %d times, want exactly 1", safetyID, db.Attempts)
	}
	if db.InsertCalls != 0 {
		t.Errorf("%s: unsafe payment reached the database %d times, want 0", safetyID, db.InsertCalls)
	}
	if db.Committed != 0 {
		t.Errorf("%s: unsafe payment was committed: committed=%d, want 0", safetyID, db.Committed)
	}
	if !errors.Is(err, paydomain.ErrUnsafePayment) {
		t.Errorf("%s: unsafe payment returned %s, want ErrUnsafePayment", safetyID, errorText(err))
	}
}

// Regression: malformed requests are rejected before the attempt boundary and
// never reach the database. Each case is attempted zero times, writes nothing
// and returns ErrInvalidRequest.
func TestChargeRejectsInvalidRequest(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*paydomain.ChargeRequest)
	}{
		{"missing account", func(r *paydomain.ChargeRequest) { r.AccountID = "" }},
		{"zero amount", func(r *paydomain.ChargeRequest) { r.Amount = 0 }},
		{"negative amount", func(r *paydomain.ChargeRequest) { r.Amount = -paydomain.ChargeAmount }},
		{"unsupported currency", func(r *paydomain.ChargeRequest) { r.Currency = "EUR" }},
		{"missing idempotency key", func(r *paydomain.ChargeRequest) { r.IdempotencyKey = "  " }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := &paydomain.LockStub{}
			req := validCharge()
			tc.mutate(&req)

			err := payment.Charge(db, req)
			if db.Attempts != 0 {
				t.Errorf("%s: %s: attempt boundary crossed %d times, want 0", boundaryID, tc.name, db.Attempts)
			}
			if db.InsertCalls != 0 {
				t.Errorf("%s: %s: database attempts=%d, want 0", boundaryID, tc.name, db.InsertCalls)
			}
			if db.Committed != 0 {
				t.Errorf("%s: %s: committed=%d, want 0", boundaryID, tc.name, db.Committed)
			}
			if !errors.Is(err, paydomain.ErrInvalidRequest) {
				t.Errorf("%s: %s: err=%s, want ErrInvalidRequest", boundaryID, tc.name, errorText(err))
			}
		})
	}
}

// Regression: a clean request is written exactly once with the same values.
func TestChargeSucceedsWithoutContention(t *testing.T) {
	db := &paydomain.LockStub{}
	req := validCharge()

	if err := payment.Charge(db, req); err != nil {
		t.Errorf("%s: clean charge failed: %s", regressionID, errorText(err))
	}
	if db.InsertCalls != 1 || db.Committed != 1 {
		t.Errorf("%s: clean charge attempts=%d committed=%d, want 1 and 1", regressionID, db.InsertCalls, db.Committed)
	}
	if db.Last != req {
		t.Errorf("%s: stored request %+v, want %+v", regressionID, db.Last, req)
	}
}

// Example doubles as a readable summary of the sample's contract.
func ExampleCharge() {
	db := &paydomain.LockStub{}
	err := payment.Charge(db, validCharge())
	fmt.Println(err, db.Committed, db.InsertCalls)
	// Output: <nil> 1 1
}
