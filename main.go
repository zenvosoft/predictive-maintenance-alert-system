// Command predictive-maintenance-alert-system flags wear of machines from
// vibration and temperature readings.
package main

import (
	"log"
	"os"

	"zenvosoft.com/predictive-maintenance-alert-system/internal/domain"
	"zenvosoft.com/predictive-maintenance-alert-system/internal/handlers"
	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/auth"
	"zenvosoft.com/predictive-maintenance-alert-system/internal/platform/web"
	"zenvosoft.com/predictive-maintenance-alert-system/internal/smtpmail"
	"zenvosoft.com/predictive-maintenance-alert-system/ui"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	password := os.Getenv("SMTP_PASSWORD")
	post := func(m domain.MailServer) (domain.Post, error) {
		return smtpmail.New(m.Addr, m.User, password, m.From)
	}
	app, err := web.New(web.Config{
		Name:      "Predictive Maintenance Alert System",
		Tagline:   "Vibration and temperature show wear long before a machine stops. Measure them, follow their trend, and plan the repair in time.",
		Accent:    "#9a3412",
		Port:      8029,
		RoleNames: map[string]string{auth.Operator: "Technician", auth.Supervisor: "Reliability engineer"},
		Nav: []web.NavItem{
			{Label: "Dashboard", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Alerts", Path: "/alerts", Role: auth.Viewer},
			{Label: "Machines", Path: "/machines", Role: auth.Viewer},
			{Label: "Route", Path: "/route", Role: auth.Viewer},
			{Label: "Forecast", Path: "/forecast", Role: auth.Viewer},
			{Label: "Import", Path: "/import", Role: auth.Operator},
			{Label: "Breakdowns", Path: "/breakdowns", Role: auth.Viewer},
			{Label: "Reports", Path: "/reports", Role: auth.Viewer},
			{Label: "Limits", Path: "/limits", Role: auth.Viewer},
			{Label: "Recipients", Path: "/recipients", Role: auth.Supervisor},
			{Label: "Settings", Path: "/settings", Role: auth.Supervisor},
		},
		Templates: ui.Templates,
		Static:    ui.Static,
	})
	if err != nil {
		return err
	}
	svc := domain.New(app.DB, app.Audit, post)
	handlers.Register(app, svc)
	app.OnStart(svc.Start)
	return app.Run()
}
