package hub

import (
	"fmt"
	"strings"
	"time"

	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

// Nil values are unobserved, never zero loss or a zero-second recovery.
type CopyCoverage struct {
	Target      int        `json:"target"`
	Confirmed   int        `json:"confirmed"`
	OriginRunID string     `json:"originRunId,omitempty"`
	At          *time.Time `json:"at,omitempty"`
}

type PolicyHealth struct {
	Copies           *CopyCoverage        `json:"copies,omitempty"`
	ReplicaOf        string               `json:"replicaOf,omitempty"`
	Name             string               `json:"name"`
	Limit            int64                `json:"maxAgeSeconds"`
	Age              *int64               `json:"pointAgeSeconds,omitempty"`
	Fresh            bool                 `json:"fresh"`
	TestSeconds      *float64             `json:"testSeconds,omitempty"`
	RestoreSeconds   *float64             `json:"restoreSeconds,omitempty"`
	LossSeconds      *int64               `json:"restorePointAgeSeconds,omitempty"`
	Catalog          *model.CatalogResult `json:"catalog,omitempty"`
	StandbyWorker    string               `json:"standbyWorker,omitempty"`
	StandbyAvailable bool                 `json:"standbyAvailable"`
	Standby          *model.Run           `json:"standby,omitempty"`
	StandbyInterval  string               `json:"standbyInterval,omitempty"`
}
type WorkerHealth struct {
	ID          string             `json:"workerId"`
	Online      bool               `json:"online"`
	ObservedAt  *time.Time         `json:"observedAt,omitempty"`
	Certificate *time.Time         `json:"certificateExpiresAt,omitempty"`
	Observation *model.Observation `json:"observation,omitempty"`
}
type Reliability struct {
	Project     string         `json:"project"`
	Now         time.Time      `json:"now"`
	Policies    []PolicyHealth `json:"policies"`
	Workers     []WorkerHealth `json:"workers"`
	Export      ExportStatus   `json:"export"`
	Disk        *model.Space   `json:"disk,omitempty"`
	Certificate *time.Time     `json:"certificateExpiresAt,omitempty"`
	Queued      int            `json:"queued"`
	Running     []model.Run    `json:"running"`
	Open        int            `json:"openIncidents"`
}
type ProjectSummary struct {
	Project  string `json:"project"`
	Policies int    `json:"policies"`
	Fresh    int    `json:"fresh"`
	Tested   int    `json:"tested"`
	Offline  int    `json:"offline"`
	Pending  int    `json:"pending"`
	Open     int    `json:"openIncidents"`
}

func duration(r model.Run) *float64 {
	if r.StartedAt == nil || r.FinishedAt == nil || r.FinishedAt.Before(*r.StartedAt) {
		return nil
	}
	sec := r.FinishedAt.Sub(*r.StartedAt).Seconds()
	return &sec
}
func (c *call) policyHealth(p model.Plan) PolicyHealth {
	row := PolicyHealth{Name: p.Name, ReplicaOf: p.ReplicaOf, Limit: int64(model.Period(p.MaxRecoveryPointAge) / time.Second)}
	key := c.key(p.Name)
	var b, test, restore model.Run
	if c.tx.Get("success", key+"/backup", &b) && b.Trusted() {
		age := max(0, int64(c.now.Sub(b.Point())/time.Second))
		row.Age = &age
		row.Fresh = b.Fresh(c.now, p)
	}
	if c.tx.Get("success", key+"/test", &test) {
		row.TestSeconds = duration(test)
	}
	if c.tx.Get("success", key+"/restore", &restore) {
		row.RestoreSeconds = duration(restore)
		var id string
		var source model.Run
		if c.tx.Get("snapshots", key+"/"+restore.SnapshotID, &id) && c.tx.Get("runs", c.key(id), &source) && source.Full() {
			gap := max(0, int64(restore.RequestedAt.Sub(source.Point())/time.Second))
			row.LossSeconds = &gap
		}
	}
	c.tx.Get("catalog", key, &row.Catalog)
	for _, s := range c.h.Config.StandbyChecks {
		if s.Project == p.Project && s.Policy == p.Name {
			row.StandbyWorker = s.WorkerID
			row.StandbyInterval = s.Interval
			row.StandbyAvailable = c.standbyAllowed(p, s)
			c.tx.Get("standby", c.key(standbyKey(s.Policy, s.WorkerID, s.TargetRef)), &row.Standby)
		}
	}
	return row
}
func (c *call) workerHealth() []WorkerHealth {
	list := []WorkerHealth{}
	for _, reg := range c.h.Config.Workers {
		if reg.Project != c.actor.Project {
			continue
		}
		key := c.key(reg.ID)
		row := WorkerHealth{ID: reg.ID}
		var inv model.Inventory
		if c.tx.Get("inventory", key, &inv) {
			row.Online = !c.offline(inv.LastSeen)
		}
		c.tx.Get("observation", key, &row.Observation)
		c.tx.Get("observed-at", key, &row.ObservedAt)
		c.tx.Get("worker-cert", key, &row.Certificate)
		list = append(list, row)
	}
	return list
}
func (c *call) reliability() Reliability {
	c.ensureHistory()
	out := Reliability{Project: c.actor.Project, Now: c.now, Workers: c.workerHealth(), Policies: []PolicyHealth{}, Open: c.tx.Count("open", c.key("")), Queued: c.tx.Count("commands", c.key(""))}
	plans := store.List[model.Plan](c.tx, "plans", c.key(""))
	coverage := c.copyCoverage(plans)
	for _, p := range plans {
		row := c.policyHealth(p)
		if p.ReplicaOf == "" {
			row.Copies = coverage[p.Name]
		}
		out.Policies = append(out.Policies, row)
	}
	out.Running = store.List[model.Run](c.tx, "active-runs", c.key(""))
	for i, r := range out.Running {
		out.Running[i] = c.withEvidence(r)
	}
	c.tx.Get("maintenance", "export", &out.Export)
	out.Export.Enabled = c.h.Config.AutoExport != nil
	c.tx.Get("hub-disk", c.actor.Project, &out.Disk)
	c.tx.Get("maintenance", "server-expiry", &out.Certificate)
	return out
}

// Directory scope uses only explicit grants; never enumerate the database.
func (c call) summary() (any, error) {
	list := []ProjectSummary{}
	for _, project := range append([]string{c.actor.Project}, c.actor.Projects...) {
		c.actor.Project = project
		row := ProjectSummary{Project: project, Open: c.tx.Count("open", c.key(""))}
		for _, w := range c.workerHealth() {
			if !w.Online {
				row.Offline++
			}
		}
		for _, p := range store.List[model.Plan](c.tx, "plans", c.key("")) {
			row.Policies++
			if p.AckRevision != p.Revision {
				row.Pending++
			}
			var b model.Run
			if c.tx.Get("success", c.key(p.Name+"/backup"), &b) && b.Fresh(c.now, p) {
				row.Fresh++
				if c.withEvidence(b).TestedAt != nil {
					row.Tested++
				}
			}
		}
		list = append(list, row)
	}
	return list, nil
}

// Prometheus text format. Labels are validated model names, never paths,
// exception messages, run IDs or snapshot IDs. Emit gauges grouped by name.
type exposition string

func (c *call) metrics() (any, error) {
	d := c.reliability()
	groups := map[string]*strings.Builder{}
	var names []string
	emit := func(name, labels string, value any) {
		name = "backup_hub_" + name
		if groups[name] == nil {
			names = append(names, name)
			groups[name] = &strings.Builder{}
			fmt.Fprintf(groups[name], "# TYPE %s gauge\n", name)
		}
		fmt.Fprintf(groups[name], "%s{project=%q%s} %v\n", name, d.Project, labels, value)
	}
	flag := func(v bool) int {
		if v {
			return 1
		}
		return 0
	}
	disk := func(s model.Space, who string) {
		if s.Total == 0 {
			return
		}
		labels := fmt.Sprintf(",worker=%q,volume=%q,ref=%q", who, s.Kind, s.Ref)
		emit("volume_available_bytes", labels, s.Available)
		emit("volume_total_bytes", labels, s.Total)
		if s.DaysLeft != nil {
			emit("volume_remaining_days", labels, *s.DaysLeft)
		}
	}
	emit("open_incidents", "", d.Open)
	emit("queued_commands", "", d.Queued)
	emit("running_operations", "", len(d.Running))
	if d.Export.LastSuccess != nil {
		emit("last_export_timestamp_seconds", "", d.Export.LastSuccess.Unix())
	}
	if d.Certificate != nil {
		emit("certificate_expiry_timestamp_seconds", `,worker=""`, d.Certificate.Unix())
	}
	if d.Disk != nil {
		disk(*d.Disk, "")
	}
	for _, w := range d.Workers {
		label := fmt.Sprintf(",worker=%q", w.ID)
		emit("worker_online", label, flag(w.Online))
		if w.Certificate != nil {
			emit("certificate_expiry_timestamp_seconds", label, w.Certificate.Unix())
		}
		if w.ObservedAt != nil {
			emit("worker_observation_timestamp_seconds", label, w.ObservedAt.Unix())
		}
		if o := w.Observation; o != nil {
			emit("worker_queue", label, o.Pending)
			emit("worker_reports", label, o.Reports)
			for _, s := range o.Spaces {
				disk(s, w.ID)
			}
		}
	}
	for _, p := range d.Policies {
		label := fmt.Sprintf(",policy=%q", p.Name)
		if p.Copies != nil {
			emit("copies_target", label, p.Copies.Target)
			emit("copies_confirmed", label, p.Copies.Confirmed)
		}
		emit("point_fresh", label, flag(p.Fresh))
		emit("point_max_age_seconds", label, p.Limit)
		if p.Age != nil {
			emit("point_age_seconds", label, *p.Age)
		}
		if p.RestoreSeconds != nil {
			emit("last_restore_seconds", label, *p.RestoreSeconds)
		}
		if p.LossSeconds != nil {
			emit("last_restore_point_age_seconds", label, *p.LossSeconds)
		}
		if p.TestSeconds != nil {
			emit("last_test_seconds", label, *p.TestSeconds)
		}
		if p.Catalog != nil {
			emit("catalog_timestamp_seconds", label, p.Catalog.At.Unix())
			emit("catalog_matched", label, p.Catalog.Matched)
			emit("catalog_missing", label, p.Catalog.Missing)
			emit("retention_shortfall", label, flag(p.Catalog.Insufficient))
			if v := p.Catalog.Retention; v != nil {
				emit("retention_selected", label, v.Kept)
				emit("retention_outside", label, v.Outside)
			}
		}
		if p.StandbyWorker != "" {
			emit("standby_available", label, flag(p.StandbyAvailable))
			if p.Standby != nil && p.Standby.FinishedAt != nil {
				emit("standby_test_timestamp_seconds", label, p.Standby.FinishedAt.Unix())
			}
		}
	}
	var text strings.Builder
	for _, name := range names {
		text.WriteString(groups[name].String())
	}
	return exposition(text.String()), nil
}
