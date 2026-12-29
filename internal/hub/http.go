// Package hub owns the authenticated control plane. No repository address,
// source credential or restored payload is part of the HTTP API.
package hub

import (
	"bytes"
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/health"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

//go:embed openapi.json
var spec embed.FS

type Hub struct {
	poolReadings atomic.Pointer[map[string]config.StorageReading]
	Disk         health.Sampler
	DB           *store.DB
	Config       config.Hub
	Clock        func() time.Time
}

func (h *Hub) now() time.Time {
	if h.Clock != nil {
		return h.Clock().UTC()
	}
	return time.Now().UTC()
}

type fault struct {
	Status int
	Code   string
}

func (e fault) Error() string    { return e.Code }
func bad(code string) error      { return fault{400, code} }
func conflict(code string) error { return fault{409, code} }

var missing = fault{404, "NOT_FOUND"}
var denied = fault{403, "FORBIDDEN"}
var unauthenticated = fault{401, "UNAUTHORIZED"}

func response(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func reject(w http.ResponseWriter, err error) {
	var e fault
	if !errors.As(err, &e) {
		e = fault{500, "INTERNAL_ERROR"}
	}
	problem := model.APIError{Code: e.Code, Retryable: e.Status >= 500 || e.Status == 429}
	var detail manifestError
	if errors.As(err, &detail) {
		problem.PolicyIndex = &detail.index
	}
	response(w, e.Status, problem)
}

type call struct {
	h     *Hub
	tx    *store.Tx
	actor config.Actor
	req   *http.Request
	body  []byte
	now   time.Time
}
type endpoint func(*call) (any, error)

func (c *call) decode(dst any) error {
	if config.Decode(bytes.NewReader(c.body), dst) != nil {
		return bad("INVALID_JSON")
	}
	return nil
}
func (c *call) key(s string) string { return c.actor.Project + "/" + s }
func (c *call) audit(action, subject, detail string) {
	c.auditPolicy(action, subject, detail, 0)
}
func (c *call) auditPolicy(action, subject, detail string, revision int) {
	row := model.Audit{Project: c.actor.Project, Revision: revision, At: c.now, Actor: c.actor.ID, Action: action, Subject: subject, Detail: detail}
	c.tx.Put("audit", c.key(fmt.Sprintf("%020d/%s", c.now.UnixNano(), model.ID("a"))), row)
}

func (h *Hub) actor(r *http.Request) (config.Actor, error) {
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") || len(header) < 39 {
		return config.Actor{}, unauthenticated
	}
	hash := config.Hash([]byte(strings.TrimPrefix(header, "Bearer ")))
	for _, a := range h.Config.Actors {
		if subtle.ConstantTimeCompare([]byte(hash), []byte(a.TokenHash)) == 1 {
			return a, nil
		}
	}
	return config.Actor{}, unauthenticated
}

func (h *Hub) worker(r *http.Request) (config.Actor, error) {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 {
		return config.Actor{}, unauthenticated
	}
	cert := r.TLS.PeerCertificates[0]
	for _, reg := range h.Config.Workers {
		if cert.Subject.CommonName == reg.ID && config.Hash(cert.Raw) == reg.Fingerprint {
			return config.Actor{ID: reg.ID, Project: reg.Project, Role: "worker"}, nil
		}
	}
	return config.Actor{}, denied
}

// Resolve scope independently for every request. A multi-project token has
// no implicit working project. Workers are pinned by their certificate.
func scope(a config.Actor, r *http.Request, directory bool) (config.Actor, error) {
	values := r.Header.Values("X-Backup-Project")
	if r.URL.Query().Has("project") || len(values) > 1 || len(values) == 1 && (!model.Name(values[0]) || a.Role == "worker") {
		return config.Actor{}, bad("INVALID_PROJECT")
	}
	if len(values) == 0 {
		if len(a.Projects) > 0 && !directory {
			return config.Actor{}, bad("PROJECT_REQUIRED")
		}
		return a, nil
	}
	if values[0] != a.Project && !slices.Contains(a.Projects, values[0]) {
		return config.Actor{}, denied
	}
	if !directory {
		a.Project = values[0]
	}
	return a, nil
}

func (h *Hub) Handler(web fs.FS) http.Handler {
	mux := http.NewServeMux()
	handle := func(pattern, access string, fn endpoint) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			var a config.Actor
			var err error
			if access == "worker" {
				a, err = h.worker(r)
			} else {
				a, err = h.actor(r)
			}
			if err != nil {
				reject(w, err)
				return
			}
			// Record only a known actor's own project and a static route pattern,
			// never a rejected foreign project, user-supplied path or body.
			c := &call{h: h, actor: a, req: r, now: h.now()}
			refuse := func(err error) {
				var f fault
				if errors.As(err, &f) {
					if e := h.DB.Within(func(tx *store.Tx) error { c.tx = tx; c.audit("refused", pattern, f.Code); return nil }); e != nil {
						reject(w, e)
						return
					}
				}
				reject(w, err)
			}
			a, err = scope(a, r, access == "directory")
			if err != nil {
				refuse(err)
				return
			}
			c.actor = a
			if access == "owner" && a.Role != "owner" || access == "write" && a.Role == "viewer" {
				refuse(denied)
				return
			}
			data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, model.MaxRequestBytes))
			if err != nil {
				refuse(fault{413, "BODY_LIMIT"})
				return
			}
			if len(data) > 0 && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				refuse(fault{415, "EXPECTED_JSON"})
				return
			}
			var result any
			c.body = data
			err = h.DB.Within(func(tx *store.Tx) error {
				c.tx = tx
				var err error
				result, err = fn(c)
				return err
			})
			if err != nil {
				refuse(err)
				return
			}
			if text, ok := result.(exposition); ok {
				w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
				_, _ = io.WriteString(w, string(text))
				return
			}
			response(w, 200, result)
		})
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { response(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if h.DB == nil || h.DB.Ready(ctx) != nil {
			response(w, 503, map[string]string{"status": "unavailable"})
			return
		}
		response(w, 200, map[string]string{"status": "ready"})
	})
	mux.HandleFunc("GET /openapi.json", func(w http.ResponseWriter, r *http.Request) {
		b, _ := spec.ReadFile("openapi.json")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	})
	handle("GET /v1/projects", "directory", func(c *call) (any, error) {
		return model.Projects{APIVersion: model.Version, Default: c.actor.Project, Projects: append([]string{c.actor.Project}, c.actor.Projects...)}, nil
	})
	handle("POST /v1/projects/{project}/preview", "write", func(c *call) (any, error) { return c.project(false) })
	handle("PUT /v1/projects/{project}", "write", func(c *call) (any, error) { return c.project(true) })
	handle("GET /metrics", "read", (*call).metrics)
	handle("GET /v1/summary", "directory", (*call).summary)
	handle("GET /v1/reliability", "read", func(c *call) (any, error) { return c.reliability(), nil })
	handle("GET /v1/status", "read", (*call).status)
	handle("GET /v1/capabilities", "read", (*call).capabilities)
	handle("GET /v1/policies", "read", func(c *call) (any, error) { return store.List[model.Plan](c.tx, "plans", c.key("")), nil })
	handle("POST /v1/policies/preview", "write", func(c *call) (any, error) { return c.policy(false) })
	handle("PUT /v1/policies/{project}/{name}", "write", func(c *call) (any, error) { return c.policy(true) })
	handle("GET /v1/runs", "read", func(c *call) (any, error) { return c.runList(false) })
	handle("POST /v1/runs", "write", (*call).launch)
	handle("GET /v1/runs/{id}", "read", func(c *call) (any, error) {
		var run model.Run
		if !c.tx.Get("runs", c.key(c.req.PathValue("id")), &run) {
			return nil, missing
		}
		c.ensureHistory()
		return c.withEvidence(run), nil
	})
	handle("GET /v1/snapshots", "read", func(c *call) (any, error) { return c.runList(true) })
	handle("POST /v1/restores/preview", "write", (*call).previewRestore)
	handle("POST /v1/restores/{id}/execute", "write", (*call).restore)
	handle("GET /v1/incidents", "read", (*call).incidents)
	handle("GET /v1/incidents/{id}", "read", func(c *call) (any, error) {
		var v model.IncidentDetail
		if !c.tx.Get("incidents", c.key(c.req.PathValue("id")), &v.Incident) {
			return nil, missing
		}
		var run, last model.Run
		if v.RunID != "" && c.tx.Get("runs", c.key(v.RunID), &run) {
			v.Run = &run
		}
		if v.Kind != "worker" && v.Kind != "report" && c.tx.Get("success", c.key(v.Subject+"/backup"), &last) && last.Full() {
			v.LastBackup = &last
			age := max(0, int64(c.now.Sub(last.Point())/time.Second))
			v.RecoveryPointAgeSeconds = &age
		}
		return v, nil
	})
	handle("GET /v1/audit", "owner", func(c *call) (any, error) {
		events := store.Page[model.Audit](c.tx, "audit", c.key(""), true, 250)
		for i := range events {
			events[i].Project = c.actor.Project
		}
		return events, nil
	})
	handle("POST /v1/notification-profiles/{id}/test", "owner", (*call).testNotification)
	handle("GET /v1/worker/ready", "worker", func(c *call) (any, error) {
		return map[string]string{"project": c.actor.Project, "workerId": c.actor.ID}, nil
	})
	handle("POST /v1/worker/sync", "worker", (*call).syncWorker)
	if web != nil {
		mux.Handle("GET /", http.FileServerFS(web))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'; style-src 'self' 'unsafe-inline'")
		mux.ServeHTTP(w, r)
	})
}
func (c *call) matchToken() (string, error) {
	header := c.req.Header.Values("If-Match")
	if len(header) != 1 || len(header[0]) != 66 || header[0][0] != '"' || header[0][65] != '"' || !model.Digest(header[0][1:65]) {
		return "", bad("EXPECTED_REVISION_REQUIRED")
	}
	return header[0][1:65], nil
}
