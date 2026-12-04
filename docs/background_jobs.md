# Background jobs

How the server runs its background jobs, and what each job does. The code comments point to these sections.

- `background.NewBackGroundManager` adds each job. `Start` starts them as the last step of a start
  ([docs/deploy.md](deploy.md#510-start-the-background-jobs)).
- The jobs DB records each run. The control site shows the runs on its Jobs page.

## Runners

There are two runners. The cron runs each job in the server process on a schedule. Only the connector job also uses
the queue (`liteq`), so that many syncs run at the same time.

```mermaid
flowchart TD
    tick["Cron tick"] --> wrap["ACron.wrap"]
    wrap --> busy{"Is the last run still in progress?"}
    busy -- "Yes" --> skip["Skip this run"]
    busy -- "No" --> run["Run the job function"]
    run -- "returns or panics" --> record["Record the run in the jobs DB"]
    run -- "connector job only" --> queue["QueueJob: connector_job"]
    queue --> consume["Consume: worker pool"]
    consume --> reset["ResetJobs: visibility timeout"]
    consume --> worker["runJob calls RunConnector"]
    worker --> result{"Error or panic?"}
    result -- "No" --> complete["CompleteJob"]
    result -- "Yes" --> fail["FailJob"]
```

| Node | File and function |
| --- | --- |
| Cron tick | `background/cron/cron.go`: `NewCron` (`robfig/cron` with seconds), `AddFunc`, `AddFuncSoon` |
| ACron.wrap | `background/cron/cron.go`: `wrap`. It gives each run its own context with the job name and a `job_id`. |
| Skip this run | `wrap`: a channel of size 1 holds the one permit. A skip writes a log line and no jobs DB row. |
| Record the run | `wrap`: `InsertSuccessfulCronJob`, or `InsertFailedCronJob` for an error or a recovered panic (`data/sql/jobsdb/queries/jobs.sql`) |
| QueueJob | `background/connectors/job.go`: `buildSyncCronFunc`, `queueSync`. `background/liteq/liteq.go`: `QueueJob` |
| Consume | `background/liteq/supervisor.go`: `ConsumerSupervisor.loop`. `background/liteq/liteq.go`: `Consume`, `GrabJobs` |
| ResetJobs | `liteq.go`: `Consume`, with `VisibilityTimeout: 60` from `supervisor.go` |
| runJob | `liteq.go`: `runJob`, `runWorker` (recovers a panic). `background/connectors/job.go`: `workerFunc`, `RunConnector` |
| CompleteJob, FailJob | `data/sql/jobsdb/queries/jobs.sql` |

- The pool has `BACKGROUND_CONNECTOR_WORKERS` workers (default 5). `Consume` takes only as many jobs as it has free
  workers.
- A job that stays `fetched` for more than 60 seconds becomes `failed`, or `queued` if it has attempts left. A
  connector job has 1 attempt.
- A sync job has the deduplication key `<site>-<type>`. A new sync job of the same connector replaces the one in the
  queue. A timed sync and a backfill have their own keys.
- If `Consume` stops with an error, the supervisor starts it again after 2 seconds.
- `BackGroundManager.Stop` stops the cron, waits up to 1 minute for the runs in progress, then stops the consumers
  and waits for their jobs.
- In tests, `RunAllNow` runs each cron job one time, then each job in the queue.

### Every job

| Job name | Schedule | Setting | Package | What it does |
| --- | --- | --- | --- | --- |
| `BackupSiteJob` | Each minute, or each interval if that is shorter (minimum 1 s) | `SITE_BACKUP_INTERVAL_IN_SECONDS` | `background/backup_sites` | Deletes sites never used, packages and backs up sites. See [Site backup](#site-backup). |
| `SummariseJobs` | Each interval (default 60 s) | `UPKEEP_INTERVAL_IN_SECONDS` | `background/summarise_jobs` | Adds the finished runs of the jobs DB to the daily job statistics, then deletes their rows. |
| `SumRefusedRequests` | Each 1 min | None | `background/trim_logs` | Writes one log line that sums the requests refused before sign in. |
| `TrimLogsDB` | Each interval (default 60 s) | `UPKEEP_INTERVAL_IN_SECONDS`, `LOGS_DB_MAX_ROWS_PER_TABLE` | `background/trim_logs` | Keeps the newest rows of each logs DB table. |
| `CheckAlarmsOfNewReadings` | Each 5 s | None | `background/check_alarms` | Checks the alarms of the sites with new readings or new snoozes. See [docs/alarms.md](alarms.md#check). |
| `CheckAlarms` | Each 60 s | None | `background/check_alarms` | Checks the alarms of each site that has an alarm on or kept. |
| `DeleteExpiredSiteBanners` | Each 10 min | None | `background/site_banners` | Deletes the site banners that are past their expiry time. |
| `SampleCPU` | Each 5 s | None | `background/check_resources` | Takes one CPU sample. |
| `CheckResources` | 10 s after the start, then each 30 s | None | `background/check_resources` | Records CPU, memory, goroutines and disk. Refuses writes when the disk is almost full. |
| `MeasureSites` | Each 5 min | None | `background/check_resources` | Measures each site DB and its tables, and gives each site its abuse score. |
| `ConnectorJobManager` | Each interval (default 5 s) | `CONNECTOR_INTERVAL_IN_SECONDS` | `background/connectors` | Puts the syncs that are due in the queue. See [docs/connectors.md](connectors.md#run). |

- `CONNECTOR_INTERVAL_IN_SECONDS` is how frequently the server looks for due syncs. Each connector has its own
  `sync_interval_seconds`: 60 after a success, and 2 times longer after each failure, to a maximum of 600.
- Two subscriptions to the events are not cron jobs: `ControlDB.RecordModelWrites` (it records a site as written) and
  the alarm checker (it adds a site to its pending set).

## Site backup

One tick of `BackupSiteJob`, and the last backup when the server stops.

```mermaid
flowchart TD
    tick["Tick of BackupSiteJob"] --> unused["DeleteUnusedSites"]
    unused --> s3{"Does S3 work?"}
    s3 -- "Yes" --> notup["BackupSitesNotUploaded"]
    s3 -- "No" --> written
    notup --> written["BackupWrittenSites: 500 sites maximum"]
    written --> package["PackageSites"]
    package --> each["backupSite, for each site"]
    each --> copy["site.Backup: copy the DB"]
    copy --> rec["recordBackup"]
    rec --> up{"Does S3 work?"}
    up -- "Yes" --> upload["Upload, then record the upload"]
    up -- "No" --> done["Done"]
```

| Node | File and function |
| --- | --- |
| Tick | `background/backup_sites/job.go`: `SetupCron`, `tick` |
| DeleteUnusedSites | `job.go`: `DeleteUnusedSites`, `findSitesToDelete`, `GetNeverUsedSites`. Query `GetSitesToDelete` (`data/sql/controldb/queries/sites.sql`) |
| BackupSitesNotUploaded | `job.go`: `BackupSitesNotUploaded`. Query `GetSitesNotUploaded` |
| BackupWrittenSites | `job.go`: `BackupWrittenSites`, `backupWrittenSites`. Query `GetSitesToBackUp` |
| PackageSites | `data/db/controldb.go`: `PackageSites` |
| backupSite, recordBackup | `job.go`: `backupSite`, `recordBackup`. Queries `UpdateSiteBackedUp`, `UpdateSitesBackupUploaded` |
| site.Backup | `data/sql/gen/db.go`: `Backup` |
| Upload | `utils/s3utils/s3.go`: `UploadFilesToS3` |

- A site is "never used" if it has no write, and it is older than `DELETE_AFTER_INACTIVITY_MINS` or was last seen
  before that time. The job deletes it and makes no archive.
- `GetSitesToBackUp` gives the sites written since their last backup, if that backup is older than
  `SITE_BACKUP_INTERVAL_IN_SECONDS`. While S3 works, it also gives the sites whose last copy is not uploaded.
- The site that waited longest goes first. One tick does 500 sites at most (`MaxSitesEachTick`).
- A site that fails does not stop the others. The tick returns the errors, and the logs DB gets a `SiteBackupError`.

### When the server stops

```mermaid
flowchart TD
    stop["Signal, serve error, lost lock, or S3 is back"] --> http["Stop HTTP: 5 s maximum"]
    http --> jobs["BackGroundManager.Stop"]
    jobs --> last["BackupToS3: no limit of sites"]
    last --> close["controlDB.Close"]
    close --> unlock["s3Client.Unlock"]
```

| Node | File and function |
| --- | --- |
| Stop HTTP, Stop, Close | `startup/startup.go`: `Run`, `shutdown` |
| BackupToS3 | `background/backup_sites/job.go`: `BackupToS3`. It does `backupWrittenSites` with a limit of -1, then `BackupSitesNotUploaded`. |
| s3Client.Unlock | `startup/startup.go`: `Run` (a `defer`). `utils/s3utils/lock.go`: `Unlock` |

- The last backup uses the time now as `BackedUpBefore`. Thus it backs up each site written since its last backup,
  whatever the age of that backup.
- `controlDB.Close` sends the last writes of the control DB to its replica.
- The unlock is after the last backup. Only then can a different server back up to the bucket.
