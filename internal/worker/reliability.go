package worker

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

type observedExecutor interface {
	ExecuteObserved(context.Context, model.Run, func(model.Run) string, func(model.Progress)) (model.Run, []string)
}

type sample struct{ Files, Bytes, Seconds uint64 }

func measure(r model.Run) sample {
	v := sample{Files: r.Files, Bytes: r.Bytes}
	if r.FinishedAt != nil && r.StartedAt != nil && r.FinishedAt.After(*r.StartedAt) {
		v.Seconds = uint64(r.FinishedAt.Sub(*r.StartedAt) / time.Second)
	}
	return v
}

type baseline []sample

func (b baseline) assess(r model.Run) string {
	if len(b) == 0 {
		return ""
	}
	median := func(get func(sample) uint64) float64 {
		values := make([]uint64, len(b))
		for i, v := range b {
			values[i] = get(v)
		}
		slices.Sort(values)
		return float64(values[len(values)/2])
	}
	for _, get := range []func(sample) uint64{func(s sample) uint64 { return s.Files }, func(s sample) uint64 { return s.Bytes }} {
		base := median(get)
		current := float64(get(measure(r)))
		if base > 0 && (current < base*0.5 || current > base*3) {
			return "BACKUP_SIZE_ANOMALY"
		}
	}
	duration := float64(measure(r).Seconds)
	if historical := median(func(s sample) uint64 { return s.Seconds }); len(b) >= 3 && historical > 0 && duration > max(300, 5*historical) {
		return "BACKUP_DURATION_ANOMALY"
	}
	return ""
}
func (w *Worker) baseline(tx *store.Tx, r model.Run) (string, baseline) {
	if r.Kind != "backup" {
		return "", nil
	}
	id := w.Config.Rule(r.SourceRef, r.RepositoryRef).BaselineID
	key := r.Project + "/" + r.Policy + "/" + r.RepositoryID + "/" + id
	var b baseline
	if !tx.Get("baseline", key, &b) && id == "" {
		var old model.Run
		if tx.Get("latest", r.Policy, &old) && old.Trusted() && old.RepositoryID == r.RepositoryID {
			b = append(b, measure(old))
		}
	}
	return key, b
}

func (w *Worker) observe() *model.Observation {
	now := w.now()
	o := &model.Observation{TimeoutSeconds: w.Config.TimeoutSeconds}
	o.Spaces = []model.Space{w.Disk.Read("state", "", filepath.Dir(w.Config.DB), now), w.Disk.Read("staging", "", os.TempDir(), now)}
	allowed := map[string]bool{}
	for _, r := range w.Config.Rules {
		allowed[r.RepositoryRef] = true
	}
	for _, repo := range w.Config.Repositories {
		if allowed[repo.Ref] && repo.Backend() == "local" {
			o.Spaces = append(o.Spaces, w.Disk.Read("repository", repo.Ref, repo.Location, now))
		}
	}
	return o
}

// Store short pages in the same transaction as the success receipt. Keep
// them until the last ack so a restored Hub can request page zero again.
type cursor struct {
	RunID         string
	Offset, Total int
}

func pageKey(id string, offset int) string { return id + "/" + strconv.Itoa(offset) }
func stage(tx *store.Tx, r model.Run, ids []string) {
	if ids == nil || r.Kind != "verify" || r.State != "succeeded" {
		return
	}
	selectDrillPoint(tx, r, ids)
	for i := 0; ; i += model.CatalogBatch {
		end := min(i+model.CatalogBatch, len(ids))
		tx.Put("catalog-pages", pageKey(r.ID, i), model.CatalogPage{RunID: r.ID, Offset: i, IDs: ids[i:end], Last: end == len(ids)})
		if end == len(ids) {
			break
		}
	}
	tx.Put("catalog-wait", r.ID, cursor{RunID: r.ID, Total: len(ids)})
}
func discardPages(tx *store.Tx, c cursor) {
	for i := 0; i < max(1, c.Total); i += model.CatalogBatch {
		tx.Delete("catalog-pages", pageKey(c.RunID, i))
	}
	tx.Delete("catalog-ready", c.RunID)
}
func catalogReceipt(tx *store.Tx, r model.Run, accepted bool) {
	var c cursor
	if !tx.Get("catalog-wait", r.ID, &c) {
		return
	}
	tx.Delete("catalog-wait", r.ID)
	if accepted {
		tx.Put("catalog-ready", r.ID, c)
	} else {
		discardPages(tx, c)
	}
}
func sendCatalog(tx *store.Tx) *model.CatalogPage {
	for _, c := range store.Page[cursor](tx, "catalog-ready", "", false, 1) {
		var p model.CatalogPage
		if tx.Get("catalog-pages", pageKey(c.RunID, c.Offset), &p) {
			return &p
		}
	}
	return nil
}
func ackCatalog(tx *store.Tx, p *model.CatalogPage, ack string) {
	var c cursor
	if p == nil || !tx.Get("catalog-ready", p.RunID, &c) || c.Offset != p.Offset {
		return
	}
	switch ack {
	case p.Receipt():
		if p.Last {
			discardPages(tx, c)
			return
		}
		c.Offset += len(p.IDs)
	case "reset/" + p.RunID:
		c.Offset = 0
	case "drop/" + p.RunID:
		discardPages(tx, c)
		return
	default:
		return
	}
	tx.Put("catalog-ready", p.RunID, c)
}

// A complete local listing is authoritative even when the Hub is offline.
// The journal is immutable evidence: replace only the derived drill candidate.
// Scan it only when the newest point disappeared or might have reappeared.
func selectDrillPoint(tx *store.Tx, verify model.Run, ids []string) {
	var latest model.Run
	var fallback bool
	tx.Get("verify-fallback", verify.Policy, &fallback)
	if !fallback && (!tx.Get("latest", verify.Policy, &latest) || slices.Contains(ids, latest.SnapshotID)) {
		return
	}
	present := make(map[string]bool, len(ids))
	for _, id := range ids {
		present[id] = true
	}
	var newest, eligible model.Run
	for after := ""; ; {
		batch := store.PageAfter[model.Run](tx, "journal", "", after, 500)
		for _, b := range batch {
			after = b.ID
			if !b.Trusted() || b.Policy != verify.Policy || b.Project != verify.Project || b.RepositoryID != verify.RepositoryID || b.SourceRef != verify.SourceRef || b.WorkerID != verify.WorkerID {
				continue
			}
			if newest.ID == "" || b.Point().After(newest.Point()) {
				newest = b
			}
			if present[b.SnapshotID] && (eligible.ID == "" || b.Point().After(eligible.Point())) {
				eligible = b
			}
		}
		if len(batch) < 500 {
			break
		}
	}
	if eligible.ID == "" {
		tx.Delete("latest", verify.Policy)
	} else {
		tx.Put("latest", verify.Policy, eligible)
	}
	tx.Put("verify-fallback", verify.Policy, newest.ID != eligible.ID)
}
