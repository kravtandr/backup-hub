package config

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kravtandr/backup-hub/internal/model"
)

func TestBrowserSignatureNegotiation(t *testing.T) {
	base := filepath.Join(t.TempDir(), "new")
	if err := Init(base, "localhost", 8443, "studio", "node"); err != nil {
		t.Fatal(err)
	}
	var h Hub
	if err := Load(filepath.Join(base, "hub/hub.json"), &h); err != nil {
		t.Fatal(err)
	}
	server, err := h.TLS.Server()
	if err != nil {
		t.Fatal(err)
	}
	hello := &tls.ClientHelloInfo{
		ServerName: "localhost", SupportedVersions: []uint16{tls.VersionTLS13},
		SignatureSchemes: []tls.SignatureScheme{tls.ECDSAWithP256AndSHA256, tls.PSSWithSHA256},
		SupportedCurves:  []tls.CurveID{tls.X25519, tls.CurveP256}, CipherSuites: []uint16{tls.TLS_AES_128_GCM_SHA256},
	}
	if err := hello.SupportsCertificate(&server.Certificates[0]); err != nil {
		t.Fatal(err)
	}
}

func TestPathSeparationBeforeMount(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "link")
	if err := os.Symlink(source, alias); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(alias, "new", "not-created")
	if err := separate([]string{source}, []string{missing}); err == nil {
		t.Fatal("secret under an alias of the source allowed")
	}
	if err := separate([]string{missing, source}, nil); err == nil {
		t.Fatal("target nested in source allowed")
	}
	if err := separate([]string{source, source + "-new"}, []string{source + ".key"}); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(root, "unresolved")
	if err := os.Symlink(filepath.Join(root, "missing"), broken); err != nil {
		t.Fatal(err)
	}
	if err := separate([]string{broken}, nil); err == nil {
		t.Fatal("unresolved link allowed")
	}
}

func TestPrivateMaterial(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "credential")
	if err := os.WriteFile(file, []byte("private\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if value, err := Secret(file); err != nil || value != "private" {
		t.Fatal("owner-only secret unreadable")
	}
	link := filepath.Join(root, "alias")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Secret(link); err == nil {
		t.Fatal("direct symlink allowed")
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Secret(file); err == nil {
		t.Fatal("shared credential accepted")
	}
	base := filepath.Join(root, "new")
	if err := Init(base, "localhost", 8443, "shop", "primary"); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{base, filepath.Join(base, "worker")} {
		b, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
		if err != nil || string(b) != "*\n" {
			t.Fatal("missing private directory exclusion")
		}
	}
	var w Worker
	if err := Load(filepath.Join(base, "worker/worker.json"), &w); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(w.TLS.KeyFile, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := w.TLS.HTTPClient(); err == nil {
		t.Fatal("shared key accepted")
	}
}

func TestRepositoryContract(t *testing.T) {
	v := Repository{Ref: "offsite", ID: strings.Repeat("1", 64), PasswordFile: "/private/password", Protection: "standard"}
	for _, loc := range []string{"sftp:storage:/backup", "/dedicated/repo", "s3:https://storage.example/bucket/shop", "rest:https://storage.example/user/repo/"} {
		v.Location = loc
		v.SecretFiles = nil
		switch v.Backend() {
		case "s3":
			if v.Validate() == nil {
				t.Fatal("implicit storage credentials")
			}
			v.SecretFiles = map[string]string{"AWS_ACCESS_KEY_ID": "/private/id", "AWS_SECRET_ACCESS_KEY": "/private/secret"}
		case "rest":
			v.SecretFiles = map[string]string{"RESTIC_REST_USERNAME": "/private/id", "RESTIC_REST_PASSWORD": "/private/secret"}
		}
		if err := v.Validate(); err != nil {
			t.Fatal(loc, err)
		}
	}
	for _, loc := range []string{"sftp:-o:/deny", "sftp:user:pw@host:/repo", "sftp:host:/../path", "sftp:alias:relative", "sftp:alias:/", "rest:http://host/repo", "s3:https://u:p@host/key", "rest:https://host/proj/../other", "s3:https://host/key?query=1", "/"} {
		v.Location = loc
		if v.Backend() != "" {
			t.Fatal("unexpected backend", loc)
		}
	}
	v.Location = "s3:https://host/bucket"
	v.SecretFiles = map[string]string{"AWS_ACCESS_KEY_ID": "/private/id", "AWS_SECRET_ACCESS_KEY": "/private/secret", "RESTIC_PASSWORD_COMMAND": "/deny"}
	if v.Validate() == nil {
		t.Fatal("foreign environment field")
	}
}

func TestOnlyInventoryLeavesWorker(t *testing.T) {
	cfg := Worker{Project: "shop", ID: "primary", DB: "/private/worker.db", URL: "https://panel.example:8443",
		Sources:      []Source{{Ref: "db", Kind: "postgres", Postgres: &PG{Host: "/private/db", Port: 5432, User: "backup", Database: "orders", PassFile: "/private/password"}}},
		Repositories: []Repository{{Ref: "vault", Location: "/dedicated/repo", ID: strings.Repeat("a", 64), PasswordFile: "/private/key", Protection: "standard"}},
		Targets:      []Destination{{Target: model.Target{Ref: "dr", Purpose: "test"}, Root: "/private/temp", Postgres: &PG{Host: "/private/test", Port: 5432, Database: "restore", User: "test", PassFile: "/private/new", Isolated: true}}},
		Rules:        []Rule{{SourceRef: "db", RepositoryRef: "vault", TargetRefs: []string{"dr"}, MinInterval: "PT30M", MinTestInterval: "P1D", RetentionRef: "keep-30d", MonitorFile: "/private/ping"}},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(cfg.Inventory())
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"/private", "/dedicated", "password", "orders", "example"} {
		if bytes.Contains(data, []byte(bad)) {
			t.Fatal("private configuration leaked")
		}
	}
	cfg.Targets[0].Postgres.Host = "/private/db"
	if cfg.Validate() == nil {
		t.Fatal("restore in primary cluster allowed")
	}
	cfg.Targets[0].Postgres.Host = "remote.example"
	if cfg.Validate() == nil {
		t.Fatal("remote database without verified TLS")
	}
}

func TestValidationOnlyOnIsolatedTargets(t *testing.T) {
	p := &PG{Host: "127.0.0.1", Port: 5432, Database: "restore", User: "tester", Isolated: true, PassFile: "/private/db", Validation: &PGValidation{MinimumRows: map[string]int{"sales.Order-Parts": 20}, RequiredColumns: map[string][]string{"sales.Order-Parts": {"product", "pieces"}}, RequiredExtensions: []string{"plpgsql"}}}
	if !validPG(p, true) || validPG(p, false) {
		t.Fatal("validation must be confined to restore targets")
	}
	for _, v := range []PGValidation{
		{}, {RequiredTables: []string{"orders"}}, {RequiredTables: []string{"pg_catalog.pg_class"}},
		{MinimumRows: map[string]int{"public.orders": 0}}, {MinimumRows: map[string]int{"public.a b": 2}},
		{RequiredColumns: map[string][]string{"public.orders": {"a'"}}}, {RequiredExtensions: []string{"bad;"}},
	} {
		p.Validation = &v
		if validPG(p, true) {
			t.Fatal("invalid configuration accepted", v)
		}
	}
}
func TestOptInMaintenanceLimits(t *testing.T) {
	h := Hub{DB: "/private/hub.db", Listen: "127.0.0.1:8443", Actors: []Actor{{ID: "owner", Role: "owner", Project: "shop", TokenHash: strings.Repeat("a", 64)}},
		AutoExport: &AutoExport{Directory: "/exports", Interval: "P1D"}, StandbyChecks: []StandbyCheck{{Project: "shop", WorkerID: "spare", Policy: "docs", TargetRef: "sandbox", Interval: "P7D"}},
		Telegram: []Telegram{{Project: "shop", ID: "operations", ChatID: "-1", TokenFile: "/private/bot", TimeZone: "UTC", RemindInterval: "PT1H", EscalateAfter: "PT2H", EscalationChatID: "-2"}}}
	if err := h.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := func(s *string, replacement string) {
		t.Helper()
		old := *s
		*s = replacement
		if h.Validate() == nil {
			t.Errorf("allowed %q", replacement)
		}
		*s = old
	}
	bad(&h.AutoExport.Directory, "/")
	bad(&h.AutoExport.Interval, "PT1M")
	bad(&h.Telegram[0].RemindInterval, "PT14M")
	bad(&h.Telegram[0].EscalationChatID, "-1")
	bad(&h.Telegram[0].EscalateAfter, "")
	bad(&h.StandbyChecks[0].Interval, "PT5M")
	g := model.Grant{VerifyInterval: "P7D", MinimumSnapshots: 4, MinimumHistory: "P28D"}
	if !g.ValidMaintenance() {
		t.Fatal("valid maintenance settings refused")
	}
	g.RestoreOnly = true
	if g.ValidMaintenance() {
		t.Fatal("maintenance on a standby")
	}
	g = model.Grant{VerifyInterval: "PT5M"}
	if g.ValidMaintenance() {
		t.Fatal("unsafe full-read cadence")
	}
	g = model.Grant{MinimumSnapshots: model.MaxCatalog + 1}
	if g.ValidMaintenance() {
		t.Fatal("unreachable history threshold")
	}
}
