// Package health measures local capacity without disclosing host paths.
package health

import (
	"syscall"
	"time"

	"github.com/kravtandr/backup-hub/internal/model"
)

func Space(kind, ref, path string, at time.Time) model.Space {
	m := model.Space{Kind: kind, Ref: ref, At: at}
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) == nil && st.Bsize > 0 && st.Blocks > 0 {
		m.Total = uint64(st.Blocks) * uint64(st.Bsize)
		if st.Bavail > 0 && uint64(st.Bavail) <= uint64(st.Blocks) {
			m.Available = uint64(st.Bavail) * uint64(st.Bsize)
		}
	}
	return m
}
func Low(m model.Space) bool { return m.Total > 0 && m.Available <= m.Total/10 }

// Sampler lets simulations supply a volume independently of the build host.
type Sampler func(kind, ref, path string, at time.Time) model.Space

func (s Sampler) Read(kind, ref, path string, at time.Time) model.Space {
	if s == nil {
		s = Space
	}
	return s(kind, ref, path, at)
}
