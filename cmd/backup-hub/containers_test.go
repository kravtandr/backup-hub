package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/kravtandr/backup-hub/internal/config"
)

func TestContainerBootstrap(t *testing.T) {
	if testing.Short() {
		t.Skip("uses real restic")
	}
	dir := filepath.Join(t.TempDir(), "private")
	args := []string{"init-containers", "--dir", dir, "--port", "19443", "--project", "shop", "--worker", "shelf"}
	if err := run(t.Context(), args, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), args, io.Discard); err == nil {
		t.Fatal("reused a private installation")
	}
	var h config.Hub
	var w config.Worker
	var local, service config.Client
	for file, cfg := range map[string]any{
		"hub/hub.json": &h, "worker/worker.json": &w, "agent/client.json": &local, "agent/service.json": &service,
	} {
		if err := config.Load(filepath.Join(dir, file), cfg); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	if h.Listen != "0.0.0.0:8443" || h.DB != "/state/hub.db" || w.DB != "/state/worker.db" ||
		w.URL != "https://backup-hub:8443" || local.URL != "https://127.0.0.1:19443" || service.URL != w.URL ||
		w.Project != "shop" || w.ID != "shelf" || h.Workers[0].ID != w.ID {
		t.Fatal("unexpected bindings")
	}
	tls, err := h.TLS.Server()
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificates[0].Leaf
	if cert.VerifyHostname("127.0.0.1") != nil || cert.VerifyHostname("backup-hub") != nil ||
		cert.VerifyHostname("example.org") == nil {
		t.Fatal("unexpected TLS names")
	}
	if w.Repository("vault").Location != "/vault/repo" || w.Source("documents").Path != "/source" ||
		w.Destination("sandbox").Root != "/state/sandbox" || w.Destination("recovery").Root != "/state/recovery" {
		t.Fatal("incorrect worker mount paths")
	}
	if _, err := config.Secret(w.Repository("vault").PasswordFile); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"vault/repo/config", "files/proof.txt", "hub-data", "worker-data/recovery", "worker-data/sandbox"} {
		info, err := os.Stat(filepath.Join(dir, file))
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatalf("missing or insecure %s", file)
		}
	}
}

func TestLocalInitDoesNotExposeService(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	if err := run(t.Context(), []string{"init", "--dir", dir}, io.Discard); err != nil {
		t.Fatal(err)
	}
	var h config.Hub
	if err := config.Load(filepath.Join(dir, "hub/hub.json"), &h); err != nil {
		t.Fatal(err)
	}
	tls, err := h.TLS.Server()
	if err != nil {
		t.Fatal(err)
	}
	if h.Listen != "127.0.0.1:8443" || tls.Certificates[0].Leaf.VerifyHostname("backup-hub") == nil {
		t.Fatal("ordinary init acquired a service binding")
	}
}
