# Deploy Nighttroop: steps, failures and fixes

Each step of a deploy, its failures and the fixes. **Gap** marks a failure with no fix yet ([Gaps](#gaps)).

- The commands are in the [production guide](deploy/prod_flyio/README.md) and the
  [staging guide](deploy/staging_flyio/README.md).
- After a deploy, see [disaster_recovery.md](disaster_recovery.md), [maintenance.md](maintenance.md) and
  [data_processes.md](data_processes.md).

## Deploy types

Nighttroop runs on [Fly.io](https://fly.io): one machine, with every DB on its volume.

| Type | Deploys | Data |
| --- | --- | --- |
| [Production deploy](#production-deploy) | A version tag on `main` that passed CI | Every DB is kept. |
| [Staging deploy](#staging-deploy) | Each push to `main` | A deploy can delete it. |

Both types [stop](#step-3-stop-the-old-version) and [start](#step-5-start-the-new-version) the server in the same way.

## Data and backups

`data/` is `DATA_DIR`: `/data`, on the Fly volume.

| Data | On the server | Backup to S3 | Lost if missing |
| --- | --- | --- | --- |
| Control DB: sites, identities, the admin, settings | `data/db/controldb.sqlite` | Litestream replicates each write in a second, and on stop, to `<host>/litestream/control`. S3 encrypts it (SSE-C). | Every site. The server restores it from S3, or does not start ([5.4](#54-restore-the-control-db-if-missing)). |
| Site DBs: readings, treatments, settings | `data/db/site/<letter>/<site>.sqlite`. `<letter>` is the first letter of the site ID. | Each changed site, an hour after its last backup (`SITE_BACKUP_INTERVAL_IN_SECONDS`), and on stop | The site is unavailable until the server restores it ([5.7](#57-restore-unavailable-sites)). |
| Jobs DB: queued and past background jobs | `data/db/jobsdb.sqlite` | No | Queued jobs (they start again) and history. If it does not open, the start makes an empty one. |
| Logs DB: events, errors, logs | `data/db/logsdb.sqlite` | No | The control plane history. If it does not open, the start makes an empty one. |
| Live DB: data for a running server only, such as alarms | `data/db/livedb.sqlite` | No | Active alarms, until new readings make them again |
| Local backups of the site DBs (`.sqlite.lz4`) | `data/backup/` | Uploaded as `<host>/sites/<site>.tar.enc` | Nothing, while the DBs are there |
| The volume: every file above | The Fly volume | No. Fly makes a snapshot each day, and keeps it 60 days. | The way back to before a release, if a person made a snapshot before it |
| `KEY_SETS` | A Fly secret | No. Keep it in a password manager. | Every encrypted credential and S3 backup |

- `KEY_SETS` encrypts the site backups. Its MAC key makes the SSE-C key of the control DB replica, so a new primary
  MAC key cannot read the old replica.
- To move to new keys, [roll `KEY_SETS`](deploy/roll_keys.md). A roll keeps the MAC key and each key that made a backup.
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
[environment](deploy/prod_flyio/README.md#environments). An environment is the server of one datacenter, such as
`syd01` at `syd01.nighttroop.nz`. `<app>` is the Fly app name of the environment. During an incident, start at
[If a deploy fails](deploy/prod_flyio/README.md#if-a-deploy-fails).

### Step 1: The workflow checks the tag

A pushed tag `v*`, or a manual run from `main` with a tag name, starts the workflow. It deploys to one environment
after another, and stops at the first that fails. One deploy of an environment runs at a time.

| Problem | Result | Fix |
| --- | --- | --- |
| The name is not a version tag (`v1`, `v1.2`, `v1.2.3`; not a branch or `v1.2.3-rc1`), or its commit is not on `main` | The workflow fails. Nothing is deployed. | Tag a commit on `main`. |
| The commit has no CI run on `main` that passed | The workflow waits up to 1 hour for a run in progress, then fails. | Fix `main`, and tag the fixed commit. CI runs for the last commit of a push, so tag a merge commit. |
| The environment has no `<environment>.fly.toml`, its `app` is not `nighttroop-<environment>`, it has a `CHANGE_ME` value, or the app has no `KEY_SETS` or `S3_*` secret | The workflow fails. | Do the [install steps](deploy/prod_flyio/README.md#install). |
| `PRODUCTION_FLYIO_ENVIRONMENTS` is not set, or a manual run is not from `main` | The workflow does nothing. | None for the variable: this is correct until production exists. Run the workflow from `main`. |
| `PRODUCTION_FLY_API_TOKEN` expired or is not set | The workflow fails. Production keeps its version. | Make a new token ([guide, step 9](deploy/prod_flyio/README.md#9-turn-on-the-deploy-workflow)). |
| A person with push access changes the workflow on a tag | The checks do not run. | Give each `production-<environment>` environment a required reviewer. **Gap:** The repository does not enforce this. |
| A person moves the tag to a different commit | The workflow deploys a different build with the same version. | Never move a pushed tag. Tag a new version. |

### Step 2: Fly builds the image

`flyctl deploy` builds the `flyio` `Dockerfile` target, and keeps the image as `registry.fly.io/<app>:<tag>`. The old
version serves during the build. The build downloads the DB-IP city database.

| Problem | Result | Fix |
| --- | --- | --- |
| The build fails | The workflow fails. The old version continues. | Fix it on `main`, and tag a new version. |
| A deploy uses the `staging` target | The target can delete every DB. | A test (`utils/config/production_deploy_test.go`) refuses a workflow or `flyio` target that can. For a manual deploy, always use `--build-target flyio`. |
| The city database download fails | The image builds. Sign-ins show only a country. | None. The next build tries again. |

### Step 3: Stop the old version

A volume attaches to only one machine, so the `rolling` strategy updates the machine in place. `canary` and
`bluegreen` do not work with a volume.

Fly sends `SIGTERM`, and kills the server after `kill_timeout` (300 seconds, the Fly maximum). The server:

1. Stops HTTP requests and closes every Socket.IO connection. Requests in progress get 5 seconds.
2. Stops background jobs (syncs, alarms, backups). Running jobs get up to 1 minute.
3. Backs up and uploads each site DB that changed after its last upload.
4. Sends the last writes of the control DB to its replica, and closes every DB.
5. Deletes its lock in S3, so the next server starts immediately.

**Note:** The sites are down from here until the new version is healthy in
[step 6](#step-6-wait-for-a-healthy-server), usually less than 1 minute.

| Problem | Result | Fix |
| --- | --- | --- |
| S3 is unreachable | The last uploads fail (logged). The DBs on the volume are complete. | None. The next start uploads them. Do not destroy the volume before then. A machine with an empty volume restores only what S3 has: the control DB to about a second, each site to an hour. |
| A job or the uploads take more than 300 seconds | Fly kills the server. The SQLite write-ahead log keeps the DBs complete. S3 does not have the last changes. | None. The next start uploads them, after it waits 60 seconds for the S3 lock. **Gap:** No record of a last backup that did not finish. |
| A phone or app uploads during the stop | The upload fails. | Loop, AAPS, Trio and xDrip+ send it again later. **Gap:** Not documented or tested: which apps send again, how far back Dexcom, Libre and Nightscout syncs fetch. |

### Step 4: Fly starts the new image

1. Fly starts the new image on the same machine, with the same volume.
2. The `flyio` target gives `/data` to the server user, then starts the server
   ([step 5](#step-5-start-the-new-version)).

| Problem | Result | Fix |
| --- | --- | --- |
| A deploy makes a second machine | It has an empty volume, and waits for the S3 lock. | The workflow uses `--ha=false`, and fails if Fly does not have exactly one machine. Destroy the second machine and its volume. |
| The machine has no volume | The start fails with `chown: /data: ...`, and Fly starts it again. | Check `fly volumes list --app <app>` ([troubleshooting](deploy/prod_flyio/README.md#the-machine-starts-again-and-again)). |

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
    starting -- "a step fails" --> exit["Server exits. Admin gets a Call."]
    exit --> again["Fly starts the server again"]
```

- After 5.1 the server listens on port 3000. Until 5.9 it answers each request, also `/health`, with 503,
  `Retry-After: 5` and `{"status":"starting"}`.
- When a step starts, the server logs `Start step`, with the step that is `done`, its time in `ms`, and the `next`
  step. If a start does not finish, the last `Start step` line has its step as `next`.
- A step that fails ends the process with its error. Fly starts it again (`[[restart]]` in `fly.toml`).
- A step that fails after 5.1 pages the admin with a Call: `The server did not start, so its sites are down`, with
  the error. PagerDuty keeps the pages of each restart as one incident.
- The server also exits on purpose, with an error, when S3 works again after a start without S3, or when another
  server takes its S3 lock. Fly starts it again.
- A start that always fails restarts until a person fixes it. The deploy fails
  ([step 6](#step-6-wait-for-a-healthy-server)). Fly does not go back to the previous version.

**Warning:** Do not remove `[[restart]]` `policy = "always"` from `fly.toml`. Without it, the server stays down after
such an exit.

#### 5.1 Read the settings

The settings come from `[env]` in `fly.toml` and the Fly secrets ([docs/config.md](config.md)).

- **Failure:** `cannot create server config`. A value is bad, or a necessary setting is missing (such as `KEY_SETS`,
  `OPERATOR_NAME`, `SUPPORT_EMAIL`). The public `KEY_SETS` of `.env.dev`, and `minioadmin` S3 keys, are bad values.
- **Fix:** Correct the value in `fly.toml` and deploy again, or set the secret
  ([guide, step 4](deploy/prod_flyio/README.md#4-set-the-secrets)). A release that needs a new setting must say so.

#### 5.2 Start S3

If `S3_URL` is set, the server uploads a test object. It tries again after 2, 4, 8 and 16 seconds. A test with no
answer from S3 fails after 20 seconds.

| Condition | What the server does | Fix |
| --- | --- | --- |
| S3 does not work, and the volume has no control DB | It exits after about 30 seconds: `S3_URL is set but S3 is not working`. | For an outage, wait. For wrong keys or a removed bucket, set the `S3_*` secrets again. Fly starts the server again each time it exits. |
| S3 does not work, and the volume has the control DB | It starts without S3, so the sites stay up. It logs `S3 is not working, so the server starts from its DBs here without backups`. | The same. |
| `S3_URL` is not set | S3 is off: no restore, no backups. The control plane shows this. | |

A server that started without S3:

- restores, replicates and backs up nothing;
- shows `S3 is not working` in red in the control plane banner, and pages the admin with an SMS;
- tests S3 every 20 seconds. After 3 good tests in a row, it takes the lock and exits with `S3 works again`. Fly
  starts it again, with S3. The sites are down for that restart only;
- continues to serve without S3 while another server holds the lock.

Then the server takes the lock `<host>/server.lock` in the bucket, so no other server backs up to the same folder.

| Condition | Result |
| --- | --- |
| Another server holds the lock (such as a second machine, or a new app while the old one runs) | The start waits at "Another server holds the S3 lock", and is not healthy. It continues when that server stops, or 60 seconds after that server last wrote the lock. Thus a start after a crash or a kill waits those 60 seconds. Fix: stop the old server. It does its last uploads. |
| S3 does not refuse a conditional write (`If-None-Match`) | There is no lock. The server logs an error and starts. |
| Another server takes the lock of a running server | The running server logs `Another server took this server's S3 lock`, stops its replication and backups, and exits. Fly starts it again. It waits for the lock, and answers 503 `starting` while the other server runs. |

The last condition occurs only when two servers use one bucket. An S3 outage does not cause it.

#### 5.3 Make room and remove leftovers

1. If the volume has less than 100 MB free, the server removes its local backup copies (`data/backup`).
2. If the volume is still short, the server removes the logs DB.
3. The server pages the admin with an SMS. It makes both again later.

- **Failure:** `the DBs' disk has <n> MB free, and the server needs 100 MB to start`. The process exits.
- **Fix:** Make the volume larger. Fly makes it larger automatically at 80% full, to a maximum of 50 GB (`[mounts]`
  in `fly.toml`). Fly starts the server again each time it exits.

Then the server removes what a killed restore, archive or backup left: staging folders next to the DBs, and the
temp file next to the backups. This never stops the start.

#### 5.4 Restore the control DB if missing

The server restores `data/db/controldb.sqlite` from its Litestream replica in S3 only if the file is not there.
`go run cmd/keysets/restore_replica.go <path>` does the same manually, also while the server runs.

| State of `controldb.sqlite` at the start | What the server does |
| --- | --- |
| Missing, with a replica in S3 | Restores it. If the restore fails, the start stops. |
| Missing, with no replica or with S3 off | Makes a new control DB, with no control admin. |
| Missing, but `controldb.sqlite-wal` or `-shm` is there | Moves that file to `controldb.sqlite.replaced-<time>-wal` or `-shm` before the restore, so SQLite does not write it into the restored DB. |
| There, but made while S3 was off or was another bucket or host | Does not replicate it over the replica in S3. See the next table. |

`controldb.sqlite.replica`, next to the file, has the address of the replica that the file belongs to. For a file
that does not belong to the replica in S3:

| Condition | What the server does | Fix |
| --- | --- | --- |
| S3 has no replica | Replicates the file. | None. |
| The file has no control admin (never set up) | Moves it to `controldb.sqlite.replaced-<time>` and restores the replica. | None. |
| The file has a control admin | Starts with S3 off, and logs `The control DB here is set up, and is not the one replicated in S3`. Nothing is replicated or backed up. | To keep the replica: stop the server, move `data/db/controldb.sqlite` away, and start it. To keep the file: delete `<host>/litestream/control` in the bucket, and start the server again. |
| S3 gives an error to that check | Starts with S3 off, and logs `The control DB could not be checked against its replica in S3`. | Fix S3, and start the server again. |

When the server starts with S3 off, the control plane banner shows `S3 is off`, in red, with the cause. The server
pages the admin with an SMS.

**A new control DB in production.** A server that lost its data looks the same as a new server. An example is a
machine with no volume at `DATA_DIR`. Thus a production server (`MODE=production`) with no control admin starts in setup
only with `ALLOW_SETUP=true`. The server does this check after it opens the control DB (5.5), before it replicates
it. A server with a control admin always starts.

- **Failure:** `the control DB in <folder> is new, with no control admin, and ALLOW_SETUP is not true`. The start
  stops.
  - **Fix, for a server that had data:** Mount its volume at `DATA_DIR`. Or set `S3_URL`, `S3_BUCKET` and `HOST_NAME`
    to those of its backups, to restore it. Or
    [restore the volume from a snapshot](deploy/prod_flyio/README.md#restore-the-volume-from-a-snapshot).
  - **Fix, for a new server:** Deploy with `ALLOW_SETUP=true`
    ([guide, step 6](deploy/prod_flyio/README.md#6-deploy-the-first-time)). Set it up. Then
    [remove `ALLOW_SETUP`](deploy/prod_flyio/README.md#10-remove-allow_setup).
- **Failure:** `the control DB in <folder> is new, with no control admin, and <n> site DBs are there`. The start
  stops, also with `ALLOW_SETUP=true`, because a new server has no site DBs.
  - **Fix:** Put back `data/db/controldb.sqlite` from a copy, or set S3 to restore it. To start new, move
    `data/db/site` away first.
- A refused start leaves the new, empty `controldb.sqlite` in `data/db`. The next start refuses it too, or replaces
  it with the replica when S3 has one.

**Warning:** Remove `ALLOW_SETUP` after setup. While it is `true`, a server that loses its data and has no replica in
S3 starts new. A server that is set up logs a warning at each start while `ALLOW_SETUP` is set.

#### 5.5 Open the control, jobs, logs and live DBs

The server opens each DB and runs its new migrations.

| Failure | Result | Fix |
| --- | --- | --- |
| `cannot create control db`, with the DB and migration | The transaction rolls back the migration, so the DB is as before, marked dirty. The next open forces it back a version and runs the migration again ([docs/migrations.md](migrations.md)). The sites are down. | Fix the migration and release again. Or [roll back](deploy/prod_flyio/README.md#roll-back), if the previous version opens the DBs. |
| `data/db/controldb.sqlite` does not open, and the cause is not a migration (for example, a damaged file) | With S3, the server moves it to `controldb.sqlite.unopened-<time>`, restores the control DB from its replica, and pages the admin with an SMS. It does this one time. | To permit it again, delete the `unopened` files. |
| The control DB replication cannot start | The server starts with S3 off, and logs `The control DB's replication could not start`. The banner shows `S3 is off`. The server pages the admin with an SMS. | Read the error, fix its cause (for example an S3 setting), and start the server again. |

#### 5.6 Open every site

The server opens each live and disabled site DB, on all cores, and runs new migrations. Time: about 2 ms for each
site. A site is unavailable if its file is missing, or does not open or migrate. The start continues, and 5.7
restores the site.

- **Failure:** A site is unavailable. Its requests get 503. The server logs its error with the site.
- A migration that fails on every site makes every site unavailable. The server is still healthy, but `/ready` shows
  `degraded`, so the workflow fails ([step 6](#step-6-wait-for-a-healthy-server)).
- **Fix:** Release a fixed migration. The server keeps a site DB that does not open, so the next start opens it.
- **Inspect:** On the control page of the site, use Download DB. It gets the site DB as it is, not migrated. Find
  the cause and try a fix on a copy. Then use Upload DB to put the fixed DB back
  ([5.7](#57-restore-unavailable-sites)).

#### 5.7 Restore unavailable sites

After the start, in the background, the server restores each unavailable site from its latest S3 backup, and opens
it.

- It restores 16 sites at a time. Each is a `site_db_missing` event.
- It first moves aside a site DB that did not open. It puts that DB back if the restored one does not open.
- It tries the sites that are still unavailable again after 1, 2, 4, 8, 16 and 32 minutes. Then it pages the admin.
- **Failure:** The site stays unavailable, with a logged error. The causes: S3 is off, the backup does not have the
  site, the download fails, or the restored DB does not open.
- **Fix:** Use the control page of the site:

  | Condition | Use |
  | --- | --- |
  | The latest backup does not open | Backups in S3: restore an older backup. |
  | You have a fixed DB, such as one from Download DB | Upload DB |
  | The site has no backup, such as a site created immediately before a crash | New Empty DB. The server serves the site again, empty, with its identities. |

- **Gap:** Paging is not set up yet, so the page is only an error in the logs and Sentry. After the last try, the
  server does not try a site again until the next start.

#### 5.8 Make the admin

Development and staging make their admin. A server with no admin prints a setup code and serves only the setup page,
`/health` and `/ready`. [5.4](#54-restore-the-control-db-if-missing) says when production permits this.

#### 5.9 Accept requests

The server answers requests. `/health` answers `ok` when the control DB answers.

- **Failure:** The port is not available. The process exits after 5.1, before it uses S3 or a DB.

#### 5.10 Start the background jobs

Syncs, backups, alarms and other jobs start last. Thus a failed start ran no job, and wrote to no site DB. Only the
restore of unavailable sites (5.7) starts earlier.

### Step 6: Wait for a healthy server

1. `flyctl deploy` waits up to 10 minutes (`wait_timeout`) for the Fly check to pass. The check asks `/health` every
   15 seconds, after 30 seconds of grace.
2. The workflow asks `/health` from outside, with no credentials, as for each check below.
3. The workflow asks [`/ready`](#check-what-a-server-serves). A good deploy has `status` `ok`, the `version` of the
   tag, `background_jobs` `running` and `s3` `ok`.
4. The workflow asks the public page and `https://control.<host>/login`. It checks the certificates of
   `https://deploycheck.<host>` and `https://deploycheck.ns.<host>`.
5. The workflow checks that Fly has exactly one machine, `started`.

**Warning:** Fly does not go back to the previous version. If the new version is not healthy, the sites are down
until a person fixes it.

| Problem | Result | Fix |
| --- | --- | --- |
| The start fails ([step 5](#step-5-start-the-new-version)) | Never healthy. The workflow fails. The machine stays on the new version, Fly starts it again when it exits, and the Fly proxy sends it no requests. The sites are down. | Read `fly logs --app <app>`. Fix the secret or S3, or [roll back](deploy/prod_flyio/README.md#roll-back): `fly deploy --image <the image before>`. **Gap:** No automatic rollback. |
| A start stops without an error and never finishes | Not healthy in 10 minutes. The workflow fails. The sites are down. | Read `fly logs --app <app>`. The last `Start step` line has the step ([step 5](#step-5-start-the-new-version)). |
| A good version starts slowly: big restore, many sites | `flyctl deploy` fails after 10 minutes. The server continues its start. Clients get 503 `starting`. | Wait. When `/health` answers `ok`, ask [`/ready`](#check-what-a-server-serves). If the start always needs more time, increase `wait_timeout` in `fly.toml`. |
| S3 works again, or the server loses the lock, during the wait | The server exits on purpose, and Fly starts it again. | None. |
| The rollback fails, or is not healthy | The sites are down. | See [Roll back](deploy/prod_flyio/README.md#roll-back), steps 3 and 5. |
| Healthy, but `/ready` is not good: setup, a different version, jobs stopped, S3 down, or sites unavailable | The workflow fails. The new version serves. | Read `/ready` and `fly logs --app <app>`. [Fix forward](#after-a-version-serves-fix-forward). |
| Healthy but broken: a page gives an error, syncs fail, a query is wrong | The workflow passes. | [Fix forward](#after-a-version-serves-fix-forward). **Gap:** No check of a sign in, a site or a sync. |

Sources, in the Fly documentation:

- [Deploy strategy](https://fly.io/docs/reference/configuration/#picking-a-deployment-strategy): `rolling` is the
  default with volumes.
- [Health checks](https://fly.io/docs/reference/health-checks/): a check that fails only stops requests to the machine.
- [Roll back a deploy](https://fly.io/docs/blueprints/rollback-guide/): a rollback is a deploy of a previous image.

#### Check what a server serves

`/health` is for the frequent check: it only asks the control DB. After a deploy, ask `/ready` one time, on the main
host:

```sh
curl -fsS https://<host>/ready
```

When the server answers, `/ready` is always 200, with counts only:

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

- `sites_open` of `0` with `status` `ok` is a server with no sites. For a server that had sites, that is a failure.
- While the server starts, `/ready` answers 503 `starting`.
- After a restore from S3, `sites_unavailable` goes to 0 as the server restores the sites
  ([5.7](#57-restore-unavailable-sites)). Ask again for some minutes before you decide that the deploy failed.
- `s3` is what the server last recorded. `/ready` does not send a request to S3.
- The usual limits for each IP apply.

### After a version serves: fix forward

An earlier version cannot open DBs that a newer version migrated. After a new version serves, release a fix and
deploy again.

- Last resort only: [restore the volume from a snapshot](deploy/prod_flyio/README.md#restore-the-volume-from-a-snapshot)
  made before that version. You lose all data written after the snapshot.
- **Gap:** Nothing keeps the data written after that snapshot, to move it into the older DBs.

### The host or the volume fails

[Risks of one machine](deploy/prod_flyio/README.md#risks-of-one-machine) has each failure, its result and its fix.

If the old machine comes back after a restore, two servers use one bucket. The S3 lock stops the second server.
Destroy the old machine and volume.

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
one DB fails, it deletes every DB**, and the server starts empty
([database check](deploy/staging_flyio/README.md#volume-and-database-check)).

Failures and fixes: [staging troubleshooting](deploy/staging_flyio/README.md#troubleshooting).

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
