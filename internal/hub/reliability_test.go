package hub

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

func TestCatalogAtomicScopeAndRepair(t *testing.T) {
	h, now, plans := queueHarness(t, 1)
	p := plans[0]
	if err := h.DB.Within(func(tx *store.Tx) error {
		c := call{tx: tx, h: h, now: *now, actor: config.Actor{Project: p.Project, ID: p.WorkerID}}
		var inv model.Inventory
		tx.Get("inventory", c.key(p.WorkerID), &inv)
		inv.Grants[0].MinimumSnapshots = 2
		inv.Grants[0].MinimumHistory = "P1D"
		backup := func(when time.Time) model.Run {
			r := model.NewRun(p, "backup", "schedule", when)
			r.StartedAt = &when
			r.DataAt = &when
			r.Files = 1
			r.SnapshotID = config.Hash([]byte(r.ID))
			r.Finish("succeeded", "", when)
			if err := c.report(r); err != nil {
				t.Fatal(err)
			}
			return r
		}
		verify := func(at time.Time) model.Run {
			v := model.NewRun(p, "verify", "schedule", at)
			v.StartedAt = &at
			v.Finish("succeeded", "", at)
			if err := c.report(v); err != nil {
				t.Fatal(err)
			}
			return v
		}
		a := backup(now.Add(-2 * day))
		b := backup(now.Add(-time.Hour))
		v := verify(*now)
		page := model.CatalogPage{RunID: v.ID, IDs: []string{a.SnapshotID}}
		for i := 1; i < model.CatalogBatch; i++ {
			page.IDs = append(page.IDs, config.Hash([]byte(fmt.Sprint(i))))
		}
		last := model.CatalogPage{RunID: v.ID, Offset: model.CatalogBatch, Last: true, IDs: []string{}}
		if c.catalog(inv, model.CatalogPage{RunID: v.ID, Last: true}) != "drop/"+v.ID {
			t.Fatal("missing array must not be treated as an empty repository")
		}
		if c.catalog(inv, last) != "reset/"+v.ID {
			t.Fatal("accepted gap")
		}
		if c.catalog(model.Inventory{WorkerID: "spare"}, page) != "drop/"+v.ID {
			t.Fatal("foreign catalog accepted")
		}
		if c.catalog(inv, page) != page.Receipt() || c.catalog(inv, page) != page.Receipt() {
			t.Fatal("duplicate receipt")
		}
		check := func(want string, missing bool) {
			t.Helper()
			var got, point model.Run
			if !tx.Get("success", c.key(p.Name+"/backup"), &got) || got.ID != want || !tx.Get("runs", b.Key(), &point) || point.Missing != missing {
				t.Fatal("point mismatch", got.ID, point.Missing)
			}
		}
		check(b.ID, false)
		if c.catalog(inv, last) != last.Receipt() || c.catalog(inv, last) != last.Receipt() {
			t.Fatal("lost final ack")
		}
		check(a.ID, true)
		result := c.policyHealth(p).Catalog
		if result == nil || result.Matched != 1 || result.Missing != 1 || !result.Insufficient || len(c.openIncidents()) != 2 {
			t.Fatal(result, c.openIncidents())
		}
		c.now = c.now.Add(time.Minute)
		verified := verify(c.now)
		later := backup(c.now.Add(time.Second))
		c.catalog(inv, model.CatalogPage{RunID: verified.ID, Last: true, IDs: []string{b.SnapshotID, a.SnapshotID}})
		check(later.ID, false)
		if len(c.openIncidents()) != 0 || c.policyHealth(p).Catalog.Matched != 2 {
			t.Fatal(c.openIncidents())
		}
		if c.catalog(inv, last) != "drop/"+v.ID {
			t.Fatal("stale catalog")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
func TestWarningsProgressAndExpiry(t *testing.T) {
	h, clock, plans := queueHarness(t, 1)
	p := plans[0]
	if err := h.DB.Within(func(tx *store.Tx) error {
		c := call{tx: tx, h: h, now: *clock, actor: config.Actor{Project: p.Project, ID: p.WorkerID}}
		c.capacity("disk", model.Space{Total: 100, Available: 60})
		c.now = c.now.Add(day)
		m := c.capacity("disk", model.Space{Total: 100, Available: 8})
		if m.DaysLeft == nil || *m.DaysLeft != 0 {
			t.Fatal(m)
		}
		c.now = c.now.Add(5 * time.Minute)
		c.capacity("disk", m)
		c.expiration("node", c.now.Add(day))
		r := model.NewRun(p, "backup", "schedule", c.now)
		start := c.now
		r.StartedAt = &start
		r.State = "running"
		c.saveRun(r)
		c.observe(model.Inventory{WorkerID: p.WorkerID}, &model.Observation{Pending: 130, TimeoutSeconds: 300, Progress: &model.Progress{RunID: r.ID, Percent: 64}}, &model.SyncResponse{})
		if got := c.withEvidence(r); got.Progress == nil || got.Progress.Percent != 64 {
			t.Fatal(got.Progress)
		}
		c.now = c.now.Add(time.Hour)
		c.running(r)
		if len(c.openIncidents()) != 5 {
			t.Fatal(c.openIncidents())
		}
		c.capacity("disk", model.Space{Total: 100, Available: 80})
		c.expiration("node", c.now.Add(90*day))
		c.observe(model.Inventory{WorkerID: p.WorkerID}, &model.Observation{}, &model.SyncResponse{})
		r.Finish("failed", "STORAGE_FULL", c.now)
		c.saveRun(r)
		if len(c.openIncidents()) != 0 || c.withEvidence(r).Progress != nil {
			t.Fatal(c.openIncidents())
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
func TestScopedMetricsDirectoryAndReadiness(t *testing.T) {
	h, _, _ := queueHarness(t, 1)
	token := strings.Repeat("m", 64)
	h.Config.Actors = []config.Actor{{ID: "viewer", Role: "viewer", Project: "shop", Projects: []string{"studio"}, TokenHash: config.Hash([]byte(token))}}
	h.Config.Workers = append(h.Config.Workers, config.Registration{Project: "private", ID: "other"})
	mux := h.Handler(nil)
	fetch := func(path, project string, status int) string {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		if project != "" {
			req.Header.Set("X-Backup-Project", project)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatal(path, res.Code, res.Body.String())
		}
		return res.Body.String()
	}
	fetch("/readyz", "", 200)
	fetch("/metrics", "", 400)
	fetch("/metrics", "private", 403)
	fetch("/v1/reliability", "private", 403)
	metrics := fetch("/metrics", "shop", 200)
	if !strings.Contains(metrics, `backup_hub_point_fresh{project="shop",policy="job000"} 0`) || strings.Contains(metrics, "private") || strings.Contains(metrics, "point_age_seconds") || strings.Contains(metrics, "studio") {
		t.Fatal(metrics)
	}
	summary := fetch("/v1/summary", "", 200)
	if !strings.Contains(summary, "shop") || !strings.Contains(summary, "studio") || strings.Contains(summary, "private") {
		t.Fatal(summary)
	}
	if err := h.DB.Close(); err != nil {
		t.Fatal(err)
	}
	fetch("/readyz", "", 503)
}

func TestJournalQueryRetriedAfterLostReply(t *testing.T) {
	h, now, plans := queueHarness(t, 1)
	p := plans[0]
	if err := h.DB.Within(func(tx *store.Tx) error {
		c := call{tx: tx, h: h, now: *now, actor: config.Actor{Project: p.Project, ID: p.WorkerID}}
		r := model.NewRun(p, "verify", "manual", *now)
		r.Finish("unknown", "DELIVERY_UNCERTAIN", *now)
		c.saveRun(r)
		expect := func(n int) {
			t.Helper()
			var msg model.SyncResponse
			c.observe(model.Inventory{WorkerID: p.WorkerID}, &model.Observation{}, &msg)
			if len(msg.JournalQueries) != n {
				t.Fatal(msg)
			}
		}
		expect(1)
		expect(1)
		r.StartedAt = now
		r.Finish("succeeded", "", *now)
		if err := c.report(r); err != nil {
			return err
		}
		expect(0)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestStandbyRequiresDisposableTargetAndIsolatedOutcome(t *testing.T) {
	h, now, plans := queueHarness(t, 1)
	p := plans[0]
	reg := config.Registration{ID: "spare", Project: p.Project}
	h.Config.Workers = append(h.Config.Workers, reg)
	s := config.StandbyCheck{Project: p.Project, Policy: p.Name, WorkerID: reg.ID, TargetRef: "sandbox", Interval: "P1D"}
	h.Config.StandbyChecks = []config.StandbyCheck{s}
	if err := h.DB.Within(func(tx *store.Tx) error {
		c := call{tx: tx, h: h, now: *now, actor: config.Actor{Project: p.Project, ID: p.WorkerID}}
		var inv model.Inventory
		tx.Get("inventory", c.key(p.WorkerID), &inv)
		inv.WorkerID = reg.ID
		g := &inv.Grants[0]
		g.RestoreOnly = true
		g.Targets = []model.Target{{Ref: s.TargetRef, Purpose: "recovery"}}
		tx.Put("inventory", c.key(reg.ID), inv)
		tx.Put("observation", c.key(reg.ID), model.Observation{TimeoutSeconds: 600})
		if c.standbyAllowed(p, s) {
			t.Fatal("retained destination authorized")
		}
		g.Targets[0].Purpose = "test"
		tx.Put("inventory", c.key(reg.ID), inv)
		a := model.NewRun(p, "backup", "schedule", *now)
		a.DataAt = now
		a.StartedAt = now
		a.SnapshotID = config.Hash([]byte(a.ID))
		a.Files = 3
		a.Finish("succeeded", "", *now)
		if err := c.report(a); err != nil {
			return err
		}
		c.standbyCheck(s)
		c.standbyCheck(s)
		if tx.Count("commands", c.key(reg.ID+"/")) != 1 || len(c.openIncidents()) != 0 {
			t.Fatal("duplicate or premature alert", c.openIncidents())
		}
		b := model.NewRun(p, "test", "schedule", *now)
		b.StartedAt = now
		b.Finish("failed", "RESTORE_CHECK_FAILED", *now)
		if err := c.report(b); err != nil {
			return err
		}
		jobs := c.commands(reg.ID)
		if len(jobs) != 1 {
			t.Fatal(jobs)
		}
		job := jobs[0]
		c.actor.ID = reg.ID
		c.now = c.now.Add(time.Minute)
		job.StartedAt = now
		job.Finish("succeeded", "", c.now)
		if err := c.report(job); err != nil {
			return err
		}
		c.standbyCheck(s)
		if issues := c.openIncidents(); len(issues) != 1 || issues[0].RunID != b.ID {
			t.Fatal("primary failure hidden by standby", issues)
		}
		c.now = c.now.Add(24 * time.Hour)
		inv.LastSeen = c.now
		tx.Put("inventory", c.key(reg.ID), inv)
		c.standbyCheck(s)
		h.Config.StandbyChecks = nil
		if got := c.commands(reg.ID); len(got) > 0 {
			t.Fatal("delivered after opt-out", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
