package hub

import (
	"slices"
	"time"

	"github.com/kravtandr/backup-hub/internal/health"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

const day = 24 * time.Hour

// Capacity of a local volume is not a remote provider's remaining quota.
// Use at least 24 hours of net consumption, retaining only daily samples.
func (c *call) capacity(subject string, m model.Space) model.Space {
	m.At = c.now
	m.DaysLeft = nil
	if m.Total == 0 {
		return m
	}
	key := c.key(subject)
	var samples []model.Space
	c.tx.Get("space-samples", key, &samples)
	samples = slices.DeleteFunc(samples, func(v model.Space) bool { return v.Total != m.Total || c.now.Sub(v.At) > 8*day || v.At.After(c.now) })
	if len(samples) > 0 {
		first := samples[0]
		if elapsed := c.now.Sub(first.At); elapsed >= day && m.Available < first.Available {
			days := float64(m.Available) / float64(first.Available-m.Available) * (elapsed.Hours() / 24)
			if days < 36500 {
				n := int(days)
				m.DaysLeft = &n
			}
		}
	}
	if len(samples) == 0 || c.now.Sub(samples[len(samples)-1].At) >= day {
		c.tx.Put("space-samples", key, append(samples, m))
	}
	// Expose low space immediately in telemetry. Debounce transient dips;
	// critical readings (<=1%) do not wait for confirmation.
	var since time.Time
	low := health.Low(m)
	if !low {
		c.tx.Delete("low-since", key)
	} else if !c.tx.Get("low-since", key, &since) {
		since = c.now
		c.tx.Put("low-since", key, since)
	}
	c.incident("capacity", subject, "LOW_DISK_SPACE", "", low && (m.Available <= m.Total/100 || c.now.Sub(since) >= 5*time.Minute))
	c.incident("forecast", subject, "DISK_FULL_SOON", "", m.DaysLeft != nil && *m.DaysLeft < 7)
	return m
}

func (c *call) observe(inv model.Inventory, o *model.Observation, reply *model.SyncResponse) {
	key := c.key(inv.WorkerID)
	if c.req != nil && c.req.TLS != nil && len(c.req.TLS.VerifiedChains) > 0 {
		var expiry time.Time
		for _, cert := range c.req.TLS.VerifiedChains[0] {
			if expiry.IsZero() || cert.NotAfter.Before(expiry) {
				expiry = cert.NotAfter
			}
		}
		c.tx.Put("worker-cert", key, expiry)
		c.expiration(inv.WorkerID, expiry)
	}
	if o == nil {
		c.tx.Delete("observation", key)
		c.tx.Delete("observed-at", key)
		return
	}
	if len(o.Spaces) > model.MaxGrants+2 || o.Pending < 0 || o.Reports < 0 || o.TimeoutSeconds < 0 || o.TimeoutSeconds > 86400 {
		return
	}
	seen := map[string]bool{}
	for _, m := range o.Spaces {
		k := m.Kind + "/" + m.Ref
		valid := m.Ref == "" && (m.Kind == "state" || m.Kind == "staging") || m.Kind == "repository" && model.Name(m.Ref) && slices.ContainsFunc(inv.Grants, func(g model.Grant) bool { return g.Backend == "local" && g.RepositoryRef == m.Ref })
		if !valid || m.Available > m.Total || seen[k] {
			o.Spaces = nil
			break
		}
		seen[k] = true
	}
	for i, m := range o.Spaces {
		o.Spaces[i] = c.capacity("worker/"+inv.WorkerID+"/"+m.Kind+"/"+m.Ref, m)
	}
	if p := o.Progress; p != nil {
		var r model.Run
		if model.RunID(p.RunID) && p.Percent >= 0 && p.Percent <= 100 && c.tx.Get("active-runs", c.key(p.RunID), &r) && r.WorkerID == inv.WorkerID {
			if p.At.IsZero() || p.At.After(c.now.Add(model.ClockTolerance)) {
				p.At = c.now
			}
			c.tx.Put("progress", r.Key(), p)
		}
		o.Progress = nil
	}
	c.tx.Put("observation", key, o)
	c.tx.Put("observed-at", key, c.now)
	c.incident("backlog", inv.WorkerID, "WORKER_BACKLOG", "", o.Reports > 100 || o.Pending >= 100)
	// Re-query until we receive a receipt or explicit journal miss; never
	// reissue an operation on uncertainty.
	for _, id := range store.Page[string](c.tx, "receipts", key+"/", false, 100) {
		reply.JournalQueries = append(reply.JournalQueries, id)
	}
	for _, r := range store.List[model.Run](c.tx, "active-runs", c.key("")) {
		if r.WorkerID != inv.WorkerID || len(reply.JournalQueries) >= 100 {
			continue
		}
		var at time.Time
		if !c.tx.Get("asked", r.Key(), &at) || c.now.Sub(at) >= time.Minute {
			reply.JournalQueries = append(reply.JournalQueries, r.ID)
			c.tx.Put("asked", r.Key(), c.now)
		}
	}
}
func (c *call) expiration(id string, at time.Time) {
	if !at.IsZero() {
		c.incident("certificate", id, "CERTIFICATE_EXPIRING", "", at.Sub(c.now) <= 30*day)
	}
}
func (c *call) running(r model.Run) {
	if r.StartedAt == nil {
		return
	}
	var o model.Observation
	c.tx.Get("observation", c.key(r.WorkerID), &o)
	timeout := time.Duration(o.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = time.Hour
	}
	overdue := c.now.Sub(*r.StartedAt) > timeout+time.Minute
	c.incident("running", r.ID, "RUN_TIMEOUT", r.ID, overdue)
}
