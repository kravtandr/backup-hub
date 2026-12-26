package hub

import (
	"context"
	"time"

	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

type ExportStatus struct {
	Enabled     bool       `json:"enabled"`
	LastSuccess *time.Time `json:"lastSuccess,omitempty"`
	LastAttempt *time.Time `json:"lastAttempt,omitempty"`
	Failed      bool       `json:"failed"`
}

// Invoked by one local loop. Never hold the Hub writer while copying SQLite.
func (h *Hub) ExportDue(ctx context.Context, export func(context.Context) error) error {
	cfg := h.Config.AutoExport
	if cfg == nil {
		return nil
	}
	var status ExportStatus
	if err := h.DB.Within(func(tx *store.Tx) error { tx.Get("maintenance", "export", &status); return nil }); err != nil {
		return err
	}
	now := h.now()
	if status.LastSuccess != nil && now.Sub(*status.LastSuccess) < model.Period(cfg.Interval) || status.LastAttempt != nil && now.Sub(*status.LastAttempt) < 15*time.Minute {
		return nil
	}
	status.Enabled = true
	status.LastAttempt = &now
	err := export(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	status.Failed = err != nil
	if !status.Failed {
		status.LastSuccess = &now
	}
	if save := h.DB.Within(func(tx *store.Tx) error {
		tx.Put("maintenance", "export", status)
		for _, project := range h.projects() {
			c := call{tx: tx, h: h, now: now}
			c.actor.ID = "hub"
			c.actor.Project = project
			c.incident("export", "hub/state", "HUB_EXPORT_FAILED", "", status.Failed)
		}
		return nil
	}); save != nil {
		return save
	}
	return err
}
