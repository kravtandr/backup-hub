package integration_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/client"
	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/engine"
	"github.com/kravtandr/backup-hub/internal/fixture"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
	"github.com/kravtandr/backup-hub/internal/worker"
)

func (r *rig) recipient(id string, dest config.Repository) *worker.Worker {
	t := r.t
	dir := filepath.Join(r.root, id)
	reg, err := config.Register(filepath.Join(r.root, "authority"), dir, "studio", id, r.server.URL)
	must(t, err)
	r.h.Config.Workers = append(r.h.Config.Workers, reg)
	var wc config.Worker
	must(t, config.Load(filepath.Join(dir, "worker.json"), &wc))
	wc.Sources = []config.Source{{Ref: "documents", Kind: "files"}}
	wc.Repositories = []config.Repository{dest, r.w.Config.Repositories[0]}
	rule := r.w.Config.Rules[0]
	rule.RepositoryRef, rule.ReplicaOf, rule.CopyFromRef = dest.Ref, "documents", "vault"
	wc.Rules = []config.Rule{rule}
	wc.Targets = r.w.Config.Targets
	must(t, wc.Validate())
	db, err := store.Open(wc.DB)
	must(t, err)
	t.Cleanup(func() { db.Close() })
	tr, err := wc.TLS.HTTPClient()
	must(t, err)
	w := &worker.Worker{Config: wc, Clock: r.w.Clock, DB: db, Client: tr, Engine: engine.Engine{Config: wc}, Disk: testVolume}
	must(t, w.Sync(r.ctx))
	return w
}

func (r *rig) replicaManifest(refs ...string) model.ProjectManifest {
	p := fixture.Plan(r.w.Config)
	p.Retention = &model.Retention{Daily: 7, Weekly: 4, Monthly: 12}
	m := model.ProjectManifest{APIVersion: model.Version, Project: p.Project}
	for _, ref := range refs {
		replica := p.BackupSpec
		replica.Name, replica.RepositoryRef, replica.ReplicaOf, replica.Retention = "to-"+ref, ref, p.Name, &model.Retention{Last: 1}
		m.Policies = append(m.Policies, replica)
	}
	// Resolve references against the final graph even with the primary last.
	m.Policies = append(m.Policies, p.BackupSpec)
	return m
}
func (r *rig) applyManifest(m model.ProjectManifest, others ...*worker.Worker) {
	a := client.Args{Manifest: m}
	var preview model.ProjectPreview
	r.call("project-preview", a, &preview)
	a.ManifestRevision = preview.ExpectedRevision
	r.call("project-apply", a, nil)
	for _, w := range append(others, r.w) {
		must(r.t, w.Sync(r.ctx))
		must(r.t, w.Sync(r.ctx))
	}
}

func TestThreeIndependentRepositories(t *testing.T) {
	if testing.Short() {
		t.Skip("real restic transfers")
	}
	r := setup(t)
	r.h.Clock = nil
	r.w.Clock = nil
	destination := func(ref string) config.Repository {
		cfg, err := fixture.Seed(r.ctx, t.TempDir())
		must(t, err)
		repo := cfg.Repositories[0]
		repo.Ref = ref
		return repo
	}
	cfg, err := fixture.Seed(r.ctx, t.TempDir())
	must(t, err)
	r.w.Config.Sources = cfg.Sources
	r.w.Config.Repositories = cfg.Repositories
	r.w.Config.Targets = cfg.Targets
	r.w.Config.Rules = cfg.Rules
	r.w.Engine = engine.Engine{Config: r.w.Config}
	r.sync()
	left, right := r.recipient("west", destination("left")), r.recipient("east", destination("right"))
	r.applyManifest(r.replicaManifest("left", "right"), left, right)
	r.refused("backup", client.Args{Name: "to-left", Key: "empty"}, "NO_TRUSTED_SOURCE")
	src := r.backup()
	ids := map[string]bool{src.SnapshotID: true}
	for _, w := range []*worker.Worker{left, right} {
		name := "to-" + w.Config.Rules[0].RepositoryRef
		must(t, w.Sync(r.ctx))
		must(t, w.Sync(r.ctx))
		ran, err := w.Step(r.ctx)
		must(t, err)
		if !ran {
			t.Fatal("transfer wasn't dispatched")
		}
		must(t, w.Sync(r.ctx))
		if again, e := w.Step(r.ctx); e != nil || again {
			t.Fatal("duplicate delivery", e)
		}
		var points []model.Run
		r.call("snapshots", client.Args{Name: name}, &points)
		if len(points) != 1 {
			t.Fatal("expected one copy", name, points)
		}
		b := points[0]
		if !b.Trusted() || !b.Origin.Valid() || b.Origin.RunID != src.ID || b.Origin.SnapshotID != src.SnapshotID || ids[b.SnapshotID] || !b.Point().Equal(src.Point()) || b.RepositoryID == src.RepositoryID || b.WorkerID != w.Config.ID {
			t.Fatal(b)
		}
		ids[b.SnapshotID] = true
		r.refused("backup", client.Args{Name: name, Key: "repeat-" + name}, "REPLICA_CURRENT")
		// No further source access. Destination history and restore remain usable.
		w.Config.Repositories[1].Location = t.TempDir()
		w.Engine = engine.Engine{Config: w.Config}
		var preview model.RestorePreview
		r.call("restore-preview", client.Args{Restore: model.RestoreRequest{Policy: name, SnapshotID: b.SnapshotID, WorkerID: w.Config.ID, TargetRef: "sandbox"}}, &preview)
		r.call("restore", client.Args{ID: preview.ID}, nil)
		must(t, w.Sync(r.ctx))
		ran, err = w.Step(r.ctx)
		must(t, err)
		must(t, w.Sync(r.ctx))
		var check model.Run
		r.call("run", client.Args{ID: preview.Run.ID}, &check)
		if !ran || check.State != "succeeded" {
			t.Fatal(check)
		}
		r.call("verify", client.Args{Name: name, Key: "read-" + name}, nil)
		must(t, w.Sync(r.ctx))
		ran, err = w.Step(r.ctx)
		must(t, err)
		must(t, w.Sync(r.ctx))
		must(t, w.Sync(r.ctx))
		points = nil
		r.call("snapshots", client.Args{Name: name}, &points)
		if !ran || len(points) != 1 || points[0].Retention == nil || len(points[0].Retention.Reasons) != 2 || points[0].Retention.Reasons[0] != "last" || points[0].Retention.Reasons[1] != "tested" {
			t.Fatalf("missing retention evidence %+v", points)
		}
	}
}

func (r *rig) repo(ref string) config.Repository {
	return config.Repository{Ref: ref, ID: config.Hash([]byte(ref)), Location: filepath.Join(r.root, ref+"-repo"), PasswordFile: filepath.Join(r.root, ref+"-pass"), Protection: "standard"}
}
func TestRejectAliasedRepositoriesAndMissingPrimary(t *testing.T) {
	r := setup(t)
	a, b := r.repo("a"), r.repo("b")
	b.ID = a.ID
	left := r.recipient("west", a)
	r.recipient("east", b)
	m := r.replicaManifest("a", "b")
	r.refused("project-preview", client.Args{Manifest: m}, "REPLICA_NOT_INDEPENDENT")
	p := model.Policy{APIVersion: model.Version, Project: "studio", BackupSpec: m.Policies[0]}
	r.refused("policy-preview", client.Args{Policy: p}, "INVALID_REPLICA_SOURCE")
	m = r.replicaManifest("a")
	preview := model.ProjectPreview{}
	r.call("project-preview", client.Args{Manifest: m}, &preview)
	left.Config.Repositories[1].ID = config.Hash([]byte("swapped-primary"))
	must(t, left.Sync(r.ctx))
	r.refused("project-apply", client.Args{Manifest: m, ManifestRevision: preview.ExpectedRevision}, "INVALID_REPLICA_SOURCE")
	r.refused("backup", client.Args{Name: "documents", Key: "none"}, "NOT_FOUND")
}

// Stand in only for the transfer process; TLS, scheduling, catalog and
// admission use the actual Hub and independent worker databases.
type copier struct {
	now  *time.Time
	runs []model.Run
}

func (e *copier) Execute(_ context.Context, b model.Run) model.Run {
	e.runs = append(e.runs, b)
	b.SnapshotID = config.Hash([]byte(b.ID))
	b.Finish("succeeded", "", *e.now)
	return b
}
func (e *copier) Reconcile(_ context.Context, b model.Run) model.Run { return b }
func TestReplicaIntervalsClockAndReconnection(t *testing.T) {
	r := setup(t)
	w := r.recipient("west", r.repo("other"))
	e := &copier{now: &r.now}
	w.Engine = e
	r.applyManifest(r.replicaManifest("other"), w)
	src := r.backup()
	r.now = r.now.Add(30 * time.Minute)
	must(t, w.Sync(r.ctx))
	ran, err := w.Step(r.ctx)
	must(t, err)
	must(t, w.Sync(r.ctx))
	if !ran || len(e.runs) != 1 || e.runs[0].Origin.RunID != src.ID {
		t.Fatal(e.runs)
	}
	var b model.Run
	r.call("run", client.Args{ID: e.runs[0].ID}, &b)
	if !b.Trusted() || !b.Point().Equal(src.Point()) {
		t.Fatal(b)
	}
	r.backup()
	must(t, w.Sync(r.ctx))
	if ran, err = w.Step(r.ctx); err != nil || ran {
		t.Fatal("automatic transfer ignored interval", err)
	}
	r.now = r.now.Add(8 * time.Hour)
	if ran, err = w.Step(r.ctx); err != nil || ran {
		t.Fatal("autonomous source read", err)
	}
	newest := r.backup()
	must(t, w.Sync(r.ctx))
	ran, err = w.Step(r.ctx)
	must(t, err)
	must(t, w.Sync(r.ctx))
	if !ran || len(e.runs) != 2 || e.runs[1].Origin.RunID != newest.ID {
		t.Fatal(e.runs)
	}
}
