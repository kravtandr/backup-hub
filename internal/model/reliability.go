package model

import (
	"strconv"
	"time"
)

// Only numeric progress crosses the boundary; never transmit restic's current_files.
type Progress struct {
	RunID            string    `json:"runId"`
	At               time.Time `json:"at"`
	Percent          int       `json:"percent"`
	BytesDone        uint64    `json:"bytesDone"`
	BytesTotal       uint64    `json:"bytesTotal"`
	SecondsRemaining uint64    `json:"secondsRemaining,omitempty"`
	BytesPerSecond   uint64    `json:"bytesPerSecond,omitempty"`
}

type Space struct {
	Kind      string    `json:"kind"`
	Ref       string    `json:"ref,omitempty"`
	Available uint64    `json:"available"`
	Total     uint64    `json:"total"`
	At        time.Time `json:"at"`
	// Derived on the Hub, not trusted from the worker.
	DaysLeft *int `json:"daysLeft,omitempty"`
}

type Observation struct {
	Spaces         []Space   `json:"spaces,omitempty"`
	Progress       *Progress `json:"progress,omitempty"`
	Pending        int       `json:"pending"`
	Reports        int       `json:"reports"`
	TimeoutSeconds int       `json:"timeoutSeconds"`
}

const CatalogBatch = 256
const MaxCatalog = 100000

type CatalogPage struct {
	RunID  string   `json:"runId"`
	Offset int      `json:"offset"`
	IDs    []string `json:"ids"`
	Last   bool     `json:"last"`
}

type CatalogResult struct {
	Retention        *RetentionResult `json:"retention,omitempty"`
	RunID            string           `json:"runId"`
	At               time.Time        `json:"at"`
	Matched          int              `json:"matched"`
	Missing          int              `json:"missing"`
	Oldest           *time.Time       `json:"oldest,omitempty"`
	MinimumSnapshots int              `json:"minimumSnapshots"`
	MinimumHistory   string           `json:"minimumHistory,omitempty"`
	Insufficient     bool             `json:"insufficient"`
}

// Suspect points remain recoverable by explicit ID. They cannot advance
// the recovery clock, the automatic drill candidate or the external heartbeat.
func (r Run) Trusted() bool { return r.Full() && r.ReviewReason == "" && !r.Missing }

func (p CatalogPage) Receipt() string { return p.RunID + "/" + strconv.Itoa(p.Offset) }
