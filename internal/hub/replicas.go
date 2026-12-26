package hub

import "github.com/kravtandr/backup-hub/internal/model"

// Validate the final graph, not the order of the manifest. Bindings are
// immutable, so an existing primary cannot become a replica behind its peers.
func validateReplica(p model.Plan, plans []model.Plan) error {
	if p.ReplicaOf == "" {
		return nil
	}
	found := false
	for _, other := range plans {
		if other.Project != p.Project || other.Name == p.Name {
			continue
		}
		if other.Name == p.ReplicaOf {
			if other.ReplicaOf != "" || other.SourceRef != p.SourceRef || other.SourceKind != p.SourceKind || other.RepositoryID != p.OriginRepositoryID {
				return conflict("INVALID_REPLICA_SOURCE")
			}
			found = true
		} else if other.ReplicaOf != p.ReplicaOf {
			continue
		}
		if other.WorkerID == p.WorkerID || other.RepositoryID == p.RepositoryID {
			return conflict("REPLICA_NOT_INDEPENDENT")
		}
	}
	if !found {
		return conflict("INVALID_REPLICA_SOURCE")
	}
	return nil
}

// Both manual and scheduled transfers use exactly one trusted, pinned source.
// Preserve the original clock correction: the time of arrival isn't data time.
func (c *call) transfer(p model.Plan) (model.Run, error) {
	var src model.Run
	if !c.tx.Get("success", c.key(p.ReplicaOf+"/backup"), &src) || !src.Trusted() || src.RepositoryID != p.OriginRepositoryID || src.Policy != p.ReplicaOf || src.SourceRef != p.SourceRef || src.ReplicaOf != "" {
		return model.Run{}, conflict("NO_TRUSTED_SOURCE")
	}
	var prior model.Run
	if c.tx.Get("success", c.key(p.Name+"/backup"), &prior) && prior.Trusted() && (prior.Origin != nil && prior.Origin.RunID == src.ID || prior.Point().After(src.Point())) {
		return model.Run{}, conflict("REPLICA_CURRENT")
	}
	r := model.NewRun(p, "backup", "replica", c.now)
	r.Origin = &model.Origin{RepositoryID: src.RepositoryID, RunID: src.ID, SnapshotID: src.SnapshotID}
	r.DataAt, r.RecoveryPointAt, r.Files, r.Bytes = src.DataAt, src.RecoveryPointAt, src.Files, src.Bytes
	return r, nil
}

// On reconnect coalesce missed slots to the latest confirmed point. Never
// queue a second attempt while the prior delivery is still being reconciled.
func (c *call) scheduleTransfer(p model.Plan) {
	if p.ReplicaOf == "" || p.AckRevision != p.Revision {
		return
	}
	var id string
	var last model.Run
	if c.tx.Get("last-request", c.key(p.Name+"/backup"), &id) && c.tx.Get("runs", c.key(id), &last) {
		c.expire(&last)
		if !last.Final() || c.now.Sub(last.RequestedAt) < model.Period(p.Interval) {
			return
		}
	}
	r, err := c.transfer(p)
	if err != nil || c.admit(r, "") != nil {
		return
	}
	setStartDeadline(&r)
	c.saveRun(r)
	c.auditPolicy("replica.queued", p.Name, r.ID, p.Revision)
}

func (c *call) sourcePresent(r model.Run) bool {
	var src model.Run
	return r.Origin.Valid() && c.tx.Get("runs", c.key(r.Origin.RunID), &src) && src.Trusted() && src.Policy == r.ReplicaOf && src.SnapshotID == r.Origin.SnapshotID && src.RepositoryID == r.Origin.RepositoryID
}

func sameTransfer(r, saved model.Run) bool {
	return r.Origin.Valid() && saved.Origin.Valid() && *r.Origin == *saved.Origin && r.DataAt != nil && saved.DataAt != nil && r.DataAt.Equal(*saved.DataAt) && r.Files == saved.Files && r.Bytes == saved.Bytes && r.ReviewReason == "" && !r.MonitorFailed
}

// Count only receipts for the same exact point. A still-fresh older copy is
// not a replica of the newest one. Losing the primary does not erase evidence
// that the point is still present elsewhere.
func (c *call) copyCoverage(plans []model.Plan) map[string]*CopyCoverage {
	groups := map[string]*CopyCoverage{}
	for _, p := range plans {
		name := p.ReplicaOf
		if name == "" {
			name = p.Name
		}
		if groups[name] == nil {
			groups[name] = &CopyCoverage{}
		}
		g := groups[name]
		g.Target++
		var b model.Run
		if !c.tx.Get("success", c.key(p.Name+"/backup"), &b) || !b.Trusted() || !b.Matches(p) {
			continue
		}
		origin := b.ID
		if p.ReplicaOf != "" {
			if !b.Origin.Valid() || b.Origin.RepositoryID != p.OriginRepositoryID {
				continue
			}
			origin = b.Origin.RunID
		}
		at := b.Point()
		if g.At == nil || at.After(*g.At) || at.Equal(*g.At) && origin > g.OriginRunID {
			g.At, g.OriginRunID, g.Confirmed = &at, origin, 0
		}
		if g.OriginRunID == origin {
			g.Confirmed++
		}
	}
	return groups
}
