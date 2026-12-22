// Package handlers connects the web pages and the API to the domain.
package handlers

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/predictive-maintenance-alert-system/internal/domain"
	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/auth"
	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/fault"
	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/web"
)

type server struct{ svc *domain.Service }

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service) {
	s := &server{svc: svc}

	app.Page("GET /dashboard", auth.Viewer, s.dashboard)

	app.Page("GET /alerts", auth.Viewer, s.alertList)
	app.Page("GET /alerts/export.csv", auth.Viewer, s.alertExport)
	app.Page("GET /alerts/{id}", auth.Viewer, s.alertView)
	app.Page("POST /alerts/{id}/acknowledge", auth.Operator, s.alertAcknowledge)
	app.Page("POST /alerts/{id}/resolve", auth.Operator, s.alertResolve)

	app.Page("GET /machines", auth.Viewer, s.assetList)
	app.Page("GET /machines/new", auth.Supervisor, s.assetNew)
	app.Page("POST /machines/new", auth.Supervisor, s.assetSave)
	app.Page("GET /machines/{id}", auth.Viewer, s.assetView)
	app.Page("GET /machines/{id}/edit", auth.Supervisor, s.assetEdit)
	app.Page("POST /machines/{id}/edit", auth.Supervisor, s.assetSave)
	app.Page("GET /machines/{id}/measure", auth.Operator, s.measureForm)
	app.Page("POST /machines/{id}/measure", auth.Operator, s.measureSave)
	app.Page("GET /machines/{id}/work", auth.Operator, s.workForm)
	app.Page("POST /machines/{id}/work", auth.Operator, s.workSave)
	app.Page("GET /machines/{id}/points/new", auth.Supervisor, s.pointNew)
	app.Page("POST /machines/{id}/points/new", auth.Supervisor, s.pointCreate)
	app.Page("GET /points/{id}", auth.Viewer, s.pointView)
	app.Page("GET /points/{id}/readings.csv", auth.Viewer, s.pointExport)
	app.Page("GET /points/{id}/edit", auth.Supervisor, s.pointEdit)
	app.Page("POST /points/{id}/edit", auth.Supervisor, s.pointUpdate)
	app.Page("POST /readings/{id}/void", auth.Supervisor, s.readingVoid)

	app.Page("GET /route", auth.Viewer, s.route)
	app.Page("GET /forecast", auth.Viewer, s.forecast)
	app.Page("GET /import", auth.Operator, s.importForm)
	app.Page("POST /import", auth.Operator, s.importSave)

	app.Page("GET /breakdowns", auth.Viewer, s.breakdownList)
	app.Page("GET /breakdowns/new", auth.Operator, s.breakdownNew)
	app.Page("POST /breakdowns/new", auth.Operator, s.breakdownSave)
	app.Page("POST /breakdowns/{id}/delete", auth.Supervisor, s.breakdownDelete)

	app.Page("GET /limits", auth.Viewer, s.limitList)
	app.Page("GET /limits/new", auth.Supervisor, s.limitNew)
	app.Page("POST /limits/new", auth.Supervisor, s.limitSave)
	app.Page("GET /limits/{id}/edit", auth.Supervisor, s.limitEdit)
	app.Page("POST /limits/{id}/edit", auth.Supervisor, s.limitSave)

	app.Page("GET /recipients", auth.Supervisor, s.recipientList)
	app.Page("GET /recipients/new", auth.Supervisor, s.recipientNew)
	app.Page("POST /recipients/new", auth.Supervisor, s.recipientSave)
	app.Page("GET /recipients/{id}/edit", auth.Supervisor, s.recipientEdit)
	app.Page("POST /recipients/{id}/edit", auth.Supervisor, s.recipientSave)
	app.Page("POST /recipients/{id}/test", auth.Supervisor, s.recipientTest)

	app.Page("GET /mail", auth.Admin, s.mailForm)
	app.Page("POST /mail", auth.Admin, s.mailSave)

	app.Page("GET /reports", auth.Viewer, s.reports)
	app.Page("GET /settings", auth.Supervisor, s.settingsForm)
	app.Page("POST /settings", auth.Supervisor, s.settingsSave)

	app.API("POST /api/v1/readings", auth.Operator, s.apiReadings)
	app.API("GET /api/v1/points", auth.Viewer, s.apiPoints)
	app.API("GET /api/v1/alerts", auth.Viewer, s.apiAlerts)
}

// recordForm is the data of an add or edit page.
type recordForm struct {
	F      *web.Form
	Title  string
	Action string
	Back   string
}

// formFault turns form errors into a message for forms that have no page of
// their own.
func formFault(f *web.Form) error {
	if f.OK() {
		return nil
	}
	msgs := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		msgs = append(msgs, m)
	}
	sort.Strings(msgs)
	return fault.Invalid("", "%s", strings.Join(msgs, " "))
}

func path(format string, id int64) string { return fmt.Sprintf(format, id) }

// optionalID reads the ID of an edit page; pages that add a record have none.
func optionalID(c *web.Ctx) (int64, error) {
	if c.R.PathValue("id") == "" {
		return 0, nil
	}
	return c.PathID()
}

func exportLink(c *web.Ctx, path string) string {
	if c.R.URL.RawQuery == "" {
		return path
	}
	return path + "?" + c.R.URL.RawQuery
}

func whole(n int64) string { return strconv.FormatInt(n, 10) }

func optional(v float64) string {
	if v == 0 {
		return ""
	}
	return web.FormatFloat(v)
}

func rounded(v float64) string { return strconv.FormatFloat(v, 'f', 3, 64) }

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func filled(c *web.Ctx, names ...string) *web.Form {
	v := map[string]string{}
	for _, n := range names {
		v[n] = c.Query(n)
	}
	return web.NewForm(v)
}

type dashboardPage struct {
	Assets []domain.AssetRow // with something to look at
	Alerts []domain.AlertRow
	Trends []domain.PointRow
	Count  [4]int // assets by level
	Open   int
	Late   int
	Silent int
	Empty  bool
}

func (s *server) dashboard(c *web.Ctx) error {
	var d dashboardPage
	assets, err := s.svc.Assets()
	if err != nil {
		return err
	}
	d.Empty = len(assets) == 0
	for _, a := range assets {
		if !a.Active {
			continue
		}
		d.Count[a.Level]++
		if a.Level >= domain.Warning {
			d.Assets = append(d.Assets, a)
		}
		for _, p := range a.Points {
			if p.Late && p.Sensor {
				d.Silent++
			} else if p.Late {
				d.Late++
			}
		}
	}
	if d.Alerts, err = s.svc.Alerts("", ""); err != nil {
		return err
	}
	for _, x := range d.Alerts {
		if x.Status == domain.Open {
			d.Open++
		}
	}
	if len(d.Alerts) > 10 {
		d.Alerts = d.Alerts[:10]
	}
	if d.Trends, err = s.svc.Forecast(); err != nil {
		return err
	}
	if len(d.Trends) > 5 {
		d.Trends = d.Trends[:5]
	}
	return c.Render("dashboard", "Dashboard", d)
}

var alertStatuses = []web.Option{{Value: domain.Open, Label: "Open"}, {Value: domain.Acknowledged, Label: "Acknowledged"}, {Value: domain.Resolved, Label: "Resolved"}, {Value: "all", Label: "All"}}

type alertListPage struct {
	F        *web.Form
	Statuses []web.Option
	Rows     []domain.AlertRow
	Pager    web.Pager
	Export   string
}

func (s *server) alertList(c *web.Ctx) error {
	d := alertListPage{F: filled(c, "status", "q"), Statuses: alertStatuses, Export: exportLink(c, "/alerts/export.csv")}
	rows, err := s.svc.Alerts(c.Query("status"), c.Query("q"))
	if err != nil {
		return err
	}
	d.Rows, d.Pager = web.Paginate(c, rows, 50)
	return c.Render("alerts", "Alerts", d)
}

func (s *server) alertExport(c *web.Ctx) error {
	list, err := s.svc.Alerts(c.Query("status"), c.Query("q"))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(list))
	for _, r := range list {
		rows = append(rows, []string{r.No(), r.Asset.Code, r.Asset.Area, r.Asset.Criticality, r.Point.Code, domain.LevelName(r.Level), r.Kind, r.Reason, stamp(r.At), r.Status, r.AckBy, r.Order, r.FindingName(), r.Note, stamp(r.DoneAt)})
	}
	return c.CSV("alerts.csv", []string{"alert", "asset", "area", "criticality", "point", "level", "kind", "reason", "reading_at", "status", "acknowledged_by", "work_order", "finding", "note", "done_at"}, rows)
}

type alertPage struct {
	domain.AlertRow
	History  any
	Ack      *web.Form
	Done     *web.Form
	Findings []web.Option
}

func (s *server) alertData(c *web.Ctx, id int64) (alertPage, error) {
	r, h, err := s.svc.AlertByID(id)
	if err != nil {
		return alertPage{}, err
	}
	d := alertPage{AlertRow: r, History: h}
	d.Ack = web.NewForm(map[string]string{"plan": r.Plan, "order": r.Order})
	d.Done = web.NewForm(map[string]string{"done_at": web.FormatDateTime(time.Now())})
	for _, f := range domain.Findings {
		d.Findings = append(d.Findings, web.Option{Value: f.Key, Label: f.Name})
	}
	return d, nil
}

func (s *server) alertView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	d, err := s.alertData(c, id)
	if err != nil {
		return err
	}
	return c.Render("alert", d.No(), d)
}

func (s *server) alertAcknowledge(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	plan, order := f.Text("plan", "Plan", 300, true), f.Text("order", "Work order", 40, false)
	if err := formFault(f); err != nil {
		return err
	}
	if err := s.svc.Acknowledge(c.Actor(), id, plan, order); err != nil {
		return err
	}
	return c.Redirect(path("/alerts/%d", id), "ok", "Acknowledged.")
}

func (s *server) alertResolve(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	r := domain.Resolution{
		Finding: f.Text("finding", "Finding", 20, true), Note: f.Text("note", "Note", 1000, false),
		DoneAt: f.DateTime("done_at", "Done", true), Baseline: f.Bool("baseline"), QuietUntil: f.Date("quiet_until", "Quiet until", false),
	}
	if f.OK() {
		err := s.svc.Resolve(c.Actor(), id, r)
		if err == nil {
			return c.Redirect(path("/alerts/%d", id), "ok", "Resolved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := s.alertData(c, id)
	if err != nil {
		return err
	}
	d.Done = f
	return c.RenderInvalid("alert", d.No(), d)
}

type routePage struct {
	Groups []routeGroup
	All    bool
	Due    int
}

type routeGroup struct {
	Asset  domain.Asset
	Points []domain.PointRow
}

// route lists the points that are measured by hand, those that are due first.
func (s *server) route(c *web.Ctx) error {
	points, err := s.svc.Points()
	if err != nil {
		return err
	}
	d := routePage{All: c.Query("all") == "1"}
	for _, p := range points {
		if p.Sensor || !p.Asset.Active {
			continue
		}
		if p.Late {
			d.Due++
		} else if !d.All {
			continue
		}
		if n := len(d.Groups); n == 0 || d.Groups[n-1].Asset.ID != p.AssetID {
			d.Groups = append(d.Groups, routeGroup{Asset: p.Asset})
		}
		g := &d.Groups[len(d.Groups)-1]
		g.Points = append(g.Points, p)
	}
	return c.Render("route", "Measuring route", d)
}

type forecastPage struct {
	Rows []domain.PointRow
	Set  domain.Settings
}

func (s *server) forecast(c *web.Ctx) error {
	var d forecastPage
	var err error
	if d.Rows, err = s.svc.Forecast(); err != nil {
		return err
	}
	if d.Set, err = s.svc.Config(); err != nil {
		return err
	}
	return c.Render("forecast", "Forecast", d)
}

func (s *server) breakdownList(c *web.Ctx) error {
	list, err := s.svc.Breakdowns()
	if err != nil {
		return err
	}
	rows, pager := web.Paginate(c, list, 50)
	return c.Render("breakdowns", "Breakdowns", struct {
		Rows  []domain.BreakdownRow
		Pager web.Pager
	}{rows, pager})
}

type breakdownForm struct {
	recordForm
	Assets []web.Option
}

func (s *server) breakdownData(f *web.Form) (breakdownForm, error) {
	d := breakdownForm{recordForm: recordForm{f, "Record a breakdown", "/breakdowns/new", "/breakdowns"}}
	list, err := s.svc.Assets()
	for _, a := range list {
		if a.Active {
			d.Assets = append(d.Assets, web.Option{Value: whole(a.ID), Label: a.Label()})
		}
	}
	sort.Slice(d.Assets, func(i, j int) bool { return d.Assets[i].Label < d.Assets[j].Label })
	return d, err
}

func (s *server) breakdownNew(c *web.Ctx) error {
	d, err := s.breakdownData(web.NewForm(map[string]string{"asset_id": c.Query("asset"), "at": web.FormatDateTime(time.Now())}))
	if err != nil {
		return err
	}
	return c.Render("breakdown_form", d.Title, d)
}

func (s *server) breakdownSave(c *web.Ctx) error {
	f := c.Form()
	b := domain.Breakdown{AssetID: f.ID("asset_id", "Machine", true), At: f.DateTime("at", "Time", true), Hours: f.Float("hours", "Hours", 0, 10000, true), Cause: f.Text("cause", "Cause", 500, true)}
	if f.OK() {
		b, err := s.svc.AddBreakdown(c.Actor(), b)
		if err == nil {
			text := "Recorded. No alert had warned of it."
			if b.AlertID != 0 {
				text = fmt.Sprintf("Recorded. AL-%d had warned of it.", b.AlertID)
			}
			return c.Redirect("/breakdowns", "ok", text)
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := s.breakdownData(f)
	if err != nil {
		return err
	}
	return c.RenderInvalid("breakdown_form", d.Title, d)
}

func (s *server) breakdownDelete(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := s.svc.DeleteBreakdown(c.Actor(), id); err != nil {
		return err
	}
	return c.Redirect("/breakdowns", "ok", "Deleted.")
}

type reportPage struct {
	domain.Report
	F *web.Form
}

func (s *server) reports(c *web.Ctx) error {
	f := filled(c, "from", "to")
	from, to := f.Date("from", "From", false), f.Date("to", "To", false)
	if to.IsZero() {
		y, m, d := time.Now().Date()
		to = time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	}
	if from.IsZero() {
		from = to.AddDate(0, 0, -89)
	}
	if to.Before(from) {
		f.Fail("to", "The end date is before the start date.")
	}
	f.Values.Set("from", web.FormatDate(from))
	f.Values.Set("to", web.FormatDate(to))
	r, err := s.svc.Report(from, to.AddDate(0, 0, 1))
	if err != nil {
		return err
	}
	return c.Render("reports", "Reports", reportPage{r, f})
}

func (s *server) settingsForm(c *web.Ctx) error {
	x, err := s.svc.Config()
	if err != nil {
		return err
	}
	return c.Render("settings", "Settings", web.NewForm(map[string]string{
		"baseline_count": whole(x.BaselineCount), "window_days": whole(x.WindowDays), "min_days": whole(x.MinDays),
		"horizon_days": whole(x.HorizonDays), "frozen_count": whole(x.FrozenCount), "keep_days": whole(x.KeepDays),
	}))
}

func (s *server) settingsSave(c *web.Ctx) error {
	f := c.Form()
	x := domain.Settings{
		BaselineCount: f.Int("baseline_count", "Readings for a baseline", 3, 200, true), WindowDays: f.Int("window_days", "Trend window", 7, 365, true),
		MinDays: f.Int("min_days", "Days with readings", 4, 60, true), HorizonDays: f.Int("horizon_days", "Horizon", 1, 365, true),
		FrozenCount: f.Int("frozen_count", "Equal readings", 0, 1000, false), KeepDays: f.Int("keep_days", "Days to keep", 30, 3650, true),
	}
	if f.OK() {
		err := s.svc.SaveConfig(c.Actor(), x)
		if err == nil {
			return c.Redirect("/settings", "ok", "Settings saved. All points were judged again.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("settings", "Settings", f)
}

func (s *server) limitList(c *web.Ctx) error {
	list, err := s.svc.LimitSets()
	if err != nil {
		return err
	}
	return c.Render("limits", "Limits", struct {
		Rows  []domain.Limits
		Names map[string]string
	}{list, domain.QuantityNames})
}

type limitForm struct {
	recordForm
	New        bool
	Used       int
	Quantities []web.Option
	Units      []web.Option
}

func (s *server) limitData(f *web.Form, id int64, used int) limitForm {
	d := limitForm{recordForm: recordForm{f, "Add limits", "/limits/new", "/limits"}, New: id == 0, Used: used}
	if id != 0 {
		d.Title, d.Action = "Edit limits", path("/limits/%d/edit", id)
	}
	for _, q := range []string{domain.Velocity, domain.Acceleration, domain.Envelope, domain.Temperature} {
		d.Quantities = append(d.Quantities, web.Option{Value: q, Label: domain.QuantityNames[q]})
		for _, u := range domain.Units[q] {
			d.Units = append(d.Units, web.Option{Value: u, Label: u + ", " + domain.QuantityNames[q]})
		}
	}
	return d
}

func (s *server) limitNew(c *web.Ctx) error {
	d := s.limitData(web.NewForm(map[string]string{"active": "on"}), 0, 0)
	return c.Render("limit_form", d.Title, d)
}

func (s *server) limitEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	l, used, err := s.svc.LimitsByID(id)
	if err != nil {
		return err
	}
	d := s.limitData(web.NewForm(map[string]string{
		"code": l.Code, "name": l.Name, "quantity": l.Quantity, "unit": l.Unit, "warn": web.FormatFloat(l.Warn), "alarm": web.FormatFloat(l.Alarm),
		"change": optional(l.Change), "source": l.Source, "active": web.Checked(l.Active),
	}), id, used)
	return c.Render("limit_form", d.Title, d)
}

func (s *server) limitSave(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	used := 0
	if id != 0 {
		if _, used, err = s.svc.LimitsByID(id); err != nil {
			return err
		}
	}
	f := c.Form()
	d := s.limitData(f, id, used)
	l := domain.Limits{
		Code: f.Text("code", "Code", 30, true), Name: f.Text("name", "Name", 100, false), Quantity: f.Choice("quantity", "Quantity", d.Quantities, true), Unit: f.Choice("unit", "Unit", d.Units, true),
		Warn: f.Float("warn", "Warning limit", -100, 10000, true), Alarm: f.Float("alarm", "Alarm limit", -100, 10000, true),
		Change: f.Float("change", "Allowed change", 0, 10000, false), Source: f.Text("source", "Source", 200, true), Active: f.Bool("active"),
	}
	if f.OK() {
		_, err := s.svc.SaveLimits(c.Actor(), id, l)
		if err == nil {
			return c.Redirect("/limits", "ok", "Limits saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("limit_form", d.Title, d)
}

func (s *server) recipientList(c *web.Ctx) error {
	list, err := s.svc.Recipients()
	if err != nil {
		return err
	}
	mails, err := s.svc.Mails()
	if err != nil {
		return err
	}
	server, err := s.svc.MailServer()
	if err != nil {
		return err
	}
	return c.Render("recipients", "Recipients", struct {
		Rows  []domain.Recipient
		Mails []domain.Mail
		On    bool
	}{list, mails, server.Addr != ""})
}

type recipientForm struct {
	recordForm
	New    bool
	Levels []web.Option
}

func recipientData(f *web.Form, id int64) recipientForm {
	d := recipientForm{recordForm{f, "Add recipient", "/recipients/new", "/recipients"}, id == 0, []web.Option{{Value: "2", Label: "Warnings and alarms"}, {Value: "3", Label: "Alarms only"}}}
	if id != 0 {
		d.Title, d.Action = "Edit recipient", path("/recipients/%d/edit", id)
	}
	return d
}

func (s *server) recipientNew(c *web.Ctx) error {
	d := recipientData(web.NewForm(map[string]string{"level": "2"}), 0)
	return c.Render("recipient_form", d.Title, d)
}

func (s *server) recipientEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	r, err := s.svc.RecipientByID(id)
	if err != nil {
		return err
	}
	d := recipientData(web.NewForm(map[string]string{"name": r.Name, "email": r.Email, "level": whole(r.Level), "area": r.Area, "active": web.Checked(r.Active)}), id)
	return c.Render("recipient_form", d.Title, d)
}

func (s *server) recipientSave(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	r := domain.Recipient{Name: f.Text("name", "Name", 100, true), Email: f.Text("email", "E-mail address", 200, true), Level: f.Int("level", "Level", domain.Warning, domain.Alarm, true), Area: f.Text("area", "Area", 60, false), Active: f.Bool("active")}
	if f.OK() {
		err := s.svc.SaveRecipient(c.Actor(), id, r)
		if err == nil {
			return c.Redirect("/recipients", "ok", "Recipient saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d := recipientData(f, id)
	return c.RenderInvalid("recipient_form", d.Title, d)
}

func (s *server) recipientTest(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := s.svc.TestMail(c.Actor(), id); err != nil {
		return err
	}
	return c.Redirect("/recipients", "ok", "The test message is on its way. Reload this page to see whether the mail server took it.")
}

func (s *server) mailForm(c *web.Ctx) error {
	m, err := s.svc.MailServer()
	if err != nil {
		return err
	}
	return c.Render("mail", "Mail server", web.NewForm(map[string]string{"addr": m.Addr, "from": m.From, "user": m.User}))
}

func (s *server) mailSave(c *web.Ctx) error {
	f := c.Form()
	addr := f.Text("addr", "Address", 200, false)
	m := domain.MailServer{Addr: addr, From: f.Text("from", "Sender", 200, addr != ""), User: f.Text("user", "User", 200, false)}
	if f.OK() {
		err := s.svc.SaveMailServer(c.Actor(), m)
		if err == nil {
			return c.Redirect("/recipients", "ok", "Mail server saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("mail", "Mail server", f)
}
