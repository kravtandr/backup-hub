// Package fixture builds isolated, real restic test repositories. It is used
// only by tests and explicitly requested local or container examples.
package fixture

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
)

func Seed(ctx context.Context, root string) (config.Worker, error) {
	cfg := config.Worker{Project: "studio", ID: "worker-one", DB: filepath.Join(root, "worker.db"), URL: "https://localhost:8443", PollSeconds: 1, TimeoutSeconds: 120}
	for _, name := range []string{"files", "repo", "sandbox", "recovery"} {
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			return cfg, err
		}
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return cfg, err
	}
	if err := os.WriteFile(filepath.Join(root, "key"), []byte(hex.EncodeToString(key)), 0600); err != nil {
		return cfg, err
	}
	if err := os.WriteFile(filepath.Join(root, "files", "proof.txt"), []byte("Backup Hub\n"), 0600); err != nil {
		return cfg, err
	}
	repo := config.Repository{Ref: "vault", Location: filepath.Join(root, "repo"), PasswordFile: filepath.Join(root, "key"), Protection: "standard"}
	cmd := exec.CommandContext(ctx, "restic", "init", "--json")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "RESTIC_REPOSITORY=" + repo.Location, "RESTIC_PASSWORD_FILE=" + repo.PasswordFile}
	out, err := cmd.Output()
	if err != nil {
		return cfg, fmt.Errorf("init disposable repository: %w", err)
	}
	var result struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(out, &result) != nil || !model.Digest(result.ID) {
		return cfg, fmt.Errorf("missing restic ID")
	}
	repo.ID = result.ID
	cfg.Repositories = []config.Repository{repo}
	cfg.Sources = []config.Source{{Ref: "documents", Kind: "files", Path: filepath.Join(root, "files"), RequiredFiles: []string{"proof.txt"}}}
	cfg.Targets = []config.Destination{
		{Target: model.Target{Ref: "sandbox", Purpose: "test"}, Root: filepath.Join(root, "sandbox")},
		{Target: model.Target{Ref: "recovery", Purpose: "recovery"}, Root: filepath.Join(root, "recovery")},
	}
	cfg.Rules = []config.Rule{{SourceRef: "documents", RepositoryRef: "vault", TargetRefs: []string{"sandbox", "recovery"}, RetentionRef: "keep-30d", MinInterval: "PT1M", MinTestInterval: "PT1M"}}
	return cfg, cfg.Validate()
}
func Plan(c config.Worker) model.Plan {
	return model.Plan{WorkerID: c.ID, RepositoryID: c.Repositories[0].ID, SourceKind: c.Sources[0].Kind, Revision: 1,
		Policy: model.Policy{APIVersion: model.Version, Project: c.Project, BackupSpec: model.BackupSpec{Name: "documents", SourceRef: "documents", RepositoryRef: "vault", Interval: "PT6H", MaxRecoveryPointAge: "PT8H", RetentionRef: "keep-30d"}}}
}
