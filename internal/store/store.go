// Package store provides a small transaction boundary for one local SQLite file.
// The control plane and each worker have independent stores.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	_ "modernc.org/sqlite"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type DB struct {
	sql  *sql.DB
	lock *os.File
}
type Tx struct {
	sql *sql.Tx
	err error
}

func Open(path string) (*DB, error) {
	if path == "" || strings.ContainsAny(path, "?#") || !filepath.IsAbs(path) {
		return nil, errors.New("database path must be absolute and local")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	// SQLite owns the byte-range locks on the database itself. An exclusive
	// flock on the same inode conflicts with them on Darwin.
	file, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		return nil, errors.New("database already in use")
	}
	data, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err == nil {
		err = errors.Join(data.Chmod(0600), data.Close())
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)&_txlock=immediate")
	if err != nil {
		file.Close()
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`PRAGMA journal_mode=WAL;
  CREATE TABLE IF NOT EXISTS objects (
   bucket TEXT NOT NULL, key TEXT NOT NULL, data BLOB NOT NULL,
   PRIMARY KEY(bucket,key)) WITHOUT ROWID;
 `); err != nil {
		db.Close()
		file.Close()
		return nil, err
	}
	return &DB{sql: db, lock: file}, nil
}
func (db *DB) Close() error { return errors.Join(db.sql.Close(), db.lock.Close()) }

// Within serializes writers. A failed read or write always aborts the whole
// transaction, even when a caller handles a missing row as a normal condition.
func (db *DB) Within(fn func(*Tx) error) error {
	sqltx, err := db.sql.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer sqltx.Rollback()
	tx := &Tx{sql: sqltx}
	err = fn(tx)
	if tx.err != nil {
		return fmt.Errorf("state: %w", tx.err)
	}
	if err != nil {
		return err
	}
	return sqltx.Commit()
}
func (t *Tx) Get(bucket, key string, dst any) bool {
	if t.err != nil {
		return false
	}
	var body []byte
	err := t.sql.QueryRow("SELECT data FROM objects WHERE bucket=? AND key=?", bucket, key).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if err == nil {
		err = json.Unmarshal(body, dst)
	}
	t.err = err
	return err == nil
}
func (t *Tx) Put(bucket, key string, v any) {
	if t.err != nil {
		return
	}
	data, err := json.Marshal(v)
	if err == nil {
		_, err = t.sql.Exec("INSERT INTO objects (bucket,key,data) VALUES(?,?,?) ON CONFLICT(bucket,key) DO UPDATE SET data=excluded.data", bucket, key, data)
	}
	t.err = err
}
func (t *Tx) Delete(bucket, key string) {
	if t.err == nil {
		_, t.err = t.sql.Exec("DELETE FROM objects WHERE bucket=? AND key=?", bucket, key)
	}
}
func List[T any](t *Tx, bucket, prefix string) []T { return Page[T](t, bucket, prefix, false, -1) }

// Keys are ASCII identifiers. A prefix is either empty or ends with a slash.
func Page[T any](t *Tx, bucket, prefix string, reverse bool, limit int) []T {
	return PageUntil[T](t, bucket, prefix, "", reverse, limit)
}

// PageUntil supports keyset pagination without counting or loading prior
// rows. A cursor can narrow the requested prefix, never widen it.
func PageUntil[T any](t *Tx, bucket, prefix, before string, reverse bool, limit int) []T {
	return page[T](t, bucket, prefix, before, "", reverse, limit)
}

// PageAfter advances within a prefix even if the caller removed the cursor row.
func PageAfter[T any](t *Tx, bucket, prefix, after string, limit int) []T {
	return page[T](t, bucket, prefix, "", after, false, limit)
}
func page[T any](t *Tx, bucket, prefix, before, after string, reverse bool, limit int) []T {
	out := []T{}
	if t.err != nil {
		return out
	}
	query := "SELECT data FROM objects WHERE bucket=? AND key>=? AND key<? ORDER BY key"
	if reverse {
		query += " DESC"
	}
	upper := prefix + "\xff"
	if before != "" {
		if !strings.HasPrefix(before, prefix) {
			return out
		}
		upper = before
	}
	lower := prefix
	if after != "" {
		if !strings.HasPrefix(after, prefix) {
			return out
		}
		lower = after + "\x00"
	}
	rows, err := t.sql.Query(query+" LIMIT ?", bucket, lower, upper, limit)
	if err != nil {
		t.err = err
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var b []byte
		var v T
		if err = rows.Scan(&b); err == nil {
			err = json.Unmarshal(b, &v)
		}
		if err != nil {
			t.err = err
			return out
		}
		out = append(out, v)
	}
	t.err = rows.Err()
	return out
}

func (t *Tx) Count(bucket, prefix string) int {
	var n int
	if t.err == nil {
		t.err = t.sql.QueryRow("SELECT count(*) FROM objects WHERE bucket=? AND key>=? AND key<?", bucket, prefix, prefix+"\xff").Scan(&n)
	}
	return n
}
