package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/hub"
	"github.com/kravtandr/backup-hub/internal/model"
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

func automaticExport(ctx context.Context, h *hub.Hub, configPath string) error {
	cfg := h.Config.AutoExport
	if cfg == nil {
		return nil
	}
	return h.ExportDue(ctx, func(ctx context.Context) error {
		info, err := os.Lstat(cfg.Directory)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return errors.New("private export directory required")
		}
		var fresh config.Hub
		if config.Load(configPath, &fresh) != nil || !reflect.DeepEqual(fresh, h.Config) {
			return errors.New("restart Hub after configuration changes")
		}
		name := time.Now().UTC().Format("20060102T150405Z") + "-" + model.ID("state")
		ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		defer cancel()
		return exportState(ctx, configPath, filepath.Join(cfg.Directory, name))
	})
}
