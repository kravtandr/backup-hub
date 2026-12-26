package hub

import (
	"slices"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
)

func standbyKey(policy, worker, target string) string { return policy + "/" + worker + "/" + target }
func (c *call) standbyAuthorized(p model.Plan, r model.Run) bool {
	for _, s := range c.h.Config.StandbyChecks {
		if s.Project == r.Project && s.Policy == r.Policy && s.WorkerID == r.WorkerID && s.TargetRef == r.TargetRef {
			return c.standbyAllowed(p, s)
		}
	}
	return false
}

func (c *call) recordStandby(r model.Run) {
	key := c.key(standbyKey(r.Policy, r.WorkerID, r.TargetRef))
	var old model.Run
	if !c.tx.Get("standby", key, &old) || compareExecution(r, old) > 0 {
		c.tx.Put("standby", key, r)
	}
}
func (c *call) standbyAllowed(p model.Plan, s config.StandbyCheck) bool {
	var inv model.Inventory
	if s.WorkerID == p.WorkerID || !c.registered(s.WorkerID) || !c.tx.Get("inventory", c.key(s.WorkerID), &inv) || c.offline(inv.LastSeen) {
		return false
	}
	var o model.Observation
	if !c.tx.Get("observation", c.key(s.WorkerID), &o) {
		return false
	}
	for _, g := range inv.Grants {
		if g.SourceKind == p.SourceKind && g.SourceRef == p.SourceRef && g.RepositoryID == p.RepositoryID && g.RepositoryRef == p.RepositoryRef && model.Period(s.Interval) >= model.Period(g.MinTestInterval) && slices.Contains(g.Targets, model.Target{Ref: s.TargetRef, Purpose: "test"}) {
			return true
		}
	}
	return false
}
func (c *call) offline(seen time.Time) bool {
	return seen.IsZero() || c.now.Sub(seen) > time.Duration(c.h.Config.OfflineAfterSeconds)*time.Second
}

// Only trusted local configuration may opt a second machine into periodic
// disposable tests. This never creates a retained recovery destination.
func (c *call) standbyCheck(s config.StandbyCheck) {
	var p model.Plan
	if !c.tx.Get("plans", c.key(s.Policy), &p) || !c.standbyAllowed(p, s) {
		c.incident("standby", s.Policy, "STANDBY_UNAVAILABLE", "", true)
		return
	}
	key := c.key(standbyKey(s.Policy, s.WorkerID, s.TargetRef))
	var proof model.Run
	interval := model.Period(s.Interval)
	recent := c.tx.Get("standby", key, &proof) && proof.FinishedAt != nil && proof.Revision == p.Revision && c.now.Sub(*proof.FinishedAt) < interval
	if recent {
		c.tx.Delete("standby-due", key)
		c.incident("standby", s.Policy, "", "", false)
		return
	}
	// Starting a scheduled test on time is not a failure. Allow its delivery
	// window and local execution budget before raising an overdue warning.
	var due time.Time
	if !c.tx.Get("standby-due", key, &due) {
		due = c.now
		c.tx.Put("standby-due", key, due)
	}
	var o model.Observation
	c.tx.Get("observation", c.key(s.WorkerID), &o)
	if c.now.Sub(due) > 15*time.Minute+time.Duration(o.TimeoutSeconds)*time.Second {
		c.incident("standby", s.Policy, "STANDBY_UNTESTED", "", true)
	}
	var last time.Time
	if c.tx.Get("standby-tick", key, &last) && c.now.Sub(last) < interval {
		return
	}
	var snap model.Run
	if !c.tx.Get("success", c.key(s.Policy+"/backup"), &snap) || !snap.Trusted() || !snap.Matches(p) {
		return
	}
	r := model.NewRun(p, "test", "standby", c.now)
	expiry := c.now.Add(15 * time.Minute)
	r.WorkerID, r.TargetRef, r.ExpiresAt = s.WorkerID, s.TargetRef, &expiry
	r.SnapshotID, r.Files, r.Bytes, r.DataAt = snap.SnapshotID, snap.Files, snap.Bytes, snap.DataAt
	if c.admit(r, "") != nil {
		return
	}
	c.tx.Put("standby-tick", key, c.now)
	c.saveRun(r)
	c.auditPolicy("standby.test", s.Policy, r.ID, p.Revision)
}
