package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/client"
	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/fixture"
	"github.com/kravtandr/backup-hub/internal/hub"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
	"github.com/kravtandr/backup-hub/internal/worker"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The execution engine has its own real-restic suite. Here the controllable
// clock exercises days of scheduling, retries and restarts without sleeps.
type recorder struct {
	runs []model.Run
	now  *time.Time
	fail bool
}

func (e *recorder) Execute(ctx context.Context, r model.Run) model.Run {
	e.runs = append(e.runs, r)
	at := *e.now
	if e.fail {
		r.Retryable = r.Kind == "backup"
		r.Finish("failed", "STORAGE_FULL", at)
		return r
	}
	if r.Kind == "backup" {
		r.SnapshotID = config.Hash([]byte(r.ID))
		r.DataAt = &at
		r.Files = 1
		r.Bytes = 77
	}
	r.Finish("succeeded", "", at)
	return r
}
func (e *recorder) Reconcile(ctx context.Context, r model.Run) model.Run {
	r.Finish("unknown", "OUTCOME_UNKNOWN", *e.now)
	return r
}

type rig struct {
	t            *testing.T
	root         string
	ctx          context.Context
	h            *hub.Hub
	server       *httptest.Server
	w            *worker.Worker
	engine       *recorder
	agent, owner *client.Client
	cfg          config.Client
	now          time.Time
}

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

// Integration time advances by days in milliseconds; the host disk is not
// part of that simulation. Use a stable synthetic volume on every node.
func testVolume(kind, ref, path string, at time.Time) model.Space {
	return model.Space{Kind: kind, Ref: ref, At: at, Available: 500, Total: 1000}
}
func setup(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, ctx: t.Context(), now: time.Date(2026, 9, 16, 5, 15, 0, 0, time.UTC), root: filepath.Join(t.TempDir(), "private")}
	must(t, config.Init(r.root, "127.0.0.1", 8443, "studio", "worker-one"))
	load := func(name string, dst any) { t.Helper(); must(t, config.Load(filepath.Join(r.root, name), dst)) }
	var hc config.Hub
	load("hub/hub.json", &hc)
	hc.Actors = append(hc.Actors, config.Actor{ID: "second", Role: "agent", Project: "other", TokenHash: config.Hash([]byte(strings.Repeat("x", 64)))})
	db, err := store.Open(hc.DB)
	must(t, err)
	t.Cleanup(func() { db.Close() })
	clock := func() time.Time { return r.now }
	r.h = &hub.Hub{Disk: testVolume, DB: db, Config: hc, Clock: clock}
	r.server = httptest.NewUnstartedServer(r.h.Handler(nil))
	r.server.TLS, err = hc.TLS.Server()
	must(t, err)
	r.server.StartTLS()
	t.Cleanup(r.server.Close)
	var wc config.Worker
	load("worker/worker.json", &wc)
	wc.URL = r.server.URL
	wc.Sources = []config.Source{{Ref: "documents", Kind: "files", Path: filepath.Join(r.root, "data")}}
	wc.Repositories = []config.Repository{{Ref: "vault", ID: strings.Repeat("1", 64), Location: filepath.Join(r.root, "repo"), PasswordFile: filepath.Join(r.root, "key"), Protection: "standard"}}
	wc.Targets = []config.Destination{{Target: model.Target{Ref: "sandbox", Purpose: "test"}, Root: filepath.Join(r.root, "sandbox")}, {Target: model.Target{Ref: "standby", Purpose: "recovery"}, Root: filepath.Join(r.root, "standby")}}
	wc.Rules = []config.Rule{{SourceRef: "documents", RepositoryRef: "vault", TargetRefs: []string{"sandbox", "standby"}, RetentionRef: "keep-30d", MinInterval: "PT30M", MinTestInterval: "PT1H"}}
	must(t, wc.Validate())
	transport, err := wc.TLS.HTTPClient()
	must(t, err)
	wd, err := store.Open(wc.DB)
	must(t, err)
	r.engine = &recorder{now: &r.now}
	r.w = &worker.Worker{Disk: testVolume, Config: wc, DB: wd, Client: transport, Engine: r.engine, Clock: clock}
	t.Cleanup(func() { r.w.DB.Close() })
	load("agent/client.json", &r.cfg)
	r.cfg.URL = r.server.URL
	r.agent, err = client.New(r.cfg)
	must(t, err)
	var owner config.Client
	load("owner/client.json", &owner)
	owner.URL = r.server.URL
	r.owner, err = client.New(owner)
	must(t, err)
	r.sync()
	return r
}

func (r *rig) sync() { r.t.Helper(); must(r.t, r.w.Sync(r.ctx)) }
func (r *rig) step(want bool) {
	r.t.Helper()
	ran, err := r.w.Step(r.ctx)
	must(r.t, err)
	if ran != want {
		r.t.Fatalf("step=%t want=%t", ran, want)
	}
}
func (r *rig) call(action string, a client.Args, dst any) {
	r.t.Helper()
	data, err := r.agent.Do(r.ctx, action, a)
	must(r.t, err)
	if dst != nil {
		must(r.t, json.Unmarshal(data, dst))
	}
}
func (r *rig) refused(action string, a client.Args, code string) {
	r.t.Helper()
	_, err := r.agent.Do(r.ctx, action, a)
	var problem model.APIError
	if !errors.As(err, &problem) || problem.Code != code {
		r.t.Fatalf("want %s, got %v", code, err)
	}
}
func (r *rig) reviewed(p model.Policy) client.Args {
	r.t.Helper()
	var plan model.PolicyPreview
	r.call("policy-preview", client.Args{Policy: p}, &plan)
	if !model.Digest(plan.PreviewToken) {
		r.t.Fatal("missing preview token")
	}
	return client.Args{Policy: p, PreviewToken: plan.PreviewToken}
}
func (r *rig) enable() {
	p := fixture.Plan(r.w.Config).Policy
	r.call("policy-apply", r.reviewed(p), nil)
	r.sync()
	r.sync()
}
func (r *rig) backup() model.Run {
	var b model.Run
	r.call("backup", client.Args{Name: "documents", Key: model.ID("request")}, &b)
	r.sync()
	r.step(true)
	r.sync()
	r.call("run", client.Args{ID: b.ID}, &b)
	if !b.Full() {
		r.t.Fatalf("bad backup %+v", b)
	}
	return b
}
func (r *rig) raw(path, token, body string) int {
	tr, err := (config.TLS{CAFile: r.cfg.CAFile}).HTTPClient()
	must(r.t, err)
	req, err := http.NewRequest("POST", r.server.URL+path, strings.NewReader(body))
	must(r.t, err)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := tr.Do(req)
	must(r.t, err)
	res.Body.Close()
	return res.StatusCode
}

func TestScopeAndRevision(t *testing.T) {
	r := setup(t)
	p := fixture.Plan(r.w.Config).Policy
	token, err := config.Secret(r.cfg.TokenFile)
	must(t, err)
	for _, test := range []struct {
		path, token, body string
		want              int
	}{
		{"/v1/worker/sync", token, "{}", 401},
		{"/v1/policies/preview", "", "{}", 401},
		{"/v1/policies/preview", token, `{"command":"ignore","project":"studio"}`, 400},
		{"/v1/policies/preview", strings.Repeat("x", 64), `{"project":"studio"}`, 403},
		{"/v1/notification-profiles/primary/test", token, "{}", 403},
	} {
		if got := r.raw(test.path, test.token, test.body); got != test.want {
			t.Fatalf("%s %d", test.path, got)
		}
	}
	r.w.Config.ID = "pretender"
	if err := r.w.Sync(r.ctx); err == nil {
		t.Fatal("accepted forged worker")
	}
	r.w.Config.ID = "worker-one"
	intent := r.reviewed(p)
	var first, second model.Plan
	r.call("policy-apply", intent, &first)
	r.call("policy-apply", intent, &second)
	if first.Revision != 1 || second.Revision != 1 {
		t.Fatal(first, second)
	}
	r.refused("backup", client.Args{Name: p.Name, Key: "first"}, "WAITING_FOR_WORKER")
	r.sync()
	r.sync()
	p.Interval = "PT1H"
	r.refused("policy-apply", client.Args{Policy: p, PreviewToken: intent.PreviewToken}, "STALE_REVISION")
	r.call("policy-apply", r.reviewed(p), &second)
	if second.Revision != 2 {
		t.Fatal(second)
	}
	p.Interval = "PT2H"
	r.refused("policy-apply", client.Args{Policy: p, PreviewToken: intent.PreviewToken}, "FORBIDDEN")
	p.Interval = "PT5M"
	r.refused("policy-preview", client.Args{Policy: p}, "INVALID_INTERVAL")
	p.RetentionRef = "keep-1d"
	r.refused("policy-preview", client.Args{Policy: p}, "POLICY_NOT_ALLOWED")
	p.Project = "other"
	r.refused("policy-preview", client.Args{Policy: p}, "FORBIDDEN")
	p = fixture.Plan(r.w.Config).Policy
	p.RepositoryRef = "external"
	r.refused("policy-preview", client.Args{Policy: p}, "FORBIDDEN")
	body, err := r.agent.Do(r.ctx, "status", client.Args{})
	must(t, err)
	if bytes.Contains(body, []byte(r.root)) || bytes.Contains(body, []byte(token)) {
		t.Fatal("private fields in status")
	}
}
func TestOfflineSchedulerAndReplay(t *testing.T) {
	r := setup(t)
	r.enable()
	a := client.Args{Name: "documents", Key: "same-request"}
	var job, dup model.Run
	r.call("backup", a, &job)
	r.call("backup", a, &dup)
	if dup.ID != job.ID {
		t.Fatal("duplicate request created new run")
	}
	r.refused("verify", a, "KEY_REUSED")
	r.sync()
	r.sync()
	r.step(true)
	// Lost acknowledgment: both journal and last accepted policy survive restart.
	must(t, r.w.DB.Close())
	var err error
	r.w.DB, err = store.Open(r.w.Config.DB)
	must(t, err)
	must(t, r.w.Recover(r.ctx))
	r.step(false)
	r.w.Config.URL = "https://127.0.0.1:0"
	if err = r.w.Sync(r.ctx); err == nil {
		t.Fatal("simulated outage failed")
	}
	r.now = r.now.Add(6 * time.Hour)
	r.step(true)
	r.step(false)
	r.now = r.now.Add(6 * time.Hour)
	r.step(true)
	r.step(false)
	r.now = r.now.Add(48 * time.Hour)
	r.step(true)
	r.step(false)
	r.w.Config.URL = r.server.URL
	r.sync()
	r.sync()
	var list []model.Run
	r.call("snapshots", client.Args{}, &list)
	if len(list) != 4 || len(r.engine.runs) != 4 {
		t.Fatalf("replay mismatch %d / %d", len(list), len(r.engine.runs))
	}
	r.call("backup", a, &dup)
	if dup.ID != job.ID || !dup.Full() {
		t.Fatal("lost terminal state")
	}
	r.w.Config.Rules = nil
	r.now = r.now.Add(12 * time.Hour)
	r.step(false)
}
func TestOfflineBackoffSurvivesRestart(t *testing.T) {
	r := setup(t)
	r.enable()
	b := r.backup()
	r.now = r.now.Add(6 * time.Hour)
	r.engine.fail = true
	r.step(true)
	r.step(false)
	must(t, r.w.DB.Close())
	var err error
	r.w.DB, err = store.Open(r.w.Config.DB)
	must(t, err)
	for _, delay := range []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute} {
		r.now = r.now.Add(delay - time.Second)
		r.step(false)
		r.now = r.now.Add(time.Second)
		r.step(true)
	}
	r.now = r.now.Add(time.Hour)
	r.step(false)
	r.sync()
	var snaps []model.Run
	r.call("snapshots", client.Args{}, &snaps)
	if len(snaps) != 1 || snaps[0].ID != b.ID {
		t.Fatal("lost last full backup")
	}
	if len(r.engine.runs) != 5 {
		t.Fatal("unbounded retry")
	}
	r.engine.fail = false
	r.now = b.RequestedAt.Add(12 * time.Hour)
	r.step(true)
	r.step(false)
	r.sync()
	r.call("snapshots", client.Args{}, &snaps)
	if len(snaps) != 2 {
		t.Fatal("scheduled backup was postponed")
	}
}
func TestFailedManualRunDoesNotSuppressSchedule(t *testing.T) {
	r := setup(t)
	r.enable()
	r.now = r.now.Add(6*time.Hour - 20*time.Second)
	r.call("backup", client.Args{Name: "documents", Key: "manual"}, nil)
	r.sync()
	r.engine.fail = true
	r.step(true)
	r.step(false)
	r.now = r.now.Add(20 * time.Second)
	r.engine.fail = false
	r.step(true)
	r.now = r.now.Add(2 * time.Minute)
	r.step(false)
	if len(r.engine.runs) != 2 || r.engine.runs[1].Trigger != "schedule" {
		t.Fatal("missed due backup")
	}
}

func TestRestoreBindingAndReplay(t *testing.T) {
	r := setup(t)
	r.enable()
	b := r.backup()
	snap := client.Args{Restore: model.RestoreRequest{Policy: b.Policy, WorkerID: b.WorkerID, SnapshotID: b.SnapshotID, TargetRef: "standby"}}
	var plan model.RestorePreview
	r.call("restore-preview", snap, &plan)
	if plan.Run.SnapshotID != b.SnapshotID || plan.Run.Kind != "restore" {
		t.Fatal(plan)
	}
	r.now = r.now.Add(16 * time.Minute)
	r.refused("restore", client.Args{ID: plan.ID}, "EXPIRED")
	r.call("restore-preview", snap, &plan)
	a := client.Args{ID: plan.ID}
	if _, err := r.owner.Do(r.ctx, "restore", a); err == nil {
		t.Fatal("foreign plan accepted")
	}
	var first, last model.Run
	r.call("restore", a, &first)
	r.call("restore", a, &last)
	r.sync()
	r.step(true)
	r.sync()
	r.call("restore", a, &last)
	if len(r.engine.runs) != 2 || last.ID != first.ID || last.State != "succeeded" {
		t.Fatal(first, last)
	}
	snap.Restore.TargetRef = "production"
	r.refused("restore-preview", snap, "FORBIDDEN")
	snap.Restore.SnapshotID = "latest"
	r.refused("restore-preview", snap, "NOT_FOUND")
	r.now = r.now.Add(6 * time.Hour)
	r.engine.fail = true
	r.step(true)
	r.sync()
	var snaps []model.Run
	r.call("snapshots", client.Args{}, &snaps)
	if len(snaps) != 1 || snaps[0].ID != b.ID {
		t.Fatal("failure promoted to snapshot")
	}
	var incidents []model.Incident
	r.call("incidents", client.Args{}, &incidents)
	if len(incidents) != 1 || incidents[0].Code != "STORAGE_FULL" {
		t.Fatal(incidents)
	}
	var details model.IncidentDetail
	r.call("incident", client.Args{ID: incidents[0].ID}, &details)
	if details.Run == nil || details.Run.Code != "STORAGE_FULL" || details.LastBackup == nil || details.LastBackup.ID != b.ID ||
		details.RecoveryPointAgeSeconds == nil || *details.RecoveryPointAgeSeconds != int64(r.now.Sub(*b.DataAt)/time.Second) {
		t.Fatal("incident lacks the last confirmed recovery point", details)
	}
}

func TestRecoveryOnAnotherHost(t *testing.T) {
	r := setup(t)
	r.enable()
	b := r.backup()
	var expired model.RestorePreview
	r.call("restore-preview", client.Args{Restore: model.RestoreRequest{Policy: b.Policy, SnapshotID: b.SnapshotID, WorkerID: b.WorkerID, TargetRef: "standby"}}, &expired)
	r.call("restore", client.Args{ID: expired.ID}, nil)
	// The primary is lost before the next poll. Expiry frees the standby.
	r.now = r.now.Add(24 * time.Hour)
	must(t, r.h.Inspect())
	var old model.Run
	r.call("run", client.Args{ID: expired.Run.ID}, &old)
	if old.State != "failed" || old.Code != "EXPIRED" {
		t.Fatal(old)
	}
	reg, err := config.Register(filepath.Join(r.root, "authority"), filepath.Join(r.root, "replacement"), "studio", "spare", r.server.URL)
	must(t, err)
	r.h.Config.Workers = append(r.h.Config.Workers, reg)
	var cfg config.Worker
	must(t, config.Load(filepath.Join(r.root, "replacement/worker.json"), &cfg))
	cfg.Sources = []config.Source{{Ref: "documents", Kind: "files"}}
	cfg.Repositories = r.w.Config.Repositories
	cfg.Targets = r.w.Config.Targets
	rule := r.w.Config.Rules[0]
	rule.RestoreOnly = true
	cfg.Rules = []config.Rule{rule}
	must(t, cfg.Validate())
	db, err := store.Open(cfg.DB)
	must(t, err)
	defer db.Close()
	tr, err := cfg.TLS.HTTPClient()
	must(t, err)
	spare := worker.Worker{Disk: testVolume, Config: cfg, Client: tr, DB: db, Engine: r.engine, Clock: r.w.Clock}
	must(t, spare.Sync(r.ctx))
	var p model.RestorePreview
	r.call("restore-preview", client.Args{Restore: model.RestoreRequest{Policy: b.Policy, SnapshotID: b.SnapshotID, WorkerID: reg.ID, TargetRef: "standby"}}, &p)
	r.call("restore", client.Args{ID: p.ID}, nil)
	must(t, spare.Sync(r.ctx))
	ran, err := spare.Step(r.ctx)
	must(t, err)
	if !ran {
		t.Fatal("standby did not run")
	}
	must(t, spare.Sync(r.ctx))
	var v model.Run
	r.call("run", client.Args{ID: p.Run.ID}, &v)
	if v.WorkerID != "spare" || v.State != "succeeded" {
		t.Fatal(v)
	}
	r.now = r.now.Add(24 * time.Hour)
	ran, err = spare.Step(r.ctx)
	must(t, err)
	if ran {
		t.Fatal("standby took over schedule")
	}
}

func TestMCP(t *testing.T) {
	r := setup(t)
	ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
	defer cancel()
	a, b := mcp.NewInMemoryTransports()
	server, err := r.agent.MCP().Connect(ctx, a, nil)
	must(t, err)
	defer server.Close()
	cl := mcp.NewClient(&mcp.Implementation{Name: "integration", Version: "1"}, nil)
	session, err := cl.Connect(ctx, b, nil)
	must(t, err)
	defer session.Close()
	list, err := session.ListTools(ctx, nil)
	must(t, err)
	t.Run("Skill", func(t *testing.T) { checkSkillTools(t, list.Tools) })
	if len(list.Tools) != 17 {
		t.Fatal("missing MCP contracts")
	}
	for _, tool := range list.Tools {
		if strings.Contains(tool.Name, "delete") || tool.Name == "shell" {
			t.Fatal(tool.Name)
		}
	}
	got, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "capabilities", Arguments: map[string]any{}})
	must(t, err)
	if got.IsError || got.StructuredContent == nil {
		t.Fatal(got)
	}
	got, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "policy_preview", Arguments: fixture.Plan(r.w.Config).Policy})
	must(t, err)
	if got.IsError {
		t.Fatalf("policy: %+v", got.Content[0])
	}
	call := func(name string, args any, dst any) {
		t.Helper()
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		must(t, err)
		if res.IsError || res.StructuredContent == nil {
			t.Fatal("failed MCP call", name, res.Content)
		}
		raw, err := json.Marshal(res.StructuredContent)
		must(t, err)
		must(t, json.Unmarshal(raw, dst))
	}
	var projects model.Projects
	call("projects_list", map[string]any{}, &projects)
	if len(projects.Projects) != 1 || projects.Default != "studio" {
		t.Fatal("unscoped directory", projects)
	}
	var summary struct{ Items []hub.ProjectSummary }
	call("summary", map[string]any{}, &summary)
	if len(summary.Items) != 1 || summary.Items[0].Project != projects.Default {
		t.Fatal("unexpected project summary", summary)
	}
	for _, name := range []string{"projects_list", "summary"} {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: map[string]any{"project": "studio"}})
		if err == nil && !res.IsError {
			t.Fatalf("%s accepted a project argument for an unscoped call", name)
		}
	}
	var manifest model.ProjectManifest
	file, err := os.ReadFile("../../examples/backup-hub.json")
	must(t, err)
	must(t, config.Decode(bytes.NewReader(file), &manifest))
	var diff model.ProjectPreview
	call("project_preview", manifest, &diff)
	if len(diff.Changes) != 1 || !model.Digest(diff.ExpectedRevision) || diff.Changes[0].Next.Name != "documents" {
		t.Fatal(diff)
	}
	call("project_apply", map[string]any{"manifest": manifest, "expectedRevision": diff.ExpectedRevision}, &diff)
	r.sync()
	r.sync()
	var status struct{ Policies []model.Plan }
	call("status", map[string]any{"project": "studio"}, &status)
	if len(status.Policies) != 1 || status.Policies[0].AckRevision != 1 {
		t.Fatal(status)
	}
	var run model.Run
	call("backup_run", map[string]any{"project": "studio", "policy": "documents", "idempotencyKey": "mcp-project"}, &run)
	r.sync()
	r.step(true)
	r.sync()
	call("runs_get", map[string]any{"project": "studio", "id": run.ID}, &run)
	if !run.Full() || run.Project != "studio" {
		t.Fatal(run)
	}
	var health hub.Reliability
	call("reliability", map[string]any{"project": "studio"}, &health)
	if len(health.Policies) != 1 || !health.Policies[0].Fresh || health.Policies[0].Age == nil {
		t.Fatal("missing trusted point", health.Policies)
	}
	var restore model.RestorePreview
	call("restore_preview", map[string]any{"project": "studio", "policy": "documents", "workerId": "worker-one", "targetRef": "sandbox", "snapshotId": run.SnapshotID}, &restore)
	if restore.Run.Project != "studio" || restore.Run.Kind != "test" || restore.Run.ExpiresAt == nil || restore.ID == restore.Run.ID {
		t.Fatal(restore)
	}
	got, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "status", Arguments: map[string]any{"project": "other"}})
	must(t, err)
	if !got.IsError {
		t.Fatal("MCP changed the project scope")
	}
}
func TestPrivateBootstrap(t *testing.T) {
	r := setup(t)
	if err := config.Init(r.root, "localhost", 1234, "test", "test"); err == nil {
		t.Fatal("reused directory")
	}
	must(t, os.Chmod(r.cfg.TokenFile, 0644))
	if _, err := client.New(r.cfg); err == nil {
		t.Fatal("world-readable key")
	}
	res, err := r.server.Client().Get(r.server.URL + "/openapi.json")
	must(t, err)
	defer res.Body.Close()
	spec, err := io.ReadAll(res.Body)
	must(t, err)
	if !json.Valid(spec) || !bytes.Contains(spec, []byte("restorePreview")) && !bytes.Contains(spec, []byte("previewRestore")) {
		t.Fatalf("invalid spec: %d", res.StatusCode)
	}
}
