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
	"sync/atomic"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/health"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

type Executor interface {
	Execute(context.Context, model.Run) model.Run
	Reconcile(context.Context, model.Run) model.Run
}
type Worker struct {
	Disk     health.Sampler
	progress atomic.Pointer[model.Progress]
	Config   config.Worker
	DB       *store.DB
	Engine   Executor
	Client   *http.Client
	Clock    func() time.Time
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
	g := w.Config.Grant(w.Config.Rule(p.SourceRef, p.RepositoryRef))
	return g.OriginRepositoryID == p.OriginRepositoryID && g.RepositoryID == p.RepositoryID && g.SourceKind == p.SourceKind && g.Allows(p.Policy) == nil
}
func (w *Worker) validCommand(tx *store.Tx, r model.Run) bool {
	if r.Project != w.Config.Project || r.WorkerID != w.Config.ID || !model.RunID(r.ID) || !model.Name(r.Policy) || r.State != "queued" || r.Revision < 1 {
		return false
	}
	rule := w.Config.Rule(r.SourceRef, r.RepositoryRef)
	if rule.SourceRef == "" || w.Config.Repository(r.RepositoryRef).ID != r.RepositoryID {
		return false
	}
	if r.Kind == "backup" && rule.ReplicaOf != "" {
		if r.Trigger != "replica" || !r.Origin.Valid() || r.Origin.RepositoryID != w.Config.Repository(rule.CopyFromRef).ID || r.ExpiresAt == nil || r.DataAt == nil || r.DataAt.IsZero() || r.Files == 0 {
			return false
		}
	} else if r.Origin != nil || r.Trigger == "replica" {
		return false
	}
	switch r.Kind {
	case "backup", "verify":
		var p model.Plan
		return (r.ExpiresAt == nil || r.ExpiresAt.After(w.now())) && tx.Get("plans", r.Policy, &p) && w.permitted(p) && r.Matches(p) && r.Revision == p.Revision && r.TargetRef == "" && r.SnapshotID == ""
	case "test", "restore":
		// A restore-only standby need not host the source schedule. If a
		// schedule exists locally, do not revive a superseded authorization.
		var p model.Plan
		if tx.Get("plans", r.Policy, &p) && (p.Revision != r.Revision || !r.Matches(p)) {
			return false
		}
		target := w.Config.Destination(r.TargetRef)
		return (r.Trigger == "schedule" && r.Kind == "test" || r.ExpiresAt != nil && r.ExpiresAt.After(w.now())) &&
			model.Digest(r.SnapshotID) && slices.Contains(rule.TargetRefs, r.TargetRef) && target.Ref != "" &&
			(r.Kind == "test") == (target.Purpose == "test")
	}
	return false
}

func (w *Worker) Sync(ctx context.Context) error {
	request := model.SyncRequest{Observation: w.observe(), Inventory: w.Config.Inventory(), Acks: map[string]int{}, PlanDigests: map[string]string{}}
	if err := w.DB.Within(func(tx *store.Tx) error {
		for _, p := range store.List[model.Plan](tx, "plans", "") {
			if w.permitted(p) {
				request.Acks[p.Name] = p.Revision
				request.PlanDigests[p.Name] = config.PlanDigest(p)
			}
		}
		o := request.Observation
		o.Pending = tx.Count("inbox", "")
		o.Reports = tx.Count("outbox", "")
		var active model.Run
		if tx.Get("active", "run", &active) {
			if p := w.progress.Load(); p != nil && p.RunID == active.ID {
				o.Progress = p
			}
		}
		if o.Reports <= 100 {
			request.Catalog = sendCatalog(tx)
		}
		request.JournalMisses = store.Page[string](tx, "journal-misses", "", false, 100)
		request.Reports = store.Page[model.Run](tx, "outbox", "", false, 100)
		return nil
	}); err != nil {
		return err
	}
	request.SentAt = w.now()
	b, err := json.Marshal(request)
	if err != nil {
		return err
	}
	// Device readings are optional; a large inventory must not block receipts.
	if len(b) > model.MaxRequestBytes && len(request.Observation.Spaces) > 0 {
		request.Observation.Spaces = nil
		b, err = json.Marshal(request)
		if err != nil {
			return err
		}
	}
	if len(b) > model.MaxRequestBytes {
		return errors.New("sync request exceeds Hub limit")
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
		ackCatalog(tx, req.Catalog, reply.CatalogAck)
		for _, id := range req.JournalMisses {
			tx.Delete("journal-misses", id)
		}
		for _, id := range reply.JournalQueries {
			if !model.RunID(id) {
				continue
			}
			var r model.Run
			if !tx.Get("journal", id, &r) {
				tx.Put("journal-misses", id, id)
			} else if r.State != "queued" {
				tx.Put("outbox", id, r)
			}
		}
		// Compare the acknowledged state as well as the ID. The runner may have
		// replaced a running report by a terminal one during the network request.
		for _, sent := range req.Reports {
			var newest model.Run
			if !tx.Get("outbox", sent.ID, &newest) || newest.ReportID() != sent.ReportID() {
				continue
			}
			if slices.Contains(reply.Quarantined, sent.ReportID()) {
				tx.Put("quarantine", sent.ReportID(), sent)
			} else if !slices.Contains(reply.Accepted, sent.ReportID()) {
				continue
			}
			if sent.Kind == "verify" && sent.Final() {
				catalogReceipt(tx, sent, !slices.Contains(reply.Quarantined, sent.ReportID()))
			}
			tx.Delete("outbox", sent.ID)
		}
		// An empty response never silently cancels a local schedule.
		for _, p := range reply.Plans {
			if !w.permitted(p) {
				continue
			}
			var cached model.Plan
			if tx.Get("plans", p.Name, &cached) {
				if cached.Revision >= p.Revision || cached.ReplicaOf != p.ReplicaOf || cached.OriginRepositoryID != p.OriginRepositoryID || cached.SourceKind != p.SourceKind || cached.SourceRef != p.SourceRef || cached.RepositoryID != p.RepositoryID || cached.RepositoryRef != p.RepositoryRef {
					continue
				}
			}
			if p.RestoreTest != nil && (cached.RestoreTest == nil || *p.RestoreTest != *cached.RestoreTest) {
				tx.Delete("tick", p.Name+"/test")
			}
			tx.Put("plans", p.Name, p)
		}
		for _, r := range reply.Commands {
			if r.Trigger != "manual" && !(r.Trigger == "replica" && r.Kind == "backup") && !(r.Trigger == "standby" && r.Kind == "test") || r.Project != w.Config.Project || r.WorkerID != w.Config.ID || !model.RunID(r.ID) {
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
		if r.Trusted() {
			tx.Put("latest", r.Policy, r)
			tx.Delete("verify-fallback", r.Policy)
		}
		tx.Put("tick", r.Policy+"/backup", *r.StartedAt)
	}
	if r.ReplicaOf != "" || !r.Retryable || (r.State != "failed" && r.State != "partial") || r.FinishedAt == nil {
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
	if r.Kind == "verify" && r.State == "succeeded" && r.StartedAt != nil {
		tx.Put("tick", r.Policy+"/verify", *r.StartedAt)
	}
	if r.Kind == "test" && r.Trigger == "manual" && r.State == "succeeded" {
		var plan model.Plan
		var latest model.Run
		if tx.Get("plans", r.Policy, &plan) && plan.RestoreTest != nil && plan.Revision == r.Revision && plan.RestoreTest.TargetRef == r.TargetRef &&
			tx.Get("latest", r.Policy, &latest) && latest.Trusted() && latest.SnapshotID == r.SnapshotID && latest.Matches(plan) {
			tx.Put("tick", r.Policy+"/test", *r.StartedAt)
		}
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

// Rotate between due backups, explicit commands, drills and full reads. Even under
// sustained overload each non-empty lane gets at least one of four slots.
// Persist the cursor with the reservation so restarts cannot reset fairness.
func (w *Worker) choose(tx *store.Tx, now time.Time) model.Run {
	var lanes [4]model.Run
	var backupDue, testDue, verifyDue time.Time
	for _, v := range store.List[model.Run](tx, "inbox", "") {
		if lanes[1].ID == "" || v.RequestedAt.Before(lanes[1].RequestedAt) {
			lanes[1] = v
		}
	}
	for _, p := range store.List[model.Plan](tx, "plans", "") {
		if !w.permitted(p) {
			continue
		}
		at := nextDue(tx, p.Name+"/backup", p.CreatedAt, model.Period(p.Interval))
		var v retry
		if tx.Get("retry", p.Name, &v) && v.After.Before(at) {
			at = v.After
		}
		if p.ReplicaOf == "" && !now.Before(at) && (backupDue.IsZero() || at.Before(backupDue)) {
			lanes[0] = model.NewRun(p, "backup", "schedule", now)
			backupDue = at
		}
		if period := model.Period(w.Config.Rule(p.SourceRef, p.RepositoryRef).VerifyInterval); period >= time.Hour {
			due := nextDue(tx, p.Name+"/verify", p.CreatedAt, period)
			if !due.After(now) && (verifyDue.IsZero() || due.Before(verifyDue)) {
				lanes[3] = model.NewRun(p, "verify", "schedule", now)
				verifyDue = due
			}
		}
		t := p.RestoreTest
		if t == nil {
			continue
		}
		at = nextDue(tx, p.Name+"/test", time.Time{}, model.Period(t.Interval))
		if now.Before(at) || !testDue.IsZero() && !at.Before(testDue) {
			continue
		}
		var latest model.Run
		if !tx.Get("latest", p.Name, &latest) || !latest.Trusted() || !latest.Matches(p) {
			continue
		}
		test := model.NewRun(p, "test", "schedule", now)
		test.SnapshotID, test.TargetRef, test.DataAt, test.Files, test.Bytes = latest.SnapshotID, t.TargetRef, latest.DataAt, latest.Files, latest.Bytes
		lanes[2], testDue = test, at
	}
	var next int
	tx.Get("scheduler", "lane", &next)
	for offset := range lanes {
		lane := (next + offset) % len(lanes)
		work := lanes[lane]
		if work.ID == "" {
			continue
		}
		if lane == 0 && lanes[1].Kind == "backup" && lanes[1].Policy == work.Policy {
			work = lanes[1]
		}
		if work.Trigger != "schedule" {
			tx.Delete("inbox", work.ID)
		}
		// Only a contested slot consumes a turn. In particular an idle
		// period with only manual backups should not skip the next command.
		if slices.ContainsFunc(lanes[:], func(v model.Run) bool { return v.ID != "" && v.ID != work.ID }) {
			tx.Put("scheduler", "lane", (lane+1)%len(lanes))
		}
		return work
	}
	return model.Run{}
}

// Step reserves at most one operation. A missed series is coalesced into one
// current backup. The local commit precedes the first external side effect.
func (w *Worker) Step(ctx context.Context) (bool, error) {
	now := w.now()
	var work model.Run
	var key string
	var history baseline
	err := w.DB.Within(func(tx *store.Tx) error {
		var active model.Run
		if tx.Get("active", "run", &active) {
			return errors.New("worker already running or needs recovery")
		}
		work = w.choose(tx, now)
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
		if work.Trigger != "schedule" {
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
			} else if work.Kind == "test" || work.Kind == "verify" {
				tx.Put("tick", slot, now)
			}
		}
		key, history = w.baseline(tx, work)
		work.State = "running"
		persist(tx, work)
		return nil
	})
	if err != nil || work.ID == "" || work.Final() {
		return work.ID != "", err
	}
	var result model.Run
	var ids []string
	if exec, ok := w.Engine.(observedExecutor); ok {
		defer w.progress.Store(nil)
		result, ids = exec.ExecuteObserved(ctx, work, history.assess, func(p model.Progress) { w.progress.Store(&p) })
	} else {
		result = w.Engine.Execute(ctx, work)
		if result.Full() && work.Origin == nil {
			result.ReviewReason = history.assess(result)
		}
	}
	if !result.Final() || result.ID != work.ID {
		return true, errors.New("executor returned an inconsistent run")
	}
	err = w.DB.Within(func(tx *store.Tx) error {
		if result.Trusted() && work.Origin == nil {
			history = append(history, measure(result))
			tx.Put("baseline", key, history[max(0, len(history)-7):])
		}
		stage(tx, result, ids)
		persist(tx, result)
		return nil
	})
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
