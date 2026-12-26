package hub

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

func queueHarness(t *testing.T, n int) (*Hub, *time.Time, []model.Plan) {
	t.Helper()
	h, now, _ := alertsHarness(t)
	h.Config.Telegram = nil
	h.Config.Workers = []config.Registration{{ID: "worker", Project: "shop"}}
	h.Config.OfflineAfterSeconds = 120
	var plans []model.Plan
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("job%03d", i)
		p := model.Plan{Policy: model.Policy{APIVersion: model.Version, Project: "shop", BackupSpec: model.BackupSpec{Name: name, SourceRef: name, RepositoryRef: "repo", RetentionRef: "keep", Interval: "PT1H", MaxRecoveryPointAge: "P7D"}}, WorkerID: "worker", SourceKind: "files", RepositoryID: strings.Repeat("a", 64), Revision: 1, CreatedAt: *now, UpdatedAt: *now}
		plans = append(plans, p)
	}
	if err := h.DB.Within(func(tx *store.Tx) error {
		for _, p := range plans {
			tx.Put("plans", "shop/"+p.Name, p)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := syncQueue(t, h, plans); len(got) != 0 {
		t.Fatal("invalid setup")
	}
	return h, now, plans
}
func syncQueue(t *testing.T, h *Hub, ps []model.Plan) []model.Run {
	t.Helper()
	req := model.SyncRequest{SentAt: h.now(), Inventory: model.Inventory{WorkerID: "worker", Project: "shop"}, Acks: map[string]int{}, PlanDigests: map[string]string{}}
	for _, p := range ps {
		g := model.Grant{SourceKind: p.SourceKind, SourceRef: p.SourceRef, RepositoryRef: p.RepositoryRef, RepositoryID: p.RepositoryID, Backend: "local", Protection: "standard", MinInterval: "PT1M", MinTestInterval: "PT1M", RetentionRef: p.RetentionRef}
		if err := g.Allows(p.Policy); err != nil {
			t.Fatal(err)
		}
		req.Inventory.Grants = append(req.Inventory.Grants, g)
		req.Acks[p.Name] = p.Revision
		req.PlanDigests[p.Name] = config.PlanDigest(p)
	}
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var reply []model.Run
	if err := h.DB.Within(func(tx *store.Tx) error {
		c := call{h: h, tx: tx, now: h.now(), actor: config.Actor{ID: "worker", Role: "worker", Project: "shop"}, body: body}
		data, err := c.syncWorker()
		if err != nil {
			return err
		}
		reply = data.(model.SyncResponse).Commands
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return reply
}
func launchJob(h *Hub, p model.Plan, kind, key string) (model.Run, error) {
	var r model.Run
	err := h.DB.Within(func(tx *store.Tx) error {
		body, _ := json.Marshal(model.RunRequest{Policy: p.Name, Kind: kind})
		req := httptest.NewRequest("POST", "/", nil)
		req.Header.Set("Idempotency-Key", key)
		c := call{h: h, tx: tx, now: h.now(), actor: config.Actor{ID: "owner", Role: "owner", Project: "shop"}, req: req, body: body}
		v, e := c.launch()
		if e != nil {
			return e
		}
		r = v.(model.Run)
		return nil
	})
	return r, err
}
func TestCommandPages(t *testing.T) {
	for _, n := range []int{100, 101} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			h, now, plans := queueHarness(t, n)
			var last string
			var eligible model.Plan
			for _, p := range plans {
				r, err := launchJob(h, p, "backup", p.Name)
				if err != nil {
					t.Fatal(err)
				}
				if r.ID > last {
					last = r.ID
					eligible = p
				}
			}
			// The next worker inventory still authorizes only the final job in queue key order.
			for range 3 {
				*now = now.Add(10 * time.Second)
				commands := syncQueue(t, h, []model.Plan{eligible})
				if slices.ContainsFunc(commands, func(r model.Run) bool { return r.ID == last }) {
					return
				}
			}
			t.Errorf("%d blocked; no delivery of the one eligible command in 3 syncs", n-1)
		})
	}
}
func TestLostManualReply(t *testing.T) {
	for _, kind := range []string{"backup", "verify"} {
		t.Run(kind, func(t *testing.T) {
			h, now, plans := queueHarness(t, 1)
			p := plans[0]
			original, err := launchJob(h, p, kind, "first")
			if err != nil {
				t.Fatal(err)
			}
			// Commit the Hub response but lose it before the worker can journal it.
			if got := syncQueue(t, h, plans); len(got) != 1 || got[0].ID != original.ID {
				t.Fatal("missing initial delivery")
			}
			*now = now.Add(time.Minute)
			if err := h.DB.Within(func(tx *store.Tx) error {
				c := call{h: h, tx: tx, now: h.now(), actor: config.Actor{ID: "owner", Role: "owner", Project: "shop"}}
				updated := p.Policy
				updated.Interval = "PT2H"
				change, e := c.prepare(updated, plans, c.inventories())
				if e != nil {
					return e
				}
				plans[0] = change.Next
				c.savePolicy(change.Next)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if plans[0].Revision != 2 {
				t.Fatal("revision unchanged")
			}
			for range 2 {
				if got := syncQueue(t, h, plans); len(got) != 0 {
					t.Fatal("issued stale command")
				}
			}
			*now = now.Add(24 * time.Hour)
			if err := h.Inspect(); err != nil {
				t.Fatal(err)
			}
			syncQueue(t, h, plans)
			old, err := launchJob(h, plans[0], kind, "first")
			if err != nil {
				t.Fatal(err)
			}
			next, err := launchJob(h, plans[0], kind, "second")
			if err != nil || next.ID == original.ID || old.State != "unknown" || old.Code != "DELIVERY_UNCERTAIN" {
				t.Errorf("ack revision=2, after 24h: original=%s, new=%v", old.State, err)
			}
		})
	}
}
