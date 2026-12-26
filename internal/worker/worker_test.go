package worker

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

func ledger(t *testing.T, path string) *store.DB {
	t.Helper()
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func transaction(t *testing.T, db *store.DB, fn func(*store.Tx)) {
	t.Helper()
	if err := db.Within(func(tx *store.Tx) error { fn(tx); return nil }); err != nil {
		t.Fatal(err)
	}
}

func running() model.Run {
	now := time.Now().UTC()
	r := model.NewRun(model.Plan{Policy: model.Policy{Project: "team", BackupSpec: model.BackupSpec{Name: "docs"}}, WorkerID: "west", Revision: 1}, "backup", "manual", now)
	r.State, r.StartedAt = "running", &now
	return r
}

func TestLateReceiptCannotDiscardResult(t *testing.T) {
	w := Worker{DB: ledger(t, filepath.Join(t.TempDir(), "worker.db"))}
	defer w.DB.Close()
	start := running()
	transaction(t, w.DB, func(tx *store.Tx) { persist(tx, start) })
	result := start
	result.DataAt = start.StartedAt
	result.Files, result.SnapshotID = 1, strings.Repeat("b", 64)
	result.Finish("succeeded", "", time.Now().UTC())
	transaction(t, w.DB, func(tx *store.Tx) { persist(tx, result) })
	for _, sent := range []model.Run{start, result} {
		err := w.apply(model.SyncRequest{Reports: []model.Run{sent}}, model.SyncResponse{Accepted: []string{sent.ReportID()}})
		if err != nil {
			t.Fatal(err)
		}
		transaction(t, w.DB, func(tx *store.Tx) {
			var pending model.Run
			exists := tx.Get("outbox", start.ID, &pending)
			if exists != (sent.State == "running") || exists && !pending.Full() {
				t.Fatalf("receipt %s lost or duplicated the result", sent.ReportID())
			}
		})
	}
}

type recoveryOnly struct{ calls int }

func (e *recoveryOnly) Execute(context.Context, model.Run) model.Run {
	panic("interrupted run was executed twice")
}

func (e *recoveryOnly) Reconcile(_ context.Context, r model.Run) model.Run {
	e.calls++
	r.SnapshotID = strings.Repeat("a", 64)
	r.Finish("unknown", "SNAPSHOT_NEEDS_REVIEW", time.Now().UTC())
	return r
}

func TestInterruptedBackupIsReconciledOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.db")
	db := ledger(t, path)
	r := running()
	transaction(t, db, func(tx *store.Tx) { persist(tx, r) })
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	engine := &recoveryOnly{}
	w := Worker{DB: ledger(t, path), Engine: engine}
	defer w.DB.Close()
	w.Config.ID, w.Config.Project = r.WorkerID, r.Project
	for range 2 {
		if err := w.Recover(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	// A Hub which never received the running state resends the command.
	r.State, r.StartedAt = "queued", nil
	if err := w.apply(model.SyncRequest{}, model.SyncResponse{Commands: []model.Run{r}}); err != nil {
		t.Fatal(err)
	}
	if ran, err := w.Step(t.Context()); err != nil || ran || engine.calls != 1 {
		t.Fatalf("ran=%t err=%v reconciled=%d", ran, err, engine.calls)
	}
	transaction(t, w.DB, func(tx *store.Tx) {
		var pending model.Run
		if !tx.Get("outbox", r.ID, &pending) || pending.State != "unknown" || !model.Digest(pending.SnapshotID) ||
			tx.Get("latest", r.Policy, &pending) || tx.Get("retry", r.Policy, &retry{}) {
			t.Fatal("interrupted run must stay visible without automatic replay or promotion")
		}
	})
}
