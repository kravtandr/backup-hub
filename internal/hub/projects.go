package hub

import (
	"encoding/json"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/store"
)

type manifestError struct {
	error
	index int
}

func (e manifestError) Unwrap() error { return e.error }

// A project manifest is additive. Absence never pauses or removes a job.
// Validation, comparison and all writes share the request's SQLite transaction.
func (c *call) project(apply bool) (any, error) {
	var m model.ProjectManifest
	if err := c.decode(&m); err != nil {
		return nil, err
	}
	if m.Project != c.actor.Project || c.req.PathValue("project") != m.Project {
		return nil, denied
	}
	if m.APIVersion != model.Version || len(m.Policies) == 0 || len(m.Policies) > 128 {
		return nil, bad("INVALID_MANIFEST")
	}
	plans := store.List[model.Plan](c.tx, "plans", c.key(""))
	inventory := c.inventories()
	result := model.ProjectPreview{Project: m.Project}
	names, pairs := map[string]bool{}, map[[2]string]bool{}
	// Pin intent and stable bindings, excluding timestamps and acknowledgments
	// that change on ordinary heartbeats between preview and apply.
	type binding struct {
		Revision                           int
		WorkerID, SourceKind, RepositoryID string
		OriginRepositoryID                 string `json:",omitempty"`
	}
	bindings := make([]binding, 0, len(m.Policies))
	for index, spec := range m.Policies {
		pair := [2]string{spec.SourceRef, spec.RepositoryRef}
		if names[spec.Name] {
			return nil, manifestError{conflict("DUPLICATE_POLICY"), index}
		}
		if pairs[pair] {
			return nil, manifestError{conflict("DUPLICATE_SOURCE"), index}
		}
		names[spec.Name], pairs[pair] = true, true
		p := model.Policy{Project: m.Project, APIVersion: m.APIVersion, BackupSpec: spec}
		change, err := c.prepare(p, plans, inventory)
		if err != nil {
			return nil, manifestError{err, index}
		}
		result.Changes = append(result.Changes, *change)
		result.Changed = result.Changed || change.Changed
		bindings = append(bindings, binding{change.Next.Revision, change.Next.WorkerID, change.Next.SourceKind, change.Next.RepositoryID, change.Next.OriginRepositoryID})
		if change.Previous == nil {
			plans = append(plans, change.Next)
		}
	}
	for i, v := range result.Changes {
		if err := validateReplica(v.Next, plans); err != nil {
			return nil, manifestError{err, i}
		}
	}
	encoded, err := json.Marshal(struct {
		Manifest model.ProjectManifest
		Bindings []binding
	}{m, bindings})
	if err != nil {
		return nil, err
	}
	result.ExpectedRevision = config.Hash(encoded)
	if !apply {
		return result, nil
	}
	token, err := c.matchToken()
	if err != nil {
		return nil, err
	}
	// A retry after a lost response may find the desired state already applied.
	if !result.Changed {
		return result, nil
	}
	if token != result.ExpectedRevision {
		return nil, conflict("STALE_REVISION")
	}
	for _, change := range result.Changes {
		if change.Changed {
			c.savePolicy(change.Next)
		}
	}
	c.audit("project.apply", m.Project, result.ExpectedRevision)
	return result, nil
}
