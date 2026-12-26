package hub

import (
	"slices"
	"time"

	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

func testKey(r model.Run) string {
	return r.Project + "/" + r.Policy + "/" + r.RepositoryID + "/" + r.SnapshotID
}
func (c *call) indexTest(r model.Run) {
	if r.Kind != "test" || r.State != "succeeded" || r.FinishedAt == nil || !model.Digest(r.SnapshotID) {
		return
	}
	var prev time.Time
	if !c.tx.Get("tested", testKey(r), &prev) || r.FinishedAt.After(prev) {
		c.tx.Put("tested", testKey(r), r.FinishedAt)
	}
}
func (c *call) withEvidence(r model.Run) model.Run {
	if r.State == "running" {
		c.tx.Get("progress", r.Key(), &r.Progress)
	}
	if r.Full() {
		c.tx.Get("tested", testKey(r), &r.TestedAt)
	}
	return r
}

func incidentKey(v model.Incident) string {
	return v.Project + "/" + v.Opened.UTC().Format("20060102T150405.000000000Z") + "/" + v.ID
}

// Seed derived indexes once for pre-upgrade databases. Read by
// primary key in bounded chunks; a transaction rollback also rolls back the
// marker. Subsequent polls read only open IDs or a single page.
func (c *call) ensureHistory() {
	var done bool
	if c.tx.Get("history-v1", c.actor.Project, &done) && done && c.tx.Get("active-v1", c.actor.Project, &done) && done {
		return
	}
	for before := ""; ; {
		page := store.PageUntil[model.Run](c.tx, "runs", c.key(""), before, true, 500)
		for _, r := range page {
			c.indexTest(r)
			if r.State == "running" {
				c.tx.Put("active-runs", r.Key(), r)
			}
		}
		if len(page) < 500 {
			break
		}
		before = c.key(page[len(page)-1].ID)
	}
	for before := ""; ; {
		page := store.PageUntil[model.Incident](c.tx, "incidents", c.key(""), before, true, 500)
		for _, item := range page {
			c.tx.Put("incident-time", incidentKey(item), item.ID)
		}
		if len(page) < 500 {
			break
		}
		before = c.key(page[len(page)-1].ID)
	}
	c.tx.Put("active-v1", c.actor.Project, true)
	c.tx.Put("history-v1", c.actor.Project, true)
}
func (c *call) readIncidents(ids []string) []model.Incident {
	out := make([]model.Incident, 0, len(ids))
	for _, id := range ids {
		var item model.Incident
		if c.tx.Get("incidents", c.key(id), &item) {
			out = append(out, item)
		}
	}
	return out
}
func (c *call) openIncidents() []model.Incident {
	active := c.readIncidents(store.List[string](c.tx, "open", c.key("")))
	slices.SortFunc(active, func(a, b model.Incident) int { return b.Opened.Compare(a.Opened) })
	return active
}
func (c *call) incidents() (any, error) {
	c.ensureHistory()
	before := ""
	if id := c.req.URL.Query().Get("before"); id != "" {
		var item model.Incident
		if !model.Name(id) || !c.tx.Get("incidents", c.key(id), &item) {
			return nil, missing
		}
		before = incidentKey(item)
	}
	ids := store.PageUntil[string](c.tx, "incident-time", c.key(""), before, true, 500)
	return c.readIncidents(ids), nil
}
