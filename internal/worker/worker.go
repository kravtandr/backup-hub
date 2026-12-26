// Package worker persists both the last authorized schedule and a receipt
// journal. The network loop never owns the timer or the executing subprocess.
package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

type Executor interface {
	Execute(context.Context, model.Run) model.Run
	Reconcile(context.Context, model.Run) model.Run
}
type Worker struct {
	Config config.Worker
	DB     *store.DB
	Engine Executor
	Client *http.Client
	Clock  func() time.Time
}

func (w *Worker) now() time.Time {
	if w.Clock != nil {
		return w.Clock().UTC()
	}
	return time.Now().UTC()
}
func (w *Worker) permitted(p model.Plan) bool {
	if p.Project != w.Config.Project || p.WorkerID != w.Config.ID || p.Revision < 1 {
		return false
	}
	for _, g := range w.Config.Inventory().Grants {
		if g.RepositoryID == p.RepositoryID && g.SourceKind == p.SourceKind && g.Allows(p.Policy) == nil {
			return true
		}
	}
	return false
}
func (w *Worker) validCommand(tx *store.Tx, r model.Run) bool {
	if r.Project != w.Config.Project || r.WorkerID != w.Config.ID || !model.RunID(r.ID) || !model.Name(r.Policy) || r.State != "queued" || r.Revision < 1 {
		return false
	}
	rule := w.Config.Rule(r.SourceRef, r.RepositoryRef)
	if rule.SourceRef == "" || w.Config.Repository(r.RepositoryRef).ID != r.RepositoryID {
		return false
	}
	switch r.Kind {
	case "backup", "verify":
		var p model.Plan
		return tx.Get("plans", r.Policy, &p) && w.permitted(p) && r.Matches(p) && r.Revision == p.Revision && r.TargetRef == "" && r.SnapshotID == ""
	case "test", "restore":
		target := w.Config.Destination(r.TargetRef)
		return (r.Trigger == "schedule" && r.Kind == "test" || r.ExpiresAt != nil && r.ExpiresAt.After(w.now())) &&
			model.Digest(r.SnapshotID) && slices.Contains(rule.TargetRefs, r.TargetRef) && target.Ref != "" &&
			(r.Kind == "test") == (target.Purpose == "test")
	}
	return false
}

func (w *Worker) Sync(ctx context.Context) error {
	request := model.SyncRequest{Inventory: w.Config.Inventory(), Acks: map[string]int{}}
	if err := w.DB.Within(func(tx *store.Tx) error {
		for _, p := range store.List[model.Plan](tx, "plans", "") {
			if w.permitted(p) {
				request.Acks[p.Name] = p.Revision
			}
		}
		request.Reports = store.Page[model.Run](tx, "outbox", "", false, 100)
		return nil
	}); err != nil {
		return err
	}
	b, err := json.Marshal(request)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", w.Config.URL+"/v1/worker/sync", bytes.NewReader(b))
	if err != nil {
		return errors.New("invalid Hub endpoint")
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := w.Client.Do(req)
	if err != nil {
		return errors.New("Hub connection unavailable or TLS validation failed")
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return fmt.Errorf("Hub refused sync (%d)", response.StatusCode)
	}
	var reply model.SyncResponse
	if err := config.Decode(io.LimitReader(response.Body, 8<<20), &reply); err != nil {
		return errors.New("invalid Hub response")
	}
	return w.apply(request, reply)
}

func (w *Worker) apply(req model.SyncRequest, reply model.SyncResponse) error {
	return w.DB.Within(func(tx *store.Tx) error {
		// Compare the acknowledged state as well as the ID. The runner may have
		// replaced a running report by a terminal one during the network request.
		for _, sent := range req.Reports {
			var newest model.Run
			if slices.Contains(reply.Accepted, sent.ReportID()) && tx.Get("outbox", sent.ID, &newest) && newest.ReportID() == sent.ReportID() {
				tx.Delete("outbox", sent.ID)
			}
		}
		// An empty response never silently cancels a local schedule.
		for _, p := range reply.Plans {
			if !w.permitted(p) {
				continue
			}
			var cached model.Plan
			if tx.Get("plans", p.Name, &cached) {
				if cached.Revision >= p.Revision || cached.SourceRef != p.SourceRef || cached.RepositoryID != p.RepositoryID || cached.RepositoryRef != p.RepositoryRef {
					continue
				}
			}
			tx.Put("plans", p.Name, p)
		}
		for _, r := range reply.Commands {
			if r.Trigger != "manual" || r.Project != w.Config.Project || r.WorkerID != w.Config.ID || !model.RunID(r.ID) {
				return errors.New("misrouted command")
			}
			var known model.Run
			if tx.Get("journal", r.ID, &known) {
				if known.State != "queued" {
					tx.Put("outbox", known.ID, known)
				}
				continue
			}
			tx.Put("journal", r.ID, r)
			tx.Put("inbox", r.ID, r)
		}
		return nil
	})
}

type retry struct {
	Count int
	After time.Time
}

// Only known, unsuccessful backup attempts may be retried. The retry
// budget is durable and independent of the normal schedule.
func recordBackup(tx *store.Tx, r model.Run) {
	if r.Full() {
		tx.Put("latest", r.Policy, r)
		tx.Put("tick", r.Policy+"/backup", *r.StartedAt)
	}
	if !r.Retryable || (r.State != "failed" && r.State != "partial") || r.FinishedAt == nil {
		tx.Delete("retry", r.Policy)
		return
	}
	backoff := [...]time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}
	var v retry
	tx.Get("retry", r.Policy, &v)
	if v.Count >= len(backoff) {
		tx.Delete("retry", r.Policy)
		return
	}
	v.After = r.FinishedAt.Add(backoff[v.Count])
	v.Count++
	tx.Put("retry", r.Policy, v)
}

func persist(tx *store.Tx, r model.Run) {
	tx.Put("journal", r.ID, r)
	tx.Put("outbox", r.ID, r)
	if r.State == "running" {
		tx.Put("active", "run", r)
	} else {
		tx.Delete("active", "run")
	}
	if r.Kind == "backup" && r.Final() {
		recordBackup(tx, r)
	}
	if r.Kind == "test" && r.State == "succeeded" {
		tx.Put("tick", r.Policy+"/test", *r.StartedAt)
	}
}

func (w *Worker) Recover(ctx context.Context) error {
	var r model.Run
	if err := w.DB.Within(func(tx *store.Tx) error { tx.Get("active", "run", &r); return nil }); err != nil {
		return err
	}
	if r.ID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	result := w.Engine.Reconcile(ctx, r)
	return w.DB.Within(func(tx *store.Tx) error { persist(tx, result); return nil })
}

func nextDue(tx *store.Tx, name string, base time.Time, period time.Duration) time.Time {
	var at time.Time
	if tx.Get("tick", name, &at) && at.After(base) {
		base = at
	}
	return base.Add(period)
}

func (w *Worker) scheduled(tx *store.Tx, now time.Time) model.Run {
	var next model.Run
	var earliest time.Time
	for _, p := range store.List[model.Plan](tx, "plans", "") {
		if !w.permitted(p) {
			continue
		}
		backupAt := nextDue(tx, p.Name+"/backup", p.CreatedAt, model.Period(p.Interval))
		var v retry
		if tx.Get("retry", p.Name, &v) && v.After.Before(backupAt) {
			backupAt = v.After
		}
		if !now.Before(backupAt) && (next.Kind != "backup" || backupAt.Before(earliest)) {
			next = model.NewRun(p, "backup", "schedule", now)
			earliest = backupAt
		}
		t := p.RestoreTest
		if t == nil || next.Kind == "backup" {
			continue
		}
		var latest model.Run
		if !tx.Get("latest", p.Name, &latest) || !latest.Full() || !latest.Matches(p) {
			continue
		}
		at := nextDue(tx, p.Name+"/test", time.Time{}, model.Period(t.Interval))
		if !now.Before(at) && (next.ID == "" || at.Before(earliest)) {
			next = model.NewRun(p, "test", "schedule", now)
			next.SnapshotID = latest.SnapshotID
			next.TargetRef = t.TargetRef
			next.DataAt = latest.DataAt
			next.Files = latest.Files
			next.Bytes = latest.Bytes
			earliest = at
		}
	}
	return next
}

// Step reserves at most one operation. A missed series is coalesced into one
// current backup. The local commit precedes the first external side effect.
func (w *Worker) Step(ctx context.Context) (bool, error) {
	now := w.now()
	var work model.Run
	err := w.DB.Within(func(tx *store.Tx) error {
		var active model.Run
		if tx.Get("active", "run", &active) {
			return errors.New("worker already running or needs recovery")
		}
		items := store.List[model.Run](tx, "inbox", "")
		slices.SortFunc(items, func(a, b model.Run) int { return a.RequestedAt.Compare(b.RequestedAt) })
		work = w.scheduled(tx, now)
		// Optional manual work cannot starve a due backup. A manual backup
		// of that same policy can cover its scheduled slot if successful.
		if len(items) > 0 && (work.Kind != "backup" || (items[0].Kind == "backup" && items[0].Policy == work.Policy)) {
			work = items[0]
			tx.Delete("inbox", work.ID)
		}
		if work.ID == "" {
			return nil
		}
		work.StartedAt = &now
		if !w.validCommand(tx, work) {
			work.Finish("failed", "NOT_ALLOWED", now)
			persist(tx, work)
			return nil
		}
		slot := work.Policy + "/" + work.Kind
		if work.Trigger == "manual" {
			var previous time.Time
			if tx.Get("manual", slot, &previous) && now.Sub(previous) < 10*time.Second {
				work.Finish("failed", "TOO_FREQUENT", now)
				persist(tx, work)
				return nil
			}
			tx.Put("manual", slot, now)
		} else {
			// Do not postpone the normal slot on a failed retry or manual run.
			var p model.Plan
			if work.Kind == "backup" && tx.Get("plans", work.Policy, &p) &&
				!now.Before(nextDue(tx, slot, p.CreatedAt, model.Period(p.Interval))) {
				tx.Delete("retry", work.Policy)
				tx.Put("tick", slot, now)
			} else if work.Kind == "test" {
				tx.Put("tick", slot, now)
			}
		}
		work.State = "running"
		persist(tx, work)
		return nil
	})
	if err != nil || work.ID == "" || work.Final() {
		return work.ID != "", err
	}
	result := w.Engine.Execute(ctx, work)
	if !result.Final() || result.ID != work.ID {
		return true, errors.New("executor returned an inconsistent run")
	}
	err = w.DB.Within(func(tx *store.Tx) error { persist(tx, result); return nil })
	if err == nil {
		slog.Info("operation", "id", result.ID, "kind", result.Kind, "state", result.State, "code", result.Code)
	}
	return true, err
}

func (w *Worker) Run(ctx context.Context) error {
	if err := w.Recover(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	wake := make(chan struct{}, 1)
	syncNow := make(chan struct{}, 1)
	signal := func(ch chan struct{}) {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	go func() {
		defer close(done)
		offline := false
		for ctx.Err() == nil {
			err := w.Sync(ctx)
			if err != nil && ctx.Err() == nil && !offline {
				slog.Warn("sync unavailable, using cached schedule", "reason", err)
			}
			if err == nil && offline {
				slog.Info("worker synchronized")
			}
			offline = err != nil
			if !offline {
				signal(wake)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(w.Config.PollSeconds) * time.Second):
			case <-syncNow:
			}
		}
	}()
	defer func() { cancel(); <-done }()
	for ctx.Err() == nil {
		ran, err := w.Step(ctx)
		if err != nil {
			return err
		}
		if ran {
			signal(syncNow)
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-wake:
		case <-time.After(time.Second):
		}
	}
	return nil
}
