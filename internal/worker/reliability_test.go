package worker

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

func TestAnomalies(t *testing.T) {
	history := baseline{{100, 1000, 60}, {110, 1100, 60}, {92, 980, 61}}
	r := running()
	r.Files, r.Bytes = 100, 1000
	if history.assess(r) != "" {
		t.Fatal("normal backup")
	}
	for _, m := range []sample{{400, 1000, 60}, {30, 1000, 60}, {100, 3001, 60}, {100, 20, 60}} {
		r.Files, r.Bytes = m.Files, m.Bytes
		if history.assess(r) != "BACKUP_SIZE_ANOMALY" {
			t.Fatal(m)
		}
	}
	r.Files, r.Bytes = 100, 1000
	r.Finish("succeeded", "", r.StartedAt.Add(time.Hour))
	if history.assess(r) != "BACKUP_DURATION_ANOMALY" || history[:1].assess(r) != "" {
		t.Fatal("duration needs a history")
	}
}
func TestCatalogReceiptsSurviveRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.db")
	db := ledger(t, path)
	r := running()
	r.Kind = "verify"
	r.Finish("succeeded", "", time.Now().UTC())
	ids := []string{}
	for i := 0; i < model.CatalogBatch+1; i++ {
		ids = append(ids, config.Hash([]byte(fmt.Sprint(i))))
	}
	transaction(t, db, func(tx *store.Tx) {
		stage(tx, r, ids)
		if sendCatalog(tx) != nil {
			t.Fatal("unacknowledged report")
		}
		catalogReceipt(tx, r, true)
		p := sendCatalog(tx)
		if p == nil || p.Last || len(p.IDs) != model.CatalogBatch {
			t.Fatal("bad first page")
		}
		ackCatalog(tx, p, "unrelated")
		if sendCatalog(tx).Offset != 0 {
			t.Fatal("lost page")
		}
		ackCatalog(tx, p, p.Receipt())
	})
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = ledger(t, path)
	defer db.Close()
	transaction(t, db, func(tx *store.Tx) {
		last := sendCatalog(tx)
		if last == nil || !last.Last || last.Offset != model.CatalogBatch || len(last.IDs) != 1 {
			t.Fatal(last)
		}
		ackCatalog(tx, last, "reset/"+r.ID)
		first := sendCatalog(tx)
		if first == nil || first.Offset != 0 {
			t.Fatal("cannot restart after Hub rollback")
		}
		ackCatalog(tx, first, first.Receipt())
		ackCatalog(tx, last, last.Receipt())
		if sendCatalog(tx) != nil || tx.Count("catalog-pages", "") != 0 {
			t.Fatal("staged list not released")
		}
	})
}

func TestVerifySelectsMostRecentPresentTrustedDrillPoint(t *testing.T) {
	db := ledger(t, filepath.Join(t.TempDir(), "worker.db"))
	defer db.Close()
	transaction(t, db, func(tx *store.Tx) {
		now := time.Now().UTC()
		backup := func(offset time.Duration, reason string) model.Run {
			at := now.Add(offset)
			r := running()
			r.Files = 1
			r.StartedAt = &at
			r.DataAt = &at
			r.SnapshotID = config.Hash([]byte(r.ID))
			r.ReviewReason = reason
			r.Finish("succeeded", "", at)
			persist(tx, r)
			return r
		}
		a := backup(-time.Hour, "")
		b := backup(-time.Minute, "")
		odd := backup(-time.Second, "BACKUP_SIZE_ANOMALY")
		v := running()
		v.Kind = "verify"
		v.Finish("succeeded", "", now)
		expect := func(ids []string, want string) {
			t.Helper()
			selectDrillPoint(tx, v, ids)
			var r model.Run
			tx.Get("latest", v.Policy, &r)
			if r.ID != want {
				t.Fatal("unexpected point", r.ID, want)
			}
		}
		expect([]string{odd.SnapshotID, a.SnapshotID}, a.ID)
		expect([]string{}, "")
		expect([]string{a.SnapshotID, b.SnapshotID}, b.ID)
		if tx.Count("journal", "") != 3 {
			t.Fatal("evidence changed")
		}
	})
}
