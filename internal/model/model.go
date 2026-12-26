// Package model contains only data safe to exchange with the control plane.
package model

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"time"
)

const Version = "backup-hub/v1"

const (
	MaxGrants       = 1024
	MaxRequestBytes = 2 << 20
	// Leave space for 1024 receipts and a batch of 100 run reports.
	MaxInventoryBytes = MaxRequestBytes - (512 << 10)
	ClockTolerance    = 5 * time.Second
)

var (
	namePattern   = regexp.MustCompile("^[a-z0-9][a-z0-9._-]{0,62}$")
	digestPattern = regexp.MustCompile("^[0-9a-f]{64}$")
	runPattern    = regexp.MustCompile("^run-[0-9a-f]{32}$")
	periodPattern = regexp.MustCompile("^P(?:([0-9]{1,4})D|T([0-9]{1,7})([HMS]))$")
)

func Name(s string) bool   { return namePattern.MatchString(s) }
func Digest(s string) bool { return digestPattern.MatchString(s) }
func RunID(s string) bool  { return runPattern.MatchString(s) }
func ID(prefix string) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("random source unavailable")
	}
	return prefix + "-" + hex.EncodeToString(b[:])
}

// Period deliberately accepts only the unambiguous day/hour/minute/second subset.
func Period(s string) time.Duration {
	m := periodPattern.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	if m[1] != "" {
		n, _ := strconv.Atoi(m[1])
		return time.Duration(n) * 24 * time.Hour
	}
	n, _ := strconv.Atoi(m[2])
	unit := map[string]time.Duration{"H": time.Hour, "M": time.Minute, "S": time.Second}[m[3]]
	if n > 87600 && m[3] == "H" {
		return 0
	}
	return time.Duration(n) * unit
}

type RestoreTest struct {
	TargetRef string `json:"targetRef"`
	Interval  string `json:"interval"`
}

type Policy struct {
	APIVersion string `json:"apiVersion"`
	Project    string `json:"project"`
	BackupSpec
}

// A manifest declares the project exactly once. A nested job cannot select
// another project, worker, host path or storage endpoint.
type ProjectManifest struct {
	APIVersion string       `json:"apiVersion"`
	Project    string       `json:"project"`
	Policies   []BackupSpec `json:"policies"`
}
type BackupSpec struct {
	ReplicaOf           string       `json:"replicaOf,omitempty"`
	Retention           *Retention   `json:"retention,omitempty"`
	Name                string       `json:"name"`
	SourceRef           string       `json:"sourceRef"`
	RepositoryRef       string       `json:"repositoryRef"`
	Interval            string       `json:"interval"`
	MaxRecoveryPointAge string       `json:"maxRecoveryPointAge"`
	RetentionRef        string       `json:"retentionRef"`
	RestoreTest         *RestoreTest `json:"restoreTest,omitempty"`
}

type Plan struct {
	Policy
	OriginRepositoryID string    `json:"originRepositoryId,omitempty"`
	SourceKind         string    `json:"sourceKind"`
	WorkerID           string    `json:"workerId"`
	RepositoryID       string    `json:"repositoryId"`
	Revision           int       `json:"revision"`
	CreatedAt          time.Time `json:"createdAt"`
	UpdatedAt          time.Time `json:"updatedAt"`
	AckRevision        int       `json:"ackRevision"`
}

type PolicyPreview struct {
	PreviewToken     string `json:"previewToken"`
	Changed          bool   `json:"changed"`
	Previous         *Plan  `json:"previous"`
	Next             Plan   `json:"next"`
	ExpectedRevision int    `json:"expectedRevision"`
}

type ProjectPreview struct {
	Project          string          `json:"project"`
	Changed          bool            `json:"changed"`
	ExpectedRevision string          `json:"expectedRevision"`
	Changes          []PolicyPreview `json:"changes"`
}

type Projects struct {
	APIVersion string   `json:"apiVersion"`
	Default    string   `json:"defaultProject"`
	Projects   []string `json:"projects"`
}

type Target struct {
	Ref     string `json:"ref"`
	Purpose string `json:"purpose"` // test (discard) or recovery (keep)
}

type Grant struct {
	ReplicaOf          string   `json:"replicaOf,omitempty"`
	OriginRepositoryID string   `json:"originRepositoryId,omitempty"`
	VerifyInterval     string   `json:"verifyInterval,omitempty"`
	MinimumSnapshots   int      `json:"minimumSnapshots,omitempty"`
	MinimumHistory     string   `json:"minimumHistory,omitempty"`
	SourceRef          string   `json:"sourceRef"`
	SourceKind         string   `json:"sourceKind"`
	RepositoryRef      string   `json:"repositoryRef"`
	RepositoryID       string   `json:"repositoryId"`
	Backend            string   `json:"backend"`
	Protection         string   `json:"protection"`
	RetentionRef       string   `json:"retentionRef"`
	MinInterval        string   `json:"minInterval"`
	MinTestInterval    string   `json:"minTestInterval"`
	MaxBytes           uint64   `json:"maxBytes,omitempty"`
	Targets            []Target `json:"targets"`
	RestoreOnly        bool     `json:"restoreOnly"`
	Monitored          bool     `json:"monitored"`
}

func (g Grant) ValidMaintenance() bool {
	return (g.VerifyInterval == "" || !g.RestoreOnly && Period(g.VerifyInterval) >= time.Hour && Period(g.VerifyInterval) <= 365*24*time.Hour) &&
		g.MinimumSnapshots >= 0 && g.MinimumSnapshots <= MaxCatalog && (g.MinimumHistory == "" || Period(g.MinimumHistory) >= time.Hour) && (!g.RestoreOnly || (g.MinimumSnapshots == 0 && g.MinimumHistory == ""))
}
func (g Grant) Valid() bool {
	if g.ReplicaOf != "" || g.OriginRepositoryID != "" {
		if !Name(g.ReplicaOf) || !Digest(g.OriginRepositoryID) || g.RepositoryID == g.OriginRepositoryID || g.RestoreOnly || g.Monitored {
			return false
		}
	}
	if !g.ValidMaintenance() || !Name(g.SourceRef) || !Name(g.RepositoryRef) || !Digest(g.RepositoryID) || !Name(g.RetentionRef) ||
		!slices.Contains([]string{"files", "postgres"}, g.SourceKind) ||
		!slices.Contains([]string{"local", "s3", "sftp", "rest"}, g.Backend) ||
		!slices.Contains([]string{"standard", "append-only", "versioned"}, g.Protection) ||
		g.MaxBytes > (1<<53)-1 ||
		g.Protection == "append-only" && g.Backend != "rest" || g.Protection == "versioned" && g.Backend != "s3" ||
		Period(g.MinInterval) < time.Minute || Period(g.MinTestInterval) < time.Minute {
		return false
	}
	seen := map[string]bool{}
	for _, t := range g.Targets {
		if !Name(t.Ref) || seen[t.Ref] || t.Purpose != "test" && t.Purpose != "recovery" {
			return false
		}
		seen[t.Ref] = true
	}
	return !g.RestoreOnly || len(g.Targets) > 0
}
func (g Grant) Allows(p Policy) error {
	if !g.Valid() || p.APIVersion != Version || !Name(p.Name) || !Name(p.Project) || p.SourceRef != g.SourceRef || p.RepositoryRef != g.RepositoryRef || p.RetentionRef != g.RetentionRef || g.RestoreOnly || p.ReplicaOf != g.ReplicaOf || p.Name == p.ReplicaOf {
		return errors.New("POLICY_NOT_ALLOWED")
	}
	if !p.Retention.Valid() {
		return errors.New("INVALID_RETENTION")
	}
	interval := Period(p.Interval)
	if interval < Period(g.MinInterval) || interval > 365*24*time.Hour || Period(p.MaxRecoveryPointAge) < interval {
		return errors.New("INVALID_INTERVAL")
	}
	if t := p.RestoreTest; t != nil {
		if Period(t.Interval) < Period(g.MinTestInterval) || !slices.Contains(g.Targets, Target{Ref: t.TargetRef, Purpose: "test"}) {
			return errors.New("TEST_NOT_ALLOWED")
		}
	}
	return nil
}

type Inventory struct {
	WorkerID string    `json:"workerId"`
	Project  string    `json:"project"`
	Grants   []Grant   `json:"grants"`
	LastSeen time.Time `json:"lastSeen"`
}

type Run struct {
	ReplicaOf    string             `json:"replicaOf,omitempty"`
	Origin       *Origin            `json:"origin,omitempty"`
	Retention    *RetentionDecision `json:"retention,omitempty"` // Derived by the Hub after full verification.
	ReviewReason string             `json:"reviewReason,omitempty"`
	Missing      bool               `json:"missing,omitempty"`
	Progress     *Progress          `json:"progress,omitempty"`
	// Derived by Hub, never evidence supplied by a worker.
	TestedAt        *time.Time `json:"testedAt,omitempty"`
	RecoveryPointAt *time.Time `json:"recoveryPointAt,omitempty"`
	ID              string     `json:"id"`
	Project         string     `json:"project"`
	Policy          string     `json:"policy"`
	Revision        int        `json:"revision"`
	WorkerID        string     `json:"workerId"`
	Kind            string     `json:"kind"` // backup, verify, test, restore
	Trigger         string     `json:"trigger"`
	State           string     `json:"state"`
	SourceRef       string     `json:"sourceRef"`
	RepositoryRef   string     `json:"repositoryRef"`
	RepositoryID    string     `json:"repositoryId"`
	TargetRef       string     `json:"targetRef,omitempty"`
	SnapshotID      string     `json:"snapshotId,omitempty"`
	RequestedAt     time.Time  `json:"requestedAt"`
	ExpiresAt       *time.Time `json:"expiresAt,omitempty"`
	StartedAt       *time.Time `json:"startedAt,omitempty"`
	FinishedAt      *time.Time `json:"finishedAt,omitempty"`
	DataAt          *time.Time `json:"dataAt,omitempty"`
	Files           uint64     `json:"files"`
	Bytes           uint64     `json:"bytes"`
	Code            string     `json:"code,omitempty"`
	Retryable       bool       `json:"retryable,omitempty"`
	MonitorFailed   bool       `json:"monitorFailed,omitempty"`
}

func NewRun(p Plan, kind, trigger string, at time.Time) Run {
	return Run{ReplicaOf: p.ReplicaOf, ID: ID("run"), Project: p.Project, Policy: p.Name, Revision: p.Revision, WorkerID: p.WorkerID,
		Kind: kind, Trigger: trigger, State: "queued", SourceRef: p.SourceRef, RepositoryRef: p.RepositoryRef, RepositoryID: p.RepositoryID, RequestedAt: at}
}

func (r Run) Final() bool {
	return slices.Contains([]string{"succeeded", "failed", "partial", "unknown"}, r.State)
}
func (r Run) Full() bool {
	return r.Kind == "backup" && r.State == "succeeded" && r.Code == "" && !r.Retryable &&
		Digest(r.SnapshotID) && r.Files > 0 && r.DataAt != nil && !r.DataAt.IsZero()
}

// Point keeps the original timestamp visible but does not credit a worker
// for the amount by which its clock was ahead at receipt.
func (r Run) Point() time.Time {
	if r.RecoveryPointAt != nil {
		return *r.RecoveryPointAt
	}
	if r.DataAt != nil {
		return *r.DataAt
	}
	return time.Time{}
}
func (r Run) Fresh(now time.Time, p Plan) bool {
	age := now.Sub(r.Point())
	return r.Trusted() && age >= -ClockTolerance && age <= Period(p.MaxRecoveryPointAge)
}
func (r Run) Key() string { return r.Project + "/" + r.ID }
func (r Run) Tags() []string {
	policy := r.Policy
	if r.ReplicaOf != "" {
		policy = r.ReplicaOf
	}
	return []string{"bh-project=" + r.Project, "bh-source=" + r.SourceRef, "bh-policy=" + policy}
}
func (r Run) RunTag() string {
	if r.Origin != nil {
		return "bh-run=" + r.Origin.RunID
	}
	return "bh-run=" + r.ID
}
func (r Run) Matches(p Plan) bool {
	return r.ReplicaOf == p.ReplicaOf && r.Project == p.Project && r.Policy == p.Name && r.SourceRef == p.SourceRef && r.RepositoryRef == p.RepositoryRef && r.RepositoryID == p.RepositoryID
}
func (r *Run) Finish(state, code string, now time.Time) {
	r.State = state
	r.Code = code
	r.FinishedAt = &now
}
func (r Run) ReportID() string { return r.ID + "/" + r.State }

type RunRequest struct {
	Policy string `json:"policy"`
	Kind   string `json:"kind"`
}
type RestoreDecision struct {
	ReviewedRunID string `json:"reviewedRunId,omitempty"`
}
type RestoreRequest struct {
	Policy     string `json:"policy"`
	SnapshotID string `json:"snapshotId"`
	TargetRef  string `json:"targetRef"`
	WorkerID   string `json:"workerId"`
}
type RestorePreview struct {
	ID                    string `json:"id"`
	Actor                 string `json:"actor"`
	Run                   Run    `json:"run"`
	Isolated              bool   `json:"isolated"`
	DataLossWindowSeconds int64  `json:"dataLossWindowSeconds"`
	Executed              bool   `json:"executed"`
}

type SyncRequest struct {
	JournalMisses []string          `json:"journalMisses,omitempty"`
	Observation   *Observation      `json:"observation,omitempty"`
	Catalog       *CatalogPage      `json:"catalog,omitempty"`
	SentAt        time.Time         `json:"sentAt"`
	PlanDigests   map[string]string `json:"planDigests"`
	Inventory     Inventory         `json:"inventory"`
	Acks          map[string]int    `json:"acks"`
	Reports       []Run             `json:"reports"`
}
type SyncResponse struct {
	CatalogAck     string   `json:"catalogAck,omitempty"`
	JournalQueries []string `json:"journalQueries,omitempty"`
	Quarantined    []string `json:"quarantined,omitempty"`
	Plans          []Plan   `json:"plans"`
	Commands       []Run    `json:"commands"`
	Accepted       []string `json:"accepted"`
}

type Incident struct {
	ID       string     `json:"id"`
	Project  string     `json:"project"`
	Subject  string     `json:"subject"`
	Kind     string     `json:"kind"`
	Code     string     `json:"code"`
	Opened   time.Time  `json:"opened"`
	Closed   *time.Time `json:"closed,omitempty"`
	RunID    string     `json:"runId,omitempty"`
	Count    int        `json:"count"`
	Delivery string     `json:"delivery"`
}
type IncidentDetail struct {
	Incident
	Run                     *Run   `json:"run,omitempty"`
	LastBackup              *Run   `json:"lastBackup,omitempty"`
	RecoveryPointAgeSeconds *int64 `json:"recoveryPointAgeSeconds,omitempty"`
}
type Audit struct {
	Project  string    `json:"project"`
	Revision int       `json:"revision,omitempty"`
	At       time.Time `json:"at"`
	Actor    string    `json:"actor"`
	Action   string    `json:"action"`
	Subject  string    `json:"subject"`
	Detail   string    `json:"detail,omitempty"`
}
type APIError struct {
	Code        string `json:"code"`
	Retryable   bool   `json:"retryable"`
	PolicyIndex *int   `json:"policyIndex,omitempty"`
}

func (e APIError) Error() string { return fmt.Sprintf("backup hub: %s", e.Code) }
