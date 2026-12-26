package hub

import (
	"strconv"
	"time"

	"github.com/kravtandr/backup-hub/internal/model"
)

func grant(inv model.Inventory, p model.Plan) (model.Grant, bool) {
	for _, g := range inv.Grants {
		if g.OriginRepositoryID == p.OriginRepositoryID && g.RepositoryID == p.RepositoryID && g.SourceKind == p.SourceKind && g.Allows(p.Policy) == nil {
			return g, true
		}
	}
	return model.Grant{}, false
}

// A worker may supply a listing only for its own completed verification. Never
// let an invalid, interrupted or out-of-order list invalidate recovery points.
func (c *call) catalog(inv model.Inventory, page model.CatalogPage) string {
	var v model.Run
	var plan model.Plan
	drop := "drop/" + page.RunID
	if !model.RunID(page.RunID) || !c.tx.Get("runs", c.key(page.RunID), &v) || v.WorkerID != inv.WorkerID || v.Kind != "verify" || v.State != "succeeded" || v.StartedAt == nil || v.FinishedAt == nil || !c.tx.Get("plans", c.key(v.Policy), &plan) || !v.Matches(plan) || plan.WorkerID != v.WorkerID {
		return drop
	}
	g, ok := grant(inv, plan)
	if !ok || page.IDs == nil || page.Offset < 0 || page.Offset > model.MaxCatalog-len(page.IDs) || len(page.IDs) > model.CatalogBatch || !page.Last && len(page.IDs) != model.CatalogBatch {
		return drop
	}
	for _, id := range page.IDs {
		if !model.Digest(id) {
			return drop
		}
	}
	key := c.key(v.Policy)
	var prior model.CatalogResult
	if c.tx.Get("catalog", key, &prior) {
		if prior.RunID == v.ID {
			return page.Receipt()
		}
		if !v.StartedAt.After(prior.At) {
			return drop
		}
	}
	var next int
	c.tx.Get("catalog-next", v.Key(), &next)
	if page.Offset < next {
		return page.Receipt()
	}
	if page.Offset > next {
		return "reset/" + v.ID
	}
	part := func(i int) string { return v.Key() + "/" + strconv.Itoa(i) }
	if !page.Last {
		c.tx.Put("catalog-parts", part(next), page.IDs)
		c.tx.Put("catalog-next", v.Key(), next+len(page.IDs))
		return page.Receipt()
	}
	present := map[string]bool{}
	for i := 0; i < next; i += model.CatalogBatch {
		var ids []string
		if !c.tx.Get("catalog-parts", part(i), &ids) || len(ids) != model.CatalogBatch {
			c.tx.Delete("catalog-next", v.Key())
			return "reset/" + v.ID
		}
		for _, id := range ids {
			present[id] = true
		}
		c.tx.Delete("catalog-parts", part(i))
	}
	c.tx.Delete("catalog-next", v.Key())
	for _, id := range page.IDs {
		present[id] = true
	}
	result := model.CatalogResult{At: *v.StartedAt, RunID: v.ID, MinimumSnapshots: g.MinimumSnapshots, MinimumHistory: g.MinimumHistory}
	var latest model.Run
	var points []retentionPoint
	counted := map[string]bool{}
	for before := ""; ; {
		rows := c.recent("confirmed", v.Policy, before, 500)
		for _, b := range rows {
			// Compare times on the same worker, not its clock against the Hub's.
			if !b.Matches(plan) || b.WorkerID != v.WorkerID || b.FinishedAt == nil {
				continue
			}
			if !b.FinishedAt.After(*v.StartedAt) {
				absent := !present[b.SnapshotID]
				tested := b.TestedAt != nil
				if absent != b.Missing {
					b.Missing = absent
					b.TestedAt = nil
					c.tx.Put("runs", b.Key(), b)
				}
				if absent {
					result.Missing++
				}
				if b.Trusted() && !counted[b.SnapshotID] {
					counted[b.SnapshotID] = true
					result.Matched++
					if plan.Retention != nil {
						points = append(points, retentionPoint{b.ID, b.Point(), tested})
					}
					if at := b.Point(); result.Oldest == nil || at.Before(*result.Oldest) {
						result.Oldest = &at
					}
				}
			}
			if b.Trusted() && (latest.ID == "" || newerSuccess(b, latest)) {
				latest = b
			}
		}
		if len(rows) < 500 {
			break
		}
		before = timelineKey(rows[len(rows)-1])
	}
	if latest.ID != "" {
		c.tx.Put("success", key+"/backup", latest)
	} else {
		c.tx.Delete("success", key+"/backup")
	}
	result.Insufficient = shortfall(result)
	c.assessRetention(plan, points, &result)
	c.tx.Put("catalog", key, result)
	c.incident("catalog", v.Policy, "SNAPSHOT_MISSING", v.ID, result.Missing > 0)
	c.incident("retention", v.Policy, "RETENTION_SHORTFALL", v.ID, result.Insufficient)
	if result.Missing > 0 || latest.ID != "" {
		c.incident("stale", v.Policy, "RECOVERY_POINT_TOO_OLD", "", !latest.Fresh(c.now, plan))
	}
	return page.Receipt()
}

func (c *call) checkVerification(p model.Plan, inv model.Inventory) {
	g, _ := grant(inv, p)
	due := false
	if period := model.Period(g.VerifyInterval); period > 0 {
		at := p.CreatedAt
		var result model.CatalogResult
		if c.tx.Get("catalog", c.key(p.Name), &result) {
			at = result.At
		}
		due = c.now.Sub(at) > period+time.Hour
	}
	c.incident("integrity", p.Name, "VERIFY_OVERDUE", "", due)
}
