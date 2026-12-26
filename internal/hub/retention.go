package hub

import (
	"slices"
	"strings"
	"time"

	"github.com/kravtandr/backup-hub/internal/model"
)

// Evaluate only a complete, scoped inventory. Use data time, never transfer
// time or the time a disconnected worker managed to send its receipt.
type retentionPoint struct {
	id     string
	at     time.Time
	tested bool
}

type calendar struct {
	year, month, day, weekYear, week int
}

func bucket(t time.Time) calendar {
	u := t.UTC()
	y, w := u.ISOWeek()
	return calendar{u.Year(), int(u.Month()), u.Day(), y, w}
}

// Each tier takes the most recent point in each of N non-empty periods.
// The same point can satisfy several tiers, but is only counted once.
func selectRetention(points []retentionPoint, target model.Retention, result model.CatalogResult, record func(string, model.RetentionDecision)) model.RetentionResult {
	slices.SortFunc(points, func(a, b retentionPoint) int {
		if n := b.at.Compare(a.at); n != 0 {
			return n
		}
		return strings.Compare(b.id, a.id)
	})
	out := model.RetentionResult{Target: target}
	var prev calendar
	boundary := result.At.Add(-model.Period(result.MinimumHistory))
	window, proof := result.MinimumHistory != "", true
	for i, p := range points {
		reasons := []string{}
		take := func(name string, count *int, limit int, changed bool) {
			if *count < limit && (i == 0 || changed) {
				reasons = append(reasons, name)
				*count++
			}
		}
		b := bucket(p.at)
		month := b.year != prev.year || b.month != prev.month
		take("last", &out.Covered.Last, target.Last, true)
		take("daily", &out.Covered.Daily, target.Daily, month || b.day != prev.day)
		take("weekly", &out.Covered.Weekly, target.Weekly, b.weekYear != prev.weekYear || b.week != prev.week)
		take("monthly", &out.Covered.Monthly, target.Monthly, month)
		take("yearly", &out.Covered.Yearly, target.Yearly, b.year != prev.year)
		prev = b
		if i < result.MinimumSnapshots {
			reasons = append(reasons, "minimumSnapshots")
		}
		if window {
			// Preserve the entire window, including one point at or before its edge.
			reasons = append(reasons, "minimumHistory")
			window = p.at.After(boundary)
		}
		if proof && p.tested {
			reasons = append(reasons, "tested")
			proof = false
		}
		if len(reasons) > 0 {
			out.Kept++
		} else {
			out.Outside++
		}
		record(p.id, model.RetentionDecision{VerifyRunID: result.RunID, Reasons: reasons})
	}
	return out
}

func (c *call) assessRetention(p model.Plan, points []retentionPoint, result *model.CatalogResult) {
	if p.Retention == nil {
		return
	}
	summary := selectRetention(points, *p.Retention, *result, func(id string, v model.RetentionDecision) {
		c.tx.Put("retention", c.key(id), v)
	})
	result.Retention = &summary
	result.Insufficient = result.Insufficient || summary.Covered != summary.Target
}

func shortfall(v model.CatalogResult) bool {
	return v.Matched < v.MinimumSnapshots || v.MinimumHistory != "" && (v.Oldest == nil || v.At.Sub(*v.Oldest) < model.Period(v.MinimumHistory))
}
