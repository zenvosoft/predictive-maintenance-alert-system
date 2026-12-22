# Predictive Maintenance Alert System

Flags wear of machines from vibration and temperature readings, taken by hand on a route or sent by sensors.
It judges each reading against limits, against the machine's own baseline and by its trend, and keeps an alert
open until somebody records what was found.

**Status:** compiled with Go 1.27.5 and checked on Windows on 22 December 2026 by unit tests and by an
automated run through its pages, forms and API with test data. Mail was tested against a simulated mail server
only. It has not been used with real sensors or in production: try it with your own machines first.

## Features

- **Machines and measuring points** with criticality, limits and an interval for each point.
- **Three reasons for an alert:** a limit is reached, the value moved away from the baseline, or it will reach
  the alarm limit soon. Sensors that always send the same value are reported too.
- **Measuring route** on a phone or on paper, showing what is due.
- **Forecast** of when a rising value reaches its alarm limit, with a range that shows how certain it is.
- **Temperature rise above ambient,** so that a hot summer day is not taken for a bad bearing.
- **One alert for each point.** A warning that becomes an alarm opens again, even if somebody had accepted it.
- **Resolution with a finding.** After a repair, all points of the machine start a new baseline. Without one, the
  system can stay quiet for a limited time, but a higher level still raises an alert.
- **Breakdowns** are compared with the alerts before them. The report shows how many alerts were right and which
  breakdowns came without a warning.
- **Messages by e-mail** through your own mail server, by level and area, repeated when the server is down.
- Import of CSV files, JSON API for sensors, export of readings and alerts.

<!-- included -->
## Included in the application

- Setup page that creates the first administrator with a one-time code from the console
- Users with four roles, password change and an administrator page to manage them
- API tokens with their own role, which can be revoked at any time
- Audit trail of changes, with who, when and what
- Download of a backup of all records from the browser
- Pages that adapt to phones, tablets and wide screens, and a print layout
- One program file with all pages inside: no database server, no Node.js, no Docker, no third-party packages
<!-- /included -->

## Run

Needs Go 1.24 or later. There are no other dependencies.

    go run .

Open http://127.0.0.1:8029. On the first start, the console prints a setup code for creating the
administrator.

| Variable | Default | Purpose |
| --- | --- | --- |
| `ADDR` | `127.0.0.1:8029` | Address to listen on. Use `0.0.0.0:8029` to reach it from phones and sensors |
| `DATA_DIR` | `data` | Folder for the database. Back it up, or use "Download backup" |
| `SMTP_PASSWORD` | empty | Password for the mail server, if it needs a sign-in |
| `TLS_CERT`, `TLS_KEY` | empty | Certificate files for HTTPS |
| `COOKIE_SECURE` | empty | Set to `true` behind an HTTPS proxy |

## Set up

1. Add limits for each class of machine. Take them from the manual of the machine, or from the edition of the
   vibration standard that applies to it, for example the ISO 20816 series. This application contains no numbers
   from a standard, because they depend on the size, speed and foundation of the machine.
2. Add machines and their points. Measure always at the same place, in the same direction and at the same load.
3. Take the first readings while the machine is healthy: they become its baseline.
4. Adjust the settings to your rhythm. A route that is walked every 4 weeks needs a longer trend window than the
   60 days that are set at first.
5. To send messages, an administrator enters the mail server under Recipients, "Mail server". "Send test" uses the
   same queue as the alerts, and the list shows what the server answered.

## Rules and formulas

- Only readings of the running machine are judged. Readings that were declared wrong do not count.
- Baseline = median of the first readings (10 by default) since the start or the last repair.
- Change = (value ÷ baseline − 1) × 100 %. For temperatures it is value − baseline, in degrees.
- Temperature rise = value − ambient temperature, for points that are set to it.
- A limit is reached if as many readings in a row as the point asks for are at or above it.
- Trend: each day counts with the median of its readings. Slope = median of the slopes between all pairs of days
  (Theil and Sen). It counts as rising if the Mann-Kendall test finds a rise that noise alone would produce in at
  most 5 % of cases.
- Days left = (alarm limit − trend line on the last day) ÷ slope. The range uses the 90 % range of the slope.
- A point is late when its interval has passed, for a sensor when two intervals have passed.
- Alerts with a real fault = resolved alerts with a fault ÷ all resolved alerts × 100.
- A breakdown counts as warned if an alert was raised in the 90 days before it and was not settled before it.

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| Dashboard | `/dashboard` | Viewer |
| Alerts | `/alerts` | Viewer |
| Machines | `/machines` | Viewer |
| Route | `/route` | Viewer |
| Forecast | `/forecast` | Viewer |
| Import | `/import` | Technician |
| Breakdowns | `/breakdowns` | Viewer |
| Reports | `/reports` | Viewer |
| Limits | `/limits` | Viewer |
| Recipients | `/recipients` | Reliability engineer |
| Settings | `/settings` | Reliability engineer |
| Users | `/admin/users` | Administrator |
| API tokens | `/admin/tokens` | Administrator |
| Audit trail | `/admin/audit` | Administrator |
| Download backup | `/admin/backup` | Administrator |
| Public start page | `/` | none |
| Health check | `/healthz` | none |
<!-- /pages -->

## Roles

| Role | Can do |
| --- | --- |
| Viewer | Read everything |
| Technician | Also enter and import readings, handle alerts, record work and breakdowns |
| Reliability engineer | Also manage machines, points, limits, recipients and settings, and declare readings wrong |
| Administrator | Also manage users, API tokens, the mail server, the audit trail and backups |

## API

An administrator creates tokens under "API tokens". A program that sends readings needs a technician token.

    curl -X POST http://127.0.0.1:8029/api/v1/readings -H "Authorization: Bearer TOKEN" \
      -d '{"readings":[{"point":"P101-DE-V","at":"2026-12-22T06:30:00Z","value":2.4,"running":true},
                       {"point":"P101-DE-T","at":"2026-12-22T06:30:00Z","value":58,"ambient":21}]}'

    curl -H "Authorization: Bearer TOKEN" "http://127.0.0.1:8029/api/v1/points?asset=P101"
    curl -H "Authorization: Bearer TOKEN" "http://127.0.0.1:8029/api/v1/alerts?status=all"

Up to 5,000 readings in one call, all stored or none. Without `at`, the time of arrival is used. Without `running`,
the machine counts as running. Sending the same reading again does no harm. `/api/v1/alerts` returns unresolved
alerts unless you give a `status`.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| POST | `/api/v1/readings` | Technician |
| GET | `/api/v1/points` | Viewer |
| GET | `/api/v1/alerts` | Viewer |
<!-- /endpoints -->

## Limits

- The application takes finished values such as the RMS of the vibration velocity. It does not record waveforms
  and does not calculate spectra, so it can say that something changes, but not which part is worn.
- It does not talk to sensors or controllers itself. A collector must send their values through the API or a file.
- A trend line assumes steady growth. Damage can also grow in jumps: a forecast is a help for planning, not a promise.
- Speed and load are not corrected. Compare readings that were taken in the same operation.
- This is information for maintenance. It must not replace machine protection, trip systems or safety functions.
- Alerts by e-mail only. Messages can be late or lost, so somebody must look at the alert list every day.
- Work orders are only noted by their number. There is no connection to a maintenance system.
- One server process per data folder. The database, with all readings, is held in memory. It suits routes and
  sensors that send every few minutes or hours, not raw high-speed data.

<!-- zenvosoft -->
## Data and security

- Data is stored in the data folder. Every change is written to disk before it is confirmed, and replayed after a crash.
- Passwords are stored as salted PBKDF2-SHA256 hashes with 600,000 rounds. API tokens are stored as hashes only.
- Sign-in is blocked for a few minutes after repeated wrong passwords, and sessions end after 12 hours.
- Forms are protected against cross-site requests, and pages are sent with a content security policy.
- The server listens on this computer only until you change `ADDR`. Turn on HTTPS before you use it over a network.
- To restore the records, save the backup as `snapshot.json` in an empty data folder and start the application. Files that the application keeps outside its records, where it has any, must be copied separately.

## Project layout

    main.go                 settings and start
    internal/domain/        records, business rules and calculations
    internal/handlers/      pages, forms, CSV exports and JSON API
    internal/platform/      storage, sign-in, audit trail and web server
    ui/templates/           HTML pages
    ui/static/              styles

Build one program file with `go build -trimpath -o bin/ .`

## About Zenvosoft

[Zenvosoft](https://www.zenvosoft.com) provides engineering and technology services for small and medium
businesses, with 20+ years of experience in software, automation and IT projects. We start with the work
your team does today, agree on a measurable result, and hand over code and documentation your team can maintain.

**What we do**

- [AI engineering](https://www.zenvosoft.com/services/ai-solutions)
- [Factory automation](https://www.zenvosoft.com/services/factory-automation)
- [Custom software](https://www.zenvosoft.com/services/custom-software-development)
- [Business automation](https://www.zenvosoft.com/services/business-process-automation)
- [Cloud and DevOps](https://www.zenvosoft.com/services/cloud-devops)
- [Data and analytics](https://www.zenvosoft.com/services/data-engineering-analytics)
- [Managed IT and security](https://www.zenvosoft.com/services/managed-it-cybersecurity)
- [Digital platforms](https://www.zenvosoft.com/services/commerce-digital-platforms)
- [SEO, technical SEO and AEO](https://www.zenvosoft.com/services/seo-technical-seo-aeo)

## Contact

Do you want this application adapted to your site, connected to your machines or ERP, or installed for you?

- Contact page: https://www.zenvosoft.com/contact
- Email: [hello@zenvosoft.com](mailto:hello@zenvosoft.com)
- Website: https://www.zenvosoft.com

## Contributors

Designed, written and maintained by **Zenvosoft**.

Copyright 2026 Zenvosoft.
<!-- /zenvosoft -->
