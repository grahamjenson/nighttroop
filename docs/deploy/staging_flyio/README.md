# Staging Nighttroop on Fly.io

A staging Nighttroop on [Fly.io](https://fly.io) for alpha tests. It is open to everyone, so testers can try the
newest code.

## Overview

- Each push to `main` deploys it ([step 5](#5-deploy-every-commit-on-main)).
- It has no backups. A changed migration deletes its data ([database check](#volume-and-database-check)).
- `staging` mode puts a large banner on every page.
- Its control admin comes from two secrets, so deploys and wipes do not change the credentials.

| File | What it is |
| --- | --- |
| [`fly.toml`](fly.toml) | The Fly.io config for the staging server |
| [`.github/workflows/deploy-staging.yml`](../../../.github/workflows/deploy-staging.yml) | The workflow that deploys each push to `main` |

## How it works

### Host names

Staging uses `staging.nighttroop.nz`, a subdomain of your own domain:

| Host | What it serves |
| --- | --- |
| `staging.nighttroop.nz` | The public page, where testers create sites |
| `control.staging.nighttroop.nz` | The control plane, for you |
| `<site>.staging.nighttroop.nz` | Each site |
| `<site>.ns.staging.nighttroop.nz` | The Nightscout API of each site, for apps such as AAPS and Loop |

### Machine

- **One machine**, because each machine has its own DBs.
- **Image:** from the repository `Dockerfile`.
- **Size:** one shared CPU, 256 MB of memory, 512 MB of swap.
- **Memory (measured with 500 sites):** about 50 MB idle, and 1.5 MB for each site used in the last 30 seconds. Thus
  the machine swaps above about 130 sites in use at one time.
- **Auto stop:** Fly stops the machine after some idle minutes, and starts it on the next request.
  - The data stays on the volume.
  - That request waits about 2 seconds for 500 sites, and the time of the Fly machine boot.
  - While the machine is stopped, nothing runs: Dexcom, Libre and Nightscout syncs, the virtual connector, the
    delete of inactive sites, resource checks. They run again when it starts.
  - A phone that uploads every few minutes, or an open page, keeps the machine on.

### Network and visitor IP

- The Fly proxy ends HTTPS and forwards to port 3000.
- Fly sets `FLY_APP_NAME`, so Nighttroop reads the visitor IP from the `Fly-Client-IP` header.
- Nighttroop reads that header only from `TRUSTED_PROXIES`, which [`fly.toml`](fly.toml) sets to `172.16.0.0/16`.
  Another source, such as a machine on your private network, could set any IP to get past the rate limits.
- Fly does not document the address of its proxy. It was seen at `172.16.x.x`. Other machines on the private network
  have `fdaa:` addresses. To check, see [The visitors all share one IP](#the-visitors-all-share-one-ip).

### Volume and database check

```mermaid
flowchart TD
    boot["The machine starts as root"] --> chown["Give /data to the server user"]
    chown --> check{"try_migrate_or_delete: does each DB open and match?"}
    check -- Yes --> keep["Start the server with its data"]
    check -- No --> wipe["Delete /data/db and /data/backup"]
    wipe --> empty["Start the server empty"]
```

- **Volume:** `/data` holds the DBs, on the `nighttroop_staging_data` volume. The first deploy makes it.
- **Start:** the `staging` `Dockerfile` target starts as root, because Fly mounts the volume owned by root.
- **Check:**
  `try_migrate_or_delete` ([`cmd/try_migrate_or_delete`](../../../cmd/try_migrate_or_delete/try_migrate_or_delete.go))
  opens each DB as the server does. It migrates the DB and compares its schema with a new DB. It prepares the queries
  of only the first site DB, because all sites have one schema.
- **Wipe:** the cause is a migration that was edited, not added. A change to only a `CHECK` is sufficient. The logs
  say `deleting every database, as one cannot be migrated`, with the DB and the cause.
- **Downtime:** each deploy stops the server for about a minute. A volume attaches to only one machine, so Fly stops
  the old machine before the new one starts. Pages and apps get errors until the health check passes.

### No S3 and limits

- `S3_URL` is not set, so S3 is off:
  - The server restores and backs up nothing.
  - The control plane warns that S3 is not connected. This is correct.
  - Sites cannot be deleted, because a delete first archives to S3. A wipe removes them.
- [`fly.toml`](fly.toml) limits the server to 500 sites.
- The server deletes a site that is never used after a day.
- The usual rate limits apply.

## Requirements

- **A Fly.io account** with a payment method. One small auto-stop machine and its 1 GB volume cost a few dollars a
  month at most.
- **[`flyctl`](https://fly.io/docs/flyctl/install/)**, signed in (`fly auth login`).
- **A domain whose DNS you can change**, for `staging.nighttroop.nz` and its wildcards. A `fly.dev` name does not work:
  Nighttroop needs wildcard subdomains.
- **Go**, to make the keys (or any computer with this repository).
- **Admin access to this GitHub repository**, to add a variable and a secret.

## Install

Run each command from the repository root.

### 1. Create the app

Choose an app name (Fly app names are global). Create the app without a deploy:

```sh
fly apps create nighttroop-staging
```

### 2. Configure the app

1. Edit [`fly.toml`](fly.toml), then commit it to `main`:

   | Setting | Value | Reason |
   | --- | --- | --- |
   | `HOST_NAME` and the health check `Host` | Your staging domain | They must be the same. The server answers only its own host name. |
   | `OPERATOR_NAME`, `SUPPORT_EMAIL` | The name of the operator, and an address for testers | Necessary. The terms and privacy policy show them. |
   | `primary_region` | The [region](https://fly.io/docs/reference/regions/) nearest your testers | |

2. Set the keys as a secret. `KEY_SETS` is necessary. Staging keeps nothing, so you can make new keys at any time.

   ```sh
   fly secrets set --app nighttroop-staging --stage KEY_SETS="$(go run cmd/keysets/create_keysets.go)"
   ```

3. Make, print and set the control admin password and TOTP secret. Both are necessary.

   ```sh
   PASSWORD="$(openssl rand -base64 24)"
   TOTP_SECRET="$(python3 -c 'import base64,os; print(base64.b32encode(os.urandom(20)).decode())')"
   echo "Control admin password: $PASSWORD"; echo "TOTP secret: $TOTP_SECRET"
   fly secrets set --app nighttroop-staging --stage \
     STAGING_ADMIN_PASSWORD="$PASSWORD" STAGING_ADMIN_TOTP_SECRET="$TOTP_SECRET"
   ```

   - The password has 16 characters minimum.
   - The TOTP secret has 16 base32 characters minimum (`A`–`Z`, `2`–`7`).

4. Save both in your password manager. They do not change.
5. Add the TOTP secret to your authenticator app.
6. Optional: add [config](../../config.md) settings. Put settings that are not secret in `[env]` of `fly.toml`. Set
   secrets (such as `SENTRY_DSN`, to see the errors of the testers) with `fly secrets set --stage`.

**Warning:** Never put the password or TOTP secret in `fly.toml`. The server is open to everyone, and these are the
credentials of its control plane.

### 3. Deploy the first time

```sh
fly deploy . --app nighttroop-staging --config docs/deploy/staging_flyio/fly.toml --dockerfile Dockerfile \
  --build-target staging --ha=false --env DEPLOYMENT=nighttroop-staging
```

| Option | What it does |
| --- | --- |
| `.` | The repository root is the build context. The `--config` and `--dockerfile` paths are relative to it. |
| `--build-target staging` | The staging image, which checks the DBs before the server starts |
| `--ha=false` | One machine. Fly makes two by default, each with its own DBs. |
| `--env DEPLOYMENT=nighttroop-staging` | The Sentry environment gets the name of the app. The workflow does the same. |

Check:

- [ ] `fly status --app nighttroop-staging` shows one machine, `started`, with a check that passes.
- [ ] `fly logs --app nighttroop-staging` shows that the server listens, in `Staging` mode.

### 4. Connect your domain

1. Give the app IP addresses:

   ```sh
   fly ips allocate-v4 --shared --app nighttroop-staging
   fly ips allocate-v6 --app nighttroop-staging
   fly ips list --app nighttroop-staging
   ```

2. At your DNS provider, add `A` (IPv4) and `AAAA` (IPv6) records to those addresses for `staging.nighttroop.nz`,
   `*.staging.nighttroop.nz` and `*.ns.staging.nighttroop.nz`.
3. Ask Fly for certificates. Put the wildcards in quotes, so the shell keeps the `*`:

   ```sh
   fly certs add staging.nighttroop.nz --app nighttroop-staging
   fly certs add "*.staging.nighttroop.nz" --app nighttroop-staging
   fly certs add "*.ns.staging.nighttroop.nz" --app nighttroop-staging
   ```

   A wildcard is for one level only, so `*.ns.staging.nighttroop.nz` needs its own certificate.

4. Show that you control the DNS of the wildcards (Let's Encrypt needs this):
   1. Run `fly certs show "*.staging.nighttroop.nz"`, and the same for `*.ns.staging.nighttroop.nz`. Each shows a
      `CNAME` for `_acme-challenge.staging.nighttroop.nz` or `_acme-challenge.ns.staging.nighttroop.nz`.
   2. Add those records exactly.
   3. Remove old `TXT` records at those `_acme-challenge` names.
   4. If your DNS provider proxies records (such as Cloudflare), do not proxy these.
5. Run `fly certs list --app nighttroop-staging` until each says `Ready`, usually after a few minutes.

Check:

- [ ] `curl https://staging.nighttroop.nz/health` prints `{"status":"ok"}`.
- [ ] <https://staging.nighttroop.nz> shows the public page with the **THIS IS A TEST SITE** banner.

### 5. Deploy every commit on main

The **Deploy staging** workflow ([`.github/workflows/deploy-staging.yml`](../../../.github/workflows/deploy-staging.yml))
runs on each push to `main`.

- **No wait for CI:** each commit passed CI on its pull request. CI still runs on `main`.
- **Build failure:** the deploy fails. Testers keep the last version that built.
- **Pushes during a deploy:** the deploy finishes. New pushes wait as one run, for the newest push.

To turn it on:

1. Make a deploy token:

   ```sh
   fly tokens create deploy --app nighttroop-staging
   ```

2. In the repository **Settings → Secrets and variables → Actions**, add:
   - the secret **`FLY_API_TOKEN`**: the full token, with its `FlyV1 ` prefix;
   - the variable **`STAGING_FLYIO_APP`**: the app name (such as `nighttroop-staging`).
3. Optional: to deploy the head of `main` immediately, run **Deploy staging** on the **Actions** tab (**Run workflow**).

To stop:

| To stop | Do this |
| --- | --- |
| Deploys | Delete the `STAGING_FLYIO_APP` variable. |
| The server | `fly scale count 0 --app nighttroop-staging` |
| The app | `fly apps destroy nighttroop-staging` |

### 6. Sign in to the control plane

1. Open <https://control.staging.nighttroop.nz>.
2. Sign in as `admin`, with `STAGING_ADMIN_PASSWORD` and a code from the authenticator app that has
   `STAGING_ADMIN_TOTP_SECRET`.

A server with no admin makes it at the start, so deploys and wipes keep it. New secrets do not change an admin that
exists: [wipe manually](#wipe-manually) to apply them.

## Operate

### Tell testers what to expect

- A new version that changes the DB migrations deletes all data.
- After a wipe, the Nightscout URLs and Nightscout tokens in phones stop. Testers create a new site and set up their
  apps again.

### Test with realistic data

Testers can turn on the virtual connector (site Connectors page). It replaces a real Dexcom, Libre or Nightscout sync.

### See what runs

`fly releases --app nighttroop-staging` lists deploys, newest first. Each workflow run on the **Actions** tab shows its
commit.

### Wipe manually

Remove the DBs, then restart. The server starts empty.

```sh
fly ssh console --app nighttroop-staging -C "rm -rf /data/db /data/backup"
fly machine restart --app nighttroop-staging
```

### Fix low performance

- Memory and CPU: see the control plane usage page.
- More memory: `fly scale memory 512 --app nighttroop-staging`.
- Always on: set `auto_stop_machines = "off"` and `min_machines_running = 1` in `fly.toml`.

## Troubleshooting

### The deploy hangs, then fails its health check

- `HOST_NAME` and the check `Host` in `fly.toml` must be the same, or the server refuses every check.
- `fly logs` shows why the server stopped. The usual cause: `KEY_SETS` is missing or cut short. Set it
  ([step 2](#2-configure-the-app)).
- Fix it on `main`, or set the secret. The next deploy fixes staging. Fly does not go back to the old version.

### A certificate stays `Awaiting configuration`

`fly certs show <host>` shows the missing record. For a wildcard, it is almost always the `_acme-challenge` `CNAME`.
Make sure that it is exact, is not proxied, and has no `TXT` record next to it.

### Testers' data is gone

A changed migration [deleted the DBs](#volume-and-database-check).

| Command | Shows |
| --- | --- |
| `fly logs` | `deleting every database, as one cannot be migrated`, with the DB and the cause |
| `fly releases` | The deploy that did it |
| `fly volumes list` | If the volume is still there. A machine without it starts empty each time. |

### There are two machines, and pages show different data

Each machine has its own DBs. Run `fly scale count 1 --app nighttroop-staging`. Deploy with `--ha=false`, as the
workflow does.

### The visitors all share one IP

Symptom: rate limits occur too frequently, or each request has the same IP. Cause: the Fly proxy connects from
outside `TRUSTED_PROXIES`, so Nighttroop ignores its `Fly-Client-IP`.

1. On the control plane logs page, find a `Captured` log of your request (`CAPTURE_REQUESTS` is on).
2. If its `remote_ip` is a Fly address, not yours, add it to `TRUSTED_PROXIES` in `fly.toml` and deploy.

**Warning:** Never add `fdaa::/16` or `0.0.0.0/0`. Other machines on your private network connect from there, and can
then claim any IP.

### The Deploy staging workflow is skipped

- It runs on each push to `main`, only when the `STAGING_FLYIO_APP` variable is set.
- A run that fails with `unauthorized` needs a new `FLY_API_TOKEN` ([step 5](#5-deploy-every-commit-on-main)).
  Staging keeps the old version.
