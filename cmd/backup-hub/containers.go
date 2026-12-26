package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/fixture"
)

// initContainers runs once on the operator's machine. The service processes
// never issue keys or initialize missing repositories on restart.
func initContainers(ctx context.Context, path string, port int, project, worker string) error {
	root, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if err := config.InitService(root, port, project, worker); err != nil {
		return err
	}
	for _, name := range []string{"hub-data", "worker-data", "vault"} {
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			return err
		}
	}
	seed, err := fixture.Seed(ctx, root)
	if err != nil {
		return err
	}
	for from, to := range map[string]string{
		"key": "worker/repo.secret", "repo": "vault/repo",
		"sandbox": "worker-data/sandbox", "recovery": "worker-data/recovery",
	} {
		if err := os.Rename(filepath.Join(root, from), filepath.Join(root, to)); err != nil {
			return err
		}
	}

	// Keep credentials relative to the role's private config mount. Data paths
	// are absolute inside the container, independent of the operator's host.
	file := filepath.Join(root, "worker", "worker.json")
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var w config.Worker
	if err := config.Decode(bytes.NewReader(data), &w); err != nil {
		return err
	}
	w.DB = "/state/worker.db"
	w.PollSeconds = 2
	w.Sources, w.Repositories, w.Targets, w.Rules = seed.Sources, seed.Repositories, seed.Targets, seed.Rules
	w.Sources[0].Path = "/source"
	w.Repositories[0].Location = "/vault/repo"
	w.Repositories[0].PasswordFile = "repo.secret"
	for i := range w.Targets {
		w.Targets[i].Root = "/state/" + w.Targets[i].Ref
	}
	w.Rules[0].MinInterval = "PT15M"
	w.Rules[0].MinTestInterval = "PT1H"
	w.Rules[0].MaxBytes = 100 << 20
	if err := config.WriteJSON(file+".new", w); err != nil {
		return err
	}
	if err := os.Rename(file+".new", file); err != nil {
		return err
	}
	return config.WriteJSON(filepath.Join(root, "agent/service.json"), config.Client{
		URL: w.URL, CAFile: "ca.pem", TokenFile: "token",
	})
}
