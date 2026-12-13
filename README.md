<p align="center">
  <img src="server/assets/static/logo.svg" alt="Nighttroop logo: a gold owl on night blue" width="120">
</p>

<h1 align="center">Nighttroop</h1>

<p align="center">
  <a href="https://github.com/grahamjenson/nighttroop/actions/workflows/ci.yml"><img src="https://github.com/grahamjenson/nighttroop/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
</p>

> **Warning:** Nighttroop is not production ready. It is an early alpha, and it has no production site.
> Do not use it as your only Nightscout site. Its data can be lost, and its features can change.

Nighttroop is a Nightscout server for many people: one server, many sites. Each site is one person's Nightscout,
and Nightscout apps can use it. The mission is a free Nightscout site for everyone who manages diabetes.

| You are | Go to |
| ------- | ----- |
| A person who wants a site | [Try it](#try-it), then the guide for your app in [Documents](#documents) |
| A person who runs a server | [docs/deploy.md](docs/deploy.md), then the [Fly.io production guide](docs/deploy/prod_flyio/README.md) |
| A developer | [DEVELOPMENT.md](DEVELOPMENT.md) |
| A person who found a vulnerability | [SECURITY.md](SECURITY.md) |

<p align="center">
  <img src="docs/images/summary.png" alt="The Summary page: current glucose, insulin on board, carbs on board, time in range, and a graph of glucose and treatments" width="420">
  <img src="docs/images/agp.png" alt="The AGP report: time in ranges, glucose metrics and the ambulatory glucose profile of a month" width="420">
</p>
<p align="center">
  <img src="docs/images/review.png" alt="The Review page: recent doses and carbs, each with its glucose and a suggested reason to save" width="640">
</p>

## Safety

- **Warning:** Do not make treatment decisions from Nighttroop. It is not a medical device, and it does not give
  medical advice. Its data and alarms can be late, missing or wrong. See the
  [Terms of Service](server/assets/docs/TERMS_OF_SERVICE.md).
- **Caution:** The Dexcom Share and LibreLinkUp syncs use unofficial APIs (`clients/dexcom_client`,
  `clients/libre_client`). These APIs can stop at any time. Their use can be against the terms of those services.

## Try it

1. Go to the staging server: <https://staging.nighttroop.nz>. It runs the newest `main`.
1. Click one button to make a site. No account or email address is necessary.

**Caution:** Do not keep data on it that you need. The server deletes its data from time to time.

## What you get, and what you give up

Apps and connectors (Dexcom Share, LibreLinkUp, another Nightscout site) write to a site. The site gives pages,
reports, alarms with push notifications, and the Nightscout API for follower apps.
[REQUIREMENTS.md](REQUIREMENTS.md) lists every feature.

| Decision | You get | You give up |
| -------- | ------- | ----------- |
| One server, one Go binary | A cheap deploy. Targets: 10,000 sites, $0.10 for each site for each year. | The server is down on each deploy. The target is less than 30 seconds. |
| SQLite, one database for each site | No database server. Each site's data is apart. | The server manages more than 10,000 databases and their backups. |
| Hot and cold data | Years of history in a few megabytes | Full detail for the last 31 days only ([docs/retention.md](docs/retention.md)). |
| Strict limits | One site cannot slow or fill the server | Rate limits, size limits, and fewer choices: the server makes the site name and the passwords. |
| Typed data, not free JSON | Each app gets the format that it expects | A field that Nighttroop does not know can be lost. |
| Prepared SQL queries only | Queries up to 40% faster, and no ORM | More RAM for each site: about 1 MB to 4 MB. |
| Anonymous sites | One click makes a site. No email address is necessary. | Without your credentials or a recovery email, the site cannot be recovered. |

Why it exists and how it is built: [$0.10 Per-User Per-Year: Nighttroop](https://maori.geek.nz/posts/2026/nighttroop/).

## Documents

| Topic | Document |
| ----- | -------- |
| All features | [REQUIREMENTS.md](REQUIREMENTS.md) |
| Apps | [AAPS](docs/clients/aaps.md), [Loop](docs/clients/loop.md), [Trio](docs/clients/trio.md), [iAPS](docs/clients/iaps.md), [LoopFollow](docs/clients/loopfollow.md), [xDrip+](docs/clients/xdrip.md), [xDrip4iOS](docs/clients/xdrip4ios.md), [Juggluco](docs/clients/juggluco.md), [Nightguard](docs/clients/nightguard.md) |
| Run a server | [docs/deploy.md](docs/deploy.md), [production guide](docs/deploy/prod_flyio/README.md), [staging guide](docs/deploy/staging_flyio/README.md), [docs/config.md](docs/config.md) |
| Operations | [docs/disaster_recovery.md](docs/disaster_recovery.md), [docs/maintenance.md](docs/maintenance.md), [docs/data_processes.md](docs/data_processes.md), [docs/migrations.md](docs/migrations.md), [docs/scripts.md](docs/scripts.md) |
| Development | [DEVELOPMENT.md](DEVELOPMENT.md), [AGENTS.md](AGENTS.md), [AI_POLICY.md](AI_POLICY.md), [TODOs.md](TODOs.md) |
| Rules and settings | [docs/sugarql.md](docs/sugarql.md), [docs/loop_settings.md](docs/loop_settings.md) |
| API | [OpenAPI description](clients/nighttroop/openapi.json), [API versions](#api-versions) |

## API versions

The [OpenAPI description](clients/nighttroop/openapi.json) lists each endpoint. Each server shows it at `/api-docs`.

| Paths | Host | Rule |
| ----- | ---- | ---- |
| `/api/v1/...` | Public host (`<domain>`) | Version 1 of the Nighttroop API. A path, its parameters and its responses do not change in a way that breaks a client. |
| `/api/v1/...` to `/api/v3/...` | Nightscout host of a site (`<site>.ns.<domain>`) | The Nightscout API, with the versions of Nightscout. |
| Paths with no version | Public host and site host (`<site>.<domain>`) | For the pages of Nighttroop. They can change. |

- Version 1 has one endpoint. `POST /api/v1/site` makes a site and returns its credentials one time.
- A v1 endpoint answers each request as one with `Accept: application/json`. The header is not necessary.
- A site host has no `/api/v1` endpoints yet.

Example: `curl -X POST "https://staging.nighttroop.nz/api/v1/site?timezone=Pacific/Auckland&language=en-NZ"`

## Technology

- One Go binary: [Go](https://go.dev), [Templ](https://templ.guide), [htmx](https://htmx.org),
  [Tailwind CSS](https://tailwindcss.com), [templUI](https://templui.io), [Apache ECharts](https://echarts.apache.org).
- Data: [SQLite](https://sqlite.org) (one database for control, one for logs, one for each site),
  [SQLc](https://sqlc.dev), [goverter](https://goverter.jmattheis.de),
  [golang-migrate](https://github.com/golang-migrate/migrate), [liteq](https://github.com/khepin/liteq) (vendored).
- Encryption, hashing and JWTs: [Tink](https://github.com/tink-crypto/tink-go).
- Optional services: S3 for backups (recommended), [Sentry](https://sentry.io), [Prometheus](https://prometheus.io),
  [Resend](https://resend.com) for email, [PagerDuty](https://www.pagerduty.com) for alerts to the admins.

Similar projects: [Nightscout](https://github.com/nightscout/cgm-remote-monitor),
[Nocturne](https://github.com/nightscout/nocturne),
[Nightscout for Cloudflare](https://github.com/sid-luo/nightscout-for-cloudflare).

## Licence

Nighttroop is free software under the [GNU Affero General Public License v3.0](LICENSE) (AGPL-3.0).

If you run a changed Nighttroop for other people over a network, offer them its source.

### Third-party code and data

Items in this repository or its server image, each with its own licence:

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

[IP Geolocation by DB-IP](https://db-ip.com): the DB-IP Lite databases give the location of a sign in. The country
file has no changes. Pages that show a location link to DB-IP, as its licence asks.

`go.mod` lists the Go modules that Nighttroop uses. Each module has its own licence.
