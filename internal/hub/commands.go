package hub

import (
	"time"

	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

// An absence of proof of non-delivery (including pre-upgrade commands) is
// never permission to repeat a restore. A running operation outlives its
// start deadline. Its worker remains authoritative for the final result.
func (c *call) expire(r *model.Run) bool {
	if r.State != "queued" {
		return false
	}
	// Pre-upgrade backup and verify commands had no deadline.
	if r.ExpiresAt == nil && manualReadOrBackup(*r) {
		setStartDeadline(r)
	}
	if r.ExpiresAt == nil || r.ExpiresAt.After(c.now) {
		return false
	}
	var unissued bool
	if c.tx.Get("unissued", r.Key(), &unissued) && unissued {
		r.Finish("failed", "EXPIRED", c.now)
	} else {
		r.Finish("unknown", "DELIVERY_UNCERTAIN", c.now)
	}
	c.saveRun(*r)
	c.incident(outcomeKind(*r), r.Policy, r.Code, r.ID, true)
	c.auditPolicy(r.Kind+"."+r.Code, r.Policy, r.ID, r.Revision)
	c.alertRun(*r)
	return true
}

func (c *call) admit(r model.Run, reviewed string) error {
	key := c.key(r.Policy + "/" + r.Kind)
	var last string
	var v model.Run
	if c.tx.Get("last-request", key, &last) && c.tx.Get("runs", c.key(last), &v) {
		c.expire(&v)
		if !v.Final() {
			return conflict("ALREADY_RUNNING")
		}
		if v.Trigger == "replica" && v.State == "unknown" && c.tx.Get("receipts", c.key(v.WorkerID+"/"+v.ID), new(string)) {
			return conflict("ALREADY_RUNNING")
		}
		if v.State == "unknown" && v.Trigger != "replica" && !manualReadOrBackup(v) && v.ExpiresAt != nil {
			if reviewed != v.ID || c.actor.Role != "owner" {
				return conflict("REVIEW_PREVIOUS_RUN")
			}
			c.auditPolicy("restore.reviewed", r.Policy, v.ID, v.Revision)
		} else if reviewed != "" {
			return conflict("STALE_REVISION")
		}
		if c.now.Sub(v.RequestedAt) < 10*time.Second {
			return fault{429, "TOO_FREQUENT"}
		}
	} else if reviewed != "" {
		return conflict("STALE_REVISION")
	}
	c.tx.Put("last-request", key, r.ID)
	return nil
}

func manualReadOrBackup(r model.Run) bool {
	return r.Trigger == "manual" && (r.Kind == "backup" || r.Kind == "verify")
}
func setStartDeadline(r *model.Run) {
	deadline := r.RequestedAt.Add(time.Hour)
	r.ExpiresAt = &deadline
}

// The delivery marker changes in the same transaction that constructs the
// response. A lost response therefore counts as possible delivery.
func (c *call) commands(worker string) []model.Run {
	out := []model.Run{}
	prefix := c.key(worker + "/")
	// Page past blocked jobs. Limit eligible deliveries, not rows examined.
	for after := ""; len(out) < 100; {
		page := store.PageAfter[model.Run](c.tx, "commands", prefix, after, 100)
		for _, r := range page {
			after = prefix + r.ID
			if c.expire(&r) {
				continue
			}
			var p model.Plan
			if !c.tx.Get("plans", c.key(r.Policy), &p) || p.Revision != r.Revision || !r.Matches(p) ||
				r.Trigger == "standby" && !c.standbyAuthorized(p, r) || r.Trigger == "replica" && !c.sourcePresent(r) {
				var unissued bool
				if c.tx.Get("unissued", r.Key(), &unissued) && unissued {
					r.Finish("failed", "STALE_REVISION", c.now)
					c.saveRun(r)
					c.auditPolicy("run.stale", r.Policy, r.ID, r.Revision)
				}
				continue
			}
			if p.WorkerID == worker && p.AckRevision != p.Revision {
				continue
			}
			c.tx.Delete("unissued", r.Key())
			out = append(out, r)
			if len(out) == 100 {
				break
			}
		}
		if len(page) < 100 {
			break
		}
	}
	return out
}

// PrepareExport invalidates only claims that can become false after the
// snapshot. Workers may accept changes or receive commands from the old Hub
// before the new one starts. Keep every command, receipt and audit record.
func PrepareExport(tx *store.Tx) error {
	for _, p := range store.List[model.Plan](tx, "plans", "") {
		if p.AckRevision != 0 {
			p.AckRevision = 0
			tx.Put("plans", p.Project+"/"+p.Name, p)
		}
	}
	for _, r := range store.List[model.Run](tx, "commands", "") {
		tx.Delete("unissued", r.Key())
	}
	return nil
}
