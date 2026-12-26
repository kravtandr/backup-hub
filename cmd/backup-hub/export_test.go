package main

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

func TestExportOfLiveHub(t *testing.T) {
	root := t.TempDir()
	init := filepath.Join(root, "install")
	if err := run(t.Context(), []string{"init", "--dir", init}, io.Discard); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(init, "hub", "hub.json")
	var original config.Hub
	if err := config.Load(path, &original); err != nil {
		t.Fatal(err)
	}
	active, err := store.Open(original.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer active.Close()
	change := func(value string) {
		t.Helper()
		if err := active.Within(func(tx *store.Tx) error { tx.Put("metadata", "last", value); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	change("before")
	plan := model.Plan{Policy: model.Policy{Project: "studio", BackupSpec: model.BackupSpec{Name: "documents"}}, Revision: 2, AckRevision: 2}
	cmd := model.Run{Project: "studio", ID: model.ID("run"), State: "queued"}
	if err = active.Within(func(tx *store.Tx) error {
		tx.Put("plans", "studio/documents", plan)
		tx.Put("commands", "studio/primary/"+cmd.ID, cmd)
		tx.Put("unissued", cmd.Key(), true)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, "private export")
	args := []string{"export-state", "--config", path, "--dir", out}
	if err := run(t.Context(), args, io.Discard); err != nil {
		t.Fatal(err)
	}
	change("after")
	if err := run(t.Context(), args, io.Discard); err == nil {
		t.Fatal("replaced export")
	}
	var restored config.Hub
	if err := config.Load(filepath.Join(out, "hub.json"), &restored); err != nil {
		t.Fatal(err)
	}
	if restored.DB == original.DB || !reflect.DeepEqual(restored.Actors, original.Actors) || !reflect.DeepEqual(restored.Workers, original.Workers) {
		t.Fatal("wrong restored manifest")
	}
	fi, err := os.Stat(restored.DB)
	if err != nil || fi.Mode().Perm() != 0600 {
		t.Fatal("database is not private")
	}
	if _, err = os.Stat(restored.TLS.KeyFile); !os.IsNotExist(err) {
		t.Fatal("identity key included")
	}
	recovery, err := store.Open(restored.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer recovery.Close()
	for _, db := range []*store.DB{active, recovery} {
		if err = db.Within(func(tx *store.Tx) error {
			var p model.Plan
			var queued model.Run
			var unissued bool
			if !tx.Get("commands", "studio/primary/"+cmd.ID, &queued) || queued.ID != cmd.ID || !tx.Get("plans", "studio/documents", &p) || p.Revision != 2 {
				t.Fatal("export lost history")
			}
			marker := tx.Get("unissued", cmd.Key(), &unissued) && unissued
			if marker != (db == active) || (p.AckRevision == 2) != (db == active) {
				t.Fatal("incorrect exported receipts", marker, p)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err = recovery.Within(func(tx *store.Tx) error {
		var value string
		if !tx.Get("metadata", "last", &value) || value != "before" {
			t.Fatal("inconsistent snapshot", value)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
