package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
)

func pg(ctx context.Context, p *config.PG, db, program string, args ...string) (string, error) {
	fi, err := os.Lstat(p.PassFile)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 {
		return "", issue("INVALID_CREDENTIALS")
	}
	cmd := exec.CommandContext(ctx, program, append([]string{"--no-password"}, args...)...)
	cmd.Env = append(safeEnv(), "PGHOST="+p.Host, "PGPORT="+strconv.Itoa(p.Port), "PGUSER="+p.User, "PGDATABASE="+db, "PGPASSFILE="+p.PassFile, "PGCONNECT_TIMEOUT=10")
	if p.RootCert != "" {
		cmd.Env = append(cmd.Env, "PGSSLMODE=verify-full", "PGSSLROOTCERT="+p.RootCert)
	} else {
		cmd.Env = append(cmd.Env, "PGSSLMODE=disable")
	}
	var out tail
	cmd.Stdout = &out
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Run(); err != nil {
		return "", issue("POSTGRES_COMMAND_FAILED")
	}
	return strings.TrimSpace(string(out.b)), nil
}

func exportDB(ctx context.Context, p *config.PG, dir string) error {
	path := filepath.Join(dir, "database.dump")
	if _, err := pg(ctx, p, p.Database, "pg_dump", "--format=custom", "--file="+path); err != nil {
		return issue("EXPORT_FAILED")
	}
	if fi, err := os.Lstat(path); err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
		return issue("EMPTY_EXPORT")
	}
	return nil
}

func importDB(ctx context.Context, dst config.Destination, r *model.Run, dir string) (out error) {
	p := dst.Postgres
	if p == nil || !p.Isolated || !model.RunID(r.ID) {
		return notAllowed
	}
	path := filepath.Join(dir, "database.dump")
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
		return invalidSnapshot
	}
	// createdb fails atomically on collision. Drop only a disposable database
	// created by this invocation, never an existing or retained database.
	name := "bh_" + strings.TrimPrefix(r.ID, "run-")
	if _, err = pg(ctx, p, p.Database, "createdb", "--maintenance-db="+p.Database, "--template=template0", name); err != nil {
		return issue("CREATE_TARGET_FAILED")
	}
	if dst.Purpose == "test" {
		defer func() {
			clean, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if _, err := pg(clean, p, p.Database, "dropdb", "--maintenance-db="+p.Database, name); err != nil {
				out = issue("TEST_CLEANUP_FAILED")
			}
		}()
	}
	if _, err = pg(ctx, p, name, "pg_restore", "--no-owner", "--no-acl", "--exit-on-error", "--dbname="+name, path); err != nil {
		return issue("IMPORT_FAILED")
	}
	filter := `n.nspname NOT IN ('pg_catalog','information_schema')`
	if p.RequiredTable != "" {
		// RequiredTable is a validated literal name, not an SQL identifier:
		// preserve case and hyphens, and exclude views, indexes and sequences.
		filter = `n.nspname = 'public' AND c.relname = '` + strings.ReplaceAll(p.RequiredTable, "'", "''") + `'`
	}
	query := `SELECT EXISTS (SELECT FROM pg_catalog.pg_class c
   JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
   WHERE c.relkind IN ('r','p') AND ` + filter + `)`
	result, err := pg(ctx, p, name, "psql", "-XAt", "--set=ON_ERROR_STOP=1", "--command="+query)
	if err != nil || result != "t" {
		return issue("RESTORE_CHECK_FAILED")
	}
	return validateData(ctx, p, name)
}

// The only identifiers come from the owner's validated local configuration.
// Check relation type before reading rows. No arbitrary SQL or unbounded COUNT(*).
func validateData(ctx context.Context, p *config.PG, name string) error {
	v := p.Validation
	if v == nil {
		return nil
	}
	check := func(sql string) bool {
		result, err := pg(ctx, p, name, "psql", "-XAtq", "--set=ON_ERROR_STOP=1", "--command=BEGIN READ ONLY; SET LOCAL search_path=pg_catalog; SELECT "+sql+"; ROLLBACK;")
		return err == nil && result == "t"
	}
	tables := map[string]bool{}
	for _, t := range v.RequiredTables {
		tables[t] = true
	}
	for t := range v.MinimumRows {
		tables[t] = true
	}
	for t := range v.RequiredColumns {
		tables[t] = true
	}
	for t := range tables {
		schema, table, _ := strings.Cut(t, ".")
		rel := `"` + schema + `"."` + table + `"`
		predicate := ` FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE c.relkind IN ('r','p') AND n.nspname='` + schema + `' AND c.relname='` + table + `'`
		for _, col := range v.RequiredColumns[t] {
			predicate += ` AND EXISTS (SELECT FROM pg_catalog.pg_attribute a WHERE a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped AND a.attname='` + col + `')`
		}
		if !check("EXISTS (SELECT" + predicate + ")") {
			return issue("RESTORE_CHECK_FAILED")
		}
		if rows := v.MinimumRows[t]; rows > 0 && !check("EXISTS (SELECT FROM "+rel+" OFFSET "+strconv.Itoa(rows-1)+" LIMIT 1)") {
			return issue("RESTORE_CHECK_FAILED")
		}
	}
	for _, ext := range v.RequiredExtensions {
		if !check("EXISTS (SELECT FROM pg_catalog.pg_extension WHERE extname='" + ext + "')") {
			return issue("RESTORE_CHECK_FAILED")
		}
	}
	return nil
}
