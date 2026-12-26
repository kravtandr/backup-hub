package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/hub"
	"github.com/kravtandr/backup-hub/internal/store"
)

// This command is local to the Hub owner. It is deliberately unreachable from
// the API and MCP. A new directory avoids overwriting a known-good copy.
func exportState(ctx context.Context, path, output string) (err error) {
	if path == "" || output == "" {
		return errors.New("provide --config and --dir for a fresh export")
	}
	var live config.Hub
	if err = config.Load(path, &live); err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	// Preserve relative references to the separately held credentials.
	var cfg config.Hub
	if err = config.Decode(file, &cfg); err != nil {
		return err
	}
	cfg.DB = "hub.db"
	root, err := filepath.Abs(output)
	if err != nil {
		return err
	}
	if err = os.Mkdir(root, 0700); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(root))
		}
	}()
	if err = os.WriteFile(filepath.Join(root, ".gitignore"), []byte("*\n"), 0600); err != nil {
		return err
	}
	if err = store.ExportPrepared(ctx, live.DB, filepath.Join(root, cfg.DB), hub.PrepareExport); err != nil {
		return err
	}
	if live.ProjectsDir != "" {
		cfg.ProjectsDir = "projects"
		if err = live.ExportConnections(filepath.Join(root, cfg.ProjectsDir)); err != nil {
			return err
		}
	}
	// Write the manifest only after SQLite has verified the copy.
	return config.WriteJSON(filepath.Join(root, "hub.json"), cfg)
}
