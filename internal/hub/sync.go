package hub

import (
	"regexp"
	"slices"
	"time"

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
	if len(inv.Grants) > 1024 || len(req.Reports) > 200 {
		return nil, bad("SYNC_LIMIT")
	}
	for _, g := range inv.Grants {
		if !g.Valid() {
			return nil, bad("INVALID_GRANT")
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
		allowed := false
		for _, g := range inv.Grants {
			if g.RepositoryID == plan.RepositoryID && g.SourceKind == plan.SourceKind && g.Allows(plan.Policy) == nil {
				allowed = true
				break
			}
		}
		c.incident("binding", plan.Name, "WORKER_REJECTED_POLICY", "", !allowed)
		ack := req.Acks[plan.Name]
		if !allowed || ack != plan.Revision {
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
	for _, r := range req.Reports {
		if err := c.report(r); err != nil {
			return nil, err
		}
		resp.Accepted = append(resp.Accepted, r.ReportID())
	}
	resp.Commands = store.Page[model.Run](c.tx, "commands", c.key(inv.WorkerID+"/"), false, 100)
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
		r.Code != "" && !safeCode.MatchString(r.Code) || r.SnapshotID != "" && !model.Digest(r.SnapshotID) ||
		r.State == "succeeded" && (r.Code != "" || r.Retryable || r.Kind == "backup" && !r.Full()) {
		return bad("INVALID_REPORT")
	}
	var plan model.Plan
	if !c.tx.Get("plans", c.key(r.Policy), &plan) || !r.Matches(plan) || r.Revision < 1 || r.Revision > plan.Revision {
		return denied
	}
	var saved model.Run
	if c.tx.Get("runs", r.Key(), &saved) {
		if saved.WorkerID != r.WorkerID || saved.Kind != r.Kind || saved.Policy != r.Policy || saved.Revision != r.Revision ||
			saved.Trigger != r.Trigger || !saved.RequestedAt.Equal(r.RequestedAt) || saved.TargetRef != r.TargetRef ||
			saved.Kind != "backup" && saved.SnapshotID != r.SnapshotID {
			return denied
		}
		if saved.Final() {
			return nil
		}
	} else if r.Trigger != "schedule" || r.WorkerID != plan.WorkerID || !slices.Contains([]string{"backup", "test"}, r.Kind) {
		return denied
	}
	c.saveRun(r)
	if !r.Final() {
		return nil
	}
	orderKey := c.key(r.Policy + "/" + r.Kind)
	var prev model.Run
	if r.State == "succeeded" {
		if !c.tx.Get("success", orderKey, &prev) || newer(r, prev) {
			c.tx.Put("success", orderKey, r)
		}
	}
	var last model.Run
	if !c.tx.Get("outcome", orderKey, &last) || newer(r, last) {
		c.tx.Put("outcome", orderKey, r)
		c.incident(r.Kind, r.Policy, r.Code, r.ID, r.State != "succeeded")
		if r.Kind == "backup" && r.Full() {
			c.incident("monitor", r.Policy, "MONITOR_UNREACHABLE", r.ID, r.MonitorFailed)
			if c.now.Sub(*r.DataAt) <= model.Period(plan.MaxRecoveryPointAge) {
				c.incident("stale", r.Policy, "", "", false)
			}
		}
		c.alertRun(r)
	}
	c.audit("run."+r.State, r.Policy, r.ID)
	return nil
}

func newer(a, b model.Run) bool {
	if a.DataAt != nil && b.DataAt != nil && a.Kind == "backup" && b.Kind == "backup" && !a.DataAt.Equal(*b.DataAt) {
		return a.DataAt.After(*b.DataAt)
	}
	return a.RequestedAt.After(b.RequestedAt)
}
