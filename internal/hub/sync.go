package hub

import (
	"regexp"
	"slices"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

var safeCode = regexp.MustCompile("^[A-Z][A-Z0-9_]{0,63}$")

func (c *call) syncWorker() (any, error) {
	var req model.SyncRequest
	if err := c.decode(&req); err != nil {
		return nil, err
	}
	inv := req.Inventory
	if inv.Project != c.actor.Project || inv.WorkerID != c.actor.ID {
		return nil, denied
	}
	if len(inv.Grants) > model.MaxGrants || len(req.Reports) > 200 || len(req.JournalMisses) > 100 {
		return nil, bad("SYNC_LIMIT")
	}
	for _, g := range inv.Grants {
		if !g.Valid() {
			return nil, bad("INVALID_GRANT")
		}
	}
	for _, r := range req.Reports {
		if r.WorkerID != inv.WorkerID || r.Project != inv.Project {
			return nil, denied
		}
	}
	inv.LastSeen = c.now
	c.tx.Put("inventory", c.key(inv.WorkerID), inv)
	c.incident("worker", inv.WorkerID, "", "", false)
	resp := model.SyncResponse{Plans: []model.Plan{}, Accepted: []string{}}
	for _, plan := range store.List[model.Plan](c.tx, "plans", c.key("")) {
		if plan.WorkerID != inv.WorkerID {
			continue
		}
		_, allowed := grant(inv, plan)
		c.incident("binding", plan.Name, "WORKER_REJECTED_POLICY", "", !allowed)
		ack := req.Acks[plan.Name]
		matches := ack == plan.Revision && req.PlanDigests[plan.Name] == config.PlanDigest(plan)
		divergent := allowed && ack >= plan.Revision && !matches && req.PlanDigests[plan.Name] != ""
		c.incident("revision", plan.Name, "PLAN_DIVERGED", "", divergent)
		if divergent {
			c.tx.Put("conflict", c.key(plan.Name), ack)
		} else if matches {
			c.tx.Delete("conflict", c.key(plan.Name))
		}
		if !allowed || !matches {
			ack = 0
		}
		if plan.AckRevision != ack {
			plan.AckRevision = ack
			c.tx.Put("plans", c.key(plan.Name), plan)
		}
		if allowed {
			resp.Plans = append(resp.Plans, plan)
		}
	}
	// A closing success can arrive before an older failure after an outage.
	// Process newest first; historical errors still enter the next digest.
	// Process backups before tests so a manual drill can refer to a point
	// confirmed in this same batch, independent of outbox key order.
	slices.SortStableFunc(req.Reports, func(a, b model.Run) int {
		if a.Kind == "backup" && b.Kind != "backup" {
			return -1
		}
		if b.Kind == "backup" && a.Kind != "backup" {
			return 1
		}
		return compareExecution(b, a)
	})
	for _, r := range req.Reports {
		r.TestedAt, r.RecoveryPointAt, r.Progress, r.Missing, r.Retention = nil, nil, nil, false, nil
		if r.Full() {
			ahead := max(req.SentAt.Sub(c.now), r.DataAt.Sub(c.now))
			if ahead > model.ClockTolerance {
				corrected := r.DataAt.Add(-ahead)
				r.RecoveryPointAt = &corrected
			}
		}
		if err := c.report(r); err != nil {
			// Only validation errors are isolated. Store errors still abort the whole transaction.
			if !model.RunID(r.ID) {
				return nil, err
			}
			key := c.key(inv.WorkerID + "/" + r.ReportID())
			if !c.tx.Get("quarantine", key, &model.Run{}) {
				c.tx.Put("quarantine", key, r)
				c.audit("report.quarantined", r.ID, err.Error())
				c.incident("report", inv.WorkerID, "REPORT_QUARANTINED", r.ID, true)
			}
			resp.Quarantined = append(resp.Quarantined, r.ReportID())
			continue
		}
		resp.Accepted = append(resp.Accepted, r.ReportID())
	}
	if req.Catalog != nil {
		resp.CatalogAck = c.catalog(inv, *req.Catalog)
	}
	for _, id := range req.JournalMisses {
		if model.RunID(id) {
			c.tx.Delete("receipts", c.key(inv.WorkerID+"/"+id))
		}
	}
	c.observe(inv, req.Observation, &resp)
	for _, p := range resp.Plans {
		c.scheduleTransfer(p)
	}
	resp.Commands = c.commands(inv.WorkerID)
	return resp, nil
}

func (c *call) report(r model.Run) error {
	if r.Project != c.actor.Project || r.WorkerID != c.actor.ID {
		return denied
	}
	latest := c.now.Add(5 * time.Minute)
	invalidTime := func(at *time.Time) bool { return at != nil && (at.IsZero() || at.After(latest)) }
	if !model.RunID(r.ID) || !model.Name(r.Policy) || invalidTime(&r.RequestedAt) ||
		r.State != "running" && !r.Final() || r.StartedAt == nil || r.Final() != (r.FinishedAt != nil) ||
		invalidTime(r.StartedAt) || invalidTime(r.FinishedAt) || invalidTime(r.DataAt) ||
		r.ReviewReason != "" && (!r.Full() || r.ReviewReason != "BACKUP_SIZE_ANOMALY" && r.ReviewReason != "BACKUP_DURATION_ANOMALY") ||
		r.FinishedAt != nil && r.StartedAt != nil && r.FinishedAt.Before(*r.StartedAt) || r.Code != "" && !safeCode.MatchString(r.Code) || r.SnapshotID != "" && !model.Digest(r.SnapshotID) ||
		r.State == "succeeded" && (r.Code != "" || r.Retryable || r.Kind == "backup" && !r.Full()) {
		return bad("INVALID_REPORT")
	}
	var plan model.Plan
	if !c.tx.Get("plans", c.key(r.Policy), &plan) || !r.Matches(plan) || r.Revision < 1 || r.Revision > plan.Revision {
		return denied
	}
	transfer := plan.ReplicaOf != "" && r.Kind == "backup"
	if transfer != (r.Trigger == "replica") || transfer != (r.Origin != nil) {
		return denied
	}
	var saved model.Run
	if c.tx.Get("runs", r.Key(), &saved) {
		if transfer {
			if !sameTransfer(r, saved) {
				return denied
			}
			r.RecoveryPointAt = saved.RecoveryPointAt
		}
		if saved.WorkerID != r.WorkerID || saved.Kind != r.Kind || saved.Policy != r.Policy || saved.Revision != r.Revision ||
			saved.Trigger != r.Trigger || !saved.RequestedAt.Equal(r.RequestedAt) || saved.TargetRef != r.TargetRef ||
			saved.Kind != "backup" && saved.SnapshotID != r.SnapshotID {
			return denied
		}
		if saved.Final() && !(saved.State == "unknown" && saved.Code == "DELIVERY_UNCERTAIN") {
			return nil
		}
		// A late running receipt also supersedes delivery uncertainty: an
		// owner must not authorize another attempt while this one is active.
		// Retain the Hub's original deadline on late receipts.
		r.ExpiresAt = saved.ExpiresAt
	} else if r.Trigger != "schedule" || r.WorkerID != plan.WorkerID || !slices.Contains([]string{"backup", "test", "verify"}, r.Kind) {
		return denied
	}
	c.saveRun(r)
	if !r.Final() {
		return nil
	}
	orderKey := c.key(r.Policy + "/" + r.Kind)
	var prev model.Run
	if r.State == "succeeded" {
		if (r.Kind != "backup" || r.Trusted()) && (!c.tx.Get("success", orderKey, &prev) || newerSuccess(r, prev)) {
			c.tx.Put("success", orderKey, r)
		}
		if r.Kind == "test" && r.FinishedAt != nil {
			c.indexTest(r)
			var backup, drill model.Run
			if plan.RestoreTest != nil && r.TargetRef == plan.RestoreTest.TargetRef && r.Revision == plan.Revision && r.WorkerID == plan.WorkerID &&
				(r.Trigger == "schedule" || c.tx.Get("success", c.key(r.Policy+"/backup"), &backup) && backup.SnapshotID == r.SnapshotID) &&
				(!c.tx.Get("drill", c.key(r.Policy), &drill) || compareExecution(r, drill) > 0) {
				c.tx.Put("drill", c.key(r.Policy), r)
			}
		}
	} else {
		c.countFailure(r)
	}
	orderKey = c.key(r.Policy + "/" + outcomeKind(r))
	var last model.Run
	current := !c.tx.Get("outcome", orderKey, &last) || compareExecution(r, last) > 0
	if current {
		c.tx.Put("outcome", orderKey, r)
		c.incident(outcomeKind(r), r.Policy, r.Code, r.ID, r.State != "succeeded")
		if r.Kind == "backup" && r.Full() {
			c.incident("anomaly", r.Policy, r.ReviewReason, r.ID, r.ReviewReason != "")
			if r.Trusted() {
				c.incident("monitor", r.Policy, "MONITOR_UNREACHABLE", r.ID, r.MonitorFailed)
			}
			c.incident("clock", r.Policy, "CLOCK_SKEW", r.ID, r.RecoveryPointAt != nil)
			c.incident("overload", r.Policy, "BACKUP_OVERRUN", r.ID, model.Period(plan.Interval) > 0 && r.FinishedAt.Sub(*r.StartedAt) >= model.Period(plan.Interval))
			if r.Fresh(c.now, plan) {
				c.incident("stale", r.Policy, "", "", false)
			}
		}
	}
	if r.Kind == "test" && r.WorkerID != plan.WorkerID && r.State == "succeeded" {
		c.recordStandby(r)
	}
	if (current || r.Kind == "restore") && r.ReviewReason == "" {
		c.alertRun(r)
	}
	c.auditPolicy("run."+r.State, r.Policy, r.ID, r.Revision)
	return nil
}

// A scheduled standby drill must not close the primary worker's test incident.
func outcomeKind(r model.Run) string {
	if r.Trigger == "standby" {
		return "standby-test"
	}
	return r.Kind
}

func compareExecution(a, b model.Run) int {
	for _, pair := range [][2]*time.Time{{a.FinishedAt, b.FinishedAt}, {a.StartedAt, b.StartedAt}} {
		if pair[0] == nil && pair[1] != nil {
			return -1
		}
		if pair[0] != nil && pair[1] == nil {
			return 1
		}
		if pair[0] != nil && !pair[0].Equal(*pair[1]) {
			return pair[0].Compare(*pair[1])
		}
	}
	return a.RequestedAt.Compare(b.RequestedAt)
}
func newerSuccess(a, b model.Run) bool {
	if a.Kind == "backup" && !a.Point().Equal(b.Point()) {
		return a.Point().After(b.Point())
	}
	return compareExecution(a, b) > 0
}
