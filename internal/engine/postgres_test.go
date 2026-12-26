//go:build postgres

package engine

import (
	"context"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/fixture"
	"github.com/kravtandr/backup-hub/internal/model"
)

// Run only inside the networkless, disposable PostgreSQL test container.
func TestPostgresRoundTrip(t *testing.T) {
	if os.Getenv("BH_TEST_CONTAINER") != "isolated" {
		t.Fatal("use make test-postgres")
	}
	ctx := t.Context()
	cluster := func(name string) *config.PG {
		root := t.TempDir()
		data := filepath.Join(root, "db")
		cmd := exec.CommandContext(ctx, "initdb", "-D", data, "--encoding=UTF8", "--auth-local=trust", "--auth-host=reject", "-U", "postgres")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("initdb %s: %v %s", name, err, b)
		}
		// Both clusters listen only on distinct private Unix sockets.
		cmd = exec.CommandContext(ctx, "pg_ctl", "-D", data, "-l", filepath.Join(root, "server.log"), "-o", "-c listen_addresses='' -k "+root, "-w", "start")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("pg_ctl %s: %v %s", name, err, b)
		}
		t.Cleanup(func() {
			if _, err := os.Stat(filepath.Join(data, "postmaster.pid")); os.IsNotExist(err) {
				return
			}
			if e := exec.Command("pg_ctl", "-D", data, "-m", "immediate", "-w", "stop").Run(); e != nil {
				t.Error(e)
			}
		})
		pass := filepath.Join(root, "pgpass")
		if err := os.WriteFile(pass, nil, 0600); err != nil {
			t.Fatal(err)
		}
		return &config.PG{Host: root, Port: 5432, User: "postgres", Database: "postgres", PassFile: pass}
	}
	primary, standby := cluster("source"), cluster("target")
	standby.Isolated = true
	standby.RequiredTable = "orders"
	sql := func(p *config.PG, db, query string) string {
		t.Helper()
		result, err := pg(ctx, p, db, "psql", "-XAt", "--set=ON_ERROR_STOP=1", "--command="+query)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	sql(primary, "postgres", `create table orders(id int primary key, note text);
 insert into orders values (1,'before'),(2,'unchanged');
 create view order_view as select * from orders;
 create sequence order_sequence; create schema other; create table other.wrong_schema(id int);
 create table "Order-Parts"(id int) partition by range (id);`)
	c, err := fixture.Seed(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c.Sources = []config.Source{{Ref: "documents", Kind: "postgres", Postgres: primary}}
	c.Targets[0].Postgres = standby
	c.Targets[1].Postgres = standby
	if err = c.Validate(); err != nil {
		t.Fatal(err)
	}
	e := Engine{Config: c}
	job := func(kind string) model.Run { return model.NewRun(fixture.Plan(c), kind, "manual", time.Now().UTC()) }
	b := e.Execute(ctx, job("backup"))
	if !b.Full() {
		t.Fatalf("pg backup %+v", b)
	}
	sql(primary, "postgres", "update orders set note='after' where id=1")
	test := job("test")
	test.TargetRef = "sandbox"
	test.SnapshotID = b.SnapshotID
	if r := e.Execute(ctx, test); r.State != "succeeded" {
		t.Fatalf("trial %+v", r)
	}
	if got := sql(standby, "postgres", "select count(*) from pg_database where datname like 'bh_%'"); got != "0" {
		t.Fatal("trial left database", got)
	}
	restore := job("restore")
	restore.TargetRef = "recovery"
	restore.SnapshotID = b.SnapshotID
	if r := e.Execute(ctx, restore); r.State != "succeeded" {
		t.Fatalf("recovery %+v", r)
	}
	targetDB := "bh_" + restore.ID[4:]
	if got := sql(standby, targetDB, "select string_agg(note,',' order by id) from orders"); got != "before,unchanged" {
		t.Fatal("incorrect rows", got)
	}
	if got := sql(primary, "postgres", "select note from orders where id=1"); got != "after" {
		t.Fatal("source modified")
	}
	if r := e.Execute(ctx, restore); r.State == "succeeded" {
		t.Fatal("approved second restore to same DB")
	}
	if got := sql(standby, targetDB, "select count(*) from orders"); got != "2" {
		t.Fatal("existing database changed")
	}
	for _, name := range []string{"not_present", "order_view", "orders_pkey", "order_sequence", "wrong_schema", "order-parts", "Order-Parts"} {
		standby.RequiredTable = name
		test.ID = model.ID("run")
		result := e.Execute(ctx, test)
		if name == "Order-Parts" {
			if result.State != "succeeded" {
				t.Fatal("partitioned table", result)
			}
		} else if result.Code != "RESTORE_CHECK_FAILED" {
			t.Fatal("false positive", name, result)
		}
	}
	standby.RequiredTable = "orders"
	standby.Validation = &config.PGValidation{RequiredTables: []string{"public.orders", "public.Order-Parts"}, MinimumRows: map[string]int{"public.orders": 2}, RequiredColumns: map[string][]string{"public.orders": {"id", "note"}}, RequiredExtensions: []string{"plpgsql"}}
	test.ID = model.ID("run")
	if r := e.Execute(ctx, test); r.State != "succeeded" {
		t.Fatal("data validation", r)
	}
	for _, v := range []*config.PGValidation{{MinimumRows: map[string]int{"public.orders": 3}}, {RequiredColumns: map[string][]string{"public.orders": {"missing"}}}, {RequiredTables: []string{"public.order_view"}}, {RequiredExtensions: []string{"absent"}}} {
		standby.Validation = v
		if err := validateData(ctx, standby, targetDB); err != issue("RESTORE_CHECK_FAILED") {
			t.Fatal("unexpected validation", err)
		}
	}
	standby.Validation = nil
	primary.Database = "missing_db"
	if r := e.Execute(ctx, job("backup")); r.Code != "EXPORT_FAILED" || r.Full() {
		t.Fatal("incomplete export accepted", r)
	}
	primary.Database = "postgres"
	t.Run("interrupted-export", func(t *testing.T) {
		lockCtx, cancelLock := context.WithCancel(t.Context())
		defer cancelLock()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = pg(lockCtx, primary, "postgres", "psql", "-XAt", "--command=begin; lock table orders in access exclusive mode; select pg_sleep(20)")
		}()
		defer func() { cancelLock(); <-done }()
		deadline := time.Now().Add(5 * time.Second)
		for sql(primary, "postgres", "select exists(select 1 from pg_locks where relation='orders'::regclass and mode='AccessExclusiveLock' and granted)") != "t" {
			if time.Now().After(deadline) {
				t.Fatal("failed to block the export")
			}
			time.Sleep(25 * time.Millisecond)
		}
		dumpCtx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		defer cancel()
		if err := exportDB(dumpCtx, primary, t.TempDir()); err != issue("EXPORT_FAILED") || dumpCtx.Err() != context.DeadlineExceeded {
			t.Fatal("interrupted export accepted", err)
		}
	})
	if err := exec.CommandContext(ctx, "pg_ctl", "-D", filepath.Join(primary.Host, "db"), "-m", "immediate", "-w", "stop").Run(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	scratch := cluster("recovery")
	dir := emergencyFiles(t, c.Repositories[0], b, "postgres")
	sql(scratch, "postgres", "create database recovered template template0")
	if _, err := pg(ctx, scratch, "recovered", "pg_restore", "--no-owner", "--no-acl", "--exit-on-error", "--dbname=recovered", filepath.Join(dir, "database.dump")); err != nil {
		t.Fatal(err)
	}
	if got := sql(scratch, "recovered", "select string_agg(note,',' order by id) from orders"); got != "before,unchanged" {
		t.Fatal("independent recovery returned wrong data")
	}
	t.Logf("PostgreSQL: point age %s, time to verified query %s", start.Sub(*b.DataAt).Round(time.Millisecond), time.Since(start).Round(time.Millisecond))
}

func TestStorageFull(t *testing.T) {
	if os.Getenv("BH_TEST_CONTAINER") != "isolated" {
		t.Fatal("use make test-postgres")
	}
	root, err := os.MkdirTemp("/bh-small", "storage-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	cfg, err := fixture.Seed(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	cfg.Sources[0].Path = src
	buf := make([]byte, 6<<20)
	if _, err = rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(src, "proof.txt"), buf, 0600); err != nil {
		t.Fatal(err)
	}
	cfg.TimeoutSeconds = 35
	e := Engine{Config: cfg}
	point := e.Execute(t.Context(), model.NewRun(fixture.Plan(cfg), "backup", "manual", time.Now().UTC()))
	if point.Full() || point.State != "failed" || point.Code != "STORAGE_FULL" {
		t.Fatalf("expected a disk full error, got %+v", point)
	}
}
