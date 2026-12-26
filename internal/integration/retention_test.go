package integration_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/client"
	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/fixture"
	"github.com/kravtandr/backup-hub/internal/hub"
	"github.com/kravtandr/backup-hub/internal/model"
)

func (r *rig) coverage(expected, confirmed int, origin string) {
	r.t.Helper()
	var d hub.Reliability
	r.call("reliability", client.Args{}, &d)
	if len(d.Policies) != expected {
		r.t.Fatal(d.Policies)
	}
	for _, p := range d.Policies {
		if p.Name != "documents" {
			if p.ReplicaOf != "documents" || p.Copies != nil {
				r.t.Fatal(p)
			}
			continue
		}
		if v := p.Copies; v == nil || v.Target != expected || v.Confirmed != confirmed || v.OriginRunID != origin {
			r.t.Fatalf("unexpected copy coverage: %+v", v)
		}
	}
}

func manifestExample(t *testing.T, name string) model.ProjectManifest {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "examples", name+".json"))
	must(t, err)
	defer f.Close()
	var m model.ProjectManifest
	must(t, config.Decode(f, &m))
	return m
}

// Exercise the published manifests against real mTLS and local configuration
// validation. No external service or credential is needed for this test.
func TestRetentionExamples(t *testing.T) {
	for _, name := range []string{"s3-only", "gfs-three-workers"} {
		t.Run(name, func(t *testing.T) {
			r := setup(t)
			s3 := r.repo("s3")
			s3.Location = "s3:https://storage.example/bucket/studio"
			s3.SecretFiles = map[string]string{"AWS_ACCESS_KEY_ID": filepath.Join(r.root, "access"), "AWS_SECRET_ACCESS_KEY": filepath.Join(r.root, "secret")}
			r.w.Config.Rules[0].RetentionRef = "managed"
			m := manifestExample(t, name)
			if name == "s3-only" {
				r.w.Config.Repositories[0] = s3
				r.w.Config.Rules[0].RepositoryRef = s3.Ref
				must(t, r.w.Config.Validate())
				r.sync()
				r.applyManifest(m)
				b := r.backup()
				r.coverage(1, 1, b.ID)
				if b.Origin != nil || b.RepositoryRef != "s3" || *m.Policies[0].Retention != (model.Retention{Last: 1}) {
					t.Fatal(b)
				}
				return
			}
			repo := &r.w.Config.Repositories[0]
			repo.Location = "rest:https://vps.example/studio/vault/"
			repo.Protection = "append-only"
			repo.SecretFiles = map[string]string{"RESTIC_REST_USERNAME": filepath.Join(r.root, "user"), "RESTIC_REST_PASSWORD": filepath.Join(r.root, "pass")}
			must(t, r.w.Config.Validate())
			r.sync()
			left, right := r.recipient("west", r.repo("local")), r.recipient("east", s3)
			r.applyManifest(m, left, right)
			r.coverage(3, 0, "")
			b := r.backup()
			r.coverage(3, 1, b.ID)
			left.Engine, right.Engine = &copier{now: &r.now}, &copier{now: &r.now}
			must(t, left.Sync(r.ctx))
			must(t, right.Sync(r.ctx))
			ran, err := left.Step(r.ctx)
			must(t, err)
			must(t, left.Sync(r.ctx))
			if !ran {
				t.Fatal("local transfer missing")
			}
			r.coverage(3, 2, b.ID)
			ran, err = right.Step(r.ctx)
			must(t, err)
			must(t, right.Sync(r.ctx))
			if !ran {
				t.Fatal("s3 transfer missing")
			}
			r.coverage(3, 3, b.ID)
			r.now = r.now.Add(time.Minute)
			newer := r.backup()
			r.coverage(3, 1, newer.ID)
		})
	}
}

func TestVerifiedRetentionChangesAndAgentLimits(t *testing.T) {
	r := setup(t)
	p := fixture.Plan(r.w.Config).Policy
	for _, v := range []model.Retention{{}, {Daily: -1, Last: 2}, {Yearly: model.MaxCatalog + 1}} {
		p.Retention = &v
		r.refused("policy-preview", client.Args{Policy: p}, "INVALID_RETENTION")
	}
	p.Retention = &model.Retention{Daily: 2, Weekly: 1, Monthly: 1}
	a := r.reviewed(p)
	a.Policy.Retention = &model.Retention{Last: 1}
	r.refused("policy-apply", a, "STALE_REVISION")
	r.call("policy-apply", r.reviewed(p), nil)
	r.sync()
	r.sync()
	e := &measuredEngine{recorder: r.engine, size: 2000}
	r.w.Engine = e
	first := r.backup()
	r.now = r.now.Add(time.Minute)
	second := r.backup()
	r.now = r.now.Add(time.Minute)
	e.size = 1
	odd := r.backup()
	if odd.Trusted() {
		t.Fatal("expected suspect point")
	}
	e.catalog = []string{first.SnapshotID, second.SnapshotID, odd.SnapshotID}
	verify := func() {
		r.now = r.now.Add(time.Minute)
		r.call("verify", client.Args{Name: p.Name, Key: model.ID("verify")}, nil)
		r.sync()
		r.step(true)
		r.sync()
		r.sync()
	}
	verify()
	cat := r.health().Policies[0].Catalog
	if cat == nil || !cat.Insufficient || cat.Retention == nil || cat.Retention.Kept != 1 || cat.Retention.Outside != 1 || cat.Retention.Covered.Daily != 1 {
		t.Fatalf("unexpected selection %+v", cat)
	}
	var list []model.Run
	r.call("snapshots", client.Args{Name: p.Name}, &list)
	if len(list) != 3 || list[0].Retention != nil || list[1].Retention == nil || list[1].Retention.VerifyRunID != cat.RunID || len(list[1].Retention.Reasons) != 3 || list[2].Retention == nil || len(list[2].Retention.Reasons) != 0 {
		t.Fatal(list)
	}
	weaker := p
	weaker.Retention = &model.Retention{Daily: 1, Weekly: 1, Monthly: 1, Yearly: 10}
	r.refused("policy-preview", client.Args{Policy: weaker}, "FORBIDDEN")
	weaker.Retention = nil
	r.refused("policy-preview", client.Args{Policy: weaker}, "FORBIDDEN")
	p.Retention.Last = 2
	r.call("policy-apply", r.reviewed(p), nil)
	if r.health().Policies[0].Catalog.Retention != nil {
		t.Fatal("stale calendar")
	}
	list = nil
	r.call("snapshots", client.Args{Name: p.Name}, &list)
	for _, v := range list {
		if v.Retention != nil {
			t.Fatal("stale selection", v)
		}
	}
	r.sync()
	r.sync()
	r.now = r.now.Add(24 * time.Hour)
	e.size = 2000
	third := r.backup()
	e.catalog = append(e.catalog, third.SnapshotID)
	verify()
	cat = r.health().Policies[0].Catalog
	if cat == nil || cat.Insufficient || cat.Retention == nil || cat.Retention.Covered != *p.Retention || cat.Retention.Kept != 2 || cat.Retention.Outside != 1 {
		t.Fatalf("expected covered calendar %+v", cat)
	}
}
