// Package engine runs only locally configured operations. It never returns a
// subprocess error verbatim: command output can contain credentials and paths.
package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/notify"
)

type Engine struct {
	Config  config.Worker
	Monitor notify.Client
}
type issue string

func (e issue) Error() string { return string(e) }

const (
	notAllowed      issue = "NOT_ALLOWED"
	wrongRepo       issue = "REPOSITORY_MISMATCH"
	invalidSnapshot issue = "INVALID_SNAPSHOT"
)

func safeEnv() []string {
	// Do not inherit RESTIC_PASSWORD_COMMAND, PGOPTIONS, proxy settings or
	// credentials for unrelated services from the parent process.
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LANG=C", "TZ=UTC"}
}

func encodeFailure(r *model.Run, err error) {
	var reason issue
	if !errors.As(err, &reason) {
		reason = "EXECUTION_FAILED"
	}
	state := "failed"
	switch reason {
	case "INCOMPLETE_SNAPSHOT":
		state = "partial"
		r.Retryable = r.Kind == "backup"
	case "OUTCOME_UNKNOWN":
		state = "unknown"
	case "REPOSITORY_LOCKED", "REPOSITORY_UNAVAILABLE", "NETWORK", "SOURCE_UNAVAILABLE", "STORAGE_FULL", "EXPORT_FAILED":
		r.Retryable = r.Kind == "backup" || r.Kind == "verify"
	}
	r.Finish(state, string(reason), time.Now().UTC())
}

func (e Engine) Execute(ctx context.Context, r model.Run) model.Run {
	result, _ := e.ExecuteObserved(ctx, r, nil, nil)
	return result
}

// The worker supplies its trusted baseline for this run only, never via the API.
func (e Engine) ExecuteObserved(ctx context.Context, r model.Run, assess func(model.Run) string, progress func(model.Progress)) (model.Run, []string) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(e.Config.TimeoutSeconds)*time.Second)
	defer cancel()
	var output io.Writer
	if progress != nil {
		output = &progressWriter{id: r.ID, report: progress}
	}
	var ids []string
	err := e.perform(ctx, &r, output)
	if err == nil && r.Kind == "verify" {
		ids, err = catalog(ctx, e.Config.Repository(r.RepositoryRef), r, e.Config.Source(r.SourceRef).Kind)
		if err != nil {
			err = issue("CATALOG_READ_FAILED")
		}
	}
	if err != nil {
		encodeFailure(&r, err)
		return r, nil
	}
	r.Finish("succeeded", "", time.Now().UTC())
	if r.Full() && r.Origin == nil && assess != nil {
		r.ReviewReason = assess(r)
	}
	if r.Trusted() && r.Origin == nil {
		if path := e.Config.Rule(r.SourceRef, r.RepositoryRef).MonitorFile; path != "" {
			addr, err := config.Secret(path)
			r.MonitorFailed = err != nil || e.Monitor.Signal(ctx, addr) != nil
		}
	}
	return r, ids
}

func (e Engine) perform(ctx context.Context, r *model.Run, output io.Writer) error {
	c := e.Config
	if c.Validate() != nil || c.ID != r.WorkerID || c.Project != r.Project || !model.RunID(r.ID) || !model.Name(r.Policy) {
		return notAllowed
	}
	repo := c.Repository(r.RepositoryRef)
	rule := c.Rule(r.SourceRef, r.RepositoryRef)
	src := c.Source(r.SourceRef)
	if src.Ref == "" || rule.SourceRef == "" || repo.ID != r.RepositoryID || r.Kind != "backup" && r.Origin != nil || !rule.RestoreOnly && rule.ReplicaOf != r.ReplicaOf {
		return notAllowed
	}
	if r.ExpiresAt != nil && !time.Now().Before(*r.ExpiresAt) {
		return issue("EXPIRED")
	}
	if err := pin(ctx, repo); err != nil {
		return err
	}
	switch r.Kind {
	case "backup":
		if rule.RestoreOnly || r.TargetRef != "" || r.SnapshotID != "" {
			return notAllowed
		}
		if rule.ReplicaOf != "" {
			return e.replicate(ctx, repo, rule, r, src.Kind, output)
		}
		if r.Origin != nil || r.Trigger == "replica" {
			return notAllowed
		}
		return backup(ctx, repo, src, r, rule.MaxBytes, output)
	case "verify":
		if rule.RestoreOnly {
			return notAllowed
		}
		_, err := resticTo(ctx, repo, "", output, "check", "--read-data")
		return err
	case "test", "restore":
		target := c.Destination(r.TargetRef)
		if !slices.Contains(rule.TargetRefs, r.TargetRef) || target.Purpose == "" || (target.Purpose == "test") != (r.Kind == "test") {
			return notAllowed
		}
		if err := snapshot(ctx, repo, r, src.Kind); err != nil {
			return err
		}
		if r.ExpiresAt != nil && !time.Now().Before(*r.ExpiresAt) {
			return issue("EXPIRED")
		}
		return restore(ctx, repo, src, target, r, output)
	default:
		return notAllowed
	}
}

func pin(ctx context.Context, repo config.Repository) error {
	data, err := restic(ctx, repo, "", "cat", "config")
	if err != nil {
		return err
	}
	var cfg struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(data, &cfg) != nil || cfg.ID != repo.ID {
		return wrongRepo
	}
	return nil
}

// A bounded tail keeps the final JSON summary, not progress data or paths.
type tail struct{ b []byte }

func (w *tail) Write(p []byte) (int, error) {
	n := len(p)
	const maxLen = 1 << 20
	if n > maxLen {
		p = p[n-maxLen:]
	}
	if drop := len(w.b) + len(p) - maxLen; drop > 0 {
		w.b = w.b[drop:]
	}
	w.b = append(w.b, p...)
	return n, nil
}
func restic(ctx context.Context, repo config.Repository, dir string, args ...string) ([]byte, error) {
	return resticTo(ctx, repo, dir, nil, args...)
}
func resticTo(ctx context.Context, repo config.Repository, dir string, output io.Writer, args ...string) ([]byte, error) {
	return resticFrom(ctx, repo, nil, dir, output, args...)
}
func resticFrom(ctx context.Context, repo config.Repository, from *config.Repository, dir string, output io.Writer, args ...string) ([]byte, error) {
	if _, err := config.Secret(repo.PasswordFile); err != nil {
		return nil, issue("INVALID_CREDENTIALS")
	}
	env := append(safeEnv(), "RESTIC_REPOSITORY="+repo.Location, "RESTIC_PASSWORD_FILE="+repo.PasswordFile)
	if repo.CACert != "" {
		env = append(env, "RESTIC_CACERT="+repo.CACert)
	}
	repos := []config.Repository{repo}
	if from != nil {
		if _, err := config.Secret(from.PasswordFile); err != nil {
			return nil, issue("INVALID_CREDENTIALS")
		}
		env = append(env, "RESTIC_FROM_REPOSITORY="+from.Location, "RESTIC_FROM_PASSWORD_FILE="+from.PasswordFile)
		if repo.CACert == "" && from.CACert != "" {
			env = append(env, "RESTIC_CACERT="+from.CACert)
		}
		repos = append(repos, *from)
	}
	for _, item := range repos {
		for k, path := range item.SecretFiles {
			s, err := config.Secret(path)
			if err != nil {
				return nil, issue("INVALID_CREDENTIALS")
			}
			env = append(env, k+"="+s)
		}
	}
	base := []string{"--json", "--no-cache", "--retry-lock", "5s"}
	if repo.Backend() == "sftp" || from != nil && from.Backend() == "sftp" {
		base = append(base, "-o", "sftp.args=-oBatchMode=yes -oStrictHostKeyChecking=yes")
	}
	cmd := exec.CommandContext(ctx, "restic", append(base, args...)...)
	cmd.Dir = dir
	cmd.Env = env
	var out, diagnostics tail
	cmd.Stdout = &out
	if output != nil {
		cmd.Stdout = io.MultiWriter(&out, output)
	}
	cmd.Stderr = &diagnostics
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if err == nil {
		return out.b, nil
	}
	if ctx.Err() != nil {
		return nil, issue("OUTCOME_UNKNOWN")
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return nil, issue("RESTIC_START_FAILED")
	}
	switch exit.ExitCode() {
	case 3:
		return out.b, issue("INCOMPLETE_SNAPSHOT")
	case 10:
		return nil, issue("REPOSITORY_UNAVAILABLE")
	case 11:
		return nil, issue("REPOSITORY_LOCKED")
	case 12:
		return nil, issue("INVALID_CREDENTIALS")
	}
	if bytes.Contains(bytes.ToLower(diagnostics.b), []byte("no space left on device")) {
		return nil, issue("STORAGE_FULL")
	}
	if args[0] == "check" {
		return nil, issue("INTEGRITY_CHECK_FAILED")
	}
	if args[0] == "cat" {
		return nil, issue("REPOSITORY_UNAVAILABLE")
	}
	return nil, issue("RESTIC_FAILED")
}

func existsDir(path string) bool { fi, err := os.Lstat(path); return err == nil && fi.IsDir() }
func checkFiles(root string, required []string) error {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return issue("INVALID_DIRECTORY")
	}
	defer dir.Close()
	for _, path := range required {
		info, err := dir.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return issue("REQUIRED_FILE_MISSING")
		}
	}
	return nil
}

// This is a logical source limit. A hard storage quota is the responsibility
// of the repository, especially if a live source changes during the scan.
func withinLimit(ctx context.Context, path string, limit uint64) error {
	if limit == 0 {
		return nil
	}
	dir, err := os.OpenRoot(path)
	if err != nil {
		return issue("SOURCE_UNAVAILABLE")
	}
	defer dir.Close()
	return fs.WalkDir(dir.FS(), ".", func(_ string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil || err != nil {
			return issue("SOURCE_UNAVAILABLE")
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return issue("SOURCE_UNAVAILABLE")
		}
		sz := uint64(info.Size())
		if sz > limit {
			return issue("BACKUP_TOO_LARGE")
		}
		limit -= sz
		return nil
	})
}

func backup(ctx context.Context, repo config.Repository, src config.Source, r *model.Run, maxBytes uint64, output io.Writer) (result error) {
	args := []string{"backup", "--host", r.WorkerID}
	for _, tag := range append(r.Tags(), r.RunTag(), "bh-kind="+src.Kind, "bh-format=1") {
		args = append(args, "--tag", tag)
	}
	dir := src.Path
	at := time.Now().UTC()
	r.DataAt = &at
	if src.Kind == "postgres" {
		var err error
		dir, err = os.MkdirTemp("", "bh-dump-")
		if err != nil {
			return issue("NO_STAGING_DIRECTORY")
		}
		defer cleanup(dir, &result)
		if err = exportDB(ctx, src.Postgres, dir); err != nil {
			return err
		}
	} else {
		if !existsDir(dir) {
			return issue("SOURCE_UNAVAILABLE")
		}
		if err := checkFiles(dir, src.RequiredFiles); err != nil {
			return err
		}
	}
	// Relative paths make the snapshot independent of the original host's layout.
	if err := withinLimit(ctx, dir, maxBytes); err != nil {
		return err
	}
	data, err := resticTo(ctx, repo, dir, output, append(args, "--", ".")...)
	if err != nil {
		return err
	}
	var summary struct {
		Type  string `json:"message_type"`
		ID    string `json:"snapshot_id"`
		Files uint64 `json:"total_files_processed"`
		Bytes uint64 `json:"total_bytes_processed"`
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		if json.Unmarshal(scanner.Bytes(), &summary) == nil && summary.Type == "summary" && model.Digest(summary.ID) {
			r.SnapshotID = summary.ID
			r.Files = summary.Files
			r.Bytes = summary.Bytes
			if maxBytes > 0 && r.Bytes > maxBytes {
				return issue("BACKUP_TOO_LARGE")
			}
			if r.Files == 0 {
				return issue("EMPTY_SNAPSHOT")
			}
			if err := snapshot(ctx, repo, r, src.Kind); err != nil {
				return issue("OUTCOME_UNKNOWN")
			}
			return nil
		}
	}
	return issue("OUTCOME_UNKNOWN")
}

type metadata struct {
	ID   string   `json:"id"`
	Tags []string `json:"tags"`
}

func snapshot(ctx context.Context, repo config.Repository, r *model.Run, sourceKind string) error {
	if !model.Digest(r.SnapshotID) {
		return invalidSnapshot
	}
	data, err := restic(ctx, repo, "", "snapshots", r.SnapshotID)
	if err != nil {
		return err
	}
	var results []metadata
	if json.Unmarshal(data, &results) != nil || len(results) != 1 || results[0].ID != r.SnapshotID {
		return invalidSnapshot
	}
	tags := append(r.Tags(), "bh-kind="+sourceKind, "bh-format=1")
	if r.Kind == "backup" {
		tags = append(tags, r.RunTag())
	}
	for _, tag := range tags {
		if !slices.Contains(results[0].Tags, tag) {
			return invalidSnapshot
		}
	}
	return nil
}

// Reconcile never promotes an interrupted process to success. The encrypted
// snapshot can exist even if its source was only partially readable.
func (e Engine) Reconcile(ctx context.Context, r model.Run) model.Run {
	r.Finish("unknown", "OUTCOME_UNKNOWN", time.Now().UTC())
	if r.Kind != "backup" {
		return r
	}
	repo := e.Config.Repository(r.RepositoryRef)
	if repo.ID != r.RepositoryID || pin(ctx, repo) != nil {
		return r
	}
	data, err := restic(ctx, repo, "", "snapshots", "--tag", r.RunTag())
	var results []metadata
	if err == nil && json.Unmarshal(data, &results) == nil && len(results) == 1 && model.Digest(results[0].ID) {
		r.SnapshotID = results[0].ID
		r.Code = "SNAPSHOT_NEEDS_REVIEW"
	}
	return r
}

func cleanup(path string, result *error) {
	if err := os.RemoveAll(path); err != nil {
		*result = issue("STAGING_CLEANUP_FAILED")
	}
}

func restore(ctx context.Context, repo config.Repository, src config.Source, dst config.Destination, r *model.Run, output io.Writer) (result error) {
	if !existsDir(dst.Root) {
		return issue("TARGET_UNAVAILABLE")
	}
	// Reserve a never-before-used directory. It cannot be chosen by the caller.
	path := filepath.Join(dst.Root, r.ID)
	if err := os.Mkdir(path, 0700); err != nil {
		if os.IsExist(err) {
			return issue("TARGET_NOT_EMPTY")
		}
		return issue("TARGET_UNAVAILABLE")
	}
	if dst.Purpose == "test" || src.Kind == "postgres" {
		defer cleanup(path, &result)
	}
	if _, err := resticTo(ctx, repo, "", output, "restore", r.SnapshotID, "--target", path, "--verify", "--overwrite", "never"); err != nil {
		return err
	}
	if src.Kind == "postgres" {
		return importDB(ctx, dst, r, path)
	}
	if err := checkFiles(path, src.RequiredFiles); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return issue("RESTORE_CHECK_FAILED")
	}
	defer f.Close()
	if _, err = f.Readdirnames(1); err != nil {
		return issue("RESTORE_CHECK_FAILED")
	}
	return nil
}

// CheckVersion is called once at startup, before accepting work.
func CheckVersion(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "restic", "version")
	cmd.Env = safeEnv()
	var out tail
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if cmd.Run() != nil || !strings.HasPrefix(string(out.b), "restic 0.20.0 ") {
		return errors.New("restic 0.20.0 required on worker PATH")
	}
	return nil
}
