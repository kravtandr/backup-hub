package config

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/kravtandr/backup-hub/internal/model"
)

// StoragePool binds one external measurement to known repositories, not to
// a user-editable task name or a potentially reused repository alias.
type StoragePool struct {
	Project       string   `json:"project"`
	WorkerID      string   `json:"workerId"`
	Name          string   `json:"name"`
	RepositoryIDs []string `json:"repositoryIds"`
	UsageFile     string   `json:"usageFile"`
}

func (h *Hub) validatePools() error {
	workers := make(map[string]string)
	for _, w := range h.Workers {
		workers[w.ID] = w.Project
	}
	names, ids, files := make(map[string]bool), make(map[string]bool), make(map[string]bool)
	for _, p := range h.StoragePools {
		key := p.Project + "/" + p.Name
		if !model.Name(p.Name) || !model.Name(p.Project) || workers[p.WorkerID] != p.Project || names[key] ||
			!filepath.IsAbs(p.UsageFile) || files[filepath.Clean(p.UsageFile)] || len(p.RepositoryIDs) == 0 || len(p.RepositoryIDs) > model.MaxGrants {
			return errors.New("invalid storage pool or worker binding")
		}
		names[key] = true
		files[filepath.Clean(p.UsageFile)] = true
		for _, id := range p.RepositoryIDs {
			if !model.Digest(id) || ids[id] {
				return errors.New("invalid or duplicate storage pool repository")
			}
			ids[id] = true
		}
	}
	return nil
}

// StorageReading is the entire contract with an optional, out-of-process
// collector. No commands, credentials or provider endpoints are accepted.
type StorageReading struct {
	Project  string    `json:"project"`
	WorkerID string    `json:"workerId"`
	Name     string    `json:"name"`
	At       time.Time `json:"at"`
	Kind     string    `json:"kind"`
	Used     *uint64   `json:"usedBytes"`
	Total    uint64    `json:"totalBytes,omitempty"`
}

func (p StoragePool) ReadUsage(now time.Time) (StorageReading, bool) {
	const limit = 4096
	const maxBytes = 1<<53 - 1
	var r StorageReading
	// Inspect the opened descriptor too: collectors atomically replace files.
	if privateFile(p.UsageFile, limit) != nil {
		return r, false
	}
	f, err := os.OpenFile(p.UsageFile, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return r, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0177 != 0 || st.Size() > limit {
		return r, false
	}
	data := &io.LimitedReader{R: f, N: limit + 1}
	if Decode(data, &r) != nil || data.N == 0 ||
		r.Project != p.Project || r.WorkerID != p.WorkerID || r.Name != p.Name ||
		r.At.IsZero() || r.At.After(now.Add(model.ClockTolerance)) || r.Used == nil || *r.Used > maxBytes {
		return StorageReading{}, false
	}
	switch r.Kind {
	case "volume", "quota":
		if r.Total == 0 || r.Total > maxBytes || r.Kind == "volume" && *r.Used > r.Total {
			return StorageReading{}, false
		}
	case "usage", "current-objects":
		if r.Total != 0 {
			return StorageReading{}, false
		}
	default:
		return StorageReading{}, false
	}
	return r, true
}
