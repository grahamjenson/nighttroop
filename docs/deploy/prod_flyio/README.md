# Production Nighttroop on Fly.io

The commands to install and operate a production Nighttroop on [Fly.io](https://fly.io). A deploy never deletes its
data.

- Read the [staging guide](../staging_flyio/README.md) first. Production has the
  [differences below](#what-is-different-from-staging).
- [docs/deploy.md](../../deploy.md) has each deploy step, its failures and the fixes.
- During an incident, start at [If a deploy fails](#if-a-deploy-fails) or [Troubleshooting](#troubleshooting).

## Environments

Production is one server for each datacenter, so that a site is near its users. Each server is an environment. An
environment has its own Fly app, host name, volume, S3 bucket, keys, control admin and sites. The environments share
nothing, and a site is on one of them.

| Environment | Fly region | Fly app | Host | Site limit | Config |
| --- | --- | --- | --- | --- | --- |
| `syd01` | `syd` (Sydney) | `nighttroop-syd01` | `syd01.nighttroop.nz` | 1000 | [`syd01.fly.toml`](syd01.fly.toml) |

- The name of an environment is its Fly region and a number, such as `syd01`.
- Its app is `nighttroop-<environment>`, and its host is `<environment>.nighttroop.nz`. A test fails if they are not.
- A site of one Nighttroop server cannot sync from a site of another: the Nightscout connector refuses each URL
  below `nighttroop.nz`.
- To make an environment, do [Install](#install) for it. To make one more, see
  [Add an environment](#add-an-environment).

## Values to choose

Choose each value before you start. This guide uses the name in the first column.

| Name | Value to choose | Where it goes |
| --- | --- | --- |
| `<environment>` | The name of the environment, such as `syd01` | The name of its config, the `PRODUCTION_FLYIO_ENVIRONMENTS` variable |
| `<app>` | The Fly app name: `nighttroop-<environment>` | `app` in the config, each `fly` command |
| `<region>` | The Fly [region](https://fly.io/docs/reference/regions/) of the environment, such as `syd` | `primary_region` in the config, the volume |
| `<host>` | The domain: `<environment>.nighttroop.nz` | `HOST_NAME` and the health check `Host` in the config, DNS |
| Operator | The name of the operator, and the support email address | `OPERATOR_NAME`, `SUPPORT_EMAIL` in the config |
| Site limit | The maximum number of sites that the public can create. `syd01` has `1000`. | `MAX_SITES` in the config |
| `<bucket>` | The S3 store, its bucket and its access key ([step 3](#3-make-the-s3-bucket)) | The `S3_*` secrets |
| Optional | Sentry, PagerDuty and Resend accounts ([step 4](#4-set-the-secrets)) | Secrets |

The secrets that you make:

| Secret | Keep in a password manager | Without it |
| --- | --- | --- |
| `KEY_SETS` | **Yes, before the first deploy.** Fly does not show a secret again. | No S3 backup can be read. No stored connector credential can be read. Every sign in ends. |
| `S3_ACCESS_KEY`, `S3_SECRET_KEY` | Yes | No backups and no restore, until you make a new key at the S3 store |
| The control admin username, password and TOTP secret | Yes. The setup page shows them one time. | No access to the control plane |
| `PRODUCTION_FLY_API_TOKEN` | No. Make a new one. | The workflow cannot deploy |

## What is different from staging

| | Staging | Production |
| --- | --- | --- |
| Deploys | Each push to `main` | Only a version tag on `main` that passed CI |
| Image | The `staging` target: deletes every DB if one cannot be migrated | The `flyio` target: never deletes a DB, and does not have that tool |
| Machine | Fly stops it when idle | Always runs. Syncs, alarms and backups need it. |
| Backups | None | S3, and a daily volume snapshot kept 60 days |
| Control admin | From two secrets | From the setup page, one time |
| Mode | `staging`: banner, virtual connector, request capture | `production`: none of these |

Each environment has a config, `<environment>.fly.toml`. The comments in [`syd01.fly.toml`](syd01.fly.toml) give the
reason for each setting. The workflow is
[`.github/workflows/deploy-production.yml`](../../../.github/workflows/deploy-production.yml).

### Host names

| Host | What it serves | DNS record and certificate |
| --- | --- | --- |
| `<host>` | The public page and `/health` | `<host>` |
| `control.<host>` | The control plane | `*.<host>` |
| `<site>.<host>` | Each site | `*.<host>` |
| `<site>.ns.<host>` | The Nightscout API of each site, for AAPS and T1D Carer | `*.ns.<host>` |

## Requirements

The same as [staging](../staging_flyio/README.md#requirements), and an S3 store ([step 3](#3-make-the-s3-bucket)).

## Install

Run each command from the repository root.

### 1. Create the app

```sh
fly apps create <app>
```

### 2. Create the volume

The volume holds every DB. Fly makes a snapshot of it each day.

```sh
fly volumes create nighttroop_data --app <app> --region <region> --size 10 --snapshot-retention 60
```

- A full site is 40 MB with its local backup, so 1000 full sites are 40 GB. The volume starts at 10 GB.
- The volume becomes larger automatically at 80% full, to a maximum of 50 GB.
- 60 days is the longest time that Fly keeps a snapshot.
- Ignore the Fly warning that one volume is not redundant ([Risks](#risks-of-one-machine)).

### 3. Make the S3 bucket

The server backs up each site to S3, and replicates the control DB to it
([what is backed up](../../deploy.md#data-and-backups)).

1. Choose a store: AWS S3, [Cloudflare R2](https://developers.cloudflare.com/r2/) or
   [Backblaze B2](https://www.backblaze.com/cloud-storage). The store must have:
   - HTTPS, and path-style addresses;
   - encryption with the server's key (SSE-C), for the control DB replica;
   - conditional writes (`If-None-Match`, `If-Match`), for the server lock;
   - bucket versioning and lifecycle rules, to keep replaced backups (30 days for a site, 90 days for the control DB).
2. Make a private bucket that only this server uses.
3. Make an access key that can read and write only that bucket.
4. Record the endpoint URL, bucket, access key ID and secret key.

**Warning:** Do not use Tigris (`fly storage create`) until it is tested on staging. Its S3 page says that it accepts
the SSE-C headers and does not apply them. The control DB replica is then not encrypted with the server's key.

**Note:** The backups contain health data. If the data must stay in one country, choose a store there.

### 4. Set the secrets

1. Make the keys and show them:

   ```sh
   KEY_SETS="$(go run cmd/keysets/create_keysets.go)"; echo "$KEY_SETS"
   ```

2. Save the `KEY_SETS` value in your password manager.
3. Set the necessary secrets:

   ```sh
   fly secrets set --app <app> --stage KEY_SETS="$KEY_SETS" \
     S3_URL="https://<endpoint>" S3_BUCKET="<bucket>" S3_ACCESS_KEY="<id>" S3_SECRET_KEY="<secret>"
   ```

4. Optional: set these secrets in the same way. [Config](../../config.md) gives the meaning of each.

   | Secret | Without it |
   | --- | --- |
   | `PAGERDUTY_ROUTING_KEY` | A page is only an error in the logs. No person is told that the server or S3 is down. |
   | `SENTRY_DSN` | Errors are only in the control plane |
   | `RESEND_API_KEY`, `RESEND_FROM` | The server sends no email. A site cannot verify an email address. |

**Warning:** Never replace `KEY_SETS` with new keys after the first deploy. New keys cannot read the backups and the
stored credentials. To move to new keys, [roll `KEY_SETS`](../roll_keys.md).

### 5. Check the config

1. Open the config of the environment, `<environment>.fly.toml`. [`syd01.fly.toml`](syd01.fly.toml) is complete.
2. Make sure that `app` is `<app>`, `primary_region` is `<region>`, and `HOST_NAME` and the check `Host` are `<host>`.
3. Change `MAX_SITES` if necessary.
4. If you changed the config, merge the change to `main`. Wait for CI to pass.

### 6. Deploy the first time

1. Check out the `main` commit that passed CI, and push a version tag on it:

   ```sh
   git checkout main && git pull && git tag v1.0.0 && git push origin v1.0.0
   ```

2. Deploy:

   ```sh
   fly deploy . --app <app> --config docs/deploy/prod_flyio/<environment>.fly.toml --dockerfile Dockerfile \
     --build-target flyio --ha=false --strategy rolling --image-label v1.0.0 --build-arg VERSION=v1.0.0 \
     --env DEPLOYMENT=<app> --env ALLOW_SETUP=true
   ```

   `ALLOW_SETUP=true` is for this deploy only. Without it, a production server with no control admin does not start
   ([config](../../config.md)).

3. Make sure that `fly status --app <app>` shows one machine, `started`, with a check that passes.
4. Make sure that `fly volumes list --app <app>` shows one volume, attached to that machine.

**Warning:** Always use `--build-target flyio` and `--ha=false`. The `staging` target deletes DBs. A second machine
has its own, empty DBs.

### 7. Connect your domain

Do [staging step 4](../staging_flyio/README.md#4-connect-your-domain) with `<app>` and these names:

| Staging name | Production name |
| --- | --- |
| `staging.nighttroop.nz` | `<host>` |
| `*.staging.nighttroop.nz` | `*.<host>` |
| `*.ns.staging.nighttroop.nz` | `*.ns.<host>` |

Make sure that `curl https://<host>/health` prints `{"status":"ok"}`.

### 8. Make the control admin

A server with no control admin serves only the setup page.

1. Run `fly logs --app <app>` and find `SET UP NIGHTTROOP`, with the setup code.
2. If the logs no longer show it, run `fly machine restart --app <app>`. The server prints a new code.
3. Open `https://control.<host>/setup` and enter the code.
4. Save the username, password and TOTP secret in your password manager. The page shows them one time.
5. Add the TOTP secret to your authenticator app, and enter a code to finish.
6. Make sure that `curl https://<host>/ready` prints `"status":"ok"` and `"version":"v1.0.0"`
   ([the fields of `/ready`](../../deploy.md#check-what-a-server-serves)).

**Warning:** [Remove `ALLOW_SETUP`](#10-remove-allow_setup) after step 9. While the server has `ALLOW_SETUP=true`, a
server that loses its volume starts new and empty.

### 9. Turn on the deploy workflow

1. Make a deploy token for this app only:

   ```sh
   fly tokens create deploy --app <app>
   ```

2. In the repository **Settings → Environments**, make the environment `production-<environment>`, such as
   `production-syd01`.
3. Add the environment secret **`PRODUCTION_FLY_API_TOKEN`**: the full token, with its `FlyV1 ` prefix.
4. In **Deployment branches and tags** of the environment, permit only the branch `main` and the tags `v*`.
5. Optional: add yourself as a required reviewer. Each deploy then waits for your approval.
6. In **Settings → Secrets and variables → Actions**, add `<environment>` to the variable
   **`PRODUCTION_FLYIO_ENVIRONMENTS`**. It is a JSON list, such as `["syd01"]`.

**Warning:** Do not put the production token in `FLY_API_TOKEN`, and do not use an organisation token. The staging
workflow reads `FLY_API_TOKEN`.

### 10. Remove `ALLOW_SETUP`

1. Push the next version tag, or run the **Deploy production** workflow for `v1.0.0`. The workflow does not set
   `ALLOW_SETUP`, so the new machine does not have it.
2. Make sure that the deploy passes.
3. Make sure that `fly logs --app <app>` does not show `ALLOW_SETUP is true and the server is set up` after the start.

## Check that it works

- [ ] The control plane shows no red `S3 is off` or `S3 is not working` banner.
- [ ] `fly logs --app <app>` does not show `S3 versioning is not set up`. If it does, the store keeps only the newest
      backup.
- [ ] `fly logs --app <app>` does not show `there is no lock`. If it does, the store has no conditional writes.
- [ ] Create a site at `https://<host>`. Its page opens at `https://<site>.<host>`.
- [ ] Add a device for AAPS. AAPS uploads to `https://<site>.ns.<host>`, and the site shows the data.
- [ ] A follower phone with T1D Carer shows the same data.
- [ ] After about 3 minutes, the control page of the site shows a backup in S3.
- [ ] The bucket has `<host>/litestream/control`, and the backup of the site below `<host>/`.
- [ ] `fly volumes snapshots list <volume id>` shows a snapshot after one day.

## Operate

### Deploy a new version

1. Merge the changes to `main`. Wait for CI to pass on `main`.
2. If the release adds a migration, [make a snapshot](#make-a-backup-manually) and wait until it is `created`.
3. Push a version tag on that commit: `git tag v1.2.3 && git push origin v1.2.3`.
4. Monitor the **Deploy production** run on the **Actions** tab.
5. Do [Check that it works](#check-that-it-works). The workflow cannot check a sign in, a site page, an upload or
   the backups.

- To deploy a tag again, run **Deploy production** from `main` (**Run workflow**) with the tag name.
- The sites are down from the stop of the old version until the new version is healthy, usually less than 1 minute.
  AAPS sends its uploads again later.
- What the workflow checks: [before the deploy](../../deploy.md#step-1-the-workflow-checks-the-tag) and
  [after it](../../deploy.md#step-6-wait-for-a-healthy-server).

### If a deploy fails

```mermaid
flowchart TD
    failed["The workflow failed"] --> started{"Did its Deploy step start?"}
    started -- No --> prev["Old version serves. Fix, tag again."]
    started -- Yes --> health{"Does /health answer ok?"}
    health -- Yes --> ready["New version serves. Fix forward."]
    health -- No --> logs["Sites are down. Read fly logs."]
    logs --> err{"Does each start show an error?"}
    err -- No --> wait["Start in progress. Wait."]
    err -- Yes --> cause{"What is the cause?"}
    cause -- "A secret or S3" --> fix["Fix it. Fly starts the server again."]
    cause -- "The release" --> back["Roll back"]
    back --> opens{"Is the old version healthy?"}
    opens -- Yes --> check["Do Check that it works"]
    opens -- No --> snap["Restore the snapshot, or release a fix"]
```

Fly does not go back to the previous version. If the new version is not healthy, the sites are down until a person
fixes it.

1. If a check or the build failed before the **Deploy** step, fix the cause and tag a new version. Nothing changed.
2. Run `curl https://<host>/health`.
3. If it prints `{"status":"ok"}`, read `curl https://<host>/ready` and
   [fix forward](../../deploy.md#after-a-version-serves-fix-forward).
4. If it does not, run `fly logs --app <app>` to find the cause
   ([start failures](../../deploy.md#step-5-start-the-new-version)).
5. If the logs show a start in progress with no error, wait. The last `Start step` line has the step it is at.
6. If the cause is a secret or S3, fix it. Fly starts the server again.
7. If the cause is the release, [roll back](#roll-back).

### Roll back

Roll back only a version that was never healthy. A version that served can have migrated the DBs, and an older
version cannot open those: [fix forward](../../deploy.md#after-a-version-serves-fix-forward).

1. Find the image of the previous release. The workflow summary also shows it.

   ```sh
   fly releases --app <app> --image
   ```

2. Deploy that image. Each release image is also `registry.fly.io/<app>:<tag>`.

   ```sh
   fly deploy --app <app> --config docs/deploy/prod_flyio/<environment>.fly.toml --image registry.fly.io/<app>:v1.2.2 \
     --ha=false --strategy rolling --env DEPLOYMENT=<app>
   ```

3. If Fly no longer has the image, run **Deploy production** with the older tag. It builds the image again.
4. Do [Check that it works](#check-that-it-works).
5. If the older version does not open a DB that the failed version started to migrate, release a fix. Or
   [restore the snapshot](#restore-the-volume-from-a-snapshot) from before the deploy.

### Make a backup manually

The server uploads each changed site to S3 each hour and when it stops. A snapshot is a second copy, of all of
`/data`.

1. Run `fly volumes list --app <app>` and copy the volume ID.
2. Run `fly volumes snapshots create <volume id>`.
3. Run `fly volumes snapshots list <volume id>` until the snapshot is `created`.

To get a copy of one site, use **Download** on the site, or **Download DB** on its control page.

### Restore one site

On the control page of the site, restore a backup from **Backups in S3**
([unavailable sites](../../deploy.md#57-restore-unavailable-sites)).

To read a backup without the server, download its `.tar.enc` object from the bucket. Give the tool the key of the
object in the bucket:

```sh
KEY_SETS="<value>" go run cmd/keysets/decrypt_tar_lz4_enc.go "<object key>" < <site>.tar.enc
```

To read the control DB replica without the server, set `MODE=production`, `HOST_NAME`, `HOST_PROTOCOL`,
`OPERATOR_NAME`, `SUPPORT_EMAIL`, `KEY_SETS` and the `S3_*` values in the environment. Then:

```sh
go run cmd/keysets/restore_replica.go controldb.sqlite
```

### Restore the server from S3

Use this when the volume or its host is lost. It loses the least data: the control DB to about a second before the
loss, each site to its last upload (1 hour at most).

1. Run `fly machine list --app <app>`, then `fly machine destroy <machine id> --force`.
2. Run `fly volumes list --app <app>`. Record the old volume ID: its snapshots stay for their 60 days.
3. If the old volume is still there, run `fly volumes destroy <volume id>`.
4. Create an empty volume ([step 2](#2-create-the-volume)).
5. Deploy the image that ran ([Roll back](#roll-back), step 2).
6. Wait. The server restores the control DB, then each site in the background. A site answers 503 until it is
   restored. The jobs, logs and live DBs start empty. A restored site uploads again in about 3 minutes.
7. Do [Check that it works](#check-that-it-works). The control plane shows each site that is not restored as
   **Unavailable**.

**Warning:** If the server starts in setup, stop. Do not make a new admin. S3 is off or has no replica
([missing control DB](../../deploy.md#54-restore-the-control-db-if-missing)).

### Restore the volume from a snapshot

Use this only when S3 cannot be used, or to go back to before a deploy. It loses all data after the snapshot (1 day
at most for a daily snapshot).

1. Do steps 1 to 3 of [Restore the server from S3](#restore-the-server-from-s3).
2. Run `fly volumes snapshots list <old volume id>` and copy the snapshot ID.
3. Create the volume from it:

   ```sh
   fly volumes create nighttroop_data --app <app> --region <region> --size 10 --snapshot-retention 60 \
     --snapshot-id <snapshot id>
   ```

4. Deploy a version that can open those DBs ([Roll back](#roll-back), step 2).

**Note:** The server then replicates the older control DB and uploads the older sites to S3. Bucket versioning keeps
the newer backups for 30 days (sites) or 90 days (control DB).

### Other tasks

- **See what runs:** `fly releases --app <app> --image`.
- **More memory or CPU:** change `[[vm]]` in the config, and deploy. The control plane usage page shows the use.
- **Stop deploys:** delete the `PRODUCTION_FLYIO_ENVIRONMENTS` variable. To stop the deploys of one environment,
  remove it from the list.

### Add an environment

Each environment is a new server in another datacenter, with no site of the others.

1. Choose its name: the Fly region and a number, such as `lhr01`.
2. Copy [`syd01.fly.toml`](syd01.fly.toml) to `<environment>.fly.toml`.
3. In the copy, change `app`, `primary_region`, `HOST_NAME`, the check `Host` and `MAX_SITES`.
4. Add the environment to the table in [Environments](#environments).
5. Merge the change to `main`. Wait for CI to pass.
6. Do [Install](#install) for the environment, with its own values.

**Warning:** Give each environment its own S3 bucket and its own `KEY_SETS`. Two servers on one bucket take the S3
lock from each other, and each replaces the backups of the other.

The workflow deploys a tag to one environment after another, in the order of the variable. If a deploy fails, the
workflow does not deploy the tag to the environments after it.

## Risks of one machine

Each machine has its own DBs, so each environment is one machine with one volume, on one host.

| Risk | Result | What protects the data |
| --- | --- | --- |
| The host fails | The sites are down until the host is back (an hour, a day, or longer), or until you [restore from S3](#restore-the-server-from-s3) | S3: the control DB to about a second, each site to its last hourly upload. Data that an app sends again is not lost. |
| The volume is lost | The same | The same. Also the daily snapshot, kept 60 days. |
| S3 is down when the host fails | Only the daily snapshot stays. [Restore it](#restore-the-volume-from-a-snapshot). Lost: 1 day at most. | Set `PAGERDUTY_ROUTING_KEY`: the server pages when S3 does not work. |
| Fly kills the server before its last upload (after 300 seconds) | The volume has all data. S3 does not have the last hour until the next start. | The server uploads at the next start |
| Fly is down, or the account is closed | The sites are down | S3 at another company. When Fly is back, or in a new Fly account, [restore from S3](#restore-the-server-from-s3). |

**Gap:** The time of a restore from S3 on Fly is not measured. Do one on a second app before you need it.

## Troubleshooting

Staging's [troubleshooting](../staging_flyio/README.md#troubleshooting) also applies: the health check, the
certificates, two machines, and one IP for all visitors.

### The machine starts again and again

`fly logs --app <app>` shows the error of each start.

| Error | Cause and fix |
| --- | --- |
| `cannot create server config` | A secret is missing or wrong, or the config has a bad value. |
| `S3_URL is set but S3 is not working` | The volume has no control DB, and S3 does not answer. Fix the `S3_*` secrets. |
| `chown: /data: ...` | The machine has no volume. Check `fly volumes list --app <app>`. |

For other errors, see [step 5](../../deploy.md#step-5-start-the-new-version).

### The server waits at "Another server holds the S3 lock"

A second server uses the same bucket and host, or the last server was killed. A start waits 60 seconds for the lock
of a killed server. If it waits longer, find the other server (`fly machine list --app <app>`) and stop it.

### The Deploy production workflow does not run

- The `PRODUCTION_FLYIO_ENVIRONMENTS` variable is not set, or a manual run was not from `main`.
- A run that waits for approval has a required reviewer ([step 9](#9-turn-on-the-deploy-workflow)).
- A run that fails with `unauthorized` needs a new `PRODUCTION_FLY_API_TOKEN`.
