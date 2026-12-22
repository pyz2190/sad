package payment

import (
	"errors"

	"github.com/example/checkout/internal/payment"
)

// Charge writes one payment. The bad commit only attempts the charge once and
// returns the first error, so a transient lock contention is never retried.
func Charge(db payment.DB, req payment.ChargeRequest) error {
	if err := req.Validate(); err != nil {
		return err
	}
	if err := db.InsertCharge(req); err != nil {
		return err
	}
	return nil
}

// ChargeWithAttempts is the fixed-charge path of the sample. The bad commit
// has no retry loop: it validates the request, crosses the read-only attempt
// boundary exactly once, and then writes to the database. An operation the
// boundary refuses is returned there and never reaches the database, but a
// transient lock contention is still not retried.
func ChargeWithAttempts(db payment.DB, attempts payment.Attempts, req payment.ChargeRequest) error {
	if err := req.Validate(); err != nil {
		return err
	}
	if err := attempts.Attempt(req); err != nil {
		return err
	}
	if err := db.InsertCharge(req); err != nil {
		return err
	}
	return nil
}

// IsRetryable reports whether a failed charge may be attempted again.
func IsRetryable(err error) bool {
	return errors.Is(err, payment.ErrRetryable)
}
