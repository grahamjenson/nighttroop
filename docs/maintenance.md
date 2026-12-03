# Maintenance

How to keep a production Nighttroop server healthy. **Gap** marks a check that the server does not do
([Gaps](#gaps)).

- The pages below are in the menu of the control site, `https://control.<HOST_NAME>`.
- The Fly.io commands are in the [production guide](deploy/prod_flyio/README.md).

## Find the procedure

```mermaid
flowchart TD
    A{What do you see?}
    A -->|The server does not answer| B[Disaster recovery]
    A -->|A banner| C[The banner]
    A -->|A page from PagerDuty| D[What the server pages]
    A -->|"Memory, disk or CPU is high"| E[Disk and memory]
    A -->|A site is over its limit| F[Site size]
    A -->|A job fails or stops| G[Background jobs]
    A -->|"S3 errors, or an old backup"| H["Disaster recovery: S3 bucket is lost"]
    A -->|A connector fails| I["Connectors: read its errors"]
    A -->|Nothing| J[Schedule]
```

Each box is a section of this document, or of [disaster recovery](disaster_recovery.md#find-the-procedure).

## Schedule

| When | Task |
| --- | --- |
| Each day | [The daily check](#each-day) |
| Each week | [The weekly check](#each-week) |
| Each month | [Updates](#dependency-and-base-image-updates), [a test page](#paging), [the certificates](#certificates) |
| Each 3 months | [The country database](#the-db-ip-databases), [a restore test](#restore-test) |
| At each release | [docs/deploy.md](deploy.md) |

## Each day

Sign in to the control site. The check takes 5 minutes.

| Page | Look at | Correct value | If not |
| --- | --- | --- | --- |
| Every page | The red or amber banner | No banner | [The banner](#the-banner) |
| **Errors** | Errors after the last check | None about a backup, an upload, S3 or a DB | Read the error. S3 errors: [The S3 bucket is lost](disaster_recovery.md#the-s3-bucket-is-lost). |
| **Sites** | **Backup Uploaded** of a site that is written now | Less than 65 minutes ago | S3 does not work. Read **Errors**. |
| **Sites** | A site marked `Unavailable` | None | [One site DB is unavailable](disaster_recovery.md#one-site-db-is-corrupt-or-unavailable) |
| **Connectors** | The first rows (the most recently failed are first) | **State** is `syncing` | Open the connector, and read its errors. `disabled after failing` needs the site's owner. |
| **Usage** | **Memory**, **DB disk used**, **CPU** | Below the alert levels ([Disk and memory](#disk-and-memory)) | Make the machine or the volume larger. |

**Backup Uploaded** of a site in use can be 61 minutes old, plus the time of the upload.

### The banner

| Banner | Meaning | Action |
| --- | --- | --- |
| `S3 not connected` | `S3_URL` is not set. No backups. | Set the S3 settings ([docs/config.md](config.md#storage-and-backups-s3)). |
| `S3 is not working` | S3 failed at the start. No backups. The server restarts when S3 works. | Correct S3, or wait. |
| `S3 is off` | The control DB is not the one in S3, or its replication did not start. No backups. | [deploy.md 5.4 and 5.5](deploy.md#54-restore-the-control-db-if-missing) |
| `Sentry not connected` | `SENTRY_DSN` is not set. | Set it. |
| `PagerDuty not connected` | `PAGERDUTY_ROUTING_KEY` is not set. No page reaches a person. | [Paging](#paging) |
| `Memory high`, `Disk high`, `CPU high` | The value is at or above its alert level. | [Disk and memory](#disk-and-memory) |
| `Sites near their limit`, `Sites at their limit` | The server has nearly `MAX_SITES` sites. | Increase `MAX_SITES`, or archive sites that are not used. |
| `Sites unavailable` | The DBs of these sites did not open and were not restored. | [One site DB is unavailable](disaster_recovery.md#one-site-db-is-corrupt-or-unavailable) |

**Gap:** The S3 banners show the state at the start only. S3 that fails later shows only as errors.

## Each week

| Page | Look at | Correct value | If not |
| --- | --- | --- | --- |
| **Job Stats** | **Failed** of each job, each day | 0 | Click the row, and read the errors and the logs of the failed runs. |
| **Job Stats** | A row of today for each job in [Background jobs](#background-jobs) | Each job has one | The job does not run. Restart the server, and read the logs. |
| **Sites**, order **Largest DB** | Sites marked `Over limit` | None | [Site size](#site-size) |
| **Sites**, order **Longest Since Written** | Sites marked `Inactive` | Your decision | **Disable**, then **Archive**, a site that nobody uses. |
| **Events** | `Resource high`, `Site thinned`, `Site db missing` | None that you do not know the cause of | Read the event. |
| **Rate Limits** | Limiters marked **Nearly full** or **Refusing** | None for normal use | Find the site or IP in **Logs**. Increase the limit only for real use. |
| Sentry | New issues | Each one read | Fix the cause, or make a TODO. |

## Background jobs

**Warning:** Do not let Fly stop an idle machine in production (`auto_stop_machines` in `fly.toml`). The jobs run in
the server, so a stopped machine does no sync, no alarm and no backup.

### See that the jobs run

1. Open **Job Stats**. Each job has a row for each day, with its runs, **Succeeded**, **Failed** and **Updated**.
2. Make sure that **Updated** of today's rows is a few minutes ago.
3. Open **Jobs** for the runs of the last minute.
4. Open **Events**, and find `Sites backed up`. One is recorded for each run that backs up a site.

- A run that fails is an error on **Errors**, with its job ID.
- A job does not start a second run while its last run continues. The log says `Cron: Skipping execution because
  previous run is still in progress`.
- If `METRICS_PORT` is set, `nighttroop_job_runs_total` counts each job's runs, by `result`.
- **Gap:** A job that stops does not page. Only a person who looks at **Job Stats** finds it.

### The jobs

| Job | How often | What it does | If it does not run |
| --- | --- | --- | --- |
| `BackupSiteJob` | Each minute | Deletes sites never used (`DELETE_AFTER_INACTIVITY_MINS`). Packages and backs up each written site whose backup is 1 hour old. | No site backups. Site DBs grow. |
| `ConnectorJobManager` | Each 5 seconds (`CONNECTOR_INTERVAL_IN_SECONDS`) | Queues the Dexcom, LibreLinkUp and Nightscout syncs that are due. 5 workers run them. | No new glucose from connectors |
| `CheckAlarmsOfNewReadings` | Each 5 seconds | Checks the alarms of sites with new readings | Alarms start late |
| `CheckAlarms` | Each minute | Checks every alarm, such as no data | No alarm, no alarm push |
| `CheckResources` | 10 seconds after start, then each 30 seconds | Reads CPU, memory and disk. Refuses writes if the disk is nearly full. | No resource banner. A full disk is not found. |
| `SampleCPU` | Each 5 seconds | Samples the CPU for `CheckResources` | No CPU value |
| `MeasureSites` | Each 5 minutes | Measures each site DB and its tables, and the abuse score | DB sizes on the pages are old |
| `SummariseJobs` | Each minute (`UPKEEP_INTERVAL_IN_SECONDS`) | Makes the daily stats from finished jobs, and deletes those jobs | The jobs DB grows |
| `TrimLogsDB` | Each minute (`UPKEEP_INTERVAL_IN_SECONDS`) | Keeps the newest rows of the logs DB | The logs DB grows |
| `SumRefusedRequests` | Each minute | Logs a summary of the requests refused before sign in | No summary |
| `DeleteExpiredSiteBanners` | Each 10 minutes | Deletes site banners that expired | Nothing a person sees |

## Site size

Each site has a DB size limit of 20 MB (20480 KB, `max_db_size_kb_limit` in the control DB).

### Make a site smaller

1. On the control site, open the site's page.
2. Use **Package**. It runs the site job for all the site's data, and shows the size before and after.
3. If the site has a verified email, use **Email this site**, `Your site is over its storage limit`.
4. If the size stays over 3 times the limit, read the site's **Errors** and **Logs** to find what writes it.

**Gap:** No page changes a site's limit.

### What occurs at each size

| DB size | What the server does | What the person sees |
| --- | --- | --- |
| 90% of the limit (18 MB) | Nothing | A blue banner on the site: `Near the storage limit` |
| Over the limit (20 MB) | Nothing more | An amber banner: `Over the storage limit`. The control **Sites** page marks it `Over limit`. |
| Over 1.5 times (30 MB) | The site job clears the detail of device statuses older than 1 day. A `Site thinned` event records it. | The same banner |
| Over 3 times (60 MB) | The site's writes also use a small limit: 12 a minute (`SITE_POST_FLAGGED_PER_MINUTE_LIMIT`). | Apps get `429` with `Too many writes: this site's data is far over its storage limit`. |
| Over 4 times (80 MB) | Each write that adds data is refused, with `Retry-After: 3600`. Connector syncs store nothing. Deletes work. | A red banner: `Storage full`. Apps get `429`. |

- A looping site is about 14 MB after 1 year ([docs/retention.md](retention.md#size-of-a-site)).
- The site's admin sees what the site holds on its **Usage** page.

## Disk and memory

**Warning:** Keep more than 256 MB free. Below it, the server refuses glucose uploads.

1. Read the sizes on **Usage**: **DB disk used**, and **Server DBs**.
2. If the disk is over the alert level, make the volume larger ([production guide](deploy/prod_flyio/README.md)).
3. After a restore, use a shell on the machine to delete the `*.unopened-<time>` files that you do not need.

| Setting | Default | Result at the level |
| --- | --- | --- |
| `MEMORY_ALERT_PERCENT` | 60 | Banner `Memory high`, and a `Resource high` event |
| `DISK_ALERT_PERCENT` | 60 | Banner `Disk high`, and a `Resource high` event. No warning while `DISK_ALERT_FREE_GB` (100) or more is free. |
| `CPU_PEGGED_ALERT_SECONDS` | 20 | Banner `CPU high`, and a `Resource high` event |
| `DISK_REFUSE_FREE_MB` | 256 | No site is created. Each write that adds data is refused. The admin is paged (SMS). |
| 100 MB free at start (fixed) | | The server deletes its local backup copies, then the logs DB. If still short, it does not start. |

What uses the disk (`DATA_DIR`):

| Path | Content | Size |
| --- | --- | --- |
| `db/site/<letter>/<site>.sqlite` | Each site DB | [Site size](#site-size) |
| `backup/` | One compressed copy of each site DB, and each archive | Smaller than the DBs |
| `db/logsdb.sqlite` | Logs, events, errors | At most `LOGS_DB_MAX_ROWS_PER_TABLE` rows in each table |
| `db/controldb.sqlite`, `db/jobsdb.sqlite` | Sites, identities, jobs | Small |
| `*.unopened-<time>`, `*.replaced-<time>` | A DB that the server moved away before a restore | **Gap:** the server never deletes it. |

## Logs and events

| Data | Kept | Where |
| --- | --- | --- |
| Logs, events, errors | The newest 100,000 rows of each (`LOGS_DB_MAX_ROWS_PER_TABLE`). **Gap:** no time limit. | Logs DB. Not backed up. |
| Jobs | About 1 minute, then only the daily stats | Jobs DB. Not backed up. |
| Daily job stats | No limit. One row for each job each day. | Jobs DB |
| Resource checks | 3 days | In memory. Lost at each restart. |
| Server output (`stdout`), with debug logs | As Fly keeps it | `fly logs --app <app>` |
| Sentry events | As Sentry keeps them | Sentry |

- The logs DB has no IP address. The server output has the IP address of each request.
- To keep the logs DB, use **Download Logs DB** on the **Logs** page.
- A volume loss, or a start with a full disk, loses the logs DB.

## Paging

**Gap:** Paging is not set up. Until it is, each page is only an error on **Errors** and in Sentry, and no person
is told.

### Set up paging

1. Do the PagerDuty steps in [docs/config.md](config.md#paging-with-pagerduty). Put a person on call in the schedule.
2. Set the person's notification rules for high urgency to an SMS and a phone call.
3. Set the secret `PAGERDUTY_ROUTING_KEY` to the integration key.
4. For an EU account, also set `PAGERDUTY_EVENTS_URL`.
5. Restart the server.
6. On the control site, make sure that the banner `PagerDuty not connected` is gone.
7. Open **Admins**. Use **Test Admin Page** with **Call**.
8. Make sure that the person's phone rings.

Do steps 7 and 8 each month.

### What the server pages

| Level | Message | Action |
| --- | --- | --- |
| Call | `The server did not start, so its sites are down` | [Disaster recovery](disaster_recovery.md#find-the-procedure) |
| Call | `The server stopped with an error, so its sites are down` | The same |
| Call | `Sites are unavailable, as their DBs could not be restored` (after about 1 hour of tries) | [One site DB is unavailable](disaster_recovery.md#one-site-db-is-corrupt-or-unavailable) |
| SMS | `S3 is not working, so the server started from its DBs here without backups, and restarts when S3 works` | [The banner](#the-banner), `S3 is not working` |
| SMS | S3 is off: the control DB is not the one in S3, could not be checked, or its replication did not start | [The banner](#the-banner), `S3 is off` |
| SMS | `The control DB did not open, so it was restored from its replica in S3` | [deploy.md 5.4 and 5.5](deploy.md#54-restore-the-control-db-if-missing) |
| SMS | `The DBs' disk was nearly full at start, so the server removed its local backup copies` | [Disk and memory](#disk-and-memory) |
| SMS | `The DBs' disk is nearly full, so sites are not created and their writes are refused` | [Disk and memory](#disk-and-memory) |

A page with the same message as an open incident does not page again.

### What the server does not page

| Problem | How a person finds it |
| --- | --- |
| The machine is stopped, or the server does not answer | **Gap:** an outside monitor must ask `https://<HOST_NAME>/health`. It answers 200 and `{"status":"ok"}`. |
| S3 fails while the server runs. A site backup fails. | **Gap:** no banner. **Errors**, Sentry, **Backup Uploaded** on **Sites** |
| A job stops (**Gap**). A connector fails. | **Job Stats**, **Connectors** |
| Memory, disk or CPU is high | The banner, and `Resource high` events |
| A certificate expires | [Certificates](#certificates) |

### What Sentry reports

If `SENTRY_DSN` is set, Sentry gets:

- each error that the server logs, with tokens removed;
- each page, because a page is logged as an error;
- client errors, as warnings.

An error has these tags: site ID, identity ID, role, request ID, job, connector type, method and route. The Sentry
environment is `DEPLOYMENT`. Sentry tells a person only if an alert rule in Sentry does so.

## Certificates

Fly.io renews the certificates, from Let's Encrypt.

1. Each month, run `fly certs list --app <app>`.
2. Make sure that each certificate is `Ready`.

- The server needs 3 certificates: `<HOST_NAME>`, `*.<HOST_NAME>` and `*.ns.<HOST_NAME>`.
- A wildcard certificate renews only while its `_acme-challenge` DNS record stays
  ([staging guide, step 4](deploy/staging_flyio/README.md#4-connect-your-domain)).
- The server has no certificate of its own, and does not check them.

## Dependency and base image updates

1. Each month, run `go run golang.org/x/vuln/cmd/govulncheck@latest ./...`.
2. Update each module that it reports. Run the full tests.
3. Release a version ([deploy.md, production deploy](deploy.md#production-deploy)), also if no code changed.

The new image has the newest base image and city database.

| Part | Where | How it is updated |
| --- | --- | --- |
| Go | `go.mod` (`go 1.27.0`), `Dockerfile` (`golang:1.27-alpine`) | Change both, and run the tests. |
| Go modules | `go.mod`, `go.sum` | `go get -u ./... && go mod tidy`, then `go generate ./...` and `go test ./...` |
| Base image | `Dockerfile` (`alpine:3.24`) | Each image build pulls the newest `3.24`. Change the tag for a new Alpine release. |
| City database | `Dockerfile` | Each image build downloads the newest |

- **Warning:** After an update of `github.com/benbjohnson/litestream` or `modernc.org/sqlite`, run
  `go test ./startup ./data/replica ./data/db ./background/backup_sites`. These modules write the DBs and the backups.
- **Gap:** CI does not run `govulncheck`, and nothing proposes updates.

## The DB-IP databases

| Database | Where | Used for | Refresh |
| --- | --- | --- | --- |
| IP to Country Lite | Built in: `utils/geoip/dbip-country-lite.mmdb` | The country of a sign in, and `ALLOWED_COUNTRIES` | The procedure below, in a PR |
| IP to City Lite | Downloaded into the image by the `Dockerfile` | The city of a sign in | Each image build |

The built-in file is `dbip-country.mmdb` of the npm package `@ip-location-db/dbip-country-mmdb`, with no changes. Its
version is `2.3.2026060120` (June 2026).

1. Run `npm view @ip-location-db/dbip-country-mmdb version`. If it is `2.3.2026060120`, stop.
2. Run `npm pack @ip-location-db/dbip-country-mmdb`.
3. Run `tar -xzf ip-location-db-dbip-country-mmdb-*.tgz package/dbip-country.mmdb`.
4. Run `cp package/dbip-country.mmdb utils/geoip/dbip-country-lite.mmdb`.
5. Run `go test ./utils/geoip ./server`.
6. Write the new version in this document, and open a PR.

The commands need no credentials.

## Restore test

Each 3 months, prove that the backups restore. Steps 2 to 7 only read the bucket, so the server can run.

1. Run `go test -run 'TestALostVolumeIsRestoredFromS3|TestRestore' ./startup ./data/db ./data/replica`.
2. Get one production site backup from S3, and decrypt it
   ([steps](disaster_recovery.md#read-an-old-backup-of-a-site)).
3. Make sure that `<site>.sqlite` opens.
4. Set the server's settings in the environment: `MODE`, `HOST_NAME`, `OPERATOR_NAME`, `SUPPORT_EMAIL`, `KEY_SETS`
   and the S3 settings.
5. Run `go run cmd/keysets/restore_replica.go <new path>`.
6. Make sure that the file at `<new path>` opens.
7. Delete both files. They contain personal data.

## Gaps

Each gap has a **Gap** mark in its section. [TODOs.md](../TODOs.md), Operations, lists the gaps in priority order.
