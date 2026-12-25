# Configuration

## How the server reads a variable

The server reads each variable in `utils/config/config.go`, from the first of:

1. A command line flag (example: `-HOST_PORT=8080`). Only `MODE`, `HOST_NAME`, `HOST_PORT` and `HOST_PROTOCOL` have one.
2. The environment.
3. The mode's `.env` file: `.env.dev` in development, `.env.test` in test, `.env` in production and staging.
4. The default below.

- An unknown variable in the `.env` file stops the server.
- A limit per minute is a rate. Its burst is how many can be used at once before the rate applies.

## Server

| Variable | Default | Meaning |
| --- | --- | --- |
| `MODE` | None. `test` under `go test`. | Required, except under `go test`. See [Modes](#modes). |
| `HOST_NAME` | `nt.local.t1d.nz` | The domain of site subdomains (example: `abc.nt.local.t1d.nz`), for links and cookies. |
| `HOST_PORT` | `3000` | The listen port. Links to sites have it with `http`, and not with `https`: a proxy takes HTTPS on 443. |
| `HOST_PROTOCOL` | `https` | `http` or `https`, for links and cookies. `http` only in development (which allows only `http`) and test. |
| `DATA_DIR` | `./.dbs` | The SQLite DBs (`db/`) and the backups that wait to upload (`backup/`). |
| `DEPLOYMENT` | `development` | The name of this server (examples: `staging-nz`, `prod-nz`): its Sentry environment, in its startup log. |
| `OPERATOR_NAME` | `T1DNZ` in development and test. Required in production and staging. | Who operates this server, in the terms of service and privacy policy. |
| `SUPPORT_EMAIL` | `nighttroop@t1d.nz` in development and test. Required in production and staging. | How users contact the operator: every page's footer, the terms of service and privacy policy. |
| `FEEDBACK_URL` | Empty | Where users give feedback (examples: a Google Form, GitHub issues). If set, every page's footer and the home page link to it. |

### Modes

`MODE` sets how the server operates. Any other value stops the server.

| Mode | `.env` file | Notes |
| --- | --- | --- |
| `development` | `.env.dev` | Local use only. `air` passes `-MODE=development`. |
| `test` | `.env.test` | Only under `go test`. |
| `production` | `.env` | |
| `staging` | `.env` | As `production`, but with no setup (see [Staging](#staging)), and a large banner on every page: a test site whose data is frequently wiped. |

- `development` and `test`: cheap bcrypt, fixed site names and keys, every initial password `password` and TOTP `123123`.
- Only `development`, `test` and `staging` offer the virtual connector, which makes up glucose.

## Client IP and location

| Variable | Default | Meaning |
| --- | --- | --- |
| `TRUSTED_PROXIES` | `127.0.0.1,::1` | Comma-separated IPs or CIDR ranges of the reverse proxies whose `X-Forwarded-For` the server believes. The client is the last hop before them. |
| `NIGHTTROOP_DOMAINS` | `ntr.nz,nighttroop.nz` | Comma-separated domains of each Nighttroop server of the operator. A site cannot sync from a Nightscout URL on one of them, or on a host under one. Set it for servers on other domains. |
| `FLY_APP_NAME` | Unset | Fly.io sets it. Then the client IP is the `Fly-Client-IP` header, if the TCP peer is in `TRUSTED_PROXIES` and the header is an IP. |
| `GEOIP_DB_PATH` | Empty. The server image sets its DB-IP IP to City Lite database. | A DB-IP IP to City Lite `.mmdb` file, for the city of a sign in. Without it, the built-in IP to Country Lite gives only the country. |
| `ALLOWED_COUNTRIES` | Empty: all | Comma-separated ISO 3166-1 alpha-2 codes (example: `NZ,AU`) of the only countries that can create sites, sign in and recover. |

On Fly.io, the peers in `TRUSTED_PROXIES` are also the only peers whose `Fly-Client-IP` the server believes:

- Set `TRUSTED_PROXIES` to where Fly's proxy connects from (see the staging `fly.toml`).
- Other peers (example: Fly private network machines) can set the header to anything.

`ALLOWED_COUNTRIES`:

- It does not limit addresses of unknown country, signed in sites and the Nightscout API.
- `utils/config/config.go` lists every DB-IP code beside `AllowedCountries`, to copy and remove from.
- A code that is not two letters stops the server.

## Staging

The server uses these only in staging.

| Variable | Default | Meaning |
| --- | --- | --- |
| `STAGING_ADMIN_PASSWORD` | Empty | Required. The control admin password, minimum 16 characters. Keep it secret, never in a committed file. |
| `STAGING_ADMIN_TOTP_SECRET` | Empty | Required. The control admin TOTP secret, minimum 16 base32 characters, also in your authenticator app. |
| `CAPTURE_REQUESTS` | Empty | `true` in staging. See [Request capture](#request-capture). |

The server makes the control admin from them only when it starts without one. A later change does not change the admin.

### Request capture

The server keeps every request and response as a `Captured <method> <path>` log in the logs DB, to show what clients
(Loop, AAPS, Trio) send.

- Each log has the site, identity, IP, headers and bodies (each up to 64 KB), and is up to 256 KB.
- Credentials and connector sign in values (examples: keys, TOTP codes, usernames, URLs) are `REDACTED` in headers,
  query, path and JSON or form bodies.
- Other bodies (a page, text, or over 64 KB): only size and content type.
- Styles, scripts, images and fonts: not kept.
- If the logs DB becomes too large, decrease `LOGS_DB_MAX_ROWS_PER_TABLE`.
- To read them, the control admin uses **Download Logs DB** on the control logs page.

## Security

| Variable | Default | Meaning |
| --- | --- | --- |
| `KEY_SETS` | Empty | Required, except in test mode (fixed keys). The first generation of keys: the four key sets that encrypt secrets in the DBs and backups, and sign each sign in. |
| `KEY_SET_<NAME>` | Not set | Optional. One more generation of keys, to roll the keys. `<NAME>` is 1 to 32 of `A-Z`, `0-9` and `_`. At most 16. |

- The keys in `.env.dev` and `.env.test` are public. Production and staging do not start with them.
- Make `KEY_SETS` with `cmd/keysets/create_keysets.go`, and a `KEY_SET_<NAME>` with
  `cmd/keysets/create_keysets.go <NAME>`.
- The server decrypts and verifies with each generation. It encrypts and signs with the primary generation, which
  the control DB records. If it records none, `KEY_SETS` is the primary.
- The server does not start if a value cannot be read, or if the control DB records a generation that is not set.
- To move to new keys, see [Roll the keys](deploy/roll_keys.md). Do not replace a value with new keys.
- Keep `KEY_SETS` and every `KEY_SET_<NAME>` forever. Each one reads the backups, archives, replica and secrets
  that it encrypted.
- Each generation has its own control DB replica: `<host>/litestream/control` for `KEY_SETS`, and
  `<host>/litestream/control-<NAME>` for `KEY_SET_<NAME>`.
- **Caution:** Keep a copy in a safe place. Without the keys, no one can read the backups.

## Request load

| Variable | Default | Meaning |
| --- | --- | --- |
| `MAX_REQUEST_BODY_BYTES` | `4000000` | The largest request body, above an uploader's largest batch (Juggluco: 5000 readings). Larger gets 413. |
| `REQUESTS_IN_FLIGHT_PER_CPU` | `16` | Requests each CPU works on at once. |
| `REQUESTS_BACKLOG_PER_CPU` | `64` | Requests for each CPU that wait, up to 5 seconds, for one in flight to finish. |

- A site DB uploaded to the control site can be up to 512 MB.
- A request that finds the backlog full, or waits longer, gets 503 and `Retry-After` at once.
- Not counted: the health check, live updates and Socket.IO.
- A quarter of both is kept for Nightscout API writes.
- New glucose readings have `REQUESTS_IN_FLIGHT_PER_CPU` divided by 8 more requests at once, and a queue of their own
  of `REQUESTS_BACKLOG_PER_CPU`.
  - A new glucose reading is a `POST` to the Nightscout API `entries` of at most 16 KiB.
  - Each site has one request in this share at a time.

## Storage and backups (S3)

| Variable | Default | Meaning |
| --- | --- | --- |
| `S3_URL` | None | The S3-compatible endpoint for backups, archives and the replica of the control DB. |
| `S3_BUCKET` | `mybucket` | The bucket. The server turns on versioning and lifecycle rules at startup. |
| `S3_ACCESS_KEY` | `minioadmin` (docker-compose MinIO) | The access key ID. |
| `S3_SECRET_KEY` | `minioadmin` (docker-compose MinIO) | The secret key. |
| `SITE_BACKUP_INTERVAL_IN_SECONDS` | `3600` | How old the backup of a written site is before the server backs the site up again. At least `1`. |
| `CONTROL_BACKUP_RETENTION_DAYS` | `90` | How long S3 keeps a file of the control DB's replica after Litestream replaces or deletes it. At least `1`. |
| `SITE_BACKUP_RETENTION_DAYS` | `30` | The same, for a site backup or archive. At least `1`. |

- Each minute (or each interval, if it is shorter), the job deletes the sites never used, then packages and backs up
  the sites that are due.
- Outside development and test, `S3_URL` must be `https://`: S3 encrypts the replica with SSE-C only over HTTPS.
  Example in development: `http://localhost:9000`, the docker-compose MinIO.

### S3 at startup

- **S3 is off:** no restore on start, no backup upload, and sites cannot be deleted or archived.
- Production does not start without `S3_URL`. A production server restores a missing control DB from its replica,
  so a server that lost its data does not start new. Staging, development and test can run without S3.
- **The restart** is an exit. Fly starts the server again (see [deploy](deploy.md#step-5-start-the-new-version)).
- If `S3_URL` is set, production and staging do not start:
  - with an empty `S3_BUCKET`;
  - without both keys, or with `minioadmin`.
- The server takes a lock in the bucket, so two servers do not back up to the same folder.
  - For the lock, S3 must refuse a conditional write (`If-None-Match` and `If-Match`), as AWS S3 does.
  - If S3 does not refuse it, the server logs an error and has no lock.

## Sites and connectors

| Variable | Default | Meaning |
| --- | --- | --- |
| `MAX_SITES` | `10000` | The most sites the public can create from the home page. A control admin can create more. |
| `MAX_IDENTITIES_PER_USER` | `100` | The most identities on one site. Rate limiters are kept for 20 a site, so more uses no more memory. |
| `DELETE_AFTER_INACTIVITY_MINS` | `10080` (a week) | How long a never used site is kept. At least `1`: `0` deletes each new site at once. |
| `DISABLE_AFTER_INACTIVITY_DAYS` | `7` | How long a site is not written or seen before control marks it Inactive. An admin can disable any live site. |
| `BACKGROUND_CONNECTOR_WORKERS` | `5` | Syncs that the workflow runner sends at one time. |
| `CONNECTOR_INTERVAL_IN_SECONDS` | `5` | How often the server syncs the Nightscout connectors whose next entry is due. |
| `BACKFILL_DAYS` | `7` | How far before the oldest glucose reading of a site a backfill gets records. |

## Logs and alerts

| Variable | Default | Meaning |
| --- | --- | --- |
| `RETENTION_HOT_DAYS` | `31` | How many days of a site the server keeps as rows, for each site with no hot days of its own. A control admin can set the hot days of one site. The minimum is `3`. See [docs/retention.md](retention.md#hot-days-of-one-site). |
| `RETENTION_DELETE_ROWS` | `true` | Unless `false`, the server deletes the CGM readings, treatments and events older than the hot days of their site, after it packages their day. It applies to all sites. See [docs/retention.md](retention.md). |
| `LOGS_DB_MAX_ROWS_PER_TABLE` | `100000` | The newest logs, events and errors each logs DB table keeps. |
| `LOGS_DB_MAX_DAYS` | `90` | How many days the logs DB keeps a log, event or error. |
| `SLOW_QUERY_MS` | `100` | Milliseconds before the server logs a DB query (or a transaction that waits for the write lock) as a `Slow query`. `0` logs none. |
| `QUERY_SAMPLE_PERCENT` | `10` | Percent (0 to 100) of DB queries whose time the server keeps. `0` keeps none. |
| `METRICS_PORT` | `0` | The port of the server's metrics, in Prometheus's format, at `/metrics`. `0` serves no metrics. |
| `SENTRY_DSN` | Empty | Where the server reports errors. Empty turns Sentry off. |
| `PAGERDUTY_ROUTING_KEY` | Empty | The integration key of the PagerDuty service that pages the admin. Empty turns paging off. |
| `PAGERDUTY_EVENTS_URL` | `https://events.pagerduty.com/v2/enqueue` | Where the server sends pages. For an account in the EU region, use `https://events.eu.pagerduty.com/v2/enqueue`. |
| `MEMORY_ALERT_PERCENT` | `60` | Memory used (of the container's limit, else the machine's) at or above which the server warns the control site. |
| `DISK_ALERT_PERCENT` | `60` | The same, for space used on the DBs' disk. |
| `DISK_ALERT_FREE_GB` | `100` | Free GB on the DBs' disk at or above which the disk never warns, however full. |
| `DISK_REFUSE_FREE_MB` | `256` | Free MB on the DBs' disk under which the server refuses data. See below. |
| `CPU_PEGGED_ALERT_SECONDS` | `20` | How long the CPU is at 100% of every core before the server warns the control site. |

- **A `Slow query` log** has its DB, sqlc name, duration and rows, never its values.
- **The sampled query times** give the slowest queries on the control usage page (longest in total since start).
- **The metrics** are: requests, refusals, rate limits, background jobs, sites, disk and Go.
- **Warning:** Let only your private network reach `METRICS_PORT`. The port has no sign in. On Fly.io, set
  `[metrics]` in `fly.toml` (see `docs/deploy/staging_flyio`).
- **Under `DISK_REFUSE_FREE_MB`**, at each check (every 30 seconds), the server creates no site, refuses site writes
  that add data, and pages the admin (SMS).

### Paging with PagerDuty

If a problem needs the admin now, the server pages the admin (example: site DBs cannot be restored). Each page has
a level:

| Level | PagerDuty severity | Urgency (default rule) | The admin gets |
| --- | --- | --- | --- |
| Email | `warning` | Low | Their low urgency notifications, for example an email |
| SMS | `error` | High | Their high urgency notifications, for example an SMS |
| Call | `critical` | High | Their high urgency notifications, for example a call |

PagerDuty selects who to page and how, not Nighttroop. To set it up:

1. In PagerDuty, make a service with an escalation policy and its on-call schedule.
2. Set the service's urgency to **Based on alert severity**.
3. Add an **Events API V2** integration to the service.
4. Set `PAGERDUTY_ROUTING_KEY` to the integration key.
5. Set each person's notification rules for low and high urgency, for example email and then SMS and a call.

**Warning:** Keep the integration key secret. Anyone with it can page the admin.

- SMS and Call are both high urgency. To make a Call ring at once, add an Event Orchestration rule for `critical`.
- A page with the same message as an open incident adds to that incident. It does not page again.
- The server also logs each page as an error, so the control site's errors and Sentry show it.

## Email

| Variable | Default | Meaning |
| --- | --- | --- |
| `RESEND_API_KEY` | Empty | The API key of the Resend account that sends email. Empty turns email off. |
| `RESEND_FROM` | Empty | Who the emails are from: an address of a domain verified in Resend (example: `Nighttroop <hello@example.org>`). Empty turns email off. |
| `RESEND_API_URL` | `https://api.resend.com/emails` | Where the server sends emails. |

## Rate limits

- Each value is a default. A control admin can change it on the control site's **Rate Limits** page.
- The control DB's server settings keep the changed value. It replaces the env value until the admin sets it back.

| Variable | Rate / burst | Counts |
| --- | --- | --- |
| `GLOBAL_RATE_LIMIT` / `GLOBAL_RATE_BURST` | `1200000` / `1200000` | Requests to the whole server. The control site has its own limit at the same rate. Neither limits a signed in control admin. |
| `GLOBAL_IP_PER_MINUTE_LIMIT` / `_BURST` | `720` / `1440` | Requests from one IP. Enough for 4 sites. |
| `SITE_LOGIN_PER_MINUTE_LIMIT` / `_BURST` | `1` / `10` | Sign ins (password or passkey), recoveries and setup codes from one IP. |
| `SITE_LOGIN_NAME_PER_MINUTE_LIMIT` / `_BURST` | `30` / `60` | Sign ins to one username on a site (or a site's passkey sign ins, recoveries or setup code) from all IPs. |
| `SITE_UNAUTH_PER_MINUTE_LIMIT` / `_BURST` | `60` / `360` | Requests from one IP to a site that fail auth or need none. Each Socket.IO handshake counts (about 12 for an AAPS phone's namespaces). |
| `SITE_CREATE_GLOBAL_PER_MINUTE_LIMIT` / `_BURST` | `7` / `20` | Sites created on the whole server. |
| `SITE_CREATE_IP_PER_MINUTE_LIMIT` / `_BURST` | `0.1` / `1` | Sites created from one IP: one each 10 minutes. |
| `SITE_GET_PER_MINUTE_LIMIT` / `_BURST` | `180` / `360` | An identity's authenticated reads. Its site's total can be 4 times this. |
| `SITE_POST_PER_MINUTE_LIMIT` / `_BURST` | `60` / `720` | An identity's authenticated writes. Its site's total can be 4 times this. |
| `SITE_POST_FLAGGED_PER_MINUTE_LIMIT` / `_BURST` | `12` / `36` | Writes of a site whose DB is over 3 times its size limit, as well as its other write limits. A v1 or live update upload costs one for each record. |
| `SITE_UPDATE_CONNECTORS_PER_MINUTE_LIMIT` / `_BURST` | `1` / `4` | A site's saves of connector settings, to add or change one. |
| `SITE_IDENTITY_CREATE_PER_MINUTE_LIMIT` / `_BURST` | `1` / `5` | A site's new identities and credential resets. Each uses bcrypt or makes a TOTP secret. |
| `SITE_DOWNLOAD_PER_MINUTE_LIMIT` / `_BURST` | `1` / `3` | A site's data downloads. Each reads its whole DB. |
| `SITE_REPORT_PRINT_PER_MINUTE_LIMIT` / `_BURST` | `5` / `10` | A site's printable reports. Each builds four months of reports. |
| `SITE_BACKFILL_PER_MINUTE_LIMIT` / `_BURST` | `1` / `2` | A site's connector backfills, all its connectors' together. Each can use a send of the workflow runner for 50 seconds and 200 requests to the host. |
| `SITE_PUSH_PER_MINUTE_LIMIT` / `_BURST` | `10` / `30` | A site's pushes to its devices' apps. Test pushes leave three quarters of the burst for alarm pushes and Loop remote commands. Alarm pushes leave half the burst for Loop remote commands. |
| `SITE_EMAIL_PER_MINUTE_LIMIT` / `_BURST` | `1` / `10` | Email links that all sites together send to verify a site's email. Each site also sends one each hour. A control admin's emails do not use it. |
| `CONNECTOR_SYNC_PER_MINUTE_LIMIT` / `_BURST` | `6` / `1` | Syncs from one Nightscout host (all sites together), or of one Dexcom or LibreLinkUp connector. A sync over the limit waits. A backfill does not use it. |

## Socket.IO live updates

| Variable | Default | Meaning |
| --- | --- | --- |
| `SOCKET_PING_INTERVAL_IN_SECONDS` | `25` | How often the server pings a client: Nightscout's interval, which v2 clients expect. |
| `SOCKET_PING_TIMEOUT_IN_SECONDS` | `20` | How long a ping waits for its pong before the server closes the client. |
| `SOCKET_MAX_PAYLOAD_BYTES` | `100000` | The largest POST body or websocket message. |
| `SOCKET_MAX_SESSIONS_PER_SITE` | `300` | The most live sessions for one site. One identity can hold half. A full site closes its oldest session with no access to open a new one. |
| `SOCKET_MAX_UNAUTH_SESSIONS_PER_IP` | `30` | The most live sessions of a site one IP (an IPv6 /64) can hold before they get access. |
| `SOCKET_MAX_BUFFERED_PACKETS` | `1000` | Packets that wait for a client before the server closes it as too slow. |
| `SOCKET_MAX_BUFFERED_BYTES` | `2000000` | The same, in bytes. |
| `SOCKET_MAX_PACKETS_PER_SECOND` | `20` | Packets a client can send a second, after a burst of 5 seconds' worth, before the server closes it. |

## Scripts

Only the scripts in `cmd/keysets` read these, not the server.

| Variable | Meaning |
| --- | --- |
| `KEY_SETS`, `KEY_SET_<NAME>` | The keys to decrypt with. Set each one that the server has. For `create_keysets.go <NAME>`, optional: the keys that the new keys must not have a Tink key ID of. |
