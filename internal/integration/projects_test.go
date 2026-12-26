package integration_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/client"
	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/fixture"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
	"github.com/kravtandr/backup-hub/internal/worker"
)

func TestProjectManifest(t *testing.T) {
	r := setup(t)
	w := &r.w.Config
	rule := w.Rules[0]
	rule.SourceRef = "images"
	w.Rules = append(w.Rules, rule)
	w.Sources = append(w.Sources, config.Source{Ref: "images", Path: filepath.Join(r.root, "images"), Kind: "files"})
	must(t, w.Validate())
	r.sync()
	first := fixture.Plan(*w).Policy.BackupSpec
	second := first
	second.Name, second.SourceRef = "gallery", "images"
	spec := model.ProjectManifest{APIVersion: model.Version, Project: w.Project, Policies: []model.BackupSpec{first, second}}
	a := client.Args{Manifest: spec}
	var diff model.ProjectPreview
	preview := func() {
		t.Helper()
		r.call("project-preview", a, &diff)
		if diff.Project != w.Project || !model.Digest(diff.ExpectedRevision) || len(diff.Changes) != len(a.Manifest.Policies) {
			t.Fatal(diff)
		}
		a.ManifestRevision = diff.ExpectedRevision
	}
	verify := func(want int) {
		t.Helper()
		var policies []model.Plan
		r.call("policies", client.Args{}, &policies)
		if len(policies) != want {
			t.Fatalf("partial project update: wanted %d jobs, got %+v", want, policies)
		}
	}
	preview()
	if !diff.Changed || diff.Changes[1].Next.WorkerID != w.ID || diff.Changes[0].ExpectedRevision != 0 {
		t.Fatal(diff)
	}
	verify(0)
	// A new storage identity between preview and apply must invalidate the
	// entire plan even if the aliases look the same.
	old := w.Repositories[0].ID
	w.Repositories[0].ID = strings.Repeat("2", 64)
	r.sync()
	r.refused("project-apply", a, "STALE_REVISION")
	w.Repositories[0].ID = old
	r.sync()
	modified := second
	modified.Interval = "PT2H"
	a.Manifest.Policies[1] = modified
	r.refused("project-apply", a, "STALE_REVISION")
	a.Manifest.Policies[1].Interval = "PT1S"
	_, err := r.agent.Do(r.ctx, "project-apply", a)
	var problem model.APIError
	if !errors.As(err, &problem) || problem.Code != "INVALID_INTERVAL" || problem.PolicyIndex == nil || *problem.PolicyIndex != 1 {
		t.Fatal("missing manifest error index", err)
	}
	a.Manifest.Policies[1] = first
	r.refused("project-preview", a, "DUPLICATE_POLICY")
	a.Manifest.Policies[1].Name = second.Name
	r.refused("project-preview", a, "DUPLICATE_SOURCE")
	a.Manifest.Policies[1] = second
	verify(0)
	r.now = r.now.Add(time.Second)
	r.call("project-apply", a, &diff)
	if !diff.Changed {
		t.Fatal("missing change")
	}
	verify(2)
	r.sync()
	r.sync()
	r.call("project-apply", a, &diff)
	if diff.Changed {
		t.Fatal("replayed manifest changed policies")
	}
	for _, change := range diff.Changes {
		if change.Next.Revision != 1 || change.Next.AckRevision != 1 {
			t.Fatal("bad replay or acknowledgment", change)
		}
	}
	a.Manifest.Policies[0].Interval = "PT3H"
	a.Manifest.Policies[1].Interval = "PT3H"
	preview()
	// One intervening change prevents the other job being written as well.
	other := model.Policy{APIVersion: model.Version, Project: w.Project, BackupSpec: second}
	other.Interval = "PT4H"
	r.call("policy-apply", r.reviewed(other), nil)
	r.refused("project-apply", a, "STALE_REVISION")
	var after []model.Plan
	r.call("policies", client.Args{}, &after)
	if len(after) != 2 || after[0].Interval != first.Interval || after[1].Interval != "PT4H" {
		t.Fatal("did not roll back", after)
	}
	a.Manifest.Policies = a.Manifest.Policies[:1]
	preview()
	r.call("project-apply", a, nil)
	verify(2)
	a.Manifest.Policies[0].Interval = "PT6H"
	r.refused("project-preview", a, "FORBIDDEN")
	a.Manifest.Policies = nil
	r.refused("project-preview", a, "INVALID_MANIFEST")
	a.Manifest.Policies = make([]model.BackupSpec, 129)
	r.refused("project-preview", a, "INVALID_MANIFEST")
	token, err := config.Secret(r.cfg.TokenFile)
	must(t, err)
	if r.raw("/v1/projects/studio/preview", token, `{"apiVersion":"backup-hub/v1","project":"studio","policies":[{"project":"other","path":"/tmp"}]}`) != 400 {
		t.Fatal("accepted project override or raw path")
	}
}

func TestConnectedProjects(t *testing.T) {
	r := setup(t)
	directory := filepath.Join(r.root, "other-worker")
	reg, err := config.Register(filepath.Join(r.root, "authority"), directory, "other", "worker-two", r.server.URL)
	must(t, err)
	var issued config.Worker
	must(t, config.Load(filepath.Join(directory, "worker.json"), &issued))
	wc := r.w.Config
	wc.Project, wc.ID, wc.TLS, wc.DB = issued.Project, issued.ID, issued.TLS, issued.DB
	wc.Repositories = slices.Clone(wc.Repositories)
	wc.Repositories[0].ID = strings.Repeat("2", 64)
	tr, err := wc.TLS.HTTPClient()
	must(t, err)
	db, err := store.Open(wc.DB)
	must(t, err)
	defer db.Close()
	other := &worker.Worker{Config: wc, Client: tr, DB: db, Engine: r.engine, Clock: r.w.Clock}
	r.h.Config.Workers = append(r.h.Config.Workers, reg)
	r.h.Config.Actors[0].Projects = []string{"other"}
	must(t, r.h.Config.Validate())
	must(t, other.Sync(r.ctx))
	var directoryResult model.Projects
	r.call("projects", client.Args{}, &directoryResult)
	if !slices.Equal(directoryResult.Projects, []string{"studio"}) {
		t.Fatal("leaked project list", directoryResult)
	}
	r.refused("status", client.Args{Project: "other"}, "FORBIDDEN")
	owner := func(action string, a client.Args, out any) []byte {
		t.Helper()
		data, err := r.owner.Do(r.ctx, action, a)
		must(t, err)
		if out != nil {
			must(t, json.Unmarshal(data, out))
		}
		return data
	}
	reject := func(action string, a client.Args, want string) {
		t.Helper()
		_, err := r.owner.Do(r.ctx, action, a)
		var apiErr model.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != want {
			t.Fatalf("want %s for %s got %v", want, action, err)
		}
	}
	owner("projects", client.Args{}, &directoryResult)
	if !slices.Equal(directoryResult.Projects, []string{"studio", "other"}) {
		t.Fatal("missing owner scope")
	}
	reject("status", client.Args{}, "PROJECT_REQUIRED")
	reject("backup", client.Args{Name: "documents", Key: "once"}, "PROJECT_REQUIRED")
	reject("capabilities", client.Args{Project: "third"}, "FORBIDDEN")
	reject("policy-preview", client.Args{Project: "other", Policy: fixture.Plan(r.w.Config).Policy}, "FORBIDDEN")
	r.enable()
	p := fixture.Plan(wc).Policy
	var reviewed model.PolicyPreview
	owner("policy-preview", client.Args{Policy: p}, &reviewed)
	owner("policy-apply", client.Args{Policy: p, PreviewToken: reviewed.PreviewToken}, nil)
	must(t, other.Sync(r.ctx))
	must(t, other.Sync(r.ctx))
	// Same actor, operation key, policy, source and storage alias across projects.
	var a, b model.Run
	owner("backup", client.Args{Project: "studio", Name: p.Name, Key: "once"}, &a)
	owner("backup", client.Args{Project: "other", Name: p.Name, Key: "once"}, &b)
	if a.ID == b.ID || a.WorkerID != r.w.Config.ID || b.WorkerID != wc.ID || b.Project != "other" {
		t.Fatal("shared command queue or idempotency scope")
	}
	r.sync()
	r.step(true)
	r.sync()
	must(t, other.Sync(r.ctx))
	worked, err := other.Step(r.ctx)
	must(t, err)
	if !worked {
		t.Fatal("second worker did not receive its job")
	}
	must(t, other.Sync(r.ctx))
	owner("run", client.Args{Project: "studio", ID: a.ID}, &a)
	owner("run", client.Args{Project: "other", ID: b.ID}, &b)
	if !a.Full() || !b.Full() || a.SnapshotID == b.SnapshotID || a.RepositoryID == b.RepositoryID {
		t.Fatal("bad project backups")
	}
	for _, pair := range [][2]model.Run{{a, b}, {b, a}} {
		mine, theirs := pair[0], pair[1]
		for _, action := range []string{"capabilities", "status", "snapshots", "policies", "runs", "audit"} {
			data := owner(action, client.Args{Project: mine.Project}, nil)
			for _, secret := range []string{theirs.ID, theirs.WorkerID, theirs.SnapshotID, theirs.RepositoryID} {
				if bytes.Contains(data, []byte(secret)) {
					t.Fatalf("%s included foreign project data", action)
				}
			}
		}
		reject("run", client.Args{Project: mine.Project, ID: theirs.ID}, "NOT_FOUND")
		reject("snapshots", client.Args{Project: mine.Project, Before: theirs.ID}, "NOT_FOUND")
		q := model.RestoreRequest{Policy: "documents", SnapshotID: theirs.SnapshotID, WorkerID: mine.WorkerID, TargetRef: "sandbox"}
		reject("restore-preview", client.Args{Project: mine.Project, Restore: q}, "NOT_FOUND")
		q.SnapshotID = mine.SnapshotID
		var plan model.RestorePreview
		owner("restore-preview", client.Args{Project: mine.Project, Restore: q}, &plan)
		reject("restore", client.Args{Project: theirs.Project, ID: plan.ID}, "NOT_FOUND")
	}
	other.Config.Project = "studio"
	if other.Sync(r.ctx) == nil {
		t.Fatal("certificate escaped its project")
	}
}
