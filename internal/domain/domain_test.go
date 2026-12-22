package domain

import (
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/audit"
	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/store"
)

var noon = time.Date(2026, 3, 2, 12, 0, 0, 0, time.Local)

func series(v ...float64) []sample {
	var out []sample
	for i, x := range v {
		out = append(out, sample{noon.AddDate(0, 0, i), x})
	}
	return out
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-3 }

func TestTrend(t *testing.T) {
	// A straight line: 0.1 a day, 1.0 below the limit, so 10 days are left.
	x := trendOf(series(3, 3.1, 3.2, 3.3, 3.4, 3.5), 6, 4.5)
	if !x.Rising || !near(x.Slope, 0.1) || !near(x.Left, 10) || !near(x.Level, 3.5) {
		t.Errorf("line: %+v", x)
	}
	// One wild reading must not turn the trend.
	if x := trendOf(series(3, 3.1, 3.2, 9, 3.4, 3.5, 3.6, 3.7), 6, 4.5); !x.Rising || x.Slope < 0.09 || x.Slope > 0.12 {
		t.Errorf("outlier: %+v", x)
	}
	for name, v := range map[string][]float64{
		"noise": {3, 3.2, 2.9, 3.1, 3, 3.2, 2.9, 3.1}, "constant": {3, 3, 3, 3, 3, 3}, "falling": {4, 3.8, 3.6, 3.4, 3.2, 3}, "short": {3, 3.5, 4},
	} {
		if x := trendOf(series(v...), 6, 4.5); x.Rising || x.Left != 0 {
			t.Errorf("%s: %+v", name, x)
		}
	}
	// The range contains the estimate.
	if x := trendOf(series(3, 3.05, 3.2, 3.18, 3.4, 3.42, 3.6, 3.55), 6, 4.5); !x.Rising || x.Early > x.Left || x.Late != 0 && x.Late < x.Left {
		t.Errorf("range: %+v", x)
	}
	// Above the limit there is no time left to tell.
	if x := trendOf(series(3, 3.1, 3.2, 3.3, 3.4, 3.5), 6, 3.2); !x.Rising || x.Left != 0 {
		t.Errorf("above: %+v", x)
	}
	if x := trendOf(nil, 6, 1); x.Days != 0 {
		t.Errorf("nothing: %+v", x)
	}
}

func TestDaily(t *testing.T) {
	d := daily([]sample{{noon, 1}, {noon.Add(time.Hour), 9}, {noon.Add(2 * time.Hour), 2}, {noon.AddDate(0, 0, 1), 4}, {noon.AddDate(0, 0, 1).Add(time.Hour), 6}})
	if len(d) != 2 || d[0].v != 2 || d[1].v != 5 {
		t.Errorf("%+v", d)
	}
}

func TestAssess(t *testing.T) {
	cfg := Settings{BaselineCount: 3, WindowDays: 60, MinDays: 6, HorizonDays: 30, FrozenCount: 4, KeepDays: 400}
	vel := Limits{Quantity: Velocity, Unit: "mm/s", Warn: 4, Alarm: 7, Change: 50}
	read := func(v ...float64) []Reading {
		var out []Reading
		for i, x := range v {
			out = append(out, Reading{At: noon.Add(time.Duration(i) * time.Hour), Value: x, Running: true})
		}
		return out
	}
	stopped := read(2, 2, 2, 2.1, 0)
	stopped[4].Running = false
	for name, x := range map[string]struct {
		p     Point
		list  []Reading
		level int64
		kind  string
	}{
		"nothing":        {Point{Confirm: 1}, nil, Unknown, ""},
		"good":           {Point{Confirm: 1}, read(2, 2, 2.2, 2.1), Fine, ""},
		"warning":        {Point{Confirm: 1}, read(2, 2, 2.2, 4), Warning, ByLimit},
		"alarm":          {Point{Confirm: 1}, read(2, 2, 2.2, 7.5), Alarm, ByLimit},
		"change":         {Point{Confirm: 1}, read(2, 2, 2.2, 3), Warning, ByChange},
		"single spike":   {Point{Confirm: 2}, read(2, 2, 2.2, 7.5), Fine, ""},
		"confirmed":      {Point{Confirm: 2}, read(2, 2, 2.2, 7.5, 8), Alarm, ByLimit},
		"mixed levels":   {Point{Confirm: 2}, read(2, 2, 2.2, 5, 8), Warning, ByLimit},
		"frozen":         {Point{Confirm: 1, Sensor: true}, read(2, 2.1, 2.1, 2.1, 2.1), Warning, ByFrozen},
		"equal by hand":  {Point{Confirm: 1}, read(2, 2.1, 2.1, 2.1, 2.1), Fine, ""},
		"stopped":        {Point{Confirm: 1}, stopped, Fine, ""},
		"after a repair": {Point{Confirm: 1, BaselineFrom: noon.Add(3 * time.Hour)}, read(8, 8, 8, 2), Fine, ""},
	} {
		v := assess(cfg, x.p, vel, x.list)
		if v.Level != x.level || v.Kind != x.kind {
			t.Errorf("%s: %+v", name, v)
		}
	}
	rise := Limits{Quantity: Temperature, Unit: "°C", Warn: 40, Alarm: 60, Change: 10}
	if v := assess(cfg, Point{Confirm: 1, Relative: true}, rise, []Reading{{At: noon, Value: 65, Ambient: 30, Running: true}}); v.Level != Fine || v.Value != 35 {
		t.Errorf("rise: %+v", v)
	}
}

type fakePost struct {
	fail bool
	sent []string
}

func (f *fakePost) Send(to, subject, _ string) error {
	if f.fail {
		return errors.New("down")
	}
	f.sent = append(f.sent, to+" "+subject)
	return nil
}

func TestLifeOfAnAlert(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	post := &fakePost{fail: true}
	s := New(db, audit.New(db), func(MailServer) (Post, error) { return post, nil })
	if err := db.Load(); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SaveMailServer("a", MailServer{Addr: "mail.example.com:587", From: "alerts@example.com"}))
	must(s.SaveRecipient("a", 0, Recipient{Name: "Ann", Email: "ann@example.com", Level: Alarm}))
	l, err := s.SaveLimits("a", 0, Limits{Code: "V", Quantity: Velocity, Unit: "mm/s", Warn: 4, Alarm: 7, Source: "manual", Active: true})
	must(err)
	a, err := s.SaveAsset("a", 0, Asset{Code: "P1", Name: "Pump", Criticality: "A"})
	must(err)
	p, err := s.SavePoint("a", 0, Point{AssetID: a, Code: "P1-V", Name: "DE", LimitsID: l, Hours: 24, Confirm: 1})
	must(err)
	now := time.Now()
	add := func(ago time.Duration, v float64) Stored {
		t.Helper()
		out, err := s.AddReadings("a", []Input{{Point: "p1-v", At: now.Add(-ago), Value: v, Running: true}})
		must(err)
		return out
	}
	if out := add(5*time.Hour, 5); len(out.Alerts) != 1 {
		t.Fatalf("no warning: %+v", out)
	}
	if out := add(5*time.Hour, 5); out.Repeated != 1 || out.Stored != 0 {
		t.Errorf("repeated: %+v", out)
	}
	must(s.Acknowledge("b", 1, "Look at it", ""))
	if out := add(4*time.Hour, 5.5); len(out.Alerts) != 0 {
		t.Errorf("a second alert for the same thing: %+v", out)
	}
	if out := add(3*time.Hour, 8); len(out.Alerts) != 1 {
		t.Errorf("alarm not raised: %+v", out)
	}
	x, _, err := s.AlertByID(1)
	must(err)
	if x.Level != Alarm || x.Status != Open {
		t.Errorf("after the alarm: %+v", x.Alert)
	}
	// A failed message is tried again later.
	must(s.Deliver(now.Add(time.Minute)))
	post.fail = false
	must(s.Deliver(now.Add(90 * time.Second)))
	if len(post.sent) != 0 {
		t.Error("tried again too early")
	}
	must(s.Deliver(now.Add(10 * time.Minute)))
	must(s.Deliver(now.Add(20 * time.Minute)))
	if len(post.sent) != 1 || !strings.Contains(post.sent[0], "Alarm: P1 Pump, DE") {
		t.Errorf("messages: %q", post.sent)
	}

	if err := s.Resolve("b", 1, Resolution{Finding: "bearing", DoneAt: now}); err == nil {
		t.Error("resolved although nothing changed")
	}
	must(s.Resolve("b", 1, Resolution{Finding: "bearing", DoneAt: now.Add(-2 * time.Hour), Baseline: true}))
	if out := add(time.Hour, 2); len(out.Alerts) != 0 {
		t.Errorf("alert after the repair: %+v", out)
	}
	v, err := s.PointPage(p, now.Add(-24*time.Hour), now)
	must(err)
	if v.Verdict.Level != Fine || v.Verdict.Based != 1 || len(v.Readings) != 4 {
		t.Errorf("after the repair: %+v", v.Verdict)
	}
	// Quiet for warnings, but not for an alarm.
	if out := add(50*time.Minute, 5); len(out.Alerts) != 1 {
		t.Fatalf("second alert: %+v", out)
	}
	must(s.Resolve("b", 2, Resolution{Finding: "process", DoneAt: now, QuietUntil: now.AddDate(0, 0, 7)}))
	if out := add(40*time.Minute, 5.1); len(out.Alerts) != 0 {
		t.Errorf("not quiet: %+v", out)
	}
	if out := add(30*time.Minute, 7.1); len(out.Alerts) != 1 {
		t.Errorf("alarm kept quiet: %+v", out)
	}
	b, err := s.AddBreakdown("b", Breakdown{AssetID: a, At: now.Add(-10 * time.Minute), Hours: 4, Cause: "Bearing"})
	must(err)
	if b.AlertID == 0 {
		t.Error("the alert before the breakdown was not found")
	}
	r, err := s.Report(now.Add(-24*time.Hour), now.Add(time.Hour))
	must(err)
	if r.Raised != 3 || r.Resolved != 2 || r.RightPercent() != 50 || r.WarnedPercent() != 100 || r.Lead.Round(time.Second) != 3*time.Hour {
		t.Errorf("report: %+v", r)
	}
	if _, err := s.AddReadings("a", []Input{{Point: "P1-V", At: now.Add(time.Hour), Value: 1}}); err == nil {
		t.Error("a reading from the future was stored")
	}
}
