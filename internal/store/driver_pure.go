//go:build !windows || !cgo

package store

import (
	"errors"
	"fmt"
	"net/url"

	"modernc.org/sqlite"
)

// SQLiteDriver is the database/sql driver linked into this build.
const SQLiteDriver = "sqlite"

func connectionOptions() url.Values {
	return url.Values{
		"_pragma": {fmt.Sprintf("busy_timeout(%d)", busyTimeoutMS), "foreign_keys(1)", "journal_mode(WAL)"},
		"_txlock": {"immediate"},
	}
}

func isSQLiteBusy(err error) bool {
	var sqliteErr *sqlite.Error
	return errors.As(err, &sqliteErr) && sqliteErr.Code()&0xff == sqliteBusy
}
