// Package domain judges vibration and temperature readings of machines: against
// limits, against their own baseline, and by where their trend is heading.
package domain

import (
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/audit"
	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/store"
)

// Quantities that are measured.
const (
	Velocity     = "velocity"
	Acceleration = "acceleration"
	Envelope     = "envelope"
	Temperature  = "temperature"
)

// QuantityNames are the quantities in words.
var QuantityNames = map[string]string{
	Velocity: "Vibration velocity, RMS", Acceleration: "Vibration acceleration", Envelope: "Bearing envelope", Temperature: "Temperature",
}

// Units that belong to a quantity.
var Units = map[string][]string{
	Velocity: {"mm/s", "in/s"}, Acceleration: {"g", "m/s²"}, Envelope: {"gE"}, Temperature: {"°C", "°F"},
}

// Levels of a judgement, from good to bad.
const (
	Unknown = iota // no usable reading yet
	Fine
	Warning
	Alarm
)

// LevelName is a level in words.
func LevelName(level int64) string {
	return map[int64]string{Unknown: "No reading", Fine: "Good", Warning: "Warning", Alarm: "Alarm"}[level]
}

// LevelKind is the badge colour of a level.
func LevelKind(level int64) string {
	return map[int64]string{Unknown: "muted", Fine: "good", Warning: "warn", Alarm: "bad"}[level]
}

// Kinds of reasons for an alert.
const (
	ByLimit  = "limit"  // a limit is reached
	ByChange = "change" // far above the baseline
	ByTrend  = "trend"  // will reach the alarm limit soon
	ByFrozen = "frozen" // the sensor always sends the same value
)

// KindNames are the reasons in words.
var KindNames = map[string]string{ByLimit: "Limit reached", ByChange: "Change from baseline", ByTrend: "Rising trend", ByFrozen: "Frozen sensor"}

// Status of an alert.
const (
	Open         = "open"
	Acknowledged = "acknowledged"
	Resolved     = "resolved"
)

// Finding says what was behind an alert. True means that the alert was right:
// there was a developing fault.
type Finding struct {
	Key, Name string
	True      bool
}

// Findings to choose from when an alert is resolved.
var Findings = []Finding{
	{"bearing", "Bearing wear or damage", true},
	{"lubrication", "Lubrication", true},
	{"imbalance", "Imbalance", true},
	{"misalignment", "Misalignment", true},
	{"looseness", "Looseness or foundation", true},
	{"gear", "Gear damage", true},
	{"belt", "Belt or coupling", true},
	{"electrical", "Electrical fault", true},
	{"cooling", "Blocked or failed cooling", true},
	{"other", "Other fault", true},
	{"process", "Changed operation, no fault", false},
	{"sensor", "Sensor or wiring fault", false},
	{"none", "No fault found", false},
}

// FindingOf returns the finding with a key.
func FindingOf(key string) (Finding, bool) {
	for _, f := range Findings {
		if f.Key == key {
			return f, true
		}
	}
	return Finding{}, false
}

// Settings hold the parameters of the judgement.
type Settings struct {
	store.Meta
	BaselineCount int64 `json:"baseline_count"` // readings that make a baseline
	WindowDays    int64 `json:"window_days"`    // for the trend
	MinDays       int64 `json:"min_days"`       // days with readings that a trend needs
	HorizonDays   int64 `json:"horizon_days"`   // warn when the alarm limit is nearer than this
	FrozenCount   int64 `json:"frozen_count"`   // equal readings that make a sensor suspicious, 0 = off
	KeepDays      int64 `json:"keep_days"`
}

// Limits is a set of limits that many points share, for example one for each
// machine class of a standard.
type Limits struct {
	store.Meta
	Code     string  `json:"code"`
	Name     string  `json:"name"`
	Quantity string  `json:"quantity"`
	Unit     string  `json:"unit"`
	Warn     float64 `json:"warn"`
	Alarm    float64 `json:"alarm"`
	Change   float64 `json:"change"` // allowed change from the baseline: percent, for temperatures degrees; 0 = off
	Source   string  `json:"source"` // where the numbers come from
	Active   bool    `json:"active"`
}

// ChangeUnit is the unit of the allowed change.
func (l Limits) ChangeUnit() string {
	if l.Quantity == Temperature {
		return l.Unit
	}
	return "%"
}

// ChangeLevel is the value at which the change from the baseline is too large.
func (l Limits) ChangeLevel(baseline float64) float64 {
	if l.Quantity == Temperature {
		return baseline + l.Change
	}
	return baseline * (1 + l.Change/100)
}

// Asset is a machine with rotating parts.
type Asset struct {
	store.Meta
	Code        string  `json:"code"`
	Name        string  `json:"name"`
	Area        string  `json:"area"`
	Kind        string  `json:"kind"`
	Criticality string  `json:"criticality"` // A stops production, B hurts, C can wait
	Speed       float64 `json:"speed"`       // 1/min
	Note        string  `json:"note"`
	Active      bool    `json:"active"`
}

// Label is the code with the name.
func (a Asset) Label() string { return strings.TrimSpace(a.Code + " " + a.Name) }

// Point is a place on an asset where one quantity is measured.
type Point struct {
	store.Meta
	AssetID      int64     `json:"asset_id"`
	Code         string    `json:"code"` // unique, used by sensors and imports
	Name         string    `json:"name"`
	LimitsID     int64     `json:"limits_id"`
	Sensor       bool      `json:"sensor"`   // false: measured by hand on a route
	Hours        int64     `json:"hours"`    // expected time between readings
	Confirm      int64     `json:"confirm"`  // readings in a row that must be too high
	Relative     bool      `json:"relative"` // judge the rise above the ambient temperature
	BaselineFrom time.Time `json:"baseline_from"`
	QuietUntil   time.Time `json:"quiet_until"` // no new alert up to QuietLevel until then
	QuietLevel   int64     `json:"quiet_level"`
	Active       bool      `json:"active"`
}

// Reading is one measured value.
type Reading struct {
	store.Meta
	PointID    int64     `json:"point_id"`
	At         time.Time `json:"at"`
	Value      float64   `json:"value"`
	Running    bool      `json:"running"`
	Ambient    float64   `json:"ambient"`
	HasAmbient bool      `json:"has_ambient"`
	By         string    `json:"by"`
	Void       bool      `json:"void"`
	VoidReason string    `json:"void_reason"`
}

// Judged is the number that is compared with the limits.
func (r Reading) Judged(p Point) float64 {
	if p.Relative {
		return r.Value - r.Ambient
	}
	return r.Value
}

// Verdict is the latest judgement of a point. It is stored, so that lists do
// not have to go through all readings.
type Verdict struct {
	store.Meta
	PointID  int64     `json:"point_id"`
	LastAt   time.Time `json:"last_at"` // of any valid reading, also of a stopped machine
	At       time.Time `json:"at"`      // of the last reading of the running machine
	Value    float64   `json:"value"`   // judged value
	Level    int64     `json:"level"`
	Kind     string    `json:"kind"`
	Reason   string    `json:"reason"`
	Based    int64     `json:"based"`    // readings in the baseline
	Baseline float64   `json:"baseline"` // valid when Based reaches the setting
	HasBase  bool      `json:"has_base"`
	Trend    Trend     `json:"trend"`
}

// Alert asks somebody to look at a machine.
type Alert struct {
	store.Meta
	PointID    int64     `json:"point_id"`
	AssetID    int64     `json:"asset_id"`
	Level      int64     `json:"level"` // highest so far
	Kind       string    `json:"kind"`
	Reason     string    `json:"reason"`
	At         time.Time `json:"at"`       // reading that raised it first
	ValueAt    time.Time `json:"value_at"` // reading with Value
	Value      float64   `json:"value"`
	Status     string    `json:"status"`
	AckBy      string    `json:"ack_by"`
	AckAt      time.Time `json:"ack_at"`
	Plan       string    `json:"plan"`
	Order      string    `json:"order"` // number of the work order in another system
	Finding    string    `json:"finding"`
	Note       string    `json:"note"`
	DoneAt     time.Time `json:"done_at"` // when the work was done or the machine was looked at
	ResolvedBy string    `json:"resolved_by"`
	ResolvedAt time.Time `json:"resolved_at"`
}

// No is the number shown to people.
func (a Alert) No() string { return "AL-" + strconv.FormatInt(a.ID, 10) }

// Confirmed reports whether the alert was right.
func (a Alert) Confirmed() bool {
	f, _ := FindingOf(a.Finding)
	return a.Status == Resolved && f.True
}

// FindingName is the finding in words.
func (a Alert) FindingName() string { f, _ := FindingOf(a.Finding); return f.Name }

// Breakdown is an unplanned stop of an asset.
type Breakdown struct {
	store.Meta
	AssetID int64     `json:"asset_id"`
	At      time.Time `json:"at"`
	Hours   float64   `json:"hours"`
	Cause   string    `json:"cause"`
	By      string    `json:"by"`
	AlertID int64     `json:"alert_id"` // the alert that had warned, 0 = none
}

// Work is maintenance outside of alerts, such as a planned bearing change.
type Work struct {
	store.Meta
	AssetID  int64     `json:"asset_id"`
	At       time.Time `json:"at"`
	What     string    `json:"what"`
	By       string    `json:"by"`
	Baseline bool      `json:"baseline"` // new baselines began
}

// Recipient gets alerts by e-mail.
type Recipient struct {
	store.Meta
	Name   string `json:"name"`
	Email  string `json:"email"`
	Level  int64  `json:"level"` // lowest level
	Area   string `json:"area"`  // empty = all
	Active bool   `json:"active"`
}

// MailServer takes the messages. The password is not stored: it comes from the
// environment of the program.
type MailServer struct {
	store.Meta
	Addr string `json:"addr"` // HOST:PORT, empty = no messages
	User string `json:"user"`
	From string `json:"from"`
}

// Mail is a message on its way.
type Mail struct {
	store.Meta
	AlertID int64     `json:"alert_id"` // 0 = test
	To      string    `json:"to"`
	Subject string    `json:"subject"`
	Body    string    `json:"body"`
	Tries   int64     `json:"tries"`
	Next    time.Time `json:"next"`
	SentAt  time.Time `json:"sent_at"`
	Problem string    `json:"problem"`
	GivenUp bool      `json:"given_up"`
}

// Service holds the rules of the application.
type Service struct {
	db         *store.DB
	audit      *audit.Log
	post       func(MailServer) (Post, error)
	servers    *store.Table[MailServer, *MailServer]
	settings   *store.Table[Settings, *Settings]
	limits     *store.Table[Limits, *Limits]
	assets     *store.Table[Asset, *Asset]
	points     *store.Table[Point, *Point]
	readings   *store.Table[Reading, *Reading]
	verdicts   *store.Table[Verdict, *Verdict]
	alerts     *store.Table[Alert, *Alert]
	breakdowns *store.Table[Breakdown, *Breakdown]
	works      *store.Table[Work, *Work]
	recipients *store.Table[Recipient, *Recipient]
	mails      *store.Table[Mail, *Mail]
}

// New registers the tables. post connects to a mail server.
func New(db *store.DB, log *audit.Log, post func(MailServer) (Post, error)) *Service {
	return &Service{
		db:         db,
		audit:      log,
		post:       post,
		servers:    store.NewTable[MailServer](db, "mail_servers"),
		settings:   store.NewTable[Settings](db, "settings"),
		limits:     store.NewTable[Limits](db, "limits"),
		assets:     store.NewTable[Asset](db, "assets"),
		points:     store.NewTable[Point](db, "points"),
		readings:   store.NewTable[Reading](db, "readings"),
		verdicts:   store.NewTable[Verdict](db, "verdicts"),
		alerts:     store.NewTable[Alert](db, "alerts"),
		breakdowns: store.NewTable[Breakdown](db, "breakdowns"),
		works:      store.NewTable[Work](db, "works"),
		recipients: store.NewTable[Recipient](db, "recipients"),
		mails:      store.NewTable[Mail](db, "mails"),
	}
}
