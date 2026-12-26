//go:build cgo

package store

import (
	"database/sql"
	"errors"
	"net/url"
	"strconv"

	"github.com/mattn/go-sqlite3"
)

// SQLiteDriver is the database/sql driver linked into this build.
const SQLiteDriver = "devcontext-sqlite3"

// Keep checkpoint work in smaller increments on Windows. This controls
// when SQLite copies committed pages back, not the durability of commits.
const checkpointPages = 512

func init() {
	sql.Register(SQLiteDriver, &sqlite3.SQLiteDriver{ConnectHook: func(c *sqlite3.SQLiteConn) error {
		_, err := c.Exec("PRAGMA wal_autocheckpoint="+strconv.Itoa(checkpointPages), nil)
		return err
	}})
}

func connectionOptions() url.Values {
	return url.Values{
		"_busy_timeout": {strconv.Itoa(busyTimeoutMS)},
		"_foreign_keys": {"on"},
		"_journal_mode": {"WAL"},
		"_synchronous":  {"FULL"},
		"_txlock":       {"immediate"},
	}
}

func isSQLiteBusy(err error) bool {
	var code sqlite3.Error
	return errors.As(err, &code) && code.Code == sqlite3.ErrBusy
}
