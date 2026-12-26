package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/kravtandr/backup-hub/internal/client"
	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/engine"
	"github.com/kravtandr/backup-hub/internal/hub"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/notify"
	"github.com/kravtandr/backup-hub/internal/store"
	"github.com/kravtandr/backup-hub/internal/worker"
	"github.com/kravtandr/backup-hub/web"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const usage = `backup-hub — encrypted backups and isolated restores

  demo [--port 8787]                         disposable loopback-only demo
  init --dir DIR [--host HOST] [--port 8443] [--project ID] [--worker ID]
  init-containers --dir DIR [--port 8443] [--project ID] [--worker ID]  new private Compose/k3s example
  project-init --authority DIR --dir NEW_DIR --url HTTPS_URL --project ID --worker ID --agent ID [--owner ID]
  enroll --authority DIR --dir NEW_DIR --url HTTPS_URL --project ID --worker ID
  doctor --config FILE [--probe]              local Hub/worker checks; probe worker mTLS and repository IDs
  export-state --config hub.json --dir NEW_DIR    local snapshot of Hub metadata
  hub --config hub.json                      HTTPS control plane
  worker --config worker.json                outbound mTLS worker
  mcp --config client.json                   stdio server
  ctl --config client.json [--project ID] COMMAND  JSON CLI

Commands:
  projects | summary | reliability | status | capabilities | policies | incidents [BEFORE_ID] | audit
  project-preview FILE | project-apply FILE EXPECTED_REVISION  (FILE may be -)
  snapshots [POLICY [BEFORE_RUN]] | runs [POLICY [BEFORE_RUN]] | run ID | incident ID
  policy-preview FILE | policy-apply FILE PREVIEW_TOKEN  (FILE may be -)
  backup POLICY IDEMPOTENCY_KEY | verify POLICY IDEMPOTENCY_KEY
  restore-preview POLICY SNAPSHOT_ID WORKER TARGET | restore PLAN_ID [REVIEWED_RUN_ID]
  notify-test PROFILE_ID  (owner only, sends an external message)
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil && !errors.Is(err, context.Canceled) {
		var apiErr model.APIError
		if errors.As(err, &apiErr) {
			_ = json.NewEncoder(os.Stderr).Encode(apiErr)
		} else {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
}
func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		_, err := fmt.Fprint(out, usage)
		return err
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	if args[0] == "export-state" {
		path := fs.String("config", "", "local Hub configuration")
		dir := fs.String("dir", "", "new private directory")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New(usage)
		}
		if err := exportState(ctx, *path, *dir); err != nil {
			return err
		}
		_, err := fmt.Fprintln(out, "SQLite quick_check OK. Protect the export and retain credentials separately.")
		return err
	}
	if args[0] == "demo" {
		port := fs.Int("port", 8787, "loopback port")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("unexpected demo arguments")
		}
		return demo(ctx, *port, out)
	}
	if args[0] == "project-init" {
		dir := fs.String("dir", "", "new project directory")
		ca := fs.String("authority", "", "offline issuing directory")
		url := fs.String("url", "", "Hub https://host:port")
		project := fs.String("project", "", "new project ID")
		worker := fs.String("worker", "", "unique worker ID")
		agent := fs.String("agent", "", "unique agent ID")
		owner := fs.String("owner", "owner", "existing Hub owner ID")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *dir == "" || *ca == "" || fs.NArg() != 0 {
			return errors.New(usage)
		}
		if err := config.InitProject(*ca, *dir, *url, *project, *worker, *agent, *owner); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(map[string]string{
			"project": *project, "registration": *project + ".json", "worker": "worker/worker.json", "agent": "agent/client.json",
		})
	}
	if args[0] == "init-containers" {
		dir := fs.String("dir", "", "new private directory")
		port := fs.Int("port", 8443, "operator's loopback port")
		project := fs.String("project", "studio", "project ID")
		workerID := fs.String("worker", "worker-one", "worker ID")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *dir == "" || fs.NArg() != 0 {
			return errors.New(usage)
		}
		return initContainers(ctx, *dir, *port, *project, *workerID)
	}
	if args[0] == "init" || args[0] == "enroll" {
		dir := fs.String("dir", "", "new directory to create")
		project := fs.String("project", "studio", "project ID")
		workerID := fs.String("worker", "worker-one", "worker ID")
		host := fs.String("host", "127.0.0.1", "DNS name or IP for TLS")
		port := fs.Int("port", 8443, "Hub API port")
		ca := fs.String("authority", "", "offline issuing directory")
		endpoint := fs.String("url", "", "Hub https://host:port")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *dir == "" || fs.NArg() != 0 {
			return errors.New("provide --dir for a fresh directory")
		}
		if args[0] == "enroll" {
			if *ca == "" || *endpoint == "" {
				return errors.New("--authority and --url are required")
			}
			reg, err := config.Register(*ca, *dir, *project, *workerID, *endpoint)
			if err != nil {
				return err
			}
			return json.NewEncoder(out).Encode(reg)
		}
		if err := config.Init(*dir, *host, *port, *project, *workerID); err != nil {
			return err
		}
		_, err := fmt.Fprintln(out, "Created private configuration in", *dir, ". Keep authority offline. Review worker rules and Hub listen address before starting.")
		return err
	}
	path := fs.String("config", "", "configuration file")
	var project string
	var probe bool
	if args[0] == "doctor" {
		fs.BoolVar(&probe, "probe", false, "read-only worker connectivity checks")
	}
	if args[0] == "ctl" {
		fs.StringVar(&project, "project", "", "project ID for this request (required for multi-project access)")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *path == "" || args[0] != "ctl" && fs.NArg() != 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "doctor":
		return doctor(ctx, *path, probe, out)
	case "hub":
		var cfg config.Hub
		if err := config.Load(*path, &cfg); err != nil {
			return err
		}
		ln, err := net.Listen("tcp", cfg.Listen)
		if err != nil {
			return err
		}
		defer ln.Close()
		return serveHub(ctx, cfg, ln, *path)
	case "worker":
		var cfg config.Worker
		if err := config.Load(*path, &cfg); err != nil {
			return err
		}
		return serveWorker(ctx, cfg)
	case "ctl", "mcp":
		var cfg config.Client
		if err := config.Load(*path, &cfg); err != nil {
			return err
		}
		cl, err := client.New(cfg)
		if err != nil {
			return err
		}
		if args[0] == "mcp" {
			return cl.MCP().Run(ctx, &mcp.StdioTransport{})
		}
		return ctl(ctx, cl, project, fs.Args(), out)
	default:
		return errors.New(usage)
	}
}

func ctl(ctx context.Context, c *client.Client, project string, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	a := client.Args{Project: project}
	command := args[0]
	switch command {
	case "incidents":
		if len(args) > 2 {
			return errors.New(usage)
		}
		if len(args) == 2 {
			a.Before = args[1]
		}
	case "projects", "reliability", "summary", "status", "capabilities", "policies", "audit":
		if len(args) != 1 {
			return errors.New(usage)
		}
	case "snapshots", "runs":
		if len(args) > 3 {
			return errors.New(usage)
		}
		if len(args) >= 2 {
			a.Name = args[1]
		}
		if len(args) == 3 {
			a.Before = args[2]
		}
	case "restore":
		if len(args) != 2 && len(args) != 3 {
			return errors.New(usage)
		}
		a.ID = args[1]
		if len(args) == 3 {
			a.ReviewedRunID = args[2]
		}
	case "incident", "run", "notify-test":
		if len(args) != 2 {
			return errors.New(usage)
		}
		a.ID = args[1]
	case "backup", "verify":
		if len(args) != 3 {
			return errors.New(usage)
		}
		a.Name = args[1]
		a.Key = args[2]
	case "policy-preview", "policy-apply", "project-preview", "project-apply":
		apply := command == "policy-apply" || command == "project-apply"
		if !apply && len(args) != 2 || apply && len(args) != 3 {
			return errors.New(usage)
		}
		var dst any = &a.Policy
		if command == "project-preview" || command == "project-apply" {
			dst = &a.Manifest
			if apply {
				a.ManifestRevision = args[2]
			}
		} else if apply {
			a.PreviewToken = args[2]
		}
		input := os.Stdin
		if args[1] != "-" {
			var err error
			input, err = os.Open(args[1])
			if err != nil {
				return err
			}
			defer input.Close()
		}
		if err := config.Decode(input, dst); err != nil {
			return errors.New("invalid backup declaration")
		}
	case "restore-preview":
		if len(args) != 5 {
			return errors.New(usage)
		}
		a.Restore = model.RestoreRequest{Policy: args[1], SnapshotID: args[2], WorkerID: args[3], TargetRef: args[4]}
	default:
		return errors.New(usage)
	}
	b, err := c.Do(ctx, command, a)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err = json.Indent(&buf, b, "", "  "); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, buf.String())
	return err
}

func server(handler http.Handler) *http.Server {
	return &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
}

func serveHub(ctx context.Context, c config.Hub, ln net.Listener, configPath string) error {
	db, err := store.Open(c.DB)
	if err != nil {
		return err
	}
	defer db.Close()
	h := &hub.Hub{Config: c, DB: db}
	if c.AutoExport != nil {
		child, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for child.Err() == nil {
				if err := automaticExport(child, h, configPath); err != nil && child.Err() == nil {
					slog.Error("automatic state export failed")
				}
				select {
				case <-child.Done():
					return
				case <-time.After(time.Minute):
				}
			}
		}()
		defer func() { cancel(); <-done }()
	}
	return runPanel(ctx, h, ln)
}

func runPanel(ctx context.Context, h *hub.Hub, ln net.Listener) error {
	tlsCfg, err := h.Config.TLS.Server()
	if err != nil {
		return err
	}
	// Never publish the previous certificate after a rotation. The leaf is
	// still observable if server and client certificates use different roots.
	expiry, err := h.Config.TLS.Identity("")
	if err != nil && tlsCfg.Certificates[0].Leaf != nil {
		expiry = tlsCfg.Certificates[0].Leaf.NotAfter
	}
	if err := h.DB.Within(func(tx *store.Tx) error {
		if expiry.IsZero() {
			tx.Delete("maintenance", "server-expiry")
		} else {
			tx.Put("maintenance", "server-expiry", expiry)
		}
		return nil
	}); err != nil {
		return err
	}
	srv := server(h.Handler(web.Bundle()))
	srv.TLSConfig = tlsCfg
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		var inspected time.Time
		for {
			if time.Since(inspected) >= 10*time.Second {
				if err := h.Inspect(); err != nil {
					slog.Error("monitor inspection failed", "error", err)
				}
				inspected = time.Now()
			}
			if err := h.Deliver(ctx, notify.Client{}); err != nil && !errors.Is(err, context.Canceled) {
				slog.Error("delivery state unavailable", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	defer func() { cancel(); <-done }()
	return serve(ctx, srv, ln, true)
}

func serve(ctx context.Context, srv *http.Server, ln net.Listener, secure bool) error {
	finished := make(chan struct{})
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		select {
		case <-ctx.Done():
			stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if srv.Shutdown(stopCtx) != nil {
				_ = srv.Close()
			}
		case <-finished:
		}
	}()
	// Serve returns as soon as Shutdown closes the listener. Keep the DB
	// and sandbox alive while the last handlers finish their transactions.
	defer func() { close(finished); <-drained }()
	slog.Info("listening", "address", ln.Addr().String(), "tls", secure)
	var err error
	if secure {
		err = srv.ServeTLS(ln, "", "")
	} else {
		err = srv.Serve(ln)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func serveWorker(ctx context.Context, c config.Worker) error {
	if err := engine.CheckVersion(ctx); err != nil {
		return err
	}
	if err := c.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.DB), 0700); err != nil {
		return err
	}
	tr, err := c.TLS.HTTPClient()
	if err != nil {
		return err
	}
	db, err := store.Open(c.DB)
	if err != nil {
		return err
	}
	defer db.Close()
	w := worker.Worker{Config: c, DB: db, Client: tr, Engine: engine.Engine{Config: c}}
	return w.Run(ctx)
}
