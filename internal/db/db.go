package db

import (
	"database/sql"

	_ "modernc.org/sqlite"
)

// Open opens the database at path.
//
// Every transaction takes the write lock when it begins (_txlock=immediate) and
// waits its turn for it under busy_timeout. A deferred one that reads first and
// then writes fails with SQLITE_BUSY_SNAPSHOT (517) whenever another connection
// commits in between, and busy_timeout never retries that. So: no network call
// and no long file work inside a transaction, and one that only reads passes
// sql.TxOptions{ReadOnly: true}, which takes no write lock.
func Open(path string) (*sql.DB, error) {
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_txlock=immediate"
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}

	conn.SetMaxOpenConns(8)
	conn.SetMaxIdleConns(4)

	if err := conn.Ping(); err != nil {
		_ = conn.Close()
		return nil, err
	}

	return conn, nil
}
