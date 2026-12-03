<p align="center">
  <img src="server/assets/static/logo.svg" alt="Nighttroop logo: a gold owl on night blue" width="120">
</p>

<h1 align="center">Nighttroop</h1>

<p align="center">
  <a href="https://github.com/grahamjenson/nighttroop/actions/workflows/ci.yml"><img src="https://github.com/grahamjenson/nighttroop/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
</p>

> **Warning:** Nighttroop is not production ready. It is an early alpha, and it has no production site.
> Do not use it as your only Nightscout site. Its data can be lost, and its features can change.

Nighttroop is a Nightscout server for many people. A "troop" is a group of scouts.

- It keeps the Nightscout API, so Nightscout apps can use it.
- One server holds many sites. Each site is one person's Nightscout.
- The mission: a free Nightscout site for everyone who manages diabetes.

Read why it exists and how it is built: [$0.10 Per-User Per-Year: Nighttroop](https://maori.geek.nz/posts/2026/nighttroop/).

<p align="center">
  <img src="docs/images/summary.png" alt="The Summary page: current glucose, insulin on board, carbs on board, time in range, and a graph of glucose and treatments" width="420">
  <img src="docs/images/agp.png" alt="The AGP report: time in ranges, glucose metrics and the ambulatory glucose profile of a month" width="420">
</p>

## Try it

- Use the staging server: <https://staging.nighttroop.nz>.
- Click one button to make a site. You do not need an account or an email address.
- It runs the newest `main`.
- **Caution:** Do not keep data on it that you need. The server deletes its data from time to time.

## Safety

- **Warning:** Do not make treatment decisions from Nighttroop. It is not a medical device.
  - It does not give medical advice, and it does not replace medical care.
  - Its data and alarms can be late, missing or wrong.
  - See the [Terms of Service](server/assets/docs/TERMS_OF_SERVICE.md).
- **Caution:** The Dexcom Share and LibreLinkUp syncs use unofficial APIs that have no documentation.
  - The code is in `clients/dexcom_client` and `clients/libre_client`.
  - Other open-source followers use the same APIs.
  - These APIs can stop working at any time. Their use can be against the terms of those services.

## Goals

| Goal | What it means |
| ---- | ------------- |
| Nightscout compatible | The Nightscout API works with the major apps: AAPS, Loop, Trio, iAPS, xDrip+ and others. |
| Many users | One server supports at least 10,000 sites. |
| Low cost | The target is $0.10 for each site for each year, so one person can pay for a free service. |
| One click | One button, or one API call, makes a Nightscout site. No `git`, no cloud account. |
| Open source | Anyone can read the code and run their own server. |
| Simple to operate | One binary to deploy. All external services are optional. |

## Tradeoffs

Nighttroop gets a low cost from these decisions. Each has a cost of its own.

| Decision | You get | You give up |
| -------- | ------- | ----------- |
| One server, one Go binary | A simple and cheap deploy | The server is down for a short time on each deploy. The target is less than 30 seconds. |
| SQLite, with one database for each site | No database server. A site's data is apart from all other sites. | The server manages more than 10,000 databases, and their backups. |
| Hot and cold data | A small database: years of history in a few megabytes | Full detail for the last 31 days only. Older days keep the values that reports need, at a lower resolution. See [docs/retention.md](docs/retention.md). |
| Strict limits | One site cannot slow or fill the server | Rate limits, size limits on each field and each site, and fewer choices (example: the server makes the site name and the passwords). |
| Typed data, not free JSON | Apps get data in the format that each one expects | A field that Nighttroop does not know can be lost. Each app needs tests. |
| Prepared SQL queries only | Queries that are up to 40% faster, and no ORM | More RAM for each site: about 1 MB to 4 MB. |
| Anonymous sites | No email address is necessary | If you lose your credentials and have no recovery email, the site cannot be recovered. |

## Features

### For a new user

- **A site in one click.** The site shows its credentials one time: username, password, TOTP secret and Nightscout token.
- **Getting started page.** It shows the Nightscout URL to put in an app, and the steps to add each phone and person.
- **Works with Nightscout apps.** See the guides for [AAPS](docs/clients/aaps.md), [Loop](docs/clients/loop.md),
  [Trio](docs/clients/trio.md), [iAPS](docs/clients/iaps.md), [LoopFollow](docs/clients/loopfollow.md),
  [xDrip+](docs/clients/xdrip.md), [xDrip4iOS](docs/clients/xdrip4ios.md), [Juggluco](docs/clients/juggluco.md)
  and [Nightguard](docs/clients/nightguard.md).
- **Connectors.** A site can sync glucose from Dexcom Share, LibreLinkUp or another Nightscout site. A virtual
  connector makes test data, so you can look at Nighttroop before you connect an app.
- **Live summary.** Current glucose and trend, insulin on board, carbs on board, time in range, a graph of glucose and
  treatments, and the status of each device. The page updates without a reload.
- **Reports.** Summaries, Overview, AGP, total daily dose (TDD), and a printable report for a clinic.
- **Review and Interventions.** Give each manual dose and each carb entry a reason, then see when and why you correct
  glucose.
- **Alarms.** Urgent low, low, high, urgent high and others, with push notifications to phones.
- **People and devices.** Each person and each device has its own sign in and role: admin, user, read-only user,
  clinician or device.
- **Sign in security.** Passwords with TOTP codes, and passkeys.
- **mmol/L or mg/dL**, timezone, and date and number formats, for the site and for each person.
- **Your data is yours.** Download the site's database. Delete the site at any time.

<p align="center">
  <img src="docs/images/review.png" alt="The Review page: recent doses and carbs, each with its glucose and a suggested reason to save" width="640">
</p>

### For a person who runs a server

- **Control site.** Manage sites, connectors, background jobs, logs, usage, rate limits, banners and emails.
- **Backups.** Encrypted backups of each database to S3, and a restore on startup.
- **Limits for bad behaviour.** Rate limits for each site, identity and IP address. Size limits on each request and
  each site.
- **Archive and delete.** The server archives sites that are not used, and restores them when they are used again.
- **API.** An [OpenAPI description](clients/nighttroop/openapi.json) and a generated Go client.

[REQUIREMENTS.md](REQUIREMENTS.md) lists every feature.

## Run your own server

1. Read [docs/deploy.md](docs/deploy.md).
1. Read [docs/disaster_recovery.md](docs/disaster_recovery.md) and [docs/maintenance.md](docs/maintenance.md).
1. Pick a host guide in [docs/deploy](docs/deploy): [Voyager](docs/deploy/voyager/voyager.md),
   [Hostinger](docs/deploy/hostinger/hostinger.md) or [Fly.io staging](docs/deploy/staging_flyio/README.md).
1. Make the keysets for encryption, hashing and JWTs with `go run cmd/keysets/create_keysets.go`.
1. Put the keysets in the `KEY_SETS` env var on the server.
1. Start the server with `ALLOW_SETUP=true`, then open `control.<host>/setup`.
1. Enter the one-time setup code from the server logs.
1. Keep the control admin's username, password and TOTP secret. The page shows them one time only.
1. Enter a code from the TOTP secret. The server then saves the control admin.
1. Remove `ALLOW_SETUP`, so a server that loses its data does not start new.

See [docs/config.md](docs/config.md) for all the env vars.

## Documents

| Topic | Document |
| ----- | -------- |
| All features | [REQUIREMENTS.md](REQUIREMENTS.md) |
| Configuration | [docs/config.md](docs/config.md) |
| Apps that use Nighttroop | [docs/clients](docs/clients): [AAPS](docs/clients/aaps.md), [Loop](docs/clients/loop.md), [Trio](docs/clients/trio.md), [iAPS](docs/clients/iaps.md), [LoopFollow](docs/clients/loopfollow.md), [xDrip+](docs/clients/xdrip.md), [xDrip4iOS](docs/clients/xdrip4ios.md), [Juggluco](docs/clients/juggluco.md), [Nightguard](docs/clients/nightguard.md) |
| Development | [DEVELOPMENT.md](DEVELOPMENT.md), [AGENTS.md](AGENTS.md), [AI_POLICY.md](AI_POLICY.md) |
| Database migrations | [docs/migrations.md](docs/migrations.md) |
| Operations | [docs/disaster_recovery.md](docs/disaster_recovery.md), [docs/maintenance.md](docs/maintenance.md), [docs/data_processes.md](docs/data_processes.md) |
| Loop settings | [docs/loop_settings.md](docs/loop_settings.md) |
| Scripts | [docs/scripts.md](docs/scripts.md) |
| Work to do | [TODOs.md](TODOs.md) |

## Technology

Nighttroop uses the GoTHS stack. Generators make much of the code. See [DEVELOPMENT.md](DEVELOPMENT.md).

| Technology | Use |
| ---------- | --- |
| [Go](https://go.dev) | The server, as one binary |
| [Templ](https://templ.guide) | HTML templates |
| [htmx](https://htmx.org) | Pages without a front-end JavaScript framework |
| [SQLite](https://sqlite.org) | The databases: one for control, one for logs, one for each site |
| [SQLc](https://sqlc.dev) | Go code from SQL. No ORM, prepared queries only |
| [Tailwind CSS](https://tailwindcss.com) | Styles |
| [templUI](https://templui.io) | UI components |
| [Apache ECharts](https://echarts.apache.org) | Graphs |
| [goverter](https://goverter.jmattheis.de) | Converters between models |
| [golang-migrate](https://github.com/golang-migrate/migrate) | Database migrations |
| [Tink](https://github.com/tink-crypto/tink-go) | Encryption, hashing and JWTs |
| [liteq](https://github.com/khepin/liteq) | A job queue in SQLite (vendored) |

Optional external services:

| Service | Use |
| ------- | --- |
| S3, or a service with the S3 API | Backups. Optional, but recommended. |
| [Sentry](https://sentry.io) | Error tracking |
| [Prometheus](https://prometheus.io) | A metrics endpoint |
| [Resend](https://resend.com) | Email for site recovery and messages |
| [PagerDuty](https://www.pagerduty.com) | Alerts to the server's admins |

## Other projects

These projects solve similar problems:

- [Nightscout](https://github.com/nightscout/cgm-remote-monitor), the original.
- [Nocturne](https://github.com/nightscout/nocturne).
- [Nightscout for Cloudflare](https://github.com/sid-luo/nightscout-for-cloudflare).

## Security

To report a vulnerability, see [SECURITY.md](SECURITY.md).

## Licence

Nighttroop is free software under the [GNU Affero General Public License v3.0](LICENSE) (AGPL-3.0).

- You can use, change and share it under the terms of that licence.
- If you run a changed Nighttroop for other people over a network, offer them its source. The AGPL asks for this.

### Third-party code and data

This repository, or its server image, contains these items. Each has its own licence.

| What | Where | Licence |
| ---- | ----- | ------- |
| [htmx](https://htmx.org) and its SSE extension | `server/assets/static/htmx.js`, `htmx_sse.js` | [0BSD](https://github.com/bigskysoftware/htmx/blob/master/LICENSE) |
| [Floating UI](https://floating-ui.com) core and dom 1.7.0 | in `server/assets/static/popover.min.js` | [MIT](https://github.com/floating-ui/floating-ui/blob/master/LICENSE) |
| [QRCode.js](https://github.com/davidshimjs/qrcodejs) | `server/assets/static/qrcode.js` | [MIT](https://github.com/davidshimjs/qrcodejs/blob/master/LICENSE) |
| [Apache ECharts](https://echarts.apache.org) 5.6.0 | `server/assets/static/echarts.min.js` | [Apache-2.0](https://github.com/apache/echarts/blob/master/LICENSE), with its [NOTICE](https://github.com/apache/echarts/blob/master/NOTICE) |
| [Redoc](https://github.com/Redocly/redoc) 2.5.4 | `server/assets/static/redoc.standalone.js` | [MIT](https://github.com/Redocly/redoc/blob/main/LICENSE); `redoc.standalone.js.LICENSE.txt` lists the libraries it bundles |
| [templUI](https://templui.io) 1.11.2 components | `server/components/ui`, `utils/templui`, and their scripts in `server/assets/static` | [MIT](https://github.com/templui/templui/blob/main/LICENSE) |
| App icons of [AAPS](https://github.com/nightscout/AndroidAPS), [Nightguard](https://github.com/nightscout/nightguard) | `server/assets/static/logos/aaps.png`, `nightguard.png` | [AGPL-3.0](https://github.com/nightscout/AndroidAPS/blob/master/LICENSE) |
| Icon of [Nightscout](https://github.com/nightscout/cgm-remote-monitor) | `server/assets/static/logos/nightscout.png` | [AGPL-3.0](https://github.com/nightscout/cgm-remote-monitor/blob/master/LICENSE) |
| App icons of [xDrip+](https://github.com/NightscoutFoundation/xDrip), [xDrip4iOS](https://github.com/JohanDegraeve/xdripswift) | `server/assets/static/logos/xdrip.png`, `xdrip4ios.png` | [GPL-3.0](https://github.com/NightscoutFoundation/xDrip/blob/master/LICENSE) |
| App icons of [Trio](https://github.com/nightscout/Trio), [Loop](https://github.com/LoopKit/Loop) | `server/assets/static/logos/trio.png`, `loop.png` | [MIT](https://github.com/nightscout/Trio/blob/main/LICENSE.md) |
| App icon of [T1D Carer](https://github.com/grahamjenson/carer) | `server/assets/static/logos/t1dcarer.png` | Its author's, who is Nighttroop's |
| [Lucide](https://lucide.dev) icons | `server/components/ui/icon/icon_data.go` | [ISC](https://github.com/lucide-icons/lucide/blob/main/LICENSE) |
| [DB-IP](https://db-ip.com) IP to Country Lite | `utils/geoip/dbip-country-lite.mmdb` | [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/) |
| [DB-IP](https://db-ip.com) IP to City Lite | The `Dockerfile` downloads it into the server image | [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/) |

[IP Geolocation by DB-IP](https://db-ip.com):

- Nighttroop uses the free DB-IP Lite databases to find the location of a sign-in.
- The built-in country database is the DB-IP file, with no changes.
- Pages that show a location link to DB-IP, as its licence asks.

`go.mod` lists the Go modules that Nighttroop uses. Each module has its own licence.
