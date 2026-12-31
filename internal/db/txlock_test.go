package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// txLockDB is a database with one row in t, and a second connection to it that
// never waits for a lock, so a test can tell "blocked" from "went through".
func txLockDB(t *testing.T) (conn, impatient *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.sqlite")
	conn, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY, n INTEGER NOT NULL); INSERT INTO t VALUES (1, 0)"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	impatient, err = sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	t.Cleanup(func() { _ = impatient.Close() })
	return conn, impatient
}

// A transaction that reads before it writes must be able to write whatever
// other connections do in between: once another connection commits after the
// read, SQLite answers the write SQLITE_BUSY_SNAPSHOT (517), which busy_timeout
// never retries.
func TestReadThenWriteTransactionKeepsItsWrite(t *testing.T) {
	conn, impatient := txLockDB(t)
	tx, err := conn.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow("SELECT n FROM t WHERE id=1").Scan(&n); err != nil {
		t.Fatalf("read: %v", err)
	}
	_, _ = impatient.Exec("UPDATE t SET n = 100 WHERE id=1") // refused, or it takes the snapshot from under tx
	if _, err := tx.Exec("UPDATE t SET n = ? WHERE id=1", n+1); err != nil {
		t.Fatalf("write after a read: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if err := conn.QueryRow("SELECT n FROM t WHERE id=1").Scan(&n); err != nil || n != 1 {
		t.Fatalf("n = %d (%v), want 1", n, err)
	}
}

// Two transactions at once take turns: the second waits at its begin for the
// first to commit, and reads what the first wrote.
func TestTransactionsWaitForEachOther(t *testing.T) {
	conn, _ := txLockDB(t)
	first, err := conn.Begin()
	if err != nil {
		t.Fatalf("begin first: %v", err)
	}
	defer first.Rollback()
	if _, err := first.Exec("UPDATE t SET n = 5 WHERE id=1"); err != nil {
		t.Fatalf("first write: %v", err)
	}
	type result struct {
		n   int
		err error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		tx, err := conn.Begin()
		if err != nil {
			done <- result{err: err}
			return
		}
		defer tx.Rollback()
		if r.err = tx.QueryRow("SELECT n FROM t WHERE id=1").Scan(&r.n); r.err == nil {
			if _, r.err = tx.Exec("UPDATE t SET n = n + 1 WHERE id=1"); r.err == nil {
				r.err = tx.Commit()
			}
		}
		done <- r
	}()
	select {
	case r := <-done:
		t.Fatalf("the second transaction did not wait: %+v", r)
	case <-time.After(200 * time.Millisecond):
	}
	if err := first.Commit(); err != nil {
		t.Fatalf("commit first: %v", err)
	}
	if r := <-done; r.err != nil || r.n != 5 {
		t.Fatalf("second transaction read %d (%v), want 5", r.n, r.err)
	}
}

// A transaction opened read-only takes no write lock, so a long read never
// holds writers up.
func TestReadOnlyTransactionLeavesWritersAlone(t *testing.T) {
	conn, impatient := txLockDB(t)
	tx, err := conn.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow("SELECT n FROM t WHERE id=1").Scan(&n); err != nil {
		t.Fatalf("read: %v", err)
	}
	if _, err := impatient.Exec("UPDATE t SET n = 100 WHERE id=1"); err != nil {
		t.Fatalf("write during a read-only transaction: %v", err)
	}
}
