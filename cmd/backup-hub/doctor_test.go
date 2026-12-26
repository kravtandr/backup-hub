package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/hub"
	"github.com/kravtandr/backup-hub/internal/store"
)

func TestAutomaticExportAndDoctor(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "sample")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(config.Init(root, "127.0.0.1", 8443, "studio", "worker-one"))
	path := filepath.Join(root, "hub", "hub.json")
	var cfg config.Hub
	must(config.Load(path, &cfg))
	cfg.AutoExport = &config.AutoExport{Directory: filepath.Join(dir, "copies"), Interval: "PT1H"}
	path = filepath.Join(root, "hub", "test.json")
	must(config.WriteJSON(path, cfg))
	must(config.Load(path, &cfg))
	var out bytes.Buffer
	check := func() {
		out.Reset()
		must(run(t.Context(), []string{"doctor", "--config", path}, &out))
		if !json.Valid(out.Bytes()) || strings.Contains(out.String(), dir) || strings.Contains(out.String(), cfg.Actors[0].TokenHash) {
			t.Fatal("diagnosis leaked installation details")
		}
	}
	must(os.Mkdir(cfg.AutoExport.Directory, 0700))
	check()
	if _, err := os.Stat(cfg.DB); !os.IsNotExist(err) {
		t.Fatal("doctor created database")
	}
	db, err := store.Open(cfg.DB)
	must(err)
	defer db.Close()
	check()
	if !strings.Contains(out.String(), "sqlite_quick_check") {
		t.Fatal("missing SQLite check")
	}
	clock := time.Now().UTC()
	h := &hub.Hub{DB: db, Config: cfg, Clock: func() time.Time { return clock }}
	count := func(want int) {
		t.Helper()
		files, err := os.ReadDir(cfg.AutoExport.Directory)
		must(err)
		if len(files) != want {
			t.Fatalf("got %d exports, want %d", len(files), want)
		}
		for _, f := range files {
			must(store.Check(t.Context(), filepath.Join(cfg.AutoExport.Directory, f.Name(), "hub.db")))
		}
	}
	must(automaticExport(t.Context(), h, path))
	must(automaticExport(t.Context(), h, path))
	count(1)
	clock = clock.Add(time.Hour)
	must(os.Chmod(cfg.AutoExport.Directory, 0755))
	if automaticExport(t.Context(), h, path) == nil {
		t.Fatal("allowed exposed directory")
	}
	must(db.Within(func(tx *store.Tx) error {
		if tx.Count("open", "studio/export/") != 1 {
			t.Fatal("missing incident")
		}
		return nil
	}))
	must(os.Chmod(cfg.AutoExport.Directory, 0700))
	must(automaticExport(t.Context(), h, path))
	count(1)
	clock = clock.Add(15 * time.Minute)
	must(automaticExport(t.Context(), h, path))
	count(2)
	must(db.Within(func(tx *store.Tx) error {
		if tx.Count("open", "studio/export/") != 0 {
			t.Fatal("export incident not closed")
		}
		return nil
	}))
}
