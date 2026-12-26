package hub

import (
	"slices"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/model"
)

func TestGFSSelection(t *testing.T) {
	point := func(id, stamp string) retentionPoint {
		at, err := time.Parse(time.RFC3339, stamp)
		if err != nil {
			t.Fatal(err)
		}
		return retentionPoint{id, at, false}
	}
	// December 30 and January 1 belong to the same ISO week, but different
	// calendar years. The last two entries have the same timestamp in UTC.
	points := []retentionPoint{
		point("a", "2024-12-29T23:59:59Z"), point("b", "2024-12-30T00:00:00Z"), point("c", "2024-12-31T23:00:00Z"),
		point("d", "2025-01-01T01:00:00+01:00"), point("e", "2025-01-01T00:00:00Z"),
	}
	target := model.Retention{Last: 1, Daily: 2, Weekly: 2, Monthly: 2, Yearly: 2}
	got := map[string][]string{}
	record := func(id string, d model.RetentionDecision) { got[id] = d.Reasons }
	out := selectRetention(points, target, model.CatalogResult{}, record)
	if out.Kept != 3 || out.Outside != 2 || out.Covered != target || !slices.Equal(got["e"], []string{"last", "daily", "weekly", "monthly", "yearly"}) || !slices.Equal(got["a"], []string{"weekly"}) || !slices.Equal(got["c"], []string{"daily", "monthly", "yearly"}) {
		t.Fatal(out, got)
	}
	target = model.Retention{Last: 1}
	points[len(points)-1].tested = true
	out = selectRetention(points, target, model.CatalogResult{At: points[0].at, MinimumHistory: "PT30M", MinimumSnapshots: 2}, record)
	if out.Kept != 4 || out.Outside != 1 || !slices.Equal(got["a"], []string{"tested"}) || !slices.Equal(got["c"], []string{"minimumHistory"}) || !slices.Equal(got["d"], []string{"minimumSnapshots", "minimumHistory"}) {
		t.Fatal(out, got)
	}
	out = selectRetention(points[:2], model.Retention{Daily: 2}, model.CatalogResult{}, record)
	if out.Covered.Daily != 1 || out.Kept != 1 {
		t.Fatal(out)
	}
}
