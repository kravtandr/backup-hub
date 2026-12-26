package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/engine"
	"github.com/kravtandr/backup-hub/internal/health"
	"github.com/kravtandr/backup-hub/internal/store"
)

type finding struct {
	Check string `json:"check"`
	State string `json:"state"`
	Ref   string `json:"ref,omitempty"`
}
type diagnostics []finding

func (d *diagnostics) check(name, ref string, ok bool) {
	state := "pass"
	if !ok {
		state = "fail"
	}
	*d = append(*d, finding{name, state, ref})
}
func (d *diagnostics) warn(name, ref string) { *d = append(*d, finding{name, "warning", ref}) }
func (d *diagnostics) capacity(name, ref, path string) {
	v := health.Space(name, ref, path, time.Now())
	d.check(name, ref, v.Total > 0 && v.Available > 0)
	if health.Low(v) {
		d.warn("low_disk_space", ref)
	}
}
func (d *diagnostics) secret(name, ref, path string) {
	_, err := config.Secret(path)
	d.check(name, ref, err == nil)
}
func (d *diagnostics) local(ctx context.Context, t config.TLS, id, path string) {
	at, err := t.Identity(id)
	d.check("tls_identity", id, err == nil)
	if err == nil && time.Until(at) < 30*24*time.Hour {
		d.warn("certificate_expiring", id)
	}
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		d.warn("sqlite_not_initialized", id)
	} else {
		d.check("sqlite_quick_check", id, store.Check(ctx, path) == nil)
	}
	d.capacity("state_volume", id, filepath.Dir(path))
}
func (d *diagnostics) worker(ctx context.Context, w config.Worker, probe bool) {
	d.local(ctx, w.TLS, w.ID, w.DB)
	d.check("restic_version", w.ID, engine.CheckVersion(ctx) == nil)
	d.capacity("staging_volume", w.ID, os.TempDir())
	if len(w.Rules) == 0 {
		d.warn("no_rules", w.ID)
	}
	tools := map[string]bool{}
	pg := func(ref string, p *config.PG, commands ...string) {
		info, err := os.Lstat(p.PassFile)
		d.check("postgres_credentials", ref, err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0 && info.Size() > 0)
		for _, cmd := range commands {
			if !tools[cmd] {
				_, err := exec.LookPath(cmd)
				d.check(cmd, "", err == nil)
				tools[cmd] = true
			}
		}
	}
	for _, s := range w.Sources {
		if s.Path != "" {
			fi, err := os.Lstat(s.Path)
			d.check("source_directory", s.Ref, err == nil && fi.IsDir())
		}
		if s.Postgres != nil {
			pg(s.Ref, s.Postgres, "pg_dump")
		}
	}
	for _, t := range w.Targets {
		fi, err := os.Lstat(t.Root)
		d.check("isolated_target_directory", t.Ref, err == nil && fi.IsDir())
		if t.Postgres != nil {
			pg(t.Ref, t.Postgres, "psql", "createdb", "dropdb", "pg_restore")
		}
	}
	for _, r := range w.Rules {
		if r.RestoreOnly || r.ReplicaOf != "" {
			continue
		}
		if r.MonitorFile == "" {
			d.warn("monitor_not_configured", r.SourceRef)
			continue
		}
		endpoint, e := config.Secret(r.MonitorFile)
		u, parseErr := url.Parse(endpoint)
		d.check("monitor_configuration", r.SourceRef, e == nil && parseErr == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil)
	}
	for _, r := range w.Repositories {
		d.secret("repository_password", r.Ref, r.PasswordFile)
		for _, f := range r.SecretFiles {
			d.secret("repository_credential", r.Ref, f)
		}
		if r.Backend() == "local" {
			d.capacity("repository_volume", r.Ref, r.Location)
		}
		if probe {
			d.check("repository_identity_read", r.Ref, engine.Probe(ctx, r) == nil)
		}
	}
	if probe {
		valid := false
		cl, err := w.TLS.HTTPClient()
		if err == nil {
			req, err := http.NewRequestWithContext(ctx, "GET", w.URL+"/v1/worker/ready", nil)
			if err == nil {
				if res, err := cl.Do(req); err == nil {
					var reply struct{ Project, WorkerID string }
					valid = res.StatusCode == 200 && json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&reply) == nil && reply.Project == w.Project && reply.WorkerID == w.ID
					res.Body.Close()
				}
			}
			cl.CloseIdleConnections()
		}
		d.check("hub_mtls_registration", w.ID, valid)
	} else {
		d.warn("network_not_probed", w.ID)
	}
}

// Only fixed check names and validated local aliases reach the report. Never
// contact Telegram or heartbeat endpoints, including in explicit probe mode.
func doctor(ctx context.Context, path string, probe bool, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var d diagnostics
	var w config.Worker
	var h config.Hub
	switch {
	case config.Load(path, &w) == nil:
		d.check("worker_configuration", w.ID, true)
		d.worker(ctx, w, probe)
	case config.Load(path, &h) == nil && !probe:
		d.check("hub_configuration", "", true)
		d.local(ctx, h.TLS, "", h.DB)
		for _, p := range h.Telegram {
			d.secret("notification_credential", p.ID, p.TokenFile)
		}
		if len(h.Telegram) == 0 {
			d.warn("notifications_not_configured", "")
		}
		if e := h.AutoExport; e == nil {
			d.warn("export_not_configured", "")
		} else {
			info, err := os.Lstat(e.Directory)
			d.check("private_export_directory", "", err == nil && info.IsDir() && info.Mode().Perm()&0077 == 0)
			d.capacity("export_volume", "", e.Directory)
		}
	default:
		d.check("configuration_or_mode", "", false)
	}
	if err := json.NewEncoder(out).Encode(d); err != nil {
		return err
	}
	for _, f := range d {
		if f.State == "fail" {
			return errors.New("diagnostic checks failed")
		}
	}
	return nil
}
