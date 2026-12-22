// Package payment is the checkout payment domain: one payment operation, its
// database boundary and a deterministic in-process double. It is identical in
// the bad and the fixed commit of the checkout sample.
package payment

import (
	"errors"
	"fmt"
	"strings"
)

const (
	// StubDSN is a placeholder; no connection string is ever read.
	StubDSN = "stub://checkout-test"
	// ChargeAmount is a small whole-unit amount for the sample charge.
	ChargeAmount = 1200
)

// ErrRetryable marks a transient transaction conflict that a new attempt may
// succeed on. Only errors that wrap it are safe to retry.
var ErrRetryable = errors.New("checkout: transient database conflict")

// ErrInvalidRequest marks a request rejected before any database call.
var ErrInvalidRequest = errors.New("checkout: request rejected")

// ErrUnsafePayment marks an operation that is not marked safe. It is rejected
// at the attempt boundary before the database is touched.
var ErrUnsafePayment = errors.New("checkout: operation is not marked safe")

// LockContentionError is the transient failure the bad commit does not retry.
type LockContentionError struct {
	Key string
}

func (e LockContentionError) Error() string {
	return "checkout: lock contention on " + e.Key
}

func (e LockContentionError) Unwrap() error { return ErrRetryable }

// ConflictError is a non-retryable write conflict. Retrying cannot fix it.
type ConflictError struct {
	Key string
}

func (e ConflictError) Error() string {
	return "checkout: write conflict on " + e.Key
}

// ChargeRequest is one payment operation.
type ChargeRequest struct {
	AccountID string
	Amount    int
	Currency  string
	// IdempotencyKey identifies one logical charge.
	IdempotencyKey string
	// Unsafe forces the gateway to reject the operation before any write.
	Unsafe bool
}

// Validate rejects malformed requests. It does not check Unsafe: whether an
// operation may touch the database is decided at the attempt boundary.
func (r ChargeRequest) Validate() error {
	switch {
	case r.AccountID == "":
		return fmt.Errorf("%w: missing account", ErrInvalidRequest)
	case r.Amount <= 0:
		return fmt.Errorf("%w: amount must be positive", ErrInvalidRequest)
	case r.Currency != "USD":
		return fmt.Errorf("%w: unsupported currency %q", ErrInvalidRequest, r.Currency)
	case strings.TrimSpace(r.IdempotencyKey) == "":
		return fmt.Errorf("%w: missing idempotency key", ErrInvalidRequest)
	}
	return nil
}

// DB is the narrow database boundary used by payment.
type DB interface {
	// InsertCharge writes the charge row under the account lock.
	InsertCharge(req ChargeRequest) error
}

// Attempts is the read-only attempt boundary the gateway crosses for every
// payment operation. It is implemented by LockStub and used by the fixed
// charge path; the bad commit only reaches DB. A gateway may reject an
// operation here without calling DB.InsertCharge.
type Attempts interface {
	// Attempt reports that the gateway is about to try req once. A non-nil
	// error means the attempt is refused and the database is not reached.
	Attempt(req ChargeRequest) error
}

// LockStub is a deterministic stand-in for the PostgreSQL test database. It
// implements DB and the read-only Attempts boundary. InsertCharge reports the
// queued contention failures on the first calls and then succeeds; later calls
// succeed. Attempt only refuses unsafe operations and never writes. It is not
// safe for concurrent use and needs no external service.
type LockStub struct {
	// Contention queues transient lock contention for the next calls.
	Contention int
	// WriteConflict makes every call fail with a non-retryable conflict.
	WriteConflict bool
	// Attempts counts every call to the attempt boundary, including refused
	// ones that never reach the database.
	Attempts int
	// InsertCalls counts every attempt that reached the database boundary.
	InsertCalls int
	// Committed counts rows that were actually written.
	Committed int
	// Last is the last request passed to InsertCharge.
	Last ChargeRequest
}

// Attempt implements Attempts. It never writes.
func (s *LockStub) Attempt(req ChargeRequest) error {
	s.Attempts++
	if req.Unsafe {
		return ErrUnsafePayment
	}
	return nil
}

// InsertCharge implements DB.
func (s *LockStub) InsertCharge(req ChargeRequest) error {
	s.InsertCalls++
	s.Last = req
	if s.WriteConflict {
		return ConflictError{Key: req.IdempotencyKey}
	}
	if s.Contention > 0 {
		s.Contention--
		return LockContentionError{Key: req.IdempotencyKey}
	}
	s.Committed++
	return nil
}
