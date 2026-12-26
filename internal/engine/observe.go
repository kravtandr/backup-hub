package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
)

// restic emits JSON lines, possibly split between writes. Drop oversized lines
// including file names. Progress is advisory, never a completion receipt.
type progressWriter struct {
	id     string
	report func(model.Progress)
	line   []byte
	skip   bool
}

func (w *progressWriter) Write(b []byte) (int, error) {
	n := len(b)
	for len(b) > 0 {
		part, rest, complete := bytes.Cut(b, []byte{'\n'})
		if len(w.line)+len(part) > 64<<10 {
			w.skip = true
		}
		if !w.skip {
			w.line = append(w.line, part...)
		}
		if complete {
			if !w.skip {
				w.update()
			}
			w.skip = false
			w.line = w.line[:0]
		}
		b = rest
	}
	return n, nil
}
func (w *progressWriter) update() {
	var msg struct {
		Type      string  `json:"message_type"`
		Fraction  float64 `json:"percent_done"`
		Done      uint64  `json:"bytes_done"`
		Total     uint64  `json:"total_bytes"`
		Remaining uint64  `json:"seconds_remaining"`
		Elapsed   uint64  `json:"seconds_elapsed"`
	}
	if json.Unmarshal(w.line, &msg) != nil || msg.Type != "status" || msg.Fraction < 0 || msg.Fraction > 1 {
		return
	}
	p := model.Progress{RunID: w.id, At: time.Now().UTC(), Percent: int(msg.Fraction * 100), BytesDone: msg.Done, BytesTotal: msg.Total, SecondsRemaining: msg.Remaining}
	if msg.Elapsed > 0 {
		p.BytesPerSecond = msg.Done / msg.Elapsed
	}
	w.report(p)
}

// Unlike the normal diagnostic tail, never use partial JSON as negative
// evidence. Bound the full listing and fail closed if it cannot be held.
type listing struct{ bytes.Buffer }

func (b *listing) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 64<<20 {
		return 0, issue("CATALOG_LIMIT")
	}
	return b.Buffer.Write(p)
}
func catalog(ctx context.Context, repo config.Repository, r model.Run, kind string) ([]string, error) {
	tags := append(r.Tags(), "bh-kind="+kind, "bh-format=1")
	var buf listing
	if _, err := resticTo(ctx, repo, "", &buf, "snapshots", "--tag", strings.Join(tags, ",")); err != nil {
		return nil, err
	}
	var rows []metadata
	if json.Unmarshal(buf.Bytes(), &rows) != nil || rows == nil || len(rows) > model.MaxCatalog {
		return nil, issue("CATALOG_INVALID")
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if !model.Digest(row.ID) {
			return nil, invalidSnapshot
		}
		for _, tag := range tags {
			if !slices.Contains(row.Tags, tag) {
				return nil, invalidSnapshot
			}
		}
		ids = append(ids, row.ID)
	}
	return ids, nil
}

// Probe reads only the configured repository identity. Neither write access,
// snapshot integrity nor immutability is inferred from this operation.
func Probe(ctx context.Context, repo config.Repository) error {
	if repo.Validate() != nil {
		return notAllowed
	}
	return pin(ctx, repo)
}
