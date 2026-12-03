# Deploy Nighttroop: steps, failures and fixes

What a deploy and a start do, and how each step fails. **Gap** marks a failure with no fix yet ([Gaps](#gaps)).

- Commands: [production guide](deploy/prod_flyio/README.md), [staging guide](deploy/staging_flyio/README.md).
- A failed deploy: [If a deploy fails](deploy/prod_flyio/README.md#if-a-deploy-fails).
- After a deploy: [disaster_recovery.md](disaster_recovery.md), [maintenance.md](maintenance.md),
  [data_processes.md](data_processes.md).

## Deploy types

Nighttroop runs on [Fly.io](https://fly.io): one machine, with every DB on its volume.

| Type | Deploys | Data |
| --- | --- | --- |
| [Production deploy](#production-deploy) | A version tag on `main` that passed CI | Kept |
| [Staging deploy](#staging-deploy) | Each push to `main` | A deploy can delete it |

Both [stop](#step-3-stop-the-old-version) and [start](#step-5-start-the-new-version) the server in the same way.

## Data and backups

`data/` is `DATA_DIR`: `/data`, on the Fly volume.

| Data | On the server | Backup to S3 | Lost if missing |
| --- | --- | --- | --- |
| Control DB: sites, identities, admin, settings | `data/db/controldb.sqlite` | Litestream, each write in a second and on stop, to `<host>/litestream/control`, with SSE-C | Every site. Restored from S3, or no start ([5.4](#54-restore-the-control-db-if-missing)) |
| Site DBs | `data/db/site/<first letter>/<site>.sqlite` | Each changed site, an hour after its last backup (`SITE_BACKUP_INTERVAL_IN_SECONDS`), and on stop | The site, until restored ([5.7](#57-restore-unavailable-sites)) |
| Jobs DB | `data/db/jobsdb.sqlite` | No | Queued jobs (they start again), history. The start makes an empty one. |
| Logs DB: events, errors, logs | `data/db/logsdb.sqlite` | No | Control plane history. The start makes an empty one. |
| Live DB: alarms and other running data | `data/db/livedb.sqlite` | No | Active alarms, until new readings make them again |
| Local site backups (`.sqlite.lz4`) | `data/backup/` | Uploaded as `<host>/sites/<site>.tar.enc` | Nothing, while the DBs are there |
| The volume | Fly | No. A Fly snapshot each day, kept 60 days. | The way back to before a release, if a snapshot was made |
| `KEY_SETS` | A Fly secret | No. Keep it in a password manager. | Every encrypted credential and S3 backup |

- The MAC key of `KEY_SETS` makes the SSE-C key of the control DB replica. A new primary MAC key cannot read the
  old replica. To move to new keys, [roll `KEY_SETS`](deploy/roll_keys.md).
- With bucket versioning, S3 keeps replaced files 90 days (control DB) or 30 days (sites).
- Stores that accept SSE-C include AWS S3, Cloudflare R2 and Backblaze B2.

## Production deploy

```mermaid
flowchart TD
    tag["Push a tag v*"] --> checks{"Step 1: checks pass?"}
    checks -- No --> same["Old version continues. Fix, tag again."]
    checks -- Yes --> build{"Step 2: image builds?"}
    build -- No --> same
    build -- Yes --> stop["Step 3: old version stops. Sites down."]
    stop --> start["Steps 4 and 5: new version starts"]
    start --> health{"Step 6: healthy in 10 minutes?"}
    health -- No --> down["Sites down. Read fly logs."]
    down --> cause{"Cause is the release?"}
    cause -- "No: a secret or S3" --> fix["Fix it. Fly starts the server again."]
    cause -- Yes --> rollback["Roll back"]
    health -- Yes --> ready{"/ready and other checks pass?"}
    ready -- No --> forward["New version serves. Fix forward."]
    ready -- Yes --> good["Deploy is good"]
```

The **Deploy production** workflow (`.github/workflows/deploy-production.yml`) deploys a version tag to each
[environment](deploy/prod_flyio/README.md#environments): the server of one datacenter, such as `syd01` at
`syd01.nighttroop.nz`. `<app>` is the Fly app name of the environment.

### Step 1: The workflow checks the tag

A pushed tag `v*`, or a manual run from `main` with a tag name, starts the workflow. It deploys to one environment
after another, and stops at the first that fails. One deploy of an environment runs at a time.

| Problem | Result | Fix |
| --- | --- | --- |
| Not a version tag (`v1`, `v1.2`, `v1.2.3`; not a branch or `v1.2.3-rc1`), or commit not on `main` | Workflow fails. Nothing deployed. | Tag a commit on `main`. |
| No CI run on `main` passed for the commit | Waits up to 1 hour for a run in progress, then fails | Fix `main`. Tag a merge commit: CI runs for the last commit of a push. |
| No `<environment>.fly.toml`, `app` not `nighttroop-<environment>`, a `CHANGE_ME` value, or no `KEY_SETS` or `S3_*` secret | Workflow fails | [Install steps](deploy/prod_flyio/README.md#install) |
| `PRODUCTION_FLYIO_ENVIRONMENTS` not set, or a manual run not from `main` | Workflow does nothing | Correct until production exists. Run from `main`. |
| `PRODUCTION_FLY_API_TOKEN` expired or not set | Workflow fails. Production keeps its version. | [New token](deploy/prod_flyio/README.md#9-turn-on-the-deploy-workflow) |
| A person with push access changes the workflow on a tag | The checks do not run | A required reviewer on each `production-<environment>` environment. **Gap:** The repository does not enforce this. |
| The tag is moved to a different commit | A different build with the same version | Never move a pushed tag. Tag a new version. |

### Step 2: Fly builds the image

`flyctl deploy` builds the `flyio` `Dockerfile` target, and keeps the image as `registry.fly.io/<app>:<tag>`. The old
version serves during the build.

| Problem | Result | Fix |
| --- | --- | --- |
| The build fails | Workflow fails. Old version continues. | Fix `main`. Tag a new version. |
| A manual deploy uses the `staging` target | It can delete every DB | Always `--build-target flyio`. `utils/config/production_deploy_test.go` guards the workflow and target. |
| The DB-IP city database download fails | Image builds. Sign-ins show only a country. | None. The next build tries again. |

### Step 3: Stop the old version

A volume attaches to one machine, so the `rolling` strategy updates the machine in place. `canary` and `bluegreen`
do not work with a volume. Fly sends `SIGTERM`, and kills the server after `kill_timeout` (300 seconds, the Fly
maximum). The server:

1. Stops HTTP requests and closes every Socket.IO connection. Requests in progress get 5 seconds.
2. Stops background jobs (syncs, alarms, backups). Running jobs get up to 1 minute.
3. Backs up and uploads each site DB that changed after its last upload.
4. Sends the last writes of the control DB to its replica, and closes every DB.
5. Deletes its lock in S3.

**Note:** The sites are down from here until [step 6](#step-6-wait-for-a-healthy-server) passes, usually less than 1
minute.

| Problem | Result | Fix |
| --- | --- | --- |
| S3 is unreachable | Last uploads fail (logged). DBs on the volume are complete. | None: the next start uploads. Do not destroy the volume before then. |
| A job or the uploads take more than 300 seconds | Fly kills the server. The SQLite write-ahead log keeps the DBs complete. S3 has no last changes. | None: the next start uploads, after 60 seconds for the S3 lock. **Gap:** No record of a last backup that did not finish. |
| A phone or app uploads during the stop | The upload fails | Loop, AAPS, Trio and xDrip+ send again later. **Gap:** Not documented or tested: which apps send again, how far back Dexcom, Libre and Nightscout syncs fetch. |

### Step 4: Fly starts the new image

Fly starts the new image on the same machine and volume. The `flyio` target gives `/data` to the server user, then
starts the server.

| Problem | Result | Fix |
| --- | --- | --- |
| A deploy makes a second machine | It has an empty volume, and waits for the S3 lock | Destroy it and its volume. The workflow uses `--ha=false`, and fails unless Fly has exactly one machine. |
| The machine has no volume | `chown: /data: ...`. Fly starts it again. | `fly volumes list --app <app>` ([troubleshooting](deploy/prod_flyio/README.md#the-machine-starts-again-and-again)) |

### Step 5: Start the new version

```mermaid
flowchart TD
    s1["5.1 Read the settings"] --> s2
    subgraph starting["Each request gets 503 starting"]
        s2["5.2 Start S3, take the lock"] --> s3["5.3 Make room"]
        s3 --> s4["5.4 Restore control DB if missing"]
        s4 --> s5["5.5 Open control, jobs, logs, live DBs"]
        s5 --> s6["5.6 Open every site"]
        s6 --> s8["5.8 Make the admin"]
    end
    s8 --> s9["5.9 Accept requests"]
    s9 --> s10["5.10 Start the background jobs"]
    s6 -. "sites that did not open" .-> s7["5.7 Restore them in the background"]
    s4 -- "any step fails" --> exit["Server exits. Admin gets a Call."]
    exit --> again["Fly starts the server again"]
```

- From 5.1 to 5.9 the server listens on port 3000. It answers each request, also `/health`, with 503,
  `Retry-After: 5` and `{"status":"starting"}`.
- Each step logs `Start step`, with the step `done`, its `ms` and the `next` step. If a start does not finish, the
  last such line has its step as `next`.
- The Call says `The server did not start, so its sites are down`, with the error. PagerDuty keeps the Calls of
  each restart as one incident.
- The server also exits on purpose, with an error, when S3 works again after a start without S3, or when another
  server takes its S3 lock.

**Warning:** Do not remove `[[restart]]` `policy = "always"` from `fly.toml`. Without it, the server stays down after
an exit.

#### 5.1 Read the settings

From `[env]` in `fly.toml` and the Fly secrets ([docs/config.md](config.md)).

| Problem | Result | Fix |
| --- | --- | --- |
| A bad value, or a missing necessary setting (such as `KEY_SETS`, `OPERATOR_NAME`, `SUPPORT_EMAIL`). The public `KEY_SETS` of `.env.dev` and `minioadmin` S3 keys are bad values. | `cannot create server config` | Correct `fly.toml` and deploy, or [set the secret](deploy/prod_flyio/README.md#4-set-the-secrets). A release that needs a new setting must say so. |

#### 5.2 Start S3

The server uploads a test object. It tries again after 2, 4, 8 and 16 seconds. A test with no answer fails after 20
seconds. Then the server takes the lock `<host>/server.lock` in the bucket.

| Problem | Result | Fix |
| --- | --- | --- |
| S3 does not work, and the volume has no control DB | Exit after about 30 seconds: `S3_URL is set but S3 is not working` | Outage: wait. Wrong keys or removed bucket: set the `S3_*` secrets. |
| S3 does not work, and the volume has the control DB | Start without S3: `S3 is not working, so the server starts from its DBs here without backups` | The same |
| `S3_URL` is not set | S3 is off: no restore, no backups. The control plane shows this. | |
| Another server holds the lock (a second machine, or a new app while the old one runs) | Waits at "Another server holds the S3 lock", not healthy, until that server stops, or 60 seconds after its last lock write | Stop the old server. After a crash or a kill, wait the 60 seconds. |
| S3 does not refuse a conditional write (`If-None-Match`) | No lock. An error in the logs. The server starts. | |
| Another server takes the lock of a running server (two servers on one bucket only) | `Another server took this server's S3 lock`. Replication and backups stop. Exit, then 503 `starting` while the other runs. | Stop the other server. |

A server that started without S3:

- restores, replicates and backs up nothing;
- shows `S3 is not working` in red in the control plane banner, and pages the admin with an SMS;
- tests S3 every 20 seconds. After 3 good tests in a row, it takes the lock and exits with `S3 works again`. Fly
  starts it again, with S3. The sites are down for that restart only;
- continues to serve without S3 while another server holds the lock.

#### 5.3 Make room and remove leftovers

If the volume has less than 100 MB free, the server removes its local backup copies (`data/backup`), then the logs
DB if still short. It pages the admin with an SMS, and makes both again. Then it removes what a killed restore,
archive or backup left: staging folders next to the DBs, and the temp file next to the backups.

| Problem | Result | Fix |
| --- | --- | --- |
| Still less than 100 MB free | Exit: `the DBs' disk has <n> MB free, and the server needs 100 MB to start` | Make the volume larger. Fly does this automatically at 80% full, to 50 GB (`[mounts]` in `fly.toml`). |

#### 5.4 Restore the control DB if missing

| `data/db/controldb.sqlite` at the start | The server |
| --- | --- |
| Missing, with a replica in S3 | Restores it. A failed restore stops the start. |
| Missing, with no replica or with S3 off | Makes a new control DB, with no control admin |
| Missing, but `controldb.sqlite-wal` or `-shm` is there | First moves that file to `controldb.sqlite.replaced-<time>-wal` or `-shm` |
| There, not of the replica in S3 (made with S3 off, or with another bucket or host), and S3 has no replica | Replicates the file |
| The same, S3 has a replica, and the file has no control admin | Moves the file to `controldb.sqlite.replaced-<time>`, and restores the replica |
| The same, S3 has a replica, and the file has a control admin | Starts with S3 off: `The control DB here is set up, and is not the one replicated in S3` |
| There, and S3 gives an error to that check | Starts with S3 off: `The control DB could not be checked against its replica in S3` |

- `controldb.sqlite.replica`, next to the file, has the address of the replica of the file.
- With S3 off, nothing is replicated or backed up. The banner shows `S3 is off`, in red, with the cause. The admin
  gets an SMS.
- To keep the replica: stop the server, move `data/db/controldb.sqlite` away, and start it.
- To keep the file: delete `<host>/litestream/control` in the bucket, and start the server again.
- After an S3 error: fix S3, and start the server again.
- `go run cmd/keysets/restore_replica.go <path>` restores the replica manually, also while the server runs.

A production server (`MODE=production`) with a new control DB starts in setup only with `ALLOW_SETUP=true`. A
server that lost its data (such as no volume at `DATA_DIR`) looks the same as a new server. The check is after 5.5
opens the control DB, before replication.

| Problem | Result | Fix |
| --- | --- | --- |
| A new control DB, with no `ALLOW_SETUP` | Start stops: `the control DB in <folder> is new, with no control admin, and ALLOW_SETUP is not true` | Server that had data: mount its volume at `DATA_DIR`, or set `S3_URL`, `S3_BUCKET` and `HOST_NAME` to those of its backups, or [restore a snapshot](deploy/prod_flyio/README.md#restore-the-volume-from-a-snapshot). New server: [deploy with `ALLOW_SETUP=true`](deploy/prod_flyio/README.md#6-deploy-the-first-time), then [remove it](deploy/prod_flyio/README.md#10-remove-allow_setup). |
| A new control DB, and site DBs are there | Start stops, also with `ALLOW_SETUP=true`: `the control DB in <folder> is new, with no control admin, and <n> site DBs are there` | Put back `data/db/controldb.sqlite` from a copy, or set S3 to restore it. To start new, move `data/db/site` away first. |

A refused start leaves the new, empty `controldb.sqlite`. The next start refuses it too, or replaces it with the
replica when S3 has one.

**Warning:** Remove `ALLOW_SETUP` after setup. While it is `true`, a server that loses its data and has no replica in
S3 starts new. A server that is set up logs a warning at each start while it is set.

#### 5.5 Open the control, jobs, logs and live DBs

The server opens each DB and runs its new migrations.

| Problem | Result | Fix |
| --- | --- | --- |
| A migration fails | `cannot create control db`, with the DB and migration. The DB is as before, marked dirty. The next open runs the migration again ([docs/migrations.md](migrations.md)). Sites down. | Fix the migration and release. Or [roll back](deploy/prod_flyio/README.md#roll-back), if the previous version opens the DBs. |
| `controldb.sqlite` does not open, and not because of a migration (such as a damaged file) | With S3: moved to `controldb.sqlite.unopened-<time>`, restored from the replica, SMS to the admin. One time only. | To permit it again, delete the `unopened` files. |
| The control DB replication cannot start | Start with S3 off: `The control DB's replication could not start`. `S3 is off` banner, SMS. | Fix the cause in the error (such as an S3 setting). Start the server again. |

#### 5.6 Open every site

The server opens each live and disabled site DB, on all cores, and runs new migrations: about 2 ms for each site. A
site whose file is missing, or does not open or migrate, is unavailable. The start continues.

| Problem | Result | Fix |
| --- | --- | --- |
| A site is unavailable | Its requests get 503. Its error is logged with the site. 5.7 restores it. | [5.7](#57-restore-unavailable-sites). The server keeps a DB that does not open. |
| A migration fails on every site | Every site unavailable. Server healthy, `/ready` `degraded`, workflow fails. | Release a fixed migration. The next start opens the kept DBs. |

To inspect a site DB, use Download DB on the control page of the site. It gets the DB as it is, not migrated. Try a
fix on a copy, then use Upload DB.

#### 5.7 Restore unavailable sites

After the start, in the background, the server restores each unavailable site from its latest S3 backup, 16 at a
time, and opens it. Each is a `site_db_missing` event. A DB that did not open is moved aside first, and put back if
the restored one does not open. The server tries again after 1, 2, 4, 8, 16 and 32 minutes, then pages the admin.

A site stays unavailable, with a logged error, in four conditions: S3 is off, the backup does not have the site,
the download fails, or the restored DB does not open. Fix it on the control page of the site:

| Condition | Use |
| --- | --- |
| The latest backup does not open | Backups in S3: restore an older backup |
| You have a fixed DB, such as one from Download DB | Upload DB |
| No backup, such as a site created immediately before a crash | New Empty DB: the site is served again, empty, with its identities |

**Gap:** Paging is not set up yet, so the page is only an error in the logs and Sentry. After the last try, a site
is not tried again until the next start.

#### 5.8 Make the admin

Development and staging make their admin. A server with no admin prints a setup code and serves only the setup page,
`/health` and `/ready`. [5.4](#54-restore-the-control-db-if-missing) says when production permits this.

#### 5.9 Accept requests

The server answers requests. `/health` answers `ok` when the control DB answers.

#### 5.10 Start the background jobs

Syncs, backups, alarms and other jobs start last. Thus a failed start ran no job, and wrote to no site DB. Only the
restore of unavailable sites (5.7) starts earlier.

### Step 6: Wait for a healthy server

1. `flyctl deploy` waits up to 10 minutes (`wait_timeout`) for the Fly check: `/health` every 15 seconds, after 30
   seconds of grace.
2. The workflow then checks, from outside and with no credentials:
   - `/health`;
   - [`/ready`](#check-what-a-server-serves): `status` `ok`, the `version` of the tag, `background_jobs` `running`,
     `s3` `ok`;
   - the public page and `https://control.<host>/login`;
   - the certificates of `https://deploycheck.<host>` and `https://deploycheck.ns.<host>`.
3. The workflow checks that Fly has exactly one machine, `started`.

**Warning:** Fly does not go back to the previous version. If the new version is not healthy, the sites are down
until a person fixes it.

| Problem | Result | Fix |
| --- | --- | --- |
| The start fails ([step 5](#step-5-start-the-new-version)) | Never healthy. Workflow fails. The machine stays on the new version, Fly restarts it, and the proxy sends it no requests. Sites down. | [If a deploy fails](deploy/prod_flyio/README.md#if-a-deploy-fails). **Gap:** No automatic rollback. |
| A start stops without an error and never finishes | Not healthy in 10 minutes. Workflow fails. Sites down. | `fly logs --app <app>`: the last `Start step` line has the step. |
| A good version starts slowly: big restore, many sites | `flyctl deploy` fails after 10 minutes. The start continues. Clients get 503 `starting`. | Wait for `/health` `ok`, then ask `/ready`. If always slow, increase `wait_timeout` in `fly.toml`. |
| Healthy, but `/ready` is not good: setup, a different version, jobs stopped, S3 down, or sites unavailable | Workflow fails. The new version serves. | Read `/ready` and the logs. [Fix forward](#after-a-version-serves-fix-forward). |
| Healthy but broken: a page gives an error, syncs fail, a query is wrong | Workflow passes | [Fix forward](#after-a-version-serves-fix-forward). **Gap:** No check of a sign in, a site or a sync. |

Fly documentation: [deploy strategy](https://fly.io/docs/reference/configuration/#picking-a-deployment-strategy),
[health checks](https://fly.io/docs/reference/health-checks/),
[Roll back a deploy](https://fly.io/docs/blueprints/rollback-guide/).

#### Check what a server serves

`/health` only asks the control DB. After a deploy, ask `/ready` one time, on the main host. When the server
answers, it is always 200, with counts only:

```sh
curl -fsS https://<host>/ready
```

```json
{"status":"ok","version":"v1.2.3","control_db":"ok","sites_open":120,"sites_unavailable":0,"background_jobs":"running","s3":"ok"}
```

| Field | Values | Meaning |
| --- | --- | --- |
| `status` | `ok`, `setup`, `degraded` | `ok`: every check below passes. `setup`: no control admin, no site served. `degraded`: a check fails. |
| `version` | Such as `v1.2.3` | The `VERSION` build argument. The workflow sets it to the tag. `dev` if not set. |
| `control_db` | `ok`, `unavailable` | The control DB answers |
| `sites_open`, `sites_unavailable` | Numbers | Live and disabled sites with an open DB, and without one ([5.6](#56-open-every-site)) |
| `background_jobs` | `running`, `stopped` | The jobs are started, and not stopped |
| `s3` | `ok`, `off`, `down` | `off`: no `S3_URL`. `down`: `S3_URL` is set, and the server runs without S3. |

- `sites_open` of `0` with `status` `ok` is a server with no sites. For a server that had sites, that is a failure.
- After a restore from S3, `sites_unavailable` goes to 0 as the sites are restored. Ask again for some minutes.
- `s3` is what the server last recorded. `/ready` sends no request to S3. The usual limits for each IP apply.

### After a version serves: fix forward

An earlier version cannot open DBs that a newer version migrated. After a new version serves, release a fix and
deploy again.

- Last resort: [restore the volume from a snapshot](deploy/prod_flyio/README.md#restore-the-volume-from-a-snapshot)
  made before that version. All data written after the snapshot is lost.
- **Gap:** Nothing keeps the data written after that snapshot, to move it into the older DBs.

### The host or the volume fails

See [Risks of one machine](deploy/prod_flyio/README.md#risks-of-one-machine). If the old machine comes back after a
restore, the S3 lock stops the second server: destroy the old machine and volume.

**Gap:** The time of a restore on Fly is not measured, and nothing tests a restore regularly.

## Failures on any deploy

| Problem | Result | Fix |
| --- | --- | --- |
| `KEY_SETS` is cut short | The server does not start: `KEY_SETS cannot be read` | Set the full value from the password manager. |
| `KEY_SETS` is replaced or lost, or its old keys are removed too early | The server starts and pages the admin with an SMS: `KEY_SETS cannot decrypt stored secrets`, with each secret named. Connectors, pushes and TOTP sign-ins stop. Nightscout tokens of apps work. S3 backups of a lost file key, and the control DB replica of a lost MAC key, cannot be read. | Put back the old value from the password manager. Nothing is lost. To move to new keys, [roll `KEY_SETS`](deploy/roll_keys.md). |
| A migration on `main` was edited, not added, after the first production deploy | DBs past it never get the change. Old and new DBs differ. | CI refuses it when `data/sql/MIGRATIONS_FROZEN` exists. **Gap:** It does not exist yet (TODOs P0). |
| A migration is slow on big tables | The start takes more than `wait_timeout` (10 minutes), and the workflow fails. The sites are down until the start finishes. | Before the release, measure it on a large site DB ([docs/migrations.md](migrations.md#measure-a-migration-on-a-large-site-db)). Make the migration cheaper, or increase `wait_timeout` in `fly.toml`. |

## Staging deploy

On each push to `main`, the **Deploy staging** workflow (`.github/workflows/deploy-staging.yml`) runs `flyctl deploy`
with the `staging` `Dockerfile` target. It does not wait for CI. One deploy runs at a time, then the newest push that
waits.

The server stops as in [step 3](#step-3-stop-the-old-version) and starts as in
[step 5](#step-5-start-the-new-version), with no S3. Before the start, `try_migrate_or_delete` checks each DB. **If
one DB fails, it deletes every DB**
([database check](deploy/staging_flyio/README.md#volume-and-database-check)). Failures:
[staging troubleshooting](deploy/staging_flyio/README.md#troubleshooting).

## Gaps

Failures with no fix, or with no fix except a shell on the server. Choose the deploy tools from this list.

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
