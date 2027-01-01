// Package store opens the database. Each module creates and owns its own tables;
// no module reads another module's tables directly.
package store

import (
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite" // pure Go SQLite (BSD-3): works on Windows and Linux without C compiler
)

func Open(path string) (*sql.DB, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite: one writer; enough for the trial (50 users)
	return db, db.Ping()
}
