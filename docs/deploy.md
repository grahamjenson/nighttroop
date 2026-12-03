# Deploy Nighttroop: steps, failures and fixes

The deploy strategy: each step, its failures and fixes. Choose new deploy tools from it. **Gap** marks a failure with
no fix yet ([Gaps](#gaps)).

After a deploy, see [disaster_recovery.md](disaster_recovery.md), [maintenance.md](maintenance.md) and
[data_processes.md](data_processes.md).

## Deploy types

| Type | Server | Deploy |
| --- | --- | --- |
| [Production update](#production-update) | A VPS that runs `docs/deploy/hostinger` or `docs/deploy/voyager` | [`update.sh`](deploy/update.sh), to an image built from a version tag |
| [Production deploy (Fly.io)](#production-deploy-flyio) | The Fly.io server in [`docs/deploy/prod_flyio`](deploy/prod_flyio) | A version tag on `main` that passed CI. Every DB is kept. |
| [Staging deploy](#staging-deploy) | The Fly.io server in [`docs/deploy/staging_flyio`](deploy/staging_flyio) | Each push to `main`. Its data can be wiped, so it is less important. |

All run the same server, so the [start](#step-5-start-the-new-version) and [stop](#step-3-stop-the-old-version) are
the same.

## Data and backups

| Data | On the server | Backed up to S3 | If missing |
| --- | --- | --- | --- |
| Control DB: sites, identities, the admin, settings | `data/db/controldb.sqlite` | Replicated by Litestream as it is written, within a second, and on stop, to `<host>/litestream/control`, encrypted by S3 (SSE-C) | Every site. The server restores it from S3, or does not start ([5.4](#54-restore-the-control-db-if-missing)) |
| Site DBs: readings, treatments and settings of each site | `data/db/site/<letter>/<site>.sqlite`, a folder for each first letter of the site ID | Each site written to, an hour after its last backup (`SITE_BACKUP_INTERVAL_IN_SECONDS`), by itself, and on stop | The start stops until restored ([5.7](#57-restore-unavailable-sites)) |
| Jobs DB: queued and past background jobs | `data/db/jobsdb.sqlite` | No | Queued jobs (they start again) and history. If it does not open, the start makes an empty one. |
| Logs DB: events, errors, logs | `data/db/logsdb.sqlite` | No | The control plane history. If it does not open, the start makes an empty one. |
| Live DB: data kept only while running (such as alarms) | `data/db/livedb.sqlite` | No | Active alarms, until new readings make them again |
| Local backups of the site DBs, each compressed with LZ4 (`.sqlite.lz4`) | `data/backup/` | They are uploaded, as `<host>/sites/<site>.tar.enc` | Nothing, while the DBs are there |
| `update.sh` copies of `./data` | `backups/data-<time>.tar.gz`, the newest 5 | No | The way back to before a release |
| `KEY_SETS` | `nighttroop.env` | No. Keep it in a password manager. | Every encrypted credential and S3 backup |

`KEY_SETS` encrypts the site backups, and its MAC key makes the SSE-C key of the control DB's replica, so a new
primary MAC key cannot read the replica made before it. To move to new keys, see [Roll `KEY_SETS`](deploy/roll_keys.md):
a roll keeps the MAC key and every key that made a backup. With bucket versioning, S3 keeps replaced files 90 days
(control) or 30 days (sites). The stores that take SSE-C include AWS S3, Cloudflare R2 and Backblaze B2.

## Production update

### Step 0: Release a version

1. Push a tag (such as `v1.2.3`) on a commit on `main`.
2. The **Docker image** workflow (`.github/workflows/docker.yml`) builds the default `Dockerfile` target.
3. It pushes `ghcr.io/grahamjenson/nighttroop:v1.2.3` and `:latest`.

The build downloads the DB-IP city database. Without it, the image knows only countries.

| Problem | Result | Fix |
| --- | --- | --- |
| The build fails | No image. Servers keep their version. | Fix it on `main`, and tag a new version. Never move a pushed tag. |
| The tag is on a commit that failed CI, or not on `main` | The image builds | Do not deploy it. Tag a fixed commit. The [Fly.io production deploy](#production-deploy-flyio) refuses it. **Gap:** Nothing stops the image build, or `update.sh`. |
| `:latest` moves to an untried version | `update.sh` with no image argument deploys it | Deploy a version tag, never `:latest`. |
| The city database download fails | Sign-ins show only a country | None. The next build tries again. |

### Step 1: Check and pull the image

On the VPS, run `sudo ./update.sh ghcr.io/grahamjenson/nighttroop:v1.2.3`. The script:

1. Checks that it runs as root, to copy `./data` with its owner.
2. Checks that Nighttroop runs.
3. Pulls the new image, while the old version serves.
4. If that image runs now, exits with 0.

Each failure here is safe. The script stops and changes nothing:

| Problem | Fix |
| --- | --- |
| Not root | Use `sudo`. |
| Nighttroop does not run | Find why (`docker compose logs nighttroop`) first. Start it with `docker compose up -d`. |
| The pull fails: wrong tag, registry down, no network | Check the tag on the Packages page of the repository, and try again. |

### Step 2: Keep the running image

The script tags the running image `nighttroop-rollback:<time>`, to start it again whatever its tag then points to.

### Step 3: Stop the old version

`docker compose stop` sends `SIGTERM`, and kills the server after `stop_grace_period` (2 minutes). The server:

1. Stops HTTP requests and closes every Socket.IO connection. Requests in progress get 5 seconds.
2. Stops background jobs (syncs, alarms, backups). Running jobs get up to 1 minute.
3. Backs up and uploads each site DB with changes since its last upload.
4. Sends the control DB's last writes to its replica, and closes every DB.
5. Deletes its lock in S3, so the next server starts immediately.

**Note:** Nighttroop is down from here until it is healthy in [step 6](#step-6-wait-for-a-healthy-server), usually
less than 1 minute. Caddy answers with a `502`.

| Problem | Result | Fix |
| --- | --- | --- |
| S3 is unreachable | The last uploads fail (logged). The DBs on disk are whole. | None for this server. Do not move to a new VPS until the new version backs up to S3. |
| A job or the uploads take more than 2 minutes | Docker kills the server. The SQLite write-ahead log keeps the DBs whole. | As above. If frequent, increase `stop_grace_period`. **Gap:** No record of an unfinished last backup. |
| A phone or app uploads during the stop | The upload fails | Loop, AAPS, Trio and xDrip+ send it again later. **Gap:** Not documented or tested: which apps retry, how far back Dexcom, Libre and Nightscout syncs fetch. |

### Step 4: Copy `./data`

With nothing writing, the script copies `./data` to `./backups/data-<time>.tar.gz`. A rollback puts this copy back.

| Problem | Result | Fix |
| --- | --- | --- |
| The disk is full, or the copy fails | **The script stops, and Nighttroop stays stopped**, on the old image (`.env` is not changed yet) | Free space (`du -sh /opt/nighttroop/*`, old `data-failed-*` folders, `docker system prune`). Then `docker compose up -d nighttroop`. **Gap:** The script does not restart it, or check space first. |

### Step 5: Start the new version

The script writes the new image into `.env` and runs `docker compose up -d`. The server does 5.1 to 5.10 in order.

After 5.1 the server listens on port 3000. Until 5.9 it answers each request, `/health` too, with 503, `Retry-After: 5`
and `{"status":"starting"}`.

When a step begins, the server logs `Start step`, with the step that is `done`, its time in `ms`, and the `next`
step. Thus the last `Start step` line of a start that does not finish has the step it is at, as `next`.

- A failed step ends the process with its error. Docker starts it again (`restart: unless-stopped`).
- A failed step after 5.1 pages the admin with a Call, `The server did not start, so its sites are down`, with the
  error. Each restart sends the same page, which PagerDuty keeps as one incident.
- **Warning:** Run the server with a restart policy, as `hostinger.compose.yml` and `voyager.compose.yml` do. The
  server also exits on purpose, with an error, for its supervisor to start it again:
  - when S3 works again, after a start without S3;
  - when another server takes its S3 lock.

  With plain `docker run`, or a systemd unit with no `Restart=`, the server stays down after such an exit.
- A start that always fails restarts until `update.sh` stops waiting ([step 6](#step-6-wait-for-a-healthy-server))
  and rolls back.

#### 5.1 Read the settings

From `nighttroop.env` and the compose file ([docs/config.md](config.md)).

- **Failure:** `cannot create server config`. A bad value, or a missing necessary setting (such as `KEY_SETS`,
  `OPERATOR_NAME`, `SUPPORT_EMAIL`). The public `KEY_SETS` of `.env.dev`, and `minioadmin` S3 keys, are bad values.
- **Fix:** Correct `nighttroop.env`, and update again. A release that needs a new setting must say so.

#### 5.2 Start S3

If `S3_URL` is set, the server uploads a test object. It tries again after 2, 4, 8 and 16 seconds. A test that S3
does not answer fails after 20 seconds, so the start does not wait for ever.

- **Failure, with no control DB in `./data`:** `S3_URL is set but S3 is not working`, after about 30 seconds. Thus a
  server never starts empty and replicates over its replica.
  - **Fix:** For an outage, wait. For wrong keys or a removed bucket, fix `nighttroop.env`. When S3 works, run
    `docker compose up -d`.
- **Failure, with the control DB in `./data`:** The server starts without S3, so an S3 outage does not stop the sites.
  It logs `S3 is not working, so the server starts from its DBs here without backups`.
  - Nothing is restored, replicated or backed up. The control plane's banner shows `S3 is not working`, in red, and
    the admin is paged with an SMS.
  - The server tests S3 every 20 seconds. After 3 tests in a row work, it takes the lock, stops, and exits with
    `S3 works again`. Docker starts it again, with S3. The sites are down for that restart only.
  - While another server holds the lock, this server does not restart. It continues to serve without S3.
  - **Fix:** For an outage, wait. For wrong keys or a removed bucket, fix `nighttroop.env` and run
    `docker compose up -d`.
- Without `S3_URL`, S3 is off: no restore, no backups. The control plane shows this.

Then the server takes the lock `<host>/server.lock` in the bucket, so no other server backs up to the same folder.

- If another server holds the lock, the start waits. It continues when that server stops, or 60 seconds after that
  server last wrote the lock. A server that Docker killed, or that crashed, leaves its lock, so the next start waits
  those 60 seconds.
- If S3 does not refuse a conditional write (`If-None-Match`), there is no lock. The server logs an error and starts.
- If another server takes the lock of a server that runs, that server logs `Another server took this server's S3
  lock`, stops replicating and backing up, and exits. Docker starts it again, and it waits for the lock: it answers
  503 `starting` while the other server runs. This occurs only when two servers use one bucket. An S3 outage does not
  cause it.

#### 5.3 Make room and remove leftovers

If the disk of `./data` has less than 100 MB free, the server removes its local copies of the backups
(`data/backup`), then the logs DB if the disk is still short. It pages the admin with an SMS. It makes both again.

- **Failure:** `the DBs' disk has <n> MB free, and the server needs 100 MB to start`. The process exits.
- **Fix:** Free space (`du -sh /opt/nighttroop/*`, old `data-failed-*` folders, `docker system prune`), or make the
  disk larger. Then `docker compose up -d`.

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
A server that lost its data, such as a Fly.io machine with no volume at `DATA_DIR`, looks the same as a new server.
The server does this check after it opens the control DB (5.5), before it replicates it. A server with a control
admin always starts.

- **Failure:** `the control DB in <folder> is new, with no control admin, and ALLOW_SETUP is not true`. The start
  stops.
  - **Fix, for a server that had data:** Mount its volume at `DATA_DIR`. Or get `data/db/controldb.sqlite` from the
    newest `backups/data-*.tar.gz`. Or set `S3_URL`, `S3_BUCKET` and `HOST_NAME` to those of its backups, to restore it.
  - **Fix, for a new server:** Set `ALLOW_SETUP=true` ([docs/config.md](config.md)) and start it. Set it up. Then
    remove `ALLOW_SETUP` and start it again.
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
- **Fix:** `update.sh` rolls back, with the DB from the [step 4](#step-4-copy-data) copy. Fix the migration and
  release again.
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
  fails on every site leaves every site unavailable, and the server is still healthy, so `update.sh` keeps it.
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
  get the site file from a copy in `./backups`, and restart. Or use Upload DB to put a fixed DB in place, such as one
  from Download DB. Or, as for a site created just before a crash, which has no backup, use New Empty DB: the site is
  served again, empty, with its identities.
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

`update.sh` waits up to `HEALTH_TIMEOUT` (default 1800 seconds) for the Docker health check to pass. The check asks
`/health` every 10 seconds.

- A start that fails ends the process, and Docker starts it again. After `MAX_RESTARTS` (default 3) restarts, the
  script rolls back.
- A slow start does not restart, so the script continues to wait. Docker can show it as `unhealthy` after 150 seconds;
  the script ignores that, and Docker shows `healthy` when the server is ready.

| Problem | Result | Fix |
| --- | --- | --- |
| The start fails ([step 5](#step-5-start-the-new-version)) | Never healthy. Rollback ([step 7](#step-7-roll-back-if-not-healthy)). | Read the printed logs. Fix the cause. |
| A good version starts slowly: big restore, many sites | The script waits up to 1800 seconds. Clients get 503 `starting`. | If the start needs more, `sudo HEALTH_TIMEOUT=3600 ./update.sh ...`. |
| S3 comes back, or the lock is lost, during the wait | The server exits on purpose and starts again. Each counts to `MAX_RESTARTS` (default 3). | None, unless it occurs 3 times in one deploy. Then run `update.sh` again. |
| A start stops without an error and never finishes | Not healthy in 1800 seconds. Rollback. | Read the printed logs. The last `Start step` line has the step ([step 5](#step-5-start-the-new-version)). |
| Healthy but broken: a page errors, syncs fail, a query is wrong | The script keeps it | Ask [`/ready`](#check-what-a-server-serves). [Fix forward](#after-a-version-serves-fix-forward). **Gap:** `update.sh` does not ask `/ready`, and nothing checks a page or a sync. |

If healthy, the script deletes all but the newest 5 `./data` copies and previous images, and exits with 0.

#### Check what a server serves

`/health` is for the frequent check: it only asks the control DB. After a deploy, ask `/ready` one time, on the main
host: `curl -fsS https://<host>/ready`. It is always 200 when the server answers, with counts only:

```json
{"status":"ok","version":"v1.2.3","control_db":"ok","sites_open":120,"sites_unavailable":0,"background_jobs":"running","s3":"ok"}
```

| Field | Values | Meaning |
| --- | --- | --- |
| `status` | `ok`, `setup`, `degraded` | `ok`: every check below passes. `setup`: the server has no control admin, and serves no site. `degraded`: a check fails. |
| `version` | Example: `v1.2.3` | The `VERSION` build argument of the image (`docker build --build-arg VERSION=...`). `dev` if not set. |
| `control_db` | `ok`, `unavailable` | The control DB answers. It is open and migrated, or the start fails. |
| `sites_open`, `sites_unavailable` | Numbers | Live and disabled sites with an open DB, and without one ([5.6](#56-open-every-site)). |
| `background_jobs` | `running`, `stopped` | The jobs are started, and not stopped. |
| `s3` | `ok`, `off`, `down` | `off`: no `S3_URL`. `down`: `S3_URL` is set, and the server runs without S3. |

A deploy is good when `status` is `ok`, `version` is the deployed version, and `s3` is `ok` if the server has S3.
`sites_open` of `0` with `status` `ok` is a server with no sites: for a server that had sites, that is a failure.

- While the server starts, `/ready` answers 503 `starting`, as each request does.
- After a restore from S3, `sites_unavailable` goes to 0 as the sites are restored
  ([5.7](#57-restore-unavailable-sites)). Ask again for some minutes before the deploy fails.
- `s3` is what the server last recorded. `/ready` does not send a request to S3.
- The same limits for each IP apply as to each request.

### Step 7: Roll back if not healthy

The script:

1. Prints the last 50 log lines of the new version.
2. Stops it, and moves its `./data` to `./data-failed-<time>`.
3. Puts back `./data` from the step 4 copy.
4. Starts the previous image, and waits until it is healthy.
5. Exits with 1 if the previous version is back, or 2 if not.

A rollback loses nothing: a version that is never healthy took no requests. Delete `data-failed-*` folders manually.

| Problem | Result | Fix |
| --- | --- | --- |
| The previous version is not healthy (exit 2) | Nighttroop is down | Not the release: S3, a setting, the disk, the VPS. Read `docker compose logs nighttroop`, fix it, and `docker compose up -d`. |
| The new version uploaded backups before it failed | S3 has backups in the new format | The previous version replaces each site's backup when the site next changes. Do not restore a new VPS from S3 before then. |

### After a version serves: fix forward

Earlier versions cannot open DBs that a newer version migrated. After a new version serves, release a fix and update
again.

- Last resort only: roll back manually from the copy made before that version, and lose all data written since. See
  **Rolling back by hand** ([Hostinger](deploy/hostinger/hostinger.md#rolling-back-by-hand)).
- **Gap:** Nothing keeps the data written after that copy, to move it into the older DBs.

## Failures on any deploy

| Problem | Result | Fix |
| --- | --- | --- |
| `KEY_SETS` is cut short | The server does not start: `KEY_SETS cannot be read` | Set the full value from the password manager. |
| `KEY_SETS` is replaced or lost, or its old keys are removed too early | The server starts and pages the admin with an SMS: `KEY_SETS cannot decrypt stored secrets`, with each secret named. Connectors, pushes and TOTP sign-ins stop. Nightscout tokens of apps work. S3 backups of a lost file key, and the control DB replica of a lost MAC key, cannot be read. | Put back the old value from the password manager. Nothing is lost. To move to new keys, [roll `KEY_SETS`](deploy/roll_keys.md). |
| A migration on `main` was edited, not added, after the first production deploy | DBs past it never get the change. Old and new DBs differ. | CI refuses it when `data/sql/MIGRATIONS_FROZEN` exists. **Gap:** It does not exist yet (TODOs P0). |
| A migration is slow on big tables | The start takes more than `HEALTH_TIMEOUT` (1800 seconds) and rolls back | Before the release, measure it on a large site DB ([docs/migrations.md](migrations.md#measure-a-migration-on-a-large-site-db)). Increase `HEALTH_TIMEOUT`, or make the migration cheaper. |
| The VPS stops during a deploy | The current step is half done | Start the VPS, then `docker compose up -d`. If `./data` is damaged, put back the newest `backups/data-*.tar.gz`. |
| Two servers use one bucket (such as a new VPS while the old one runs) | The second one waits at "Another server holds the S3 lock", and is not healthy | Stop the old server, with its last uploads. The new one then starts. |
| A new VPS restores from S3 | If the old server stopped before its last backup: control DB up to about a second old, sites up to an hour. Jobs, logs and live DBs start empty. | Expected. A new or restored site uploads in about 3 minutes. If it is in the control DB but has no backup, the start stops ([5.7](#57-restore-unavailable-sites)). |

## Production deploy (Fly.io)

The **Deploy production** workflow (`.github/workflows/deploy-production.yml`) deploys a version tag to the server in
[`docs/deploy/prod_flyio`](deploy/prod_flyio/README.md): one machine, with every DB on its volume. The server stops
and starts as in the [production update](#production-update). There is no `update.sh`, so there is no copy of
`./data` and no automatic rollback.

### Step 1: The workflow checks the tag

A pushed tag `v*`, or a manual run from `main` with a tag name, starts the workflow. One deploy runs at a time.

| Problem | Result | Fix |
| --- | --- | --- |
| The name is not a version tag (`v1.2.3`), or its commit is not on `main` | The workflow fails. Nothing is deployed. | Tag a commit on `main`. |
| The commit has no CI run on `main` that passed | The workflow waits up to 1 hour for a run in progress, then fails | Fix `main`, and tag the fixed commit. CI runs for the last commit of a push, so tag a merge commit. |
| `fly.toml` has a `CHANGE_ME` value, or the app has no `KEY_SETS` or `S3_*` secret | The workflow fails | Do the [install steps](deploy/prod_flyio/README.md#install). |
| `PRODUCTION_FLYIO_APP` is not set | The workflow does nothing | Expected until production exists. |
| `PRODUCTION_FLY_API_TOKEN` expired or is not set | The workflow fails. Production keeps its version. | Make a new token ([guide, step 9](deploy/prod_flyio/README.md#9-turn-on-the-deploy-workflow)). |
| A person with push access changes the workflow on a tag | The checks do not run | Give the `production` environment a required reviewer. **Gap:** Not enforced by the repository. |

### Step 2: Fly builds the image

`flyctl deploy` builds the `flyio` `Dockerfile` target, and keeps it as `registry.fly.io/<app>:<tag>`. The old version
serves during the build.

| Problem | Result | Fix |
| --- | --- | --- |
| The build fails | The workflow fails. The old version continues. | Fix it on `main`, and tag a new version. |
| The deploy uses the `staging` target | Every DB can be deleted | A test (`utils/config/production_deploy_test.go`) refuses a workflow or `flyio` target that can. Deploy by hand only with `--build-target flyio`. |

### Step 3: Fly stops the old version and starts the new one

The volume can be on only one machine, so the `rolling` strategy updates the machine in place. `canary` and
`bluegreen` do not work with a volume.

1. Fly sends `SIGTERM`. The server stops as in [step 3](#step-3-stop-the-old-version), with up to 300 seconds
   (`kill_timeout`, the Fly maximum).
2. Fly starts the new image on the same volume. The `flyio` target gives `/data` to the server user, then starts the
   server as in [step 5](#step-5-start-the-new-version).

| Problem | Result | Fix |
| --- | --- | --- |
| The last uploads take more than 300 seconds | Fly kills the server. The DBs on the volume are whole. S3 misses the last changes. | None. The next start uploads them. The start waits 60 seconds for the S3 lock. |
| The new version fails on a migration | The DBs are kept. Nothing is deleted. The start stops, or the site is unavailable ([5.5](#55-open-the-control-jobs-logs-and-live-dbs), [5.6](#56-open-every-site)). | Release a fix. **Gap:** There is no copy of the volume from before the deploy, unless a person made a snapshot. |
| A deploy makes a second machine | It has an empty volume, and waits for the S3 lock | The workflow uses `--ha=false`, and fails if Fly does not have exactly one machine. Destroy the second machine and its volume. |

### Step 4: Fly waits for the health check

`flyctl deploy` waits up to 10 minutes (`wait_timeout`) for `/health`. Then the workflow checks `/health`, the public
page, the control sign in page and the wildcard certificates from outside, and that Fly has one machine.

| Problem | Result | Fix |
| --- | --- | --- |
| The new version is never healthy | The workflow fails. **Fly does not go back.** The machine stays on the new version, Fly starts it again when it exits, and the Fly proxy sends it no requests. The sites are down. | Read `fly logs`. Fix the secret or S3, or [roll back](deploy/prod_flyio/README.md#roll-back): `fly deploy --image <the image before>`. **Gap:** No automatic rollback. |
| The older image cannot open a DB that the failed version started to migrate | The rollback is not healthy | Release a fix, or [restore the snapshot](deploy/prod_flyio/README.md#restore-the-volume-from-a-snapshot) from before the deploy. |
| Healthy but broken | The workflow passes | [Fix forward](#after-a-version-serves-fix-forward). **Gap:** No check of a sign-in, a site or a sync. |
| Fly no longer has the older image | The rollback fails | Run the workflow with the older tag. It builds the image again. |

Fly's behaviour is from its documentation: `rolling` is the default with volumes, a failing check only stops requests
to the machine ("your Machines won't automatically restart or stop due to failing their health checks"), and a
rollback is a deploy of a previous image ("There's no special `rollback` command"). See
[health checks](https://fly.io/docs/reference/health-checks/), [deploy strategy](https://fly.io/docs/reference/configuration/#picking-a-deployment-strategy)
and [Roll back a deploy](https://fly.io/docs/blueprints/rollback-guide/).

### The host or the volume fails

| Problem | Result | Fix |
| --- | --- | --- |
| The Fly host of the volume is down | The sites are down until the host is back: an hour, a day, or longer | [Restore the server from S3](deploy/prod_flyio/README.md#restore-the-server-from-s3) to a new volume. Lost: the control DB's last second, and each site's changes since its last upload (1 hour at most). |
| The host fails and S3 cannot be used | Only the daily volume snapshot (kept 60 days) | [Restore the snapshot](deploy/prod_flyio/README.md#restore-the-volume-from-a-snapshot). Lost: 1 day at most. |
| The old machine comes back after a restore | Two servers use one bucket | The S3 lock stops the second one. Destroy the old machine and volume. |

**Gap:** The time of a restore on Fly is not measured, and nothing tests a restore regularly.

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
| The server cannot start: missing secrets, a wrong `HOST_NAME` | The health check fails. Staging is down. | See [Troubleshooting](deploy/staging_flyio/README.md#troubleshooting). Fix it on `main`, or set the secret. The next deploy fixes staging. Fly does not go back to the old version ([production step 4](#step-4-fly-waits-for-the-health-check)). |
| `FLY_API_TOKEN` expired | The workflow fails. Staging keeps the old version. | Make a new token ([staging guide, step 5](deploy/staging_flyio/README.md#5-deploy-every-commit-on-main)). |

## Gaps

Failures with no fix except a shell on the server, or none. Choose the tools from this list. Details are in each step.

1. **An unavailable site is not tried again after about an hour**, until the next start, and its page is only a logged
   error. Its control page can download, upload or empty its DB, but not remove it
   ([5.6](#56-open-every-site), [5.7](#57-restore-unavailable-sites)).
3. **`update.sh` checks only `/health`**, not [`/ready`](#check-what-a-server-serves), and nothing checks a page or
   a sync ([step 6](#step-6-wait-for-a-healthy-server)). The Fly.io workflow also checks the pages, the certificates
   and the machine count.
4. **A failed copy leaves Nighttroop stopped**, with no space check first ([step 4](#step-4-copy-data)).
5. **Client behaviour during the stop**: which apps send again, how far back syncs fetch
   ([step 3](#step-3-stop-the-old-version)).
6. **Fix forward is the only way back** ([fix forward](#after-a-version-serves-fix-forward)).
7. **The migrations are not frozen**, because there is no production deploy yet.
8. **The MAC key set and old file keys of `KEY_SETS` cannot be replaced** ([Roll `KEY_SETS`](deploy/roll_keys.md#limits)).
   The encryption and JWT keys can.
9. **A slow start rolls back**: the Docker start period is fixed ([step 6](#step-6-wait-for-a-healthy-server)).
11. **A Fly.io deploy that is not healthy stays down**: no automatic rollback, and no copy of the volume before the
    deploy ([Fly.io step 4](#step-4-fly-waits-for-the-health-check)).
12. **Nothing stops an image build or `update.sh` for a tag that failed CI** ([step 0](#step-0-release-a-version)).
    Only the Fly.io workflow refuses it.
13. **One Fly.io machine on one host**, with a restore that is not measured or tested
    ([host failure](#the-host-or-the-volume-fails)).
