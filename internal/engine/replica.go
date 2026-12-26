package engine

import (
	"context"
	"encoding/json"
	"io"
	"slices"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
)

// restic preserves tags and records the source snapshot as original. Do not
// assume that either the snapshot ID or the encryption key is shared.
func copiedID(ctx context.Context, to config.Repository, r model.Run, kind string) (string, error) {
	data, err := restic(ctx, to, "", "snapshots", "--tag", r.RunTag())
	if err != nil {
		return "", err
	}
	var rows []struct {
		metadata
		Original string `json:"original"`
	}
	if json.Unmarshal(data, &rows) != nil || rows == nil || len(rows) > 1 {
		return "", invalidSnapshot
	}
	if len(rows) == 0 {
		return "", nil
	}
	v := rows[0]
	if v.Original != r.Origin.SnapshotID || !model.Digest(v.ID) {
		return "", invalidSnapshot
	}
	for _, tag := range append(r.Tags(), r.RunTag(), "bh-kind="+kind, "bh-format=1") {
		if !slices.Contains(v.Tags, tag) {
			return "", invalidSnapshot
		}
	}
	return v.ID, nil
}

func (e Engine) replicate(ctx context.Context, to config.Repository, rule config.Rule, r *model.Run, kind string, output io.Writer) error {
	from := e.Config.Repository(rule.CopyFromRef)
	if r.Trigger != "replica" || !r.Origin.Valid() || r.Origin.RepositoryID != from.ID || from.ID == to.ID || rule.ReplicaOf == "" || rule.ReplicaOf != r.ReplicaOf || r.DataAt == nil || r.DataAt.IsZero() || r.Files == 0 {
		return notAllowed
	}
	if rule.MaxBytes > 0 && r.Bytes > rule.MaxBytes {
		return issue("BACKUP_TOO_LARGE")
	}
	// A previous process can have completed the copy without sending a receipt.
	id, err := copiedID(ctx, to, *r, kind)
	if err != nil {
		return err
	}
	if id == "" {
		if err = pin(ctx, from); err != nil {
			return err
		}
		original := *r
		original.SnapshotID = r.Origin.SnapshotID
		if err = snapshot(ctx, from, &original, kind); err != nil {
			return err
		}
		if _, err = resticFrom(ctx, to, &from, "", output, "copy", original.SnapshotID); err != nil {
			return err
		}
		id, err = copiedID(ctx, to, *r, kind)
		if err != nil || id == "" {
			return issue("OUTCOME_UNKNOWN")
		}
	}
	r.SnapshotID = id
	return nil
}
