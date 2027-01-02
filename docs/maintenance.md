# Maintenance

How to keep a production Nighttroop server healthy. **Gap** marks a check that the server does not do
([Gaps](#gaps)). The pages below are in the menu of the control site, `https://control.<HOST_NAME>`.

## Find the procedure

| What you see | Procedure |
| --- | --- |
| The server does not answer | [Disaster recovery](disaster_recovery.md#find-the-procedure) |
| A banner | [The banner](#the-banner) |
| A page from PagerDuty | [What the server pages](#what-the-server-pages) |
| Memory, disk or CPU is high | [Disk and memory](#disk-and-memory) |
| A site is over its limit | [Site size](#site-size) |
| A job fails or stops | [Background jobs](#background-jobs) |
| S3 errors, or an old backup | [Disaster recovery: The S3 bucket is lost](disaster_recovery.md#the-s3-bucket-is-lost) |
| A connector fails | The site's connector settings show the errors of its last sync. |
| Nothing | [Schedule](#schedule) |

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

| Page | Look at | Correct | If not |
| --- | --- | --- | --- |
| Every page | Red or amber banner | None | [The banner](#the-banner) |
| **Errors** | Errors after the last check | None about a backup, an upload, S3 or a DB | Read the error. S3: [The S3 bucket is lost](disaster_recovery.md#the-s3-bucket-is-lost). |
| **Sites** | **Backup Uploaded** of a site written now | Less than 65 minutes ago | S3 does not work. Read **Errors**. |
| **Sites** | Sites marked `Unavailable` | None | [One site DB is unavailable](disaster_recovery.md#one-site-db-is-corrupt-or-unavailable) |
| **Connectors** | First rows (most recently failed first) | **State** is `syncing` | Read the connector's errors. `disabled after failing` needs the site's owner. |
| **Usage** | **Memory**, **DB disk used**, **CPU** | Below the [alert levels](#alert-levels) | [Disk and memory](#disk-and-memory) |
| `https://<HOST_NAME>/ready` | `workflows` | `ok` | [Workflows that are stuck](#workflows-that-are-stuck) |

### The banner

| Banner | Cause | Action |
| --- | --- | --- |
| `S3 not connected` | `S3_URL` not set. No backups. | Set the S3 settings ([docs/config.md](config.md#storage-and-backups-s3)). |
| `S3 is not working` | S3 failed at the start. No backups. | Correct S3, or wait. The server restarts when S3 works. |
| `S3 is off` | Control DB is not the one in S3, or no replication. No backups. | [deploy.md 5.4 and 5.5](deploy.md#54-restore-the-control-db-if-missing) |
| `Sentry not connected` | `SENTRY_DSN` not set | Set it. |
| `PagerDuty not connected` | `PAGERDUTY_ROUTING_KEY` not set. No page reaches a person. | [Paging](#paging) |
| `Memory high`, `Disk high`, `CPU high` | At or above its alert level | [Disk and memory](#disk-and-memory) |
| `Sites near their limit`, `Sites at their limit` | Nearly `MAX_SITES` sites | Increase `MAX_SITES`, or archive sites not used. |
| `Sites unavailable` | Their DBs did not open and were not restored | [One site DB is unavailable](disaster_recovery.md#one-site-db-is-corrupt-or-unavailable) |

**Gap:** The S3 banners show the state at the start only. S3 that fails later shows only as errors.

## Each week

| Page | Look at | Correct | If not |
| --- | --- | --- | --- |
| **Job Stats** | **Failed** of each job, each day | 0 | Click the row. Read the errors and logs of the failed runs. |
| **Job Stats** | **Failed** of each row of the queue `effect` (one effect of one kind of workflow, as `alarming.push`), each day | 0 | Click the row. Each error has the site, the workflow and the cause. Read the logs of that site. |
| **Job Stats** | A row of today for each [job](#the-jobs). A job that is a workflow has a row of the queue `workflow`, by the name of its workflow. | Each job has one | [Background jobs](#background-jobs) |
| **Sites**, order **Largest DB** | Sites marked `Over limit` | None | [Site size](#site-size) |
| **Sites**, order **Longest Since Written** | Sites marked `Inactive` | Your decision | **Disable**, then **Archive**, a site that nobody uses. |
| **Events** | `Resource high`, `Site thinned`, `Site db missing` | Each cause known | Read the event. |
| **Rate Limits** | Limiters marked **Nearly full** or **Refusing** | None for normal use | Find the site or IP in **Logs**. Increase the limit only for real use. |
| Sentry | New issues | Each one read | Fix the cause, or make a TODO. |

## Background jobs

**Warning:** Do not let Fly stop an idle machine in production (`auto_stop_machines` in `fly.toml`). The jobs run in
the server, so a stopped machine does no sync, no alarm and no backup.

1. Open **Job Stats**. Each [job](#the-jobs) has a row for each day.
2. Make sure that **Updated** of today's rows is a few minutes ago.
3. Open **Jobs** for the runs of the last minute.
4. Open **Events**, and find `Sites backed up`. Each run that backs up a site records one.
5. If a job fails, find its job ID on **Errors**.
6. If a job has no row of today, restart the server, and read the logs.

**Check:** Each job has a row of today with **Failed** 0.

- **Gap:** A job that stops does not page. Only a person who looks at **Job Stats** finds it.
- A job with a run that continues logs `Cron: Skipping execution because previous run is still in progress`.
- If `METRICS_PORT` is set, `nighttroop_job_runs_total` counts each job's runs, by `result`.

## Site size

Use this for a site marked `Over limit` ([levels](#site-size-levels)).

1. On the control site, open the site's page.
2. Use **Package**. It runs the site job for all the site's data.
3. If the site has a verified email, use **Email this site**, `Your site is over its storage limit`.
4. If the size stays over 3 times the limit, read the site's **Errors** and **Logs** to find what writes it.

**Check:** **Package** shows the size before and after.

**Gap:** No page changes a site's limit.

## Disk and memory

**Warning:** Keep more than 256 MB free. Below it, the server refuses glucose uploads.

1. Read the sizes on **Usage**: **DB disk used**, and **Server DBs**.
2. If a value is over its [alert level](#alert-levels), make the machine or the volume larger
   ([production guide](deploy/prod_flyio/README.md)).
3. After a restore, use a shell on the machine to delete the `*.unopened-<time>` files that you do not need.

**Check:** No `Memory high`, `Disk high` or `CPU high` banner shows.

## Paging

**Gap:** Paging is not set up. Until it is, each page is only an error on **Errors** and in Sentry, and no person
is told.

1. Do the PagerDuty steps in [docs/config.md](config.md#paging-with-pagerduty). Put a person on call in the schedule.
2. Set the person's notification rules for high urgency to an SMS and a phone call.
3. Set the secret `PAGERDUTY_ROUTING_KEY` to the integration key.
4. For an EU account, also set `PAGERDUTY_EVENTS_URL`.
5. Restart the server.
6. On the control site, make sure that the banner `PagerDuty not connected` is gone.
7. Open **Admins**. Use **Test Admin Page** with **Call**.

**Check:** The person's phone rings. Do step 7 and this check each month.

### What the server pages

A page with the same message as an open incident does not page again.

| Level | Message | Action |
| --- | --- | --- |
| Call | `The server did not start, so its sites are down`, `The server stopped with an error, so its sites are down` | [Disaster recovery](disaster_recovery.md#find-the-procedure) |
| Call | `Sites are unavailable, as their DBs could not be restored` (after about 1 hour of tries) | [One site DB is unavailable](disaster_recovery.md#one-site-db-is-corrupt-or-unavailable) |
| SMS | `S3 is not working, so the server started from its DBs here without backups, and restarts when S3 works` | [The banner](#the-banner), `S3 is not working` |
| SMS | S3 is off: the control DB is not the one in S3, could not be checked, or its replication did not start | [The banner](#the-banner), `S3 is off` |
| SMS | `The control DB did not open, so it was restored from its replica in S3` | [deploy.md 5.4 and 5.5](deploy.md#54-restore-the-control-db-if-missing) |
| SMS | `The DBs' disk was nearly full at start, so the server removed its local backup copies`, `The DBs' disk is nearly full, so sites are not created and their writes are refused` | [Disk and memory](#disk-and-memory) |

### What the server does not page

- **Gap:** A stopped machine, or a server that does not answer. An outside monitor must ask
  `https://<HOST_NAME>/health`. It answers 200 and `{"status":"ok"}`.
- **Gap:** S3 or a site backup that fails while the server runs, and a job that stops.
- A connector that fails, a high resource, and a certificate that expires.

The daily and weekly checks find these.

## Workflows that are stuck

The `RunWorkflows` job counts what is late when each run ends. `/ready` shows the counts of the last run
([deploy.md](deploy.md#check-what-a-server-serves)). The server does not page for them, and Fly does not restart it.

| `/ready` | Cause | Action |
| --- | --- | --- |
| `workflows` is `late` | No run ended for more than 5 minutes: the job stopped, or the workflow DB refuses each run | [Background jobs](#background-jobs). Read the errors of `RunWorkflows` in **Job Stats**. |
| `workflows_late` is not 0 | A workflow is due for more than 5 minutes: its step fails at each try, or its kind is not in this version | Read **Errors** for `Workflows did not run`. It has the cause, the first workflow and its site. |
| `workflow_effects_late` is not 0 | An effect is not sent 1 hour after its step: its sender fails at each try, or it has no sender in this version | Read **Logs** for `An effect of a workflow was not sent` and `has no sender`. |
| `workflow_effects_failed` is not 0 | Effects were given up or expired in the last 24 hours, as an alarm push that no try sent. Their workflows got the `failed` event. | Read **Errors** for `An effect of a workflow failed`. No action if the cause is known. |

- The server logs the error `Workflows are stuck` one time, when the first workflow or effect becomes late.
- Each count stops at 1000.
- An effect that expired, and whose kind is not in this version, is in no count.

## Certificates

Fly.io renews the certificates, from Let's Encrypt. The server does not check them.

1. Each month, run `fly certs list --app <app>`.

**Check:** `<HOST_NAME>`, `*.<HOST_NAME>` and `*.ns.<HOST_NAME>` are each `Ready`.

A wildcard certificate renews only while its `_acme-challenge` DNS record stays
([staging guide, step 4](deploy/staging_flyio/README.md#4-connect-your-domain)).

## Dependency and base image updates

1. Each month, run `go run golang.org/x/vuln/cmd/govulncheck@latest ./...`. The `govulncheck` job of CI also runs it.
2. Update each module that it reports ([parts](#parts-to-update)).
3. Run `go generate ./...` and `go test ./...`.
4. Release a version ([deploy.md](deploy.md), production deploy), also if no code changed.

**Check:** The new image has the newest base image and city database.

- **Warning:** After an update of `github.com/benbjohnson/litestream` or `modernc.org/sqlite`, run
  `go test ./startup ./data/replica ./data/db ./background/backup_sites`. These modules write the DBs and the backups.
- **Warning:** If the `govulncheck` job fails, update the module or Go version that it reports. Each pull request fails it until then.
- **Gap:** Nothing proposes updates.

## The DB-IP databases

The built-in country database is `dbip-country.mmdb` of the npm package `@ip-location-db/dbip-country-mmdb`, not
changed. Its version is `2.3.2026060120` (June 2026). The commands need no credentials.

1. Run `npm view @ip-location-db/dbip-country-mmdb version`. If it is `2.3.2026060120`, stop.
2. Run `npm pack @ip-location-db/dbip-country-mmdb`.
3. Run `tar -xzf ip-location-db-dbip-country-mmdb-*.tgz package/dbip-country.mmdb`.
4. Run `cp package/dbip-country.mmdb utils/geoip/dbip-country-lite.mmdb`.
5. Write the new version in this document, and open a PR.

**Check:** `go test ./utils/geoip ./server` passes.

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

**Check:** The tests pass, and both files open.

## Reference

### The jobs

The `RunWorkflows` job sends the connector syncs, at most `BACKGROUND_CONNECTOR_WORKERS` (5) at one time. The site
job (`BackupSiteJob`) also deletes sites never used (`DELETE_AFTER_INACTIVITY_MINS`), and packages.

| Job | Each | If it stops |
| --- | --- | --- |
| `ConnectorEntriesDue` | 5 seconds (`CONNECTOR_INTERVAL_IN_SECONDS`) | A Nightscout entry comes only at the next sync of its minute |
| `CheckAlarmsOfNewReadings` | 5 seconds | Alarms start late |
| `CheckResources` | 5 seconds, to sample the CPU. It checks the resources at each sixth run (30 seconds), first 10 seconds after start | No resource banner. No CPU value. A full disk is not found. |
| `delete_expired_notices`, a workflow that `RunWorkflows` starts by its schedule ([workflows](workflows.md)) | 10 minutes | Expired notices stay |
| `trim_workflows`, a workflow as `delete_expired_notices` | Minute | Workflow DB grows |
| `trim_logs`, a workflow as `delete_expired_notices` | Minute | Logs DB grows |
| `check_alarms`, a workflow as `delete_expired_notices` | Minute | No alarm, such as no data. No alarm push. |
| `sum_refused_requests`, a workflow as `delete_expired_notices` | Minute | No summary of requests refused before sign in |
| `measure_sites`, a workflow as `delete_expired_notices` | 5 minutes | Old DB sizes and abuse scores |
| `summarise_jobs`, a workflow as `delete_expired_notices` | Minute | No daily stats. The `jobs` table of the workflow DB grows. |
| `backup_sites`, a workflow as `delete_expired_notices` | Minute | No site backups. Site DBs grow. |
| `RunWorkflows` | 5 seconds | No workflow moves by its time, and no effect of a workflow is sent, as a connector's sync: no new glucose from Dexcom, LibreLinkUp, Nightscout. Its log `Workflows ran` has the counts of a run, and `Workflows did not run` each cause of a failure. If its `error` says `so the workflow is ended`, the DB limits refused the step of a wait, and the workflow ended: the next event of its site or identity starts a new one. An effect that is not sent is a log line, not a failure of the job. `/ready` shows a run that is late, and what is [stuck](#workflows-that-are-stuck). |

### Site size levels

The limit is 20 MB (20480 KB) unless a control admin set another limit for the site, on the site's page of the
control site (`max_db_size_kb` in `sites.control_settings_json` of the control DB). A looping site is about 14 MB after 1 year
([docs/retention.md](retention.md#size-of-a-site)). The site's admin sees what the site holds on its **Usage** page.

Each row is a level of `site_storage` ([diagram](levels.md#site_storage), `utils/levels/levels.yml`). The code gets
the level of a site from that file, and asks what the server does at the level.

| DB size | Server | Person sees |
| --- | --- | --- |
| 90% (18 MB) | Nothing | Blue banner on the site: `Near the storage limit` |
| Over the limit (20 MB) | Nothing more | Amber banner: `Over the storage limit`. Control **Sites**: `Over limit`. |
| Over 1.5 times (30 MB) | Site job clears device status detail older than 1 day. `Site thinned` event. | The same banner |
| Over 3 times (60 MB) | Writes limited to 12 a minute (`SITE_POST_FLAGGED_PER_MINUTE_LIMIT`) | `429`: `Too many writes: this site's data is far over its storage limit` |
| Over 4 times (80 MB) | Refuses writes that add data, `Retry-After: 3600`. Syncs store nothing. Deletes work. | Red banner: `Storage full`. Apps get `429`. |

### Alert levels

| Setting | Default | At the level |
| --- | --- | --- |
| `MEMORY_ALERT_PERCENT` | 60 | Banner `Memory high`, `Resource high` event |
| `DISK_ALERT_PERCENT` | 60 | Banner `Disk high`, `Resource high` event. None while `DISK_ALERT_FREE_GB` (100) or more is free. |
| `CPU_PEGGED_ALERT_SECONDS` | 20 | Banner `CPU high`, `Resource high` event |
| `DISK_REFUSE_FREE_MB` | 256 | No site is created. Writes that add data are refused. SMS page. |
| 100 MB free at start (fixed) | | Server deletes local backup copies, then the logs DB. If still short, no start. |

### What uses the disk

[deploy.md](deploy.md), Data and backups, lists the files in `DATA_DIR`.

- `backup/` has a compressed copy of each site DB, and each archive. It is smaller than the DBs.
- `db/logsdb.sqlite` has at most `LOGS_DB_MAX_ROWS_PER_TABLE` rows in each table, of at most `LOGS_DB_MAX_DAYS` days.
- `db/workflowdb.sqlite` has the open workflows, and the workflows, records and effects of 90 days, at most the
  10,000 newest records of each workflow. The alarm machines and their transitions are in it. An admin of the
  control site can set a different number of records for one site (`max_workflow_records`, 100 to 100,000).
- **Gap:** The server never deletes `*.unopened-<time>` and `*.replaced-<time>`, the DBs that it moved away before a
  restore.

### Logs and events

- The logs DB keeps the newest 100,000 logs, events and errors (`LOGS_DB_MAX_ROWS_PER_TABLE`), for at most 90 days
  (`LOGS_DB_MAX_DAYS`). It has no IP address.
- The workflow DB keeps a run of a cron job about 1 minute, then one row of stats a job a day, with no limit.
- Neither DB is backed up. A volume loss, or a start with a full disk, loses the logs DB.
- The workflow DB is not backed up. If it is lost, the open workflows and their records are lost. The Alarm Events
  page and the Interventions report have no alarms from before, and the next check of each site starts its alarms
  again.
- To keep the logs DB, use **Download Logs DB** on the **Logs** page.
- Resource checks are kept 3 days, in memory. A restart loses them.
- The server output (`fly logs --app <app>`) has the debug logs and each request's IP address, as Fly keeps it.

### Sentry

If `SENTRY_DSN` is set, Sentry gets each error that the server logs (tokens removed), each page, and client errors
(as warnings). The environment is `DEPLOYMENT`. Sentry tells a person only if an alert rule in Sentry does so.

### Parts to update

| Part | Where | Update |
| --- | --- | --- |
| Go | `go.mod` (`go 1.27.0`), `Dockerfile` (`golang:1.27-alpine`) | Change both. Run the tests. |
| Go modules | `go.mod`, `go.sum` | `go get -u ./... && go mod tidy` |
| Base image | `Dockerfile` (`alpine:3.24`) | Each image build pulls the newest `3.24`. Change the tag for a new Alpine release. |
| IP to City Lite: city of a sign in | `Dockerfile` | Each image build downloads the newest |
| IP to Country Lite: country of a sign in, `ALLOWED_COUNTRIES` | `utils/geoip/dbip-country-lite.mmdb` | [The DB-IP databases](#the-db-ip-databases) |

## Gaps

Each gap has a **Gap** mark in its section. [TODOs.md](../TODOs.md), Operations, lists the gaps in priority order.
