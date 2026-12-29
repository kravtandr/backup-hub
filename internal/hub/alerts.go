package hub

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
	"github.com/kravtandr/backup-hub/internal/notify"
	"github.com/kravtandr/backup-hub/internal/store"
)

type DeliveryStatus struct {
	State string    `json:"state"`
	At    time.Time `json:"at"`
	Code  string    `json:"code,omitempty"`
}

type message struct {
	ID, Project, Profile, Incident, Text string
	Escalation                           bool
	Due                                  time.Time
	Attempts                             int
}

func (h *Hub) profile(project string) (config.Telegram, bool) {
	for _, p := range h.Config.Telegram {
		if p.Project == project {
			return p, true
		}
	}
	return config.Telegram{}, false
}

func (c *call) enqueue(incidentID, text string) string {
	profile, ok := c.h.profile(c.actor.Project)
	if !ok {
		return "disabled"
	}
	id := model.ID("msg")
	if incidentID != "" {
		id = incidentID
	}
	m := message{ID: id, Project: profile.Project, Profile: profile.ID, Incident: incidentID, Text: text, Due: c.now}
	c.tx.Put("outbox", c.key(id), m)
	return "queued"
}

func (c *call) testNotification() (any, error) {
	var empty struct{}
	if len(c.body) != 0 && c.decode(&empty) != nil {
		return nil, bad("INVALID_JSON")
	}
	profile, ok := c.h.profile(c.actor.Project)
	if !ok || profile.ID != c.req.PathValue("id") {
		return nil, missing
	}
	var last time.Time
	if c.tx.Get("last-test", profile.Project, &last) && c.now.Sub(last) < time.Minute {
		return nil, fault{429, "TOO_FREQUENT"}
	}
	c.tx.Put("last-test", profile.Project, c.now)
	state := c.enqueue("", "Backup Hub · "+profile.Project+" · Проверка уведомлений")
	c.audit("notification.test", profile.ID, state)
	return map[string]string{"state": state}, nil
}

func (c *call) alertRun(r model.Run) {
	p, ok := c.h.profile(r.Project)
	if !ok {
		return
	}
	if r.Kind != "restore" && (!p.SendSuccess || r.State != "succeeded") {
		return
	}
	if r.Kind != "restore" && r.FinishedAt != nil && c.now.Sub(*r.FinishedAt) > 30*time.Minute {
		return
	}
	text := fmt.Sprintf("Backup Hub · %s / %s\n%s · %s", r.Project, r.Policy, r.Kind, r.State)
	if r.TargetRef != "" {
		text += " · " + r.WorkerID + "/" + r.TargetRef
	}
	if r.FinishedAt != nil && r.StartedAt != nil {
		text += " · " + r.FinishedAt.Sub(*r.StartedAt).Round(time.Second).String()
	}
	c.enqueue("", text)
}

// An incident is keyed by the condition, not the number of failed attempts.
// Its pending message is replaced by the resolution if transport is offline.
func (c *call) incident(kind, subject, code, runID string, active bool) {
	key := c.key(kind + "/" + subject)
	var id string
	var v model.Incident
	open := c.tx.Get("open", key, &id) && c.tx.Get("incidents", c.key(id), &v)
	if !active && !open {
		return
	}
	if active && open {
		if runID != "" && runID != v.RunID || code != "" && code != v.Code {
			v.RunID = runID
			v.Code = code
			v.Count++
			c.tx.Put("incidents", c.key(id), v)
		}
		return
	}
	if active {
		id = model.ID("bh")
		v = model.Incident{ID: id, Project: c.actor.Project, Kind: kind, Subject: subject, Code: code, RunID: runID, Opened: c.now, Count: 1}
		c.tx.Put("open", key, id)
		c.tx.Put("incident-time", incidentKey(v), id)
	} else {
		now := c.now
		v.Closed = &now
		c.tx.Delete("outbox", c.key("escalate/"+id))
		c.tx.Delete("escalated", c.key(id))
		c.tx.Delete("reminded", c.key(id))
		c.tx.Delete("open", key)
	}
	text := fmt.Sprintf("🔴 %s / %s · %s\n%s", v.Project, v.Subject, v.Kind, v.Code)
	if !active {
		text = fmt.Sprintf("🟢 %s / %s · %s\nПроблема устранена за %s", v.Project, v.Subject, v.Kind, c.now.Sub(v.Opened).Round(time.Second))
	}
	var last model.Run
	if kind != "worker" && kind != "report" && c.tx.Get("success", c.key(subject+"/backup"), &last) && last.DataAt != nil {
		text += fmt.Sprintf("\nПоследняя полная копия %s UTC", last.DataAt.UTC().Format("02.01 15:04"))
	}
	v.Delivery = c.enqueue(id, text+"\n"+id)
	c.tx.Put("incidents", c.key(id), v)
}

// Count terminal failures once on ingestion, not once per retry of the
// transport. A late report belongs to the next unsent project digest.
type failures struct {
	Count int
	Codes []string
}

func (c *call) countFailure(r model.Run) {
	if _, ok := c.h.profile(r.Project); !ok {
		return
	}
	var f failures
	c.tx.Get("digest-failures", r.Project, &f)
	f.Count++
	if r.Code != "" && len(f.Codes) < 8 && !slices.Contains(f.Codes, r.Code) {
		f.Codes = append(f.Codes, r.Code)
	}
	c.tx.Put("digest-failures", r.Project, f)
}

// Inspect runs independently from request handling. No network call is made
// while the SQLite transaction is open.
func (h *Hub) Inspect() error {
	now := h.now()
	h.samplePools(now)
	var disk model.Space
	if h.Config.DB != "" {
		disk = h.Disk.Read("hub", "", filepath.Dir(h.Config.DB), now)
	}
	return h.DB.Within(func(tx *store.Tx) error {
		c := call{h: h, tx: tx, now: now, actor: config.Actor{ID: "hub"}}
		for _, project := range h.projects() {
			c.actor.Project = project
			c.ensureHistory()
			var expiry time.Time
			if tx.Get("maintenance", "server-expiry", &expiry) {
				c.expiration("hub/server", expiry)
			}
			if disk.Total > 0 {
				tx.Put("hub-disk", project, c.capacity("hub/state", disk))
			}
		}
		for _, r := range store.List[model.Run](tx, "active-runs", "") {
			c.actor.Project = r.Project
			c.running(r)
		}
		inventories := make(map[string]model.Inventory)
		for _, reg := range h.Config.Workers {
			c.actor.Project = reg.Project
			var expiry time.Time
			if tx.Get("worker-cert", c.key(reg.ID), &expiry) {
				c.expiration(reg.ID, expiry)
			}
			var inv model.Inventory
			if !tx.Get("inventory", c.key(reg.ID), &inv) {
				var since time.Time
				if !tx.Get("since", c.key(reg.ID), &since) {
					since = now
					tx.Put("since", c.key(reg.ID), since)
				}
				inv.LastSeen = since
			}
			inventories[c.key(reg.ID)] = inv
			c.incident("worker", reg.ID, "WORKER_OFFLINE", "", now.Sub(inv.LastSeen) > time.Duration(h.Config.OfflineAfterSeconds)*time.Second)
		}
		for _, r := range store.List[model.Run](tx, "commands", "") {
			c.actor.Project = r.Project
			c.actor.ID = "hub"
			if !c.expire(&r) {
				c.incident("pending", r.ID, "COMMAND_WAITING", r.ID, now.Sub(r.RequestedAt) >= 5*time.Minute)
			}
		}
		for _, p := range store.List[model.Plan](tx, "plans", "") {
			c.actor.Project = p.Project
			c.checkVerification(p, inventories[c.key(p.WorkerID)])
			if p.WorkerID != "" && !c.registered(p.WorkerID) {
				if p.AckRevision != 0 {
					p.AckRevision = 0
					tx.Put("plans", c.key(p.Name), p)
				}
				c.incident("binding", p.Name, "WORKER_REMOVED", "", true)
			}
			var r model.Run
			stale := now.Sub(p.CreatedAt) > model.Period(p.MaxRecoveryPointAge)
			if tx.Get("success", c.key(p.Name+"/backup"), &r) && r.Full() {
				stale = !r.Fresh(now, p)
			}
			c.incident("stale", p.Name, "RECOVERY_POINT_TOO_OLD", "", stale)
			if t := p.RestoreTest; t != nil {
				at := p.UpdatedAt
				var test model.Run
				if tx.Get("drill", c.key(p.Name), &test) && test.Revision == p.Revision && test.TargetRef == t.TargetRef && test.FinishedAt != nil {
					at = *test.FinishedAt
				}
				c.incident("drill", p.Name, "TEST_OVERDUE", "", now.Sub(at) > model.Period(t.Interval)+model.Period(p.Interval))
			} else {
				c.incident("drill", p.Name, "", "", false)
			}
		}
		for _, s := range h.Config.StandbyChecks {
			c.actor.Project = s.Project
			c.standbyCheck(s)
		}
		for _, p := range h.Config.Telegram {
			c.actor.Project = p.Project
			c.reminders(p)
			zone, err := time.LoadLocation(p.TimeZone)
			if err != nil {
				return err
			}
			local := now.In(zone)
			day := local.Format("2006-01-02")
			var prior string
			if local.Hour() < p.SummaryHour || tx.Get("digest", p.Project, &prior) && prior == day {
				continue
			}
			plans := store.List[model.Plan](tx, "plans", c.key(""))
			if len(plans) == 0 {
				continue
			}
			fresh := 0
			lastTest := "нет данных"
			var latest time.Time
			for _, plan := range plans {
				var b, t model.Run
				if tx.Get("success", c.key(plan.Name+"/backup"), &b) && b.Fresh(now, plan) {
					fresh++
				}
				if tx.Get("success", c.key(plan.Name+"/test"), &t) && t.FinishedAt != nil && t.FinishedAt.After(latest) {
					latest = *t.FinishedAt
					lastTest = latest.In(zone).Format("02.01 15:04")
				}
			}
			text := fmt.Sprintf("Backup Hub · %s · %s\nСвежие копии %d/%d · Открытых проблем %d\nПоследний тест восстановления %s", p.Project, day, fresh, len(plans), len(store.List[string](tx, "open", c.key(""))), lastTest)
			var f failures
			if tx.Get("digest-failures", p.Project, &f) {
				text += fmt.Sprintf("\nСбоев с прошлой сводки: %d · %s", f.Count, strings.Join(f.Codes, ", "))
				tx.Delete("digest-failures", p.Project)
			}
			c.enqueue("", text)
			tx.Put("digest", p.Project, day)
		}
		return nil
	})
}

type Sender interface {
	Send(context.Context, string, string, string) error
}

// Deliver sends at most one due message. Run a single dispatcher per Hub.
// Delivery is at-least-once across an ambiguous network failure.
func (h *Hub) Deliver(ctx context.Context, sender Sender) error {
	now := h.now()
	var m message
	err := h.DB.Within(func(tx *store.Tx) error {
		list := store.List[message](tx, "outbox", "")
		slices.SortFunc(list, func(a, b message) int { return a.Due.Compare(b.Due) })
		for _, msg := range list {
			var blocked time.Time
			if !msg.Due.After(now) && (!tx.Get("cooldown", msg.Project, &blocked) || !blocked.After(now)) {
				m = msg
				break
			}
		}
		return nil
	})
	if err != nil || m.ID == "" {
		return err
	}
	p, ok := h.profile(m.Project)
	var deliveryErr error
	if !ok || p.ID != m.Profile {
		deliveryErr = &notify.DeliveryError{Code: "PROFILE_REMOVED"}
	} else {
		token, e := config.Secret(p.TokenFile)
		if e != nil {
			deliveryErr = &notify.DeliveryError{Code: "INVALID_CREDENTIALS"}
		} else {
			chat := p.ChatID
			if m.Escalation {
				chat = p.EscalationChatID
			}
			if chat == "" {
				deliveryErr = &notify.DeliveryError{Code: "PROFILE_REMOVED"}
			} else {
				deliveryErr = sender.Send(ctx, token, chat, m.Text)
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return h.DB.Within(func(tx *store.Tx) error {
		var current message
		key := m.Project + "/" + m.ID
		if !tx.Get("outbox", key, &current) || current.Text != m.Text {
			return nil
		}
		state := DeliveryStatus{At: now, State: "sent"}
		tx.Delete("outbox", key)
		if deliveryErr != nil {
			state.State = "failed"
			state.Code = "SEND_FAILED"
			var de *notify.DeliveryError
			if errors.As(deliveryErr, &de) {
				state.Code = de.Code
				if de.Temporary && m.Attempts < 10 {
					m.Attempts++
					m.Due = now.Add(max(de.RetryAfter, time.Duration(1<<m.Attempts)*time.Second))
					if de.RetryAfter > 0 {
						tx.Put("cooldown", m.Project, now.Add(de.RetryAfter))
					}
					tx.Put("outbox", key, m)
					state.State = "retrying"
				}
			}
		}
		if m.Incident != "" {
			var v model.Incident
			if tx.Get("incidents", key, &v) {
				v.Delivery = state.State
				tx.Put("incidents", key, v)
			}
		}
		tx.Put("delivery", m.Project, state)
		return nil
	})
}

func (h *Hub) projects() []string {
	var out []string
	for _, a := range h.Config.Actors {
		out = append(out, a.Project)
		out = append(out, a.Projects...)
	}
	for _, r := range h.Config.Workers {
		out = append(out, r.Project)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (c *call) reminders(p config.Telegram) {
	if p.RemindInterval == "" && p.EscalateAfter == "" {
		return
	}
	for _, v := range c.openIncidents() {
		id := c.key(v.ID)
		text := fmt.Sprintf("%s / %s · %s · %s\n%s", v.Project, v.Subject, v.Kind, v.Code, v.ID)
		if p.RemindInterval != "" {
			last := v.Opened
			c.tx.Get("reminded", id, &last)
			if c.now.Sub(last) >= model.Period(p.RemindInterval) && !c.tx.Get("outbox", id, &message{}) {
				v.Delivery = c.enqueue(v.ID, "Напоминание · "+text)
				c.tx.Put("incidents", id, v)
				c.tx.Put("reminded", id, c.now)
			}
		}
		if p.EscalateAfter != "" && c.now.Sub(v.Opened) >= model.Period(p.EscalateAfter) && !c.tx.Get("escalated", id, &time.Time{}) {
			m := message{ID: "escalate/" + v.ID, Escalation: true, Project: p.Project, Profile: p.ID, Text: "Эскалация · " + text, Due: c.now}
			c.tx.Put("outbox", c.key(m.ID), m)
			c.tx.Put("escalated", id, c.now)
		}
	}
}
