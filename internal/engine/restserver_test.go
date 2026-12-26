//go:build restserver

package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/fixture"
	"github.com/kravtandr/backup-hub/internal/model"
)

func TestAppendOnlyStorage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	root := t.TempDir()
	ca := filepath.Join(root, "pki")
	if err := config.Init(ca, "127.0.0.1", 8443, "studio", "worker-one"); err != nil {
		t.Fatal(err)
	}
	cert := filepath.Join(ca, "hub")
	data := filepath.Join(root, "storage")
	if err := os.Mkdir(data, 0700); err != nil {
		t.Fatal(err)
	}
	passwordFile := filepath.Join(root, "users")
	var password string
	for i, user := range []string{"primary", "other"} {
		key := make([]byte, 24)
		if _, err := rand.Read(key); err != nil {
			t.Fatal(err)
		}
		passwd := hex.EncodeToString(key)
		opts := "-iB"
		if i == 0 {
			opts = "-ciB"
			password = passwd
		}
		cmd := exec.CommandContext(ctx, "htpasswd", opts, passwordFile, user)
		cmd.Stdin = strings.NewReader(passwd + "\n")
		if err := cmd.Run(); err != nil {
			t.Fatal("htpasswd", err)
		}
		if err := os.WriteFile(filepath.Join(root, user), []byte(passwd), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "user"), []byte("primary"), 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()
	server := exec.CommandContext(ctx, "rest-server", "--listen", addr, "--path", data, "--tls", "--tls-cert", filepath.Join(cert, "identity.pem"), "--tls-key", filepath.Join(cert, "identity.key"), "--private-repos", "--append-only", "--htpasswd-file", passwordFile)
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = server.Wait() }()
	for i := 0; i < 100; i++ {
		l, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			l.Close()
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	c, err := fixture.Seed(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &c.Repositories[0]
	endpoint := "https://" + addr + "/primary/repo/"
	r.Location = "rest:" + endpoint
	r.Protection = "append-only"
	r.CACert = filepath.Join(cert, "ca.pem")
	r.SecretFiles = map[string]string{"RESTIC_REST_USERNAME": filepath.Join(root, "user"), "RESTIC_REST_PASSWORD": filepath.Join(root, "primary")}
	reply, err := restic(ctx, *r, "", "init")
	if err != nil {
		t.Fatal("init", err)
	}
	var id struct {
		ID string `json:"id"`
	}
	if err = json.Unmarshal(reply, &id); err != nil {
		t.Fatal(err)
	}
	r.ID = id.ID
	if err = c.Validate(); err != nil {
		t.Fatal(err)
	}
	e := Engine{Config: c}
	b := e.Execute(ctx, model.NewRun(fixture.Plan(c), "backup", "manual", time.Now().UTC()))
	if !b.Full() {
		t.Fatal("backup", b)
	}
	checkRemoteCopy(t, ctx, *r, b, "local")
	checkRemoteCopy(t, ctx, *r, b, "s3")
	client, err := (config.TLS{CAFile: r.CACert}).HTTPClient()
	if err != nil {
		t.Fatal(err)
	}
	other, err := config.Secret(filepath.Join(root, "other"))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ method, path, user, pass string }{
		{"GET", "config", "other", other},
		{"DELETE", "snapshots/" + b.SnapshotID, "primary", password},
	} {
		req, err := http.NewRequestWithContext(ctx, test.method, endpoint+test.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth(test.user, test.pass)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal("transport failed")
		}
		resp.Body.Close()
		if resp.StatusCode != 403 && resp.StatusCode != 401 {
			t.Fatal(test.method, resp.StatusCode)
		}
	}
	d := model.NewRun(fixture.Plan(c), "test", "manual", time.Now().UTC())
	d.SnapshotID = b.SnapshotID
	d.TargetRef = "sandbox"
	if got := e.Execute(ctx, d); got.State != "succeeded" {
		t.Fatal(got)
	}
}

// A different worker pulls the exact point from the HTTPS-only server.
// It has no source directory binding. The server allows locking, not pruning.
func checkRemoteCopy(t *testing.T, ctx context.Context, source config.Repository, b model.Run, backend string) {
	t.Helper()
	c, err := fixture.Seed(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source.Ref = "upstream"
	c.ID = backend + "-worker"
	if backend == "s3" {
		// restic accepts a single CA bundle for its source and destination.
		dest := syntheticBucket(t, c.Repositories[0])
		roots := filepath.Join(t.TempDir(), "roots.pem")
		var bundle []byte
		for _, path := range []string{source.CACert, dest.CACert} {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			bundle = append(bundle, b...)
		}
		if err = os.WriteFile(roots, bundle, 0600); err != nil {
			t.Fatal(err)
		}
		source.CACert, dest.CACert = roots, roots
		c.Repositories[0] = dest
	}
	c.Sources[0].Path = ""
	c.Repositories = append(c.Repositories, source)
	c.Rules[0].ReplicaOf = b.Policy
	c.Rules[0].CopyFromRef = source.Ref
	if err = c.Validate(); err != nil {
		t.Fatal(err)
	}
	p := fixture.Plan(c)
	p.ReplicaOf, p.OriginRepositoryID, p.Name = b.Policy, source.ID, backend+"-replica"
	copy := model.NewRun(p, "backup", "replica", time.Now().UTC())
	copy.DataAt, copy.Files, copy.Bytes = b.DataAt, b.Files, b.Bytes
	copy.Origin = &model.Origin{RepositoryID: source.ID, RunID: b.ID, SnapshotID: b.SnapshotID}
	got := (Engine{Config: c}).Execute(ctx, copy)
	if !got.Trusted() || got.SnapshotID == b.SnapshotID || !got.Point().Equal(b.Point()) {
		t.Fatal(backend, "remote replica", got.Code)
	}
	// Remove access to the primary without changing its declared backend.
	c.Repositories[1].PasswordFile = filepath.Join(t.TempDir(), "unavailable")
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	test := model.NewRun(p, "test", "manual", time.Now().UTC())
	test.SnapshotID, test.TargetRef = got.SnapshotID, "sandbox"
	if restored := (Engine{Config: c}).Execute(ctx, test); restored.State != "succeeded" {
		t.Fatal(backend, "standalone restore", restored.Code)
	}
}
