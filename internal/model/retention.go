package model

// Retention selects a union, not a sum. Zero disables an individual tier.
// Omission of the entire profile preserves legacy owner-managed retention.
type Retention struct {
	Last    int `json:"last,omitempty"`
	Daily   int `json:"daily,omitempty"`
	Weekly  int `json:"weekly,omitempty"`
	Monthly int `json:"monthly,omitempty"`
	Yearly  int `json:"yearly,omitempty"`
}

func (p *Retention) Valid() bool {
	if p == nil {
		return true
	}
	return *p != (Retention{}) && p.Covers(nil) && p.Last <= MaxCatalog && p.Daily <= MaxCatalog && p.Weekly <= MaxCatalog && p.Monthly <= MaxCatalog && p.Yearly <= MaxCatalog
}
func (p *Retention) Covers(previous *Retention) bool {
	if previous == nil {
		previous = &Retention{}
	}
	if p == nil {
		p = &Retention{}
	}
	return p.Last >= previous.Last && p.Daily >= previous.Daily && p.Weekly >= previous.Weekly && p.Monthly >= previous.Monthly && p.Yearly >= previous.Yearly
}

type RetentionResult struct {
	Target  Retention `json:"target"`
	Covered Retention `json:"covered"`
	Kept    int       `json:"kept"`
	Outside int       `json:"outside"`
}

type RetentionDecision struct {
	VerifyRunID string   `json:"verifyRunId"`
	Reasons     []string `json:"reasons"`
}

// Origin is assigned by the Hub for a single authorized transfer. It contains
// no hostnames, credentials or local paths. Destination snapshot IDs differ.
type Origin struct {
	RepositoryID string `json:"repositoryId"`
	RunID        string `json:"runId"`
	SnapshotID   string `json:"snapshotId"`
}

func (o *Origin) Valid() bool {
	return o != nil && Digest(o.RepositoryID) && RunID(o.RunID) && Digest(o.SnapshotID)
}
