package integration_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/client"
	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/fixture"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

func TestRebindBeforePolicyApply(t *testing.T) {
	r := setup(t)
	p := fixture.Plan(r.w.Config).Policy
	var initial model.PolicyPreview
	r.call("policy-preview", client.Args{Policy: p}, &initial)
	r.w.Config.Repositories[0].ID = strings.Repeat("2", 64)
	r.sync()
	r.refused("policy-apply", client.Args{Policy: p, PreviewToken: initial.PreviewToken}, "STALE_REVISION")
	var plans []model.Plan
	r.call("policies", client.Args{}, &plans)
	if len(plans) != 0 {
		t.Fatal("saved unreviewed binding")
	}
}

func TestAckAfterHubRollback(t *testing.T) {
	r := setup(t)
	r.enable()
	var plans []model.Plan
	r.call("policies", client.Args{}, &plans)
	p := plans[0].Policy
	p.Interval = "PT3H"
	backup := filepath.Join(t.TempDir(), "export.db")
	must(t, store.Export(r.ctx, r.h.Config.DB, backup))
	r.call("policy-apply", r.reviewed(p), nil)
	r.sync()
	r.sync()
	// A new control plane using an actual export; worker database is untouched.
	restored, e := store.Open(backup)
	must(t, e)
	defer restored.Close()
	r.h.DB = restored
	p.Interval = "PT1H"
	r.call("policy-apply", r.reviewed(p), nil)
	r.sync()
	r.sync()
	r.call("policies", client.Args{}, &plans)
	var cached model.Plan
	must(t, r.w.DB.Within(func(tx *store.Tx) error { tx.Get("plans", p.Name, &cached); return nil }))
	r.now = r.now.Add(65 * time.Minute)
	ran, err := r.w.Step(r.ctx)
	must(t, err)
	if plans[0].AckRevision != 0 || cached.Interval != "PT3H" || ran {
		t.Fatalf("Hub v%d ack=%d interval=%s, worker v%d interval=%s, ran after 65m=%v", plans[0].Revision, plans[0].AckRevision, p.Interval, cached.Revision, cached.Interval, ran)
	}
	r.refused("policy-preview", client.Args{Policy: p}, "PLAN_DIVERGED")
	args := client.Args{Policy: p}
	raw, err := r.owner.Do(r.ctx, "policy-preview", args)
	must(t, err)
	var change model.PolicyPreview
	must(t, json.Unmarshal(raw, &change))
	if !change.Changed || change.Next.Revision != 3 {
		t.Fatal(change)
	}
	args.PreviewToken = change.PreviewToken
	_, err = r.owner.Do(r.ctx, "policy-apply", args)
	must(t, err)
	r.sync()
	r.sync()
	r.call("policies", client.Args{}, &plans)
	if plans[0].AckRevision != 3 {
		t.Fatal(plans)
	}
	r.step(true)
}

func TestOrphanReportAfterHubRollback(t *testing.T) {
	r := setup(t)
	r.enable()
	backup := filepath.Join(t.TempDir(), "export.db")
	must(t, store.Export(r.ctx, r.h.Config.DB, backup))
	r.call("backup", client.Args{Name: "documents", Key: "orphan"}, nil)
	r.sync()
	r.step(true)
	// Restore the real pre-request database without changing any records.
	restored, e := store.Open(backup)
	must(t, e)
	defer restored.Close()
	r.h.DB = restored
	r.now = r.now.Add(8 * time.Hour)
	r.step(true)
	e1 := r.w.Sync(r.ctx)
	e2 := r.w.Sync(r.ctx)
	var snaps []model.Run
	r.call("snapshots", client.Args{}, &snaps)
	var inventory []model.Inventory
	must(t, r.h.DB.Within(func(tx *store.Tx) error { inventory = store.List[model.Inventory](tx, "inventory", ""); return nil }))
	if e1 != nil || e2 != nil || len(snaps) != 1 || snaps[0].Trigger != "schedule" || len(inventory) != 1 || !inventory[0].LastSeen.Equal(r.now) {
		t.Fatalf("sync #1=%v; #2=%v, confirmed=%d, inventory=%+v", e1, e2, len(snaps), inventory)
	}
	must(t, r.w.DB.Within(func(tx *store.Tx) error {
		q := store.List[model.Run](tx, "quarantine", "")
		if len(q) != 1 || q[0].Trigger != "manual" || !tx.Get("journal", q[0].ID, &model.Run{}) || len(store.List[model.Run](tx, "outbox", "")) != 0 {
			t.Fatal(q)
		}
		return nil
	}))
	var list []model.Incident
	r.call("incidents", client.Args{}, &list)
	if len(list) != 1 || list[0].Code != "REPORT_QUARANTINED" {
		t.Fatal(list)
	}
}

func TestOldManualDrillDoesNotSuppressFirstScheduledDrill(t *testing.T) {
	r := setup(t)
	r.enable()
	a := r.backup()
	r.now = r.now.Add(time.Hour)
	b := r.backup()
	p := fixture.Plan(r.w.Config).Policy
	p.RestoreTest = &model.RestoreTest{TargetRef: "sandbox", Interval: "P7D"}
	r.call("policy-apply", r.reviewed(p), nil)
	r.sync()
	r.sync()
	var preview model.RestorePreview
	r.call("restore-preview", client.Args{Restore: model.RestoreRequest{Policy: a.Policy, SnapshotID: a.SnapshotID, WorkerID: a.WorkerID, TargetRef: "sandbox"}}, &preview)
	r.call("restore", client.Args{ID: preview.ID}, nil)
	r.sync()
	r.step(true)
	r.sync()
	r.now = r.now.Add(5 * time.Hour)
	ran, err := r.w.Step(r.ctx)
	must(t, err)
	if !ran || len(r.engine.runs) != 4 || r.engine.runs[3].SnapshotID != b.SnapshotID || r.engine.runs[3].Trigger != "schedule" {
		t.Fatalf("new policy drill missed: success on old snapshot=%t, latest tested=%t, age=5h, next test interval=P7D", r.engine.runs[2].SnapshotID == a.SnapshotID, r.engine.runs[2].SnapshotID == b.SnapshotID)
	}
}

func TestRestoreOutcomeOrder(t *testing.T) {
	r := setup(t)
	r.enable()
	b := r.backup()
	req := client.Args{Restore: model.RestoreRequest{Policy: b.Policy, SnapshotID: b.SnapshotID, WorkerID: b.WorkerID, TargetRef: "standby"}}
	var early, late model.RestorePreview
	r.call("restore-preview", req, &early)
	r.now = r.now.Add(time.Minute)
	r.call("restore-preview", req, &late)
	r.call("restore", client.Args{ID: late.ID}, nil)
	r.sync()
	r.step(true)
	r.sync()
	r.now = r.now.Add(time.Minute)
	r.engine.fail = true
	r.call("restore", client.Args{ID: early.ID}, nil)
	r.sync()
	r.step(true)
	r.sync()
	var rr model.Run
	r.call("run", client.Args{ID: early.Run.ID}, &rr)
	var incidents []model.Incident
	r.call("incidents", client.Args{}, &incidents)
	if rr.State != "failed" || !rr.RequestedAt.Equal(r.now) || len(incidents) != 1 || incidents[0].RunID != rr.ID || incidents[0].Closed != nil {
		t.Fatalf("newest restore failed (%s), no incident. preview=%s, execution=%s, last success=%s", rr.Code, rr.RequestedAt, *rr.StartedAt, late.Run.RequestedAt)
	}
}

func TestOrphanedBindingAfterWorkerRemoval(t *testing.T) {
	r := setup(t)
	r.enable()
	r.backup()
	r.h.Config.Workers = nil
	r.now = r.now.Add(10 * time.Minute)
	must(t, r.h.Inspect())
	var status struct {
		Workers   []model.Inventory `json:"workers"`
		Incidents []model.Incident  `json:"incidents"`
		Policies  []model.Plan      `json:"policies"`
	}
	r.call("status", client.Args{}, &status)
	r.refused("backup", client.Args{Name: "documents", Key: "after-removal"}, "WORKER_REMOVED")
	if len(status.Workers) != 0 || len(status.Incidents) != 1 || status.Incidents[0].Code != "WORKER_REMOVED" || status.Policies[0].AckRevision != 0 {
		t.Fatal(status)
	}
}

func TestRestoreScheduleDoesNotReviveRemovedBinding(t *testing.T) {
	r := setup(t)
	r.enable()
	b := r.backup()
	req := client.Args{Restore: model.RestoreRequest{Policy: b.Policy, SnapshotID: b.SnapshotID, WorkerID: b.WorkerID, TargetRef: "standby"}}
	var preview model.RestorePreview
	r.call("restore-preview", req, &preview)
	r.call("restore", client.Args{ID: preview.ID}, nil)
	r.sync()
	p := fixture.Plan(r.w.Config).Policy
	p.Interval = "PT3H"
	r.call("policy-apply", r.reviewed(p), nil)
	r.sync()
	r.sync()
	r.step(true)
	r.sync()
	var rr model.Run
	r.call("run", client.Args{ID: preview.Run.ID}, &rr)
	if rr.State != "failed" || rr.Code != "NOT_ALLOWED" || len(r.engine.runs) != 1 {
		t.Fatalf("v%d restore runs after worker acknowledged v2", rr.Revision)
	}
}

func TestCapacityRules(t *testing.T) {
	r := setup(t)
	r.w.Config.Rules = nil
	r.w.Config.Sources = nil
	for i := 0; i < 1025; i++ {
		name := "src" + time.Unix(int64(i), 0).UTC().Format("150405")
		r.w.Config.Sources = append(r.w.Config.Sources, config.Source{Ref: name, Kind: "files", Path: filepath.Join(r.root, name)})
		r.w.Config.Rules = append(r.w.Config.Rules, config.Rule{SourceRef: name, RepositoryRef: "vault", RetentionRef: "keep-30d", MinInterval: "PT30M", MinTestInterval: "PT1H"})
	}
	if err := r.w.Config.Validate(); err == nil {
		t.Fatal("1025 grants accepted")
	}
	r.w.Config.Rules = r.w.Config.Rules[:1024]
	r.w.Config.Sources = r.w.Config.Sources[:1024]
	must(t, r.w.Config.Validate())
	r.sync()
	for i := range r.w.Config.Rules {
		r.w.Config.Rules[i].TargetRefs = make([]string, 120)
		for j := range r.w.Config.Rules[i].TargetRefs {
			r.w.Config.Rules[i].TargetRefs[j] = "sandbox"
		}
	}
	if err := r.w.Config.Validate(); err == nil || !strings.Contains(err.Error(), "inventory exceeds") {
		t.Fatal("oversize inventory", err)
	}
}

type longRun struct{ *recorder }

func (l longRun) Execute(ctx context.Context, r model.Run) model.Run {
	v := l.recorder.Execute(ctx, r)
	*l.now = l.now.Add(31 * time.Minute)
	at := *l.now
	v.FinishedAt = &at
	return v
}

func TestSlowBackupDoesNotStarveOtherKinds(t *testing.T) {
	r := setup(t)
	p := fixture.Plan(r.w.Config).Policy
	p.Interval = "PT30M"
	p.RestoreTest = &model.RestoreTest{TargetRef: "sandbox", Interval: "PT1H"}
	r.call("policy-apply", r.reviewed(p), nil)
	r.sync()
	r.sync()
	r.now = r.now.Add(31 * time.Minute)
	r.call("verify", client.Args{Name: p.Name, Key: "full-read"}, nil)
	r.sync()
	// Each reservation occurs 31 minutes after the preceding backup started. The worker has no idle slot between jobs.
	r.w.Engine = longRun{r.engine}
	for range 10 {
		r.step(true)
		r.sync()
	}
	kinds := map[string]int{}
	for _, run := range r.engine.runs[:3] {
		kinds[run.Kind]++
	}
	if kinds["backup"] != 1 || kinds["verify"] != 1 || kinds["test"] != 1 {
		t.Fatal(kinds)
	}
	var status struct{ Incidents []model.Incident }
	r.call("status", client.Args{}, &status)
	for _, i := range status.Incidents {
		if i.Code == "BACKUP_OVERRUN" {
			return
		}
	}
	t.Fatal("missing overload alert")
}

func TestFuturePointHealth(t *testing.T) {
	r := setup(t)
	p := fixture.Plan(r.w.Config).Policy
	p.Interval = "PT30M"
	p.MaxRecoveryPointAge = "PT30M"
	r.call("policy-apply", r.reviewed(p), nil)
	r.sync()
	r.sync()
	now := r.now
	workerTime := now.Add(4 * time.Minute)
	r.w.Clock = func() time.Time { return workerTime }
	r.engine.now = &workerTime
	r.call("backup", client.Args{Name: p.Name, Key: "fast-clock"}, nil)
	r.sync()
	r.step(true)
	r.sync()
	r.now = now.Add(31 * time.Minute)
	r.sync()
	must(t, r.h.Inspect())
	var incidents []model.Incident
	r.call("incidents", client.Args{}, &incidents)
	var accepted []model.Run
	r.call("snapshots", client.Args{}, &accepted)
	if len(accepted) != 1 || !accepted[0].Point().Equal(now) || !accepted[0].DataAt.Equal(now.Add(4*time.Minute)) {
		t.Fatal(accepted)
	}
	var preview model.RestorePreview
	b := accepted[0]
	r.call("restore-preview", client.Args{Restore: model.RestoreRequest{Policy: b.Policy, SnapshotID: b.SnapshotID, WorkerID: b.WorkerID, TargetRef: "standby"}}, &preview)
	if preview.DataLossWindowSeconds != 31*60 {
		t.Fatal(preview)
	}
	codes := map[string]bool{}
	for _, v := range incidents {
		codes[v.Code] = true
	}
	if !codes["CLOCK_SKEW"] || !codes["RECOVERY_POINT_TOO_OLD"] {
		t.Fatal(incidents)
	}
}

func TestRestoreDeliveryUncertainAndLateReport(t *testing.T) {
	r := setup(t)
	r.enable()
	b := r.backup()
	args := client.Args{Restore: model.RestoreRequest{Policy: b.Policy, SnapshotID: b.SnapshotID, WorkerID: b.WorkerID, TargetRef: "standby"}}
	var old model.RestorePreview
	r.call("restore-preview", args, &old)
	r.call("restore", client.Args{ID: old.ID}, nil)
	r.sync()
	// It actually ran, but the Hub received neither running nor final.
	r.step(true)
	r.now = r.now.Add(16 * time.Minute)
	must(t, r.h.Inspect())
	var previous model.Run
	r.call("run", client.Args{ID: old.Run.ID}, &previous)
	if previous.State != "unknown" || previous.Code != "DELIVERY_UNCERTAIN" {
		t.Fatal(previous)
	}
	var attempt model.RestorePreview
	r.call("restore-preview", args, &attempt)
	r.refused("restore", client.Args{ID: attempt.ID, ReviewedRunID: previous.ID}, "REVIEW_PREVIOUS_RUN")
	raw, e := r.owner.Do(r.ctx, "restore-preview", args)
	must(t, e)
	var decision model.RestorePreview
	must(t, json.Unmarshal(raw, &decision))
	for _, id := range []string{"", model.ID("run")} {
		if _, e = r.owner.Do(r.ctx, "restore", client.Args{ID: decision.ID, ReviewedRunID: id}); e == nil {
			t.Fatal("missing or unrelated review accepted")
		}
	}
	// Only the owner may explicitly authorize a different operation. Replaying
	// the decision must not execute twice or overwrite the late result.
	approved := client.Args{ID: decision.ID, ReviewedRunID: previous.ID}
	for range 2 {
		_, e = r.owner.Do(r.ctx, "restore", approved)
		must(t, e)
	}
	r.sync()
	var late model.Run
	r.call("run", client.Args{ID: previous.ID}, &late)
	if late.State != "succeeded" || late.Code != "" {
		t.Fatal(late)
	}
	r.step(true)
	r.sync()
	r.step(false)
	raw, e = r.owner.Do(r.ctx, "audit", client.Args{})
	must(t, e)
	var audit []model.Audit
	must(t, json.Unmarshal(raw, &audit))
	reviewed := 0
	for _, row := range audit {
		if row.Action == "restore.reviewed" && row.Actor == "owner" && row.Detail == previous.ID {
			reviewed++
		}
	}
	if reviewed != 1 || len(r.engine.runs) != 3 {
		t.Fatal(reviewed, len(r.engine.runs))
	}
}

func TestRunningRestoreOutlivesDeadline(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(map[bool]string{false: "immediate", true: "late"}[late], func(t *testing.T) { checkRunningRestore(t, late) })
	}
}

func checkRunningRestore(t *testing.T, late bool) {
	r := setup(t)
	r.enable()
	b := r.backup()
	args := client.Args{Restore: model.RestoreRequest{Policy: b.Policy, SnapshotID: b.SnapshotID, WorkerID: b.WorkerID, TargetRef: "standby"}}
	var p model.RestorePreview
	r.call("restore-preview", args, &p)
	r.call("restore", client.Args{ID: p.ID}, nil)
	r.sync()
	r.w.Engine = syncDuringRestore{r, late}
	r.step(true)
	r.sync()
	var done model.Run
	r.call("run", client.Args{ID: p.Run.ID}, &done)
	if done.State != "succeeded" || !done.FinishedAt.After(*done.ExpiresAt) {
		t.Fatal(done)
	}
}

type syncDuringRestore struct {
	*rig
	late bool
}

func (s syncDuringRestore) Execute(ctx context.Context, run model.Run) model.Run {
	// The late worker loses connectivity until after the deadline.
	if !s.late {
		s.sync()
	}
	s.now = s.now.Add(16 * time.Minute)
	must(s.t, s.h.Inspect())
	if s.late {
		s.sync()
		must(s.t, s.h.Inspect())
	}
	var previous model.Run
	s.call("run", client.Args{ID: run.ID}, &previous)
	if previous.State != "running" {
		s.t.Fatal(previous)
	}
	var next model.RestorePreview
	s.call("restore-preview", client.Args{Restore: model.RestoreRequest{Policy: run.Policy, SnapshotID: run.SnapshotID, WorkerID: run.WorkerID, TargetRef: run.TargetRef}}, &next)
	s.refused("restore", client.Args{ID: next.ID}, "ALREADY_RUNNING")
	return s.engine.Execute(ctx, run)
}
func (s syncDuringRestore) Reconcile(ctx context.Context, run model.Run) model.Run {
	return s.engine.Reconcile(ctx, run)
}

func TestAuditAccessAndRevision(t *testing.T) {
	r := setup(t)
	r.enable()
	r.backup()
	for i := range r.h.Config.Actors {
		if r.h.Config.Actors[i].Role == "agent" && r.h.Config.Actors[i].Project == "studio" {
			r.h.Config.Actors[i].Role = "viewer"
		}
	}
	r.refused("backup", client.Args{Name: "private-name", Key: "private-key"}, "FORBIDDEN")
	r.refused("status", client.Args{Project: "private-project"}, "FORBIDDEN")
	r.refused("audit", client.Args{}, "FORBIDDEN")
	raw, err := r.owner.Do(r.ctx, "audit", client.Args{})
	must(t, err)
	var rows []model.Audit
	must(t, json.Unmarshal(raw, &rows))
	seen := map[string]int{}
	for _, row := range rows {
		if row.Project != "studio" || row.Actor == "" {
			t.Fatal(row)
		}
		switch row.Action {
		case "refused":
			if row.Detail != "FORBIDDEN" {
				t.Fatal(row)
			}
		case "policy.apply", "run.backup", "run.succeeded":
			if row.Revision != 1 {
				t.Fatal(row)
			}
		}
		seen[row.Action]++
	}
	if seen["refused"] != 3 || seen["policy.apply"] != 1 || seen["run.backup"] != 1 || seen["run.succeeded"] != 1 || strings.Contains(string(raw), "private-") {
		t.Fatal(seen)
	}
}

func TestHistoryBackfillPaginationAndIsolation(t *testing.T) {
	r := setup(t)
	r.enable()
	a := r.backup()
	r.now = r.now.Add(time.Hour)
	b := r.backup()
	// Old databases have all runs and incidents, but no derived indexes.
	must(t, r.h.DB.Within(func(tx *store.Tx) error {
		tx.Delete("history-v1", "studio")
		for i := range 1003 {
			incident := model.Incident{Project: "studio", ID: model.ID("bh"), Kind: "backup", Subject: "documents", Opened: r.now.Add(-time.Duration(i/2) * time.Second), Closed: &r.now}
			if i == 1002 {
				incident.Closed = nil
				tx.Put("open", "studio/backup/documents", incident.ID)
			}
			tx.Put("incidents", "studio/"+incident.ID, incident)
			trial := a
			trial.ID = model.ID("run")
			trial.Kind = "test"
			trial.FinishedAt = &incident.Opened
			if i < 990 {
				trial.RepositoryID = strings.Repeat("0", 64)
				trial.SnapshotID = b.SnapshotID
			}
			tx.Put("runs", trial.Key(), trial)
		}
		tx.Put("incidents", "other/foreign", model.Incident{Project: "other", ID: "foreign"})
		return nil
	}))
	synced := make(chan error, 1)
	go func() { synced <- r.w.Sync(r.ctx) }()
	var status struct{ Incidents []model.Incident }
	r.call("status", client.Args{}, &status)
	must(t, <-synced)
	if len(status.Incidents) != 1 || status.Incidents[0].Closed != nil {
		t.Fatal(len(status.Incidents))
	}
	r.refused("incidents", client.Args{Before: "foreign"}, "NOT_FOUND")
	unique := map[string]bool{}
	var before string
	last := r.now
	for _, want := range []int{500, 500, 3} {
		var page []model.Incident
		r.call("incidents", client.Args{Before: before}, &page)
		if len(page) != want {
			t.Fatal(len(page), want)
		}
		for _, i := range page {
			if unique[i.ID] || i.Project != "studio" || i.Opened.After(last) {
				t.Fatal(i)
			}
			unique[i.ID], before, last = true, i.ID, i.Opened
		}
	}
	var points []model.Run
	r.call("snapshots", client.Args{}, &points)
	if len(points) != 2 || points[0].TestedAt != nil || points[1].TestedAt == nil || !points[1].TestedAt.Equal(r.now.Add(-495*time.Second)) {
		t.Fatal(points)
	}
	for _, point := range []model.Run{b, a} {
		r.now = r.now.Add(time.Minute)
		var p model.RestorePreview
		r.call("restore-preview", client.Args{Restore: model.RestoreRequest{Policy: point.Policy, WorkerID: point.WorkerID, TargetRef: "sandbox", SnapshotID: point.SnapshotID}}, &p)
		r.call("restore", client.Args{ID: p.ID}, nil)
		r.sync()
		r.step(true)
		r.sync()
	}
	r.call("snapshots", client.Args{}, &points)
	if points[0].TestedAt == nil || points[1].TestedAt == nil || !points[1].TestedAt.After(*points[0].TestedAt) {
		t.Fatal(points)
	}
}
