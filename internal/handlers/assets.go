package handlers

import (
	"encoding/csv"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/predictive-maintenance-alert-system/internal/domain"
	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/fault"
	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/web"
)

var criticalities = []web.Option{{Value: "A", Label: "A, stops production"}, {Value: "B", Label: "B, hurts production"}, {Value: "C", Label: "C, can wait"}}

type assetListPage struct {
	F     *web.Form
	Rows  []domain.AssetRow
	Pager web.Pager
}

func (s *server) assetList(c *web.Ctx) error {
	list, err := s.svc.Assets()
	if err != nil {
		return err
	}
	d := assetListPage{F: filled(c, "q")}
	var rows []domain.AssetRow
	q := strings.ToLower(d.F.Get("q"))
	for _, a := range list {
		if q == "" || strings.Contains(strings.ToLower(a.Label()+" "+a.Area+" "+a.Kind), q) {
			rows = append(rows, a)
		}
	}
	d.Rows, d.Pager = web.Paginate(c, rows, 50)
	return c.Render("assets", "Machines", d)
}

func (s *server) assetView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.AssetPage(id)
	if err != nil {
		return err
	}
	return c.Render("asset", v.Code, v)
}

type assetForm struct {
	recordForm
	New           bool
	Criticalities []web.Option
}

func assetData(f *web.Form, id int64) assetForm {
	if id == 0 {
		return assetForm{recordForm{f, "Add machine", "/machines/new", "/machines"}, true, criticalities}
	}
	return assetForm{recordForm{f, "Edit machine", path("/machines/%d/edit", id), path("/machines/%d", id)}, false, criticalities}
}

func (s *server) assetNew(c *web.Ctx) error {
	d := assetData(web.NewForm(map[string]string{"criticality": "B"}), 0)
	return c.Render("asset_form", d.Title, d)
}

func (s *server) assetEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	a, err := s.svc.AssetPage(id)
	if err != nil {
		return err
	}
	d := assetData(web.NewForm(map[string]string{"code": a.Code, "name": a.Name, "area": a.Area, "kind": a.Kind, "criticality": a.Criticality, "speed": optional(a.Speed), "note": a.Note, "active": web.Checked(a.Active)}), id)
	return c.Render("asset_form", d.Title, d)
}

func (s *server) assetSave(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	a := domain.Asset{
		Code: f.Text("code", "Code", 30, true), Name: f.Text("name", "Name", 100, true), Area: f.Text("area", "Area", 60, false), Kind: f.Text("kind", "Type", 60, false),
		Criticality: f.Choice("criticality", "Criticality", criticalities, true), Speed: f.Float("speed", "Speed", 0, 200000, false), Note: f.Text("note", "Note", 1000, false), Active: f.Bool("active"),
	}
	if f.OK() {
		saved, err := s.svc.SaveAsset(c.Actor(), id, a)
		if err == nil {
			return c.Redirect(path("/machines/%d", saved), "ok", "Machine saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d := assetData(f, id)
	return c.RenderInvalid("asset_form", d.Title, d)
}

type measurePage struct {
	recordForm
	Asset  domain.AssetRow
	Points []domain.PointRow
	Rise   bool // a point needs the ambient temperature
}

func (s *server) measureData(f *web.Form, id int64) (measurePage, error) {
	v, err := s.svc.AssetPage(id)
	d := measurePage{recordForm: recordForm{f, "Measure " + v.Code, path("/machines/%d/measure", id), path("/machines/%d", id)}, Asset: v.AssetRow}
	for _, p := range v.Points {
		if p.Active && !p.Sensor {
			d.Points = append(d.Points, p)
			d.Rise = d.Rise || p.Relative
		}
	}
	return d, err
}

func (s *server) measureForm(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	d, err := s.measureData(web.NewForm(map[string]string{"at": web.FormatDateTime(time.Now()), "running": "on"}), id)
	if err != nil {
		return err
	}
	return c.Render("measure", d.Title, d)
}

func (s *server) measureSave(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	d, err := s.measureData(f, id)
	if err != nil {
		return err
	}
	at, running := f.DateTime("at", "Time", true), f.Bool("running")
	ambient, given := f.Float("ambient", "Ambient temperature", -60, 80, false), f.Get("ambient") != ""
	var list []domain.Input
	for _, p := range d.Points {
		name := "v" + whole(p.ID)
		if f.Get(name) == "" {
			continue
		}
		list = append(list, domain.Input{Point: p.Code, At: at, Value: f.Float(name, p.Name, -100, 10000, true), Running: running, Ambient: ambient, HasAmbient: given})
	}
	if len(list) == 0 {
		f.Fail("", "Enter at least one value.")
	}
	if f.OK() {
		out, err := s.svc.AddReadings(c.Actor(), list)
		if err == nil {
			return c.Redirect(path("/machines/%d", id), "ok", storedText(out))
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("measure", d.Title, d)
}

func storedText(out domain.Stored) string {
	text := fmt.Sprintf("%d readings stored.", out.Stored)
	if out.Stored == 1 {
		text = "1 reading stored."
	}
	if out.Repeated > 0 {
		text += fmt.Sprintf(" %d were there already.", out.Repeated)
	}
	if len(out.Alerts) > 0 {
		text += " New alerts: " + strings.Join(out.Alerts, ", ") + "."
	}
	return text
}

type workPage struct {
	recordForm
	Asset domain.AssetRow
}

func (s *server) workData(f *web.Form, id int64) (workPage, error) {
	v, err := s.svc.AssetPage(id)
	return workPage{recordForm{f, "Record work on " + v.Code, path("/machines/%d/work", id), path("/machines/%d", id)}, v.AssetRow}, err
}

func (s *server) workForm(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	d, err := s.workData(web.NewForm(map[string]string{"at": web.FormatDateTime(time.Now())}), id)
	if err != nil {
		return err
	}
	return c.Render("work", d.Title, d)
}

func (s *server) workSave(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	w := domain.Work{AssetID: id, At: f.DateTime("at", "Time", true), What: f.Text("what", "Work", 500, true), Baseline: f.Bool("baseline")}
	if f.OK() {
		err := s.svc.AddWork(c.Actor(), w)
		if err == nil {
			return c.Redirect(path("/machines/%d", id), "ok", "Work recorded.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := s.workData(f, id)
	if err != nil {
		return err
	}
	return c.RenderInvalid("work", d.Title, d)
}

type pointForm struct {
	recordForm
	New    bool
	Asset  domain.AssetRow
	Limits []web.Option
}

func (s *server) pointData(f *web.Form, id, asset int64) (pointForm, error) {
	d := pointForm{recordForm: recordForm{f, "Add measuring point", path("/machines/%d/points/new", asset), path("/machines/%d", asset)}, New: id == 0}
	if id != 0 {
		d.Title, d.Action, d.Back = "Edit measuring point", path("/points/%d/edit", id), path("/points/%d", id)
	}
	v, err := s.svc.AssetPage(asset)
	if err != nil {
		return d, err
	}
	d.Asset = v.AssetRow
	list, err := s.svc.LimitSets()
	for _, l := range list {
		if l.Active {
			d.Limits = append(d.Limits, web.Option{Value: whole(l.ID), Label: fmt.Sprintf("%s, %s: %s / %s %s", l.Code, domain.QuantityNames[l.Quantity], web.FormatFloat(l.Warn), web.FormatFloat(l.Alarm), l.Unit)})
		}
	}
	return d, err
}

func readPoint(f *web.Form) domain.Point {
	return domain.Point{
		Code: f.Text("code", "Code", 40, true), Name: f.Text("name", "Name", 100, true), LimitsID: f.ID("limits_id", "Limits", true), Sensor: f.Bool("sensor"),
		Hours: f.Int("hours", "Hours between readings", 1, 8760, true), Confirm: f.Int("confirm", "Readings in a row", 1, 20, true), Relative: f.Bool("relative"), Active: f.Bool("active"),
	}
}

func (s *server) pointNew(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	d, err := s.pointData(web.NewForm(map[string]string{"hours": "672", "confirm": "1"}), 0, id)
	if err != nil {
		return err
	}
	return c.Render("point_form", d.Title, d)
}

func (s *server) pointCreate(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	p := readPoint(f)
	p.AssetID = id
	return s.pointSave(c, f, 0, p)
}

func (s *server) pointUpdate(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	old, err := s.svc.PointPage(id, time.Now(), time.Now())
	if err != nil {
		return err
	}
	f := c.Form()
	p := readPoint(f)
	p.AssetID = old.AssetID
	return s.pointSave(c, f, id, p)
}

func (s *server) pointSave(c *web.Ctx, f *web.Form, id int64, p domain.Point) error {
	if f.OK() {
		saved, err := s.svc.SavePoint(c.Actor(), id, p)
		if err == nil {
			return c.Redirect(path("/points/%d", saved), "ok", "Measuring point saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := s.pointData(f, id, p.AssetID)
	if err != nil {
		return err
	}
	return c.RenderInvalid("point_form", d.Title, d)
}

func (s *server) pointEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, err := s.svc.PointPage(id, time.Now(), time.Now())
	if err != nil {
		return err
	}
	d, err := s.pointData(web.NewForm(map[string]string{
		"code": p.Code, "name": p.Name, "limits_id": whole(p.LimitsID), "sensor": web.Checked(p.Sensor), "hours": whole(p.Hours), "confirm": whole(p.Confirm),
		"relative": web.Checked(p.Relative), "active": web.Checked(p.Active),
	}), id, p.AssetID)
	if err != nil {
		return err
	}
	return c.Render("point_form", d.Title, d)
}

var periods = []web.Option{{Value: "7", Label: "7 days"}, {Value: "30", Label: "30 days"}, {Value: "90", Label: "90 days"}, {Value: "365", Label: "1 year"}}

func (s *server) loadPoint(c *web.Ctx) (*web.Form, domain.PointPage, error) {
	id, err := c.PathID()
	if err != nil {
		return nil, domain.PointPage{}, err
	}
	f := filled(c, "days")
	days := 90
	for _, o := range periods {
		if o.Value == f.Get("days") {
			days, _ = strconv.Atoi(o.Value) // the options are numbers
		}
	}
	f.Values.Set("days", strconv.Itoa(days))
	now := time.Now()
	v, err := s.svc.PointPage(id, now.AddDate(0, 0, -days), now)
	return f, v, err
}

type pointPage struct {
	domain.PointPage
	F       *web.Form
	Periods []web.Option
	Rows    []readingRow // newest first
	Pager   web.Pager
	Chart   chart
	Export  string
	Name    string // of the quantity
}

type readingRow struct {
	domain.Reading
	Judged float64
	Before bool // from before the present baseline
}

func (s *server) pointView(c *web.Ctx) error {
	f, v, err := s.loadPoint(c)
	if err != nil {
		return err
	}
	d := pointPage{PointPage: v, F: f, Periods: periods, Chart: draw(v), Export: exportLink(c, path("/points/%d/readings.csv", v.ID)), Name: domain.QuantityNames[v.Limits.Quantity]}
	rows := make([]readingRow, 0, len(v.Readings))
	for i := len(v.Readings) - 1; i >= 0; i-- {
		r := v.Readings[i]
		rows = append(rows, readingRow{r, r.Judged(v.Point), r.At.Before(v.BaselineFrom)})
	}
	d.Rows, d.Pager = web.Paginate(c, rows, 50)
	return c.Render("point", v.Asset.Code+" "+v.Name, d)
}

// chart is an SVG drawing in a box of 1000 by 240.
type chart struct {
	Line          string // the readings
	Trend         string
	Warn, Alarm   float64 // heights of the limits
	Base          float64
	Begin         float64 // where the present baseline starts, 0 = outside
	Top, Bottom   float64
	ShowW, ShowA  bool
	ShowB, Usable bool
}

func draw(v domain.PointPage) chart {
	var at []time.Time
	var val []float64
	for _, r := range v.Readings {
		if !r.Void && r.Running {
			at, val = append(at, r.At), append(val, r.Judged(v.Point))
		}
	}
	var c chart
	if len(val) == 0 {
		return c
	}
	c.Usable = true
	c.Top, c.Bottom = val[0], val[0]
	for _, x := range val {
		c.Top, c.Bottom = max(c.Top, x), min(c.Bottom, x)
	}
	if v.Limits.Quantity != domain.Temperature || c.Bottom >= 0 {
		c.Bottom = 0
	}
	// Show the limits unless they would press the readings flat.
	if v.Limits.Warn < 4*c.Top {
		c.Top = max(c.Top, v.Limits.Warn)
	}
	if v.Limits.Alarm < 4*c.Top {
		c.Top = max(c.Top, v.Limits.Alarm)
	}
	c.Top += (c.Top - c.Bottom) * 0.05
	if c.Top <= c.Bottom {
		c.Top = c.Bottom + 1
	}
	y := func(x float64) float64 { return math.Round((1-(x-c.Bottom)/(c.Top-c.Bottom))*2400) / 10 }
	width := v.To.Sub(v.From).Seconds()
	x := func(t time.Time) float64 { return math.Round(t.Sub(v.From).Seconds()/width*10000) / 10 }
	c.Warn, c.Alarm, c.Base = y(v.Limits.Warn), y(v.Limits.Alarm), y(v.Verdict.Baseline)
	c.ShowW, c.ShowA, c.ShowB = c.Warn >= 0, c.Alarm >= 0, v.Verdict.HasBase && c.Base >= 0
	if v.BaselineFrom.After(v.From) && v.BaselineFrom.Before(v.To) {
		c.Begin = x(v.BaselineFrom)
	}
	var b strings.Builder
	pen := byte('M')
	step := max(1, len(val)/1500) // more points than the screen has make the page slow
	for i := range val {
		if i%step != 0 && i != len(val)-1 {
			continue
		}
		fmt.Fprintf(&b, "%c%.1f %.1f", pen, x(at[i]), y(val[i]))
		pen = 'L'
	}
	if len(val) == 1 {
		b.WriteString("h2")
	}
	c.Line = b.String()
	if t := v.Verdict.Trend; t.Rising {
		from := t.Start
		if from.Before(v.From) {
			from = v.From
		}
		start := t.Level - t.Slope*t.End.Sub(from).Hours()/24
		if t.End.After(from) {
			c.Trend = fmt.Sprintf("M%.1f %.1fL%.1f %.1f", x(from), y(start), min(1000, x(t.End)), y(t.Level))
		}
	}
	return c
}

func (s *server) pointExport(c *web.Ctx) error {
	_, v, err := s.loadPoint(c)
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(v.Readings))
	for _, r := range v.Readings {
		ambient := ""
		if r.HasAmbient {
			ambient = web.FormatFloat(r.Ambient)
		}
		rows = append(rows, []string{v.Code, stamp(r.At), web.FormatFloat(r.Value), v.Limits.Unit, strconv.FormatBool(r.Running), ambient, r.By, r.VoidReason})
	}
	return c.CSV(strings.ReplaceAll(v.Code, "/", "-")+".csv", []string{"point", "at", "value", "unit", "running", "ambient", "by", "declared_wrong"}, rows)
}

func (s *server) readingVoid(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	reason := f.Text("reason", "Reason", 200, false)
	if err := formFault(f); err != nil {
		return err
	}
	point, err := s.svc.VoidReading(c.Actor(), id, reason)
	if err != nil {
		return err
	}
	return c.Redirect(path("/points/%d", point), "ok", "Saved. The point was judged again.")
}

func (s *server) importForm(c *web.Ctx) error {
	return c.Render("import", "Import readings", web.NewForm(map[string]string{"separator": ","}))
}

func (s *server) importSave(c *web.Ctx) error {
	f := c.Form()
	text := f.Values.Get("list")
	if raw, err := c.Upload("file"); err == nil && len(raw) > 0 {
		text = strings.TrimPrefix(string(raw), "\ufeff")
	}
	if strings.TrimSpace(text) == "" {
		f.Fail("list", "Choose a file or paste a list.")
	}
	if f.OK() {
		list, err := parseReadings(text)
		var out domain.Stored
		if err == nil {
			out, err = s.svc.AddReadings(c.Actor(), list)
		}
		if err == nil {
			return c.Redirect("/import", "ok", storedText(out))
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("import", "Import readings", f)
}

// parseReadings reads point, time, value, running and ambient. The separator is
// a tab, semicolon or comma. With semicolons, numbers may have a decimal comma.
func parseReadings(text string) ([]domain.Input, error) {
	r := csv.NewReader(strings.NewReader(text))
	first, _, _ := strings.Cut(text, "\n")
	for _, x := range "\t;" {
		if strings.ContainsRune(first, x) {
			r.Comma = x
			break
		}
	}
	r.FieldsPerRecord, r.TrimLeadingSpace = -1, r.Comma != '\t'
	rows, err := r.ReadAll()
	if err != nil {
		return nil, fault.Invalid("list", "The list could not be read: %v", err)
	}
	num := func(s string) (float64, error) {
		if r.Comma != ',' {
			s = strings.Replace(s, ",", ".", 1)
		}
		return strconv.ParseFloat(s, 64)
	}
	var out []domain.Input
	for i, row := range rows {
		for len(row) < 5 {
			row = append(row, "")
		}
		for k := range row {
			row[k] = strings.TrimSpace(row[k])
		}
		if i == 0 && strings.EqualFold(row[0], "point") || strings.Join(row, "") == "" {
			continue // heading or empty line
		}
		wrong := func(what string) error { return fault.Invalid("list", "Line %d: %s", i+1, what) }
		in := domain.Input{Point: row[0], Running: true}
		if in.At, err = parseTime(row[1]); err != nil {
			return nil, wrong("write the time as 2026-12-22 06:30 or 2026-12-22T06:30:00Z.")
		}
		if in.Value, err = num(row[2]); err != nil {
			return nil, wrong(fmt.Sprintf("%q is not a number.", row[2]))
		}
		switch strings.ToLower(row[3]) {
		case "", "1", "yes", "y", "true", "on":
		case "0", "no", "n", "false", "off":
			in.Running = false
		default:
			return nil, wrong("running must be yes or no.")
		}
		if row[4] != "" {
			if in.Ambient, err = num(row[4]); err != nil {
				return nil, wrong(fmt.Sprintf("%q is not a number.", row[4]))
			}
			in.HasAmbient = true
		}
		out = append(out, in)
	}
	if len(out) == 0 {
		return nil, fault.Invalid("list", "There is no reading in the list.")
	}
	return out, nil
}

func parseTime(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02T15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, nil
		}
	}
	return time.ParseInLocation("2006-01-02T15:04", s, time.Local)
}

type posted struct {
	Readings []struct {
		Point   string    `json:"point"`
		At      time.Time `json:"at"`
		Value   *float64  `json:"value"`
		Running *bool     `json:"running"`
		Ambient *float64  `json:"ambient"`
	} `json:"readings"`
}

// apiReadings takes readings of sensors and data collectors.
func (s *server) apiReadings(c *web.Ctx) error {
	var in posted
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	list := make([]domain.Input, 0, len(in.Readings))
	for i, r := range in.Readings {
		if r.Value == nil {
			return fault.Invalid("", "Reading %d has no value.", i+1)
		}
		x := domain.Input{Point: r.Point, At: r.At, Value: *r.Value, Running: r.Running == nil || *r.Running}
		if x.At.IsZero() {
			x.At = time.Now()
		}
		if r.Ambient != nil {
			x.Ambient, x.HasAmbient = *r.Ambient, true
		}
		list = append(list, x)
	}
	out, err := s.svc.AddReadings(c.Actor(), list)
	if err != nil {
		return err
	}
	return c.JSON(200, out)
}

// apiPoints returns the judgement of every point; asset limits the answer.
func (s *server) apiPoints(c *web.Ctx) error {
	list, err := s.svc.Points()
	if err != nil {
		return err
	}
	out := []map[string]any{}
	for _, p := range list {
		if q := c.Query("asset"); q != "" && !strings.EqualFold(q, p.Asset.Code) {
			continue
		}
		v := p.Verdict
		x := map[string]any{
			"point": p.Code, "name": p.Name, "asset": p.Asset.Code, "criticality": p.Asset.Criticality, "quantity": p.Limits.Quantity, "unit": p.Limits.Unit,
			"level": strings.ToLower(domain.LevelName(v.Level)), "reason": v.Reason, "warning_limit": p.Limits.Warn, "alarm_limit": p.Limits.Alarm, "late": p.Late,
		}
		if !v.At.IsZero() {
			x["value"], x["at"] = v.Value, stamp(v.At)
		}
		if v.HasBase {
			x["baseline"] = v.Baseline
		}
		if v.Trend.Rising {
			x["per_week"], x["days_to_alarm"] = v.Trend.PerWeek(), math.Round(v.Trend.Left*10)/10
		}
		out = append(out, x)
	}
	return c.JSON(200, map[string]any{"points": out})
}

// apiAlerts returns unresolved alerts, or those with a status.
func (s *server) apiAlerts(c *web.Ctx) error {
	list, err := s.svc.Alerts(c.Query("status"), "")
	if err != nil {
		return err
	}
	out := []map[string]any{}
	for _, r := range list {
		out = append(out, map[string]any{
			"alert": r.No(), "asset": r.Asset.Code, "area": r.Asset.Area, "criticality": r.Asset.Criticality, "point": r.Point.Code, "level": strings.ToLower(domain.LevelName(r.Level)),
			"kind": r.Kind, "reason": r.Reason, "at": stamp(r.At), "status": r.Status, "work_order": r.Order, "finding": r.Finding,
		})
	}
	return c.JSON(200, map[string]any{"alerts": out})
}
