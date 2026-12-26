package store

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
)

func readOnly(path string) (*sql.DB, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || !filepath.IsAbs(path) {
		return nil, errors.New("expected an existing regular SQLite file")
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)"}
	return sql.Open("sqlite", u.String())
}

// Export uses SQLite's own read transaction, including WAL changes. It never
// competes for the application's exclusive writer lock or replaces an export.
func Export(ctx context.Context, source, destination string) error {
	return ExportPrepared(ctx, source, destination, nil)
}

// ExportPrepared runs prepare on the private copy, never the live database.
// Close the writer before the final read-only integrity check.
func ExportPrepared(ctx context.Context, source, destination string, prepare func(*Tx) error) (err error) {
	db, err := readOnly(source)
	if err != nil {
		return err
	}
	defer db.Close()
	var count int
	if err = db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='objects'").Scan(&count); err != nil || count != 1 {
		return errors.New("expected a Backup Hub database")
	}
	f, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(destination)
		}
	}()
	if err = f.Close(); err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, "VACUUM INTO ?", destination); err != nil {
		return err
	}
	if prepare != nil {
		dst, err := Open(destination)
		if err != nil {
			return err
		}
		if err := errors.Join(dst.Within(prepare), dst.Close()); err != nil {
			return err
		}
	}
	copy, err := readOnly(destination)
	if err != nil {
		return err
	}
	defer copy.Close()
	var verdict string
	if err = copy.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&verdict); err != nil || verdict != "ok" {
		return errors.New("export failed SQLite quick_check")
	}
	return nil
}

// Ready checks the live schema through the application's own connection.
func (db *DB) Ready(ctx context.Context) error {
	var n int
	return db.sql.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM objects LIMIT 1)").Scan(&n)
}

// Check runs diagnostics without acquiring the writer lock or creating a DB.
func Check(ctx context.Context, path string) error {
	db, err := readOnly(path)
	if err != nil {
		return err
	}
	defer db.Close()
	var verdict string
	if err = db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&verdict); err != nil || verdict != "ok" {
		return errors.New("SQLite quick check failed")
	}
	return (&DB{sql: db}).Ready(ctx)
}
