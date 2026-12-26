package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/store"
)

func TestProjectRegistrationAndExport(t *testing.T) {
	root := t.TempDir()
	initial, shop := filepath.Join(root, "base"), filepath.Join(root, "shop")
	runOK := func(args ...string) []byte {
		t.Helper()
		var b bytes.Buffer
		if err := run(t.Context(), args, &b); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	runOK("init", "--dir", initial)
	args := []string{"project-init", "--dir", shop, "--authority", filepath.Join(initial, "authority"), "--url", "https://127.0.0.1:8443", "--project", "shop", "--worker", "shop-work", "--agent", "shop-bot"}
	msg := runOK(args...)
	if run(t.Context(), args, io.Discard) == nil {
		t.Fatal("replaced accepted registration")
	}
	load := func(path string, dst any) {
		t.Helper()
		if err := config.Load(path, dst); err != nil {
			t.Fatal(err)
		}
	}
	var agent config.Client
	var worker config.Worker
	load(filepath.Join(shop, "agent", "client.json"), &agent)
	load(filepath.Join(shop, "worker", "worker.json"), &worker)
	token, err := config.Secret(agent.TokenFile)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(shop, "shop.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(msg, []byte(token)) || bytes.Contains(msg, []byte(config.Hash([]byte(token)))) || bytes.Contains(raw, []byte(token)) || bytes.Contains(raw, []byte("PRIVATE KEY")) {
		t.Fatal("private enrollment material exposed")
	}
	path := filepath.Join(initial, "hub", "hub.json")
	var standalone config.Hub
	load(path, &standalone)
	if len(standalone.Actors) != 2 || len(standalone.Workers) != 1 || len(standalone.Actors[0].Projects) != 0 {
		t.Fatal("issue granted rights before installation")
	}
	registration := filepath.Join(standalone.ProjectsDir, "shop.json")
	if err = os.WriteFile(registration, raw, 0600); err != nil {
		t.Fatal(err)
	}
	var multi config.Hub
	load(path, &multi)
	if len(multi.Actors) != 3 || !reflect.DeepEqual(multi.Actors[0].Projects, []string{"shop"}) || len(multi.Actors[1].Projects) > 0 || multi.Actors[2].Role != "agent" || multi.Actors[2].TokenHash != config.Hash([]byte(token)) || multi.Actors[2].Project != "shop" || worker.Project != "shop" || multi.Workers[1].ID != worker.ID {
		t.Fatal("wrong project grants")
	}
	// An exported Hub can be recovered without the original projects directory.
	db := filepath.Join(root, "export")
	initialDB, err := store.Open(multi.DB)
	if err != nil {
		t.Fatal(err)
	}
	if err = initialDB.Close(); err != nil {
		t.Fatal(err)
	}
	runOK("export-state", "--config", path, "--dir", db)
	var restored config.Hub
	load(filepath.Join(db, "hub.json"), &restored)
	if restored.ProjectsDir == multi.ProjectsDir || !reflect.DeepEqual(restored.Actors, multi.Actors) || !reflect.DeepEqual(restored.Workers, multi.Workers) {
		t.Fatal("project registration lost during export")
	}
	for _, tc := range [][2]string{{"shop-bot", "agent"}, {"shop-work", "worker-one"}, {"owner", "agent"}, {"shop", "studio"}, {"tokenHash", "unknown"}} {
		changed := bytes.ReplaceAll(raw, []byte(`"`+tc[0]+`"`), []byte(`"`+tc[1]+`"`))
		if err = os.WriteFile(registration, changed, 0600); err != nil {
			t.Fatal(err)
		}
		if config.Load(path, &config.Hub{}) == nil {
			t.Fatalf("accepted changed registration %s", tc[0])
		}
	}
	if err = os.WriteFile(registration, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(registration, 0644); err != nil {
		t.Fatal(err)
	}
	if config.Load(path, &config.Hub{}) == nil {
		t.Fatal("accepted public registration file")
	}
}
