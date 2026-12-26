package integration_test

import (
	"context"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/client"
	"github.com/kravtandr/backup-hub/internal/hub"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

// Keep the actual worker, mTLS transport, journal and control plane. Only
// replace the subprocess and the clock so that whole days can be replayed.
type measuredEngine struct {
	*recorder
	size    uint64
	catalog []string
}

func (e *measuredEngine) ExecuteObserved(ctx context.Context, r model.Run, assess func(model.Run) string, progress func(model.Progress)) (model.Run, []string) {
	r = e.Execute(ctx, r)
	if r.Full() {
		r.Bytes = e.size
		r.ReviewReason = assess(r)
	}
	if r.Kind == "verify" {
		return r, e.catalog
	}
	return r, nil
}
func (r *rig) health() hub.Reliability {
	var d hub.Reliability
	r.call("reliability", client.Args{}, &d)
	if d.Project != "studio" || len(d.Policies) != 1 {
		r.t.Fatal("unexpected scope", d)
	}
	return d
}
func TestTrustScheduleCatalogAndMissingSnapshot(t *testing.T) {
	r := setup(t)
	e := &measuredEngine{recorder: r.engine, size: 2000}
	r.w.Engine = e
	rule := &r.w.Config.Rules[0]
	rule.VerifyInterval = "PT1H"
	rule.MinimumSnapshots = 2
	rule.MinimumHistory = "PT1H"
	r.sync()
	r.enable()
	known := r.backup()
	r.now = r.now.Add(time.Minute)
	e.size = 1
	odd := r.backup()
	if !known.Trusted() || odd.Trusted() || odd.ReviewReason != "BACKUP_SIZE_ANOMALY" {
		t.Fatal(known, odd)
	}
	var snapshots []model.Run
	r.call("snapshots", client.Args{}, &snapshots)
	if len(snapshots) != 2 || snapshots[0].ID != odd.ID {
		t.Fatal("suspect snapshot was not preserved")
	}
	must(t, r.w.DB.Within(func(tx *store.Tx) error {
		var latest model.Run
		if !tx.Get("latest", known.Policy, &latest) || latest.ID != known.ID {
			t.Fatal("advanced the drill candidate")
		}
		return nil
	}))
	d := r.health()
	if d.Open != 1 || d.Policies[0].Age == nil || *d.Policies[0].Age != 60 {
		t.Fatal(d)
	}
	r.now = r.now.Add(time.Hour)
	e.catalog = []string{known.SnapshotID, odd.SnapshotID}
	r.step(true)
	r.step(false)
	if got := e.runs[len(e.runs)-1]; got.Kind != "verify" || got.Trigger != "schedule" {
		t.Fatal(got)
	}
	r.sync()
	if r.health().Policies[0].Catalog != nil {
		t.Fatal("accepted a list before the report receipt")
	}
	r.sync()
	d = r.health()
	if c := d.Policies[0].Catalog; c == nil || c.Missing != 0 || c.Matched != 1 || !c.Insufficient || d.Open != 2 {
		t.Fatal(c, d.Open)
	}
	// Model absence with a complete synthetic list. No real snapshots are deleted.
	r.now = r.now.Add(time.Hour)
	e.catalog = []string{odd.SnapshotID}
	r.step(true)
	r.sync()
	r.sync()
	d = r.health()
	if c := d.Policies[0].Catalog; c == nil || c.Missing != 1 || d.Policies[0].Fresh || d.Policies[0].Age != nil {
		t.Fatal(c, d.Policies)
	}
	must(t, r.w.DB.Within(func(tx *store.Tx) error {
		if tx.Get("latest", known.Policy, &model.Run{}) {
			t.Fatal("missing local candidate remained eligible for offline tests")
		}
		return nil
	}))
	r.refused("restore-preview", client.Args{Restore: model.RestoreRequest{Policy: known.Policy, SnapshotID: known.SnapshotID, WorkerID: known.WorkerID, TargetRef: "sandbox"}}, "NOT_FOUND")
	r.now = r.now.Add(15 * time.Second)
	rule.BaselineID = "reviewed-change"
	accepted := r.backup()
	if !accepted.Trusted() || !r.health().Policies[0].Fresh {
		t.Fatal("owner's local baseline change ignored")
	}
}
func TestExpiredCommandNeverStartsAndLateReceiptWins(t *testing.T) {
	r := setup(t)
	r.enable()
	var job model.Run
	r.call("verify", client.Args{Name: "documents", Key: "expired"}, &job)
	r.sync()
	r.now = r.now.Add(2 * time.Hour)
	must(t, r.h.Inspect())
	r.step(true)
	r.sync()
	r.call("run", client.Args{ID: job.ID}, &job)
	if len(r.engine.runs) != 0 || job.State != "failed" {
		t.Fatal("late command started or receipt lost", job)
	}
	r.now = r.now.Add(20 * time.Second)
	r.call("verify", client.Args{Name: "documents", Key: "fresh"}, &job)
	r.sync()
	r.step(true)
	r.sync()
	if len(r.engine.runs) != 1 || r.engine.runs[0].ID != job.ID {
		t.Fatal(r.engine.runs)
	}
}
