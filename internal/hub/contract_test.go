package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

func TestUnambiguousProjectSelection(t *testing.T) {
	multi := config.Actor{ID: "owner", Project: "shop", Projects: []string{"studio"}, Role: "owner"}
	for _, test := range []struct {
		path string
		head []string
		want string
	}{
		{"/v1/status", nil, "PROJECT_REQUIRED"},
		{"/v1/status", []string{"shop"}, "shop"},
		{"/v1/status", []string{"studio"}, "studio"},
		{"/v1/status", []string{"shop", "studio"}, "INVALID_PROJECT"},
		{"/v1/status", []string{"shop,studio"}, "INVALID_PROJECT"},
		{"/v1/status?project=studio", []string{"shop"}, "INVALID_PROJECT"},
		{"/v1/status", []string{"other"}, "FORBIDDEN"},
	} {
		req := httptest.NewRequest("GET", test.path, nil)
		for _, v := range test.head {
			req.Header.Add("X-Backup-Project", v)
		}
		a, err := scope(multi, req, false)
		got := a.Project
		if err != nil {
			got = err.Error()
		}
		if got != test.want {
			t.Fatalf("scope %s: got %s, want %s", test.path, got, test.want)
		}
	}
}

func TestPublicContract(t *testing.T) {
	handler := (&Hub{}).Handler(nil)
	q := httptest.NewRecorder()
	handler.ServeHTTP(q, httptest.NewRequest("GET", "/openapi.json", nil))
	var contract struct {
		Version string `json:"openapi"`
		Paths   map[string]map[string]struct {
			ID string `json:"operationId"`
		} `json:"paths"`
		Components struct {
			Schemas map[string]struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.NewDecoder(q.Body).Decode(&contract); err != nil || contract.Version != "3.1.0" {
		t.Fatal("invalid OpenAPI", err)
	}
	parameter := regexp.MustCompile(`\{[^}]+\}`)
	ids := map[string]bool{}
	for route, operations := range contract.Paths {
		for verb, op := range operations {
			if op.ID == "" || ids[op.ID] {
				t.Fatal("missing or duplicate operation ID", op.ID)
			}
			ids[op.ID] = true
			r := httptest.NewRequest(strings.ToUpper(verb), parameter.ReplaceAllString(route, "test"), nil)
			resp := httptest.NewRecorder()
			handler.ServeHTTP(resp, r)
			if resp.Code != http.StatusUnauthorized {
				t.Fatalf("route %s %s returned %d anonymously", verb, route, resp.Code)
			}
		}
	}
	if len(ids) != 21 {
		t.Fatalf("unexpected operation count %d", len(ids))
	}
	var check func(reflect.Type, map[string]bool)
	check = func(typ reflect.Type, keys map[string]bool) {
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			if field.Anonymous {
				check(field.Type, keys)
				continue
			}
			key, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if !keys[key] {
				t.Errorf("missing OpenAPI property %s.%s", typ.Name(), key)
			}
			delete(keys, key)
		}
	}
	for name, value := range map[string]any{
		"Origin": model.Origin{}, "Retention": model.Retention{}, "RetentionDecision": model.RetentionDecision{}, "RetentionResult": model.RetentionResult{}, "CopyCoverage": CopyCoverage{},
		"Progress": model.Progress{}, "Observation": model.Observation{}, "Space": model.Space{}, "CatalogResult": model.CatalogResult{},
		"Reliability": Reliability{}, "PolicyHealth": PolicyHealth{}, "WorkerHealth": WorkerHealth{}, "ProjectSummary": ProjectSummary{}, "StorageStatus": StorageStatus{}, "StorageUsage": StorageUsage{}, "ExportStatus": ExportStatus{},
		"Projects": model.Projects{}, "ProjectManifest": model.ProjectManifest{}, "BackupSpec": model.BackupSpec{},
		"ProjectPreview": model.ProjectPreview{}, "Preview": model.PolicyPreview{}, "RestoreDecision": model.RestoreDecision{},
		"Policy": model.Policy{}, "Plan": model.Plan{}, "Target": model.Target{}, "Grant": model.Grant{},
		"Inventory": model.Inventory{}, "Run": model.Run{}, "RestorePreview": model.RestorePreview{}, "Incident": model.Incident{},
		"IncidentDetail": model.IncidentDetail{}, "Audit": model.Audit{}, "Error": model.APIError{},
	} {
		keys := map[string]bool{}
		for k := range contract.Components.Schemas[name].Properties {
			keys[k] = true
		}
		check(reflect.TypeOf(value), keys)
		if len(keys) > 0 {
			t.Errorf("stale fields in %s: %v", name, keys)
		}
	}
}

func TestUnusableSuccessIsNotARecoveryPoint(t *testing.T) {
	h, clock, _ := alertsHarness(t)
	err := h.DB.Within(func(tx *store.Tx) error {
		c := call{tx: tx, actor: config.Actor{ID: "west", Project: "shop"}, now: *clock, h: h}
		p := model.Plan{Policy: model.Policy{Project: "shop", BackupSpec: model.BackupSpec{Name: "orders", MaxRecoveryPointAge: "PT1H"}}, WorkerID: "west", Revision: 1}
		tx.Put("plans", c.key(p.Name), p)
		at := *clock
		future, zero := at.Add(time.Hour), time.Time{}
		for _, change := range []func(*model.Run){
			func(r *model.Run) { r.Files = 0 },
			func(r *model.Run) { r.DataAt = &zero },
			func(r *model.Run) { r.StartedAt = &future },
			func(r *model.Run) { r.FinishedAt = &zero },
			func(r *model.Run) { r.Code = "INCOMPLETE_SNAPSHOT" },
			func(r *model.Run) { r.Retryable = true },
		} {
			r := model.NewRun(p, "backup", "schedule", at)
			r.StartedAt, r.DataAt, r.Files = &at, &at, 1
			r.SnapshotID = config.Hash([]byte(r.ID))
			r.Finish("succeeded", "", at)
			change(&r)
			if err := c.report(r); err != bad("INVALID_REPORT") {
				t.Errorf("report was not rejected: %+v (%v)", r, err)
			}
		}
		if len(store.List[model.Run](tx, "success", "")) != 0 {
			t.Error("invalid report updated the recovery point")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotPagesPreserveHistoryAndProject(t *testing.T) {
	h, clock, _ := alertsHarness(t)
	err := h.DB.Within(func(tx *store.Tx) error {
		c := call{tx: tx, actor: config.Actor{Project: "shop"}, now: *clock, h: h}
		next := func(path string) []model.Run {
			t.Helper()
			c.req = httptest.NewRequest("GET", path, nil)
			list, err := c.runList(true)
			if err != nil {
				t.Fatal(err)
			}
			return list.([]model.Run)
		}
		plan := model.Plan{Policy: model.Policy{Project: "shop", BackupSpec: model.BackupSpec{Name: "orders"}}, Revision: 1}
		at := clock.Truncate(time.Second)
		for i := 0; i < 511; i++ {
			when := at.Add(time.Duration(i) * time.Microsecond)
			job := model.NewRun(plan, "backup", "manual", when)
			job.DataAt = &when
			job.Files = 1
			job.SnapshotID = config.Hash([]byte(job.ID))
			job.Finish("succeeded", "", when)
			if i == 510 {
				job.Finish("partial", "INCOMPLETE_SNAPSHOT", when)
			}
			c.saveRun(job)
		}
		a := next("/v1/snapshots")
		b := next("/v1/snapshots?policy=orders&before=" + a[len(a)-1].ID)
		if len(a) != 500 || len(b) != 10 || !b[9].RequestedAt.Equal(at) || !a[499].RequestedAt.After(b[0].RequestedAt) {
			t.Fatalf("bad page boundaries: %d / %d", len(a), len(b))
		}
		if len(next("/v1/snapshots?policy=another")) != 0 {
			t.Fatal("foreign policy")
		}
		c.actor.Project = "other"
		if len(next("/v1/snapshots")) != 0 {
			t.Fatal("foreign project")
		}
		c.req = httptest.NewRequest("GET", "/v1/snapshots?before="+a[0].ID, nil)
		if _, err := c.runList(true); err != missing {
			t.Fatal("foreign cursor", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
