package hub

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/notify"
	"github.com/kravtandr/backup-hub/internal/store"
)

type sender struct {
	payloads []string
	chats    []string
	fail     error
}

func (s *sender) Send(_ context.Context, token, chatID, msg string) error {
	s.payloads = append(s.payloads, msg)
	s.chats = append(s.chats, chatID)
	return s.fail
}

func TestProjectTelegramSeparation(t *testing.T) {
	h, now, restart := alertsHarness(t)
	second := h.Config.Telegram[0]
	second.Project, second.ChatID = "studio", "-20"
	h.Config.Telegram = append(h.Config.Telegram, second)
	if err := h.DB.Within(func(tx *store.Tx) error {
		for _, project := range []string{"shop", "studio"} {
			c := call{tx: tx, actor: config.Actor{Project: project}, h: h, now: *now}
			c.incident("backup", "nightly", "STORAGE_FULL", "", true)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	restart()
	s := &sender{}
	for range 3 {
		if err := h.Deliver(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.chats) != 2 || s.chats[0] == s.chats[1] {
		t.Fatal("wrong number of distinct destinations")
	}
	for i, chat := range s.chats {
		project := map[string]string{"-10": "shop", "-20": "studio"}[chat]
		if project == "" || !strings.Contains(s.payloads[i], project+" / nightly") {
			t.Fatal("wrong Telegram project")
		}
	}
}
func alertsHarness(t *testing.T) (*Hub, *time.Time, func()) {
	t.Helper()
	root := t.TempDir()
	db, err := store.Open(filepath.Join(root, "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	tokenFile := filepath.Join(root, "credential")
	if err := os.WriteFile(tokenFile, []byte("test-private-value"), 0600); err != nil {
		t.Fatal(err)
	}
	h := &Hub{Config: config.Hub{Telegram: []config.Telegram{{ID: "alerts", Project: "shop", ChatID: "-10", TokenFile: tokenFile, TimeZone: "UTC", SummaryHour: 15}}}, DB: db, Clock: func() time.Time { return now }}
	t.Cleanup(func() { h.DB.Close() })
	restart := func() {
		if err := h.DB.Close(); err != nil {
			t.Fatal(err)
		}
		db, err := store.Open(filepath.Join(root, "hub.db"))
		if err != nil {
			t.Fatal(err)
		}
		h.DB = db
	}
	return h, &now, restart
}

func TestAlertsDurableRetryAndDedup(t *testing.T) {
	h, clock, restart := alertsHarness(t)
	run := func(id string, active bool) {
		if err := h.DB.Within(func(tx *store.Tx) error {
			c := call{tx: tx, actor: config.Actor{Project: "shop"}, h: h, now: *clock}
			c.incident("backup", "orders", "STORAGE_FULL", id, active)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	run("first", true)
	run("second", true)
	s := &sender{fail: &notify.DeliveryError{Code: "RATE_LIMITED", Temporary: true, RetryAfter: 30 * time.Second}}
	attempt := func() {
		if err := h.Deliver(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	attempt()
	restart()
	s.fail = nil
	*clock = clock.Add(25 * time.Second)
	attempt()
	if len(s.payloads) != 1 {
		t.Fatal("ignored Retry-After")
	}
	*clock = clock.Add(6 * time.Second)
	attempt()
	attempt()
	if len(s.payloads) != 2 || s.payloads[0] != s.payloads[1] {
		t.Fatal(s.payloads)
	}
	run("", false)
	run("", false)
	attempt()
	attempt()
	if len(s.payloads) != 3 || !strings.Contains(s.payloads[2], "устранена") || strings.Contains(strings.Join(s.payloads, ""), "test-private-value") {
		t.Fatal(s.payloads)
	}
	if err := h.DB.Within(func(tx *store.Tx) error {
		list := store.List[model.Incident](tx, "incidents", "shop/")
		if len(list) != 1 || list[0].Count != 2 || list[0].Closed == nil || list[0].Delivery != "sent" {
			t.Fatal(list)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
func TestLastRecoveryPointAgeNotHeartbeat(t *testing.T) {
	h, clock, _ := alertsHarness(t)
	h.Config.Workers = []config.Registration{{ID: "worker", Project: "shop"}}
	h.Config.OfflineAfterSeconds = 120
	at := *clock
	write := func(fresh bool) {
		if err := h.DB.Within(func(tx *store.Tx) error {
			tx.Put("inventory", "shop/worker", model.Inventory{WorkerID: "worker", Project: "shop", LastSeen: *clock})
			tx.Put("plans", "shop/orders", model.Plan{Policy: model.Policy{Project: "shop", BackupSpec: model.BackupSpec{Name: "orders", MaxRecoveryPointAge: "PT1H"}}, CreatedAt: at})
			if fresh {
				now := *clock
				tx.Put("success", "shop/orders/backup", model.Run{State: "succeeded", Kind: "backup", SnapshotID: strings.Repeat("f", 64), DataAt: &now, Files: 1})
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(open int) {
		if err := h.Inspect(); err != nil {
			t.Fatal(err)
		}
		if err := h.DB.Within(func(tx *store.Tx) error {
			if got := len(store.List[string](tx, "open", "shop/")); got != open {
				t.Fatalf("open %d, want %d", got, open)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	write(true)
	check(0)
	*clock = clock.Add(2 * time.Hour)
	check(2)
	write(false)
	check(1)
	write(true)
	check(0)
	s := &sender{}
	for range 4 {
		if err := h.Deliver(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.payloads) != 2 || strings.Contains(strings.Join(s.payloads, ""), "🔴") {
		t.Fatal(s.payloads)
	}
	*clock = clock.Add(time.Hour)
	write(true)
	check(0)
	check(0)
	for range 2 {
		if err := h.Deliver(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.payloads) != 3 || !strings.Contains(s.payloads[2], "1/1") {
		t.Fatal("missing or duplicate digest", s.payloads)
	}
}

func TestOfflineSummary(t *testing.T) {
	h, clock, _ := alertsHarness(t)
	at := *clock
	h.Config.Workers = []config.Registration{{Project: "shop", ID: "primary"}}
	h.Config.OfflineAfterSeconds = 3600
	policy := model.Plan{Policy: model.Policy{Project: "shop", BackupSpec: model.BackupSpec{Name: "orders", MaxRecoveryPointAge: "PT6H"}}, WorkerID: "primary", Revision: 1, CreatedAt: at.Add(-6 * time.Hour)}
	good := model.NewRun(policy, "backup", "schedule", at.Add(-time.Hour))
	bad := model.NewRun(policy, "backup", "schedule", at.Add(-2*time.Hour))
	bad.StartedAt = &bad.RequestedAt
	bad.Finish("failed", "STORAGE_FULL", bad.RequestedAt.Add(time.Minute))
	good.StartedAt = &good.RequestedAt
	good.DataAt = good.StartedAt
	good.SnapshotID = strings.Repeat("a", 64)
	good.Files = 1
	good.Finish("succeeded", "", good.RequestedAt.Add(time.Minute))
	// report arrival order is keyed by random run IDs in the worker outbox
	good.ID = "run-" + strings.Repeat("1", 32)
	bad.ID = "run-" + strings.Repeat("9", 32)
	if err := h.DB.Within(func(tx *store.Tx) error {
		tx.Put("plans", "shop/orders", policy)
		c := call{tx: tx, h: h, actor: config.Actor{Project: "shop", ID: "primary"}, now: at}
		if err := c.report(good); err != nil {
			return err
		}
		if e := c.report(bad); e != nil {
			return e
		}
		return c.report(bad)
	}); err != nil {
		t.Fatal(err)
	}
	*clock = at.Add(3 * time.Hour)
	if e := h.Inspect(); e != nil {
		t.Fatal(e)
	}
	s := &sender{}
	if err := h.Deliver(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	var incidents []model.Incident
	var runs []model.Run
	if err := h.DB.Within(func(tx *store.Tx) error {
		incidents = store.List[model.Incident](tx, "incidents", "shop/")
		runs = store.List[model.Run](tx, "runs", "shop/")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(incidents) != 0 || len(runs) != 2 || len(s.payloads) != 1 || !strings.Contains(s.payloads[0], "Сбоев с прошлой сводки: 1 · STORAGE_FULL") {
		t.Fatalf("unexpected notification %v or incidents %v", s.payloads, incidents)
	}
}

func TestRemindersAndEscalation(t *testing.T) {
	h, now, restart := alertsHarness(t)
	p := &h.Config.Telegram[0]
	p.RemindInterval = "PT15M"
	p.EscalateAfter = "PT30M"
	p.EscalationChatID = "-99"
	incident := func(active bool) {
		t.Helper()
		if err := h.DB.Within(func(tx *store.Tx) error {
			c := call{h: h, tx: tx, now: *now, actor: config.Actor{Project: "shop"}}
			c.incident("backup", "nightly", "STORAGE_FULL", "", active)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	incident(true)
	s := &sender{}
	flush := func() {
		t.Helper()
		for range 3 {
			if err := h.Inspect(); err != nil {
				t.Fatal(err)
			}
			if err := h.Deliver(t.Context(), s); err != nil {
				t.Fatal(err)
			}
		}
	}
	flush()
	*now = now.Add(15 * time.Minute)
	flush()
	restart()
	flush()
	if len(s.payloads) != 2 || !strings.Contains(s.payloads[1], "Напоминание") {
		t.Fatal(s.payloads)
	}
	*now = now.Add(15 * time.Minute)
	flush()
	restart()
	flush()
	count := 0
	for i, chat := range s.chats {
		if chat == "-99" {
			count++
			if !strings.Contains(s.payloads[i], "Эскалация") {
				t.Fatal(s.payloads)
			}
		}
	}
	if len(s.payloads) != 4 || count != 1 {
		t.Fatal(s.chats)
	}
	incident(false)
	*now = now.Add(time.Hour)
	flush()
	if len(s.payloads) != 5 || !strings.Contains(s.payloads[4], "устранена") {
		t.Fatal(s.payloads)
	}
}
