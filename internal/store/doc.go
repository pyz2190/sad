// Package store is DevContext's local SQLite persistence layer.
//
// Every connection uses WAL, foreign keys and a 50 ms busy timeout. Write
// transactions begin immediately; when SQLite cannot obtain the write lock
// within the timeout, the write is skipped, a redacted diagnostic is emitted
// and the caller receives ErrBusy. Callers should continue the host turn and
// try again on the next request.
//
// The schema holds run scopes, decisions, fact heads, events and the parsed
// rule index. Callers must run Migrate before using the other methods.
package store
