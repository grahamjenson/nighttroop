# Deploy Nighttroop: steps, failures and fixes

The deploy strategy: each step, its failures and fixes. Choose new deploy tools from it. **Gap** marks a failure with
no fix yet ([Gaps](#gaps)).

After a deploy, see [disaster_recovery.md](disaster_recovery.md), [maintenance.md](maintenance.md) and
[data_processes.md](data_processes.md).

## Deploy types

Nighttroop runs on [Fly.io](https://fly.io): one machine, with every DB on its volume.

| Type | Server | Deploy |
| --- | --- | --- |
| [Production deploy](#production-deploy) | The Fly.io server in [`docs/deploy/prod_flyio`](deploy/prod_flyio/README.md) | A version tag on `main` that passed CI. Every DB is kept. |
| [Staging deploy](#staging-deploy) | The Fly.io server in [`docs/deploy/staging_flyio`](deploy/staging_flyio/README.md) | Each push to `main`. Its data can be wiped, so it is less important. |

Both run the same server, so the [start](#step-5-start-the-new-version) and [stop](#step-3-stop-the-old-version) are
the same.

## Data and backups

In this table, `data/` is `DATA_DIR`: `/data`, on the Fly volume.

| Data | On the server | Backed up to S3 | If missing |
| --- | --- | --- | --- |
| Control DB: sites, identities, the admin, settings | `data/db/controldb.sqlite` | Replicated by Litestream as it is written, within a second, and on stop, to `<host>/litestream/control`, encrypted by S3 (SSE-C) | Every site. The server restores it from S3, or does not start ([5.4](#54-restore-the-control-db-if-missing)) |
| Site DBs: readings, treatments and settings of each site | `data/db/site/<letter>/<site>.sqlite`, a folder for each first letter of the site ID | Each site written to, an hour after its last backup (`SITE_BACKUP_INTERVAL_IN_SECONDS`), by itself, and on stop | The start stops until restored ([5.7](#57-restore-unavailable-sites)) |
| Jobs DB: queued and past background jobs | `data/db/jobsdb.sqlite` | No | Queued jobs (they start again) and history. If it does not open, the start makes an empty one. |
| Logs DB: events, errors, logs | `data/db/logsdb.sqlite` | No | The control plane history. If it does not open, the start makes an empty one. |
| Live DB: data kept only while running (such as alarms) | `data/db/livedb.sqlite` | No | Active alarms, until new readings make them again |
| Local backups of the site DBs, each compressed with LZ4 (`.sqlite.lz4`) | `data/backup/` | They are uploaded, as `<host>/sites/<site>.tar.enc` | Nothing, while the DBs are there |
| The volume: every file above | The Fly volume | No. Fly makes a snapshot each day, and keeps it 60 days. | The way back to before a release, when a person made a snapshot before it |
| `KEY_SETS` | A Fly secret | No. Keep it in a password manager. | Every encrypted credential and S3 backup |

`KEY_SETS` encrypts the site backups, and its MAC key makes the SSE-C key of the control DB's replica, so a new
primary MAC key cannot read the replica made before it. To move to new keys, see [Roll `KEY_SETS`](deploy/roll_keys.md):
a roll keeps the MAC key and every key that made a backup. With bucket versioning, S3 keeps replaced files 90 days
(control) or 30 days (sites). The stores that take SSE-C include AWS S3, Cloudflare R2 and Backblaze B2.

## Production deploy

The **Deploy production** workflow (`.github/workflows/deploy-production.yml`) deploys a version tag to each
environment in [`docs/deploy/prod_flyio`](deploy/prod_flyio/README.md). An environment is the server of one
datacenter, such as `syd01` at `syd01.nighttroop.nz`. That guide has each command. `<app>` is the Fly app name of
the environment.

### Step 1: The workflow checks the tag

A pushed tag `v*`, or a manual run from `main` with a tag name, starts the workflow. It deploys to one environment
after another, and stops at the first that fails. One deploy of an environment runs at a time.

| Problem | Result | Fix |
| --- | --- | --- |
| The name is not a version tag (`v1.2.3`), or its commit is not on `main` | The workflow fails. Nothing is deployed. | Tag a commit on `main`. |
| The commit has no CI run on `main` that passed | The workflow waits up to 1 hour for a run in progress, then fails | Fix `main`, and tag the fixed commit. CI runs for the last commit of a push, so tag a merge commit. |
| The environment has no `<environment>.fly.toml`, its `app` is not `nighttroop-<environment>`, it has a `CHANGE_ME` value, or the app has no `KEY_SETS` or `S3_*` secret | The workflow fails | Do the [install steps](deploy/prod_flyio/README.md#install). |
| `PRODUCTION_FLYIO_ENVIRONMENTS` is not set | The workflow does nothing | Expected until production exists. |
| `PRODUCTION_FLY_API_TOKEN` expired or is not set | The workflow fails. Production keeps its version. | Make a new token ([guide, step 9](deploy/prod_flyio/README.md#9-turn-on-the-deploy-workflow)). |
| A person with push access changes the workflow on a tag | The checks do not run | Give each `production-<environment>` environment a required reviewer. **Gap:** Not enforced by the repository. |
| The tag is moved to a different commit | The workflow deploys a different build with the same version | Never move a pushed tag. Tag a new version. |

### Step 2: Fly builds the image

`flyctl deploy` builds the `flyio` `Dockerfile` target, and keeps it as `registry.fly.io/<app>:<tag>`. The old version
serves during the build. The build downloads the DB-IP city database.

| Problem | Result | Fix |
| --- | --- | --- |
| The build fails | The workflow fails. The old version continues. | Fix it on `main`, and tag a new version. |
| The deploy uses the `staging` target | Every DB can be deleted | A test (`utils/config/production_deploy_test.go`) refuses a workflow or `flyio` target that can. Deploy by hand only with `--build-target flyio`. |
| The city database download fails | The image builds. Sign-ins show only a country. | None. The next build tries again. |

### Step 3: Stop the old version

The volume can be on only one machine, so the `rolling` strategy updates the machine in place. `canary` and
`bluegreen` do not work with a volume.

Fly sends `SIGTERM`, and kills the server after `kill_timeout` (300 seconds, the Fly maximum). The server:

1. Stops HTTP requests and closes every Socket.IO connection. Requests in progress get 5 seconds.
2. Stops background jobs (syncs, alarms, backups). Running jobs get up to 1 minute.
3. Backs up and uploads each site DB with changes since its last upload.
4. Sends the control DB's last writes to its replica, and closes every DB.
5. Deletes its lock in S3, so the next server starts immediately.

**Note:** The sites are down from here until the new version is healthy in
[step 6](#step-6-wait-for-a-healthy-server), usually less than 1 minute.

| Problem | Result | Fix |
| --- | --- | --- |
| S3 is unreachable | The last uploads fail (logged). The DBs on the volume are whole. | None. The next start uploads them. Do not destroy the volume before then. |
| A job or the uploads take more than 300 seconds | Fly kills the server. The SQLite write-ahead log keeps the DBs whole. S3 misses the last changes. | None. The next start uploads them. The start waits 60 seconds for the S3 lock. **Gap:** No record of an unfinished last backup. |
| A phone or app uploads during the stop | The upload fails | Loop, AAPS, Trio and xDrip+ send it again later. **Gap:** Not documented or tested: which apps retry, how far back Dexcom, Libre and Nightscout syncs fetch. |

### Step 4: Fly starts the new image

1. Fly starts the new image on the same machine, with the same volume.
2. The `flyio` target gives `/data` to the server user.
3. The target starts the server ([step 5](#step-5-start-the-new-version)).

| Problem | Result | Fix |
| --- | --- | --- |
| A deploy makes a second machine | It has an empty volume, and waits for the S3 lock | The workflow uses `--ha=false`, and fails if Fly does not have exactly one machine. Destroy the second machine and its volume. |
| The machine has no volume | The start fails with `chown: /data: ...`, and Fly starts it again | Check `fly volumes list --app <app>` ([troubleshooting](deploy/prod_flyio/README.md#the-machine-starts-again-and-again)). |

### Step 5: Start the new version

The server does 5.1 to 5.10 in order.

After 5.1 the server listens on port 3000. Until 5.9 it answers each request, `/health` too, with 503, `Retry-After: 5`
and `{"status":"starting"}`.

When a step begins, the server logs `Start step`, with the step that is `done`, its time in `ms`, and the `next`
step. Thus the last `Start step` line of a start that does not finish has the step it is at, as `next`.

- A failed step ends the process with its error. Fly starts it again (`[[restart]]` in `fly.toml`).
- A failed step after 5.1 pages the admin with a Call, `The server did not start, so its sites are down`, with the
  error. Each restart sends the same page, which PagerDuty keeps as one incident.
- The server also exits on purpose, with an error, for Fly to start it again:
  - when S3 works again, after a start without S3;
  - when another server takes its S3 lock.
- **Warning:** Do not remove `[[restart]]` `policy = "always"` from `fly.toml`. Without it, the server stays down
  after such an exit.
- A start that always fails restarts until a person fixes it. The deploy fails
  ([step 6](#step-6-wait-for-a-healthy-server)), and Fly does not go back to the previous version.

#### 5.1 Read the settings

From `[env]` in `fly.toml` and the Fly secrets ([docs/config.md](config.md)).

- **Failure:** `cannot create server config`. A bad value, or a missing necessary setting (such as `KEY_SETS`,
  `OPERATOR_NAME`, `SUPPORT_EMAIL`). The public `KEY_SETS` of `.env.dev`, and `minioadmin` S3 keys, are bad values.
- **Fix:** Correct the value in `fly.toml` and deploy again, or set the secret
  ([guide, step 4](deploy/prod_flyio/README.md#4-set-the-secrets)). A release that needs a new setting must say so.

#### 5.2 Start S3

If `S3_URL` is set, the server uploads a test object. It tries again after 2, 4, 8 and 16 seconds. A test that S3
does not answer fails after 20 seconds, so the start does not wait for ever.

- **Failure, with no control DB on the volume:** `S3_URL is set but S3 is not working`, after about 30 seconds. Thus a
  server never starts empty and replicates over its replica.
  - **Fix:** For an outage, wait. For wrong keys or a removed bucket, set the `S3_*` secrets again. Fly starts the
    server again each time it exits.
- **Failure, with the control DB on the volume:** The server starts without S3, so an S3 outage does not stop the sites.
  It logs `S3 is not working, so the server starts from its DBs here without backups`.
  - Nothing is restored, replicated or backed up. The control plane's banner shows `S3 is not working`, in red, and
    the admin is paged with an SMS.
  - The server tests S3 every 20 seconds. After 3 tests in a row work, it takes the lock, stops, and exits with
    `S3 works again`. Fly starts it again, with S3. The sites are down for that restart only.
  - While another server holds the lock, this server does not restart. It continues to serve without S3.
  - **Fix:** For an outage, wait. For wrong keys or a removed bucket, set the `S3_*` secrets again.
- Without `S3_URL`, S3 is off: no restore, no backups. The control plane shows this.

Then the server takes the lock `<host>/server.lock` in the bucket, so no other server backs up to the same folder.

- If another server holds the lock, the start waits. It continues when that server stops, or 60 seconds after that
  server last wrote the lock. A server that Fly killed, or that crashed, leaves its lock, so the next start waits
  those 60 seconds.
- If S3 does not refuse a conditional write (`If-None-Match`), there is no lock. The server logs an error and starts.
- If another server takes the lock of a server that runs, that server logs `Another server took this server's S3
  lock`, stops replicating and backing up, and exits. Fly starts it again, and it waits for the lock: it answers
  503 `starting` while the other server runs. This occurs only when two servers use one bucket. An S3 outage does not
  cause it.

#### 5.3 Make room and remove leftovers

If the volume has less than 100 MB free, the server removes its local copies of the backups
(`data/backup`), then the logs DB if the disk is still short. It pages the admin with an SMS. It makes both again.

- **Failure:** `the DBs' disk has <n> MB free, and the server needs 100 MB to start`. The process exits.
- **Fix:** Make the volume larger. Fly makes it larger automatically at 80% full, to a maximum of 50 GB (`[mounts]`
  in `fly.toml`). Fly starts the server again each time it exits.

Then the server removes staging folders that a killed restore or archive left next to the DBs, and the temp file
that a killed backup left next to the backups. This never stops the start.

#### 5.4 Restore the control DB if missing

Only if `data/db/controldb.sqlite` is not there, the server restores it from its Litestream replica in S3
(`go run cmd/keysets/restore_replica.go <path>` does the same by hand, also while the server runs).

- **Failure:** The restore fails. The start stops.
- If `controldb.sqlite-wal` or `controldb.sqlite-shm` is there without the file, the server moves it to
  `controldb.sqlite.replaced-<time>-wal` or `-shm` before the restore. SQLite does not write it into the restored DB.
- If the file is there, but was made while S3 was off or was another bucket or host, the server does not replicate it
  over the replica in S3. `controldb.sqlite.replica` next to the file has the address of the replica it belongs to.
  - With no replica in S3, the server replicates the file.
  - If the file has no control admin (never set up), the server moves it to `controldb.sqlite.replaced-<time>` and
    restores the replica.
  - If the file has a control admin, the server starts with S3 off, and logs `The control DB here is set up, and is
    not the one replicated in S3`. Nothing is replicated or backed up. To keep the replica, stop the server, move
    `data/db/controldb.sqlite` away, and start it. To keep the file, delete `<host>/litestream/control` in the
    bucket, and start the server again.
  - If S3 gives an error to that check, the server also starts with S3 off, and logs `The control DB could not be
    checked against its replica in S3`. Fix S3, and start the server again.
  - For each of these, the control plane's banner shows `S3 is off`, in red, with why, and the admin is paged with an
    SMS.
- If the file is missing, and there is no replica or S3 is off, the control DB is new: it has no control admin.

A production server (`MODE=production`) with no control admin does not start in setup, unless it is a new server.
A server that lost its data, such as a machine with no volume at `DATA_DIR`, looks the same as a new server.
The server does this check after it opens the control DB (5.5), before it replicates it. A server with a control
admin always starts.

- **Failure:** `the control DB in <folder> is new, with no control admin, and ALLOW_SETUP is not true`. The start
  stops.
  - **Fix, for a server that had data:** Mount its volume at `DATA_DIR`. Or set `S3_URL`, `S3_BUCKET` and `HOST_NAME`
    to those of its backups, to restore it. Or
    [restore the volume from a snapshot](deploy/prod_flyio/README.md#restore-the-volume-from-a-snapshot).
  - **Fix, for a new server:** Deploy with `ALLOW_SETUP=true`
    ([guide, step 6](deploy/prod_flyio/README.md#6-deploy-the-first-time)). Set it up. Then
    [remove `ALLOW_SETUP`](deploy/prod_flyio/README.md#10-remove-allow_setup).
- **Failure:** `the control DB in <folder> is new, with no control admin, and <n> site DBs are there`. The start
  stops, with `ALLOW_SETUP=true` too, because a new server has no site DBs.
  - **Fix:** Put back `data/db/controldb.sqlite` from a copy, or set S3 to restore it. To start new, move `data/db/site`
    away first.
- **Warning:** Remove `ALLOW_SETUP` after setup. While it is `true`, a server that loses its data and has no replica
  in S3 starts new. The server logs a warning at each start while it is set on a server that is set up.
- A start that is refused leaves the new, empty `controldb.sqlite` in `data/db`. The next start refuses it too, or
  replaces it with the replica when S3 has one.

#### 5.5 Open the control, jobs, logs and live DBs

The server opens each and runs its new migrations.

- **Failure:** `cannot create control db`, with the DB and migration. Its transaction rolls back a failed migration,
  so the DB is as before, marked dirty. The next open forces it back a version and runs the migration again
  ([docs/migrations.md](migrations.md)).
- **Fix:** Fix the migration and release again. The sites are down until then. Or
  [roll back](deploy/prod_flyio/README.md#roll-back), if the previous version opens the DBs.
- **Failure:** `data/db/controldb.sqlite` does not open, and it is not a migration that fails (for example, a disk
  damaged the file). With S3, the server moves it to `controldb.sqlite.unopened-<time>`, restores the control DB from
  its replica, and pages the admin with an SMS. It does this one time: delete the `unopened` files to permit it again.
- **Failure:** The control DB's replication cannot start. The server starts with S3 off, and logs `The control DB's
  replication could not start`. The banner shows `S3 is off`, and the admin is paged with an SMS.
- **Fix:** Read the error, fix its cause (for example an S3 setting), and start the server again.

#### 5.6 Open every site

The server opens each live and disabled site DB, on all cores together, and runs new migrations. A site whose file is
missing, or does not open or migrate, is unavailable: the start goes on, and 5.7 restores it. Time: about 2 ms a site.

- **Failure:** A site is unavailable, its requests get 503, and its error is logged with the site. A migration that
  fails on every site leaves every site unavailable, and the server is still healthy. `/ready` then shows `degraded`,
  so the workflow fails ([step 6](#step-6-wait-for-a-healthy-server)).
- **Fix:** Release a fixed migration. A site DB that does not open is kept, so the next start opens it.
- **Inspect:** On the site's control page, use Download DB. It gets the site DB as it is, not migrated, to see why it
  fails and to try a fix on a copy. Then use Upload DB to put the fixed DB back ([5.7](#57-restore-unavailable-sites)).

#### 5.7 Restore unavailable sites

After the start, in the background, the server restores each unavailable site from its latest S3 backup, 16 at a time,
and opens it. Each is a `site_db_missing` event. A site DB that did not open is moved aside first, and put back if the
restored one does not open either.

- **Failure:** The site stays unavailable, with an error logged: S3 is off, the backup does not have the site, the
  download fails, or the restored DB does not open.
- **Fix:** On the site's control page, restore an older backup from Backups in S3, when the latest does not open. Or
  use Upload DB to put a fixed DB in place, such as one from Download DB. Or, as for a site created just before a
  crash, which has no backup, use New Empty DB: the site is served again, empty, with its identities.
- **Retry:** The sites still unavailable are tried again after 1, 2, 4, 8, 16 and 32 minutes, then the admin is paged.
- **Gap:** Paging is not set up yet, so the page is only an error in the logs and Sentry. After the last try, a site is
  not tried again until the next start.

#### 5.8 Make the admin

Development and staging make their admin. A server with no admin prints a setup code and serves only the setup page,
`/health` and `/ready` ([5.4](#54-restore-the-control-db-if-missing) says when production permits this).

#### 5.9 Accept requests

The server answers requests. `/health` answers `ok` when the control DB answers.

- **Failure:** The port is not available. The process exits after 5.1, before S3 or a DB is used.

#### 5.10 Start the background jobs

Syncs, backups, alarms and other jobs start last, when the server answers requests. Thus a start that fails ran no
job, and wrote to no site DB. The restore of unavailable sites (5.7) is the only work that starts earlier.

### Step 6: Wait for a healthy server

1. `flyctl deploy` waits up to 10 minutes (`wait_timeout`) for the Fly check to pass. The check asks `/health` every
   15 seconds, after 30 seconds of grace.
2. The workflow asks `/health` from outside.
3. The workflow asks [`/ready`](#check-what-a-server-serves): `status` `ok`, the `version` of the tag,
   `background_jobs` `running` and `s3` `ok`.
4. The workflow asks the public page, the control sign in page and the wildcard certificates.
5. The workflow checks that Fly has exactly one machine, `started`.

**Warning:** Fly does not go back to the previous version. If the new version is not healthy, the sites are down
until a person fixes it.

| Problem | Result | Fix |
| --- | --- | --- |
| The start fails ([step 5](#step-5-start-the-new-version)) | Never healthy. The workflow fails. The machine stays on the new version, Fly starts it again when it exits, and the Fly proxy sends it no requests. The sites are down. | Read `fly logs --app <app>`. Fix the secret or S3, or [roll back](deploy/prod_flyio/README.md#roll-back): `fly deploy --image <the image before>`. **Gap:** No automatic rollback. |
| A start stops without an error and never finishes | Not healthy in 10 minutes. The workflow fails. The sites are down. | Read `fly logs --app <app>`. The last `Start step` line has the step ([step 5](#step-5-start-the-new-version)). |
| A good version starts slowly: big restore, many sites | `flyctl deploy` fails after 10 minutes. The server continues its start. Clients get 503 `starting`. | Wait. When `/health` answers `ok`, ask [`/ready`](#check-what-a-server-serves). If the start always needs more, increase `wait_timeout` in `fly.toml`. |
| S3 comes back, or the lock is lost, during the wait | The server exits on purpose, and Fly starts it again | None. |
| The older image cannot open a DB that the failed version started to migrate | The rollback is not healthy | Release a fix, or [restore the snapshot](deploy/prod_flyio/README.md#restore-the-volume-from-a-snapshot) from before the deploy. |
| Fly no longer has the older image | The rollback fails | Run the workflow with the older tag. It builds the image again. |
| Healthy, but `/ready` is not good: setup, a different version, jobs stopped, S3 down, or sites unavailable | The workflow fails. The new version serves. | Read `/ready` and `fly logs --app <app>`. [Fix forward](#after-a-version-serves-fix-forward). |
| Healthy but broken: a page errors, syncs fail, a query is wrong | The workflow passes | [Fix forward](#after-a-version-serves-fix-forward). **Gap:** No check of a sign-in, a site or a sync. |

Fly's behaviour is from its documentation: `rolling` is the default with volumes, a failing check only stops requests
to the machine ("your Machines won't automatically restart or stop due to failing their health checks"), and a
rollback is a deploy of a previous image ("There's no special `rollback` command"). See
[health checks](https://fly.io/docs/reference/health-checks/), [deploy strategy](https://fly.io/docs/reference/configuration/#picking-a-deployment-strategy)
and [Roll back a deploy](https://fly.io/docs/blueprints/rollback-guide/).

#### Check what a server serves

`/health` is for the frequent check: it only asks the control DB. After a deploy, ask `/ready` one time, on the main
host: `curl -fsS https://<host>/ready`. It is always 200 when the server answers, with counts only:

```json
{"status":"ok","version":"v1.2.3","control_db":"ok","sites_open":120,"sites_unavailable":0,"background_jobs":"running","s3":"ok"}
```

| Field | Values | Meaning |
| --- | --- | --- |
| `status` | `ok`, `setup`, `degraded` | `ok`: every check below passes. `setup`: the server has no control admin, and serves no site. `degraded`: a check fails. |
| `version` | Example: `v1.2.3` | The `VERSION` build argument of the image. The workflow sets it to the tag. `dev` if not set. |
| `control_db` | `ok`, `unavailable` | The control DB answers. It is open and migrated, or the start fails. |
| `sites_open`, `sites_unavailable` | Numbers | Live and disabled sites with an open DB, and without one ([5.6](#56-open-every-site)). |
| `background_jobs` | `running`, `stopped` | The jobs are started, and not stopped. |
| `s3` | `ok`, `off`, `down` | `off`: no `S3_URL`. `down`: `S3_URL` is set, and the server runs without S3. |

A deploy is good when `status` is `ok`, `version` is the deployed version, and `s3` is `ok`. The workflow checks this.
`sites_open` of `0` with `status` `ok` is a server with no sites: for a server that had sites, that is a failure.

- While the server starts, `/ready` answers 503 `starting`, as each request does.
- After a restore from S3, `sites_unavailable` goes to 0 as the sites are restored
  ([5.7](#57-restore-unavailable-sites)). Ask again for some minutes before the deploy fails.
- `s3` is what the server last recorded. `/ready` does not send a request to S3.
- The same limits for each IP apply as to each request.

### After a version serves: fix forward

Earlier versions cannot open DBs that a newer version migrated. After a new version serves, release a fix and deploy
again.

- Last resort only: [restore the volume from a snapshot](deploy/prod_flyio/README.md#restore-the-volume-from-a-snapshot)
  made before that version, and lose all data written since.
- **Gap:** Nothing keeps the data written after that snapshot, to move it into the older DBs.

### The host or the volume fails

| Problem | Result | Fix |
| --- | --- | --- |
| The Fly host of the volume is down | The sites are down until the host is back: an hour, a day, or longer | [Restore the server from S3](deploy/prod_flyio/README.md#restore-the-server-from-s3) to a new volume. Lost: the control DB's last second, and each site's changes since its last upload (1 hour at most). |
| The host fails and S3 cannot be used | Only the daily volume snapshot (kept 60 days) | [Restore the snapshot](deploy/prod_flyio/README.md#restore-the-volume-from-a-snapshot). Lost: 1 day at most. |
| The old machine comes back after a restore | Two servers use one bucket | The S3 lock stops the second one. Destroy the old machine and volume. |

**Gap:** The time of a restore on Fly is not measured, and nothing tests a restore regularly.

## Failures on any deploy

| Problem | Result | Fix |
| --- | --- | --- |
| `KEY_SETS` is cut short | The server does not start: `KEY_SETS cannot be read` | Set the full value from the password manager. |
| `KEY_SETS` is replaced or lost, or its old keys are removed too early | The server starts and pages the admin with an SMS: `KEY_SETS cannot decrypt stored secrets`, with each secret named. Connectors, pushes and TOTP sign-ins stop. Nightscout tokens of apps work. S3 backups of a lost file key, and the control DB replica of a lost MAC key, cannot be read. | Put back the old value from the password manager. Nothing is lost. To move to new keys, [roll `KEY_SETS`](deploy/roll_keys.md). |
| A migration on `main` was edited, not added, after the first production deploy | DBs past it never get the change. Old and new DBs differ. | CI refuses it when `data/sql/MIGRATIONS_FROZEN` exists. **Gap:** It does not exist yet (TODOs P0). |
| A migration is slow on big tables | The start takes more than `wait_timeout` (10 minutes), and the workflow fails. The sites are down until the start finishes. | Before the release, measure it on a large site DB ([docs/migrations.md](migrations.md#measure-a-migration-on-a-large-site-db)). Make the migration cheaper, or increase `wait_timeout` in `fly.toml`. |
| Two servers use one bucket (such as a second machine, or a new app while the old one runs) | The second one waits at "Another server holds the S3 lock", and is not healthy | Stop the old server, with its last uploads. The new one then starts. |
| A machine with an empty volume restores from S3 | If the old server stopped before its last backup: control DB up to about a second old, sites up to an hour. Jobs, logs and live DBs start empty. | Expected. A new or restored site uploads in about 3 minutes. If it is in the control DB but has no backup, the start stops ([5.7](#57-restore-unavailable-sites)). |

## Staging deploy

On each push to `main`, the **Deploy staging** workflow (`.github/workflows/deploy-staging.yml`) runs `flyctl deploy`
with the `staging` `Dockerfile` target. It does not wait for CI. One deploy runs at a time, then the newest waiting
push.

1. **Fly builds the image.** If this fails, the old version continues.
2. **Fly stops the old machine**, because the volume can be on only one machine. The server stops as in
   [step 3](#step-3-stop-the-old-version), with no S3.
3. **Fly starts the new machine** with `staging_start`, which:
   1. Gives `/data` to the server user.
   2. Runs `try_migrate_or_delete`: it opens and migrates each DB, checks its schema matches a new DB, and prepares
      its queries. **If one fails, it deletes every DB**, and the server starts empty.
   3. Starts the server as in [step 5](#step-5-start-the-new-version), with no S3.
4. **Fly waits for `/health`**, after 30 seconds of grace.

| Problem | Result | Fix |
| --- | --- | --- |
| A migration was changed | Every DB is deleted, with the testers' sites | Expected on staging. The logs say `deleting every database, as one cannot be migrated`. |
| The server cannot start: missing secrets, a wrong `HOST_NAME` | The health check fails. Staging is down. | See [Troubleshooting](deploy/staging_flyio/README.md#troubleshooting). Fix it on `main`, or set the secret. The next deploy fixes staging. Fly does not go back to the old version ([production step 6](#step-6-wait-for-a-healthy-server)). |
| `FLY_API_TOKEN` expired | The workflow fails. Staging keeps the old version. | Make a new token ([staging guide, step 5](deploy/staging_flyio/README.md#5-deploy-every-commit-on-main)). |

## Gaps

Failures with no fix except a shell on the server, or none. Choose the tools from this list. Details are in each step.

1. **An unavailable site is not tried again after about an hour**, until the next start, and its page is only a logged
   error. Its control page can download, upload or empty its DB, but not remove it
   ([5.6](#56-open-every-site), [5.7](#57-restore-unavailable-sites)).
3. **Nothing checks a page or a sync after a deploy** ([step 6](#step-6-wait-for-a-healthy-server)). The workflow
   checks `/health`, [`/ready`](#check-what-a-server-serves), the pages, the certificates and the machine count.
5. **Client behaviour during the stop**: which apps send again, how far back syncs fetch
   ([step 3](#step-3-stop-the-old-version)).
6. **Fix forward is the only way back** ([fix forward](#after-a-version-serves-fix-forward)).
7. **The migrations are not frozen**, because there is no production deploy yet.
8. **The MAC key set and old file keys of `KEY_SETS` cannot be replaced** ([Roll `KEY_SETS`](deploy/roll_keys.md#limits)).
   The encryption and JWT keys can.
11. **A deploy that is not healthy stays down**: no automatic rollback, and no copy of the volume before the
    deploy ([step 6](#step-6-wait-for-a-healthy-server)).
13. **One machine on one host**, with a restore that is not measured or tested
    ([host failure](#the-host-or-the-volume-fails)).
