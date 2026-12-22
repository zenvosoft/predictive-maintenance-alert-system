package domain

import (
	"context"
	"fmt"
	"net/mail"
	"sort"
	"strings"
	"time"

	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/fault"
	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/store"
)

// Post delivers messages.
type Post interface {
	Send(to, subject, body string) error
}

const (
	maxTries = 12
	maxQuiet = 90 // days
	leadDays = 90 // an alert counts as a warning of a breakdown for this long
)

// Acknowledge records that somebody takes care of an alert.
func (s *Service) Acknowledge(actor string, id int64, plan, order string) error {
	return s.db.Update(func(tx *store.Tx) error {
		x, err := s.alerts.Get(tx, id)
		if err != nil {
			return err
		}
		if x.Status == Resolved {
			return fault.Invalid("", "%s is already resolved.", x.No())
		}
		if plan == "" {
			return fault.Invalid("plan", "Enter what will be done.")
		}
		first := x.Status == Open
		x.Status, x.Plan, x.Order = Acknowledged, plan, order
		if first {
			x.AckBy, x.AckAt = actor, time.Now().UTC()
		}
		if err := s.alerts.Update(tx, &x); err != nil {
			return err
		}
		action := "acknowledged"
		if !first {
			action = "changed the plan of"
		}
		return s.audit.Add(tx, actor, action, "alert", id, strings.TrimSpace(plan+" "+order))
	})
}

// Resolution is the answer to an alert.
type Resolution struct {
	Finding    string
	Note       string
	DoneAt     time.Time
	Baseline   bool // the machine was repaired: all its points begin anew
	QuietUntil time.Time
}

// Resolve closes an alert with what was found. If the readings are still too
// high, there must be a new baseline after a repair or a date until which the
// system stays quiet. Otherwise the next reading would raise the same alert.
func (s *Service) Resolve(actor string, id int64, r Resolution) error {
	f, ok := FindingOf(r.Finding)
	if !ok {
		return fault.Invalid("finding", "Choose what was found.")
	}
	now := time.Now()
	if r.DoneAt.After(now.Add(time.Minute)) {
		return fault.Invalid("done_at", "The time is in the future.")
	}
	if !r.QuietUntil.IsZero() && (r.QuietUntil.Before(now) || r.QuietUntil.After(now.AddDate(0, 0, maxQuiet))) {
		return fault.Invalid("quiet_until", "Choose a date in the next %d days.", maxQuiet)
	}
	if r.Baseline && !r.QuietUntil.IsZero() {
		return fault.Invalid("quiet_until", "After a repair the system must not stay quiet. Choose one of the two.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		x, err := s.alerts.Get(tx, id)
		if err != nil {
			return err
		}
		if x.Status == Resolved {
			return fault.Invalid("", "%s is already resolved.", x.No())
		}
		if r.DoneAt.Before(x.At.Truncate(time.Minute)) {
			return fault.Invalid("done_at", "The alert came from a reading at %s. The work cannot have been before that.", x.At.Local().Format("2 Jan 2006 15:04"))
		}
		p, err := s.points.Get(tx, x.PointID)
		if err != nil {
			return err
		}
		x.Status, x.Finding, x.Note, x.DoneAt, x.ResolvedBy, x.ResolvedAt = Resolved, r.Finding, r.Note, r.DoneAt.UTC(), actor, now.UTC()
		detail := f.Name
		if r.Baseline {
			if err := s.newBaseline(tx, x.AssetID, r.DoneAt); err != nil {
				return err
			}
			detail += ", new baseline"
		} else {
			p.QuietUntil, p.QuietLevel = r.QuietUntil.UTC(), x.Level
			if r.QuietUntil.IsZero() {
				p.QuietLevel = 0
			} else {
				detail += ", quiet until " + r.QuietUntil.Local().Format("2 Jan 2006")
			}
			if err := s.points.Update(tx, &p); err != nil {
				return err
			}
		}
		if err := s.alerts.Update(tx, &x); err != nil {
			return err
		}
		v, _ := s.verdicts.First(tx, func(v Verdict) bool { return v.PointID == p.ID })
		if v.Level >= Warning && r.QuietUntil.IsZero() {
			return fault.Invalid("", "The readings are still too high (%s). If the machine was repaired after the last reading, start a new baseline. If not, choose a date until which to stay quiet.", v.Reason)
		}
		return s.audit.Add(tx, actor, "resolved", "alert", id, strings.TrimSpace(detail+". "+r.Note))
	})
}

// newBaseline lets all points of an asset begin anew. Older readings stay in
// the history, but no longer count.
func (s *Service) newBaseline(tx *store.Tx, asset int64, at time.Time) error {
	for _, p := range s.points.List(tx, func(p Point) bool { return p.AssetID == asset }) {
		p.BaselineFrom, p.QuietUntil, p.QuietLevel = at.UTC(), time.Time{}, 0
		if err := s.points.Update(tx, &p); err != nil {
			return err
		}
		if _, _, _, err := s.settle(tx, p.ID); err != nil {
			return err
		}
	}
	return nil
}

// AddWork records maintenance that no alert had asked for.
func (s *Service) AddWork(actor string, w Work) error {
	if w.At.After(time.Now().Add(time.Minute)) {
		return fault.Invalid("at", "The time is in the future. Record work when it is done.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		a, err := s.assets.Get(tx, w.AssetID)
		if err != nil {
			return err
		}
		if !a.Active {
			return fault.Invalid("", "%s is not in use.", a.Code)
		}
		w.By, w.At = actor, w.At.UTC()
		if err := s.works.Insert(tx, &w); err != nil {
			return err
		}
		detail := w.What
		if w.Baseline {
			if err := s.newBaseline(tx, a.ID, w.At); err != nil {
				return err
			}
			detail += ", new baseline"
		}
		return s.audit.Add(tx, actor, "recorded work", "asset", a.ID, detail)
	})
}

// AddBreakdown records an unplanned stop and looks for an alert that had warned
// of it: raised in the 90 days before, and not settled before the machine stopped.
func (s *Service) AddBreakdown(actor string, b Breakdown) (Breakdown, error) {
	if b.At.After(time.Now().Add(time.Minute)) {
		return b, fault.Invalid("at", "The time is in the future.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		a, err := s.assets.Get(tx, b.AssetID)
		if err != nil {
			return fault.Invalid("asset_id", "Choose the machine.")
		}
		b.By, b.At = actor, b.At.UTC()
		if x, ok := s.alerts.First(tx, func(x Alert) bool {
			return x.AssetID == a.ID && x.At.Before(b.At) && x.At.After(b.At.AddDate(0, 0, -leadDays)) &&
				(x.Status != Resolved || x.Confirmed() && x.DoneAt.After(b.At))
		}); ok {
			b.AlertID = x.ID
		}
		if err := s.breakdowns.Insert(tx, &b); err != nil {
			return err
		}
		detail := fmt.Sprintf("%g h: %s", b.Hours, b.Cause)
		if b.AlertID == 0 {
			detail += ", no alert before"
		} else {
			detail += fmt.Sprintf(", AL-%d had warned", b.AlertID)
		}
		return s.audit.Add(tx, actor, "recorded breakdown", "asset", a.ID, detail)
	})
	return b, err
}

// DeleteBreakdown removes a breakdown that was recorded by mistake.
func (s *Service) DeleteBreakdown(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		b, err := s.breakdowns.Get(tx, id)
		if err != nil {
			return err
		}
		if err := s.breakdowns.Delete(tx, id); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "deleted breakdown", "asset", b.AssetID, fmt.Sprintf("%s, %g h: %s", b.At.Local().Format("2 Jan 2006 15:04"), b.Hours, b.Cause))
	})
}

// notify puts messages about an alert into the queue.
func (s *Service) notify(tx *store.Tx, x Alert, a Asset, p Point, l Limits) error {
	if m, _ := s.servers.First(tx, nil); m.Addr == "" {
		return nil
	}
	for _, r := range s.recipients.List(tx, func(r Recipient) bool {
		return r.Active && x.Level >= r.Level && (r.Area == "" || strings.EqualFold(r.Area, a.Area))
	}) {
		m := Mail{AlertID: x.ID, To: (&mail.Address{Name: r.Name, Address: r.Email}).String(), Next: time.Now().UTC(),
			Subject: fmt.Sprintf("%s: %s, %s", LevelName(x.Level), a.Label(), p.Name),
			Body: fmt.Sprintf("Machine: %s\nArea: %s\nCriticality: %s\nPoint: %s, %s\n\n%s\n\nReading of %s. Alert %s.\n",
				a.Label(), a.Area, a.Criticality, p.Name, QuantityNames[l.Quantity], x.Reason, x.ValueAt.Local().Format("2 Jan 2006 15:04"), x.No())}
		if err := s.mails.Insert(tx, &m); err != nil {
			return err
		}
	}
	return nil
}

// MailServer returns the mail server; its Addr is empty when there is none.
func (s *Service) MailServer() (MailServer, error) {
	var m MailServer
	err := s.db.View(func(tx *store.Tx) error { m, _ = s.servers.First(tx, nil); return nil })
	return m, err
}

// SaveMailServer sets the mail server. An empty address stops all messages;
// those that still wait are given up, so that old news is not sent later.
func (s *Service) SaveMailServer(actor string, in MailServer) error {
	if in.Addr != "" {
		if _, err := s.post(in); err != nil {
			return fault.Invalid("addr", "%v", err)
		}
	}
	return s.db.Update(func(tx *store.Tx) error {
		old, ok := s.servers.First(tx, nil)
		in.Meta = old.Meta
		var err error
		if ok {
			err = s.servers.Update(tx, &in)
		} else {
			err = s.servers.Insert(tx, &in)
		}
		if err != nil {
			return err
		}
		detail := in.Addr + ", from " + in.From
		if in.Addr == "" {
			detail = "none"
			for _, m := range s.mails.List(tx, func(m Mail) bool { return m.SentAt.IsZero() && !m.GivenUp }) {
				m.GivenUp, m.Problem = true, "messages were turned off"
				if err := s.mails.Update(tx, &m); err != nil {
					return err
				}
			}
		}
		return s.audit.Add(tx, actor, "changed", "mail server", in.ID, detail)
	})
}

// TestMail puts a message into the same queue as the alerts.
func (s *Service) TestMail(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		if m, _ := s.servers.First(tx, nil); m.Addr == "" {
			return fault.Invalid("", "No mail server is set up. An administrator can do that.")
		}
		r, err := s.recipients.Get(tx, id)
		if err != nil {
			return err
		}
		m := Mail{To: (&mail.Address{Name: r.Name, Address: r.Email}).String(), Subject: "Test message", Body: "This is a test of the alert messages, sent by " + actor + ".\n", Next: time.Now().UTC()}
		if err := s.mails.Insert(tx, &m); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "sent test message to", "recipient", id, r.Name)
	})
}

// Deliver tries to send all messages that are due.
func (s *Service) Deliver(now time.Time) error {
	server, err := s.MailServer()
	if err != nil || server.Addr == "" {
		return err
	}
	var due []Mail
	if err := s.db.View(func(tx *store.Tx) error {
		due = s.mails.List(tx, func(m Mail) bool { return m.SentAt.IsZero() && !m.GivenUp && !m.Next.After(now) })
		return nil
	}); err != nil {
		return err
	}
	if len(due) == 0 {
		return nil
	}
	post, err := s.post(server)
	if err != nil {
		return err
	}
	for _, m := range due {
		sent := post.Send(m.To, m.Subject, m.Body)
		m.Tries++
		m.Problem = ""
		if sent == nil {
			m.SentAt = now.UTC()
		} else {
			// 1, 2, 4 ... minutes, at most 4 hours.
			m.Problem, m.Next = sent.Error(), now.Add(min(time.Minute<<(m.Tries-1), 4*time.Hour)).UTC()
			m.GivenUp = m.Tries >= maxTries
		}
		if err := s.db.Update(func(tx *store.Tx) error { return s.mails.Update(tx, &m) }); err != nil {
			return err
		}
	}
	return nil
}

// Start runs delivery and housekeeping until ctx ends.
func (s *Service) Start(ctx context.Context) error {
	go func() {
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		clean := time.Time{}
		for {
			now := time.Now()
			_ = s.Deliver(now) // tried again at the next tick
			if now.Sub(clean) >= 6*time.Hour {
				clean = now
				_ = s.prune(now)
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return nil
}

// prune deletes old readings and messages. Alerts stay.
func (s *Service) prune(now time.Time) error {
	return s.db.Update(func(tx *store.Tx) error {
		limit := now.AddDate(0, 0, -int(s.config(tx).KeepDays))
		// The first readings since the last repair are the baseline and stay.
		keep := map[int64]bool{}
		for _, p := range s.points.List(tx, nil) {
			n := s.config(tx).BaselineCount
			for _, r := range s.valid(tx, p.ID) {
				if n > 0 && r.Running && !r.At.Before(p.BaselineFrom) {
					keep[r.ID] = true
					n--
				}
			}
		}
		for _, r := range s.readings.List(tx, func(r Reading) bool { return r.At.Before(limit) && !keep[r.ID] }) {
			if err := s.readings.Delete(tx, r.ID); err != nil {
				return err
			}
		}
		for _, m := range s.mails.List(tx, func(m Mail) bool {
			return (!m.SentAt.IsZero() || m.GivenUp) && m.CreatedAt.Before(now.AddDate(0, 0, -90))
		}) {
			if err := s.mails.Delete(tx, m.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

// Mails lists the latest messages, newest first.
func (s *Service) Mails() ([]Mail, error) {
	var out []Mail
	err := s.db.View(func(tx *store.Tx) error {
		out = s.mails.List(tx, nil)
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].ID > out[b].ID })
	if len(out) > 50 {
		out = out[:50]
	}
	return out, err
}
