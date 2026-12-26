package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/fixture"
	"github.com/kravtandr/backup-hub/internal/model"
)

// Disposable HTTPS subset of S3, sufficient for a small restic bucket.
// This does not test signatures, provider lifecycle or multipart uploads.
func syntheticBucket(t *testing.T, repo config.Repository) config.Repository {
	t.Helper()
	var mu sync.Mutex
	data := map[string][]byte{}
	const prefix = "/bucket/"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
			w.WriteHeader(403)
			return
		}
		query := r.URL.Query()
		key := strings.TrimPrefix(r.URL.Path, prefix)
		if r.URL.Path == "/bucket" || r.URL.Path == prefix {
			w.Header().Set("Content-Type", "application/xml")
			if query.Has("location") {
				fmt.Fprint(w, `<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`)
				return
			}
			fmt.Fprint(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>bucket</Name><IsTruncated>false</IsTruncated>`)
			var keys []string
			for k := range data {
				if strings.HasPrefix(k, query.Get("prefix")) {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
			for _, k := range keys {
				fmt.Fprintf(w, `<Contents><Key>%s</Key><LastModified>2026-01-02T03:04:05.000Z</LastModified><ETag>"test"</ETag><Size>%d</Size><StorageClass>STANDARD</StorageClass></Contents>`, k, len(data[k]))
			}
			fmt.Fprint(w, `</ListBucketResult>`)
			return
		}
		if !strings.HasPrefix(key, "studio/") {
			w.WriteHeader(403)
			return
		}
		w.Header().Set("ETag", `"test"`)
		switch r.Method {
		case "PUT":
			b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
			if err != nil {
				w.WriteHeader(400)
				return
			}
			data[key] = b
		case "DELETE":
			if !strings.HasPrefix(key, "studio/locks/") {
				t.Error("unexpected request to remove data")
				w.WriteHeader(403)
				return
			}
			delete(data, key)
			w.WriteHeader(204)
		case "HEAD", "GET":
			b, ok := data[key]
			if !ok {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(404)
				fmt.Fprint(w, `<Error><Code>NoSuchKey</Code><Message>missing</Message></Error>`)
				return
			}
			http.ServeContent(w, r, key, time.Unix(1, 0), bytes.NewReader(b))
		default:
			t.Errorf("unexpected S3 request %s", r.Method)
			w.WriteHeader(405)
		}
	}))
	t.Cleanup(server.Close)
	dir := t.TempDir()
	file := func(name, value string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	repo.Location = "s3:" + server.URL + "/bucket/studio"
	repo.CACert = file("ca.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})))
	repo.SecretFiles = map[string]string{"AWS_ACCESS_KEY_ID": file("id", model.ID("test")), "AWS_SECRET_ACCESS_KEY": file("key", model.ID("test")), "AWS_DEFAULT_REGION": file("region", "us-east-1")}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	response, err := restic(ctx, repo, "", "init")
	var out struct {
		ID string `json:"id"`
	}
	if err != nil || json.Unmarshal(response, &out) != nil || !model.Digest(out.ID) {
		t.Fatal("init bucket", err)
	}
	repo.ID = out.ID
	return repo
}

func TestLoopbackS3PrimaryAndReplica(t *testing.T) {
	if testing.Short() {
		t.Skip("restic integration")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	c, err := fixture.Seed(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c.Repositories[0] = syntheticBucket(t, c.Repositories[0])
	e := Engine{Config: c}
	p := fixture.Plan(c)
	run := func(p model.Plan, k string) model.Run { return model.NewRun(p, k, "manual", time.Now().UTC()) }
	b := e.Execute(ctx, run(p, "backup"))
	if !b.Trusted() {
		t.Fatal("S3 backup", b.Code)
	}
	check := func(p model.Plan, b model.Run) {
		t.Helper()
		v, ids := e.ExecuteObserved(ctx, run(p, "verify"), nil, nil)
		if v.State != "succeeded" || len(ids) != 1 || ids[0] != b.SnapshotID {
			t.Fatal("S3 verify", v.Code, len(ids))
		}
		d := run(p, "test")
		d.SnapshotID = b.SnapshotID
		d.TargetRef = "sandbox"
		if r := e.Execute(ctx, d); r.State != "succeeded" {
			t.Fatal("S3 restore", r.Code)
		}
	}
	check(p, b)
	src, err := fixture.Seed(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	primary := fixture.Plan(src)
	primary.Name = "primary"
	original := (Engine{Config: src}).Execute(ctx, run(primary, "backup"))
	if !original.Trusted() {
		t.Fatal(original.Code)
	}
	from := src.Repositories[0]
	from.Ref = "upstream"
	c.Repositories = append(c.Repositories, from)
	c.Sources[0].Path = ""
	c.Rules[0].ReplicaOf, c.Rules[0].CopyFromRef = primary.Name, from.Ref
	e.Config = c
	p.Name, p.ReplicaOf, p.OriginRepositoryID = "s3copy", primary.Name, from.ID
	r := model.NewRun(p, "backup", "replica", time.Now().UTC())
	r.Origin = &model.Origin{RunID: original.ID, RepositoryID: from.ID, SnapshotID: original.SnapshotID}
	r.DataAt, r.Bytes, r.Files = original.DataAt, original.Bytes, original.Files
	copied := e.Execute(ctx, r)
	if !copied.Trusted() {
		t.Fatal("S3 copy", copied.Code)
	}
	e.Config.Repositories[1].Location = t.TempDir()
	check(p, copied)
}
