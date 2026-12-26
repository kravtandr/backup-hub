package engine

import (
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/fixture"
	"github.com/kravtandr/backup-hub/internal/model"
)

func TestCopyIntoIndependentRepository(t *testing.T) {
	if testing.Short() {
		t.Skip("restic integration")
	}
	ctx := t.Context()
	src, err := fixture.Seed(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dst, err := fixture.Seed(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	primary := fixture.Plan(src)
	b := (Engine{Config: src}).Execute(ctx, model.NewRun(primary, "backup", "manual", time.Now().UTC()))
	if !b.Trusted() {
		t.Fatal(b)
	}
	dst.ID = "second"
	dst.Repositories[0].Ref = "local"
	dst.Repositories = append(dst.Repositories, src.Repositories[0])
	dst.Sources[0].Path = ""
	rule := &dst.Rules[0]
	rule.ReplicaOf, rule.CopyFromRef, rule.RepositoryRef = primary.Name, "vault", "local"
	if err = dst.Validate(); err != nil {
		t.Fatal(err)
	}
	plan := fixture.Plan(dst)
	plan.Name, plan.RepositoryRef, plan.ReplicaOf = "replica", "local", primary.Name
	e := Engine{Config: dst}
	r := model.NewRun(plan, "backup", "replica", time.Now().UTC())
	r.DataAt, r.Files, r.Bytes = b.DataAt, b.Files, b.Bytes
	r.Origin = &model.Origin{RepositoryID: b.RepositoryID, RunID: b.ID, SnapshotID: b.SnapshotID}
	r.Origin.RunID = model.ID("run")
	if failed := e.Execute(ctx, r); failed.Code != "INVALID_SNAPSHOT" {
		t.Fatal(failed)
	}
	r.Origin.RunID = b.ID
	got := e.Execute(ctx, r)
	if !got.Trusted() || got.SnapshotID == b.SnapshotID || !got.Point().Equal(b.Point()) {
		t.Fatal(got)
	}
	r.ID = model.ID("run")
	if replay := e.Execute(ctx, r); !replay.Trusted() || replay.SnapshotID != got.SnapshotID {
		t.Fatal(replay)
	}
	e.Config.Repositories[1].Location = t.TempDir()
	v, ids := e.ExecuteObserved(ctx, model.NewRun(plan, "verify", "manual", time.Now()), nil, nil)
	if v.State != "succeeded" || len(ids) != 1 || ids[0] != got.SnapshotID {
		t.Fatal(v, ids)
	}
	d := model.NewRun(plan, "test", "manual", time.Now())
	d.TargetRef = "sandbox"
	d.SnapshotID = got.SnapshotID
	if check := e.Execute(ctx, d); check.State != "succeeded" {
		t.Fatal(check)
	}
}
