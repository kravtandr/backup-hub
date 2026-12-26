// Package config is the trusted local boundary. Only the inventory returned by
// Worker.Inventory crosses the worker API. Paths, addresses and secrets never do.
package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kravtandr/backup-hub/internal/model"
)

type TLS struct {
	CAFile   string `json:"caFile"`
	CertFile string `json:"certFile"`
	KeyFile  string `json:"keyFile"`
}
type Client struct {
	URL       string `json:"url"`
	CAFile    string `json:"caFile"`
	TokenFile string `json:"tokenFile"`
}
type Actor struct {
	ID        string   `json:"id"`
	Project   string   `json:"project"`
	Projects  []string `json:"projects,omitempty"` // additional explicit scopes with the same role
	Role      string   `json:"role"`
	TokenHash string   `json:"tokenHash"`
}
type Registration struct {
	ID          string `json:"id"`
	Project     string `json:"project"`
	Fingerprint string `json:"fingerprint"`
}
type Telegram struct {
	ID          string `json:"id"`
	Project     string `json:"project"`
	TokenFile   string `json:"tokenFile"`
	ChatID      string `json:"chatId"`
	TimeZone    string `json:"timeZone"`
	SummaryHour int    `json:"summaryHour"`
	SendSuccess bool   `json:"sendSuccess"`
}
type Hub struct {
	connections         []Connection
	Listen              string         `json:"listen"`
	ProjectsDir         string         `json:"projectsDir,omitempty"`
	DB                  string         `json:"db"`
	TLS                 TLS            `json:"tls"`
	Actors              []Actor        `json:"actors"`
	Workers             []Registration `json:"workers"`
	Telegram            []Telegram     `json:"telegram"`
	OfflineAfterSeconds int            `json:"offlineAfterSeconds"`
}

type PG struct {
	Host          string `json:"host"`
	Port          int    `json:"port"`
	User          string `json:"user"`
	Database      string `json:"database"`
	PassFile      string `json:"passFile"`
	RootCert      string `json:"rootCert,omitempty"`
	Isolated      bool   `json:"isolated,omitempty"`
	RequiredTable string `json:"requiredTable,omitempty"`
}
type Source struct {
	Ref           string   `json:"ref"`
	Kind          string   `json:"kind"`
	Path          string   `json:"path,omitempty"`
	Postgres      *PG      `json:"postgres,omitempty"`
	RequiredFiles []string `json:"requiredFiles,omitempty"`
}
type Repository struct {
	Ref          string            `json:"ref"`
	ID           string            `json:"id"`
	Location     string            `json:"location"`
	PasswordFile string            `json:"passwordFile"`
	SecretFiles  map[string]string `json:"secretFiles,omitempty"`
	Protection   string            `json:"protection"`
	CACert       string            `json:"caCert,omitempty"`
}
type Destination struct {
	model.Target
	Root     string `json:"root"`
	Postgres *PG    `json:"postgres,omitempty"`
}
type Rule struct {
	SourceRef       string   `json:"sourceRef"`
	RepositoryRef   string   `json:"repositoryRef"`
	TargetRefs      []string `json:"targetRefs"`
	RetentionRef    string   `json:"retentionRef"`
	MinInterval     string   `json:"minInterval"`
	MinTestInterval string   `json:"minTestInterval"`
	MaxBytes        uint64   `json:"maxBytes,omitempty"`
	RestoreOnly     bool     `json:"restoreOnly,omitempty"`
	MonitorFile     string   `json:"monitorFile,omitempty"`
}
type Worker struct {
	ID             string        `json:"id"`
	Project        string        `json:"project"`
	URL            string        `json:"url"`
	DB             string        `json:"db"`
	TLS            TLS           `json:"tls"`
	PollSeconds    int           `json:"pollSeconds"`
	TimeoutSeconds int           `json:"timeoutSeconds"`
	Sources        []Source      `json:"sources"`
	Repositories   []Repository  `json:"repositories"`
	Targets        []Destination `json:"targets"`
	Rules          []Rule        `json:"rules"`
}

func Hash(data []byte) string { v := sha256.Sum256(data); return hex.EncodeToString(v[:]) }
func Decode(r io.Reader, dst any) error {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return err
	}
	if d.Decode(&struct{}{}) != io.EOF {
		return errors.New("expected one JSON document")
	}
	return nil
}

func Load(path string, dst any) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return err
	}
	if err = Decode(bytes.NewReader(data), dst); err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	root := filepath.Dir(abs)
	resolve := func(p *string) {
		if *p != "" && !filepath.IsAbs(*p) {
			*p = filepath.Join(root, *p)
		}
	}
	tlsPaths := func(t *TLS) { resolve(&t.CAFile); resolve(&t.CertFile); resolve(&t.KeyFile) }
	pgPaths := func(p *PG) {
		if p != nil {
			resolve(&p.PassFile)
			resolve(&p.RootCert)
		}
	}
	switch c := dst.(type) {
	case *Hub:
		resolve(&c.DB)
		resolve(&c.ProjectsDir)
		tlsPaths(&c.TLS)
		if err := c.loadConnections(); err != nil {
			return err
		}
		for i := range c.Telegram {
			resolve(&c.Telegram[i].TokenFile)
		}
		return c.Validate()
	case *Client:
		resolve(&c.CAFile)
		resolve(&c.TokenFile)
		if !validURL(c.URL) || c.CAFile == "" || c.TokenFile == "" {
			return errors.New("invalid client config")
		}
	case *Worker:
		resolve(&c.DB)
		tlsPaths(&c.TLS)
		for i := range c.Sources {
			s := &c.Sources[i]
			resolve(&s.Path)
			pgPaths(s.Postgres)
		}
		for i := range c.Repositories {
			r := &c.Repositories[i]
			resolve(&r.PasswordFile)
			resolve(&r.CACert)
			if !strings.Contains(r.Location, ":") {
				resolve(&r.Location)
			}
			for k, p := range r.SecretFiles {
				resolve(&p)
				r.SecretFiles[k] = p
			}
		}
		for i := range c.Targets {
			t := &c.Targets[i]
			resolve(&t.Root)
			pgPaths(t.Postgres)
		}
		for i := range c.Rules {
			resolve(&c.Rules[i].MonitorFile)
		}
		return c.Validate()
	default:
		return errors.New("unknown config type")
	}
	return nil
}
func validURL(s string) bool {
	u, e := url.Parse(s)
	return e == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && u.Path == ""
}
func privateFile(path string, maxSize int64) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0177 != 0 || info.Size() > maxSize {
		return errors.New("secret must be a private regular file (0600 or 0400)")
	}
	return nil
}
func Secret(path string) (string, error) {
	if err := privateFile(path, 16384); err != nil {
		return "", err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("cannot read secret file")
	}
	s := strings.TrimRight(string(b), "\r\n")
	if s == "" || strings.ContainsAny(s, "\x00\r\n") {
		return "", errors.New("expected one nonempty line in secret file")
	}
	return s, nil
}

var chatID = regexp.MustCompile("^-?[0-9]{1,20}$")

func (h *Hub) Validate() error {
	if h.OfflineAfterSeconds == 0 {
		h.OfflineAfterSeconds = 120
	}
	if _, _, err := net.SplitHostPort(h.Listen); err != nil || h.OfflineAfterSeconds < 10 || h.OfflineAfterSeconds > 86400 || len(h.Actors) == 0 || !filepath.IsAbs(h.DB) {
		return errors.New("invalid Hub settings")
	}
	ids, hashes, profiles := map[string]bool{}, map[string]bool{}, map[string]bool{}
	valid := func(id, project, digest string) bool {
		if ids[id] || hashes[digest] || !model.Name(id) || !model.Name(project) || !model.Digest(digest) {
			return false
		}
		ids[id] = true
		hashes[digest] = true
		return true
	}
	for _, a := range h.Actors {
		if !valid(a.ID, a.Project, a.TokenHash) || !slices.Contains([]string{"viewer", "agent", "owner"}, a.Role) {
			return errors.New("invalid or duplicate actor")
		}
		seen := map[string]bool{a.Project: true}
		for _, project := range a.Projects {
			if seen[project] || !model.Name(project) {
				return errors.New("invalid or duplicate project grant")
			}
			seen[project] = true
		}
	}
	for _, w := range h.Workers {
		if !valid(w.ID, w.Project, w.Fingerprint) {
			return errors.New("invalid or duplicate worker")
		}
	}
	for _, p := range h.Telegram {
		_, err := time.LoadLocation(p.TimeZone)
		if err != nil || p.TimeZone == "" || p.SummaryHour < 0 || p.SummaryHour > 23 || !model.Name(p.ID) || !model.Name(p.Project) || profiles[p.Project] || !chatID.MatchString(p.ChatID) || !filepath.IsAbs(p.TokenFile) {
			return errors.New("invalid or duplicate Telegram profile")
		}
		profiles[p.Project] = true
	}
	return nil
}

// SFTP only accepts a preconfigured OpenSSH host alias. Authentication
// details and host pins belong to the service account, never to the URL.
var sftpPath = regexp.MustCompile("^sftp:[A-Za-z0-9][A-Za-z0-9._-]*:/[A-Za-z0-9._/-]+$")

func (r Repository) Backend() string {
	if filepath.IsAbs(r.Location) && filepath.Clean(r.Location) != "/" {
		return "local"
	}
	if sftpPath.MatchString(r.Location) {
		_, path, _ := strings.Cut(r.Location[5:], ":")
		if filepath.Clean(path) == path && path != "/" {
			return "sftp"
		}
	}
	for _, kind := range []string{"s3", "rest"} {
		prefix := kind + ":https://"
		if strings.HasPrefix(r.Location, prefix) {
			u, e := url.Parse(strings.TrimPrefix(r.Location, kind+":"))
			if e == nil && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" &&
				u.Path != "" && u.Path != "/" && filepath.Clean(u.Path) == strings.TrimSuffix(u.Path, "/") {
				return kind
			}
		}
	}
	return ""
}
func (r Repository) Validate() error {
	backend := r.Backend()
	if !model.Name(r.Ref) || !model.Digest(r.ID) || backend == "" || !filepath.IsAbs(r.PasswordFile) ||
		!slices.Contains([]string{"standard", "append-only", "versioned"}, r.Protection) ||
		r.Protection == "append-only" && backend != "rest" || r.Protection == "versioned" && backend != "s3" {
		return errors.New("repository requires a pinned ID, compatible backend and protection")
	}
	allowed := map[string][]string{"s3": {"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_DEFAULT_REGION"}, "rest": {"RESTIC_REST_USERNAME", "RESTIC_REST_PASSWORD"}}
	if keys := allowed[backend]; len(keys) > 0 && (r.SecretFiles[keys[0]] == "" || r.SecretFiles[keys[1]] == "") {
		return errors.New("missing repository credential files")
	}
	for k, path := range r.SecretFiles {
		if !slices.Contains(allowed[backend], k) || !filepath.IsAbs(path) {
			return errors.New("unapproved repository environment field")
		}
	}
	return nil
}
func (w Worker) Source(ref string) Source {
	for _, v := range w.Sources {
		if v.Ref == ref {
			return v
		}
	}
	return Source{}
}
func (w Worker) Repository(ref string) Repository {
	for _, v := range w.Repositories {
		if v.Ref == ref {
			return v
		}
	}
	return Repository{}
}
func (w Worker) Destination(ref string) Destination {
	for _, v := range w.Targets {
		if v.Ref == ref {
			return v
		}
	}
	return Destination{}
}
func (w Worker) Rule(src, repo string) Rule {
	for _, v := range w.Rules {
		if v.SourceRef == src && v.RepositoryRef == repo {
			return v
		}
	}
	return Rule{}
}
func (w Worker) Inventory() model.Inventory {
	inv := model.Inventory{WorkerID: w.ID, Project: w.Project, Grants: []model.Grant{}}
	for _, rule := range w.Rules {
		src := w.Source(rule.SourceRef)
		repo := w.Repository(rule.RepositoryRef)
		g := model.Grant{SourceRef: src.Ref, SourceKind: src.Kind, RepositoryRef: repo.Ref, RepositoryID: repo.ID,
			Backend: repo.Backend(), Protection: repo.Protection, RetentionRef: rule.RetentionRef,
			MinInterval: rule.MinInterval, MinTestInterval: rule.MinTestInterval, MaxBytes: rule.MaxBytes,
			RestoreOnly: rule.RestoreOnly, Monitored: rule.MonitorFile != "", Targets: []model.Target{}}
		for _, ref := range rule.TargetRefs {
			g.Targets = append(g.Targets, w.Destination(ref).Target)
		}
		inv.Grants = append(inv.Grants, g)
	}
	return inv
}

var ident = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_-]{0,62}$")

func validPG(p *PG, target bool) bool {
	if p == nil || p.Host == "" || p.Host[0] == '-' || strings.ContainsAny(p.Host, ",= \t\n") || !ident.MatchString(p.User) || !ident.MatchString(p.Database) || p.Port < 1 || p.Port > 65535 || !filepath.IsAbs(p.PassFile) || target && !p.Isolated {
		return false
	}
	if p.RequiredTable != "" && !ident.MatchString(p.RequiredTable) {
		return false
	}
	return filepath.IsAbs(p.Host) || p.Host == "127.0.0.1" || p.Host == "::1" || filepath.IsAbs(p.RootCert)
}

// PlanDigest identifies the desired state, not mutable receipt metadata.
func PlanDigest(p model.Plan) string {
	b, _ := json.Marshal(struct {
		model.Policy
		WorkerID, SourceKind, RepositoryID string
		Revision                           int
	}{p.Policy, p.WorkerID, p.SourceKind, p.RepositoryID, p.Revision})
	return Hash(b)
}

func (w *Worker) Validate() error {
	if len(w.Rules) > model.MaxGrants {
		return fmt.Errorf("too many worker rules (maximum %d)", model.MaxGrants)
	}
	if w.PollSeconds == 0 {
		w.PollSeconds = 10
	}
	if w.TimeoutSeconds == 0 {
		w.TimeoutSeconds = 3600
	}
	if !validURL(w.URL) || !model.Name(w.ID) || !model.Name(w.Project) || !filepath.IsAbs(w.DB) || w.PollSeconds < 1 || w.PollSeconds > 300 || w.TimeoutSeconds < 5 || w.TimeoutSeconds > 86400 {
		return errors.New("invalid worker settings")
	}
	seen := map[string]bool{}
	unique := func(kind, ref string) bool {
		k := kind + ref
		if !model.Name(ref) || seen[k] {
			return false
		}
		seen[k] = true
		return true
	}
	private := []string{w.DB, w.TLS.KeyFile}
	dirs := []string{}
	for _, s := range w.Sources {
		if !unique("source:", s.Ref) || s.Kind != "files" && s.Kind != "postgres" {
			return errors.New("invalid source")
		}
		if s.Path != "" {
			if s.Kind != "files" {
				return errors.New("only file sources have paths")
			}
			dirs = append(dirs, s.Path)
		}
		if s.Postgres != nil {
			if s.Kind != "postgres" || !validPG(s.Postgres, false) {
				return errors.New("invalid postgres source")
			}
			private = append(private, s.Postgres.PassFile)
		}
		for _, p := range s.RequiredFiles {
			if !filepath.IsLocal(p) || p == "." {
				return errors.New("invalid required file")
			}
		}
	}
	for _, r := range w.Repositories {
		if !unique("repo:", r.Ref) {
			return errors.New("invalid repository name")
		}
		if e := r.Validate(); e != nil {
			return e
		}
		if r.Backend() == "local" {
			dirs = append(dirs, r.Location)
		}
		private = append(private, r.PasswordFile)
		for _, p := range r.SecretFiles {
			private = append(private, p)
		}
	}
	for _, d := range w.Targets {
		if !unique("target:", d.Ref) || !filepath.IsAbs(d.Root) || d.Purpose != "test" && d.Purpose != "recovery" {
			return errors.New("invalid restore destination")
		}
		dirs = append(dirs, d.Root)
		if d.Postgres != nil {
			if !validPG(d.Postgres, true) {
				return errors.New("postgres restore requires an isolated server")
			}
			for _, s := range w.Sources {
				if p := s.Postgres; p != nil && p.Host == d.Postgres.Host && p.Port == d.Postgres.Port {
					return errors.New("restore destination points to source cluster")
				}
			}
			private = append(private, d.Postgres.PassFile)
		}
	}
	inv := w.Inventory()
	if data, err := json.Marshal(inv); err != nil || len(data) > model.MaxInventoryBytes {
		return fmt.Errorf("worker inventory exceeds %d bytes", model.MaxInventoryBytes)
	}
	for i, rule := range w.Rules {
		if !inv.Grants[i].Valid() || !unique("rule:"+rule.SourceRef+"/", rule.RepositoryRef) {
			return errors.New("invalid rule or unknown resource")
		}
		src := w.Source(rule.SourceRef)
		if !rule.RestoreOnly && src.Path == "" && src.Postgres == nil {
			return errors.New("source has no local binding")
		}
		for _, ref := range rule.TargetRefs {
			if (w.Destination(ref).Postgres != nil) != (src.Kind == "postgres") {
				return errors.New("incompatible restore destination")
			}
		}
		private = append(private, rule.MonitorFile)
	}
	return separate(dirs, private)
}

// Resolve symlinks on the existing prefix even if a volume, database or
// credential has not been created yet. Fail closed on dangling symlinks.
func canonical(path string) (string, error) {
	p := filepath.Clean(path)
	tail := ""
	for {
		_, err := os.Lstat(p)
		if err == nil {
			base, err := filepath.EvalSymlinks(p)
			if err != nil {
				return "", errors.New("invalid link in resource path")
			}
			return filepath.Join(base, tail), nil
		}
		if !os.IsNotExist(err) || p == filepath.Dir(p) {
			return "", errors.New("cannot inspect resource path")
		}
		tail = filepath.Join(filepath.Base(p), tail)
		p = filepath.Dir(p)
	}
}

func separate(dirs, private []string) error {
	paths := make(map[string]string, len(dirs)+len(private))
	for _, p := range slices.Concat(dirs, private) {
		if p == "" {
			continue
		}
		v, err := canonical(p)
		if err != nil {
			return err
		}
		paths[p] = v
	}
	in := func(a, b string) bool { return a == b || strings.HasPrefix(a, b+string(filepath.Separator)) }
	for i, d := range dirs {
		p := paths[d]
		if !filepath.IsAbs(d) || p == "/" {
			return errors.New("dedicated absolute directory required")
		}
		for _, other := range dirs[i+1:] {
			q := paths[other]
			if in(p, q) || in(q, p) {
				return errors.New("source, repository and target directories must be disjoint")
			}
		}
		for _, secret := range private {
			if secret != "" && in(paths[secret], p) {
				return errors.New("resource overlaps a secret or state file")
			}
		}
	}
	return nil
}
