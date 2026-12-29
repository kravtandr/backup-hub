package hub

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

func readSummary(t *testing.T, h *Hub, project string) ProjectSummary {
	t.Helper()
	var row ProjectSummary
	if err := h.DB.Within(func(tx *store.Tx) error {
		c := call{tx: tx, h: h, actor: config.Actor{Project: project}, now: h.now()}
		value, err := c.summary()
		if err != nil {
			return err
		}
		rows := value.([]ProjectSummary)
		if len(rows) != 1 || rows[0].Project != project {
			t.Fatal(rows)
		}
		row = rows[0]
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return row
}

func TestStorageSummaryLocalBindingAndAge(t *testing.T) {
	h, now, plans := queueHarness(t, 2)
	if err := h.DB.Within(func(tx *store.Tx) error {
		c := call{tx: tx, h: h, actor: config.Actor{Project: "shop"}, now: *now}
		var inv model.Inventory
		tx.Get("inventory", "shop/worker", &inv)
		inv.Grants = append(inv.Grants, model.Grant{RepositoryID: config.Hash([]byte("spare")), RepositoryRef: "spare", Backend: "local", RestoreOnly: true})
		tx.Put("inventory", "shop/worker", inv)
		c.observe(inv, &model.Observation{Spaces: []model.Space{{Kind: "state", Total: 900}, {Kind: "staging", Total: 300}, {Kind: "repository", Ref: "repo", Total: 100}}}, &model.SyncResponse{})
		for i, p := range plans {
			r := model.NewRun(p, "backup", "schedule", *now)
			r.SnapshotID = config.Hash([]byte(r.ID))
			r.Files = 1
			r.Bytes = 400
			r.DataAt = now
			r.Finish("succeeded", "", *now)
			if i == 1 {
				r.Missing = true
			}
			tx.Put("success", c.key(p.Name+"/backup"), r)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	row := readSummary(t, h, "shop")
	if row.Workers != 1 || row.Offline != 0 || len(row.Storage) != 1 || row.Fresh != 1 {
		t.Fatal(row)
	}
	s := row.Storage[0]
	u := s.Usage
	if !s.Online || s.Backend != "local" || s.Policies != 2 || s.Fresh != 1 || s.Latest == nil || !s.Latest.Equal(*now) || u == nil || u.Stale || u.Used != 100 || u.Total != 100 || u.Available == nil || *u.Available != 0 {
		t.Fatal(s, u)
	}
	*now = now.Add(3 * time.Minute)
	s = readSummary(t, h, "shop").Storage[0]
	if s.Online || !s.Usage.Stale {
		t.Fatal("offline measurement presented as live")
	}
	if err := h.DB.Within(func(tx *store.Tx) error {
		var inv model.Inventory
		tx.Get("inventory", "shop/worker", &inv)
		inv.LastSeen = *now
		for i := range inv.Grants {
			inv.Grants[i].RepositoryID = config.Hash([]byte("new"))
		}
		tx.Put("inventory", "shop/worker", inv)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	row = readSummary(t, h, "shop")
	if len(row.Storage) != 2 || row.Storage[0].Usage != nil || row.Storage[1].Usage != nil || row.Storage[1].Backend != "unknown" || row.Storage[1].Policies != 2 {
		t.Fatal("inherited an old alias", row)
	}
}

func TestStorageSummaryScopedPools(t *testing.T) {
	h, now, plans := queueHarness(t, 2)
	second := config.Hash([]byte("second"))
	if err := h.DB.Within(func(tx *store.Tx) error {
		var inv model.Inventory
		tx.Get("inventory", "shop/worker", &inv)
		for i := range inv.Grants {
			inv.Grants[i].Backend = "s3"
		}
		inv.Grants[1].RepositoryID = second
		inv.Grants[1].RepositoryRef = "other"
		tx.Put("inventory", "shop/worker", inv)
		p := plans[1]
		p.RepositoryID = second
		p.RepositoryRef = "other"
		tx.Put("plans", "shop/"+p.Name, p)
		tx.Put("observation", "shop/worker", model.Observation{Spaces: []model.Space{{Kind: "repository", Ref: "repo", At: *now, Total: 9999}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ungrouped := readSummary(t, h, "shop").Storage
	if len(ungrouped) != 2 || ungrouped[0].Usage != nil || ungrouped[1].Usage != nil {
		t.Fatal("S3 used local disk", ungrouped)
	}
	path := filepath.Join(t.TempDir(), "private-source")
	h.Config.StoragePools = []config.StoragePool{{Project: "shop", WorkerID: "worker", Name: "cloud", RepositoryIDs: []string{plans[0].RepositoryID, second}, UsageFile: path}}
	sample := func(fields string) {
		t.Helper()
		raw := fmt.Sprintf(`{"project":"shop","workerId":"worker","name":"cloud","at":%q,%s}`, now.Format(time.RFC3339Nano), fields)
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if err := h.Inspect(); err != nil {
			t.Fatal(err)
		}
	}
	sample(`"kind":"quota","usedBytes":87,"totalBytes":100`)
	row := readSummary(t, h, "shop")
	b, _ := json.Marshal(row)
	if strings.Contains(string(b), path) || strings.Contains(string(b), second) || len(row.Storage) != 1 {
		t.Fatal(string(b))
	}
	s := row.Storage[0]
	if s.Pool != "cloud" || s.Policies != 2 || len(s.Refs) != 2 || s.Usage == nil || *s.Usage.Available != 13 || s.Usage.Stale {
		t.Fatal(s)
	}
	if len(readSummary(t, h, "private").Storage) != 0 {
		t.Fatal("cross-project leak")
	}
	*now = now.Add(16 * time.Minute)
	if !readSummary(t, h, "shop").Storage[0].Usage.Stale {
		t.Fatal("stale reading")
	}
	sample(`"kind":"quota","usedBytes":101,"totalBytes":100`)
	if u := readSummary(t, h, "shop").Storage[0].Usage; *u.Available != 0 {
		t.Fatal("underflow", u)
	}
	sample(`"kind":"current-objects","usedBytes":0`)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if u := readSummary(t, h, "shop").Storage[0].Usage; u == nil || u.Available != nil || u.Total != 0 || u.Used != 0 {
		t.Fatal("unknown quota treated as a full disk or API reread file", u)
	}
	if err := h.Inspect(); err != nil {
		t.Fatal(err)
	}
	if readSummary(t, h, "shop").Storage[0].Usage != nil {
		t.Fatal("missing file did not clear measurement")
	}
}
