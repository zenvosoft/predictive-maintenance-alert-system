package domain

import (
	"fmt"
	"net/mail"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/fault"
	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/store"
)

var codePattern = regexp.MustCompile(`^[A-Z0-9][A-Z0-9_./-]*$`)

func code(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

func checkCode(c string) error {
	if !codePattern.MatchString(c) {
		return fault.Invalid("code", "%q: use letters, digits, dots, slashes, hyphens and underscores only.", c)
	}
	return nil
}

func (s *Service) config(tx *store.Tx) Settings {
	if c, ok := s.settings.First(tx, nil); ok {
		return c
	}
	return Settings{BaselineCount: 10, WindowDays: 60, MinDays: 6, HorizonDays: 30, FrozenCount: 24, KeepDays: 400}
}

// Config returns the settings.
func (s *Service) Config() (Settings, error) {
	var c Settings
	err := s.db.View(func(tx *store.Tx) error { c = s.config(tx); return nil })
	return c, err
}

// SaveConfig changes the settings and judges all points again.
func (s *Service) SaveConfig(actor string, in Settings) error {
	if in.MinDays > in.WindowDays {
		return fault.Invalid("min_days", "The trend cannot need more days than its window has.")
	}
	if in.WindowDays > in.KeepDays {
		return fault.Invalid("keep_days", "Keep readings at least as long as the window of the trend.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		c := s.config(tx)
		in.Meta = c.Meta
		var err error
		if c.ID == 0 {
			err = s.settings.Insert(tx, &in)
		} else {
			err = s.settings.Update(tx, &in)
		}
		if err != nil {
			return err
		}
		if err := s.rejudge(tx, func(p Point) bool { return p.Active }); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "changed", "settings", in.ID, fmt.Sprintf("baseline %d readings, trend window %d days, at least %d days, horizon %d days, frozen after %d, keep %d days",
			in.BaselineCount, in.WindowDays, in.MinDays, in.HorizonDays, in.FrozenCount, in.KeepDays))
	})
}

// LimitSets lists the sets of limits by code.
func (s *Service) LimitSets() ([]Limits, error) {
	var out []Limits
	err := s.db.View(func(tx *store.Tx) error { out = s.limits.List(tx, nil); return nil })
	sort.SliceStable(out, func(a, b int) bool { return out[a].Code < out[b].Code })
	return out, err
}

// LimitsByID returns one set of limits and how many points use it.
func (s *Service) LimitsByID(id int64) (Limits, int, error) {
	var l Limits
	n := 0
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		l, err = s.limits.Get(tx, id)
		n = s.points.Count(tx, func(p Point) bool { return p.LimitsID == id && p.Active })
		return err
	})
	return l, n, err
}

// SaveLimits adds a set (id 0) or changes one. All points that use it are
// judged again.
func (s *Service) SaveLimits(actor string, id int64, in Limits) (int64, error) {
	in.Code = code(in.Code)
	if err := checkCode(in.Code); err != nil {
		return 0, err
	}
	if !slices.Contains(Units[in.Quantity], in.Unit) {
		return 0, fault.Invalid("unit", "%s is measured in %s.", QuantityNames[in.Quantity], strings.Join(Units[in.Quantity], " or "))
	}
	if in.Alarm <= in.Warn {
		return 0, fault.Invalid("alarm", "The alarm limit must be above the warning limit.")
	}
	if in.Quantity != Temperature && in.Warn <= 0 {
		return 0, fault.Invalid("warn", "The warning limit must be above 0.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.limits.First(tx, func(l Limits) bool { return l.Code == in.Code && l.ID != id }); dup {
			return fault.Invalid("code", "Code %s is already used.", in.Code)
		}
		action := "created"
		if id == 0 {
			if err := s.limits.Insert(tx, &in); err != nil {
				return err
			}
			id = in.ID
		} else {
			old, err := s.limits.Get(tx, id)
			if err != nil {
				return err
			}
			used := s.points.Count(tx, func(p Point) bool { return p.LimitsID == id && p.Active })
			if used > 0 && (old.Quantity != in.Quantity || old.Unit != in.Unit) {
				return fault.Invalid("unit", "%d points already measure in %s.", used, old.Unit)
			}
			if used > 0 && !in.Active {
				return fault.Invalid("active", "%d points still use these limits.", used)
			}
			in.Meta, action = old.Meta, "changed"
			if err := s.limits.Update(tx, &in); err != nil {
				return err
			}
			if err := s.rejudge(tx, func(p Point) bool { return p.LimitsID == id && p.Active }); err != nil {
				return err
			}
		}
		return s.audit.Add(tx, actor, action, "limits", id, fmt.Sprintf("%s: warning %g, alarm %g %s, change %g %s, active %t", in.Code, in.Warn, in.Alarm, in.Unit, in.Change, in.ChangeUnit(), in.Active))
	})
	return id, err
}

// SaveAsset adds an asset (id 0) or changes one.
func (s *Service) SaveAsset(actor string, id int64, in Asset) (int64, error) {
	in.Code = code(in.Code)
	if err := checkCode(in.Code); err != nil {
		return 0, err
	}
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.assets.First(tx, func(a Asset) bool { return a.Code == in.Code && a.ID != id }); dup {
			return fault.Invalid("code", "Code %s is already used.", in.Code)
		}
		if id == 0 {
			in.Active = true
			if err := s.assets.Insert(tx, &in); err != nil {
				return err
			}
			id = in.ID
			return s.audit.Add(tx, actor, "created", "asset", id, in.Label())
		}
		old, err := s.assets.Get(tx, id)
		if err != nil {
			return err
		}
		if old.Active && !in.Active {
			if x, open := s.alerts.First(tx, func(x Alert) bool { return x.AssetID == id && x.Status != Resolved }); open {
				return fault.Invalid("active", "Resolve %s first.", x.No())
			}
		}
		in.Meta = old.Meta
		if err := s.assets.Update(tx, &in); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "changed", "asset", id, fmt.Sprintf("%s, area %s, criticality %s, active %t", in.Label(), in.Area, in.Criticality, in.Active))
	})
	return id, err
}

// SavePoint adds a measuring point (id 0) or changes one.
func (s *Service) SavePoint(actor string, id int64, in Point) (int64, error) {
	in.Code = code(in.Code)
	if err := checkCode(in.Code); err != nil {
		return 0, err
	}
	err := s.db.Update(func(tx *store.Tx) error {
		if o, dup := s.points.First(tx, func(p Point) bool { return p.Code == in.Code && p.ID != id }); dup {
			return fault.Invalid("code", "Code %s is already used for %s.", o.Code, o.Name)
		}
		a, err := s.assets.Get(tx, in.AssetID)
		if err != nil {
			return err
		}
		l, err := s.limits.Get(tx, in.LimitsID)
		if err != nil || !l.Active {
			return fault.Invalid("limits_id", "Choose a set of limits that is in use.")
		}
		if in.Relative && l.Quantity != Temperature {
			return fault.Invalid("relative", "Only a temperature can be judged by its rise above the ambient temperature.")
		}
		detail := fmt.Sprintf("%s %s, limits %s", in.Code, in.Name, l.Code)
		if id == 0 {
			if !a.Active {
				return fault.Invalid("", "%s is not in use.", a.Code)
			}
			in.Active = true
			if err := s.points.Insert(tx, &in); err != nil {
				return err
			}
			id = in.ID
			if _, err := s.judge(tx, id); err != nil {
				return err
			}
			return s.audit.Add(tx, actor, "created", "point", id, detail)
		}
		old, err := s.points.Get(tx, id)
		if err != nil {
			return err
		}
		was, err := s.limits.Get(tx, old.LimitsID)
		if err != nil {
			return err
		}
		measured := s.readings.Count(tx, func(r Reading) bool { return r.PointID == id }) > 0
		if measured && (was.Quantity != l.Quantity || was.Unit != l.Unit) {
			return fault.Invalid("limits_id", "The readings of this point are in %s. Add a new point for another quantity or unit.", was.Unit)
		}
		if in.Relative && !old.Relative && s.readings.Count(tx, func(r Reading) bool { return r.PointID == id && !r.HasAmbient && !r.Void }) > 0 {
			return fault.Invalid("relative", "There are readings without an ambient temperature. Add a new point.")
		}
		if !in.Active {
			if x, open := s.alerts.First(tx, func(x Alert) bool { return x.PointID == id && x.Status != Resolved }); open {
				return fault.Invalid("active", "Resolve %s first.", x.No())
			}
		}
		in.Meta, in.AssetID = old.Meta, old.AssetID
		in.BaselineFrom, in.QuietUntil, in.QuietLevel = old.BaselineFrom, old.QuietUntil, old.QuietLevel
		if err := s.points.Update(tx, &in); err != nil {
			return err
		}
		if _, err := s.judge(tx, id); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "changed", "point", id, fmt.Sprintf("%s, every %d h, confirm %d, active %t", detail, in.Hours, in.Confirm, in.Active))
	})
	return id, err
}

// Recipients lists who gets alerts.
func (s *Service) Recipients() ([]Recipient, error) {
	var out []Recipient
	err := s.db.View(func(tx *store.Tx) error { out = s.recipients.List(tx, nil); return nil })
	sort.SliceStable(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out, err
}

// RecipientByID returns one recipient.
func (s *Service) RecipientByID(id int64) (Recipient, error) {
	var r Recipient
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		r, err = s.recipients.Get(tx, id)
		return err
	})
	return r, err
}

// SaveRecipient adds a recipient (id 0) or changes one.
func (s *Service) SaveRecipient(actor string, id int64, in Recipient) error {
	if a, err := mail.ParseAddress(in.Email); err != nil || a.Address != in.Email {
		return fault.Invalid("email", "This is not a valid address.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.recipients.First(tx, func(r Recipient) bool { return strings.EqualFold(r.Email, in.Email) && r.ID != id }); dup {
			return fault.Invalid("email", "This address is on the list already.")
		}
		if id == 0 {
			in.Active = true
			if err := s.recipients.Insert(tx, &in); err != nil {
				return err
			}
			return s.audit.Add(tx, actor, "added", "recipient", in.ID, in.Name)
		}
		old, err := s.recipients.Get(tx, id)
		if err != nil {
			return err
		}
		in.Meta = old.Meta
		if err := s.recipients.Update(tx, &in); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "changed", "recipient", id, fmt.Sprintf("%s, from level %s, area %s, active %t", in.Name, LevelName(in.Level), in.Area, in.Active))
	})
}

// Every prints the expected time between readings.
func (p Point) Every() string {
	switch {
	case p.Hours%168 == 0:
		return plural(p.Hours/168, "week")
	case p.Hours%24 == 0:
		return plural(p.Hours/24, "day")
	}
	return plural(p.Hours, "hour")
}

func plural(n int64, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// next is when the next reading is expected. A sensor may miss one.
func (p Point) next(v Verdict) time.Time {
	from := v.LastAt
	if from.IsZero() {
		from = p.CreatedAt
		if !p.Sensor {
			return from // a new point on a route is due at once
		}
	}
	wait := time.Duration(p.Hours) * time.Hour
	if p.Sensor {
		wait *= 2
	}
	return from.Add(wait)
}
