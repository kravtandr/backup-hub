package hub

import (
	"slices"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

// Available is absent for usage-only samples, including S3 listings of
// current objects (which exclude older versions). Zero means really full.
type StorageUsage struct {
	Kind      string    `json:"kind"`
	At        time.Time `json:"at"`
	Stale     bool      `json:"stale"`
	Used      uint64    `json:"usedBytes"`
	Total     uint64    `json:"totalBytes,omitempty"`
	Available *uint64   `json:"availableBytes,omitempty"`
	DaysLeft  *int      `json:"daysLeft,omitempty"`
}

type StorageStatus struct {
	WorkerID string        `json:"workerId"`
	Pool     string        `json:"pool,omitempty"`
	Refs     []string      `json:"repositoryRefs"`
	Backend  string        `json:"backend"`
	Online   bool          `json:"online"`
	Policies int           `json:"policies"`
	Fresh    int           `json:"fresh"`
	Latest   *time.Time    `json:"latestPointAt,omitempty"`
	Usage    *StorageUsage `json:"usage,omitempty"`
}

// Replace the entire snapshot outside SQLite. A failed read is unknown, not
// permission to reuse a previous reading or fall back to an unrelated disk.
func (h *Hub) samplePools(now time.Time) {
	if len(h.Config.StoragePools) == 0 {
		return
	}
	readings := make(map[string]config.StorageReading)
	for _, pool := range h.Config.StoragePools {
		if r, ok := pool.ReadUsage(now); ok {
			readings[pool.Project+"/"+pool.Name] = r
		}
	}
	h.poolReadings.Store(&readings)
}

func (c *call) poolUsage(name string) *StorageUsage {
	readings := c.h.poolReadings.Load()
	if readings == nil {
		return nil
	}
	r, ok := (*readings)[c.key(name)]
	if !ok {
		return nil
	}
	u := &StorageUsage{
		Kind: r.Kind, At: r.At, Used: *r.Used, Total: r.Total,
		Stale: c.now.Sub(r.At) > 15*time.Minute || r.At.After(c.now.Add(model.ClockTolerance)),
	}
	if u.Total > 0 {
		free := u.Total - min(u.Total, u.Used)
		u.Available = &free
	}
	return u
}

func (c *call) localUsage(m model.Space) *StorageUsage {
	if m.Total == 0 || m.Available > m.Total {
		return nil
	}
	return &StorageUsage{
		Kind: "volume", At: m.At, Stale: c.offline(m.At) || m.At.After(c.now.Add(model.ClockTolerance)),
		Used: m.Total - m.Available, Total: m.Total, Available: &m.Available, DaysLeft: m.DaysLeft,
	}
}

// Match pinned destinations within this project only. Never count staging,
// state, an upstream copy source, or a restore-only grant as a backup store.
func (c *call) storageInventory(row *ProjectSummary) (bindings map[string]int, online map[string]bool) {
	project := c.actor.Project
	pools := map[string]string{}
	for _, pool := range c.h.Config.StoragePools {
		if pool.Project == project {
			for _, id := range pool.RepositoryIDs {
				pools[pool.WorkerID+"/"+id] = pool.Name
			}
		}
	}
	// Store indexes, not pointers into an appendable slice. The group index
	// folds shared quotas; the binding index prevents reuse of an old alias.
	groups := map[string]int{}
	bindings = map[string]int{}
	online = map[string]bool{}
	for _, reg := range c.h.Config.Workers {
		if reg.Project != project {
			continue
		}
		row.Workers++
		var inv model.Inventory
		var o model.Observation
		key := c.key(reg.ID)
		c.tx.Get("inventory", key, &inv)
		online[reg.ID] = !c.offline(inv.LastSeen)
		if !online[reg.ID] {
			row.Offline++
		}
		if inv.Project != project || inv.WorkerID != reg.ID {
			continue
		}
		volumes := map[string]model.Space{}
		if c.tx.Get("observation", key, &o) {
			for _, m := range o.Spaces {
				if m.Kind == "repository" && m.At.Equal(inv.LastSeen) {
					volumes[m.Ref] = m
				}
			}
		}
		for _, g := range inv.Grants {
			if g.RestoreOnly {
				continue
			}
			id := reg.ID + "/" + g.RepositoryID
			binding := id + "/" + g.RepositoryRef
			if _, exists := bindings[binding]; exists {
				continue
			}
			pool := pools[id]
			group := id
			if pool != "" {
				group = "pool/" + reg.ID + "/" + pool
			}
			index, exists := groups[group]
			if !exists {
				index = len(row.Storage)
				groups[group] = index
				s := StorageStatus{WorkerID: reg.ID, Pool: pool, Backend: g.Backend, Online: online[reg.ID]}
				if pool != "" {
					s.Usage = c.poolUsage(pool)
				} else if g.Backend == "local" {
					s.Usage = c.localUsage(volumes[g.RepositoryRef])
				}
				row.Storage = append(row.Storage, s)
			}
			bindings[binding] = index
			s := &row.Storage[index]
			if s.Backend != g.Backend {
				s.Backend = "mixed"
			}
			s.Refs = append(s.Refs, g.RepositoryRef)
		}
	}
	return bindings, online
}

func (c *call) projectSummary() ProjectSummary {
	row := ProjectSummary{Project: c.actor.Project, Open: c.tx.Count("open", c.key("")), Storage: []StorageStatus{}}
	bindings, online := c.storageInventory(&row)
	for _, p := range store.List[model.Plan](c.tx, "plans", c.key("")) {
		row.Policies++
		if p.AckRevision != p.Revision {
			row.Pending++
		}
		key := p.WorkerID + "/" + p.RepositoryID + "/" + p.RepositoryRef
		index, ok := bindings[key]
		if !ok {
			// Missing or changed worker bindings must not make an active plan
			// disappear or inherit measurements for a replacement repository.
			index = len(row.Storage)
			bindings[key] = index
			row.Storage = append(row.Storage, StorageStatus{WorkerID: p.WorkerID, Refs: []string{p.RepositoryRef}, Backend: "unknown", Online: online[p.WorkerID]})
		}
		s := &row.Storage[index]
		s.Policies++
		var b model.Run
		if c.tx.Get("success", c.key(p.Name+"/backup"), &b) && b.Trusted() {
			if point := b.Point(); s.Latest == nil || point.After(*s.Latest) {
				s.Latest = &point
			}
			if b.Fresh(c.now, p) {
				row.Fresh++
				s.Fresh++
				if c.withEvidence(b).TestedAt != nil {
					row.Tested++
				}
			}
		}
	}
	for i := range row.Storage {
		slices.Sort(row.Storage[i].Refs)
	}
	return row
}
