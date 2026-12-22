package domain

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/fault"
	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/store"
)

func round(v float64, digits int) string {
	p := math.Pow(10, float64(digits))
	return strconv.FormatFloat(math.Round(v*p)/p, 'f', -1, 64)
}

// Input is a new reading.
type Input struct {
	Point      string // code
	At         time.Time
	Value      float64
	Running    bool
	Ambient    float64
	HasAmbient bool
}

// Stored tells what became of new readings.
type Stored struct {
	Stored   int      `json:"stored"`
	Repeated int      `json:"repeated"` // were there already
	Alerts   []string `json:"alerts"`   // raised or raised to a higher level
}

const maxBatch = 5000

// AddReadings stores readings and judges every point once, by its latest
// reading. One wrong reading stops the whole batch.
func (s *Service) AddReadings(actor string, list []Input) (Stored, error) {
	out := Stored{Alerts: []string{}}
	if len(list) == 0 {
		return out, fault.Invalid("", "There is no reading to store.")
	}
	if len(list) > maxBatch {
		return out, fault.Invalid("", "Send at most %d readings at a time.", maxBatch)
	}
	now := time.Now()
	err := s.db.Update(func(tx *store.Tx) error {
		cfg := s.config(tx)
		points := map[string]*struct {
			p    Point
			l    Limits
			have map[int64]float64 // value by second
		}{}
		for i, in := range list {
			wrong := func(format string, args ...any) error {
				text := fmt.Sprintf(format, args...)
				if len(list) > 1 {
					text = fmt.Sprintf("Reading %d: %s", i+1, text)
				}
				return fault.Invalid("", "%s", text)
			}
			key := code(in.Point)
			x := points[key]
			if x == nil {
				p, ok := s.points.First(tx, func(p Point) bool { return p.Code == key })
				if !ok {
					return wrong("there is no measuring point %q.", in.Point)
				}
				if !p.Active {
					return wrong("point %s is not in use.", key)
				}
				l, err := s.limits.Get(tx, p.LimitsID)
				if err != nil {
					return err
				}
				x = &struct {
					p    Point
					l    Limits
					have map[int64]float64
				}{p, l, map[int64]float64{}}
				for _, r := range s.readings.List(tx, func(r Reading) bool { return r.PointID == p.ID }) {
					x.have[r.At.Unix()] = r.Value
				}
				points[key] = x
			}
			at := in.At.UTC().Truncate(time.Second)
			switch {
			case math.IsNaN(in.Value) || math.IsInf(in.Value, 0) || math.IsNaN(in.Ambient) || math.IsInf(in.Ambient, 0):
				return wrong("the value is not a number.")
			case x.l.Quantity != Temperature && (in.Value < 0 || in.Value > 10000):
				return wrong("%s: a vibration of %g %s is not possible.", key, in.Value, x.l.Unit)
			case x.l.Quantity == Temperature && (in.Value < -100 || in.Value > 2000):
				return wrong("%s: a temperature of %g %s is not plausible.", key, in.Value, x.l.Unit)
			case x.p.Relative && !in.HasAmbient:
				return wrong("%s is judged by its rise above the ambient temperature. Enter that too.", key)
			case at.After(now.Add(5 * time.Minute)):
				return wrong("%s: the time %s is in the future.", key, in.At.Local().Format("2 Jan 2006 15:04"))
			case at.Before(now.AddDate(0, 0, -int(cfg.KeepDays))):
				return wrong("%s: readings are kept for %d days only, this one is older.", key, cfg.KeepDays)
			}
			if old, ok := x.have[at.Unix()]; ok {
				if old == in.Value {
					out.Repeated++
					continue
				}
				return wrong("%s has another value, %g, at the same time.", key, old)
			}
			x.have[at.Unix()] = in.Value
			r := Reading{PointID: x.p.ID, At: at, Value: in.Value, Running: in.Running, By: actor}
			if in.HasAmbient {
				r.Ambient, r.HasAmbient = in.Ambient, true
			}
			if err := s.readings.Insert(tx, &r); err != nil {
				return err
			}
			out.Stored++
		}
		keys := make([]string, 0, len(points))
		for k := range points {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			raised, err := s.judge(tx, points[k].p.ID)
			if err != nil {
				return err
			}
			if raised != "" {
				out.Alerts = append(out.Alerts, raised)
			}
		}
		return nil
	})
	return out, err
}

// valid returns the readings of a point that were not declared wrong, by time.
func (s *Service) valid(tx *store.Tx, point int64) []Reading {
	list := s.readings.List(tx, func(r Reading) bool { return r.PointID == point && !r.Void })
	sort.SliceStable(list, func(a, b int) bool { return list[a].At.Before(list[b].At) })
	return list
}

// judge works out the verdict of a point and raises an alert if needed. It
// returns the number of a new or raised alert.
func (s *Service) judge(tx *store.Tx, id int64) (string, error) {
	p, l, v, err := s.settle(tx, id)
	if err != nil || v.Level < Warning || !p.Active {
		return "", err
	}
	return s.raise(tx, p, l, v)
}

// settle works out the verdict of a point again and stores it.
func (s *Service) settle(tx *store.Tx, id int64) (p Point, l Limits, v Verdict, err error) {
	if p, err = s.points.Get(tx, id); err != nil {
		return
	}
	if l, err = s.limits.Get(tx, p.LimitsID); err != nil {
		return
	}
	v = assess(s.config(tx), p, l, s.valid(tx, id))
	if old, ok := s.verdicts.First(tx, func(x Verdict) bool { return x.PointID == id }); ok {
		v.Meta = old.Meta
		err = s.verdicts.Update(tx, &v)
	} else {
		err = s.verdicts.Insert(tx, &v)
	}
	return
}

// assess judges a point by its readings, which are ordered by time. Only
// readings of the running machine since the last new baseline count.
func assess(cfg Settings, p Point, l Limits, list []Reading) Verdict {
	v := Verdict{PointID: p.ID, Level: Unknown}
	if len(list) > 0 {
		v.LastAt = list[len(list)-1].At
	}
	var run []sample
	for _, r := range list {
		if r.Running && !r.At.Before(p.BaselineFrom) {
			run = append(run, sample{r.At, r.Judged(p)})
		}
	}
	if len(run) == 0 {
		return v
	}
	last := run[len(run)-1]
	v.At, v.Value, v.Level = last.at, last.v, Fine
	first := make([]float64, 0, cfg.BaselineCount)
	for _, x := range run[:min(len(run), int(cfg.BaselineCount))] {
		first = append(first, x.v)
	}
	v.Based, v.Baseline = int64(len(first)), median(first)
	v.HasBase = v.Based == cfg.BaselineCount

	// all reports whether the last readings, as many as must confirm each
	// other, are at or above x.
	all := func(x float64) bool {
		n := int(max(p.Confirm, 1))
		if len(run) < n {
			return false
		}
		for _, r := range run[len(run)-n:] {
			if r.v < x {
				return false
			}
		}
		return true
	}
	var reasons []string
	add := func(level int64, kind, format string, args ...any) {
		if level > v.Level {
			v.Level, v.Kind = level, kind
		}
		reasons = append(reasons, fmt.Sprintf(format, args...))
	}
	now := round(last.v, 2) + " " + l.Unit
	switch {
	case all(l.Alarm):
		add(Alarm, ByLimit, "%s, alarm limit %s", now, round(l.Alarm, 2))
	case all(l.Warn):
		add(Warning, ByLimit, "%s, warning limit %s", now, round(l.Warn, 2))
	}
	if v.HasBase && l.Change > 0 && len(run) > len(first) && all(l.ChangeLevel(v.Baseline)) {
		add(Warning, ByChange, "%s, baseline %s, allowed change %s %s", now, round(v.Baseline, 2), round(l.Change, 2), l.ChangeUnit())
	}
	from := last.at.AddDate(0, 0, -int(cfg.WindowDays))
	begin := sort.Search(len(run), func(i int) bool { return !run[i].at.Before(from) })
	v.Trend = trendOf(daily(run[begin:]), int(cfg.MinDays), l.Alarm)
	if v.Trend.Rising && v.Trend.Left > 0 && v.Trend.Left <= float64(cfg.HorizonDays) {
		add(Warning, ByTrend, "rising by %s %s a week, alarm limit in about %s days", round(v.Trend.PerWeek(), 2), l.Unit, round(v.Trend.Left, 0))
	}
	if n := int(cfg.FrozenCount); p.Sensor && n > 1 && len(run) >= n {
		same := true
		for _, r := range run[len(run)-n:] {
			same = same && r.v == last.v
		}
		if same {
			add(Warning, ByFrozen, "the last %d readings are all %s", n, now)
		}
	}
	v.Reason = strings.Join(reasons, "; ")
	return v
}

// raise opens an alert, or lifts an open one to a higher level. There is never
// more than one unresolved alert for a point.
func (s *Service) raise(tx *store.Tx, p Point, l Limits, v Verdict) (string, error) {
	a, err := s.assets.Get(tx, p.AssetID)
	if err != nil {
		return "", err
	}
	x, open := s.alerts.First(tx, func(x Alert) bool { return x.PointID == p.ID && x.Status != Resolved })
	action := "raised"
	switch {
	case open && v.Level <= x.Level:
		return "", nil
	case open:
		// Whoever has accepted a warning must hear about the alarm.
		action = "raised to alarm"
		x.Level, x.Kind, x.Reason, x.Value, x.ValueAt, x.Status = v.Level, v.Kind, v.Reason, v.Value, v.At, Open
		err = s.alerts.Update(tx, &x)
	case v.Level <= p.QuietLevel && v.At.Before(p.QuietUntil):
		return "", nil
	default:
		x = Alert{PointID: p.ID, AssetID: p.AssetID, Level: v.Level, Kind: v.Kind, Reason: v.Reason, At: v.At, Value: v.Value, ValueAt: v.At, Status: Open}
		err = s.alerts.Insert(tx, &x)
	}
	if err != nil {
		return "", err
	}
	if err := s.audit.Add(tx, "system", action, "alert", x.ID, a.Code+" "+p.Name+": "+v.Reason); err != nil {
		return "", err
	}
	return x.No(), s.notify(tx, x, a, p, l)
}

// VoidReading takes a wrong reading out of the judgement, or puts it back when
// the reason is empty and it was taken out.
func (s *Service) VoidReading(actor string, id int64, reason string) (int64, error) {
	var point int64
	err := s.db.Update(func(tx *store.Tx) error {
		r, err := s.readings.Get(tx, id)
		if err != nil {
			return err
		}
		point = r.PointID
		action := "declared wrong"
		if r.Void {
			r.Void, r.VoidReason, action = false, "", "restored"
		} else {
			if reason == "" {
				return fault.Invalid("reason", "Enter why this reading is wrong.")
			}
			r.Void, r.VoidReason = true, reason
		}
		if err := s.readings.Update(tx, &r); err != nil {
			return err
		}
		if _, err := s.judge(tx, r.PointID); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, action, "point", r.PointID, strings.TrimSpace(fmt.Sprintf("reading %g of %s. %s", r.Value, r.At.Local().Format("2 Jan 2006 15:04"), reason)))
	})
	return point, err
}

// rejudge judges all points that keep accepts.
func (s *Service) rejudge(tx *store.Tx, keep func(Point) bool) error {
	for _, p := range s.points.List(tx, keep) {
		if _, err := s.judge(tx, p.ID); err != nil {
			return err
		}
	}
	return nil
}
