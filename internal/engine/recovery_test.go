package engine

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/fixture"
	"github.com/kravtandr/backup-hub/internal/model"
)

// The recovery machine sees a separate copy of the repository, a privately
// held password and the incident record. There is no Hub, journal or engine
// on the restore path. Exercise the same plain restic CLI as the runbook.
func emergencyFiles(t *testing.T, repo config.Repository, point model.Run, kind string) string {
	t.Helper()
	node := t.TempDir()
	replica := filepath.Join(node, "replica")
	if err := os.CopyFS(replica, os.DirFS(repo.Location)); err != nil {
		t.Fatal(err)
	}
	pw, err := os.ReadFile(repo.PasswordFile)
	if err != nil {
		t.Fatal(err)
	}
	password := filepath.Join(node, "sealed-key")
	if err := os.WriteFile(password, pw, 0600); err != nil {
		t.Fatal(err)
	}
	plain := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "restic", append([]string{"--json", "--no-cache"}, args...)...)
		cmd.Dir = node
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + node, "RESTIC_REPOSITORY=" + replica, "RESTIC_PASSWORD_FILE=" + password}
		out, err := cmd.Output()
		if err != nil {
			t.Fatal("independent restic recovery", err)
		}
		return out
	}
	var cfg struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(plain("cat", "config"), &cfg) != nil || cfg.ID != point.RepositoryID {
		t.Fatal("wrong repository")
	}
	var result []metadata
	if json.Unmarshal(plain("snapshots", "--tag", "bh-run="+point.ID), &result) != nil || len(result) != 1 || result[0].ID != point.SnapshotID {
		t.Fatal("ambiguous backup")
	}
	for _, tag := range []string{"bh-project=" + point.Project, "bh-policy=" + point.Policy, "bh-source=" + point.SourceRef, "bh-kind=" + kind, "bh-format=1"} {
		if !slices.Contains(result[0].Tags, tag) {
			t.Fatal("missing recovery metadata", tag)
		}
	}
	out := filepath.Join(node, "new")
	if err := os.Mkdir(out, 0700); err != nil {
		t.Fatal(err)
	}
	plain("restore", point.SnapshotID, "--target", out, "--verify", "--overwrite", "never")
	return out
}

func TestEmergencyFileRecovery(t *testing.T) {
	if testing.Short() {
		t.Skip("plain restic disaster recovery")
	}
	cfg, err := fixture.Seed(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := Engine{Config: cfg}
	point := e.Execute(t.Context(), model.NewRun(fixture.Plan(cfg), "backup", "manual", time.Now().UTC()))
	if !point.Full() {
		t.Fatal(point.Code)
	}
	// The original source is no longer accessible at the configured path.
	if err := os.Rename(cfg.Sources[0].Path, cfg.Sources[0].Path+"-offline"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	dir := emergencyFiles(t, cfg.Repositories[0], point, "files")
	b, err := os.ReadFile(filepath.Join(dir, "proof.txt"))
	if err != nil || string(b) != "Backup Hub\n" {
		t.Fatal("file data mismatch")
	}
	t.Logf("files: point age %s, time to verified bytes %s", start.Sub(*point.DataAt).Round(time.Millisecond), time.Since(start).Round(time.Millisecond))
}
