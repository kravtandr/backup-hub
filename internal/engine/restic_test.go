package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/fixture"
	"github.com/kravtandr/backup-hub/internal/model"
)

func TestRealRoundTrip(t *testing.T) {
	if testing.Short() {
		t.Skip("restic integration")
	}
	ctx := context.Background()
	if err := CheckVersion(ctx); err != nil {
		t.Fatal(err)
	}
	c, err := fixture.Seed(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := Engine{Config: c}
	p := fixture.Plan(c)
	e.Config.Rules[0].MaxBytes = 11
	run := func(kind string) model.Run { return model.NewRun(p, kind, "manual", time.Now().UTC()) }
	t.Setenv("RESTIC_PASSWORD_COMMAND", "invalid-should-never-be-inherited")
	b := e.Execute(ctx, run("backup"))
	if !b.Full() || b.Files != 1 || b.Bytes != 11 {
		t.Fatalf("backup: %+v", b)
	}
	if err := snapshot(ctx, c.Repositories[0], &b, "postgres"); err != invalidSnapshot {
		t.Fatal("mismatched source type accepted", err)
	}
	e.Config.Rules[0].MaxBytes = 10
	if got := e.Execute(ctx, run("backup")); got.Code != "BACKUP_TOO_LARGE" || got.SnapshotID != "" || got.Full() {
		t.Fatalf("large backup allowed: %+v", got)
	}
	e.Config.Rules[0].MaxBytes = 0
	if err := os.WriteFile(filepath.Join(c.Sources[0].Path, "proof.txt"), []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	v := e.Execute(ctx, run("verify"))
	if v.State != "succeeded" {
		t.Fatalf("verify: %+v", v)
	}
	d := run("test")
	d.TargetRef = "sandbox"
	d.SnapshotID = b.SnapshotID
	result := e.Execute(ctx, d)
	if result.State != "succeeded" {
		t.Fatalf("test: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(c.Destination("sandbox").Root, d.ID)); !os.IsNotExist(err) {
		t.Errorf("test leaked data")
	}
	r := run("restore")
	r.SnapshotID = b.SnapshotID
	r.TargetRef = "recovery"
	if got := e.Execute(ctx, r); got.State != "succeeded" {
		t.Fatalf("restore: %+v", got)
	}
	dst := filepath.Join(c.Destination("recovery").Root, r.ID, "proof.txt")
	if raw, err := os.ReadFile(dst); err != nil || string(raw) != "Backup Hub\n" {
		t.Fatalf("bad restore %q %v", raw, err)
	}
	if err := os.WriteFile(dst, []byte("must survive"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := e.Execute(ctx, r); got.Code != "TARGET_NOT_EMPTY" {
		t.Fatal(got)
	}
	if raw, _ := os.ReadFile(dst); string(raw) != "must survive" {
		t.Fatal("overwrote existing target")
	}
	if raw, _ := os.ReadFile(filepath.Join(c.Sources[0].Path, "proof.txt")); string(raw) != "edited" {
		t.Fatal("overwrote active source")
	}
	r.Policy = "unrelated"
	if got := e.Execute(ctx, r); got.Code != "INVALID_SNAPSHOT" {
		t.Fatal("wrong scope", got)
	}
	b.SnapshotID = ""
	if got := e.Reconcile(ctx, b); got.State != "unknown" || got.SnapshotID != d.SnapshotID || got.Full() {
		t.Fatal("unsafe recovery", got)
	}
	if err := os.Remove(filepath.Join(c.Sources[0].Path, "proof.txt")); err != nil {
		t.Fatal(err)
	}
	if got := e.Execute(ctx, run("backup")); got.Code != "REQUIRED_FILE_MISSING" {
		t.Fatal(got)
	}
	e.Config.Repositories[0].ID = strings.Repeat("0", 64)
	wrong := run("backup")
	wrong.RepositoryID = e.Config.Repositories[0].ID
	if got := e.Execute(ctx, wrong); got.Code != "REPOSITORY_MISMATCH" {
		t.Fatal(got)
	}
}
func TestPartialIsNeverFull(t *testing.T) {
	at := time.Now()
	r := model.Run{ID: "r", Kind: "backup", SnapshotID: strings.Repeat("a", 64), DataAt: &at}
	encodeFailure(&r, issue("INCOMPLETE_SNAPSHOT"))
	if r.Full() || r.State != "partial" {
		t.Fatal(r)
	}
}
