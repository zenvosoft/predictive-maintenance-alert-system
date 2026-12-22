package domain

import (
	"sort"
	"strings"
	"time"

	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/audit"
	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/store"
)

// PointRow is a point with everything that lists show.
type PointRow struct {
	Point
	Asset   Asset
	Limits  Limits
	Verdict Verdict
	Next    time.Time
	Late    bool // no reading for too long
	AlertID int64
}

// LevelText is the judgement in words. A point without current readings is not
// called good.
func (r PointRow) LevelText() string {
	switch {
	case !r.Active:
		return "Not in use"
	case r.Late && r.Verdict.Level <= Fine && r.Sensor:
		return "Sensor silent"
	case r.Late && r.Verdict.Level <= Fine:
		return "Reading due"
	}
	return LevelName(r.Verdict.Level)
}

// LevelKind is the badge colour.
func (r PointRow) LevelKind() string {
	switch {
	case !r.Active:
		return "muted"
	case r.Late && r.Verdict.Level <= Fine:
		return "info"
	}
	return LevelKind(r.Verdict.Level)
}

// Changed is the difference to the baseline: percent, for temperatures degrees.
func (r PointRow) Changed() float64 {
	if r.Limits.Quantity == Temperature {
		return r.Verdict.Value - r.Verdict.Baseline
	}
	if r.Verdict.Baseline == 0 {
		return 0
	}
	return (r.Verdict.Value/r.Verdict.Baseline - 1) * 100
}

func (s *Service) pointRows(tx *store.Tx, keep func(Point) bool) []PointRow {
	now := time.Now()
	verdicts := map[int64]Verdict{}
	for _, v := range s.verdicts.List(tx, nil) {
		verdicts[v.PointID] = v
	}
	alerts := map[int64]int64{}
	for _, x := range s.alerts.List(tx, func(x Alert) bool { return x.Status != Resolved }) {
		alerts[x.PointID] = x.ID
	}
	var out []PointRow
	for _, p := range s.points.List(tx, keep) {
		r := PointRow{Point: p, Verdict: verdicts[p.ID], AlertID: alerts[p.ID]}
		r.Asset, _ = s.assets.Get(tx, p.AssetID)
		r.Limits, _ = s.limits.Get(tx, p.LimitsID)
		r.Next = p.next(r.Verdict)
		r.Late = p.Active && r.Asset.Active && now.After(r.Next)
		out = append(out, r)
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].Asset.Code != out[b].Asset.Code {
			return out[a].Asset.Code < out[b].Asset.Code
		}
		return out[a].Code < out[b].Code
	})
	return out
}

// AssetRow is an asset with the worst judgement of its points.
type AssetRow struct {
	Asset
	Points []PointRow
	Level  int64
	Late   int
	Left   float64 // least days until an alarm limit, 0 = no trend
	Alerts int
}

// LevelText is the state of the asset in words.
func (r AssetRow) LevelText() string {
	if !r.Active {
		return "Not in use"
	}
	return LevelName(r.Level)
}

// LevelKind is the badge colour.
func (r AssetRow) LevelKind() string {
	if !r.Active {
		return "muted"
	}
	return LevelKind(r.Level)
}

func (s *Service) assetRows(tx *store.Tx, keep func(Asset) bool) []AssetRow {
	byAsset := map[int64][]PointRow{}
	for _, p := range s.pointRows(tx, nil) {
		byAsset[p.AssetID] = append(byAsset[p.AssetID], p)
	}
	var out []AssetRow
	for _, a := range s.assets.List(tx, keep) {
		r := AssetRow{Asset: a, Points: byAsset[a.ID]}
		for _, p := range r.Points {
			if !p.Active {
				continue
			}
			r.Level = max(r.Level, p.Verdict.Level)
			if p.Late {
				r.Late++
			}
			if p.AlertID != 0 {
				r.Alerts++
			}
			if t := p.Verdict.Trend; t.Left > 0 && (r.Left == 0 || t.Left < r.Left) {
				r.Left = t.Left
			}
		}
		out = append(out, r)
	}
	// Worst first, and among equals the machine that matters most.
	sort.SliceStable(out, func(a, b int) bool {
		x, y := out[a], out[b]
		switch {
		case x.Active != y.Active:
			return x.Active
		case x.Level != y.Level:
			return x.Level > y.Level
		case x.Criticality != y.Criticality:
			return x.Criticality < y.Criticality
		}
		return x.Code < y.Code
	})
	return out
}

// Assets lists all assets, those in the worst state first.
func (s *Service) Assets() ([]AssetRow, error) {
	var out []AssetRow
	err := s.db.View(func(tx *store.Tx) error { out = s.assetRows(tx, nil); return nil })
	return out, err
}

// Points lists all points, by asset.
func (s *Service) Points() ([]PointRow, error) {
	var out []PointRow
	err := s.db.View(func(tx *store.Tx) error {
		out = s.pointRows(tx, func(p Point) bool { return p.Active })
		return nil
	})
	return out, err
}

// AssetPage is everything on the page of an asset.
type AssetPage struct {
	AssetRow
	Alerts     []AlertRow
	Works      []Work
	Breakdowns []Breakdown
	History    []audit.Entry
}

// AssetPage collects the page of an asset.
func (s *Service) AssetPage(id int64) (AssetPage, error) {
	var v AssetPage
	err := s.db.View(func(tx *store.Tx) error {
		if _, err := s.assets.Get(tx, id); err != nil {
			return err
		}
		v.AssetRow = s.assetRows(tx, func(a Asset) bool { return a.ID == id })[0]
		v.Alerts = s.alertRows(tx, func(x Alert) bool { return x.AssetID == id })
		v.Works = s.works.List(tx, func(w Work) bool { return w.AssetID == id })
		sort.SliceStable(v.Works, func(a, b int) bool { return v.Works[a].At.After(v.Works[b].At) })
		v.Breakdowns = s.breakdowns.List(tx, func(b Breakdown) bool { return b.AssetID == id })
		sort.SliceStable(v.Breakdowns, func(a, b int) bool { return v.Breakdowns[a].At.After(v.Breakdowns[b].At) })
		v.History = s.audit.For(tx, "asset", id)
		return nil
	})
	return v, err
}

// PointPage is everything on the page of a point.
type PointPage struct {
	PointRow
	From, To time.Time
	Readings []Reading // of the period, oldest first, wrong ones included
	Alerts   []AlertRow
	History  []audit.Entry
}

// PointPage collects the page of a point with the readings of a period.
func (s *Service) PointPage(id int64, from, to time.Time) (PointPage, error) {
	v := PointPage{From: from, To: to}
	err := s.db.View(func(tx *store.Tx) error {
		if _, err := s.points.Get(tx, id); err != nil {
			return err
		}
		v.PointRow = s.pointRows(tx, func(p Point) bool { return p.ID == id })[0]
		v.Readings = s.readings.List(tx, func(r Reading) bool { return r.PointID == id && !r.At.Before(from) && !r.At.After(to) })
		sort.SliceStable(v.Readings, func(a, b int) bool { return v.Readings[a].At.Before(v.Readings[b].At) })
		v.Alerts = s.alertRows(tx, func(x Alert) bool { return x.PointID == id })
		v.History = s.audit.For(tx, "point", id)
		return nil
	})
	return v, err
}

// AlertRow is an alert with its machine and the present state of the point.
type AlertRow struct {
	Alert
	Asset Asset
	Point Point
	Unit  string
	Now   Verdict
}

// Calm reports that the point is no longer too high, although the alert is open.
func (r AlertRow) Calm() bool { return r.Status != Resolved && r.Now.Level == Fine }

func (s *Service) alertRows(tx *store.Tx, keep func(Alert) bool) []AlertRow {
	verdicts := map[int64]Verdict{}
	for _, v := range s.verdicts.List(tx, nil) {
		verdicts[v.PointID] = v
	}
	var out []AlertRow
	for _, x := range s.alerts.List(tx, keep) {
		r := AlertRow{Alert: x, Now: verdicts[x.PointID]}
		r.Asset, _ = s.assets.Get(tx, x.AssetID)
		r.Point, _ = s.points.Get(tx, x.PointID)
		l, _ := s.limits.Get(tx, r.Point.LimitsID)
		r.Unit = l.Unit
		out = append(out, r)
	}
	rank := map[string]int{Open: 0, Acknowledged: 1, Resolved: 2}
	sort.SliceStable(out, func(a, b int) bool {
		x, y := out[a], out[b]
		switch {
		case rank[x.Status] != rank[y.Status]:
			return rank[x.Status] < rank[y.Status]
		case x.Status != Resolved && x.Level != y.Level:
			return x.Level > y.Level
		case x.Status != Resolved && x.Asset.Criticality != y.Asset.Criticality:
			return x.Asset.Criticality < y.Asset.Criticality
		}
		return x.ID > y.ID
	})
	return out
}

// Alerts lists alerts, the most urgent first. status "" means all unresolved.
func (s *Service) Alerts(status, q string) ([]AlertRow, error) {
	var out []AlertRow
	err := s.db.View(func(tx *store.Tx) error {
		for _, r := range s.alertRows(tx, func(x Alert) bool {
			return status == "" && x.Status != Resolved || status == "all" || x.Status == status
		}) {
			if q == "" || strings.Contains(strings.ToLower(r.No()+" "+r.Asset.Label()+" "+r.Asset.Area+" "+r.Point.Name+" "+r.Reason+" "+r.Order), strings.ToLower(q)) {
				out = append(out, r)
			}
		}
		return nil
	})
	return out, err
}

// AlertByID returns an alert and its history.
func (s *Service) AlertByID(id int64) (AlertRow, []audit.Entry, error) {
	var r AlertRow
	var h []audit.Entry
	err := s.db.View(func(tx *store.Tx) error {
		if _, err := s.alerts.Get(tx, id); err != nil {
			return err
		}
		r = s.alertRows(tx, func(x Alert) bool { return x.ID == id })[0]
		h = s.audit.For(tx, "alert", id)
		return nil
	})
	return r, h, err
}

// Forecast lists the points whose values really rise, the most urgent first.
func (s *Service) Forecast() ([]PointRow, error) {
	var out []PointRow
	err := s.db.View(func(tx *store.Tx) error {
		for _, r := range s.pointRows(tx, func(p Point) bool { return p.Active }) {
			if r.Verdict.Trend.Rising && r.Asset.Active {
				out = append(out, r)
			}
		}
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].Verdict.Trend.Left < out[b].Verdict.Trend.Left })
	return out, err
}

// BreakdownRow is a breakdown with its machine.
type BreakdownRow struct {
	Breakdown
	Asset Asset
	Alert Alert
}

// Ahead is how long before the breakdown the alert came.
func (r BreakdownRow) Ahead() time.Duration {
	if r.AlertID == 0 {
		return 0
	}
	return r.At.Sub(r.Alert.At)
}

func (s *Service) breakdownRows(tx *store.Tx, keep func(Breakdown) bool) []BreakdownRow {
	var out []BreakdownRow
	for _, b := range s.breakdowns.List(tx, keep) {
		r := BreakdownRow{Breakdown: b}
		r.Asset, _ = s.assets.Get(tx, b.AssetID)
		if b.AlertID != 0 {
			r.Alert, _ = s.alerts.Get(tx, b.AlertID)
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].At.After(out[b].At) })
	return out
}

// Breakdowns lists all breakdowns, the latest first.
func (s *Service) Breakdowns() ([]BreakdownRow, error) {
	var out []BreakdownRow
	err := s.db.View(func(tx *store.Tx) error { out = s.breakdownRows(tx, nil); return nil })
	return out, err
}

// Count is one line of a tally.
type Count struct {
	Name string
	True bool
	N    int
}

// Report tells how good the alerts were in a period.
type Report struct {
	Raised     int
	Resolved   int
	Right      int // resolved alerts with a real fault
	Findings   []Count
	Kinds      []KindCount
	React      time.Duration // average time from alert to acknowledgement
	Lead       time.Duration // average time from alert to the repair, right alerts only
	Breakdowns []BreakdownRow
	Warned     int
	Hours      float64 // lost in breakdowns
}

// KindCount compares the kinds of reasons.
type KindCount struct {
	Kind            string
	Resolved, Right int
}

// Percent is right ÷ resolved × 100.
func (k KindCount) Percent() float64 { return percent(k.Right, k.Resolved) }

// RightPercent is alerts with a real fault ÷ resolved alerts × 100.
func (r Report) RightPercent() float64 { return percent(r.Right, r.Resolved) }

// WarnedPercent is breakdowns with an alert before ÷ all breakdowns × 100.
func (r Report) WarnedPercent() float64 { return percent(r.Warned, len(r.Breakdowns)) }

func percent(part, whole int) float64 {
	if whole == 0 {
		return 0
	}
	return float64(part) / float64(whole) * 100
}

// Report looks at the alerts raised and resolved, and the breakdowns, in a period.
func (s *Service) Report(from, to time.Time) (Report, error) {
	var r Report
	in := func(t time.Time) bool { return !t.Before(from) && t.Before(to) }
	err := s.db.View(func(tx *store.Tx) error {
		found := map[string]int{}
		kinds := map[string]*KindCount{}
		var react, lead time.Duration
		seen := 0
		for _, x := range s.alerts.List(tx, nil) {
			if in(x.CreatedAt) {
				r.Raised++
			}
			if x.Status != Resolved || !in(x.ResolvedAt) {
				continue
			}
			r.Resolved++
			found[x.Finding]++
			k := kinds[x.Kind]
			if k == nil {
				k = &KindCount{Kind: KindNames[x.Kind]}
				kinds[x.Kind] = k
			}
			k.Resolved++
			if x.Confirmed() {
				r.Right++
				k.Right++
				lead += x.DoneAt.Sub(x.At)
			}
			if !x.AckAt.IsZero() {
				seen++
				react += x.AckAt.Sub(x.CreatedAt)
			}
		}
		if seen > 0 {
			r.React = react / time.Duration(seen)
		}
		if r.Right > 0 {
			r.Lead = lead / time.Duration(r.Right)
		}
		for _, f := range Findings {
			if n := found[f.Key]; n > 0 {
				r.Findings = append(r.Findings, Count{f.Name, f.True, n})
			}
		}
		for _, k := range []string{ByLimit, ByChange, ByTrend, ByFrozen} {
			if kinds[k] != nil {
				r.Kinds = append(r.Kinds, *kinds[k])
			}
		}
		r.Breakdowns = s.breakdownRows(tx, func(b Breakdown) bool { return in(b.At) })
		for _, b := range r.Breakdowns {
			r.Hours += b.Hours
			if b.AlertID != 0 {
				r.Warned++
			}
		}
		return nil
	})
	return r, err
}
