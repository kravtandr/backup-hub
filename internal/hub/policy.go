package hub

import (
	"reflect"
	"slices"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

func (c *call) registered(id string) bool {
	for _, reg := range c.h.Config.Workers {
		if reg.Project == c.actor.Project && reg.ID == id {
			return true
		}
	}
	return false
}
func (c *call) inventories() []model.Inventory {
	list := store.List[model.Inventory](c.tx, "inventory", c.key(""))
	return slices.DeleteFunc(list, func(i model.Inventory) bool {
		return !c.registered(i.WorkerID)
	})
}
func (c *call) capabilities() (any, error) {
	actions := []string{"backup", "verify", "test", "restore"}
	if c.actor.Role == "viewer" {
		actions = []string{}
	}
	return map[string]any{"version": model.Version, "project": c.actor.Project, "actor": c.actor.ID, "role": c.actor.Role,
		"workers": c.inventories(), "actions": actions}, nil
}
func (c *call) status() (any, error) {
	c.ensureHistory()
	runs := c.recent("timeline", "", "", 100)
	policies := store.List[model.Plan](c.tx, "plans", c.key(""))
	summary := map[string]map[string]model.Run{}
	for _, plan := range policies {
		latest := map[string]model.Run{}
		for _, kind := range []string{"backup", "verify", "test", "restore"} {
			var v model.Run
			if c.tx.Get("success", c.key(plan.Name+"/"+kind), &v) {
				latest[kind] = c.withEvidence(v)
			}
		}
		summary[plan.Name] = latest
	}
	channel := map[string]any{"configured": false}
	if profile, ok := c.h.profile(c.actor.Project); ok {
		var last DeliveryStatus
		c.tx.Get("delivery", c.actor.Project, &last)
		channel = map[string]any{"configured": true, "id": profile.ID, "last": last}
	}
	return map[string]any{"now": c.now, "project": c.actor.Project, "actor": c.actor.ID, "role": c.actor.Role,
		"policies": policies, "runs": runs, "latest": summary, "workers": c.inventories(), "incidents": c.openIncidents(), "notifications": channel, "offlineAfterSeconds": c.h.Config.OfflineAfterSeconds}, nil
}

func (c *call) policy(apply bool) (any, error) {
	var p model.Policy
	if err := c.decode(&p); err != nil {
		return nil, err
	}
	if p.Project != c.actor.Project || apply && (c.req.PathValue("project") != p.Project || c.req.PathValue("name") != p.Name) {
		return nil, denied
	}
	plans := store.List[model.Plan](c.tx, "plans", c.key(""))
	change, err := c.prepare(p, plans, c.inventories())
	if err != nil {
		return nil, err
	}
	if err = validateReplica(change.Next, plans); err != nil {
		return nil, err
	}
	if !apply {
		return change, nil
	}
	rev, err := c.matchToken()
	if err != nil {
		return nil, err
	}
	if rev != change.PreviewToken {
		return nil, conflict("STALE_REVISION")
	}
	if change.Changed {
		c.savePolicy(change.Next)
	}
	return change.Next, nil
}

func (c *call) savePolicy(plan model.Plan) {
	// Never display a selection for a superseded calendar. Keep the last
	// inventory, including minimums and evidence of missing points.
	var catalog model.CatalogResult
	if c.tx.Get("catalog", c.key(plan.Name), &catalog) && catalog.Retention != nil && (plan.Retention == nil || *plan.Retention != catalog.Retention.Target) {
		catalog.Retention = nil
		catalog.Insufficient = shortfall(catalog)
		c.tx.Put("catalog", c.key(plan.Name), catalog)
		c.incident("retention", plan.Name, "RETENTION_SHORTFALL", catalog.RunID, catalog.Insufficient)
	}
	c.tx.Put("plans", c.key(plan.Name), plan)
	c.auditPolicy("policy.apply", plan.Name, "accepted", plan.Revision)
}

func (c *call) prepare(p model.Policy, plans []model.Plan, inventory []model.Inventory) (*model.PolicyPreview, error) {
	if p.Project != c.actor.Project {
		return nil, denied
	}
	if !model.Name(p.Name) {
		return nil, bad("INVALID_NAME")
	}
	var prev model.Plan
	exists := c.tx.Get("plans", c.key(p.Name), &prev)
	var host string
	var choice model.Grant
	for _, inv := range inventory {
		for _, g := range inv.Grants {
			if g.SourceRef == p.SourceRef && g.RepositoryRef == p.RepositoryRef && !g.RestoreOnly {
				if host != "" {
					return nil, conflict("AMBIGUOUS_SOURCE")
				}
				host = inv.WorkerID
				choice = g
			}
		}
	}
	if host == "" {
		return nil, denied
	}
	if e := choice.Allows(p); e != nil {
		return nil, bad(e.Error())
	}
	if exists && (prev.WorkerID != host || prev.SourceKind != choice.SourceKind || prev.SourceRef != p.SourceRef || prev.RepositoryRef != p.RepositoryRef || prev.RepositoryID != choice.RepositoryID || prev.RetentionRef != p.RetentionRef || prev.ReplicaOf != p.ReplicaOf || prev.OriginRepositoryID != choice.OriginRepositoryID) {
		return nil, conflict("IMMUTABLE_BINDING")
	}
	if exists && c.actor.Role != "owner" && (!p.Retention.Covers(prev.Retention) || model.Period(p.Interval) > model.Period(prev.Interval) || model.Period(p.MaxRecoveryPointAge) > model.Period(prev.MaxRecoveryPointAge) || prev.RestoreTest != nil && (p.RestoreTest == nil || model.Period(p.RestoreTest.Interval) > model.Period(prev.RestoreTest.Interval))) {
		return nil, denied
	}
	for _, other := range plans {
		if other.Name != p.Name && other.SourceRef == p.SourceRef && other.RepositoryRef == p.RepositoryRef {
			return nil, conflict("DUPLICATE_SOURCE")
		}
	}
	plan := prev
	var conflictAt int
	divergent := exists && c.tx.Get("conflict", c.key(p.Name), &conflictAt) && conflictAt >= prev.Revision
	if divergent && c.actor.Role != "owner" {
		return nil, conflict("PLAN_DIVERGED")
	}
	changed := !exists || divergent || !reflect.DeepEqual(prev.Policy, p)
	if changed {
		plan.Policy = p
		plan.SourceKind = choice.SourceKind
		plan.Revision = max(prev.Revision, conflictAt) + 1
		plan.AckRevision = 0
		plan.WorkerID = host
		plan.RepositoryID = choice.RepositoryID
		plan.OriginRepositoryID = choice.OriginRepositoryID
		plan.UpdatedAt = c.now
		if !exists {
			plan.CreatedAt = c.now
		}
	}
	var old *model.Plan
	if exists {
		old = &prev
	}
	return &model.PolicyPreview{PreviewToken: config.PlanDigest(plan), Changed: changed, Previous: old, Next: plan, ExpectedRevision: prev.Revision}, nil
}

func (c *call) recent(bucket, policy, before string, limit int) []model.Run {
	prefix := c.key("")
	if policy != "" {
		prefix += policy + "/"
		bucket += "-policy"
	}
	if before != "" {
		before = prefix + before
	}
	ids := store.PageUntil[string](c.tx, bucket, prefix, before, true, limit)
	out := make([]model.Run, 0, len(ids))
	for _, id := range ids {
		var r model.Run
		if c.tx.Get("runs", c.key(id), &r) {
			out = append(out, c.withEvidence(r))
		}
	}
	return out
}

func (c *call) runList(snapshots bool) (any, error) {
	c.ensureHistory()
	policy := c.req.URL.Query().Get("policy")
	if policy != "" && !model.Name(policy) {
		return nil, bad("INVALID_NAME")
	}
	bucket := "timeline"
	if snapshots {
		bucket = "confirmed"
	}
	before := ""
	if id := c.req.URL.Query().Get("before"); id != "" {
		var r model.Run
		if !model.RunID(id) || !c.tx.Get("runs", c.key(id), &r) || policy != "" && r.Policy != policy || snapshots && !r.Full() {
			return nil, missing
		}
		before = timelineKey(r)
	}
	page := c.recent(bucket, policy, before, 500)
	if snapshots {
		verified := map[string]string{}
		for i, b := range page {
			if !b.Trusted() {
				continue
			}
			id, seen := verified[b.Policy]
			if !seen {
				var catalog model.CatalogResult
				if c.tx.Get("catalog", c.key(b.Policy), &catalog) && catalog.Retention != nil {
					id = catalog.RunID
				}
				verified[b.Policy] = id
			}
			var d model.RetentionDecision
			if id != "" && c.tx.Get("retention", b.Key(), &d) && d.VerifyRunID == id {
				page[i].Retention = &d
			}
		}
	}
	return page, nil
}
func timelineKey(r model.Run) string {
	// A fixed-width fraction preserves chronology for entries in one second.
	return r.RequestedAt.UTC().Format("20060102T150405.000000000Z") + "/" + r.ID
}

func (c *call) saveRun(r model.Run) {
	c.tx.Put("runs", r.Key(), r)
	if r.State == "running" {
		c.tx.Put("active-runs", r.Key(), r)
	} else if r.Final() {
		c.tx.Delete("active-runs", r.Key())
		c.tx.Delete("progress", r.Key())
		c.tx.Delete("asked", r.Key())
		c.incident("running", r.ID, "", "", false)
	}
	if r.State == "unknown" && r.Code == "DELIVERY_UNCERTAIN" {
		c.tx.Put("receipts", c.key(r.WorkerID+"/"+r.ID), r.ID)
	} else if r.State != "queued" {
		c.tx.Delete("receipts", c.key(r.WorkerID+"/"+r.ID))
	}
	if r.State != "queued" {
		c.incident("pending", r.ID, "", "", false)
	}
	timestamp := timelineKey(r)
	c.tx.Put("timeline", c.key(timestamp), r.ID)
	c.tx.Put("timeline-policy", c.key(r.Policy+"/"+timestamp), r.ID)
	if r.Full() {
		c.tx.Put("confirmed", c.key(timestamp), r.ID)
		c.tx.Put("confirmed-policy", c.key(r.Policy+"/"+timestamp), r.ID)
		c.tx.Put("snapshots", c.key(r.Policy+"/"+r.SnapshotID), r.ID)
	}
	if r.Final() || r.State == "running" {
		c.tx.Delete("unissued", r.Key())
		c.tx.Delete("commands", c.key(r.WorkerID+"/"+r.ID))
	}
	if r.State == "queued" {
		c.tx.Put("unissued", r.Key(), true)
		c.tx.Put("commands", c.key(r.WorkerID+"/"+r.ID), r)
	}
}

func (c *call) launch() (any, error) {
	var body model.RunRequest
	if err := c.decode(&body); err != nil {
		return nil, err
	}
	if body.Kind != "backup" && body.Kind != "verify" {
		return nil, bad("INVALID_KIND")
	}
	key := c.req.Header.Get("Idempotency-Key")
	if !model.Name(key) {
		return nil, bad("IDEMPOTENCY_KEY_REQUIRED")
	}
	binding := c.key(c.actor.ID + "/" + key)
	var prevID string
	if c.tx.Get("requests", binding, &prevID) {
		var prev model.Run
		if !c.tx.Get("runs", c.key(prevID), &prev) || prev.Policy != body.Policy || prev.Kind != body.Kind {
			return nil, conflict("KEY_REUSED")
		}
		return prev, nil
	}
	var plan model.Plan
	if !c.tx.Get("plans", c.key(body.Policy), &plan) {
		return nil, missing
	}
	if !c.registered(plan.WorkerID) {
		return nil, conflict("WORKER_REMOVED")
	}
	if plan.Revision != plan.AckRevision {
		return nil, conflict("WAITING_FOR_WORKER")
	}
	r := model.NewRun(plan, body.Kind, "manual", c.now)
	if plan.ReplicaOf != "" && body.Kind == "backup" {
		var err error
		r, err = c.transfer(plan)
		if err != nil {
			return nil, err
		}
	}
	setStartDeadline(&r)
	if err := c.admit(r, ""); err != nil {
		return nil, err
	}
	c.tx.Put("requests", binding, r.ID)
	c.saveRun(r)
	c.auditPolicy("run."+r.Kind, r.Policy, r.ID, r.Revision)
	return r, nil
}

func (c *call) target(p model.Plan, worker, ref string) (model.Target, error) {
	for _, w := range c.inventories() {
		if w.WorkerID != worker {
			continue
		}
		for _, g := range w.Grants {
			if g.SourceKind != p.SourceKind || g.SourceRef != p.SourceRef || g.RepositoryRef != p.RepositoryRef || g.RepositoryID != p.RepositoryID {
				continue
			}
			for _, t := range g.Targets {
				if t.Ref == ref {
					return t, nil
				}
			}
		}
	}
	return model.Target{}, denied
}
func (c *call) previewRestore() (any, error) {
	var in model.RestoreRequest
	if err := c.decode(&in); err != nil {
		return nil, err
	}
	var p model.Plan
	var snap model.Run
	var id string
	if !model.Name(in.Policy) || !model.Digest(in.SnapshotID) || !c.tx.Get("plans", c.key(in.Policy), &p) ||
		!c.tx.Get("snapshots", c.key(in.Policy+"/"+in.SnapshotID), &id) || !c.tx.Get("runs", c.key(id), &snap) || !snap.Full() || snap.Missing || !snap.Matches(p) {
		return nil, missing
	}
	target, err := c.target(p, in.WorkerID, in.TargetRef)
	if err != nil {
		return nil, err
	}
	kind := "restore"
	if target.Purpose == "test" {
		kind = "test"
	}
	run := model.NewRun(p, kind, "manual", c.now)
	expires := c.now.Add(15 * time.Minute)
	run.ExpiresAt = &expires
	run.WorkerID = in.WorkerID
	run.SnapshotID = snap.SnapshotID
	run.DataAt = snap.DataAt
	run.Files = snap.Files
	run.Bytes = snap.Bytes
	run.TargetRef = in.TargetRef
	plan := model.RestorePreview{ID: model.ID("restore"), Actor: c.actor.ID, Run: run, Isolated: true, DataLossWindowSeconds: max(0, int64(c.now.Sub(snap.Point())/time.Second))}
	c.tx.Put("previews", c.key(plan.ID), plan)
	c.auditPolicy("restore.preview", p.Name, plan.ID, p.Revision)
	return plan, nil
}

func (c *call) restore() (any, error) {
	var decision model.RestoreDecision
	if len(c.body) > 0 {
		if err := c.decode(&decision); err != nil {
			return nil, err
		}
	}
	var plan model.RestorePreview
	if !c.tx.Get("previews", c.key(c.req.PathValue("id")), &plan) || plan.Actor != c.actor.ID {
		return nil, missing
	}
	if plan.Executed {
		var saved model.Run
		if !c.tx.Get("runs", plan.Run.Key(), &saved) {
			return nil, missing
		}
		return saved, nil
	}
	r := plan.Run
	if r.ExpiresAt == nil || !r.ExpiresAt.After(c.now) {
		return nil, conflict("EXPIRED")
	}
	var current model.Plan
	if !c.tx.Get("plans", c.key(r.Policy), &current) || current.Revision != r.Revision || !r.Matches(current) {
		return nil, conflict("STALE_REVISION")
	}
	var original string
	var point model.Run
	if !c.tx.Get("snapshots", c.key(r.Policy+"/"+r.SnapshotID), &original) || !c.tx.Get("runs", c.key(original), &point) || point.Missing {
		return nil, conflict("SNAPSHOT_MISSING")
	}
	dest, err := c.target(current, r.WorkerID, r.TargetRef)
	if err != nil || (r.Kind == "test") != (dest.Purpose == "test") {
		return nil, denied
	}
	r.RequestedAt = c.now
	if err := c.admit(r, decision.ReviewedRunID); err != nil {
		return nil, err
	}
	plan.Executed = true
	c.tx.Put("previews", c.key(plan.ID), plan)
	c.saveRun(r)
	c.auditPolicy("restore.execute", r.Policy, r.ID, r.Revision)
	if r.Kind == "restore" {
		c.alertRun(r)
	}
	return r, nil
}
