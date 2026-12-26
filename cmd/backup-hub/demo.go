package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kravtandr/backup-hub/internal/client"
	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/fixture"
	"github.com/kravtandr/backup-hub/internal/hub"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
	"github.com/kravtandr/backup-hub/web"
)

// The demo never loads the user's configuration. All state, credentials and
// repositories are fresh, private and disposable. Only the sandbox UI can use
// a session without pasting a token. The worker still uses real mTLS.
func demo(parent context.Context, port int, out io.Writer) error {
	if port < 0 || port > 65535 {
		return errors.New("invalid demo port")
	}
	root, err := os.MkdirTemp("", "backup-hub-demo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	local, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return err
	}
	defer local.Close()
	api, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer api.Close()
	home := filepath.Join(root, "install")
	if err = config.Init(home, "127.0.0.1", api.Addr().(*net.TCPAddr).Port, "studio", "worker-one"); err != nil {
		return err
	}
	var hc config.Hub
	var wc config.Worker
	var cc config.Client
	for path, cfg := range map[string]any{"hub/hub.json": &hc, "worker/worker.json": &wc, "owner/client.json": &cc} {
		if err = config.Load(filepath.Join(home, path), cfg); err != nil {
			return err
		}
	}
	data, err := fixture.Seed(parent, root)
	if err != nil {
		return err
	}
	data.TLS = wc.TLS
	data.URL = wc.URL
	for i, name := range []string{"assets", "reports", "archive"} {
		path := filepath.Join(root, name)
		if err = os.Mkdir(path, 0700); err != nil {
			return err
		}
		content := []byte(strings.Repeat(name+" backup-hub example\n", 1234*(i+1)))
		if err = os.WriteFile(filepath.Join(path, name+".txt"), content, 0600); err != nil {
			return err
		}
		data.Sources = append(data.Sources, config.Source{Ref: name, Kind: "files", Path: path, RequiredFiles: []string{name + ".txt"}})
		rule := data.Rules[0]
		rule.SourceRef = name
		data.Rules = append(data.Rules, rule)
	}
	if err = data.Validate(); err != nil {
		return err
	}
	db, err := store.Open(hc.DB)
	if err != nil {
		return err
	}
	defer db.Close()
	h := &hub.Hub{Config: hc, DB: db}
	cl, err := client.New(cc)
	if err != nil {
		return err
	}
	token, err := config.Secret(cc.TokenFile)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	stop := make(chan error, 4)
	spawn := func(f func() error) {
		wg.Go(func() {
			err := f()
			if ctx.Err() == nil {
				stop <- err
				cancel()
			}
		})
	}
	spawn(func() error { return runPanel(ctx, h, api) })
	spawn(func() error { return serveWorker(ctx, data) })
	spawn(func() error {
		handler := h.Handler(web.Bundle())
		return serve(ctx, server(demoAccess(handler, local.Addr().String(), token)), local, false)
	})
	spawn(func() error { return seedDemo(ctx, cl, data) })
	fmt.Fprintln(out, "Backup Hub demo     http://"+local.Addr().String())
	fmt.Fprintln(out, "Temporary CLI       "+filepath.Join(filepath.Dir(cc.TokenFile), "client.json"))
	fmt.Fprintln(out, "Local synthetic data only. Stop with Ctrl+C to discard this sandbox.")
	<-ctx.Done()
	select {
	case err := <-stop:
		return err
	default:
		return nil
	}
}

func demoAccess(next http.Handler, host, token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host || r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+host {
			http.Error(w, "loopback only", http.StatusForbidden)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			if r.Header.Get("X-Backup-Hub") != "console" {
				http.Error(w, "console only", http.StatusForbidden)
				return
			}
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w.Header().Set("X-Backup-Hub-Demo", "1")
		next.ServeHTTP(w, r)
	})
}

func seedDemo(ctx context.Context, c *client.Client, data config.Worker) error {
	ready := func(check func([]model.Plan) bool) error {
		until := time.Now().Add(25 * time.Second)
		for time.Now().Before(until) {
			status, err := c.Do(ctx, "status", client.Args{})
			var res struct {
				Workers  []model.Inventory `json:"workers"`
				Policies []model.Plan      `json:"policies"`
			}
			if err == nil && json.Unmarshal(status, &res) == nil && len(res.Workers) > 0 && check(res.Policies) {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(150 * time.Millisecond):
			}
		}
		return errors.New("demo worker did not synchronize")
	}
	if err := ready(func([]model.Plan) bool { return true }); err != nil {
		return err
	}
	for i, src := range data.Sources[:3] {
		p := fixture.Plan(data).Policy
		p.SourceRef = src.Ref
		p.Name = src.Ref
		p.Interval = []string{"PT6H", "PT1H", "P1D"}[i]
		p.MaxRecoveryPointAge = []string{"PT8H", "PT2H", "PT30H"}[i]
		p.RestoreTest = &model.RestoreTest{TargetRef: "sandbox", Interval: "P7D"}
		if _, err := c.Do(ctx, "policy-apply", client.Args{Policy: p}); err != nil {
			return err
		}
	}
	if err := ready(func(plans []model.Plan) bool {
		if len(plans) < 3 {
			return false
		}
		for _, v := range plans {
			if v.AckRevision != v.Revision {
				return false
			}
		}
		return true
	}); err != nil {
		return err
	}
	for _, src := range data.Sources[:3] {
		if _, err := c.Do(ctx, "backup", client.Args{Name: src.Ref, Key: model.ID("demo")}); err != nil {
			return err
		}
	}
	<-ctx.Done()
	return nil
}
