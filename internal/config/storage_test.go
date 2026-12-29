package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStoragePoolConfig(t *testing.T) {
	root := t.TempDir()
	pool := StoragePool{Project: "shop", Name: "vault", WorkerID: "worker", RepositoryIDs: []string{Hash([]byte("a"))}, UsageFile: "samples/usage.json"}
	path := filepath.Join(root, "hub.json")
	h := Hub{Listen: "127.0.0.1:8080", DB: "hub.db", Actors: []Actor{{ID: "reader", Project: "shop", Role: "viewer", TokenHash: Hash([]byte("token"))}}, Workers: []Registration{{Project: "shop", ID: "worker", Fingerprint: Hash([]byte("cert"))}}, StoragePools: []StoragePool{pool}}
	if err := WriteJSON(path, h); err != nil {
		t.Fatal(err)
	}
	var got Hub
	if err := Load(path, &got); err != nil || got.StoragePools[0].UsageFile != filepath.Join(root, pool.UsageFile) {
		t.Fatal("resolve before first sample", err)
	}
	p := got.StoragePools[0]
	for _, field := range []string{"project", "worker", "name", "file", "empty", "id", "repeated", "duplicate-name", "duplicate-repo", "duplicate-file"} {
		other := p
		other.Name = "second"
		other.UsageFile = filepath.Join(root, "b")
		other.RepositoryIDs = []string{Hash([]byte("b"))}
		switch field {
		case "project":
			other.Project = "other"
		case "worker":
			other.WorkerID = "unregistered"
		case "name":
			other.Name = "../bad"
		case "file":
			other.UsageFile = ""
		case "empty":
			other.RepositoryIDs = nil
		case "id":
			other.RepositoryIDs = []string{"alias"}
		case "repeated":
			other.RepositoryIDs = append(other.RepositoryIDs, other.RepositoryIDs[0])
		case "duplicate-name":
			other.Name = p.Name
		case "duplicate-repo":
			other.RepositoryIDs = p.RepositoryIDs
		case "duplicate-file":
			other.UsageFile = p.UsageFile
		}
		got.StoragePools = []StoragePool{p, other}
		if err := got.Validate(); err == nil {
			t.Errorf("accepted %s", field)
		}
	}
}

func TestStorageReadingScopeAndBounds(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "reading")
	pool := StoragePool{Project: "shop", WorkerID: "worker", Name: "vault", UsageFile: path}
	const body = `{"project":"shop","workerId":"worker","name":"vault","at":"2026-01-02T03:04:05Z","kind":"quota","usedBytes":0,"totalBytes":100}`
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	check := func(s string, valid bool) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		if _, ok := pool.ReadUsage(now); ok != valid {
			t.Fatalf("unexpected validity %v for %.180s", ok, s)
		}
	}
	check(body, true)
	for _, change := range [][2]string{{"shop", "other"}, {`"worker"`, `"unbound"`}, {"vault", "other"}, {"2026-", "2027-"}, {"quota", "other"}, {"quota", "current-objects"}, {"100", "0"}, {"100", "9007199254740992"}, {`"usedBytes":0,`, ""}, {":0,", ":null,"}, {":0,", ":-1,"}, {"}", `,"path":"hidden"}`}, {"}", "} {}"}, {"}", "}" + strings.Repeat(" ", 4096)}} {
		check(strings.Replace(body, change[0], change[1], 1), false)
	}
	check(body, true)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, ok := pool.ReadUsage(now); ok {
		t.Fatal("world readable")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	pool.UsageFile = filepath.Join(root, "link")
	if err := os.Symlink(path, pool.UsageFile); err != nil {
		t.Fatal(err)
	}
	if _, ok := pool.ReadUsage(now); ok {
		t.Fatal("link")
	}
}
