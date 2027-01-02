# Requirements

This file lists every feature of Nighttroop. A tester can use each item to check that the feature works.

| Part | What it is | Address |
| ---- | ---------- | ------- |
| **[Control](#control)** | The admin site of the server, for the server operator | `control.<host>` |
| **[Site](#site)** | The site of each person, and its Nightscout API | `<site>.<host>`, `<site>.ns.<host>` |
| **[Identity](#identity)** | The users of a site: how they sign in and what each can do | |

Keep this file up to date. A PR that adds, changes or removes a feature must change this file (see `AGENTS.md`).

## One server

Nighttroop runs as one server: one process on one machine for each environment. Make each change for one server.

- Do not run two or more servers of one environment at a time. Do not add features that need more than one server.
- The server keeps its data and its work in its own process and on its own disk:
  - The DBs are SQLite files in `DATA_DIR`. No other server reads or writes them.
  - The event bus of live updates (`data/events`) is in memory.
  - The rate limits are in memory. A restart starts them again.
  - The background jobs and the workflows run in the server. There is no queue service and no leader.
- Do not add a shared cache, a message bus, a DB server, or a lock between servers to a change.
- The S3 lock (`<host>/server.lock`) stops a second server from restoring, backing up or replicating while the
  first server runs, as in a deploy. It does not let two servers run together. See "Backups and limits".
- To serve more people, add an environment, with its own server, host and sites. See "Production deploy (Fly.io)".

## Control

### Server setup

#### Start checks

- The server does not start, and says what to set, when `MODE` is not set, unknown, or `test` outside `go test`.
- `development`: all passwords `password`, all TOTP codes `123123`. Does not start over `https`.
- Not test mode: does not start if `KEY_SETS` is empty, does not have four key sets, or has one that cannot be read.
  Prints `cannot create server config` with why, and does not panic.
- Production or staging: does not start if `KEY_SETS` or a `KEY_SET_<NAME>` holds a public key from `.env.dev` or
  `.env.test`. Says to make new keys with `cmd/keysets/create_keysets.go`.
- Generations of keys (`docs/deploy/roll_keys.md`):
  - `KEY_SETS` is the first generation, in its four key set format. A server must have it.
  - Each `KEY_SET_<NAME>` variable, in the environment or the `.env` file, adds a generation. A set secret is never
    edited.
  - `KEY_SETS` and each `KEY_SET_<NAME>` are kept forever. No doc or page tells the admin to remove one.
  - A `KEY_SET_<NAME>` has one key for each of the jobs `encryption`, `file`, `jwt` and `replica`. It has no `index`
    key.
  - `cmd/keysets/create_keysets.go` prints a new `KEY_SETS`. With a name, it prints the line `KEY_SET_<NAME>=<value>`
    of a new generation, and what to do with it.
  - The server decrypts secrets and backups, and verifies sign-ins, with each generation.
  - The primary generation encrypts and signs. It is the one that `server_settings.key_sets_json` in the control DB
    records. If it records none, it is `KEY_SETS`. Thus an added generation changes nothing, whatever its name.
  - A control admin changes the recorded primary on the Keys page (Control pages, Keys).
  - The index key makes the host MACs. It is always the MAC key of `KEY_SETS`.
  - The replica generation makes the SSE-C key of the control DB replica. It is the recorded one, or `KEY_SETS`.
    A start makes it the primary (Control DB replica).
  - With `KEY_SETS` only, each MAC, the replica key, and what the server decrypts are the same as before generations.
  - The server does not start, and names the variable, if:
    - a `KEY_SET_<NAME>` is set and `KEY_SETS` is not;
    - a name is not 1 to 32 of `A-Z`, `0-9` and `_`, or is `KEY_SETS`;
    - a value is empty, is cut short, or has a version that the release does not know;
    - a value has an unknown job, no key for a job, more than one key for a job, or a key of the wrong type;
    - two generations have a key with the same Tink key ID for one job;
    - there are more than 16 `KEY_SET_<NAME>` variables;
    - the control DB records a primary or replica generation that is not set.
  - No such error contains a key.
  - A start does not encrypt a stored secret again. A restart after a promote moves no stored secret. A control
    admin moves the stored secrets on the Keys page (Control pages, Keys).
  - Each start counts the stored secrets of each generation, by the first 6 characters of each ciphertext, and logs
    the counts.
  - With an old and a new primary generation: sign in, TOTP, connectors and pushes work.
  - If a generation is lost by mistake:
    - sign in, TOTP, connectors and pushes work for what a different generation encrypted;
    - a sign-in that it signed does not work. The person signs in again;
    - a backup, an archive and a control DB replica that it encrypted are not read until it is set again;
    - a Nightscout token works, as a token and as its SHA1.
  - If a stored secret has the key of no generation, the start pages the admin with an SMS and names each secret
    (column, site, row, connector). The secret is not changed. When its generation is set again, it works.
- If the workflow DB or the logs DB does not open, the server removes it, makes an empty one, logs an error, and starts.
  - The workflow DB also has the runs of the cron jobs and the daily stats of the jobs and the workflows.
- If the DBs' disk has less than 100 MB free at start, the server makes room from what it makes again:
  - It removes its local copies of the backups. If the disk is still short, it removes the logs DB.
  - It pages the admin with an SMS, with the space free before and after.
  - It never removes the control DB, a site's DB or the workflow DB.
  - It keeps the backup of a site with no DB on the server: that backup is the archive of an archived site.
  - If there is no backup folder, the server still removes the logs DB when the disk is short.
  - If the disk still has less than 100 MB free, the server does not start, and says how much is free.
- The server does not start, and names the setting, if one of these is under 1: `DELETE_AFTER_INACTIVITY_MINS`,
  `SITE_BACKUP_INTERVAL_IN_SECONDS`, `SITE_BACKUP_RETENTION_DAYS`, `CONTROL_BACKUP_RETENTION_DAYS`.
- The server listens when it has read its settings. If the port is in use, it does not start, and uses no S3 or DB.
- Until every DB is open, each request, `/health` too, gets 503 with `Retry-After: 5` and `{"status":"starting"}`. A button or form on a page (an htmx request) gets an error toast instead: "The server is starting. Try again in a few seconds."

- The server logs `Start step` as each step of a start begins: the step done, its time in ms, and the next step.
- The background jobs start last, after the server answers requests. A start that fails ran no job.

#### Readiness check

- `GET /ready` on the main host answers 200 with `status`, `version`, `control_db`, `sites_open`,
  `sites_unavailable`, `background_jobs`, `s3` and the workflow fields. It has counts only: no site ID or name.
  - `status` is `ok` only if the control DB answers, the server is set up, no site is unavailable, the background
    jobs run, the workflow runner is not late, and S3 works when `S3_URL` is set (`s3` is `off` without `S3_URL`,
    which is `ok`).
  - `workflows_run_at` is the time, in ms, that the last run of the `RunWorkflows` job ended. Before the first run, it
    is the time that the server opened its DBs. A run that the workflow DB refuses does not end.
  - `workflows_late` counts the open workflows that are due for more than 5 minutes: a wait that ended, or an event
    not read.
  - `workflow_effects_late` counts the effects that are not sent, not given up and not expired 1 hour after their
    step, as an effect with no sender.
  - `workflow_effects_failed` counts the effects given up or expired, of the last 24 hours. Each count is at most
    1000.
  - `workflows` is `late` if no run ended for more than 5 minutes, which makes `status` `degraded`. Else it is `stuck`
    if `workflows_late` or `workflow_effects_late` is not 0, which does not change `status`. Else it is `ok`.
  - The counts are those of the last run that ended. `/ready` does not read the workflow DB.
  - When the first workflow or effect becomes late, the server logs the error `Workflows are stuck` one time.
  - `status` is `setup` on a server with no control admin, and `degraded` if a check fails. Both are 200.
  - `version` is the image's `VERSION` build argument, or `dev`.
  - While the server starts, it answers 503 `starting`.

#### First control admin

- Production does not start without `S3_URL`, and says so. Staging, development and test can start without it.
- Production with an empty `DATA_DIR` restores the control DB from its replica in S3, and starts set up.
  - If S3 has no replica, the server is new: it starts in setup. There is no setting to permit setup.
  - With a site DB in `DATA_DIR` and no control admin, it does not start, and says what to do. A second start exits
    the same. It replicates nothing.
  - A server with a control admin always starts. Development, test and staging are never refused.
- With no control admin, every page goes to `control.<host>/setup`, the APIs reply "not set up", and only the health
  and readiness checks work.
- Any Admin, of any name, keeps the server set up. Test: add an Admin, delete `admin`, restart. Sites stay online.
- The server writes a one-time setup code to its logs. The setup page asks for it.
  - The setup page gives the command that shows the logs of the Fly app: `fly logs --app <app>`.
  - Wrong codes are rate limited for each IP, and for all IPs at a much higher rate.
  - An error toast shows a wrong setup code or TOTP code.
- The setup page shows the username, password and TOTP secret (with QR code) one time, and saves the admin only after
  a code from that secret.

#### TOTP QR codes

- Every TOTP QR code (setup page, new site admin, new or reset identity):
  - holds an `otpauth://totp` URI, issuer Nighttroop, for the name at its site's or control plane's host;
  - has a hint to scan it, with links (new tab) to Google Authenticator, Microsoft Authenticator and 2FAS.
- New site admin, recovered site, and new or reset identity QR codes also:
  - are a link that opens the authenticator app on a phone;
  - show the secret in groups of four, with a button that copies it without spaces.

#### Staging server

- `MODE=staging` is never in setup, and otherwise runs as production (site admins get random credentials).
  - Its control admin `admin` comes from `STAGING_ADMIN_PASSWORD` and `STAGING_ADMIN_TOTP_SECRET` (required), and
    is made again when its data is wiped.
- A staging deploy wipes every DB and its backups if one DB cannot be migrated and prepared, or has a schema different
  from a new DB's (for example, after a migration's `CHECK` was edited). Otherwise it keeps them.
  - The workflow DB is an exception. If it cannot be migrated and prepared, or has a different schema, the deploy
    deletes only the workflow DB and makes a new one. The other DBs are kept.
  - The deploy deletes the jobs DB of an older server. Its tables are now in the workflow DB.
- A staging server starts with no workflows. It keeps the runs of the cron jobs and the daily stats. The next change of each site starts from the state of its row,
  the sync of each connector that is on starts again, and the alarms of each identity start again at their next check.

#### Production deploy (Fly.io)

- Production is one server for each datacenter. Each server is an environment, with its own Fly app, host, DBs and
  sites.
  - The name of an environment is a short name of the area it serves. Its config is
    `docs/deploy/prod_flyio/<environment>.fly.toml`.
  - Its Fly app is `nighttroop-<environment>`, and its host is `<environment>.ntr.nz`. A test fails if not.
  - `aus` is in Sydney, at `aus.ntr.nz`. The public can create 1000 sites on it (`MAX_SITES`).
- The Deploy production workflow deploys a pushed version tag (`v1.2.3`), or a tag named in a manual run from `main`.
  - It does nothing without the repository variable `PRODUCTION_FLYIO_ENVIRONMENTS`, a JSON list such as `["aus"]`.
  - It deploys to one environment after another, in the order of the list. If a deploy fails, it does not deploy
    to the environments after it.
  - It refuses an environment with no config, or whose config has another app.
  - It uses only the secret `PRODUCTION_FLY_API_TOKEN` of the GitHub environment `production-<environment>`, never
    staging's `FLY_API_TOKEN`.
  - It refuses a tag whose commit is not on `main`, or has no CI run on `main` that passed.
  - It refuses a `fly.toml` with a `CHANGE_ME` value, and an app without the `KEY_SETS` and `S3_*` secrets.
  - One deploy of an environment runs at a time.
  - It builds the image with the tag as its version.
  - After the deploy it fails unless `/health` is ok, `/ready` says `ok` with the version of the tag, the jobs
    running and S3 ok, the public page and control sign in page answer, the site and
    Nightscout API wildcard certificates are valid, and Fly has exactly one machine, started.
  - A deploy that fails says the image that ran before. It does not roll back.
- The `flyio` image gives the volume to the server user and starts the server. It never deletes a DB, and does not
  have `try_migrate_or_delete`.
- The production `fly.toml` keeps one machine always running, with `DATA_DIR` on its volume, and gives the server 300
  seconds to stop.

### Country limits

- With `ALLOWED_COUNTRIES` set, only those countries can create sites, sign in (sites and control) and recover.
  Others get "Nighttroop is not available in your country".
- Not limited: unknown countries, signed in pages, and the Nightscout API.

### Control sign in

#### Password and TOTP

- Sign in with username, password and TOTP code.
- Sign out.
- Tab order: username, password, code (skips the show password button).
- As on a site, the sixth code digit (typed or pasted) sends the sign in, if username and password are in.
  - A code typed first waits for Sign In.
  - A wrong code is not sent again.
- A failed sign in shows an error toast:
  - "Wrong username, password or code. Codes change every 30 seconds, so use the newest one.";
  - or too many sign in attempts.
- Inputs are invalid only from a failed sign in to the next send.
- Inputs have no placeholders.
- The sign in reads only the first 1024 bytes of its body. A longer body is a failed sign in.

#### Passkeys

- "Sign in with a passkey" signs in the admin whose passkey the browser has, with no name, password or code.
  - Rate limited for each IP, and for all IPs at a much higher rate. Each, failed or not, is a sign in event.
- Account (Security menu) shows the signed in admin, and adds and removes its passkeys as a site's My Account does:
  - only for the control site's own address;
  - at most 10, none the browser already has;
  - named for the admin, with no name, email or device of the person.
- Passkeys of admins and identities share one table. Each is found, listed or removed only for its owner.

#### Admin email

- An admin needs no email. If the server sends email, Account shows an **Email** card for the admin's own email.
  - If the server does not send email, the card is not shown and the API refuses (400).
- The card works as a site's **Site email** card does, with these differences:
  - Each admin is sent one link each hour.
  - The link is on the control site's address, and opens Account.
  - If the request has an empty body or no field, the API returns 400.

#### Password recovery

- If the server sends email, the sign in page shows **Forgot your password?**. It opens a page to type an email.
  - If the server does not send email, the link is not shown, and the pages and API return 404 or 400.
- **Send link** sends a link to the admin whose verified email is the one typed, exactly.
  - The page always says the same, so it does not show which emails are verified.
  - An email that is not verified, or is no admin's, is sent nothing.
  - If the request has an empty body or no field, the API returns 400.
  - The email is sent after the answer. The response time does not show if it was sent.
  - Each admin is sent one link each hour. Requests count against the sign in rate limits: of their IP, and of the
    email typed, in any case. Requests for one email do not stop the requests for another.
  - If the email cannot be sent, the server tries again after 10 seconds, 1 minute and 5 minutes.
  - If a try did not send the email, the admin can ask again at once, not after an hour. The server then sends only
    the new link.
  - If the server restarts before the email is sent, the server sends it after the restart.
- The link opens a page with **Get a new password**. Opening the link changes nothing, as mail scanners open links.
- **Get a new password** gives the admin a new random password, shown once, and says to sign in again.
  - It works one time, for 1 hour, and only while the email is still the verified one it was sent to.
  - It removes the admin's passkeys and ends their sign ins, as a reset by another admin does.
  - The admin still needs their TOTP code to sign in.
- **Send link** and **Get a new password** read only the first 1024 bytes of their body. A longer body returns 400.

#### Global rate limit

- The global rate limit does not apply to control admins. The control site has its own at the same rate. Address and
  sign in attempt limits still apply.

### Control pages

- The header (with menu) and status banner show only after sign in.
- Browser tab name: the page's name, for example `Sites · Nighttroop Control`.
- Times in UTC, for example `2026-10-26 12:00:00`, and `-` when not set.

#### Control header

- In a wide window, the header links Sites, Usage, Jobs, Events and Errors, each with an icon.
- The menu has every page.
- The header stays at the top of the window while the page scrolls.
- The header is as tall as the site's header.
- The header marks the link of the page shown, or of the page it is under: a site's page is under Sites.

#### Status banner

- The banner shows when:
  - S3 backups, Sentry or PagerDuty are not connected;
  - the server started without S3, as S3 was not working (in red, in place of the S3 backups note);
  - the server turned S3 off at start, with why (in red, in place of the S3 backups note);
  - sites reach 90% of `MAX_SITES`, or all of it;
  - a resource is high (see [Resource alerts](#resource-alerts));
  - sites are unavailable, as their DBs could not be opened or restored (in red):
    - it names up to 10 sites, each with a link to its page;
    - each has why: DB missing, DB does not open, migration failed, or schema differs;
    - then it says how many more.

#### Unavailable sites

- An unavailable site has a red Unavailable badge in the sites list and on its page.
- An unavailable site's actions start with what fixes it, Upload DB then New Empty DB.
- Open Site, Download DB, Package and Archive need its DB. In place of their buttons, they say "Its DB is
  unavailable. Fix it first, in Actions."
- Disable is still offered as for any site.

#### New Empty DB

- An unavailable site's page offers a control admin New Empty DB, as for a site created just before a crash, which has
  no backup. It asks first, then:
  - makes the site's DB again, empty, so the site is served again; its identities are kept, its data is not;
  - keeps a DB there that did not open beside the new one;
  - counts the site as written, so its new DB is backed up;
  - records a "Site DB made empty" event with who made it and why the site was unavailable.
- New Empty DB is refused for a site that is not unavailable, or whose DB is being restored at that moment.

#### Upload DB

- An unavailable site's page offers a control admin Upload DB (`POST /sites/{id}/db`, field `db`), for a `.sqlite`
  DB such as one from Download DB that the admin fixed. It asks first, then:
  - migrates and opens the uploaded DB, so the site is served again with that DB's data;
  - keeps a DB there that did not open beside the new one;
  - counts the site as written, so its new DB is backed up;
  - records a "Site DB uploaded" event with who uploaded it and why the site was unavailable.
- If the uploaded DB does not open or migrate, the upload is refused, the DB there is put back, and the site stays
  unavailable.
- Upload DB is refused for a site that is not unavailable, or whose DB is being restored at that moment.
- If the form has no `db` file, or the file is over 512 MB, the upload is refused.

#### Backups of an unavailable site

- An unavailable site's page lists the backups S3 keeps of it (up to 100), newest first.
  - Each has when it was uploaded and its size.
  - The latest is marked.
- A control admin can restore any of them, after a confirm:
  - as a restore at start does, a DB there that did not open is kept, and put back if the restored one does not open;
  - once restored, the site is served again;
  - a "Site restored from a backup" event records who and which backup;
  - one that is not there or does not open says so, and the site stays unavailable.

### Control admins

- Admins (Security menu) lists every admin, newest first, with role (Admin or Read-only), when made and by whom.
  "You" marks the signed in admin. Never secrets.

| Action | Rules | Result |
| --- | --- | --- |
| Add | Name 1 to 32 characters, unique. Role default Read-only. At most 20. | Password and TOTP secret show one time in the Users & Devices credentials dialog, with its "never shown again" warning on Escape or a click beside it. |
| Change role | Role select | Toast. A refused change puts the select back. The admin is signed out. |
| Reset password or TOTP | Manage menu, confirm | New value shows one time in the credentials dialog. Passkeys removed. Credentials changed event, secret not logged. Signed out (old sign ins get 401); the resetting Admin is not. |
| Delete | Manage menu, confirm dialog | Row and passkeys removed. Signed out. |

- Only an Admin can do these, and not to itself. A Read only admin sees only the list.
- The last Admin cannot be deleted or made Read only, checked at the write, so two admins that remove each other at
  once cannot leave none.

### Sites

#### Sites list

- Dashboard, archived sites and site details show state and DB size in MB (two decimal places), newest first.
- Site details also show the DB size limit: 20 MB for a new site, or the limit a control admin set for the site.
- Sort by time since last write (first to archive) or DB size.
- Not written to or seen within `DISABLE_AFTER_INACTIVITY_DAYS`: inactive.
- A site's state is a badge, in the list and on its page: green for Live, amber for Disabled, grey for Archived and
  Deleted.
- The sites list has an Abuse column: each site's abuse level and score (for example `Good · 0.00`). See
  [Abuse levels](#abuse-levels).
- The sites list has a Backup Uploaded column: the time since the site was last uploaded to S3, or Never.
  Hover shows the time.
- On a phone: no wider than the window. Sort buttons and both cards wrap. The table scrolls sideways.

#### Site creation

- Create a site and Public site creation cards are side by side, each saying what it does.
- An admin creates a site at a selected ID (8 lowercase letters, for example a vanity ID):
  - a taken ID is refused;
  - credentials show one time over the sites list, which has the new site with no reload;
  - allowed past `MAX_SITES` and with public site creation off.
- The ID field accepts only a to z. It lowercases capitals and removes other characters, typed or pasted.
- An admin turns public site creation (from the home page) off and on.

#### Site page

- `/sites/{id}` opens on a click, laid out like a site's summary.
  - Back returns to the sites.
  - An API client gets the site.
- Top:
  - ID and state badge;
  - Inactive and Over limit badges;
  - abuse level badge with its score;
  - created, and disabled, archived or deleted times;
  - Open Site link (new tab) while live.
- DB size:
  - measured on disk when the page opens, kept on the site's record;
  - large, against its limit, with a bar: amber from 80%, red with a warning icon over it;
  - not on disk: from its tables. Neither: not measured yet.
- DB size bar:
  - the five largest tables (with their indexes), darkest first, then Other;
  - a key: name, records in the number format, MB and share (for example, `7,912 records · 6.11 MB · 54%`). Other
    sums its tables' records. Hover names a part;
  - a site table has the name of the page that shows it (for example, Device Status for `device_reports`), with its
    table name on hover. A table with no page keeps its table name;
  - table sizes as last measured (at creation, by the 5-minute site measurement after a size change, at package), not
    read from the whole DB.
- Tiles: last seen, last written to, identities (people and devices), time since last error.
- Backup tiles:
  - backup size in MB (`-` if no backup);
  - time since the last backup copy;
  - time since the last upload to S3;
  - a time that did not occur is Never.
- A Migration tile:
  - the migration the site's DB is at of the latest (`3 of 3`);
  - for a site unavailable as its migration failed, the migration that failed (`2 failed, of 3`);
  - for another unavailable site, Unknown.
- Identities, and the latest 10 events and 10 errors (no site column).
  - Each opens its details.
  - A link shows all for the site.
- On a phone:
  - no wider than the window;
  - all identity actions tappable, and stacked;
  - role, TOTP and last seen are a line under the name.

#### Site actions

- Actions list, one action a row with its button at its right (under its words on a phone): Open Site, and for an admin the actions below. Each says what it does, and has its button or says when
  it is offered. The page shows the change.
- Actions, at the top, has the actions that do not stop the site or remove its data: Open Site, Download DB and
  Enable.
- Dangerous Actions, the last card of the page in red, has Disable, Package and Archive, in that order. Only an admin
  sees it.

| Action | When | Result |
| --- | --- | --- |
| Download DB | Live or disabled (DB here) | See below. |
| Disable | Any live site, however recently used, after a confirmation | Not served. Socket.IO connections close. |
| Enable | A disabled site, after a confirmation | Served again. Its data is as it was. |
| Archive | After disable. S3 is necessary. | A compressed copy of its DB is uploaded to S3, and kept in the backup folder here (`data/backup/site/<letter>/<site>.sqlite.lz4`). Its DB here is deleted. Without S3 (not connected, not working or off), it is refused: "a site can only be archived when its data can be uploaded to S3". The site stays disabled, with its DB here. |
| Restore | From the archived sites page | Restored from the copy in the backup folder here first, else from S3, migrated, and live again. A restored DB that does not open or migrate still makes it live, but unavailable, its DB kept here, with a toast saying so, and its page offers the fixes. Without S3 and without a copy here, it is refused and stays archived. If the copy here does not decompress, it is restored from S3; without S3 it is refused and stays archived. A second restore of a site that is no longer archived is refused, and the DB kept for an unavailable site stays. |
| Package | Live or disabled, any size | Runs the site job for the site now, for all its data: packages its days, deletes the packaged rows older than the hot days, thins its device statuses. It does nothing that the job does not do. A "Site packaged" event shows the size before and after. |

- Download DB (`/sites/{id}/db`):
  - the same zip and code as a site admin's Download Data: `<site>-<date>.zip` holding `<site>-<date>.sqlite`, a
    consistent copy even during writes;
  - control admins only, within the site's download limit;
  - records a "Site DB downloaded by control" event, with the admin, on the site's Events page;
  - for an unavailable site with its DB here, such as one whose migration failed, sends that DB as it is, not
    migrated, so the admin can fix it and use Upload DB. The site stays unavailable.
  - If an unavailable site has no DB here, or its DB is being restored at that moment, the download is 404.
- Permanent delete (for example, of a site never used) deletes its identities (with passwords, TOTP secrets and push
  tokens) and push credentials. Archive keeps them for restore.
  - The server also forgets the tokens that it keeps in memory for each deleted push credential.
- Permanent delete of an unavailable site also stops its restore and deletes its DB files.

#### Control settings of a site

A control setting is a value that only a control admin sets for one site. The site's admins see the values and cannot
change them.

| Control setting | JSON name | Server default | Bounds |
| --- | --- | --- | --- |
| DB size limit | `max_db_size_kb` | 20480 KB (20 MB) | 1024 KB to 1048576 KB (1 MB to 1 GB) |
| Hot days | `retention_hot_days` | `RETENTION_HOT_DAYS` | 3 to 3650 |
| Workflow records | `max_workflow_records` | 10,000 | 100 to 100,000 |

- The site's page has a Control Settings card. Each setting shows its value in effect and a badge: "Server default"
  or "Set for this site".
- If a setting is not set, the site has the server default. A change of `RETENTION_HOT_DAYS` changes only the sites
  with no hot days set.
- `RETENTION_DELETE_ROWS` is not a control setting. It applies to all sites.
- An admin types a value in the box of a setting: the DB size limit in MB, the hot days and the workflow records as
  a number. An empty box is the server default. "Use default", shown for a setting that is set, empties the box.
- Save asks for confirmation in the confirm dialog. Cancel changes nothing. Continue saves, and a toast says "The
  site's control settings are saved."
- The dialog shows only the warnings of the values that change:

| Change | Warning |
| --- | --- |
| Fewer hot days | Unless `RETENTION_DELETE_ROWS` is `false`, the next packaging run deletes the site's records older than the new number of days. Their days stay readable from cold days. More hot days later do not bring the records back. |
| More hot days | The site keeps more records, so its DB grows. Days whose records are already deleted stay cold days. |
| Lower DB size limit, under the site's DB size | The site is over its limit at once: its pages show a warning, control shows "Over limit", and its abuse score rises. Over 1.5 times the limit the server clears the details of its old device statuses. Over 3 times the limit the server limits its writes harder. Over 4 times the limit the server refuses the writes that add data. |
| Lower DB size limit, not under the site's DB size | The site is over its limit sooner. The dialog shows the size at which writes are refused. |
| Higher DB size limit | The site can use more of the server's disk. The dialog shows the size at which writes are refused. |
| Fewer workflow records | Each workflow of the site keeps only its newest records, to the new number. The server deletes the older records, at most 100 each time the workflow moves. They are the oldest alarm history of an alarm that stays active for a long time. This cannot be undone. |
| More workflow records | Each workflow of the site keeps more records, so the workflow DB grows. No record is deleted. Deleted records do not come back. |
| No value in effect changes | "No value in effect changes." |

- A value outside its bounds is refused (400), and nothing changes.
- A read only control identity sees the values and the badges. It has no box and no Save button, and its request is
  refused (403).
- Each save records a "Control settings set" event of the site, with the admin and the settings before and after.
- The settings of a site in any state can be set, but not those of a deleted site (404).
- The settings of one site do not change another site.
- The JSON API:
  - `GET /sites/{id}` gives `control_settings` (each setting, `null` if not set) and `max_db_size_kb` (the limit in
    effect).
  - `POST /sites/{id}/control-settings` with `max_db_size_kb`, `retention_hot_days` and `max_workflow_records`
    replaces the settings. A setting that is `null` or not sent is not set. The answer is the site.
  - `POST /sites/{id}/control-settings/confirm` checks the same body and changes nothing.
- Workflow records:
  - Each workflow of the site keeps at most this number of its newest records. See "Alarms", retention.
  - A new number applies from the next step of each workflow of the site.
  - A workflow of a site with no row has the server default.
- Hot days and the days that are read:
  - The server uses one start of the hot days for a site, both to delete rows and to read cold days.
  - If the hot days of a site become fewer, the older days are read from cold days at once, before their rows are
    deleted.
  - If the hot days of a site become more, the days that were older than the hot days before, and 1 day more, stay
    cold days (`retention_cold_before` in `control_settings`). The server sets this time. A request cannot set it.
  - A row written later for such a day is added to the cold day. The cold day keeps the data of the deleted rows.
- A key of `control_settings_json` that this release does not know is kept when the settings are saved.

### A site's identities

- The site page lists identities: who, TOTP or not, last seen. Never secrets.
- Each identity's row has a Sign in as button, and a Reset menu beside it. Reset password and Reset TOTP are in the
  menu, in red, so a reset is not beside Sign in as. Reset TOTP is only there for an identity with TOTP.
- An admin resets an identity's password (shown one time, with a device's new Nightscout token) or TOTP secret. This
  signs out its sessions and records an event.
- Sign in as, after a confirmation:
  - a new tab opens the site as the identity, with its role, for one hour, via a one-time link (one minute, its site
    only) that sets the sign in cookie;
  - the site's Events page shows a "Signed in by control" event, with the identity and admin;
  - not for Read only control identities.

### SugarQL for a site

- An admin asks a SugarQL rule of the data of a site at `/sites/<site>/sugarql`. The site page has a link to it.
  - Not for Read only control identities: the page reads the data of the site.
- The page asks the rule at the time now, of the 4 hours of data before it.
  - The admin can set the time, in the timezone of the site, and the hours of data (1 to 72).
  - With no rule, the page asks the first example.
- The page shows the answer: true, false or unknown, and the metrics that have no value when it is unknown.
- The page shows the metrics that were read from the database of the site.
- A timeline shows:
  - a dot for each value of each metric that the rule reads;
  - the times that the rule was true;
  - a bar for each part of the rule, for the time that the part looked at, in the colour of its answer.
- The page lists each part of the rule with its answer, the time it was asked at, the time it looked at, and the
  values it read.
  - If the admin points at a part, the timeline marks the values that the part read and fades the other parts.
  - A click on a part keeps it marked. A click on it again stops this.
- A rule that is not a rule shows what is wrong, with a mark at the character.
- Each variable of the rule has a field. Its value is the setting of the site with its name, until the admin gives
  a value.
- The page lists example rules, one for each thing that a rule can do. A click asks the example.
- The page lists each alarm of the site as its rule, with the settings of the site as the values. A click asks it.

### Background jobs

- Jobs page: newest first, with duration. A click shows details and errors.
- A job's status is a badge: green for completed, red for failed, the brand colour for fetched, grey for queued.
- Job stats page: each day, newest first, with totals, errors, and mean and spread of durations in suitable units.
  - A row of the queue `workflow` is the workflows of one kind that ended in that day (UTC). **Failed** is how many
    ended in the state `failed`, as a job that is a workflow does when its run fails. The duration is how long a
    workflow was open.
  - The `summarise_jobs` job counts the workflows of yesterday and today again, each minute.
  - A row of the queue `effect` is one effect of one kind of workflow, made in that day (UTC). Its job is the kind, a
    `.` and the effect, as `alarming.push` or `connector_sync.sync`. The total is the effects that are done. **Failed**
    is how many were not sent. The duration is the time from when the effect was made to when it was sent.
    - Thus a workflow that stays open for days, as the alarms of an identity, is in the stats by what it sends.
  - The errors of a `workflow` row and of an `effect` row are the newest 16 of the effects that were not sent that
    day. Each has the site, the workflow, the effect and the cause.
- Workflows page (`/workflows`): the workflows of every site and of the server, the one that started last first.
  - Each row: the kind, the site and the identity (`server` for a workflow of the server), the state as a badge, the
    count of steps, when it started, and when it ended or `Open`.
    - The badge is the brand colour for an open workflow, red for one that ended in `failed`, and grey for another
      that ended.
    - A workflow failed if it ended in `failed`, or if one of its effects was not sent. Its row is red. After the
      state, a red badge has the count of its effects that were not sent (example: `1 not sent`).
  - Above the table, each kind that has a workflow has a card: its name, the first sentence of its description, how
    many are open, how many are kept, how many failed, when the last one started, and how long one is kept after it
    ends.
    - A click on the name of a card keeps the workflows of that kind (`type`), and marks the card.
    - The count of the failed is red and a link when it is more than 0: it keeps the failed workflows of that kind.
    - With a site ID, the cards count the workflows of that site only.
  - A switch keeps only the workflows that failed (`order=failed`), and back.
  - A search keeps the workflows that have the text in their ID. A kind list keeps the workflows of one kind. A site
    ID box keeps the workflows of one site.
  - A click shows one workflow: the description of its kind, its details, its numbers, the picture of its kind, its
    newest 100 steps and its newest 100 effects, the newest first.
    - An ID that the server does not have is not found (404).
    - The numbers are: the time it was open or has been open, the count of its steps, and the counts of its effects
      that were sent, that wait, and that were not sent. A count of effects that were not sent that is more than 0
      is red.
    - The picture is the workflow of its kind and version as an SVG, which the server draws from the YAML. It needs
      no script library. A task is an amber box, a wait state is a violet box with round ends, and an end state
      has a double border. The picture is not in the JSON.
    - A state or a line that no step shown went through is pale.
    - A press on a step marks the step, and marks in the picture the state the step ended in and the lines of its
      moves, with a thick line in the colour of the theme. The picture scrolls to that state.
    - When the workflow shows, the newest step is marked. That is the state the workflow is in.
    - A step that ended in the state `failed`, or that the server refused, is red in the list, and its marks in the
      picture are red.
    - A workflow of a version that the server no longer has shows no picture.
    - A step is in words, one line for each move and each effect: the state it left, the state it moved to, and why.
      A move by an answer has the question. Times are UTC.
    - A step of a version that the server no longer has shows only the two states.
    - An effect has its name, its key, when it was made, the count of tries, and a badge: green `sent`, grey
      `waiting`, or red `not sent`.
    - The page does not show the context of a workflow, nor the payload or the result of an effect, as they can have
      the data of a person.
- A failed job, and each day's stats, link to the logs of failed runs (the day's last 16), filtered by `job_id`.
- Each cron or queued run logs its name and own `job_id`, plus `queued_job_id` if queued and `site_id` for site work.
- If a cron or queued run panics, the run fails with the panic as its error, and the server continues.

### Connectors

- Every site's connectors, most recently attempted first. Failed counts red. Turned off after failures: "disabled
  after failing" in amber.
- Counts and durations are whole numbers (12345, never 1.234e+04). Averages (EMAs) have one decimal place.
- A click shows its sync reports.
- Shared Nightscout Hosts, above the table on its first page: each Nightscout host that more than one connector
  syncs from, at most 100, the most used first.
  - Each: the last 8 characters of a MAC of the host, the count of connectors, and a link to the control page of each
    site.
  - A host with more than three connectors is amber.
  - Never the host, URL or token. If no host is shared, it does not show.
- The MAC uses the MAC key set in `KEY_SETS`, whichever generation of keys is the primary. It is of the host in lower
  case, and its port if not the default.
  - A Nightscout connector save sets it. A delete clears it.
  - `https://NS.example/`, `http://ns.example:80` and `https://ns.example:443` give the same MAC.

### Push devices

- `/push-devices`: every site's apps registered for pushes, newest first, at most 500. `?site=` for one site.
- Each: site, identity, app, service, bundle ID, development build or not, registered time, last push and error. Never
  the token.
- Test (`POST /push-devices/{id}/test`), within the site's push limit as the site's own test pushes are, shows the new
  last push or the failure. Read only control identities get no button and 403.
- While a test push is sent, its Test button is disabled, so one click sends one push.

### Push credentials

- Push Credentials (`/push-credentials`, menu under Users): each site's credentials and "Every site" ones, newest first.
  - Each: site, name, service, team or project, key ID, apps, bundle IDs, added by.
  - Never the secret, in the page or JSON API (`/push-credentials`, `/push-credentials/{id}`).
- Add Push Credential (`POST /push-credentials`, with `site_id`):
  - live sites only, checked and encrypted as a site admin's, within the site's 5;
  - added by the admin's name, and shown on the site's Push Credentials page;
  - a site not live, or a key that cannot be read, is refused with the modal open.
- For every site (no `site_id`): refused (400).
- Delete (any, after a confirmation) removes it and its secret. Pushes stop using it.
- Read only control identity: no Add Push Credential or Delete buttons. Refused (403) for the add form
  (`/push-credentials/new`), add and delete.

### Logs

#### Events, errors and logs pages

- Events: every site's and the server's, newest first, with readable names, start time and duration. Filter by type,
  search ignores case.
- Errors and logs have their own pages. Narrow all three to one site, request, job run, site identity or control
  admin by ID. Details link to their request, job, identity and control admin.
- The logs table has fixed column widths. A long message is cut short, and shown whole on hover.
- Each log's level is a coloured badge: grey for debug, blue for info, amber for warn, red for error.
- On control, a button at the right of each log narrows the logs to its request, or else its job. The log's details
  do not open.
- Each control sign in, and each refused one, is an event with the IP's estimated country (and city with DB-IP's City
  Lite). The IP is not kept.

#### Log storage

- Every server log at info, warn or error is kept in the logs, written in batches, without IP addresses.
- Debug logs are only written to standard out.
- Requests refused before signing in are each logged at debug only:
  - a site that does not exist (410/404);
  - a missing or wrong token or JWT, or a control admin not signed in (401);
  - a country not allowed (403);
  - an unknown host or Nightscout path (404);
  - the global, global IP and site unauthenticated rate limits (429);
  - a refused Socket.IO authorize.
- Each minute, and on shutdown, these refused requests get one `Unauthenticated requests refused` info log for each
  reason and status with any:
  - the `sum_refused_requests` job logs it each minute. The job is a workflow that its schedule starts, as
    `trim_logs`;
  - it is on the control logs page only (no site);
  - it has `reason`, `status`, `total`, `keys`, `other` and `top`;
  - `top` is the 10 most refused keys with their counts;
  - a key is the subdomain of a site that does not exist, the host refused, or the route's pattern;
  - a key is never an IP address, token or path.
- At most 100 keys of a reason are counted apart. The rest are `other`, so a sweep of every subdomain cannot grow the
  server's memory.
- Logs, events and errors keep their `request_id` or `job_id`.
- The server makes each `request_id`. An `X-Request-Id` header a client sends is not used.
- Logs, events and errors keep the identity of their request: `identity_id` for an identity of the site,
  `control_identity_id` for a control admin, and `identity_name` for its name. A row of a background job has none.
  - A sign in is an event of the identity that signs in.
  - The site API returns `identity_id` and `identity_name`. The control API returns `control_identity_id` too.
  - `GET /logs/events`, `/logs/errors` and `/logs/logs` with `identity_id`: only the rows of that identity, from the
    newest 10,000 rows of the site.
  - The control `GET /events`, `/errors` and `/logs` take `identity_id` and `control_identity_id`.
  - An ID that is not a number matches no row. A blank ID matches all rows.
  - The details of an event, error or log show **Identity** (the name) and **Identity ID** or **Control admin ID**.
- Logs waiting to be written are capped at 1 MB. Past that, they are dropped and the logs say how many.
- The `trim_logs` job deletes old logs, events and errors, each minute. The job is a workflow that its schedule
  starts:
  - It keeps the newest `LOGS_DB_MAX_ROWS_PER_TABLE` rows of each (100,000), all sites together.
  - It deletes a row older than `LOGS_DB_MAX_DAYS` days (90). The age of an event is from when it started.
- Request logs and Sentry show `REDACTED` for the query's `token`, `secret`, Socket.IO `sid`, and the `key` of an
  emailed link (recover a control password, verify an email).
  - The `Referer` of a request shows `REDACTED` for the same credentials. Each file that a page loads sends the
    address of the page as its `Referer`.
- The log of a Nightscout query that has a parameter more than once shows the name of the parameter and how many, not
  its values. The log of the parameters that are not recognized does not show `secret`.
- The log of a request refused before its router (server busy, site unavailable, country not allowed) or of a
  Nightscout 404 shows `REDACTED` for the token at the end of a `/authorization/request/` path.
- The request log of a `/authorization/request/` path that no route takes (a `HEAD` or `POST`, a path with more after
  the token, API v1) shows `REDACTED` for the token, in its path and in its route parameters. A captured request
  (`CAPTURE_REQUESTS`) shows the same.

#### Client errors

- A request refused for what it sent (400, 405, 413, 422), from any API or page, is a `client` error. It has:
  - status, method and route pattern (never path or query);
  - the response's reason;
  - request ID, identity, role and User-Agent.
  - A method, reason or User-Agent of more than 200 characters is cut to 200.
- An API v1 batch of any collection stored with documents left out for another problem than glucose out of range:
  one `client` error with status 200.
  - Its reason gives the count stored, the count left out, and the count for each reason.
  - Example: `Stored 2 entries and left out 3: 2 Bad or missing body: unknown entry type: bad; 1 glucose out of range`.
  - Example: `Stored 2 treatments and left out 1: ...`.
- Sentry gets it as a warning, grouped by status, route and reason, with role, User-Agent, site and identity.
- For each site: the same one at most once a minute, at most 20 a minute.
- If a request to a site is not signed in, its client error has no site:
  - The Errors page of the site does not show it. A person not of the site chose its method and User-Agent.
  - It counts with the client errors that have no site, not in the 20 a minute of the site.
- A request for what the server does not do (501), as a Nightscout delete of device statuses by query, is a `client`
  error also. It is not a 5xx error: its log is a warning, and the limits of a client error apply to it.
- Not client errors: missing credentials, permissions or records, and rate limits.

#### Request bodies on errors

- A client error or 5xx keeps the first 8 KB of its request body, sent to Sentry as `request_body` with any error
  reported during the request.
- JSON or form only, with credentials, also connectors', `REDACTED` (tokens, secrets, passwords, keys, TOTP codes,
  the `otp` of a Loop remote command, usernames, emails, URLs).
- Other bodies, or one cut at 8 KB (for example, JSON that did not parse): size and content type only.

#### Sentry error reports

- Environment: `DEPLOYMENT` (default `development`). The Fly.io staging deploy sets it to its app name.
- Tags: site, identity, role, request ID, background job and run, connector type, request method and route (never
  path).
- User: `<site>/<id>` or `control/<id>`, named by the identity's name. Transaction: method and route.
- The stack trace ends at the logging code, with no slog frames.

#### Paging

- If `PAGERDUTY_ROUTING_KEY` is set, a page goes to PagerDuty's Events API as a trigger. Each page is also logged as an
  error.
- A page has a level: Email, SMS or Call. PagerDuty gets it as severity `warning`, `error` or `critical`.
- Its summary and dedup key are its message. Its source is `HOST_NAME`. Its details are what it is about.
- If PagerDuty does not take a page, the server logs the error and continues.
- If sites stay unavailable after their last restore try, the admin is paged with a Call.
- If S3 is not working after the start's tries, and the server starts without it, the admin is paged with an SMS.
- If the server does not start, or stops with an error after it started, the admin is paged with a Call.
  - Each has one message, so a server that fails each time Fly starts it again is one incident.
  - A server whose S3 lock another server took stops with an error, so it pages.
  - A server told to stop, or one that restarts to use S3 again, does not page.
  - If a server is told to stop while it opens its DBs, it stops when the DBs are open. It does not serve, turn S3
    off or page.
  - A server whose settings stop it starting does not page: it prints the error.
- On the admins page, an admin selects a level and clicks **Test Admin Page** to page through PagerDuty.
  - Each test is a new incident. Its message names the admin and the time.
  - If `PAGERDUTY_ROUTING_KEY` is not set, a toast says PagerDuty is not set up. A read only admin does not see it.

#### Logs DB download

- Download Logs DB (`GET /logs-db`), on the events, errors and logs pages: the whole logs DB as `logs-<time>.sqlite`.
  - A consistent copy while logs are written, made beside the backups in `DATA_DIR`, deleted after it is sent.
  - Not cut off by the 30 second request timeout, at any size.
- Refused: Read only control identity (403, no button), signed out (401), a second download at once (429).

#### Slow queries

- Queries are timed until their rows are read. At `SLOW_QUERY_MS` (100 ms) or more: a `Slow query` log with DB,
  query name, time, rows, request, site and identity.
  Never values.
- A write transaction that waits for the write lock logs as `BEGIN`.
- A site page or API read (a search, a record, an add form, a live update) takes no write lock. An upload to the
  site, and the site's other reads, do not wait for it.

#### Metrics

- With `METRICS_PORT` set, `/metrics` on that port gives the server's metrics in Prometheus's format. The site's port
  does not give them. Fly.io's Prometheus reads them, for its Grafana.
- `nighttroop_http_requests_total`: requests by router (`control`, `site`, `nightscout`, `public`, `unknown`) and status.
- `nighttroop_http_request_duration_seconds`: request times by router. Long lived requests (Socket.IO, event streams)
  are counted but not timed.
- `nighttroop_requests_refused_total`: requests refused before sign in (as the logs' refused request summaries), by
  why and status.
- `nighttroop_rate_limited_total`: requests and writes a rate limit refused.
- `nighttroop_site_writes_refused_total`: site writes refused, by why (`site_storage`, `disk_full`).
- `nighttroop_job_runs_total` and `nighttroop_job_duration_seconds`: background job runs by job, failed or not, and
  their times.
- `nighttroop_sites_open`, `nighttroop_sites_unavailable` (by why) and `nighttroop_disk_free_bytes`: at each resource
  check (30 seconds). `nighttroop_site_dbs_bytes`: the open site DBs' size, at each measure of the sites (5 minutes).
- Go and process metrics: memory, goroutines, garbage collection, CPU, open files.
- No metric has a site, identity or IP address.

#### Captured requests (staging)

- Staging with `CAPTURE_REQUESTS=true` logs each request and response as `Captured <method> <path>`. Other servers do
  not.
- Each: site, identity, IP address, status, time, headers, and bodies up to 64 KB.
- `REDACTED` in headers, query, path and JSON or form bodies: authorization, cookies, API secrets, tokens, Socket.IO
  session IDs, passwords, keys, TOTP codes, the `otp` of a Loop remote command, usernames, emails, URLs.
- Other bodies (a page, text, past 64 KB): size and content type only (so no new site credentials).
- Not kept: page styles, scripts, images and fonts; bodies of event streams, Socket.IO connections and logs DB
  downloads.

### Usage

- Refreshes every 10 seconds.
- Counts only signed in requests.
- Shows:
  - active sites and users, use since start, server resources, most used routes;
  - sites created today, this week, this month;
  - pushes sent and failed today and this week (from midnight and Monday UTC), in memory since start;
  - memory: the server's total as htop's RES, with SQLite's (not in Go's figures), and the Go heap part;
  - CPU: the last 5 seconds as htop shows it, 100% for each core (up to 400% on 4 cores);
  - the size of each server DB, each with a label (control, logs with events, alarms, workflows with the runs and stats of the jobs, live);
  - each server DB's 5 largest tables with their records, size and share, as on a site's page. The resource check
    measures the tables every 5 minutes, if the size changed;
  - the 25 slowest DB queries by total time, of the `QUERY_SAMPLE_PERCENT` (10%) sampled since start: DB, name, runs,
    and mean, 95th percentile, longest and total ms.
- Go's profiles are at `/debug/pprof/` (heap, CPU, goroutines and more), for a control admin only.
- Go's runtime stats are at `/debug/vars`, for a control admin only.
- A read only admin gets 403 from both.
- A CPU profile or trace must end in under 30 seconds (example: `?seconds=20`).
- At the top of the usage page, a control admin has two buttons, Profiles (pprof) and Runtime stats (vars).
  - Each opens its page in a new tab.
  - A read only admin does not see them.

### Keys

- Keys (user menu, Security) lists each generation of keys that the server has, `KEY_SETS` first.
  - Each row: the name, the variable, **Primary** on the primary generation, **Replica key** on the replica
    generation, and the first 6 characters of the stored secrets that its encryption key encrypts.
  - The page and its JSON show no key.
  - With `KEY_SETS` only, the page says that there is nothing to promote, and names `docs/deploy/roll_keys.md`.
  - With more than one generation, the page says what a promote does, how to undo it, and to keep the variable of
    every generation forever.
  - If the replica generation is not the primary, the page says that the replica moves to the primary when the
    server next starts. If not, the page does not show this line.
- A generation is on standby, the primary, or disabled. Its state machine (`utils/security/generation_states.yaml`,
  [docs/state_machines.md](docs/state_machines.md#key_generation)) allows a promote only of one on standby.
- An admin sees **Promote** on each generation that is not the primary and not disabled.
  - Promote asks to confirm. Cancel changes nothing.
  - After the confirm, the generation is the primary immediately, with no restart. A toast says so.
  - The control DB records it (`server_settings.key_sets_json`, `updated_by_identity_name`). The other fields of
    the record, also the replica generation, do not change. The next start moves the replica.
  - A `Generation of keys promoted` event has the admin, the old primary and the new primary. One log line has the
    same.
- After a promote:
  - a saved secret has the prefix of the new primary. A stored secret from before is not changed and still decrypts;
  - a sign-in has a JWT that the new primary signs. A sign-in and a report link from before still work;
  - a backup or an archive that is written is encrypted with the file key of the new primary. No action writes an
    old backup or archive again: it stays with its generation and is still read;
  - the replica key and the host MACs do not change. The replica moves at the next start;
  - no admin or identity is signed out.
- A promote of the generation that was the primary before undoes it. All that was made between the two still works.
- A promote during requests fails no request: each request uses one primary from start to end.
- Refused, with nothing changed: a generation that the server does not have (400), a disabled generation (400), the
  primary (400), and a read only admin (403). A read only admin sees the page with no **Promote**.
- If the server stops after it writes the record and before it uses the new primary, the next start uses the
  recorded primary.
- The page shows how far the stored secrets are moved to the primary generation:
  - each generation row has the number of stored secrets that it encrypts;
  - one line and a bar show the percent of all stored secrets that the primary encrypts;
  - a table has a row for the control plane (the secrets of no site), a row for all sites with `<done> of <total>
    done`, and a row for each site that has secrets to move (the first 50). Each row has its number of stored
    secrets and its percent with the primary;
  - the JSON has the same site rows in `sites_to_move`, at most 50;
  - if no generation decrypts some stored secrets, the page shows their number.
- An admin moves stored secrets to the primary with three separate actions. Each asks to confirm, and Cancel moves
  nothing:
  - **Migrate control** moves only the secrets of no site: TOTP secrets and emails of control admins, and Push
    Credentials for every site;
  - **Migrate** on a site row moves only the secrets of that site;
  - **Migrate all sites** moves each site that has secrets to move, one site at a time. It does not move the
    secrets of the control plane.
  - Each action leaves every other ciphertext unchanged.
- A move encrypts again each stored secret that a different generation encrypted: connector credentials, Push
  Credentials, push tokens, TOTP secrets, and emails.
  - It changes only the ciphertext. No identity is signed out. A verified email stays verified.
  - Each secret decrypts to the same value. Sign in, TOTP, connectors and pushes work during and after a move.
  - It moves 100 secrets, then waits 1 second, so the server answers requests.
  - Only one move runs at a time. A second move is refused (400) until the first ends.
  - While a move runs, the page shows the secrets moved and the sites finished, reads them again each 2 seconds, and
    shows no **Migrate**. When the move ends, the page shows the result.
  - A `Stored secrets moved to the primary generation of keys` event has the admin, the scope (`control`, `site`
    or `sites`), the site, the generations, the secrets moved, and the sites finished. One log line has the same.
  - The event's `from` has only the generations that encrypt stored secrets of that scope when the move starts.
  - A second move moves nothing.
  - A secret saved during the move is kept: a row changes only while it has the ciphertext that the move read.
  - A secret that no generation decrypts is not changed, and does not stop the move.
  - A promote during a move stops the move. Each secret stays readable. The page says that the move stopped.
  - A restart ends a move. Each secret stays readable. The admin starts the move again.
  - A read only admin is refused (403) and sees no **Migrate**.
  - **Migrate** on a site that does not exist, or is deleted, is not found (404) and starts no move.
- After all three moves, with no secret that no generation decrypts, each percent is 100.

### Notices

- Notices (user menu) lists every notice, newest first: its message, how it is shown, the channels it is seen in, its
  sites and when it expires. A notice is a message for sites, seen until it expires.
  - If there is no notice, the list shows **No notices.** The line goes when a notice is added, and shows again
    when the last notice is deleted.
- A notice is seen in one or more channels:

  | Channel | Name in the API | Where |
  | --- | --- | --- |
  | **Site pages** | `site_banner` | A banner on the pages of its sites |
  | **Control site** | `control_banner` | A banner on the pages of the control site |
  | **Apps** | `apps` | `GET /api/v1/notices` on the Nightscout host of its sites |

- An admin adds a notice: a message, **Information** or **Warning**, its channels, the IDs of its sites, and its days.
  - With no channel, the notice is seen in **Site pages**. A channel given two times is kept one time.
  - With no site IDs, the notice is for every site.
  - Site IDs have commas or spaces between. A site ID given two times is kept one time.
  - Refused (400), with why: no message or one over 500 characters, a level that is not one of the two, a channel
    that is not one of the three, days not from 1 to 90, more than 100 sites, a site ID that is not shaped as one,
    or a 21st notice.
- An admin deletes a notice, after a confirmation. Its channels stop showing it. A notice that is not there is 404.
- A read-only admin sees the list, with no form and no Delete.
- A job deletes the notices that are past the time they expire at, each 10 minutes. The job is a workflow
  (`delete_expired_notices`) that its schedule starts.
- The control site shows each notice of **Control site** that is not expired, in its status banner, whatever its
  sites.
- `GET /api/v1/notices`, on a site's Nightscout host, gives the notices of **Apps** for that site or for every site
  that are not expired, oldest first, so that an app can show them.
  - Each has `id`, `message`, `level` (`info` or `warning`), `expires_at` and `created_at`. With no notice, `[]`.
  - Needs an identity that can read (`api:*:read`), else 401.
- A site shows its banners below the header of each page, to a person who is signed in. One line for each banner:
  - **Storage full** (red), with why: the site is far over its storage limit, or the disk of the server is almost
    full, and writes are refused.
  - **Over the storage limit** (amber), with the size and the limit: the site is over its storage limit and writes
    are not refused.
  - **Near the storage limit** (blue), with the size and the limit: the site is at 90% or more of its storage limit,
    and not over it.
  - Each notice of **Site pages** for the site or for every site, oldest first, that is not expired: blue for
    **Information**, amber for **Warning**. The message shows as text, not as HTML.
- A banner that is information has a **Hide** button. A warning or an error has none.
  - Hide removes the banner in that browser, on every page of the site, for 7 days. Then it shows again if it still applies.
  - Each level has a rank (information 2, warning 5, error 8). A banner can be hidden only if its rank is under 5.
  - The banners of the control pages have no Hide.
- A site does not show a notice for other sites. A site with no banner shows no strip.
- One package (`server/components/banner`) decides the banners of the control pages and of the site pages, and
  draws them.

### Site emails

- A site's page (Sites, then the site) has an action, **Email this site**, for an admin.
- The action never shows the address of the site. The API gives `email_verified_at` and no address.
- The action says why it is not available:
  - the server has no `RESEND_API_KEY` or no `RESEND_FROM`;
  - the site is not live;
  - the site has no verified email.
- An admin picks one email from a list and sends it, after a confirmation. There is no text to write.

  | Email | Subject |
  | --- | --- |
  | `archive` | Your Nighttroop site {subdomain} will be archived |
  | `storage` | Your Nighttroop site {subdomain} is over its storage limit |
  | `contact` | A question about your Nighttroop site {subdomain} |

- Each email has the URL of the site. Text sent with the request is not used.
- A sent email shows a toast and records a "Site emailed" event for the site, with the admin and the name of the email.
- Refused, with why:
  - 400: the server sends no email, the email is not one of the list, or Resend did not accept the email.
  - 404: the site is not live, has no email, or its email is not verified.
  - 429: the site was sent an email in the last 24 hours. An email that was not sent does not count.
- If the admin's client stops its request while the email is sent, the email is sent, and counts.
- A read-only admin does not see the action (403 from the API).

### Sent emails

- Sent Emails (user menu) lists the emails the server sent, newest first, 50 on a page, read from the Resend API:
  the verification links and the emails to sites.
  - If Resend has older emails, **Older** shows the page of the emails older than the last email of the page
    (`GET /sent-emails?after={id}`). The last page has no **Older**.
  - A page that is not the first has **Newest**, which shows the first page.
  - If `after` is not shaped as the ID of an email, the list is 404.
- Each email shows when it was sent, its subject, its status from Resend (example: `delivered`, `bounced`), its site
  and its address.
  - The site is a link to the site's page. It shows when a live site has that address as its email. If not, it shows `-`.
  - The address shows only the first letter of the name, the first letter of the domain, and the end of the domain
    (example: `s•••@e•••.com`). The page and the list API do not have the full address.
- An admin clicks **Show** to see the full address of one email. The server reads it from Resend
  (`GET /sent-emails/{id}/address`) and logs who asked, without the address.
- A read-only admin sees the list, with no Show (403 from the API).
- If the server has no `RESEND_API_KEY` or no `RESEND_FROM`, the page says the server sends no email, and the list
  is empty.
- If Resend does not answer, the list is refused (400). An email Resend does not have is 404.

### Rate limits

- Shows the limits in groups. Each group has a card with a title and one line that says what it protects:
  - **Server**: every request, and the control site's before signing in;
  - **Sign in**: sign ins for each username and IP, and requests to a site before signing in;
  - **Site creation**: new sites, from the server and from each IP;
  - **Site reads and writes**: each site's and identity's reads and writes, and a flagged site's writes;
  - **Site actions**: connector changes, identities created, downloads, printable reports, connector backfills,
    pushes, and the email links of all sites together.
- Each limit shows its env variables, its env default, and its rate and burst now.
- Under each limit are the limiter kinds that use it. Each kind shows:
  - what one is for (server, IP, site, identity, username or IP on a site), and its multiple of the limit if more
    than 1 (a site's reads and writes: "4× the limit");
  - rate a minute and burst now, and how many are kept;
  - a bar and a percent: the burst that the most used one spent;
  - how many would refuse now.
- The limiter kinds refresh every 10 seconds. A refresh does not change a value that an admin types.
- Highlights:
  - A limit that a control admin set shows "set here", and its env default is struck through.
  - A limiter kind is amber from half its burst spent, and red while any would refuse.
  - A group title shows "Nearly full" (amber) or "Refusing" (red) when one of its limiter kinds is amber or red.
- Reading spends nothing and names no site, identity or IP.
- A control admin can save a limit's new rate and burst.
  - All limiters of its kind (kept and new) use them immediately and after restarts.
  - The env default, or blank, goes back to the env value.
  - Refused: rate 0 or less, burst under 1.
  - Other control identities only see them.
- On a phone, the page is no wider than the window. Each group's table scrolls sideways in its card.
- A site's reads and writes have 4 times an identity's limit. Test: one identity spends all its own (for example, a
  day's backlog upload). A carer's carbs and AAPSClient's commands still go through.
- Over a site's or identity's limit: 429, with `Retry-After` the seconds until one is accepted, at least 1.
- If an identity is over its own limit, its request does not use the site's limit. The site's other apps get no 429.
- A site flagged for abuse also spends its flagged writes limit (`SITE_POST_FLAGGED_PER_MINUTE_LIMIT`). See
  [Abuse flag](#abuse-flag).

### Resource alerts

- Every 30 seconds, from 10 seconds after start, the server checks:
  - memory, of the container's limit (else the machine's);
  - space used on the DBs' disk;
  - the goroutines running;
  - the mean CPU, and how long it stayed at 100% of every core, sampled every 5 seconds.
- Every 5 minutes it measures each site's DB file and write-ahead log. DB size thus includes sync writes, and is at
  least its tables' sum.

| Alert | Env variable | Default |
| --- | --- | --- |
| Memory | `MEMORY_ALERT_PERCENT` | 60% or more |
| Disk | `DISK_ALERT_PERCENT` | 60% or more, never with `DISK_ALERT_FREE_GB` (100 GB) or more free |
| CPU | `CPU_PEGGED_ALERT_SECONDS` | 100% for 20 seconds or more |

- The banner shows an alert until a check finds it back under, with memory used and disk free in bytes of their
  totals (for example, "Disk high: 12.0 GB free of 954.0 GB."), and CPU seconds at 100%.
- Events: "Resource high" when over, "Resource recovered" when back under.
- When a check finds less than `DISK_REFUSE_FREE_MB` (256 MB) free on the DBs' disk, until one finds more:
  - The admin is paged (SMS) once, when it is first found.
  - No site is created through `POST /site` or `POST /api/v1/site`: 507, `Full: the server's disk is nearly full`.
  - Each site's writes that add data are refused, as for a site far over its storage limit, with the message
    `The server's disk is nearly full, so nothing more is stored until its admin frees space`, and its connectors
    store nothing. Deletes, settings and sign in still work.
- The last 3 days of checks are kept while the server runs, and reset at restart.
- The usage page graphs the CPU, memory, goroutines and DB disk of each check. Hovering a graph shows the check nearest
  the pointer, and how long ago it was.
- The usage page graphs mean CPU (100% a core), memory and DB disk used, each with a dashed line at its alert level.
- Each of CPU, memory, goroutines and DB disk is one block: its figure now and a note, then its graph.
- The server's uptime is beside the range toggles.
- The graphs show the last hour. Toggles above them show the **Last hour**, **Last day** or **Last 3 days**.
- The page refresh keeps the range. If the `resources` value in the URL is not known, the graphs show the last hour.

## Site

### Site creation and recovery

#### Create a site

- One click on the public home page creates a site, with no account.
- While the site is created, the **Create Site** button is disabled, so a second click does not create a second site.
- A new site gets its browser's time zone and language, and its country's units and formats.
- Limits:
  - Rate limited for each IP and for the server.
  - An IP over its own limit is refused without using the server's limit, so it cannot stop other IPs.
  - Refused when the server holds `MAX_SITES`.
  - If a control admin turns public site creation off, the home page says so in place of the offer, and creation is
    refused.
- A site never used is deleted after `DELETE_AFTER_INACTIVITY_MINS`.
- API (`POST /api/v1/site` on the public host, or `POST /site` with `Accept: application/json`):
  - `POST /api/v1/site` has the limits, the `timezone` and `language` query parameters, the statuses and the JSON
    of `POST /site`.
  - `POST /api/v1/site` always answers as to `Accept: application/json`, also for a form or a browser.
  - Returns the credentials, the site URL (`url`) and the phone's Nightscout URL (`pwd_ns_url`).
  - Every refusal is JSON with an `error` field:

    | Refusal | Status | `error` |
    |---|---|---|
    | Over the rate limit | 429, with `Retry-After` the seconds the page shows | `Too many requests` |
    | Server holds `MAX_SITES` | 429 | `Full: Too many sites` |
    | Public site creation off | 403 | `Creating sites is turned off` |

#### Welcome page

- After creation, `/welcome` opens on the new site's address and shows one time:
  - A heading "Your site is ready" ("Your site is recovered" after a recovery), above three numbered steps.
  - Site URL, site ID, admin password, the phone's Nightscout URL and backup key, one on each line. On a phone, each
    label is above its value.
  - A large button to copy all credentials for a password manager, also with the phone's and read only device's
    Nightscout tokens.
- The phone's token is not shown as text, only copied, also by its own button.
- Credentials:
  - Kept only in server memory, for 10 minutes.
  - Found by an ID after the page's `#`, which only the creating (or recovering) browser has. Never in a request
    address or log.
  - The page removes the ID from its address. Opened again (later, or on another site), it says they were shown and
    links to the recover page.
  - The page reads only the first 1024 bytes of its form. If the form is longer, the page says they were shown.

#### Admin sign in step

- A separate step: username, password, TOTP secret as a QR code and text, and a code check.
- The QR code and the code check are side by side on a laptop, and the QR code is above the check on a phone. The
  code's box has the label "Enter the 6 digit code from the app".
- The code check runs at the sixth digit, with no click, and changes nothing. A wrong code says so. A recovered site
  has the same check.
- The code check reads only the first 1024 bytes of its form. A longer form is a wrong code.
- **Sign In**:
  - Disabled until an authenticator code matches. Text under it says to check a code in step 2 first.
  - Opens the sign in page in a new tab, admin name filled in, so the credentials stay open.
- Buttons have the shape of **Copy all credentials**, not round pills.
- **Sign in with a passkey**, under **Sign In** and an "or" line, on a new or recovered site, with no authenticator app:
  - Adds an admin passkey on the site's address (fingerprint, face or PIN) and signs the admin in.
  - Only for the browser shown the credentials, for 15 minutes, one time. Its cookie sent again adds nothing once the
    admin has a passkey.
  - Later passkeys are added on My Account.
  - With no answer from the server, as while it restarts, it says "The server could not be reached. Try again in a few
    seconds." (every passkey button does), not the browser's own words, such as Safari's "Load failed".

#### Recover page

- The public **recover page** takes a site ID and backup key, then gives the admin a new password and TOTP, gives the
  site a new backup key, and removes the admin's passkeys (a lost device cannot sign in).
- The recover page ignores spaces and new lines around the site ID and the backup key, and capital letters in the
  site ID, as a pasted value can have them.
- The backup key box hides the key. The button in the box shows the key, and hides it again.
- A recovery disables every other admin identity of the site, so an admin that an attacker added cannot take the
  site back.
- If the admin `admin` is deleted, a recovery makes it again. It first deletes an identity of that name that is not an
  admin, so that identity cannot stop the recovery.
- A key works one time. A wrong key is refused with no reason.
- While the key is checked, the **Recover** button is disabled, so a second click does not send the used key again.
- Rate limited for each IP, and for each site from all IPs at a much higher limit.
- It opens `/welcome` on the site's address with the new credentials, as for a new site, less the phone and read only
  device tokens. These do not change, and the recover page never shows them.

### Common page parts

#### Page look

- Every page is a grey canvas. Each card, tile and table section is a flat white panel with a thin border.
- A row of range, period or order buttons is one joined control. The chosen button is filled.
- The control site's order buttons are after a sort icon.
- The public pages' boxes (credentials, recover form, notes) are the same panels.
- Each Add button beside a page title has a plus icon.
- The words under a page title, which say what the page shows, are small and grey, in lines of a width that is easy
  to read.

#### Static files

- Each page links its style and scripts, and each component's script, with the file's version:
  `/style_gen.css?v=<hash>`.
- If a request has the file's version, the browser keeps the file for a year and does not ask again.
- If a request has no version, or another one, the browser checks the file's `ETag` each time.

#### Graph script

- A site page loads ECharts only when it draws a graph: the summary's graph and the TDD report's chart.
- The first graph in a tab loads it. Each later graph uses it at once.
- A page with no graph, such as the sign in page or a data page, does not load it.

#### Footer and legal notes

- Every footer links (each in a new tab) to contact, terms of service, privacy policy and API docs.
- The footer's links have a dot between each. On a phone they wrap and have no dots, so no line starts with one.
- With `FEEDBACK_URL` set (a Google Form or GitHub issues), the footer links "feedback" and the home page asks for it
  under its features, each in a new tab. Unset, neither shows.
- Pages with estimated locations (events pages) also link DB-IP, whose free databases make the estimates.
- Terms of service and privacy policy name the operator, `OPERATOR_NAME`, link `SUPPORT_EMAIL`, and give the
  operator's governing law. Another operator's server never names T1DNZ or New Zealand.
- Production and staging do not start without `OPERATOR_NAME` and `SUPPORT_EMAIL`. Development and test default to
  T1DNZ and `nighttroop@t1d.nz`.
- Public pages (create, recover, terms, privacy) say above the footer: not a medical device, no medical advice, and
  data and alarms can be late, missing or wrong.

#### API docs

- `/api-docs`, on every host, shows `/openapi.json` with Redoc in the site's colours:
  - It shows only the `/api/...` endpoints: `POST /api/v1/site`, `GET /api/v1/notices` and the Nightscout API. The paths with no version are
    private and are not in the schema.
  - Menu and search of all endpoints, grouped Site, Notices and Nightscout, named by their summaries.
  - For each: sign in method, parameters, body, responses and samples.
  - A schema download link. No images from other hosts.
- Each endpoint's host on this server, in the docs and served schema:

  | Endpoints | Host |
  |---|---|
  | `POST /api/v1/site` | Public (`https://staging.nighttroop.nz`) |
  | `GET /api/v1/notices`, Nightscout API | `https://{site_id}.ns.staging.nighttroop.nz` |

- API versions:
  - A path under `/api/v1` on the public host is version 1 of the Nighttroop API. Its path, parameters and responses do
    not change in a way that breaks a client.
  - Version 1 has one endpoint, `POST /api/v1/site`. Each other `/api/v1` path on the public host is 404.
  - The paths with no version are for the pages and can change. The pages do not call `/api/v1`.
  - `/api/v1` on a site's Nightscout host is the Nightscout API and `GET /api/v1/notices`: `POST /api/v1/site` there
    creates no site.
  - A site's host has no `/api/v1`: `POST /api/v1/site` there creates no site.
  - Before the server is set up, `/api/v1` on the public host is 503, not a redirect to the setup page.
  - The schema's description gives these rules.

#### Layout

- No scroll on a laptop or phone: create site (with medical note and footer), site sign in and control sign in.
- Site sign in, control sign in and control setup: a white card centred on a grey page that fills the window, above the
  control site's footer.
- On a phone, all six TOTP boxes fit in their card, and shrink when it is narrower (site and control sign in).
- `MODE=staging`: a large banner on every page (public, site, control) says it is a test site, frequently wiped.
- Toasts: at the top of every page (site and control), newest on top. A fourth hides the oldest until it times out,
  so three at most take space and the newest always shows.
- If a button or form on a control page is refused, an error toast says why, without the API's "Bad or missing
  request body" text. The toast times out.
- Tab title: the page's name (`Glucose Readings · Nighttroop`), after a full load or a link or tab. With no title
  (sign in): `Nighttroop`.

### Navigation

#### Header and hubs

- The logo and home icon open the summary (`/`). Data and Reports open their hub's first page. No Summary or Settings
  link.
- The shown page's hub is marked, and the home icon on the summary, after a full load or a link or tab.

| Hub | From | Tabs |
|---|---|---|
| Data | Header | Side groups: **Readings & treatments** (Review, Glucose Readings, Insulin Doses, Food Intakes, Temp Targets, Temp Basals, Profile Switches), **Events** (Activities, Notifications, Event Groups), **Devices** (Device Status), **Presets** (Food Presets, Profiles, Loop Settings), **Storage** (Cold Storage, Alarm Events, Workflows, admins) |
| Reports | Header | Summaries (first), Overview, AGP, TDD, Interventions |
| Settings | User menu | Side groups: **This site** (General, Connectors, Alarms, Usage), **People & devices** (Users & Devices, also another identity's settings), **Push** (Push Devices, Push Credentials) |
| Connectors | User menu | The Settings side groups (`/settings/connectors`) |
| Alarms | User menu | The Settings side groups (`/settings/alarms`) |
| Usage | User menu | The Settings side groups (`/usage`) |
| Logs & Events | User menu | A row: Events (first), Errors, Logs |

- The shown page's tab is marked. Each tab keeps its URL, so links, back and forward work.
- General, Connectors, Alarms and Usage show the same side groups, so each page the site is set up on is one click
  from the others. The user menu still opens each, and marks the one shown.

#### User menu and access

- User menu, with no scroll on a computer: who is signed in, My Account, Getting Started, Settings, Connectors
  (admins), Alarms, Logs & Events, Usage (admins), Sign out. Each has its icon and is marked when its page shows.
- Only tabs and items the identity can open show. A non-admin has no Users & Devices or Push Credentials tab, and no
  Connectors, Logs & Events or Usage item, and no Cold Storage, Alarm Events or Workflows tab.

#### Not found page

- An address the site has nothing at shows **Not found** and the address, as "There is no page at /data/nope".
- An address outside a section, as `/data` or `/account`, shows the same page.
- If the person is not signed in, an address the site has nothing at opens the sign in page.
- It says that the search at the top of the page finds any page by name, and links to the summary, Data, Reports and
  Getting Started.

#### Page search

- The header search finds pages as typed, in any case, by:
  - Name, group or hub.
  - Headings and words on the page, shown beside its name: "Nightscout" or "Dexcom" finds Connectors, "low" Alarms
    (Low Alarm), "timezone" General settings.
  - Other names: "BGL" or "blood sugar" finds Glucose Readings, "bolus" Insulin Doses, "carbs" Food Intakes and Food
    Presets, "exercise" Activities.
  - Words a new user looks for: "token", "password" or "invite" finds Users & Devices, "mmol" or "preferences" General
    settings, "share" or "pull" Connectors, "snooze" Alarms, "pump" Device Status.
- Results show under their hub (Data, Reports, Settings, Connectors, Alarms, Logs & Events, Usage), only pages the
  identity can open, or "No pages match" with a link to Getting Started, which says where things are.
- Arrows move, Enter or a click opens, Escape closes. Ctrl+K (⌘K on a Mac) goes to the search from all pages.

#### Phone layout and history

- On a phone:
  - Hub links and search are icons. The search opens a box across the page.
  - Each hub's tabs are one row above the page that scrolls sideways, with the tab of the page shown in view.
  - No page gets wider.
  - If a table with no rows is wider than its card, its "no rows" text is in the card. Read it with no scroll
    sideways.
  - In a window narrower than 360 px, the header shows the logo with no name beside it. Screen readers still read
    the name.
  - In a window 320 px wide, the narrowest phone's, the header and the pages fit, with no scroll sideways. The two
    reset buttons of Settings wrap.
  - The user menu is unchanged.
- Links and buttons that replace the page (tabs, pagers, filters) keep its URL, so back returns.
- Quick clicks show the last one clicked.
- A box that has focus keeps its value when the page changes, for example a date picked or a search sent with Enter.

### Summary

#### Contents

- The home page: latest glucose and its age, the loop's IOB and COB, treatments, and each device's latest status.
- The latest glucose is the newest CGM reading (`sgv`) and its arrow. A newer finger stick does not replace it: it
  shows under it ("Meter 6.2 mmol/L, 1 minute ago").
  - If there is no CGM reading in the hours, the newest finger stick shows.
  - `GET /summary` gives it as `current_glucose`. Its `diff_per_5m` is from the CGM reading before it.
  - Finger sticks stay in `glucose_readings` and the graph.
  - A treatment's glucose (`reading_type` `treatment`) is a meter reading, also with no `glucoseType` (an AAPS Bolus
    Wizard). It is never the latest CGM reading, and the alarms do not read it.
- The devices are under a **Devices** title with a link to the Device Status page. With no device, neither shows.
- If a device's pump is suspended, its card shows an amber **Suspended** badge. `GET /summary` gives `pump_state`
  `suspended` in `device_statuses` and `loop`.
- In a wide window, the latest glucose is beside the two rows of tiles. On a phone it is above them.
- Under the graph, **Insulin and carbs** lists doses and meals' carbs, newest first, with age, in Insulin and Carbs
  columns. Beside it, **Other treatments** lists temp targets and temp basals.
  - On a phone, each treatment's detail is on a line of its own, under when it was and its name.
- A suspended pump (`PUMP_SUSPEND`) shows in **Other treatments** as **Suspended**, "Pump suspended until it
  resumes". After the pump resumes, it shows "Pump suspended for" its minutes.
- A temp target of no duration, as AAPS and T1D Carer send to cancel one, shows in **Other treatments** as
  **Temp Target**, "Cancelled", not its range for 0 minutes.
- A temp basal shows in **Other treatments** with its U/hr rate at its start. For a percent, this is the percent of
  the scheduled basal at its start.
- SMBs (the doses a loop gave, saved as `automatic`) are marked SMB.
- A dose of basal insulin, as long acting insulin injected, says "basal" after its units ("14 U basal"), in the table
  and on the graph.
- A combo bolus shows its dose given at once, then its extended dose and its time ("1.2 U + 1.8 U over 2 h").
  - If no dose is given at once, it shows only the extended dose and its time ("2 U over 2 h").
  - If the extended dose has no time, it shows the total dose, as it is given at once.
- Carbs given over a time, as AAPS's extended carbs (a Carb Correction with a duration), show their time too ("10 g
  over 2 h"). The summary's food intake has it as `duration_minutes`.
- Links: latest glucose to all readings; each other treatment's kind (Temp Basal) to its page; with no readings in its
  time, to Connectors.

#### Glucose graph

- Glucose, carbs and insulin on one grid, in a panel titled **Glucose and treatments**. Range buttons, after a clock
  icon: 6 hours (default), 24 hours, 48 hours, 72 hours.
- `?hours=` sets the hours. More than 72 is 72: a week was slow to read and too much to see.
  - `GET /data/clean_glucose?hours=` has the same limit.
- Axis always 0 to 16 mmol/L (288 mg/dL), marked each quarter. A reading above 16 shows past the top, with no stretch;
  its tooltip gives the real value.
- Drawn:
  - Urgent range with the range shaded across it; low and high dashed.
  - Targets in force shaded over them, edged by darker low and high target lines that step as they change.
  - Readings as dots coloured low, in range or high, joined by a thin line broken at gaps over 15 minutes.
  - Basal in force along the bottom, its highest rate 3 mmol/L up, labelled right. A profile with no timezone has its
    schedules read in the site's, for all viewers.
  - Carbs as labelled up triangles above insulin as labelled down triangles; on overlap the latest label stays. SMBs
    smaller, fainter, unlabelled.
  - A combo or extended bolus's label has its extended part, as in Insulin and carbs ("2U over 2 h"). A faint line
    below its triangle shows the time of the extended part.
  - If a label goes past the right edge, it shows left of its triangle.
- Legend, as drawn: insulin and SMB (down), carbs (up), basal (outlined area), target (line).
- On a phone: fewer times on the time axis, and the legend below them, so no time or legend item covers another.
- Pointing shows the time, nearest reading within 5 minutes and its time, basal and targets in force, and treatments
  within 5 minutes.
- Each minute's targets and basal: a temp target or temp basal, else the profile switch, else the default profile in
  force.
  - One from before the summary's hours counts.
  - When a temp or timed switch ends, the one under it returns.
  - A switch sent by name (no `profileJson`) uses the profile of that name in the profile store, with its shift and
    percentage.
  - A temp basal kept as a multiplier is that multiplier of the scheduled basal each minute. So it changes when a
    schedule block starts or a switch starts or ends.
  - A temp basal kept as a rate keeps its rate.
  - A temp basal kept as a multiplier, with no profile in force, gives no basal.

#### Alarm periods

- One thin bar below the times of the graph's axis shows the alarm periods of the graph's time.
  - The period of an alarm that is on is a time that the alarm check found the alarm active. It is from the alarm
    transitions of the signed in identity. See "Alarm transitions".
  - Thus readings that arrive late, after the time that they are of, do not make a period of an alarm that is on.
  - If the workflow DB is empty after a deploy, the alarms that are on have no periods before it.
  - The period of an alarm that is off is a time that its condition was true, with the settings of the identity now.
  - A part of the bar is below its time on the graph, on a laptop and on a phone.
  - If no condition was true, the bar does not show.
  - The device battery alarm with no device is not on the bar.
- The bar shows one alarm at each time: the most important alarm whose condition was true then.
  - An alarm that is on is more important than an alarm that is off.
  - Then the order is that of the alarm banner: urgent low, low, low predicted, urgent high, high, rising fast,
    dropping fast, no data, device battery.
- Each alarm has its colour: the lows red, the highs amber, a fast change blue, no data grey, the device battery
  dark blue.
- An alarm that is on is solid. An alarm that is off is outlined: this is when it would have been active.
- Pointing at the bar shows the graph's tooltip for that time, the same as pointing at the graph above it.
- The tooltip of a time lists each alarm whose condition was true then, the most important first: its colour, its
  name, how long the period was, and its start and end. For an alarm that is off, "(off)" follows the name.
  - An alarm that the bar does not show at that time, because a more important alarm is over it, is in the tooltip.
- A part of a period is quiet while the alarm check had the alarm `quiet`: the louder alarm that quiets it was active.
  - The rule is that of the alarm check: the urgent low quiets the low, the low quiets the low predicted, and the
    urgent high quiets the high.
  - An alarm that is off is not quiet, and quiets no alarm.
  - At a time in a quiet part, the alarm's line in the tooltip has a lighter colour, and ends with the start and end
    of that part and the louder alarm's name, as ", quiet 14:05–14:20 (Urgent low)".
  - The bar does not change: the louder alarm is over the quiet part.
- A part of a period is snoozed while the alarm check had the alarm `snoozed` for the signed in identity.
  - It starts at the first check after the identity snoozed the alarm. It ends when the snooze ends, when the period
    ends, or when the alarm becomes quiet.
  - The snooze of one identity does not show for another identity.
  - On the bar, a snoozed part is a part of its own, in the alarm's colour made lighter.
  - At a time in a snoozed part, the alarm's line in the tooltip has a lighter colour, and ends with the start and end
    of that part, as ", snoozed 23:52–00:22".
- A part of the bar is at least 3 pixels wide. A part that starts at the end of the bar shows at its end.
- Pointing at a part of the bar shows the tooltip of a time in that part.
- The bar has no key. A click on a part of the bar opens the Alarms page at that alarm.
- There is a space between the bar and the graph's legend, and between the items of the legend.
- The periods use the alarm settings in effect for the signed in identity, as they are now.
- A period is when the alarm's rule was true. A snooze and a repeat do not change it. The summary does not show the
  repeats.
- `GET /summary` gives them as `alarm_periods`: for each alarm its `type`, `urgent`, `enabled`, and `periods` with
  `from` and `to` in milliseconds.
  - Each period has `quiet`: its quiet parts, each with `from`, `to`, and `by`, the `type` of the louder alarm.
  - Each period has `snoozed`: its snoozed parts, each with `from` and `to`.
- The summary reads the snooze transitions one time for all the alarms: those of the identity, from 24 hours, the
  longest snooze, before its start.
- The summary reads the readings and device statuses for the periods one time each, and only if a rule uses them.

#### Periods and time in range

- Today, yesterday, last week, last month: time in range, total daily dose, last sensor and site change.
  - A tile shows a line for yesterday, last week, last fortnight or last month only when that time has data.
  - No data: "–" for time in range and daily dose, not 0. No insulin: 0 U.
  - Total daily dose: a combo bolus adds its dose given at once immediately. Its extended dose adds as it is given,
    by the share of its minutes that are complete.
  - A dose of basal insulin (long acting insulin injected, `is_basal_insulin`) is in the total daily dose as basal,
    not as a bolus.
- Time in range, on the summary, Summaries page, overviews, AGP reports and readings' glucose days: whole percent,
  "<1%" above 0 that rounds to 0, "–" for none.

#### Glucose colour, age and live updates

- Alarm settings set readings' colour and label: low, in range, high.
- High text is darker amber than the graph's.
- Latest glucose older than the no data alarm's minutes (default 20) is grey, with an amber badge ("No reading for 45
  min").
  - An open summary changes when it becomes old, with no data change or reload.
  - It reads the summary one time then, not every few seconds.
  - Under the old reading, an admin sees "Readings stopped. See why on:" with links to Connectors, Users & Devices
    and Errors.
  - An identity that is not an admin sees "Readings stopped. Tell an admin of this site." with no links.
- Ages in words, nearest hour after one hour: "45 minutes ago", "2 days 1 hour ago".
- In Insulin and carbs, an intake more than 10 minutes ahead says how long until it: "in 58 minutes".
  - Example: the carbs Trio expects from fat and protein.
  - One less ahead, as from a phone's clock running fast, is "just now".
- Tiles and devices show units smaller and grey beside numbers.
- Live updates:
  - New data shows live.
  - The page catches up after the background.
  - "● Live" shows beside the title.
  - Going to another page closes them (the alarms') with no browser console error.
  - Connected up to one hour, not cut by the 30 second request timeout, so an open summary is not read every 30
    seconds.

### Reports

#### Common report rules

- In range is green, not the glucose pages' brand colour: time in range bar, best day, and AGP percentiles and median
  within range.
- Days, weeks and months are the site's: from midnight, dated, listed and linked in its timezone, for all viewers.
- Quick clicks on tabs, periods and arrows show the last one, logging no error for replaced pages.
- A report named by its initials says what they are beside its name: AGP is Ambulatory Glucose Profile, and TDD is
  Total Daily Dose, each with a few words on what it shows.

| Report | Path | Default |
|---|---|---|
| Summaries | `/reports`, `/reports/summaries`; `?month=2026-10` | This month |
| Overview | `/reports/overview`; `/reports/overview/{period}-{date}` | 7 days to yesterday |
| AGP | `/reports/agp`; `/reports/agp/{period}-{date}` | 7 days to yesterday |
| TDD | `/reports/tdd`; `?end=` last day (`2026-01-31`) | 30 days to today, today so far |
| Printable report | `/reports/print` | This month so far and 3 before, each with data |

#### Overview and AGP periods

- Any day, week, fortnight or month back one year. Other overview IDs are not found.
  - Day and month: the one with the date.
  - Week and fortnight: the 7 or 14 days to the date, not a summary's calendar week or fortnight.
  - A week or fortnight to today includes today so far.
- Day, Week, Fortnight, Month buttons: that kind ending on the report's last day, or today.
- ‹ and › beside the dates (Previous and Next for a screen reader): the report before and after.
  - For a week or fortnight: 7 or 14 days before or after, or to today when fewer are over.
  - Disabled past today and one year ago.
- Back and forward move between reports.
  - A reload after the rebuild removes the notice.
- Under average glucose, GMI, coefficient of variation, time CGM active and time in range: ▲ or ▼ with the amount, or
  "No change", from the previous report.
  - The previous report: the previous 7 or 14 days, the day before, or the previous month.
  - Nothing when either has no value (no data, or over one year ago).

#### Overview

- Glucose: average and standard deviation (settings' units), GMI, coefficient of variation. Each "–" with no readings.
- Time in range: stacked bar of very high (above 250 mg/dL) on top, high, in range, low, very low (below 54 mg/dL),
  each percent beside it ("<1%" under one half), target range below.
- Sensor usage: days with data of days so far (6/9), percent of time the CGM read, meter readings a day.
- Cautions (international consensus on CGM metrics):
  - Under GMI, with under 14 days of data: reliable from 14 days.
  - Under time CGM active, under 70%: numbers may not be typical.
- Best day (week, fortnight, month; none on a day's):
  - Whole day with most time in range; on a tie, the later. Only from days the CGM read 70% or more, if any. Not today.
  - A small glucose graph opens that day's overview.
- Daily pattern, days averaged into one from midnight:
  - A bar each 15 minutes, 25th to 75th percentile, parts above range high and below range low coloured, a dot at the
    mean.
  - Range bounds as labelled lines. Hours in the settings' time format.
  - A day's overview uses the 7 days to it.
  - With no glucose, it says so, and that a day's readings show the day after.
- Daily dose and daily carbs, linking the TDD report of the month to its last day. Under them, a bar of basal and
  boluses, each with units and percent.

#### AGP report

- Says which days it covers.
- Time in ranges against type 1 and type 2 goals: a stacked bar with each percent, the target range, and very high and
  very low bounds (settings' units). Goals:
  - Very high <5%; with high, bracketed with their total, <25%.
  - In range >70%.
  - Very low <1%; with low, bracketed with their total, <4%.

- Metrics against goals: average glucose (under 154 mg/dL), GMI (<7%), coefficient of variation (≤36%), time CGM
  active (>70%). Also days with data, daily dose, daily carbs. Each "–" with no days with data.
- AGP over a day from midnight:
  - Shaded 5th–95th and 25th–75th percentiles, median line, high colour above range, low colour below.
  - Very low, range low and high, very high and top marked with values.
  - Percentiles named at line ends, kept apart when close. Hours in the settings' time format.
  - A day's report draws its glucose over the AGP of the 7 days to it.
  - With no glucose, it says so, and that reports use whole days, so a day's readings show the day after. The
    summaries' empty tables say the same.
- Tooltip:
  - On point, tap, or focus and arrow keys (Home and End: first and last).
  - Beside that time, or the nearest with glucose: the time (settings' format) and each percentile, 95% to 5%, in the
    site's units, also marked on the graph.
  - Closes when the pointer leaves or focus goes. A note under the legend explains it.
- Daily glucose profiles: a calendar under weekdays (a month from the site's week start day, a week or fortnight from
  its first day). Each day shows glucose from midnight over the shaded range, coloured above and below, and opens its
  AGP report. A day's report has only its own.

#### Summaries page

- One month: this month, or `?month=2026-10`.
- Tables, longest first: months of its year, fortnights and weeks with a day in it, its days.
  - Each is built when the page is read (see Days built when read). A day, week, fortnight or month shows when it
    is over and has a day with data.
  - Columns: days with data, time below range (low, very low), time in range, time above range (high, very high), daily
    dose, daily carbs.
  - Newest first, each opening its AGP report.
  - A past month's empty table says none in that month (or year, for months).
- Arrows beside the month: before (to one year ago) and after (to this month). Other months are refused.
- **Printable report** opens `/reports/print` in a new tab.

#### Days built when read

The reports (overview, AGP, TDD, print), the summary's yesterday, last week, last fortnight and last month,
`/data/summary-daily` and `/data/summary-periods` build each day when they read it. The server keeps no summary.

- A day that ended before the UTC day before today is built from its cold days (see Packaging of old days).
  - Its mean, SD and times in range are of the CGM value of each 5 minutes.
  - Its glucose line has no meter reading. Its `meter_readings` counts them, and each treatment's glucose, as a day
    built from rows does.
- A later day, and today so far, are built from the site's rows.
- If a day has data written since the site was last packaged, the day is built from the site's rows. Thus a day
  shows a backfill, an edit or a delete at once.
  - Unless `RETENTION_DELETE_ROWS` is `false`, this applies only to the days of `RETENTION_HOT_DAYS`.
- A day is from midnight in the site's time zone. A new time zone, or a new week start day, shows at once.
- A day with no data is not one of the days. `GET /data/summary-daily/{date}` gives 404 for it, and for an id that is
  not a date.
- `GET /data/summary-daily` gives the days from today back to the first day with data, newest first. `limit` and
  `skip` count dates.
- `/data/summary-daily` has no `POST` and no `DELETE` (405). A day is not kept, so there is none to make or delete.
- A record deleted for good (Nightscout API), or changed through the site API, can leave no row that says its day
  changed.
  - The server marks the cold days of that day when it writes the change.
  - A report builds a marked day from the site's rows.
  - The next package run packages the marked days again and clears the marks.
  - Unless `RETENTION_DELETE_ROWS` is `false`, this applies only to the days of `RETENTION_HOT_DAYS`.

#### TDD report

- Says which days it covers, dated in the site's timezone.
- ‹ and ›: the 30 days before and after.
  - › is disabled for the latest month, ‹ past one year ago.
  - A last day after today, or over one year before yesterday, is refused.
  - Back and forward work.
- Chart: a bar of each day's total daily dose, oldest first, on an axis of every day, a few pixels apart.
  - A dose's extended part counts in each day by the share of its minutes in that day. Today has only the part given until now.
  - Basal (gold) under boluses, with a legend.
  - No insulin: no bar, not counted.
  - Hover: date and basal or boluses in U.
  - Today's bar is paler, "so far" on its right and in its tooltip date.
- Statistics: days before today with insulin, and their mean, lowest and highest daily dose.
  - Today is left out (not over).
  - Says so when none have insulin.
- Table under the bars: every day, newest first, basal, boluses and total in U.
  - A day with no insulin shows "–".
  - Today is marked "so far", with or without insulin.
- Note under the bars:
  - Basal is estimated from the basal rate in force each minute (scheduled or temp basal). The rest is boluses.
  - A dose of basal insulin is basal too.
  - With today in it: today (paler, so far) is left out of the days with insulin and their daily dose, lowest and
    highest.


#### Interventions report

- Interventions is a tab of the Reports hub (`/reports/interventions`). An identity that can read insulin doses can
  open it.
- It is laid out as the AGP report is, in the site's timezone:
  - **Fortnight** and **Month** buttons choose the period, ending on the shown period's last day. It has no **Day**
    or **Week**: they have too few interventions to show where they come back.
  - Arrows either side of its dates open the period before and after. If the period ends today, the next arrow is
    disabled.
  - With no period chosen (`/reports/interventions`), it shows the fortnight to today, so far.
  - A period opens at `/reports/interventions/{period}-{date}`, as `fortnight-2026-01-31`, from today back a year. A
    `day` or `week` period is 404.
- An intervention is a record of the Review page's kinds with the reason `low`, `prevent-low`, `high` or
  `prevent-high`. A temp target, an override or a profile switch with an app's reason of one of them, such as AAPS
  `Hypo`, is an intervention also.
- A record with no reason is not counted. "Records with no reason" shows how many the period has, with a link to
  the Review page.
- An alarm that started and a snooze are each counted beside the interventions. A person must act on each of them.
  - The alarms are the alarm transitions of the signed in identity with the reason `rule` to a state that is not
    `inactive`. The snoozes are its `snoozed` snooze transitions. See "Alarm transitions".
  - A transition is kept for 90 days. Thus a period that starts more than 90 days ago counts fewer alarms and snoozes.
  - An alarm of each type is counted, on the day and in the hour that it started. A repeat is not counted.
  - The alarms and snoozes of one identity do not show for another identity.
  - They are not in **Where interventions come back** or **Each intervention**.
- **Interventions and time in range** shows, as the AGP report's metrics:
  - First, how hard the period was: the interventions, alarms and snoozes for each day. Below it is the day with the
    most of them. Example: "The most in a day: 4, on Thu 3 Dec". If no day has one, it shows no day.
  - The interventions against a low for each day, and those against a high, each with how many in all.
  - "Your alarms, a day" and "Your snoozes, a day", each with how many in all.
  - The period's time in range, against its goal of >70%.
- The charts use the AGP graph's colours: against a low in its tint below the range, against a high in its tint
  above the range, and time in range in its in range green. A place has an edge of its side's tint. The alarms are
  indigo and the snoozes are grey.
  - Pointing at a bar or a day shows a tooltip of its numbers. Tapping an item of a chart's key hides or shows it.
- **Time of day** is a chart of the 24 hours of the day. Each hour has a bar of the interventions against a low, a
  bar of those against a high, a bar of the alarms and a bar of the snoozes, of all the days.
  - Lines show what the profiles had in force at the start of each hour on the period's last day: the basal (U/hr)
    and the low target. A profile switch's percent scales the basal.
  - Each line has its own axis. Only the basal line shows at first; tapping its key shows the low target.
  - The basal axis, on the right, shows each rate whole with its unit, as `0.8 U/hr`. No rate is cut off.
- **Sensitivity and carb ratio** is a chart under **Time of day**, of the same 24 hours on the period's last day:
  - The sensitivity is a line on the left axis, in the settings' glucose units for each U.
  - The carb ratio is a line on the right axis, in g for each U.
  - Both lines show at first. Each axis has the colour of its line. A profile switch's percent divides both.
  - Pointing at an hour shows a tooltip of both. An hour with no profile in force has a gap.
  - With no sensitivity and no carb ratio, it says "No profile had a sensitivity or a carb ratio in force."
- **Where interventions come back** shows the places of the day where interventions came back, before **Each day**:
  - A place is hours in a row where interventions against one side were on 2 or more days. It can go past midnight.
  - Places against a low come first, then against a high. Each side has at most 4 places, the most days first.
  - Each place shows its hours and side, how many interventions on how many days, and:
    - **At them**: the median glucose, IOB and COB; how many were while glucose fell or rose; how many had a meal
      in the 4 hours before; and how many had an intervention against the other side in the 6 hours before.
    - **Profile then**: the lowest to the highest basal, sensitivity, carb ratio and target that the profiles had in
      force at its interventions.
  - The page shows these as facts. It does not recommend a change to the profile.
  - With no places, it says "No hour of the day had interventions against the same side on 2 or more days."
- **Each day** is a chart of each day to today: a bar of its interventions against a low, one against a high, one of
  its alarms and one of its snoozes, and its time in range as a line on a percent axis. Tapping a day opens the AGP
  report of that day.
- **Each intervention** lists them, newest first: the time, Low or High, the record, the glucose reading, IOB and
  COB of its time, and the intervention before it if that was 6 hours or less before. Example: "High, 3 h before".
  If a meal was 4 hours or less before it, that shows also. Example: "Meal, 2 h before".
  - SugarQL rules say if an intervention is 6 hours or less after the one before it (`ChainRules`, `docs/sugarql.md`).
- With no interventions, the page says "No interventions in this period."
- If the server deletes rows, a period older than the hot days is made from its cold days. It shows the same
  interventions, with the same glucose, fall and IOB, as it did while the rows were there.
  - The records and their reasons are from the days' events. The glucose and the IOB and COB are from their series.
  - A record that still has a row, deleted or not, is read from its row only.
  - IOB and COB older than 7 days are always from the cold days, as device statuses are deleted after 7 days.
- API: `GET /reports/interventions` and `GET /reports/interventions/{id}` return `period`, `start`, `end`,
  `time_in_range`, `low`, `high`, `unsorted`, `alarms`, `snoozes`, `days`, `hours`, `places` and `items`. Each day
  and each hour has its `alarms` and `snoozes`. Each hour and each item has the `profile` in force then, and each
  item has `meal_minutes`. A period id that is not one is 404.

#### Printable report

- This month so far and 3 months before, newest first; each month's overview and AGP report on its own sheet.
  - A month with no data has no sheets. The page numbers count only the sheets shown.
  - If no month has data, the page says there is nothing to print.
- If a month has data, the last sheet is the Interventions report of the fortnight to today: its figures, and the
  **Time of day**, **Sensitivity and carb ratio** and **Each day** charts. It does not have **Where interventions come back**, **Each intervention**
  or the link to the Review page, and a day of its chart opens nothing.
- A clinician sees interventions only on this sheet.
- No site header, links or period buttons.
- Each page, laid out as Dexcom Clarity's:
  - Report name large, over its number of days and first and last day (this month to today).
  - On the first day of a month, this month's pages say "1 day" and that day one time, not "1 days". The Overview
    and AGP reports say "this day", not "these 1 days".
  - "Generated by Nighttroop" with a small logo, right.
  - The report flat under ruled headings.
  - Foot: "Nighttroop", page number ("1 of 9"), date and time generated in the site's timezone.
- Screen: white A4 sheets on grey, under a **Print** button.
- Printed: one A4 page each, in colour, no grey or **Print** button, no section split.
- 5 a minute for each site, burst 10, then told to wait.
- A page for people: a JSON request is not found.

### Getting started

- No glucose for over a month, or ever: a setup guide replaces the summary, until readings arrive and show live.
- The guide says to do the steps in order. The steps are in one column, numbered 1, 2, 3 in that order.
  - A line joins each step's number to the next one.
  - The first step has a **Start here** mark. The email step has an **Optional** mark.
  - On a wide screen, a step's buttons are on its right. On a phone, they are below its text.
- Each step opens its page:
  - Admin: get glucose in (the Nightscout URL for AAPS, Trio or xDrip+, or a Dexcom, LibreLinkUp or Nightscout sync).
    - The Nightscout URL has a button that copies it.
    - **Add your phone** opens Users & Devices with the Add Device modal open. A later visit to that page does not
      open the modal.
    - **Set up a connector** opens Connectors.
  - Admin: add people and devices.
  - All users: settings and alarms.
- Non-admins see that the admin sets up data and users.
- In the user menu ("Getting Started"), and on My Account, which explains and opens it.
- The guide ends with **Where things are**, each place a link to it:
  - Data: readings, treatments, and food and profile presets.
  - Reports: summaries, the overview, AGP and TDD.
  - My Account, in the user menu with settings, alarms, logs and events.
  - The search, which finds any page by name or by a word on it.

### Data

#### Data pages and tables

- A table for each kind, newest first and paged: add, view, edit, delete.
- Each data page says, under its title, what its kind of record is, before how to use the table. For example, a temp
  target is a glucose target set for a time in place of the profile's target.
- Add (the main action): right of the title, below it on a phone. Same on presets and push credentials.
- An empty table of glucose readings, insulin doses, food intakes, temp basals, temp targets, profile switches,
  activities, notifications or event groups says that a new site has nothing until an app or a connector sends it,
  with a link to Getting Started. A table with a row does not.
- The device status page with no device says the same, under "No device has reported in the last week."
- Each main button has an icon before its words: save, add, delete, reset, backfill, filter and print.
- On a phone, a wide table scrolls sideways in its card, not the page. Cells do not wrap (a time, or a value and
  unit, stays together), except notes.
- Every table is close set: small headings on a grey band, and each row as tall as its text or its button.
- A table has no border of its own. Its panel is its frame.
- A row that opens its details has a pointer, and the accent colour while pointed at or focused. Other rows, and the
  headings, do not change.
- Add or delete updates the "Showing" count without a reload. Deleting the last record shows the empty table.
- An empty table says so in its middle, under an icon. This is the same on every table.

#### Confirmation dialogs

- Each delete asks first. All confirmations (site and control) are dialogs in the site's style, not the browser's.
- Question, Cancel, and red Delete (also for the site), red Remove (a passkey), red Reset password or Reset TOTP (a
  site identity's reset), or Continue (others).
- Cancel, Escape, or a click outside does nothing. Details that are open under the dialog stay open.

#### Paging and record counts

- 50 records a page.
- The data pages page by date, with no limit to how far back. These pages are glucose readings, insulin doses, food
  intakes, temp basals, temp targets, profile switches, activities, notifications, event groups and a device's
  statuses:
  - Older shows the records older than the last record on the page. It shows while the page is full.
  - Older stays at the right of the table, in the same place on each page.
  - The date box shows the records on or before that day, in the site's timezone. It keeps the day it shows.
  - Records at the same time show one time each, in the order of their IDs.
  - Newest goes back to the first page. A page by date shows no "Showing" count.
  - The glucose readings page shows the last days above the table only on its first page.
  - A device's statuses stay on that device.
- Other pages show Next while there are more. Their last page starts at record 32001, also for one further back.
- A top box, for all pages:
  - The count ("1 temp target", "2 temp targets"). A device's history counts only that device's statuses.
  - Earliest and latest days, without times, with how long ago: "Today", "Yesterday",
    "Sun 8 Nov" (this year), "8 Nov 2025" (earlier).
  - No records: 0, and a dash for each day.
  - If a record is added, edited or deleted on its data page, the box changes with it, with no reload. A device's
    history changes at the next load.
  - Phone: the three figures stay side by side.
- Site API search gives the same:

  | Field | Rule |
  | --- | --- |
  | `items` | the records |
  | `skip` | at most 32000; negative becomes 0 |
  | `limit` | default 50; at most 1000 |
  | `before` | a time in ms: the records older than it, for the data kinds and a device's statuses |
  | `before_id` | with `before`, the ID of a record at that time: the records at that time with a lower ID are also older |
  | `before_date` | a day, `2026-11-01`, in the settings' timezone: the records on or before it. It replaces `before` |
  | `total`, `earliest_at`, `latest_at` | for these data kinds |

#### Data kinds

- **Glucose**: CGM and meter readings with trend arrows, in the settings' units (mmol/L or mg/dL).
  - Lows and highs: the summary's colours, and L or H. Screen readers read "Low" or "High".
  - Add: type (Meter or Sensor), trend as arrow and name (`↗ FortyFiveUp`), as in table and details.
  - The type of a Nightscout treatment's glucose is **Treatment** (`reading_type` `treatment`). Add does not offer it,
    and `POST /data/glucose` with it returns 400.
  - If the time of a reading is more than 15 minutes after now, Add and `POST /data/glucose` refuse it (400).
  - Above page one: small graphs of the last 10 days, from the first day with data, same scale, oldest first, each
    with the range shaded and time in range.
    - The last is today so far, from clean readings.
    - Title: "Last N days", or "Today" on a new site's first day.
  - Each data page of records that are packaged (not Device Status) says, under its totals, that only the last
    `RETENTION_HOT_DAYS` days are listed, with a link to Reports. It does not say so if `RETENTION_DELETE_ROWS` is
    `false`.
  - A day with no readings shows "No readings" in place of its graph, and no time in range.
  - Click a day to open its AGP report. A note under the title says so.
- **Insulin doses**
  - Dose: the units given at once.
    - A combo or extended bolus also has an extended dose (U) and the minutes it is given over.
    - Its row and the title of its details show the dose as the summary does ("4 + 2 over 2 h", "4 U + 2 U over 2 h").
      An extended bolus does not show as 0, and a dose of 1 shows "1 U".
    - A dose of 0 is refused, except when it has an extended dose.
  - `automatic`: if a loop gave it.
    - `true`/`false` as Loop uploaded, `null` if the app does not tell.
    - An SMB is saved as `true`: AAPS's bolus of the `type` `SMB` (in any case), and Trio's and iAPS's `SMB`
      treatment. The Nightscout API then returns it with `automatic` `true`.
    - Site API returns it, ignores it on create or update. If a dose is created or updated with the type `SMB`, it is
      saved as `true`.
  - `is_basal_insulin`: if it is basal insulin, as long acting insulin injected.
    - `true`/`false` as AAPS uploaded, `true` for Juggluco's Long-Acting, `null` if the app does not tell.
    - Site API returns it, ignores it on create or update.
- **Food intakes**
- **Temp basals**: a `rate` in U/hr or a `multiplier` of the scheduled basal (0 for a zero temp), not both. The
  other is `null`.
  - The page shows the U/hr and the Basal (%) at its start.
    - It finds the one not kept from the scheduled basal then.
    - With no profile then, it shows `-`.
  - `scheduled_basal`: the profile's basal in U/hr at its start, or `null` with no profile then.
    - Site API returns it, ignores it on create or update.
  - Create: a `rate` is required.
  - The add form has no Basal (%).
  - Update: a `rate` makes it a rate, and a `multiplier` makes it a multiplier.
    - If both are sent, the API returns 400.
  - The edit form has Rate (U/hr) for a rate, and Basal (%) for a multiplier.
- **Temp targets**: in the settings' units.
- **Profile switches**: the profile's schedules, and a multiplier of its insulin.
  - Details: basal, carb ratio, sensitivity and target schedule tables, as on profiles, in the settings' units (named
    in headings).
- **Activities**
- **Notifications**
- **Event groups**: see below.
- **Device statuses**: each device's latest 3, and all a device sent.
  - Header units: Phone battery (%), Reservoir (U), IOB (U), COB (g).

#### Percent fields

- API: a fraction. Site: a percent.

  | Field | Label | API example | Site range |
  | --- | --- | --- | --- |
  | Temp basal multiplier | Basal (%) | 0.5 = 50% | 1% to 1100% |
  | Profile switch multiplier | Insulin (%) | 1.2 = 120% | 10% to 500% |

- Both multipliers have the help "A percent above 0: 100% is unchanged, 120% is 1.2 times."

#### Event groups

- Treatments that came in together through the Nightscout API, with their events.
- Add: the Add Event Group menu lists Nightscout types (for example Meal Bolus). Each opens a modal with:
  - A time, and up to one event of each kind the type can have (Meal Bolus: glucose, insulin, food; Exercise: only
    an activity).
  - Events within one hour of the time, updated when the time changes. Times and the window use the time format.
- Change types (Sensor Start, Sensor Stop, Sensor Change, Site Change, Cannula Fill, Prime, Insulin Change, Reservoir
  Change, Pump Battery Change):
  - No events needed, and no separate page. Listed in the menu.
  - Modal: time, reason, notes, and for sensor start, stop or change a sensor code and transmitter ID.
  - Edit: an emptied sensor code or transmitter ID is cleared; the other one stays.
  - Cannula Fill, Prime and Reservoir Change: "no events to pick". The others can have a glucose.
- Carb Correction, Question, Exercise, D.A.D. Alert and OpenAPS Offline can also have a glucose, as Nightscout's
  careportal sends one with them.
- Refused on add or edit: an event kind the type cannot have, an unknown type, or no events (except change types).
- Click to edit type, time, notes and events. A new type offers only its event kinds. A removed event is in no group.
- An event is in one group at most: grouped events are not offered, and grouping again is refused.
- A group added or edited on the site is a Nightscout treatment, with its events.
- A group added with events is at its earliest event's time, not the time it was added.
- Details: the pump its app named (ID, serial, type), as AAPS sends; a sensor change's sensor code and transmitter
  ID (also in its row's events).
- A group's row and details show its insulin as the summary does ("1.2 U + 1.8 U over 2 h insulin"). An extended
  bolus does not show as "0 U insulin".

#### Value limits

- All writes (pages, Nightscout API, syncs) have broad limits far outside real use: bolus 500 units, carbs 1000 g,
  dates 1970 to 9999.
- Insulin and food can be negative, to correct too much entered.
- Pages and the site JSON API are stricter (a dose: at most 100 units either way). Both use one table of these
  stricter limits, which can only narrow a column's limit.
- Site JSON API: before a create or update is stored, each value sent is checked against its column's limit (with the
  stricter one, if there is one). A value not sent is not checked.
  - Out of its limit: 400 with the JSON field and what it takes, in the request's language (e.g.
    `dose must be from -100 to 100`, `title must be at most 128 characters`).
  - Glucose: in the settings' units, to one decimal place, moved in to a value that is taken (e.g.
    `reading must be more than 0 and at most 55.5 mmol/L`).
  - Food energy and portions, and a food preset's nutrients, are at least 0. A temp basal is at least 1 %.
  - Other rules stay: a dose is not 0, a temp target's low is at most its high, a new temp basal has a rate, and a
    temp basal does not have both a rate and a multiplier.
- Nightscout API: each value is checked against the limit of its column in the site DB (its range, its length, its
  type, and if it can be empty) before it is stored. A patch is checked as the stored document with the fields sent.
  - If a value is out of its limit and the document can be kept without it: the value is left out, and the rest kept.
    The site's client errors show one `client` error for the request, with each value left out, its limit and the
    value sent (e.g. `Left out uploader.battery must be between 0 and 100 (was -100)`).
  - If the document cannot be kept without the value (its column cannot be empty, e.g. an entry's `sgv`, a
    treatment's `insulin`): 400 with the field, its limit and the value sent (e.g.
    `insulin must be between -500 and 500 (was 8882.5)`, `sgv must be a number (was "high")`).
  - Not as their column: a treatment's `glucose` is left out. A treatment's `carbs`, a temp basal's rate (`absolute`
    or `rate`) and `percent`, a profile switch's `timeshift` and an activity's heart rate are refused.
  - A profile's or a profile switch's schedule (basal, carb ratio, sensitivity, low target, high target) can be 8,192
    characters as stored. A schedule with 48 entries, one each half hour, is kept whole.
  - A schedule over 8,192 characters: the profile or the profile switch is refused (400), with the schedule's name.
  - Text is kept whole, not cut to 64 characters. Only notes are cut, at 1024 characters.

#### Add modal

- All typeable fields, each with what it is, units, if required, and limits. Types: a dropdown or suggestions.
- Limits: the limits of the field's column (site DB or control DB), as `min`, `max` and `maxlength`.
  - A field can have stricter limits than its column (e.g. a dose: -100 to 100, not -500 to 500), never wider ones.
    The site JSON API uses the same stricter limits.
  - A percent: its column's fraction as a percent (e.g. a profile switch: 10 to 500 %).
  - Glucose: in the settings' units, to one decimal place (e.g. a reading: 0.1 to 55.5 mmol/L, or 0.1 to 1000 mg/dL).
  - If the column refuses its limit (e.g. glucose more than 0), the input limit moves in by one step.
- Number keys: a number field that cannot be negative has an `inputmode`, so a phone shows its number keys.
  - A field of whole numbers (e.g. minutes) has `numeric`. Other fields (e.g. glucose, a percent) have `decimal`.
  - A field that can be negative (a dose, carbs) has no `inputmode`, as the number keys of a phone have no minus sign.
- Time: in the settings' timezone; blank is now. Other blank fields: not set.
- Help: each input has its help as its `aria-describedby`, so a screen reader says the help with the label.

#### Record details form

- Details (data and presets pages) are an edit form with labelled inputs, wrapped on a phone so each can be tapped.
- The add modal's fields, labels, help, limits and number keys, filled in, except the time and fields an edit does
  not change (a reading's type and method, a temp target's insulin needs).
- Emptied notes or reason: cleared. A blank number: not changed.
- Save (Rename for a profile): at the foot by Close, as Add is. Enter also saves.
- Delete: at the foot, on the side opposite Save and Close, red, with an icon. A device status and a loop's settings
  have no edit form, but have Delete.
  - It asks the same question as the row's delete icon. Confirm deletes the record, closes the details, removes the
    row, shows the toast and updates the "Showing" count.
  - On a phone, the row's delete icon is past the side of the window. Delete, Save and Close are in the window.
- Each field shows once. Below the form: only what it does not edit (a reading's type, a profile switch's DIA), not
  what it edits (a dose's split, type, notes, reason; a reading's trend).
- Then the same Record section on all pages: ID, UTC offset, app, device, who created and last updated it, and
  when. Unset values do not show.

#### Keyboard and focus

- Table rows (also on control): Tab reaches each, outlined gold. Enter opens details. Enter on delete deletes,
  without them.
- Row delete icons (also in settings): grey, red only on hover or focus.
- Modals:
  - Take the focus on open. Tab goes to fields. Screen readers read the title.
  - Tab after Close goes to the first field; Shift+Tab back. The focus never reaches the page behind.
  - On close (Escape, Close or save), the focus returns to the row or button that opened it.

### Reasons and interventions

The goal is the most time in range with the fewest interventions. An intervention is carbs or insulin that a person
gives by hand to correct glucose. A record's `reason` says which records they are.

- Reserved reasons (`utils/reasons`). They are lowercase with hyphens, so no app sends them.

  | Reason | For | Intervention |
  |---|---|---|
  | `low` | Carbs that treat a low | Low |
  | `prevent-low` | Carbs, a temp target or an override to stop a low | Low |
  | `high` | Insulin to bring down a high, or carbs entered so that the loop gives insulin | High |
  | `prevent-high` | Insulin, carbs entered for the loop, or a temp target, to stop a high | High |
  | `meal` | Carbs and their insulin | No |
  | `exercise` | Carbs, a temp target or an override for planned exercise | No |
  | `eating-soon` | A temp target or an override before a meal | No |
  | `basal` | An injection of long acting insulin | No |
  | `prime` | Insulin for a site or pod change | No |
  | `sick`, `sleep` | A temp target, override or profile switch | No |
  | `automation` | What a rule set | No |
  | `other` | All else | No |

- A reason that is not reserved (an app's own words) is not known to be an intervention or not.
- The reserved reason of an app's reason:

  | The app sends | Reserved reason |
  |---|---|
  | AAPS `Hypo` | `low` |
  | AAPS `Eating Soon`, Loop's pre-meal override | `eating-soon` |
  | AAPS `Activity`; a name with run, gym, workout, exercise or sport (example: Loop's `🏃 Running`) | `exercise` |
  | AAPS `Automation` | `automation` |
  | A name with sick or ill | `sick` |
  | A name with sleep or night | `sleep` |
  | AAPS `Custom` and `Wear`, Loop's `Custom Override`, all other names | None. A person sorts it. |

- Apps send no reason with a bolus or with carbs. The site suggests a reason for one from signals. A signal is a
  sign of a reason, and has a weight.
- The signals of the record and of the glucose near it, with the weight of each:
  1. Carbs and a dose 15 minutes or less from each other: `meal` (4).
  2. A dose 30 minutes or less before its carbs (a pre-bolus), and those carbs: `meal` (4).
  3. A dose of 2 U or less in the 15 minutes after a site change or a cannula fill: `prime` (6).
  4. 20 g of carbs or less, with no dose in 30 minutes:
     - while glucose is below the range: `low` (2);
     - while glucose is in range, and less than 20 mg/dL above the low of the range or falling: `prevent-low` (2);
     - while glucose is above the range: `high` (2). The carbs are entered so that the loop gives insulin.
  5. More than 20 g of carbs with no dose in 30 minutes, if glucose is not below the range: `meal` (2). The loop
     gives the insulin for it.
  6. A dose with no carbs in 30 minutes:
     - while glucose is above the range: `high` (2);
     - while the loop reports 10 g or more of carbs on board: `meal` (2);
     - while glucose is in range and rising: `prevent-high` (2).
  7. In the night (00:00 to 05:59), 20 g of carbs or less with no dose in 30 minutes: `low` with no glucose
     reading, `prevent-low` with glucose in range (2).
  8. In the night, a dose with no carbs in 30 minutes: `high` with no glucose reading, `prevent-high` with glucose
     in range (2).
- The signals of the alarms. An alarm is a signal if its rule was true in the 20 minutes before carbs, or in the 30
  minutes before a dose:
  - Carbs: the low alarm is `low` (2), and the urgent low alarm is `low` (1).
  - Carbs while glucose is in range: the predicted low alarm and the fast drop alarm are each `prevent-low` (2).
  - A dose: the high alarm is `high` (2), and the urgent high alarm is `high` (1).
  - A dose while glucose is in range: the fast rise alarm is `prevent-high` (2).
  - An urgent alarm has half the weight, because its alarm that is not urgent is almost always true with it.
  - The alarms use the site's own settings, not the settings of the identity that reads the page. An alarm is a
    signal if it is on or off.
- The site adds the weights of the signals that are true for each reason. It suggests the reason with the largest
  sum, if the sum is 2 or more and larger than the sum of each other reason. If not, the site suggests none.
- The site ranks the reasons that have a sum above 0, the largest sum first. Reasons with the same sum are in the
  order of the reserved reasons. A suggested reason is the first.
- Glucose gives one reason of a side: `low` below the range, `prevent-low` or `prevent-high` in range, and `high`
  above the range. Thus the signals of one side do not outweigh each other.
- The site suggests with SugarQL rules (`reasons.SignalsOf`, `docs/sugarql.md`):
  - A dose is one that a person gave. The doses of a loop are not in the rules.
  - Glucose is the newest reading of the 12 minutes before the record. With no such reading, there is no glucose
    reading.
  - Glucose is falling or rising if the newest reading of the 15 minutes before the record is 15 mg/dL or more
    below or above the oldest.
  - The carbs on board are the newest that the loop reported in the 15 minutes before the record.
  - A dose or carbs is with the other if any of the other is in the time, not only the nearest.
- On the Review page, a record shows falling or rising if glucose changes by 5 mg/dL or more for each 5 minutes,
  from the reading about 15 minutes before. If no reading is that old, the trend is from the reading before.

#### Review page

- Review is the first page of the Data hub (`/data/review`), so Data opens it.
- An identity that can read insulin doses can open it.
- An identity that cannot change insulin doses sees the suggested reason, with no buttons and no menu. Its
  `POST` returns 403.
- It lists the insulin doses and the carbs of the last 14 days that have no reserved reason, newest first, at most 100.
- It does not list a dose that a loop gave: an automatic bolus or an SMB.
- It does not list a food intake that has no carbs.
- It lists the temp targets and the overrides of the same days whose reason is not reserved and is not in the map
  of app reasons. Example: AAPS `Custom`, Loop's `Custom Override`.
- It lists the profile switches of the same days that are for a time, or that do not give 100% of the profile's
  insulin, if their reason and their profile's name are not reserved and not in the map.
- It does not list temp basals. An app does not say if a person or the loop set a temp basal.
- A record with an app's or a person's own reason is listed, and its reason is shown in quotation marks.
- A heading with the day of the week and the date is above the records of each day. Example: "Saturday 28 November
  2026".
- Below the day's heading, the records are in batches of the day, each below a heading with its name:

  | Batch | From | Until |
  |---|---|---|
  | Night | 00:00 | 05:59 |
  | Breakfast | 06:00 | 09:59 |
  | Morning | 10:00 | 11:29 |
  | Lunch | 11:30 | 13:59 |
  | Afternoon | 14:00 | 16:59 |
  | Dinner | 17:00 | 20:29 |
  | Evening | 20:30 | 23:59 |

  - A batch that has no record has no heading.
  - A record that is 30 minutes or less before a record of the next batch is in that batch, so a meal's carbs,
    dose and temp target stay together. Example: carbs at 11:20 and a dose at 11:35 are both in Lunch.
- Each row shows:
  - The time of day in large text, in the settings' timezone.
  - A **Night** mark, and the time in the dark colour, if the time is from 00:00 to 05:59.
  - The units of insulin or the grams of carbs, with the food's name.
  - Its glucose: the newest reading of the 12 minutes before it, in the settings' units, with ↓ if glucose was
    falling and ↑ if it was rising.
  - The reading has the colour of its range, from the range settings: an urgent low and an urgent high are filled, a
    low and a high are coloured text. Its title says the range. Example: "Urgent low".
  - The loop's IOB and COB: the newest that the loop reported in the 15 minutes before it. A value that is not
    known is a dash.
  - A button for each of the 3 reasons the record is most likely of.
  - A **More…** menu of the other reasons the record can have.
- The first buttons are the reasons the signals rank for the record, the most likely first, as "Reasons and
  interventions" says. Example: carbs after an urgent low, with glucose back in range near the low, have `low`, then
  `prevent-low`, then `meal`.
- A reason that the record cannot have is not a button.
- If there is a suggested reason, it is the first button. It has a gold edge and a gold sparkle, whose title says the
  site suggests it from the glucose, IOB and COB then. No other button has a sparkle.
- If the signals rank fewer than 3 reasons, the next buttons are the reasons that kind of record most often has, in
  this order:
  - a dose: `high`, `meal`, `prevent-high`;
  - carbs: `meal`, `low`, `prevent-low`;
  - a temp target, an override or a profile switch: `exercise`, `eating-soon`, `sleep`.
- One who can only read sees the suggested reason as text, after the sparkle.
- If the window is narrower than 1280 px, as on a phone or a tablet, the table has no header. Each record is a block
  of three lines:
  - the time and the record;
  - the glucose, the IOB and the COB, each after its name;
  - the buttons and the menu of reasons.
- The lines of a block wrap in a narrow window. The buttons and the menu are in the card, with no sideways scroll.
- Carbs can have `low`, `prevent-low`, `high`, `prevent-high`, `meal`, `exercise` or `other`. Carbs can be against a
  high: a person enters carbs so that the loop gives insulin, or does not withhold it.
- A dose cannot have `low` or `prevent-low`. Insulin is never against a low.
- A dose can have `high`, `prevent-high`, `meal`, `basal`, `prime` or `other`.
- A temp target, an override or a profile switch can have `low`, `prevent-low`, `high`, `prevent-high`, `exercise`,
  `eating-soon`, `sick`, `sleep`, `automation` or `other`. Its row shows its targets, its percent of insulin and
  its duration. The site suggests no reason and ranks no reasons for it.
- The site suggests `basal` for a dose of basal insulin, and `basal` is its first button. For all other records it suggests as "Reasons and
  interventions" says.
- One click on a button saves its reason on the record. A reason selected in the menu is saved at once too.
- A save shows the page again without the record, and shows the toast "Reason saved" with the reason.
  - The saved record fades, then goes, and the records after it move up into its place.
  - The page stays scrolled where it was, on a computer and on a phone. The next record is where the saved one was,
    so a person can sort records one after another without looking for the next.
- If the record cannot have the reason, the save shows an error and the row stays.
- A page with no rows says "Nothing to review."
- API: `GET /data/review` returns `items`, `units` and `can_save`. Each item has `suggested`, and `likely`: the
  ranked reasons that the record can have, the most likely first. `POST /data/review/{kind}/{id}` with `{"reason": "..."}`
  saves a reason, where `kind` is `insulin`, `food`, `temp_target` or `profile_switch`. A reason that is not permitted returns 400. A kind or an id
  that is not known returns 404.

### Presets

#### Preset pages

- In the Data hub under Presets, with the data they help to enter.
- **Food presets**: add (in a modal of all fields, as for data), view, edit, delete.
  - Add Food Intake: a **Food Preset** dropdown above the fields, the first 100 by name, with carbs. Not shown with none.
  - Type part of a name in **Search by name**: the dropdown shows only those presets. The case of letters is ignored.
  - If no preset has that name, the dropdown says so. A search keeps the picked preset and its values.
  - Pick one: its values fill in the fields, and the time stays blank. Change them, then add.
- **Profiles**: profile stores a loop uploaded. Read their schedules, rename, delete.

#### Loop Settings

- Each distinct set of settings a loop app sent, kept once:

  | App | Settings | Sent in |
  | --- | --- | --- |
  | Loop | its settings | profiles |
  | Trio | remote settings | profiles |
  | AAPS | configuration | device statuses (an empty one is not a set) |

- A set is kept up to 16384 bytes. If a set is larger, it is not kept: its profile or device status is kept
  without it, and no error is given.

- Newest first: app, what it came in, device, first and last seen.
- Click: the settings as sent, indented, and changes from the same app's previous set:
  - Each setting changed, added or removed, by name (a preset's by preset name:
    `overridePresets.Running.targetRange`). Old, then new ("not sent" if absent). Glucose in the site's units.
  - An app's first set tells there is no set before it.
  - API: `changes`, `previous_id` (the set before), `units`.
- The site API gives no identity a Loop or Trio `deviceToken`, in settings or `changes`: loop settings are kept
  without it. Two profiles that differ only in their `deviceToken` are one set of settings.
- The Nightscout API reads each profile and device status back with its settings. Deleting a set keeps them; they
  read back without it.

### Connectors

Third party integrations, each syncing from one service: **Dexcom** and **LibreLinkUp** (each with its region),
another **Nightscout** site, or the **virtual connector** (realistic test data).

- A connector's region is checked when it is saved: Dexcom is `US` or `OUS`, LibreLinkUp is one of its known regions,
  and the Nightscout and virtual connectors have none. Another region is refused (400) with the region sent.

#### Connectors page help

- The page says that a connector pulls glucose into Nighttroop from another service, and to add the one you use.
- A note says that AAPS, Trio, Loop and xDrip+ upload from the phone with no connector. Its link, **Add the phone as a
  device**, opens Users & Devices.
- Each of the Nightscout, Dexcom Share and FreeStyle Libre connectors says what it needs before it is turned on:
  - Nightscout: the site's address, and its API secret or a token that can read it. Nighttroop swaps an API secret or
    an admin's token for a token that can only read (see [Nightscout connector](#nightscout-connector)).
  - Dexcom Share: the username and password of the account that wears the sensor, with Share on and one follower.
  - FreeStyle Libre: the email and password of a LibreLinkUp account that the person with the sensor invited.
- Each connector has a badge beside its title that says its state:
  - **Not set up** (grey): it is not saved.
  - **Off** (grey): it is saved and turned off.
  - **Stopped** (red): its first sync failed, so it was turned off.
  - **Waiting for first sync** (amber): it is on and has not synced yet.
  - **Failing** (red): its last sync failed.
  - **Working** (green): its last sync worked.
  - Working and Failing also say when it last synced, for example "synced 2 min ago".
  - The badge changes with no reload when a sync finishes.

#### What to do about a failed sync

- Under a connector's sync error, **What to do:** says in plain words how to fix it:
  - The service refused the username, password or token: enter them again and save.
  - The address cannot be reached, or has no Nightscout site: check the address, then save.
  - The service did not answer in time, or had an error of its own: Nighttroop tries again; check the service if it
    continues.
  - LibreLinkUp needs an invite or its terms accepted: open the LibreLinkUp app, then save again.
  - The Nightscout address is on a private network: use its public address.
- If the error does not say why the sync failed, there is no **What to do:** line.

#### Add a connector

- The page shows each connector the site has, whole.
- Under them, **Add a connector** has one tile for each kind of connector the site does not have. A tile has the
  connector's icon, its name and what it connects. A site with no connector shows only the tiles.
  - The Nightscout tile has the Nightscout icon. A kind with no icon in Nighttroop has a tile of its first letter.
  - The tiles are in a grid, each the same width. One tile alone is not the width of the page.
  - A site with no connector is told to choose the service its glucose comes from.
  - A tile opens that connector's form in its place, and the tile goes. The form has the inputs, Enable Connector
    (ticked), **Cancel** and **Add Connector**. The cursor is in its first input.
  - **Cancel** makes the form a tile again. What was typed in it is gone.
  - After the connector is added, its buttons are Delete, Backfill and Save.
  - A connector that is deleted is a tile again.
  - If the site has every kind of connector, the **Add a connector** heading does not show.

#### Virtual connector

- Only on development, test or staging servers (`MODE`). In production: not offered, save or enable refused, and one
  saved before never syncs or backfills.
- Writes readings, treatments and device statuses on the 5 minute grid, so overlapping windows write each once.
- Glucose, the same at a given time on all sites:
  - A 6 hour wave (a meal on the rise, a correction at the peak) over a 25 hour wave, so days differ.
  - About 2% very low (below 54 mg/dL), 4% low, 63% in range, 27% high, 4% very high (above 250 mg/dL).
  - Never below 40 mg/dL.
  - A finger prick meter reading at 07:02 and 19:02 UTC, 6 mg/dL above the CGM.
- First sync: the last 30 minutes, always 6 CGM readings and no meter reading. A backfill adds a meter reading.

#### Connector form

- Before a connector is added: only Cancel and Add Connector. After, without a reload: Save, Backfill, and Delete
  (red outline, apart from Save).
- While a backfill request is sent, the Backfill button is disabled.
- Enable Connector: ticked when a connector's form is opened from its tile. A click on it after that is kept. Never
  changed on a saved connector.
- Save does not check details. A failed first sync turns syncing off and tells why.
- A site's connector saves (add or change) share one rate limit (`SITE_UPDATE_CONNECTORS_PER_MINUTE_LIMIT`); over: 429.
- Connector syncs, usual or timed, are limited by `CONNECTOR_SYNC_PER_MINUTE_LIMIT` (6 a minute, burst 1):
  - for each Nightscout host, however many sites sync from it, and however its URL is written;
  - for each Dexcom, LibreLinkUp or virtual connector;
  - a sync over the limit sends no request and records nothing, and its workflow tries again 10 seconds after;
  - a backfill does not use this limit. It has its own (see [Backfill](#backfill)).
- A Nightscout connector's token is sent as one part of the request path. A `/`, `?` or `#` in it does not change
  the path or query of the request.
- A change of a Nightscout connector's URL needs its token again, or the API returns 400 with "Enter the Nightscout
  token again to change the Nightscout URL.": the saved token is never sent to another URL.
- The reply to a connector save, and `/settings/connectors/events`, have `********` for the password or token, so
  another admin or tab does not get it.
- Password, API secret, token, username, email and URL are not offered to browsers or password managers. The password
  is a masked text box (not a password box) with an eye to show it.

#### Sync errors

- A failing source syncs less often, and shows when and why. The reason (stored, logged, Sentry) never has the
  Nightscout URL or host, the Dexcom session, or the followed LibreLinkUp patient's ID, also for a timeout or
  connection error.
- Syncs and backfills skip records they cannot read (a Dexcom or LibreLinkUp reading in an unknown shape) or that the
  site refuses (a Nightscout treatment with an unknown eventType).
  - A Dexcom, LibreLinkUp or Nightscout sync skips a reading that is dated more than 15 minutes after now.
- Each sync's first skipped record: a connector error with the record (up to 8 KB); in logs and Sentry, only field
  names and types.

#### Backfill

- A working source can backfill the days before its oldest reading, from midnight in the site's timezone.
- Nightscout and virtual:
  - Also refetch the last 2 days, to fill gaps (as after a deploy), and the toast says so.
  - No device status older than 30 days. Other records: any age.
  - A Nightscout backfill copies device statuses, then treatments, then glucose readings.
  - If a Nightscout backfill fails or has no time left, the Connectors page shows the error with the last backfill.
    The next backfill fetches again each record the failed one did not copy.
- Dexcom and LibreLinkUp fetch all they keep: 24 hours and 12 hours.
- A connector with a backfill running does not start another: 409.
  - A backfill is a backfill workflow (`utils/backfilling`). The workflow runner runs it, at most 5 seconds after it
    starts. Then the connector can start the next.
  - If the server stops during a backfill, the next server runs it again.
- A site's backfills, of all its connectors together, are limited to 1 a minute, with a burst of 2
  (`SITE_BACKFILL_PER_MINUTE_LIMIT` / `_BURST`).
  - Over the limit: 429 with the seconds to wait, and nothing starts.
  - Only a backfill that starts spends the limit. One refused, as one already running (409), does not.
  - The virtual connector has the same limit.
- Nightscout backfill device statuses drop the loop status (`openaps` or `loop`) and `pump` as sent, keeping IOB, COB,
  and the pump's battery, reservoir, clock, manufacturer, model, `pumpID`, `suspended` and `bolusing`. Existing ones
  are not changed.
- A Nightscout backfill copies each device status of the last 30 days. Then the site job packages their IOB, COB,
  reservoir and batteries of each 5 minutes, thins the statuses and deletes those over 7 days old (see Device status
  thinning). Thus a backfilled
  day has its IOB and COB each 5 minutes.

#### Connector syncs

- Each connector has a sync workflow (`utils/syncing`). The workflow decides when each sync is, and the workflow
  runner sends the sync.
- A save of a connector that is on syncs it at once, at most 5 seconds after the save. A save of a connector that is
  off stops its syncs.
- A connector that works syncs each minute.
- A failed sync doubles the wait to the next sync: 2, 4, 8, then 10 minutes at most. A sync that works sets the wait
  back to 1 minute. The Connectors page shows the wait and why.
- If the first sync after a save fails, the connector turns off until it is saved again. If it is saved again before
  its wait ends, it syncs when its wait ends.
- A connector is removed, off, stopped (its first sync failed, so it turned itself off), new (saved on, and no sync
  worked with its details yet) or synced. Its state machine (`utils/syncing/connector_states.yaml`,
  [docs/state_machines.md](docs/state_machines.md#connector)) says which sync (new and synced) and backfill, and that
  a failed sync stops only a new one. A stopped connector keeps the errors of that sync. A save, on or off, clears them.
- How a connector's syncs go is one function (`syncing.HealthOf`), which the site's Connectors page and control's
  Connectors page both show: stopped, off, failing, waiting (no sync worked yet) or working. A connector that its
  person turned off while it failed is off, not stopped.
- A connector of a site that no one saw in the last day does not sync. Its workflow asks again each 5 minutes.
- A connector of a site that refuses writes, as it is over its storage, does not sync. Its workflow asks again after
  10 minutes.
- A deleted connector stops its syncs.
- At most `BACKGROUND_CONNECTOR_WORKERS` (5) syncs run at one time. A slow sync does not delay the effects of other
  workflows, as alarm pushes.
- When the server starts, each connector that is on and has no sync workflow gets one. It keeps its wait.

#### Connectors page status

- For each source: how and how often it synced; records got in total, from syncs, from backfills, in its last sync
  and in its backfill; recent events; the date its last backfill reached and how long ago ("-" before one).
- A count of 1 says "1 record", not "1 records": the last sync, the last backfill, and an event's **Details**.
- After each sync or backfill, new errors, stats and events show without a reload, with "● Live" next to the title.
  A form being edited does not change. Open histories stay open, also ones opened during the update.

#### Encrypted secrets

- Connector credentials are encrypted at rest.
- Bound to their kind and site: connector credentials, TOTP secrets, push secrets and tokens, Nightscout tokens, the
  welcome's passkey cookie. Backups: bound to their object key, without its host.
- Not decrypted: a secret copied in as another site's or kind, a backup as another site's, or one encrypted unbound.
- Backups copied to a bucket for another host still restore.

#### Nightscout connector

- Copies the newest readings, treatments and device statuses.
- Keeps no credential that can do more than read. The first sync of a new client (after a save or a restart) swaps the
  API secret, or a token that can do more than read, for a token that can only read:
  - The token is of the Nightscout subject `nighttroop` with only Nightscout's role `readable`. If there is no such
    subject, the sync adds it, as Nightscout lets the API secret or an admin's token do.
  - Nightscout gives the token of a subject only in its list of subjects, so the sync reads the list after it adds one.
  - The token is used only if Nightscout gives it a JWT that can only read.
  - The connector keeps the token in place of the credential, and syncs with it.
  - A token that only reads, or one that cannot add subjects (as a careportal token), is kept as it is.
  - If the swap fails, the credential is kept and the sync goes on with it, with a warning in the log. A credential
    saved since the sync started is not replaced.
  - Nightscout reads the API secret as its SHA1 in the `api-secret` header, and gives it no JWT. Thus an API secret
    syncs only after it is swapped.
- Syncs a working connector (on, and its last sync worked) more often while its next entry is due:
  - the next entry is due 5 minutes after Nightscout's entries last changed;
  - from 15 seconds before it is due to 90 seconds after, it syncs at most every 10 seconds, until it gets a new entry;
  - if a sync of the site is running, or its last sync took over 2 seconds, it gets none of these syncs;
  - after a restart, or when a sync fails, it syncs on its usual schedule until a usual sync works again.
- A copy keeps the identifier of its document on that Nightscout. Thus an app that uploaded the document there, such
  as AAPS, updates or deletes the copy by the identifier it has, after its URL is changed to the site's.
- If the site's copy was changed or deleted after the document last changed on that Nightscout (its `srvModified`),
  a later sync or backfill does not copy the document again. The site's copy stays as it is.
  - A document that changes on that Nightscout after that is copied again.
- Copies the current profile store when Nightscout profiles change, however long ago it started. An edit in the
  Nightscout profile editor replaces the copy, whoever saved it, whatever its uploader's identifier (for example
  AAPS). A new one is added beside it.
- URL refused on save, on a host that is a domain of `NIGHTTROOP_DOMAINS` or ends in `.` and one of them, with
  capitals or a trailing dot too. The default is `ntr.nz,nighttroop.nz`: each production Nighttroop server is under
  `ntr.nz`, and staging is under `nighttroop.nz`. An operator with servers on other domains sets the variable. Two
  sites that sync from each other copy each record in a circle.
- URL refused on save and on connect, on:
  - This server's host.
  - Private, local or shared (carrier-grade NAT, Tailscale) addresses.
  - Multicast, reserved, broadcast, benchmarking or `0.x.x.x` addresses.
  - IPv4-mapped, NAT64 or 6to4 IPv6 addresses that reach a private or local IPv4 address.
- A save gives the name of the URL's host 3 seconds to resolve. If it does not resolve in that time, the save does
  not refuse it. Each connect still refuses an address of the list above.
- While the name resolves, the writes of other sites do not wait for the save.
- Refused: this server's host with a trailing dot or capitals (`https://abcdefgh.ns.HOST./`). Trailing dots are
  removed on save.
- A pasted link with a token (`https://site/api/v1?token=...`, `?api_secret=...`, `https://secret@site/api/v1`)
  splits into the URL and the API Secret or Token box.

### Alarms

- Each off by default: urgent low, low, predicted low, high, urgent high, fast rise, fast drop, no data, low device
  battery, low reservoir.
- Site alarms are each identity's default, which it can change.
- On the alarms page, a switch turns each alarm on or off, for the site and for the identity. The switch says On or
  Off.
  - The switch shows what is in effect: the setting of its column, or the level above if the column has none.
  - The switch of an identity that has no setting of its own says "follows the site".
  - A switch that is not changed sends nothing, so the alarm still follows the level above.
  - A switch that is changed sets the alarm to On or to Off. The alarm does not follow the level above after that.
  - While an alarm is off in a column, its other settings in that column are dimmed. They can still be changed.
    They are not dimmed as soon as the switch is turned on.
- "Wake When Urgent", in the Snoozes section of the alarms page, is off by default. If it is on, an urgent alarm
  that starts ends the snoozes of its side, low or high. See "Alarm transitions".
- "Push Notifications", in the Pushes section of the alarms page, is on by default. If it is off, no app that the
  identity registered gets a push of its alarms. Its alarms still alert and notify its clients. See "Alarm pushes".
- The server checks a site's alarms at once after a glucose reading, a device status or a snooze, and each minute
  while an alarm is on (see "Alarm checks").
- A snooze stops the alarm alerting at its check, for the identity's other clients too.
- The condition of each alarm is a SugarQL rule (`docs/sugarql.md`, "Alarms"). An alarm is active while its rule is
  true.
  - A setting that is not a value its rule can have is an error of the check, not an alarm that stays quiet.
  - A check asks the rules of one series of the site (`utils/siteseries`), which reads from the database only the
    metrics that the rules ask of.
    - The series is of the past. A glucose reading or a device status with a time after now, from a clock that is
      ahead, is in the series at the time now.
    - Readings from more than one source within 60 seconds and 10 mg/dL are one glucose. The series has the reading
      of the source that the summary keeps.
    - If that source reads again in the 60 seconds, the series has its newest reading. Thus the alarm of a new
      reading starts at once, and does not wait for the next reading.
      - Example: the urgent low is 70 mg/dL. A reading of 72 comes, then a reading of 68 after 30 seconds. The
        urgent low starts at the reading of 68.
      - Example: a sensor reads each minute. Each reading is in the series when it arrives.
    - A reading of a source that is not kept does not change the series. Thus a difference between two sensors is
      not a fast rise or a fast drop.
    - A glucose reading or a device status with a time more than 15 minutes after now is not in the series. Thus a
      stored reading with a future date does not hide a low, and does not stop the no data alarm.
      - The summary's current glucose, and Nightscout `pebble` and `properties` (`bgnow`, `delta`, `direction`),
        also leave out such a reading.
    - The device statuses of the series are those in its time. A device with none in its time has its newest
      status of the 24 hours before the series, at the start of the series.
    - The series looks for the status before it of at most 100 devices, the first by name. It reads one status of
      each device, not each status of the 24 hours.
  - The low device battery alarm is for one device: the phone of the person with diabetes. The setting
    `alarm_device_battery_low_device` is the name that the device gives its statuses.
    - With no device set, the alarm uses the first name of `alarm_device_battery_low_devices`. With no name there,
      it checks nothing.
    - The alarms page has the alarm in its Device Battery section: on or off, the device, the percent and the
      minutes with no status. An admin sets them for the site, and each identity for itself.
    - The device is chosen from the devices that sent a status in the last week (20 at most). The device that is
      set stays in the list after that week.
    - With no device set for the site, the device says "No device".
    - The alarm uses the newest battery that the device said. It stops when the newest status of the device is more
      than 28 hours old.
  - The low alarm is active while glucose is under the low and no reading of the alarm's minutes was at or over
    the low. The high alarm is the same, for over the high.
    - One low reading starts the alarm, if no reading of the minutes before it was at or over the low.
    - The minutes count from the newest reading that was at or over the low. Time makes them pass, with no new
      reading.
    - A reading is glucose for 12 minutes. With no reading for more than 12 minutes the low and high alarms stop.
      The no data alarm is for that time.
  - With no reading for 4 hours, only the urgent low, urgent high and no data alarms stay active.
- On the alarms page, each alarm says what it is, above its settings, with the settings in effect for the signed in
  identity:
  - "On for you" or "Off for you";
  - when it starts, with its glucose in the units of the settings;
  - an example with values that start it;
  - how often it sounds while it is active, and the alarm that makes it quiet;
  - its SugarQL rule and the value of each variable of the rule, under "The rule, and its values now". A glucose
    is in the units of the settings, with the mg/dL that the rule has.
  - The low device battery alarm with no device says to choose a device.
  - Another identity's settings page does not have this.
- An active alarm shows live in a banner below the header on all pages, and can be snoozed.
- The banner is in the page's column, with the same width and margins as the page.
- An alerting alarm is a card with the `alert` role. It shows:
  - "Urgent alarm" or "Alarm", over the alarm's name, as "Urgent high".
  - What set it off, from the identity's settings, in the settings' units. Example: "Glucose under 3.0 mmol/L for
    15 min".
  - When it started, as "since 14:05".
- An urgent alarm card is red, and its colour flashes each second. Another alarm card is amber, and flashes slower.
  - Its bell icon rings. If the device asks for less motion, the card and the bell do not move.
- An alerting alarm has a **Snooze** button for each length: 15 min, 30 min, 1 h and 2 h.
  - An urgent alarm has no 2 h button. The API refuses a snooze of an urgent alarm over 1 hour.
  - The API refuses a length that is not one of these, with 400.
  - `POST /data/alarms/{id}/snooze` with `minutes` snoozes it. `DELETE /data/alarms/{id}` snoozes it for 30 minutes.
  - Each alarm of `GET /data/alarms` has `active_since`, `threshold` and `minutes`.
- A snoozed alarm's row in the banner is quiet: white, with a bell-off icon, the alarm's name, as "Urgent high", and
  what set it off.
- A badge in the row says when the snooze ends, as "Snoozed until 14:35": in the settings' timezone and time format,
  with no seconds.
- On a phone, the snoozed row fits the window.
- The banner has no row for an alarm that a louder alarm quiets, as a high under its urgent high. This is the same
  while the louder alarm is snoozed.
- Impossible settings are refused (for example a high below the low).
- On a phone, a glucose box shows the number keys with a decimal point, and a minutes box shows the number keys.
- The alarms page says that every alarm is off until it is turned on, and that an alarm that goes off shows in a
  banner at the top of every page, where it can be snoozed for 15 minutes to 2 hours.

#### Alarm transitions

Each alarm of each identity is a state machine, and so is its snooze. See `docs/alarms.md`.

- The machines of an identity are in its alarming workflow, in the workflow DB, with the site of each workflow. It is
  not the site's DB. The workflow is open while an alarm is active or snoozed.
  - Each step of the workflow keeps the transitions that it made in its record.
  - The workflow DB is on disk, and is not backed up. If it does not open, the server makes it again, empty.
  - A restore of a site does not change its machines.
- An alarm machine is `inactive`, `alerting`, `snoozed` or `quiet`.
  - `alerting`: the rule is true, and nothing stops it.
  - `snoozed`: the rule is true, and the identity snoozed the alarm.
  - `quiet`: the rule is true, and the louder alarm that quiets it is active too.
- A snooze machine is `awake` or `snoozed`. A `snoozed` snooze has an `until`.
- The two state machines (`utils/alarms/alarm_states.yaml` and `snooze_states.yaml`,
  [docs/state_machines.md](docs/state_machines.md#alarm)) have the moves between the states. A step that would make
  a change of state that they do not have fails, and changes no machine.
- A transition has the state, the reason, when it started (`occurred_at`) and when it ended (`ended_at`).
  - A transition ends at the next transition of its machine. The last transition of a machine has no `ended_at`.
  - The machines and their transitions are written in one transaction.
- The reasons of an alarm transition:
  - `rule`: the rule became true, or false.
  - `off`: the alarm, or its identity, was turned off while the alarm was active.
  - `snooze`: a snooze started or ended.
  - `louder`: the louder alarm started or stopped.
  - `repeat`: an `alerting` alarm notified again. This is the only transition to the same state.
- The reasons of a snooze transition: `site` and `nightscout` to `snoozed`; `expired` and `woken` to `awake`.
- A transition from `inactive` has `details_json`: the alarm's rule as text, and the value of each variable of the
  rule. Example: `last(glucose) < $urgent_low` with `urgent_low` 56.
- A transition that pushes has `push_notification_json`: the result of its push. See "Alarm pushes".
- If a JSON value is more than 2048 bytes, the transition is read without it.
- A check that is the last check of the workflow writes nothing.
- An alarm that its identity turned off while it was active goes to `inactive` (`off`), and clears.
- The alarm of an identity that is disabled goes to `inactive` (`off`), with no push.
- Each identity has its own machines. Two identities with different settings can have different transitions for the
  same glucose.
- When an identity snoozes an alarm, its snooze machine goes to `snoozed` at once, in its own transaction. Its
  alarm moves to `snoozed` in the same transaction.
  - The snooze is at most 24 hours.
  - A snooze replaces the snooze before it of the same identity and alarm, which then ends.
  - The Snooze button of the alarm banner (`DELETE /data/alarms/{type}`) snoozes one alarm (`site`).
  - A Nightscout ack (`/api/v1/notifications/ack`, or the `ack` of the `/alarm` socket) snoozes each alarm that it
    acks (`nightscout`): each alarm of its group that is `alerting` and is at or below its level.
    - Level 1 is warn. Level 2 is urgent: only the urgent low and the urgent high are urgent.
    - If an ack snoozes an urgent alarm, it snoozes each of its alarms for at most 1 hour, as the Snooze button
      does for an urgent alarm. A longer `time` gives 1 hour.
    - An ack does not snooze an alarm that is `inactive`, `quiet` or `snoozed`. If no alarm is `alerting`, the ack
      snoozes nothing, and writes no transition and no event.
    - Thus an alarm that starts after the ack notifies. Example: an urgent low after an ack of a high.
  - The `alarm_snoozed` event of Logs & Events does not change. Each snooze writes one event, with only the alarms
    that it snoozed. Thus an ack of an alarm that stopped alerting before the snooze does not write that alarm.
  - A site has at most 2000 snoozes of an alarm in 24 hours. If a snooze goes over that, the API returns 429, and
    writes no transition and no event. The workflow DB is not in the size limit of a site, so a client that sends
    acks without end cannot fill it.
  - One identity has at most 500 snoozes of an alarm in 24 hours. If a snooze goes over that, the API returns 429, and
    writes no transition and no event. The other identities of the site can still snooze their alarms.
- A snooze ends at its `until` (`expired`).
- If "Wake When Urgent" is on, an urgent alarm that starts ends the snoozes of its side (`woken`).
  - The low side: urgent low, low, low predicted, fast drop. The high side: urgent high, high, fast rise.
  - It ends only the snoozes made before the urgent alarm became active.
- The summary shows the snoozes of the signed in identity. See "Alarm periods".
- The Alarm Events page shows the transitions of every identity to an admin. See "Alarm Events page".
- The Interventions report counts the alarms that started and the snoozes of the signed in identity. See
  "Interventions report".
- A transition is kept for 90 days from when it started. Then the `trim_workflows` job deletes its record, each minute.
  The job is a workflow that its schedule starts.
  - The YAML of each workflow says how long a workflow of its kind is kept after it ended, in whole hours (`keep`).
    Then the job deletes it, with its records, events and effects. `docs/workflows.md` shows the time of each.
    - The alarming, connector sync, email link, site and backfill workflows: 2160 hours (90 days).
    - Each job that is a workflow: 72 hours. The job stats keep how many ended and failed each day.
  - The job also deletes what is older than the longest of these times: a record and an effect of an open workflow,
    and a workflow of a kind that the server no longer has.
  - An open workflow is kept until it ends, for any number of days. Its machines are the state of the alarms.
  - A workflow keeps at most its 10,000 newest records, also after it ends. A control admin can set a different
    number for one site, from 100 to 100,000 (the control setting `max_workflow_records`).
  - After each step that moves a workflow, the server deletes its older records, at most 100 for each step. The
    newest records are not deleted.
  - With 10,000, an alarm that repeats each 5 minutes and does not clear for 35 days has the transitions of its last
    35 days. An alarm that repeats each 15 minutes has each transition of 90 days.
  - If the control setting becomes lower, a workflow with more records loses 100 of the oldest at each step. If it
    becomes higher, no record is deleted.
  - If the delete of the older records fails, or the server cannot read the control setting, the step is kept and
    the workflow continues. The server writes a warning to the log, with the workflow and the site. The next step
    deletes the records.
  - The transitions are not packaged into cold days.
- When a site is deleted, its workflows, with their machines and transitions, are deleted.
- When an identity is deleted, its workflows, with their machines and transitions, are deleted. This includes the identity that a site
  recovery removes because it has the name of the admin. The Alarm Events page does not show them.
  - If the workflows are deleted while the server sends a push of one, the server does not send its other pushes.
    The `RunWorkflows` job does not fail, and the server writes no error to the log.
- A read of the transitions of a time range gives the newest first, for the site or for one identity. It gives at
  most 1000.
  - The transitions are those that started in the time range.

#### Alarm checks

- Each 5 seconds, the `CheckAlarmsOfNewReadings` job checks each site with a new glucose reading or a new device
  status since the last check.
- A new glucose reading or a new device status starts a check at once, with no job, when the server's background
  jobs run. Thus an alarm starts with the reading that sets it off. Many changes during a check make one more check.
- A snooze moves the identity's alarms at once, with no check. Thus a snoozed alarm stops alerting on each client of
  the identity, and stops its pushes, at once.
- Each minute, the `check_alarms` job checks those sites, each live site with an alarm on, and each site with an open
  alarming workflow. It finds them with one query of the control DB and one of the workflow DB.
  - The job is a workflow that its schedule starts, as `trim_logs`. A check that fails ends its workflow in `failed`,
    so the Workflows page of the control site shows it. The next run checks again.
  - Thus a change of settings, and a rule that becomes true with no new data (no data), occur in at most 1 minute.
- A repeat and the end of a snooze are waits of the alarming workflow. The `RunWorkflows` job moves them, each 5
  seconds.
- One check runs at a time. It checks one site on each CPU core at a time. A check that fails is logged. The next
  check of the site tries again.
- A backlog of old readings does not start an alarm. An uploader that was offline sends its old readings first.
  - A request or a sync that writes many readings is one change. The check reads all its readings, not the first
    ones. This is true for a Nightscout API v1 batch, a socket `dbAdd` of a list, and a sync of a connector.
    - The server publishes the readings after it stores the last one. It publishes at most 100 at a time.
    - Example: one batch has an urgent low of 20 minutes ago and a reading in range of now. No alarm starts, and
      the server sends no push.
  - A check holds the alarms of a site if both of these are true:
    - the newest reading of the site is more than 12 minutes old (the time that a reading is glucose);
    - a new reading of the site arrived in the last 30 seconds.
  - A check that holds the alarms does not start or clear an alarm of the readings: all alarms but the device
    battery alarm. An active alarm stays active. It repeats, and a snooze applies to it.
    - Example: an uploader sends each old reading in its own request. A low of 20 minutes ago starts no alarm. If
      the newest reading is in range, the server sends no push. If it is low, the alarm starts one time.
    - Example: an urgent low alerts, and a backlog arrives. An old reading over the urgent low does not clear it.
  - A newest reading that is 12 minutes old or less is never held. Thus a low of now starts its alarm at once.
  - Each 5 seconds, the server checks a held site again. When no reading arrived for 30 seconds, the hold ends.
    - Example: the newest reading is an urgent low of 20 minutes ago, and no newer reading comes. The alarm starts
      30 to 35 seconds after the reading arrived.
  - A hold is at most 5 minutes from its first reading. Thus readings that always arrive old do not stop an alarm.
  - A low of the last 12 minutes that is over, sent in its own request before the newest reading, can start and
    clear the alarm.
- The alarms of a site that is not live go to `inactive` (`off`), with no push.
- A machine in a state that the code does not know is `inactive` or `awake`. The check moves it on from there.
- The workflow DB is not backed up, so it can be empty after a deploy. Then the next check starts each active alarm
  again, and pushes `started` again. The snoozes are lost.

#### Workflows page

- Workflows is a Data page: a side tab under **Storage**, after Alarm Events. The page search also finds it.
- It is for a site's admins. Other identities do not see its tab (403 from the API).
- It is at `/data/workflows`.
- It lists the workflows of the site in a table, the one that started last first: the alarms of each identity, the
  syncs and the backfills of each connector, the email links, and the life of the site.
  - Each row shows the kind, whose it is (the name of the identity, or `Site`), the state as a badge, the count of
    steps, when it started, and when it ended or `Open`.
  - The cards of the kinds, the red rows of the failed, the switch to only the failed, the kind list and the search
    are the same as on the Workflows page of the control site. The cards count the workflows of this site only.
- A click on a row shows that workflow (`/data/workflows/{id}`): the description of its kind, its details, its
  numbers, the picture of its kind, its newest 100 steps in words and its newest 100 effects, the newest first. They
  are the same as on the Workflows page of the control site, with the press on a step that marks the picture. See
  "Background jobs".
- A site sees only its own workflows. A workflow of another site, or of the server, is not in the list, and its ID
  is not found (404).
- The page does not show the site ID, the context of a workflow, nor the payload or the result of an effect.

#### Alarm Events page

- Alarm Events is a Data page: a side tab under **Storage**, after Cold Storage. The page search also finds it.
- It is for a site's admins. Other identities do not see its tab (403 from the API).
- It is at `/data/alarm-events`.
- It lists the alarm and snooze transitions of every identity of the site in a table, the newest first.
- Each row shows the time it started, the name of the identity, the alarm, the machine and its state (example:
  `alarm alerting`, `snooze snoozed`), the reason, its duration, and the details.
  - The alarm has the name the alarm banner gives it (example: "Urgent high"), in the language of the reader. As
    JSON, `alarm_type` is its code (example: `urgent_high`).
  - A transition that is still open shows no duration.
  - The details are what the push did, the rule and its values, and the `until` of a snooze.
  - The details say what the push did in words:
    - "Sent to 2 devices": each of the identity's devices got the push.
    - "Sent to 1 of 2 devices: " and the reason for the first send that failed.
    - "Reached no phone: " and the reason. See "Alarm pushes" for the reasons.
    - "Not sent": the identity has "Push Notifications" off, or the server did not try the push.
    - "Not sent: snoozed": an alarm that goes to `snoozed` sends no push.
  - Click the words to show the push as JSON, as the API gives it.
  - If the site no longer has the identity, the row shows the ID of the identity.
- It shows the transitions of the last 90 days.
- It shows 50 transitions. The pager moves through them (`limit`, at most 1000, and `skip`).
- It pages through the newest 1000 transitions of each machine. After them, a page is empty.
- If the site has no transition, the page says so.
- As JSON, it gives the same transitions, each with `identity_name`, `machine`, `state`, `reason`, `ended_at` and
  `details`.
- The page is read only. There is no API to create, change or delete a transition.

#### Alarm pushes

The alarm check pushes each notification of an identity's alarm to the apps that identity registered. See "Push
registrations".

- A push is sent when the alarm starts to alert, each time it repeats, and when it clears after it notified.
  - Urgent low and urgent high repeat every 5 minutes, device battery every 30 minutes, the others every 15 minutes.
  - The repeat time counts from the last `started` or `repeated` notification of the alarm.
- The last notification of an alarm that alerts is `started` or `repeated`. It is never `cleared`.
  - An alarm that clears and starts to alert again notifies `started` at once. The repeat time does not delay it.
    - Example: an urgent low starts, clears 1 minute later, and starts again 1 minute after that. The pushes are
      `started`, `cleared` and `started`.
    - An alarm that starts again while it is snoozed is silent. It notifies `started` when the snooze ends.
  - An alarm that a louder alarm made quiet notifies at once when the louder alarm clears and it starts to alert:
    `repeated` if it notified since it became active, `started` if not. The repeat time does not delay it.
    - Example: an urgent low improves to a low. The pushes are "Urgent low cleared" and then "Low".
  - An alarm whose snooze ends, and that notified since it became active, waits for its repeat time.
  - Thus glucose that goes over and under a threshold sounds the alarm each time the alarm starts again.
- Only the apps that show notifications get alarm pushes: `loopfollow` and `t1dcarer`. `loop` and `trio` get none,
  because they read a push as a remote command.
- Only the identity's own registrations get its alarms. An identity with the alarm off gets none.
- An identity with "Push Notifications" (`notifications_enabled`) off gets no alarm push on any app. It is one
  setting for all the identity's apps. The transition keeps its `push_notification_json`, with no sends.
- A snoozed alarm, an alarm that a louder alarm quiets, and a disabled identity get no push.
- The title is the name of the alarm, as the banner has it (for example "Urgent low"). The body says that the alarm
  started, is still active, or cleared, and the site. A cleared alarm has the title "Urgent low cleared".
- The body of a push of a glucose alarm starts with the newest glucose reading of the check that pushed, in the
  identity's units: "Glucose 2.8 mmol/L. The alarm started on alice." The no data and device battery alarms have no
  reading. The transition's `push_notification_json` has the reading as `reading_mgdl`.
  - A device added for a client that sets the device's own units to mg/dL (for example T1D Carer) gets the reading in
    the site's units. A person did not choose the device's units: they are for the Nightscout API of the client.
  - Example: a site has mmol/L. Its T1D Carer device gets "Glucose 2.2 mmol/L." and its Nightscout API stays in mg/dL.
  - A person, and a device added as Nightguard or Other, get the reading in their own units, if they have them.
  - The start, the repeat and the clear of an alarm use the same units.
  - If the reading is more than 12 minutes old, the body says its age in minutes: "Glucose 2.5 mmol/L, 20 minutes
    ago. The alarm started on alice." The transition has the age as `reading_minutes`.
  - Example: an urgent low starts, and the readings stop. Its repeat 15 minutes later says "15 minutes ago".
  - A check reads the readings of the last 4 hours. For an older reading, the body says "more than 240 minutes ago".
- Each push of one alarm, from its start to its clear, has the same collapse ID. Thus the device shows a repeat, and
  then "cleared", in the place of the notification before it. The alarm's next start has a new collapse ID.
  - The collapse ID is 32 hex characters, made from the site, the identity, the alarm and when it became active.
  - APNs gets it as the `apns-collapse-id` header. FCM gets it as `android.collapse_key` and the notification `tag`.
- The `started` and `repeated` pushes of urgent low, urgent high, low and predicted low are critical alerts. A
  critical alert sounds in silent mode and in a Focus.
- The `started` and `repeated` pushes of the other alarms are time-sensitive alerts. iOS shows a time-sensitive alert
  in a Focus. APNs gets `interruption-level` `time-sensitive` and the sound `default`.
  - FCM gets `android.priority` `HIGH`, as for a critical alert. Thus Android in Doze does not delay the push.
- A `cleared` push makes no sound. The push is sent although the alarm is snoozed, because it replaces the alarm on
  the screen.
  - APNs gets `interruption-level` `passive` and no `sound`.
  - FCM gets the notification `notification_priority` `PRIORITY_LOW` and no `default_sound`.
- Each alarm push tells the app which alarm it is, so that the app can show a Snooze action.
  - APNs gets `aps.category` `NIGHTTROOP_ALARM`.
  - The push has the data `alarm_type` (for example `urgent_low`), `kind` (`started`, `repeated` or `cleared`) and
    `site` (the site of the device). APNs gets them at the top of the payload. FCM gets them in `data`.
  - The data does not wake the app: the push has no `content-available`.
- Each FCM push has an Android notification channel in `android.notification.channel_id`: `alarms_critical` for a
  critical alert, `alarms` for all other pushes. The app makes the two channels.
- Each FCM push has an `apns` part for an iPhone that registered through FCM. Its `payload.aps` is the `aps` that
  APNs gets. Its `headers` have `apns-collapse-id`, `apns-expiration` and `apns-priority`.
  - APNs gets `interruption-level` `critical` and the sound `{"critical":1,"name":"default","volume":1.0}`. iOS
    sounds it through silent mode only if Apple gave the app the critical alerts entitlement. If not, it is a usual
    alert.
  - FCM gets `android.priority` `HIGH`, and the notification `notification_priority` `PRIORITY_MAX`,
    `default_sound` `true` and `channel_id` `alarms_critical`.
- Each alarm push has an expiry. After the expiry, the push service does not try to deliver the push to a device
  that it cannot reach. Thus a phone that was off does not show an old alarm as new.
  - A `started` or `repeated` push expires 2 minutes after the repeat of its alarm is due: 7 minutes after it is sent
    for urgent low and urgent high, 32 minutes for device battery, 17 minutes for the others.
  - A `cleared` push expires 1 hour after it is sent.
  - APNs gets the expiry as the `apns-expiration` header (a UNIX time in seconds), with `apns-priority` `10`. FCM
    gets it as `android.ttl` (for example `"420s"`).
- It uses the site's push credential for the app, else the server's. With none, nothing is sent and nothing is
  recorded but the transition's `push_notification_json`.
- Alarm pushes use the site's push limit: they leave half of `SITE_PUSH_PER_MINUTE_BURST` for the site's Loop remote
  commands. If only that half is left, the alarm push is not sent.
  - Test pushes do not use the part of the limit for alarm pushes: if the limit refuses a test push, an alarm push
    is sent. See "Push devices".
- The push of a transition is an effect of the alarming workflow. When the push starts, its result is
  `push_notification_json`: `notification` (`started`, `repeated` or `cleared`) and `collapse_id`.
- After the push is sent, the transition gets `push_notification_at`, and `sends` in `push_notification_json`: each
  registration (`registration_id`, `app`, never the token) and, if it was not sent, `error`.
- A server that stops, as in a deploy, waits for the alarm pushes in progress, at most 25 seconds. It starts no new
  alarm check and no new push while it stops.
- A push that a server that stops does not start is sent by the server that starts next, one time, if it has not
  expired. See `docs/alarms.md`, "Stop and start".
  - It does not send the push of a disabled identity, an identity with "Push Notifications" off, or a site that is
    not live.
  - A check does not send the push again.
  - Example: `{"notification":"started","collapse_id":"470804ba149d6a75795ffc964143f625","sends":[{"registration_id":1,"app":"t1dcarer"}]}`.
  - A push that the push limit refuses has the `error` "the site's push limit is reached". It is not sent again.
  - A registration that was sent the push more than one time has `attempts`, the number of sends. Its `error` is
    that of the last send. Example: `{"registration_id":1,"app":"t1dcarer","attempts":2}`.
  - If the errors make the JSON too long, each `error` is cut to 128, 64 or 32 characters, so every registration
    stays.
- An identity does not need a phone. If it has no device registered for pushes, its alarms are not pushed and the
  site gets no error.
  - The alarms still alert, on the alarm banner and on the Nightscout socket.
  - The alarming workflow sends no push. The transition says "Reached no phone: no device is registered for
    pushes" on Alarm Events, with `no_phone` `no_device` and no `push_notification_at`.
  - If the identity registers a device while the alarm alerts, the next repeat is pushed to it.
- If a `started` or `repeated` push reaches no device of the identity, the site gets one error of the kind
  `alarm_push` ("Alarm push"). The Errors page shows it to the site's admins.
  - Example: "The Urgent low alarm of carer started and reached no phone by push: a device is registered, but there
    is no Push Credential for its app".
  - The error is the identity's: its Manage menu **Its errors** shows it. Its details say what to check.
  - The push reaches no device after the last send to each registration fails, or if it has no registration to
    send to. A push that reaches one device is not an error. A push with no registration (`no_device`) is not an
    error.
  - The reasons, as the error says them and as `no_phone` in `push_notification_json` has them:

    | `no_phone` | The error says |
    |------------|----------------|
    | `no_device` | no device is registered for pushes |
    | `no_credential` | a device is registered, but there is no Push Credential for its app |
    | `credential` | the push service refused the Push Credential (401 or 403) |
    | `token` | the push service refused the device's token: it is no longer registered, or it is not of this app |
    | `service` | the push service did not answer |
    | `limit` | the site's push limit is reached |
    | `failed` | the push could not be sent |

  - With more than one registration, the reason is that of the first send that failed.
  - The site gets the error one time for each start of the alarm. A repeat that reaches no device gives an error
    only if its reason is not that of the last push of that start that reached no device.
    - Example: Apple says the token is gone, and the server deletes the registration. The identity then has no
      device, so the repeats are not pushed, and the site gets no second error.
  - A `cleared` push that reaches no device is not an error.
  - A client on the Nightscout socket can get the alarm when no push reaches a device. Thus the error says "by push".
  - A push with no registration to send to was not tried: it has `no_phone` and no `push_notification_at`.
  - A push that reaches a device, with a send that failed, has `not_all`: the reason of the first send that failed.
- A send that fails and can pass is sent again after 1 second, and again after 3 more seconds: 3 sends at most.
  - These failures can pass: no answer or a network error, 429, and 5xx.
  - APNs 403 `ExpiredProviderToken` and FCM 401 get a new token and one more send at once.
  - These failures are not sent again: 400 (also `BadDeviceToken`), other 403 answers, and a token that is gone
    (410, `Unregistered`, `UNREGISTERED`). Only a token that is gone is deleted. See "Test pushes".
  - If the push service gives `Retry-After` in seconds, the next send waits that long, if that is longer.
  - All the sends of one push to one registration spend the site's push limit one time.
  - The sends to one registration stop after 20 seconds. One send waits 10 seconds at most for an answer.
  - After the server starts to stop, a failed send is not sent again.
- A push that fails is recorded with its last error and logged. The registration also keeps the error. The next
  push is the repeat of the alarm.
- Pushes are sent after the check, apart from it. A slow or failing push service does not delay or fail a check.
  - Each registration is sent to at the same time as the others. A slow or failing one does not delay another.
  - One registration gets one push at a time, in the order of the site's checks. Thus `cleared` does not come
    before `started`.
  - One check sends to 32 registrations at most at the same time. The others wait for a free place.
- Push text is in English.

### Settings

#### General settings

- Units, time zone, language, date and time format, week start, number format, insulin and carb defaults.
- The language is typed. Under its box, the page says to type a language code, such as en or en-NZ, and that the
  pages are in English only for now.
- Admins set site settings. Identities can override them.
- The settings of the site and of each identity are stored as one versioned document each. A stored value that is
  out of its range, or of the wrong type, is not used: the site's value, then the fallback, shows. The other
  settings of the document are used.
  - A document is at most 16384 bytes. Every setting set, each as long as it can be, is less than 2048 bytes.
  - A stored document over 16384 bytes is not read: the site's values, then the fallbacks, show.
- An admin sees two columns, on General and on Alarms. Under its title, **Site** says "For everyone on this site"
  and **Yours** says "For you only".
- Each column has its own Save button:
  - It is off until a setting in its column changes, and says so on hover. This includes **Use this browser's
    timezone**.
  - A change in one column does not turn on the Save of the other column.
  - After a save that works, it is off again.
- The card to reset the password and TOTP of the identity signed in is **Your Password & TOTP**.
- Identity value, then site value, then fallback:

  | Setting | Fallback | Notes |
  | --- | --- | --- |
  | Language | browser's | English if no translation; only English is written now |
  | Date format | YYYY-MM-DD | |
  | Time format | 24-hour HH:mm:ss | or 12-hour, with or without seconds |
  | Timezone | UTC | |
  | Number format | 1,234.5 | or 1.234,5 or 1 234,5 |

- All pages, including logs, use them. Control and public pages use the browser's language.
- Only the first 256 bytes of the browser's language list (`Accept-Language`) are read, up to a whole language.
- Number format: glucose, insulin, carbs, and summary and report values use it. With 1.234,5, glucose shows 5,4 mmol/L.
- Input fields always use a "." for the decimal point.
- Text from page scripts (for example, why a passkey did not work) is in the page's language.
- Stored values show their name in the page's language: treatment event types, event names, error kinds, log levels,
  roles, site states, job statuses and connector sync reasons. A value with no name (for example, one an app sends)
  shows as it is.
- Phone: settings, alarms and another identity's settings are one column (label, then named Site and Yours controls);
  save buttons fit.

#### Delete the site

- Admins can **delete** the site, after a confirmation: archived to S3, everyone signed out. Only a live site is
  deleted this way (the `close` move of `utils/sitelife/site_states.yaml`). A control admin archives only a disabled
  site (its `archive` move).

#### Push credentials

- Settings, Push Credentials (`/settings/push-credentials`). Only admins can add, list, see and delete them.
- An Apple APNs key (team ID, key ID, the `.p8` file pasted in) or a Firebase service account (project ID, its JSON).
- Apps it pushes to, ticked (`loop`, `trio`, `loopfollow`, `t1dcarer`). Optional: the only bundle IDs, comma separated.
- The pages show an app by its name: Loop, Trio, LoopFollow, T1D Carer. This applies to the tick boxes and the list of
  Push Credentials, the list of Push Devices, the "Test push sent" toast, and the same pages of the control site.
- Refused, with the modal left open: an unreadable key, an unknown app.
- Secrets encrypted, never shown or returned. At most 5 a site.
- Delete asks first, then deletes permanently, so repeated adds and deletes do not grow the control DB.
- The server keeps the Apple and Firebase tokens of the 4096 credentials used last, so adds, test pushes and deletes
  do not grow its memory. A credential not kept gets a new token at its next push.
- The server forgets a credential's tokens when the site or a control admin deletes it.

### Logs

#### Events, errors and logs

- Admins see events (for example created, alarms, recoveries, credential changes), errors and logs of their site
  only.
  - They filter them by type, and search them.
  - They narrow each of the three pages to one identity with the **Identity ID** box. The pages before and after
    keep it, and **Clear** removes it.
  - They do not see the backups of all sites.
- Errors include requests refused for what they sent (kind `client`), with why, and the identity and app.
- The events table has a **Details** column, for example "mum · Wellington, NZ" or "dexcom · 12 records". It says,
  when the event has them:
  - the identity it was for;
  - who did it ("by admin") when that is another identity;
  - the connector;
  - the count of records;
  - the reason;
  - the city and country of a sign in.
- Details text too long for the column is cut short, and shows whole on hover.
- A phone does not show the Details column; the event's details have the same.
- The errors table has a **From** column:
  - the identity, what it asked for, and its app (for example "watch · GET /api/v1/entries · Nightguard"), or the
    connector;
  - empty if the error does not say.
- From text too long for the column is cut short, and shows whole on hover.
- An error's details say **What it means:** in plain words, above the details to debug it by:
  - a connector's sync failed: the Connectors page says what to do;
  - a backup failed: Nighttroop tries again;
  - an alarm's push reached no phone: check the identity's devices in Push Devices, and the Push Credentials;
  - 401: the app's token or password is wrong, or its identity is off;
  - 403: the identity's role does not allow it;
  - 404: the app asked for something that does not exist;
  - 429: the identity sent too many requests;
  - 500 and above: Nighttroop failed, not the app;
  - other refusals: the site did not accept what was sent.
- Each event, error and log shows its request or background job run.
- A search, or a filter by error kind, reads only the newest 10,000 of each. Paging without one reaches all rows.

#### Error toasts

- Never the server's own words. Server errors and database-worded refusals say:
  - Admins: "Something went wrong. It has been recorded on the Errors page.", with a link there.
  - Others: that it is recorded for the admins.
- The Errors page keeps the full error.
- Refusals written for users show their reason, without the API's "Bad or missing request body" or "Constraint check
  failed" prefix.
- The toast shows the reason in the page's language. The API's message stays in English.
- Toasts show above an open modal, so its form's errors can be read and their links clicked.
- A refused Delete or Remove shows an error toast, and its page stays as it was: a connector's Delete, and the
  Remove of a passkey and of the email on My Account.

#### Sign in events

- Each sign in, and each refused one, is an event with the IP address's estimated country, and city if the server has
  DB-IP's City Lite.
- A refused one does not keep the name it tried.
- A sign in that the server refuses before the sign in rate limit is not an event: a body that is not a sign in, a
  username longer than an identity's, or a code with no password step before it.

### Nightscout API

#### Hosts and API versions

- Each site has a Nightscout compatible API at `<site>.ns.<host>`, for AAPS, Loop, Trio, xDrip+ and followers.
- The Nightscout host root opens the site's own pages (LoopFollow's Nightscout tab).
- A path with repeated slashes is the same as the path with one slash, with the same auth. For example,
  `//api/v1/entries` (a Nightscout URL typed with a trailing `/`) is `/api/v1/entries`, and `//socket.io/` is
  `/socket.io/`.
- **v1**:
  - entries, treatments, device statuses, profiles, food and activities, with Nightscout's filters.
  - status, versions, verifyauth, slice, count, times, echo, experiments/test, notifications/ack, adminnotifies.
- **v2**: authorization (a JWT for a token, a check of one JWT permission, roles and subjects), properties, summary.
  - Properties `upbat`: the newest uploader battery of the last 30 minutes, from any device status (a loop or xDrip+).
- **v3**: create, read, update, patch, delete, search and history of each collection; version, status, lastModified,
  settings.
- **Socket.IO**: live updates and alarms, over long polling or websockets.
- A create, update or delete whose client stopped waiting, as an uploader that timed out, is `499` (client closed
  request), logged as info, not an error, and nothing is stored. Any other database failure is `500`, logged as an
  error with why.

#### v1 endpoints

- `echo`: the request's method, URL, query, headers (Authorization, Cookie, api-secret, token as `REDACTED`) and
  how the API reads the search.
- `notifications/ack?level=&group=&time=`:
  - Snoozes the identity's alarms in that group that are `alerting`, up to that level, for `time` ms, as the `/alarm`
    socket's ack does. See "Alarm transitions".
  - Answers `OK`. Any identity that can read can ack its own.
  - If the site is over its write limit, or the site or the identity has its most snooze transitions of 24 hours, the
    API returns 429.
- `adminnotifies`: always empty. A Nighttroop app reads the site's notices with `notices` (see "Notices").
- `experiments/test`: `{"status":"ok"}` for an identity that can upload readings, else 401. The Loop and xDrip4iOS
  connection tests pass with a PWD phone's token.
- `alexa` and `googlehome` (Nightscout's Alexa skill and Google Home action):
  - Need an identity that can read.
  - Intents: `NSStatus`, `UploaderBattery`, `MetricNow` (bg, delta, iob, cob, uploader battery).
  - Answers use Nightscout's words, in the settings' units.
  - Alexa launch: a welcome, then Alexa continues to listen.
  - Unknown intent or metric: "not known". Google Home then listens for another.
- `profile/current`: the newest profile set as one object, not a list (Loop), with `enteredBy`. `null` with no
  profile.
- `/pebble` (Pebble and other watch faces):
  - The newest `count` readings of the last two days. Default 1, maximum 1000.
  - Each glucose is a string in the `units` asked for (`mmol` or `mg/dl`), else the settings' units, with its trend
    number. No direction, or a direction with no number (e.g. `TripleUp`), is 8 (`NOT COMPUTABLE`), as in Nightscout.
  - The newest also has the delta, uploader battery, IOB (a string) and COB (a number), as in Nightscout.
  - The battery is from any device status, as `upbat`. The IOB and COB are from a loop's device status.

#### v2 properties

- `pump`, `openaps` and `loop` (watch faces) are from the newest loop device status of the last 20 minutes.
- `pump`: the pump as sent, and in `data` its `clock`, `reservoir`, `battery`, `status` and `device`, each with a
  `label` and a `display`.
  - Levels: -3 (none), 1 (warning) or 2 (urgent). `data.level` is the highest of them.
  - A warning: a clock over 30 minutes old, a reservoir under 10 U, a battery under 30%.
  - Urgent: a clock over 60 minutes old, a reservoir under 5 U, a battery under 20%.
  - An Omnipod (`Insulet`) with no reservoir shows `50+ U`.
- `openaps` (Trio, iAPS and AAPS): `lastEnacted` (`lastNotEnacted` if not received), `lastSuggested` and `lastIOB` as
  sent, each with its `moment`.
  - `lastLoopMoment`, `lastEventualBG` and `lastPredBGs` are from the newer of the enacted and the suggested.
  - `status`: `notenacted`, `enacted` or `looping` in the last 15 minutes, else `warning`.
- `loop` (Loop): `lastLoop`, `lastEnacted` and `lastPredicted` as sent, and `lastOkMoment`.
  - `display`: `error` for a failure or an enacted not received, else `enacted` or `looping` in the last 15
    minutes, else `warning`.
- `basal` (watch faces): the basal in force now. If no profile has a basal now, `basal` is not in the properties.
  - `current.basal`: the profile's basal now, with the profile switch's percent and timeshift.
  - `current.treatment`: the newest Temp Basal treatment, as v1 `treatments` gives it, if it runs now.
  - A suspended pump of 0 minutes runs until the first `Resume Pump` after it, or the next temp basal. A cancel (0
    minutes) ends the temp basal.
  - `current.tempbasal` and `current.totalbasal`: the U/hr of that temp basal, else the profile's basal.
  - A temp basal sent as a percent is that percent of the profile's basal now.
  - `display`: `totalbasal` to 3 decimals and `U`, with `T: ` first if a temp basal runs (e.g. `T: 1.200U`).

#### v1 batches

- A v1 POST of an array (entries, treatments, device statuses, profiles, food, activities) uses the same rule:
  - A document with a problem in it (a 400, e.g. a bad field or a value out of range): left out, the rest stored.
  - The response is 200 and the stored documents, as for a batch with nothing left out.
  - Up to 10 documents a batch are left out. The 11th refuses the batch with its problem. Documents stored before it
    are kept.
  - Nothing stored and a document left out: refused (400) with the first problem.
  - Missing credentials or permissions, rate limits or a server error: the batch stops with that error.
  - The site's client errors show a batch with documents left out.
  - A batch costs the same writes against the rate limits, with or without documents left out.
- One object sent alone, not in an array, with a problem: refused.
- A body that is not an object or an array (a string, a number): refused (400). Its log says the kind of value, never
  the value.

#### Authentication and permissions

- The `api-secret` header accepts the SHA1 of a device's Nightscout token (xDrip+, with the token in its URL, and
  Loop). After a password reset, the old token's SHA1 does not work.
- v1 status `authorized`: a JWT and the token's permissions, with `api:treatments:create` for a token that can write.
  LoopFollow shows a read token as "Read", a write token as "Read & Write".
- Only a Nightscout token gets a JWT, as in Nightscout. A JWT cannot get a new JWT, so a sign in cookie ends after its
  hour:
  - `/api/v2/authorization/request/<token>` gives the JWT of the token in its path. If the token is not valid, it
    returns 401, also with a valid JWT in the `Authorization` header.
  - If a request or a socket signs in with a JWT, v1 status and the socket's status have no `authorized`.
- v3 status: what the token can do to each collection (e.g. `crud` for an uploader, `r` for read only). AAPS uploads
  only with a token that can write.
- v3 version: needs no token.
- A v1 `PUT` changes a record, so it needs the update permission, as a v3 `PUT` does.
- Versions: the same Nightscout `version` (`15.0.9`) in v1 status, v3 status and v3 version. v1 status also has
  `versionNum` (`150009`), which AAPS 3.4 needs to be at least 150000.
- API v3 version: the same `apiVersion` (`3.0.4`) in v3 status, v3 version and v1 versions.
- v2 roles and subjects (AAPS pairs a client by QR code with them):
  - Roles: a fixed list, `admin`, `readable`, `aaps-client` and `careportal` (a Caregiver device). A role sent is
    given back, and not kept.
  - Subjects: the site's identities, newest first, with their roles. Only the PWD phone can see, add or delete them.
  - Add a subject: a device for AAPSClient, with mg/dL units. It reads everything and writes only
    `settings` (client control). It cannot add treatments, entries, device statuses, profiles or food: 403.
  - A subject added in the last 10 minutes has its `accessToken`. Other subjects do not, as tokens are not kept.
  - A name over 32 characters: 400. A name the site has: refused. The identity limits and rate limits apply.
  - Delete a subject: its identity is deleted, so its token gets 401. A device cannot delete itself.
  - Delete a subject that AAPS did not add (an admin, a user or another device): 404, and the identity stays.
- If a request has no token or a token that is not valid, the API returns 401 in JSON, `{"status": 401, "message"}`.
  Other errors and Nightscout's 401 use the same JSON.

### Nightscout API: searches and deletes

#### Filters

- Unknown field or operator: an empty list.
  - v1: `find[...]` (e.g. `find[notes]=x`).
  - v3: `field$operator` (e.g. `notes$eq=x`).
- Other query parameters (e.g. xDrip+'s `rr` or `raw`) are ignored. A document is always returned as stored, not as
  the JSON sent.
- A v1 `find[_id]` that finds nothing (e.g. a deleted treatment): an empty list, not 404.
- v3 `field$eq` is the same as `field` (e.g. `eventType$eq=Site Change`).
- v1 `find[field]` with no operator is its `$eq`, for each field that has one:
  - `find[date]=<ms>`: the entry at that date (xDrip+).
  - `find[created_at]=<ISO time>`: the treatment at that time.
  - A field with no `$eq` (e.g. `find[srvCreated]`): nothing.
- Treatment filters (Trio, iAPS): `find[carbs][$exists]` (also `duration`), `enteredBy`, and `find[enteredBy][$ne]`
  (repeated or in `find[$and][n]`).
- Device filter, in every collection: v1 `find[device]` (also `$eq`), v3 `device` (also `device$eq`).
  - The result has only the records of that device.
  - If no record has that device, the result is empty.

#### Date filters

- Milliseconds with a fraction (e.g. `date$gte=1761234567890.25`): the fraction is dropped.
- `created_at` filter and sort: the event time, as `date`. `srvCreated`: the upload time.
- `created_at` with no zone (LoopFollow), or to the minute (e.g. `find[created_at][$gte]=2026-11-06T04:46`): UTC. To
  the minute with a zone: that time in that zone.

#### Sort and paging

- v1 or v3 `sort` on the date (e.g. `sort=date`, `sort=created_at`): oldest first, paged with `limit` and `skip`.
  AAPS pages forward from its newest date and gets every document.
- `sort` or `sort$desc` on `srvModified` or `srvCreated`: in that order, oldest or newest first, paged with `limit` and
  `skip` by it, so `sort$desc=srvModified&limit=1` is the last document changed, however old its date.
- Other searches: newest first.
- A filter on a field other than the date: a page has the matches of the page the dates alone give, still in order,
  and can have fewer than `limit`.
- `skip`: maximum 32000 (Nightguard reads 32 pages of 1000). Negative is 0.
- A v1 search with no `count` gives the same number as Nightscout, newest first:
  - Entries and device statuses: 10, with or without a `find`.
  - Treatments: 100 (xDrip+ follower). With a `find`: 1000 (xDrip4iOS).
  - Food and activities: all, at most 1000.

#### Deletes

- v1 `DELETE /api/v1/entries.json` (xDrip4iOS):
  - Filters: `find[type]`, and `find[date][$gte]`, `find[date][$lte]` or `find[date][$in][]`.
  - Soft deletes the entries found, maximum 1000 each request. Returns the number in `deletedCount`.
  - Other filters, or no date filter: 400.
  - Needs a token that can delete.
- v1 `DELETE /api/v1/treatments.json` or `entries.json` also accepts the Trio and iAPS filters:
  - `find[id][$eq]`.
  - `find[created_at][$eq]`, `find[created_at][$gte]` and `find[created_at][$lte]`.
  - `find[eventType][$eq]` or `find[eventType]`.
  - `find[dateString][$eq]`.
  - Up to 10 `find[$or]` alternatives, each with a date or an id.
- v1 `DELETE /api/v1/treatments.json` also accepts the iAPS filters (on `entries.json`: 400):
  - `find[carbs][$exists]`, `find[bolus][$exists]` (has insulin) and `find[glucose][$exists]`.
  - `find[creation_date][$eq]`.
  - `find[enteredBy]`.
- A delete's `count` (1 to 10) deletes at most that many, newest first. `find[eventType]` with a `count` needs no
  date. Another count: 400.
- A delete's `$gte` and `$lte` more than 2 days apart: 400.
- A delete's `$gte` with no `$lte` (iAPS `deleteAnnouncements`) ends 1 day from now. A `$gte` more than 1 day ago
  (e.g. `find[date][$gte]=0`): 400, nothing deleted.
- A delete's `$lte` with no `$gte`: 400, nothing deleted.
- A delete by `find[eventType]` alone (iAPS `deleteAllNSoverrrides`): 400.
- v1 `DELETE /api/v1/entries/<type>` or `treatments/<eventType>` (a delete by type):
  - Soft deletes at most 1000, newest first, each on its own, as a delete by a query does. Returns the number in
    `deletedCount`.
  - AAPS's history (500 a page, from the `ETag`) gets each delete, then the changes after them.
  - With `permanent=true`: deletes them for good, soft deleted ones too.

### Nightscout API: v3 changes and history

- `If-Unmodified-Since` on a replace or patch of a document changed in a later second: 412, no change. The server
  checks in the same transaction as the change.
- A patch puts the fields it sends on the stored document, as a JSON merge patch (RFC 7386) does. The server then reads
  the result as a create, and writes all of the record:
  - A field it does not send stays as stored.
  - A field it sends as `null` has no value after the patch.
  - An object it sends is merged into the stored object. A device status `pump` with only `reservoir` keeps its `model`.
  - A list it sends replaces the stored list.
  - A field it sends replaces the stored fields with the same data: `duration` replaces `durationInMilliseconds`.
  - If it sends glucose or `units`, the stored glucose it does not send is converted to those units.
  - A treatment that gets or loses carbs, insulin or glucose gets or loses that event.
- A patch of a temp target keeps the fields it does not send:
  - `{"duration": 30}` keeps the targets.
  - `{"targetTop": 9, "units": "mmol"}` keeps the bottom target and duration.
  - `{"duration": 0}` cancels it.
- History:
  - Documents with `srvModified` at or after its time, up to its `limit`.
  - Oldest `srvModified` first, then by date, as in Nightscout.
  - Includes deleted documents with `isValid` false. A search does not.
  - `ETag`: the newest `srvModified`. AAPS pages from the `ETag` and gets every change.
  - In a profile history, the last profile store is the newest changed.
- A delete moves the document's `srvModified` and the v3 lastModified forward, so a history since a sync has later
  deletes.
- A delete of a document that is already deleted:
  - v3 returns 200 and changes nothing. AAPS deletes a treatment again after a follower deletes it.
  - v1 counts 0.
- A delete of an unknown document returns 404.
- A read of a deleted entry, treatment or device status:
  - v3 returns 410 with only `status` and `message`, as in Nightscout.
  - v1 returns 404.
- A read of a document deleted permanently, or of an unknown document, returns 404.
- A treatment or reading created with `isValid` false (AAPS uploads one it deleted while offline) stays deleted:
  - A v3 read returns 410. A search does not find it.
  - History has it with `isValid` false.
  - Storage sockets get it as a delete. Followers (e.g. AAPSClient) do not restore it.
- A food or profile created with `isValid` false is stored as usual.

### Nightscout API: v3 settings

- The identity's own settings, units included.
- Each, a default too, has `srvCreated` and `date` in ms.
- Replace or patch: answers with the setting as stored.
- An identifier that is not a Nighttroop setting: 404 for read, replace, patch and delete; 400 for create.
- A document's `units` are spelt for the identity's device (its client), as apps read only their own spelling:
  - A device added for Loop: as Nighttroop does, `mg/dL` and `mmol/L`.
  - Every other identity, a device for another app, Other, or none (the site's phone token, an admin): as Nightscout
    does, `mg/dl` and `mmol`.
  - The spelling a device sends does not change it. Units are stored Nighttroop's way, and every spelling is read.
  - Each profile in a profile's `store` has its `units` spelt the same way. AAPS and T1D Carer read a profile's own
    `units`, and read each spelling but `mmol` as mg/dL.
- AAPS documents, kept as sent and shared by all identities of the site:
  - `aaps`, `aaps-state`: the running config.
  - `aaps_clientcontrol_...`: AAPS and AAPSClient pairing and control messages.
  - All operations and `/storage` sockets work as for other documents. The settings' last modified is their last
    change.
- Limits:
  - Document over 64 KiB: refused.
  - Document that takes the settings documents of the site over 512 KiB in total: refused.
  - New document when the site has 100: refused.
  - Client control messages with no change for a week: deleted to make space.
  - Settings key: up to 128 characters, as its column (AAPS client control keys include the client UUID). Other
    collections' identifiers: up to 36, as their columns.

### Nightscout API: glucose units

- Glucose is stored and always returned in mg/dL, whatever the identity or site units, over HTTP and Socket.IO:
  - `sgv`, `mbg`, treatment `glucose`, temp target `targetTop` and `targetBottom`.
  - Entries and treatments, and their `units`.
- A profile is the exception: its targets are stored in mg/dL, but it comes back in the units it was uploaded in, as
  Nightscout gives it back. Apps that import it, such as Trio, take its units from it.
- Input: in the units sent with it.
  - Entry `sgv` and `mbg` with no `units`: mg/dL, as in Nightscout, never guessed from the value.
    - A low of 30 or less stays low (e.g. 28).
    - 39 (a sensor's LOW) is kept as sent.
    - Dexcom's error codes (1 to 12) are not kept.
  - Other glucose with no `units`: guessed from the value.
- A profile in mmol/L comes back in mmol/L in each glucose field, with the values as sent:
  - `units`, `sens`, `target_low`, `target_high`.
  - Its `units`, and the `units` of each profile in its `store`, are spelt for the identity's device: `mmol` for
    every device but one added for Loop, which gets `mmol/L`.
  - Loop's `loopSettings`: `minimumBGGuard`, `preMealTargetRange`, each override preset's `targetRange`, the running
    `scheduleOverride`'s `targetRange`.
- A profile uploaded without `units` comes back in mg/dL.
- A profile switch's `profileJson` in mmol/L comes back in mg/dL in `sens`, `target_low` and `target_high`.
- Each treatment comes back with `units`, temp targets and therapy events (e.g. Note, Sensor Change) too.
- v1 status `settings.units`: the identity's units, as Nightscout writes them (`mg/dl` or `mmol`). Followers,
  `/pebble`, `alexa` and `googlehome` use them.

### Nightscout API: dates and times

#### Time fields

- Each collection reads its time from the first of its time fields sent, in this order:
  - Treatment: `date`, `eventTime`, `created_at`, `timestamp`.
  - Entry: `date`, `dateString`, `mills`, `sysTime`.
  - Device status, activity: `date`, `created_at`.
  - Device status with neither: its loop's time, `openaps.suggested.timestamp` then `loop.timestamp`, if it is not
    more than 15 minutes ahead. If there is none, the time it arrives.
  - Profile: `date`, `startDate`, `mills`.
- A time field sent later in ms, in the same second, gives the time its ms.
- A time field that is not a time: refused (400). Exception: a treatment's `timestamp`, which is then not read.
- Each time field is written from the time: `date` and `mills` in ms, the others as `created_at` is.

#### UTC offset

- A document with a date and no `utcOffset` (e.g. an AAPS device status): the site timezone's offset at that date.
- A replace with no `utcOffset`: keeps the replaced document's offset.
- A UTC time with `Z` (Loop) and no `utcOffset`, in a treatment's or device status's `created_at`, a profile's
  `startDate` or an entry's `dateString`: the site timezone's offset. A Loop device status: its pump's
  `secondsFromGMT` (the phone's offset).
- A time with an offset (e.g. `+13:00`), or a sent `utcOffset`: kept. The first time string sent gives the offset.
- Juggluco's `-03:-30` zone in a `dateString`: read as `-03:30`.

#### Time format

- `created_at` as Nightscout writes it (JavaScript `toISOString`): UTC, three fractional digits.
  - `…23.940Z` comes back as sent, not `…23.94Z`. `…23Z` comes back as `…23.000Z`.
- Same format:
  - Treatment `timestamp`, profile `startDate`: always UTC, whatever `utcOffset` (LoopFollow).
  - Entry `dateString`: always UTC, whatever `utcOffset`. Trio's deleteGlucose finds and deletes an entry by the
    `.SSS` `dateString` it sent.
- Dates kept as sent (e.g. device status `pump.clock`, which LoopFollow reads without fractional seconds): unchanged.
- Entry `date`: kept to the ms, a fraction dropped, also when the `dateString` has whole seconds (Loop).

#### Treatment times

- `eventTime` (xDrip4iOS, Nightscout careportal) is the `created_at`.
- A `timestamp` (string or ms) with no `created_at` or `date`: the treatment's time, not its arrival time.
- With a `created_at` or `date`, a sent `timestamp` is not read, with one exception. If `timestamp` is in ms and in the
  same second, it is the treatment's time, to the ms. xDrip+ sends `created_at` in whole seconds.

### Nightscout API: identifiers and duplicates

#### Identifiers

- A record made with no `_id` (Nightscout API or site) gets a MongoDB ObjectId shape: 24 lower case hex characters,
  the second it was made, then 8 random bytes. xDrip+ deletes only treatments with such an `_id`.
- An older record's 8 character `_id` still finds it.
- An identifier over 36 characters (e.g. an Omnipod dose's `syncIdentifier`) is kept as a hash. Two with the same
  start stay two records.
- With no `_id`, the identifier is a treatment's or entry's `id` (Trio), or a treatment's `uuid` (xDrip+).
- A create that names its `identifier` keeps it. Only a document with that identifier is its duplicate.

#### Replace

- A v1 upload with an `_id` replaces that document, or creates it with that `_id` (Loop sends a changed override again
  with its `_id`, and deletes it by that `_id`).
- A create with a deleted document's identifier, or a replace of one, replaces it whatever changed (Juggluco deletes a
  treatment and sends it again).
- A v1 treatment replace (`PUT /api/v1/treatments`, or a POST with a stored `_id`) can move its time and `utcOffset`
  (Loop sends an edited carb entry or override with its `_id`).
- A v3 replace, or a v1 replace of another document, refuses a change to the date or `utcOffset`.

#### Duplicates

- Duplicate uploads are ignored.
- A treatment with the date and type of a stored one, or its identifier and date (Loop sends a temp basal or bolus again
  when it ends, Trio a temp target or override run):
  - Merged into it as a patch is. Its `_id` and the fields not sent are kept.
  - Followers get it as changed. Sent again unchanged, or with changes that do not change the document: no change.
- Treatment with no app id (`_id`, `identifier`, xDrip+'s `uuid`, Loop's `syncIdentifier`, Trio's `id`): a duplicate
  only if the stored one has no app id and the same carbs and insulin (zero is none), as in Nightscout. Else a new
  treatment:
  - A careportal note in the same second as an xDrip+ bolus: two treatments.
  - AAPS Bolus Wizard's bolus and carbs (two Meal Boluses at one date, deleted one by one): two treatments.
- Entry with the date and type of a stored one, from any device, with no `_id` or an unknown `_id`:
  - From any identity or device, on API v1, API v3 and `dbAdd`: the stored entry takes the fields sent, as Nightscout
    sets them. Its `_id` and the fields not sent are kept.
    - xDrip4iOS smooths readings: the new value, direction and raw values.
    - An xDrip+ follower uploads the looper's reading again as its own: its value, direction and `device`.
  - Followers get it as changed. Same values: no change, last modified too.
  - A reading Trio downloads (Nightscout as its CGM) and uploads with its own id, or xDrip+ sends again: one reading.
- Meter reading (`mbg`) with the date of a stored one, from any device: the same finger prick. A careportal BG Check
  that xDrip+ downloads and uploads again is one entry, xDrip+'s copy. The BG Check keeps its own glucose.

### Nightscout API: fields kept as sent

v1 and v3 return these as sent. For the fields marked \*, an update without them keeps them.

| Document                                 | Fields                                                                                     | Client     |
| ---------------------------------------- | ------------------------------------------------------------------------------------------ | ---------- |
| `mbg` entry                              | `isCalibration`\*, `sensorMgdlAtPairing`\* (mg/dL)                                          | AAPS       |
| Entry                                    | `filtered`, `unfiltered`, 0 too                                                            | AAPS       |
| Entry                                    | `delta` (mg/dL, -1000 to 1000)                                                             | xDrip+     |
| Treatment                                | `pumpId`, `pumpSerial`, `pumpType`, `endId`                                                | AAPS       |
| Bolus                                    | `isBasalInsulin`                                                                           | AAPS       |
| Bolus, profile switch                    | `icfg`: `insulinLabel`, `insulinEndTime` and `insulinPeakTime` (ms), `concentration`       | AAPS       |
| Temp basal                               | `type`\* (e.g. `NORMAL`, `PUMP_SUSPEND`)                                                   | AAPS       |
| `OpenAPS Offline` (running mode)         | `mode`\* (e.g. `DISCONNECTED_PUMP`), `autoForced`\*, `reasons`\*, `originalDuration`\* (ms) | AAPS       |
| Profile switch, effective profile switch | `originalProfileName`\*, `originalCustomizedName`\*, `originalTimeshift`\*, `originalPercentage`\*, `originalDuration`\*, `originalEnd`\* | AAPS |
| Bolus, temp basal                        | `automatic` (true or false); an SMB is saved as `true`                                     | Loop       |
| Treatment                                | `syncIdentifier` (up to 256 characters), `insulinType`                                     | Loop       |
| Carb entry                               | `userEnteredAt` (UTC)                                                                      | Loop       |
| Treatment                                | `creation_date` (UTC, `.SSS`)                                                              | iAPS       |
| Bolus                                    | `unabsorbed`                                                                               | Loop       |
| Treatment                                | `uuid`, `sensorCode`, `transmitterId`                                                      | xDrip+     |
| Profile                                  | `profile` (the name of the settings profile, up to 64 characters)                          | iAPS       |
| Treatment, profile                       | `enteredBy` (e.g. `loop://iPhone`, `Loop`, `Trio`), else its `app` (e.g. `AAPS`), else the uploading identity | All        |

- An effective profile switch is AAPS's Note with a `profileJson`.
- Other `icfg` fields are left out.
- A profile switch with an `icfg` returns it in its `profileJson` as `iCfg`. AAPSClient reads the insulin from there.
- If an effective profile switch has no `icfg`, its `profileJson` `iCfg` is kept as its `icfg`.
- Loop finds its own treatments by `syncIdentifier`, though an Omnipod dose's `_id` is a hash.
- LoopFollow shows an `automatic` bolus as an SMB, and leaves it out of its bolus stats.
- xDrip+ finds its own treatments by `uuid`. Trio needs a profile's `enteredBy` to import it.
- `extendedEmulated` (the Combo Bolus an AAPS Temp Basal gives, a JSON object): kept and returned as sent.
  - AAPS reads a Temp Basal with `extendedEmulated` as its extended bolus.
  - Its insulin is the temp basal's, so it is not counted again.
  - Over 4096 characters: left out, and the rest of the treatment kept.
- `bolusCalculatorResult` (AAPS Bolus Wizard calculation, JSON text): kept exactly as sent. Not JSON, or over 4096
  characters: left out, and the rest of the treatment kept.
- A treatment's `glucose`, `glucoseType` and `units` are kept on each type that can have a glucose (see Event groups),
  for example a Question from AAPS or a Sensor Start from xDrip+.
- A treatment `glucose` of 0 or less, or over 1000 mg/dL, is left out. The treatment is kept without a reading, and the
  site's client errors show it. AAPS sends 0 with a Bolus Wizard that used no BG.
- A treatment's `glucose` is stored with `reading_type` `treatment`, whatever its `glucoseType`. An update keeps this.
- A treatment's `glucose` is not an entry, as on Nightscout. API v1, API v3 (search, read, history, `lastModified`) and
  the sockets do not give it as an `sgv` or `mbg`. AAPS reads each `sgv` entry as a CGM reading.
  - A reading that the site puts in a treatment keeps its type. A CGM reading stays an `sgv` entry.
  - If a treatment has the entry, a replace (`PUT`) of the entry or a delete of it for good returns 409. Change the
    treatment.
  - A delete of the entries of a type does not delete it.

### Nightscout API: entries

- `sgv` for a CGM reading, `mbg` for a meter reading, never both.
- `direction`: a Nightscout name (e.g. `Flat`, `RATE OUT OF RANGE`), from any letter case or an arrow (`↗`, `↓↓`).
  - Unknown: `NOT COMPUTABLE`.
  - Empty: left out.
- `trend`: Nightscout's number for the direction (`NONE` 0, `DoubleUp` 1 ... `DoubleDown` 7, `NOT COMPUTABLE` 8,
  `RATE OUT OF RANGE` 9).
  - Only the trend is stored. The `direction` given back is made from it.
  - With a `direction`, the trend is the direction's number, whatever `trend` is sent.
  - A `trend` (0 to 9) without a `direction` gives the direction. Other trends: left out.
  - `TripleUp` and `TripleDown` have no Nightscout number: they are given back with no `trend`.
- `noise`: a whole number.
- If a reading is dated more than 15 minutes after now, the API refuses it (400 "date is in the future"). A v1 batch
  leaves it out and stores the rest. Up to 15 minutes allows for a phone clock that is fast.
  - A live updates `dbAdd`, a Nightscout connector's sync and its backfill refuse it the same way.
- Trio reads a fetch of readings as one list, and gets none if one is not valid, including readings stored before.
- Type `cal` (CGM calibration slope and intercept): accepted, not stored. The finger pricks sent with it are kept.

### Nightscout API: treatments

#### Returned fields

- Each treatment has (Loop's NightscoutKit drops treatments without them):
  - `created_at` also as `timestamp`.
  - A bolus's insulin also as `programmed`.
  - A temp basal's `temp` `absolute`, if it has an `absolute`.
- A Combo Bolus (extended bolus):
  - Kept on its insulin dose as the dose given at once, the extended dose, and the extended duration (its `duration`).
  - `insulin` up to `enteredinsulin`: `insulin` is the dose at once, and the rest is extended (Nightscout's careportal).
  - `enteredinsulin` with no `insulin`: `splitNow` of it is at once, and the rest extended. With no split, all of it is
    extended (AAPS sends `splitNow` 0).
  - `insulin` with `splitNow` and `splitExt` and no `enteredinsulin`: `insulin` is at once, and the extended dose is
    `insulin` × `splitExt` / `splitNow`. Any other treatment sent with a split is kept the same way.
  - A larger `insulin` than `enteredinsulin` (for example a patch) is the new dose at once.
  - A split outside 0 to 100 is not read.
  - Returned: `insulin` (none when all of it is extended), `enteredinsulin` (all of it), `splitNow` and `splitExt` (whole
    percents), and `relative` (the extended dose's U/hr). AAPS reads a treatment with `insulin` as a bolus, and drops a
    Combo Bolus with no `enteredinsulin`.
  - Returned with `relative`: the units an hour of the extended part, from the dose, `splitExt` and `duration`.
- `timestamp`: only API v1 and its sockets. API v3 and its storage socket leave it out (AAPS drops a treatment, or a
  page, whose `timestamp` is a date).
- A treatment with both insulin and carbs (a Meal Bolus) is one document on API v1 and v3, as Nightscout gives it.
  AAPS reads only its insulin.
- A meter reading (`mbg` entry) is only an entry on API v1, API v3 and the sockets, as on Nightscout. It is not a
  treatment. AAPS takes finger sticks only from BG Check treatments, so it does not get an xDrip+ meter reading.

#### Notes and values

- `notes`, `reason` and `reasons` of a treatment or activity come back exactly as sent, with HTML, entities and
  surrounding white space (xDrip+ adds a changed note to its own).
  - Only white space: none.
  - Over 1024 characters: cut at a character.
  - The site (pages and API) gets each note, reason and notification without HTML tags and script contents.
- Values that mean none are not stored, and are left out as if not sent: an empty string, a CGM `noise` or `rssi` of
  0, a heart rate of 0. An update with one keeps the stored value.
- `false`, and other zeros (e.g. a combo bolus's `splitNow` of 0), are kept.

#### Limits and errors

- Values far outside real use: left out, or refused when the treatment cannot be kept without them (see Value limits).
- Insulin or carbs past 500 U or 1000 g, positive or negative: 400 with the field, range and value (e.g.
  `insulin must be between -500 and 500 (was 8882.5)`). A negative value in range (to take back too much) is kept.
- A value the database refuses: 400 with the column and reason (e.g. `dose is out of range`, `notes is too long`),
  never the database's words. The server logs those.

#### Durations

- `durationInMilliseconds` (AAPS: early ended temp targets, extended carbs, therapy events):
  - Kept on create and update. Returned as sent while within a minute of the stored `duration` (not after the site
    changes it).
  - Sent with no `duration`: the `duration` is the nearest minute.
- A treatment with a duration always has both `duration` and `durationInMilliseconds`, the missing one calculated.
- A `duration` with a fraction (e.g. a Loop bolus `1.6666666666666667`, or a suspend) is kept to the ms.
- API v1 `duration`: whole minutes, the nearest to `durationInMilliseconds`.
  - A Loop bolus of 1.6667 minutes reads 2. An AAPS temp target ended at 120750 ms reads 2.
  - A bolus or temp basal of under a minute, also under half a minute (e.g. 12000 ms), reads 1, not 0. Followers read
    a 0 minute temp basal as cancelled.
  - Trio and xDrip4iOS read `duration` as a whole number and drop the page with a fraction.
- Exception, for a device added for Loop only: API v1 `duration` is the minutes of `durationInMilliseconds`, with their
  fraction (e.g. 1.6666666666666667, 0.2), as Loop sends and reads them.
  - No other client gets this (see `nsutils.ClientOverrides`).
  - API v3 and the Socket.IO broadcasts stay in whole minutes.
- API v3 and its storage socket `duration`: whole minutes (5), with the exact `durationInMilliseconds`.
  - AAPS drops a treatment, or a page, with a fractional `duration`.
  - A duration of under a minute is 1, not 0. Readers take 0 as a cancelled temp basal, or an indefinite
    `Temporary Override`.
  - AAPS reads `durationInMilliseconds` first.
- API v3 and its storage socket `protein`, `fat`, `preBolus` and `percentage`: whole numbers, the nearest to the value
  kept. AAPS reads each as a whole number, and a fraction fails the page of treatments it is in. API v1 gives them as
  sent.

#### Temp basals

- Input, in this order:
  - `absolute`: stored as the rate in U/hr.
  - Else `percent`: stored as a multiplier. A `rate` sent with it (AAPS on a percent pump) is not stored, as it is only
    the rate at the start.
  - Else `rate`: stored as the rate in U/hr.
  - Else (a cancel): stored as a rate of 0.
- `percent`: Nightscout's change from the basal, as AAPS sends it (-50 for half, 20 for 1.2x, -100 for a zero temp,
  never under -100). Stored as a multiplier (0.5, 1.2, 0).
- An update keeps the kind: the stored document has `absolute` only for a rate, so a patch of a percent (e.g. AAPS
  shortening its `duration`) stays a percent.
- Output:
  - `rate`: the U/hr at the start. For a multiplier, from the scheduled basal at the start.
  - `percent`: the change from the scheduled basal at the start. For a rate, from the scheduled basal at the start. A
    rate over 11 times that basal has no percent.
  - `absolute` and `temp` `absolute`: only for a rate. Nightscout (`getTempBasal`) reads `absolute` before `percent`,
    so a percent stays a percent for followers and AAPS.
  - The scheduled basal is the default profile's or profile switch's basal, in the profile's timezone.
  - If no profile is in force at the start: a percent has no `rate`, and a rate has no `percent`.
- Summary and daily dose: the basal during a temp basal is its rate. For a multiplier, the basal is the multiplier of
  the scheduled basal each minute, as Nightscout and AAPS read it.
- A temp basal of under a minute (e.g. `durationInMilliseconds` 43491 with `duration` 0) keeps 1 minute, not 0.
- A suspended pump: a temp basal of `type` `PUMP_SUSPEND`, as AAPS sends it.
  - From any client, a temp basal sent with `rate` 0 and `reason` `suspend`, and no `type`, is kept with `type`
    `PUMP_SUSPEND`. Loop sends a suspend so with `duration` 0, then again with its `duration` when the pump resumes.
  - Summary: if its duration is 0, the basal is 0 until the first `Resume Pump` after it, the next temp basal, or now.
    Loop and Trio send `Resume Pump` when the pump resumes.
- Any other temp basal of duration 0 is a cancel. It ends the running temp basal (careportal: no `rate`; Trio: `rate`
  0).

#### Temp targets and overrides

- Loop's `Temporary Override`: a temp target, with its correction range and insulin needs scale factor.
- Indefinite override: lasts a week. Has `durationType` `indefinite` while the override as sent is kept.
- Also indefinite, not ended as it starts: `indefinite` with a `duration` of 0, or a `Temporary Override` of 0
  minutes (the careportal sends one until cancelled).
- An override with a duration of under a minute (e.g. Loop's `0.28` when it is ended after 17 seconds) has ended.
  - It is not indefinite.
  - Its exact time is in `durationInMilliseconds`.
- A `Temporary Target` of 0 minutes cancels the running one.

#### Profile switches

- No `profileJson` (careportal, T1DCarer): comes back with none. AAPS switches to its own profile of that name.
- No `profileJson`: the summary, reports and a percent temp basal use the profile of its `profile` name. The profile
  comes from the profile store in force at the start of the switch.
  - If that store has no profile of that name, they use the default profile.
- `percentage`: a multiplier of the profile's insulin (120 as 1.2), returned as sent.
- `timeshift`: hours, as the careportal sends it, or ms when sent with an `originalProfileName` (AAPS). For all
  clients, the unit comes from the switch, not from the client. API v1 returns it as sent.
  - A shift of more than 24 hours is refused.
  - A switch made on the site has its shift in minutes. API v1 returns it in whole hours.
- API v3 and its storage socket return every `timeshift` in ms, because AAPS reads it in ms.

#### Event types

| Sent                                                                     | Stored as                               |
| ------------------------------------------------------------------------ | --------------------------------------- |
| `eventType` `<none>` (careportal, no type) with insulin and carbs        | Meal bolus                              |
| `eventType` `<none>` with carbs only                                     | Carb correction                         |
| `eventType` `<none>` with insulin only                                   | Correction bolus                        |
| `eventType` `<none>` with insulin and `notes` `Long-Acting` (Juggluco)   | Correction bolus, `isBasalInsulin` true |
| `eventType` `<none>` with no insulin and no carbs                        | Note                                    |
| AAPS `eventType` `SettingsExport` (settings exported)                    | Note                                    |
| `eventType` `Carbs`                                                      | Carb correction                         |
| `eventType` `Temporary Target Cancel` (careportal)                       | Temporary target of its duration        |
| `eventType` `Temp Basal Start` (careportal)                              | Temp basal                              |
| `eventType` `Temp Basal End` (careportal), no rate and no duration       | Temp basal of 0 U/hr for 0 minutes      |
| AAPS `eventType` `Mbg` (a meter glucose)                                 | BG Check, with its glucose              |
| `glucoseType` with the reading after a colon (e.g. `Finger: 6.7 mmol/L`) | Finger prick                            |
| AAPS and iAPS `glucoseType` `Manual` (a finger prick typed in)           | Finger prick, returned as `Manual`      |
| Another `glucoseType` (e.g. `Lab`)                                       | Kept as sent, at most 32 characters     |
| Loop and Trio `Suspend Pump`, `Resume Pump`                              | Kept                                    |
| Trio and iAPS `SMB`, `External Insulin`                                  | Insulin dose, with its event type       |
| xDrip+ `Sensor Stop`                                                     | Event group, with its event type        |
| Sensor, site or pump part change (e.g. `Sensor Change`, `Site Change`)   | Event group of its type, with no events |

- xDrip+ sends each bolus, carbs and note as `<none>`. Juggluco sends its amounts as `<none>`.
- LoopFollow and NightscoutKit read insulin and carbs only from boluses and carb corrections.
- A treatment sent as `Note` stays a Note, also with carbs or insulin.
- xDrip+ treatments after a `Sensor Stop` are kept. The site can add a Sensor Stop event group.
- v2 properties ages (`sage`, `cage`, `iage`, `bage`) and the summary use change event groups.
- Combo bolus `splitNow` and `splitExt`: fractions now and over time (70 as 0.7), returned as sent.

#### xDrip+ uploads

- A treatment is found by `find[uuid]`, with the `uuid` sent as the `_id` or as xDrip+ makes its `_id`.
- An entry batch (see `docs/clients/xdrip.md`):
  - Calibration (`type` `cal`): left out, its readings kept.
  - Reading out of range (0 or less, or over 1000 mg/dL): left out, the rest stored.
  - `sgv` of 1 to 12 (a CGM error code, e.g. a Dexcom special value): out of range. It is not glucose, so a follower
    does not show it as a severe low.
  - Only readings out of range: 200, `[]`, nothing stored. One such reading sent alone: refused.
  - Readings out of range are not counted in the 10 of the v1 batch rule, and alone do not show in the client errors.
  - Other entries with a problem (e.g. unknown `type`): as the v1 batch rule.
- Device status: an uploader battery that is not a number is left out, and the site's client errors show it.
  `uploader.battery` is the uploader battery.
- Device status: a loop status (`openaps` or `loop`) is kept as sent up to 16384 characters. The largest that an app
  sends is about 8200 characters (AAPS, with a suggested and an enacted result).
  - If a loop status is over 16384 characters, one field of it is left out, if that is sufficient.
  - If not, the loop status is left out, with its IOB and COB. The rest of the device status is kept.
  - The site's client errors show what was left out.

### Nightscout API: device statuses

- Kept:
  - Other pump fields (e.g. AAPS's `extended` with its profile and temp basal).
  - Pump clock, manufacturer, model.
  - Uploader battery, returned as both `uploader.battery` and `uploaderBattery`. With no `uploaderBattery`,
    `uploader.battery` is used.
  - Uploader `isCharging`, `name`, `timestamp`.
  - xDrip+'s Dexcom transmitter uploader fields: `days`, `daysEstimate`, `status`, `voltagea`, `voltageb`,
    `resistance`, `resistance_status`, `temperature`, `lastQueried`, `type`. A number field that is not a number is
    left out. Other uploader fields are left out.
  - Loop's override in force.
- While the status as sent is kept: Trio's pump `bolusIncrement` (LoopFollow's remote bolus step),
  `status.bolusing`, `status.suspended`, and battery `string` and `display`.
- After the status as sent is cleared: Loop's pump `pumpID`, `suspended` and `bolusing`, as sent. A follower still
  sees an older status's delivery suspended.
- The pump's state is kept as `pump_state`:
  - `suspended` if Loop sends `pump.suspended` true, Trio `pump.status.suspended` true, or AAPS
    `pump.status.status` "suspended".
  - `normal` if the pump sends one of them and it is not suspended. Else, no state.
- Out of range, not stored (the rest kept, and the site's client errors show it): uploader or pump battery below 0 or
  over 100% (e.g. Trio's `uploader.battery` -100 for an unknown phone battery), reservoir below 0 or over 10000 U.

### Nightscout API: profiles

- v1 search, newest start first: no `count` gives the newest 10 profile sets (as Nightscout), a `count` that number
  (maximum 1000).
- v3 and the socket, with no filters and no limit: the newest.
- A field of the profile set out of its limit (e.g. an `enteredBy` of 70 characters): left out, and each profile in
  its `store` kept (see Value limits).
- A profile set with no profile in its `store`: refused (400).
- Loop's `loopSettings.scheduleOverride` (override running when sent): kept as an override preset (its `duration` in
  seconds). Loop reads it back.
- Trio's remote control settings (bundle, APNS environment, team, expiry) and override presets: kept, for
  LoopFollow's Trio Remote Control. Its device token is kept as below.
- A profile sent with no `loopSettings` and no Trio remote settings (e.g. AAPS, careportal), if it is not older than
  Loop's last `loopSettings`: comes back (v1, v3, socket) with Loop's last `loopSettings`. LoopFollow can then
  control Loop.
  - A profile older than Loop's last `loopSettings`, or a Trio profile: comes back as sent.
  - A profile's own `loopSettings`: never changed.

#### APNs device tokens

- Loop's `loopSettings.deviceToken` and `bundleIdentifier`, or Trio's at the profile's top: register that app's APNs
  token for pushes to the uploading identity.
  - Production, unless `isAPNSProduction` is false.
  - Not a token: not registered. The profile is still kept.
- `deviceToken`: registered whole, up to 256 characters (Trio's are 160 hex). Longer: not registered.
- A device token is kept in one place only: its app's push registration, encrypted. The site DB does not keep it,
  with the profile or with the loop settings.
  - Loop settings kept with one before this are not changed. They come back without it, as below.
  - What is sent as a `deviceToken` and is not a token is not kept, and does not come back.
- Device tokens come back (v1, v3, socket storage) only to an identity that can change the site's data (e.g.
  LoopFollow remote commands). Read only users and devices, and the socket's `dataUpdate` to all readers, get none.
  - Each of an app's profiles comes back with the token of the app's newest registration, by an identity that may
    register Loop or Trio, if its bundle ID is the profile's. An older profile thus has the app's token now.

### Nightscout API: food and activities

- Food: `type` `food` (AAPS loads only that type).
- Food `portion`: the amount its carbs are for, as AAPS reads it. A food sent with `portions` keeps it as its `portion`.
- Food `unit` (e.g. `g`, `ml`, `pcs`), `gi`, `hidden`, `hideafteruse` and `position`: kept and returned as sent. AAPS
  reads `unit` (`g` when there is none) and `gi`.
- Food `utcOffset`: the site timezone's offset at its date, as a food keeps no offset.
- Activity (xDrip+): `type` is the activity type, a heart rate's `bpm` its heart rate, a motion's `class` its name.

### Nightscout API: Socket.IO

#### Connection

- A polling client upgrades to a websocket at once: the probe ends its waiting poll. The JavaScript client (AAPS,
  Nightscout pages) does not reconnect each minute.
- A websocket from a browser opens only from the site's own host and port: from another origin, 403. The scheme's
  default port (`:443` for https, `:80` for http) in the `Origin` or the `Host` but not both is the same origin. A
  client that sends no `Origin` opens it.
- No namespace joined in 45 seconds: closed.
- No access in 30 seconds: the socket and its connection close. Access comes from an `authorize` that can read or
  write, or a `/storage` or `/alarm` `subscribe` that succeeds.
- One IP (an IPv6 /64): maximum 30 of a site's live sessions with no access (`SOCKET_MAX_UNAUTH_SESSIONS_PER_IP`). The
  next gets 429.
- A site with all its live sessions open (`SOCKET_MAX_SESSIONS_PER_SITE`):
  - If one or more have no access, the oldest of them closes and the new session opens. Many IPs with no token
    cannot keep a follower out.
  - A session with access never closes for a new one.
  - If every session has access, the next gets 429.
- One identity: maximum half of a site's live sessions (`SOCKET_MAX_SESSIONS_PER_SITE`), 150 by default. On the
  next, its `authorize` or `subscribe` is disconnected with no answer, and the connection closes a second later.
  - The site's other identities can connect to the other half.
  - A session counts for the identity that last got access on it, until it closes. A second namespace on the same
    session does not count again.
- When the server stops, every socket closes before the last backup. No socket write gets to a site DB after it.

#### Authorize

- Token that is no one's: disconnected, no answer, as in Nightscout.
- Wrong API secret: the answer says it can do nothing.
- A refused socket's connection closes a second later: at once for a token, after the third refusal for others.
- `authorize` or `subscribe` before access uses its IP's budget on the site (`SITE_UNAUTH_PER_MINUTE_LIMIT`), as a
  failed auth request does, not the site's budget. The site's pages and followers get no 429s from it.

#### Live updates and notifications

- Live updates use the site's own settings (e.g. time zone), glucose in mg/dL.
- To each `/alarm` socket that can read:
  - A new Announcement, its notes as the message (AAPS shows it as a notification). An Announcement added on the
    site has its notification's notes as the message.
  - Each other treatment from the last 10 minutes, except Temp Basal and Temporary Override, as a `notification`
    (Nightscout's treatment notify): its event type as the title, who entered it and its notes as the message.

### Nighttroop API and client

#### JSON API and Go client

- Every site page is also a JSON API (with the JWT from sign in).
- The Go client `clients/nighttroop`, generated from the OpenAPI schema, can:
  - Call every Nightscout API v1, v2 and v3 endpoint on the site's Nightscout host, with a device's Nightscout token
    or its JWT.

#### Summary periods

- `GET /data/summary-periods/{period}-{date}` reads the day, week, fortnight or month that contains the date.
  - Dates from today back one year, in the site's time zone and week start day.
  - Other ids and dates out of range: not found.
  - A period is built from its days when it is read, with today so far while it is not over. It is not kept.
  - A day is built when it is read (see Days built when read).
- Contents:
  - Days with data, time in range, daily dose, carbs, and glucose every 5 minutes.
  - AGP: the 5th, 25th, 50th, 75th and 95th percentiles of the 15 minutes around each 5 minutes from midnight. A day's
    AGP uses the 7 days up to it.
  - `glucose_readings`, and `meter_readings` from a meter.
  - `mean` (in the settings' units), `sd`, `cv` (`sd` as a percent of `mean`) and `gmi` (3.31 + 0.02392 × the mean in
    mg/dL).
  - Percent of readings, total 100: `time_very_low` (below 54 mg/dL), `time_low`, in range, `time_high` and
    `time_very_high` (above 250 mg/dL).
  - `cgm_active`: percent of its 5 minutes, up to now, with a CGM reading.
  - `total_daily_basal`: the basal in force through a day, plus its doses of basal insulin (`is_basal_insulin`). The
    rest of the daily dose is boluses.
  - `loop_iob`, `loop_iob_basal`, `loop_iob_treatment` and `loop_cob` every 5 minutes from midnight.
- A week, fortnight or month:
  - Readings and times: all readings of its days.
  - Daily dose, basal and carbs: the mean of its days that are over, or of all its days with data if none is over.
  - Loop IOB and COB: the mean of its days at that time of day.
- A day's loop IOB and COB: the newest loop device report in that 5 minutes, else the 5 minutes before, else null.
  A kept day keeps them after thinning.

### Backups and limits

#### S3

- Without `S3_URL`: no restore on start and no backups. Production does not start without it.
- With `S3_URL`:
  - If no test upload works for about 30 seconds, and the control DB is not on the server, the server does not start.
  - If no test upload works for about 30 seconds, and the control DB is on the server, the server starts without S3:
    - it serves its sites from the DBs on the server, and restores, replicates and backs up nothing;
    - the control plane's banner says, in red, that S3 is not working and the server started without it;
    - the admin is paged with an SMS;
    - it tests S3 every 20 seconds;
    - after 3 tests in a row work, it takes the lock, then stops and exits with an error, for Fly to start it
      again with S3;
    - if S3 refuses the lock, it logs a warning and tests S3 again until 3 tests in a row work.
  - Production and staging need `S3_ACCESS_KEY` and `S3_SECRET_KEY`, not `minioadmin`, to start.
  - Production and staging do not start if `S3_BUCKET` is empty.
  - If S3 stops answering during an upload or download, the transfer fails after 30 minutes. The next backup round
    tries again.
  - If S3 takes a small request and does not answer, the request fails after 20 seconds.
    - This is the start's test upload, the versioning setup, and each read, write and delete of the lock.
    - A start then continues as for an S3 that is not working.
  - If S3 stops answering during a restore of the control DB, the restore fails after 15 minutes.
  - The server restarts by an exit with an error, when S3 works again and when its lock is taken. Fly starts it
    again: the production `fly.toml` sets the restart policy `always`.

#### S3 lock

With `S3_URL`:

- Only one server backs up to a host's folder of the bucket.
- A server takes the lock `<host>/server.lock` before it restores, backs up or replicates.
  - It writes the lock again every 20 seconds.
  - It deletes the lock after its last backup.
- While another server holds the lock, a server that starts waits. It takes the lock when the other server deletes
  it, or 60 seconds after the other server last wrote it.
- If another server takes a server's lock, that server:
  - logs an error;
  - stops replicating the control DB immediately and sends no more of it;
  - uploads no site backups;
  - then stops and exits with an error. Fly starts it again, and it waits for the lock.
- If S3 takes a write of the lock and does not answer, or refuses it because another write is in progress, the
  server keeps its lock: the lock holds the ID of the server that wrote it.
- If S3 refuses a write of the lock and the server cannot read the lock, the server keeps its lock and tries again.
- If another server takes the lock and the server stops before its next write of the lock, the server does not
  delete the lock.
- The server does not delete a lock that it cannot read.
- If S3 does not refuse a conditional write, there is no lock. The server logs an error and starts.

#### Backups

- Each site DB goes to S3 by itself. S3 keeps old versions for a retention period.
- A site written to since its last backup is backed up once that backup is an hour old
  (`SITE_BACKUP_INTERVAL_IN_SECONDS`), checked every minute by the site job, a workflow (`backup_sites`) that its schedule starts, and when the server
  stops.
- The control DB: see [Control DB replica](#control-db-replica).
- A site is written to when one of its requests writes, or when a model change (for example a connector's sync or a
  live update) changes it.
  - Each is recorded at most every 10 minutes, so a write up to 10 minutes after the last recorded one counts as
    since it.
- One tick backs up at most 500 sites, the longest waiting first. The rest wait for the next ticks.
- When the server stops, it backs up every site written since its last backup, and every live site not uploaded yet,
  with no such limit.
- A DB's backup is a consistent copy, with the writes in its write-ahead log, compressed with LZ4 as it is made:
  `data/backup/site/<letter>/<site>.sqlite.lz4`. `<letter>` is the first letter
  of the site ID.
  - A copy cut short, or one that fails, does not replace or remove the last copy.
  - The backup deletes the uncompressed `.sqlite` copy kept there before.
- An upload is a tar of the compressed copy, encrypted, and not compressed again: a site's `<host>/sites/<site>.tar.enc`,
  and an archived site's `<host>/archive/site/<letter>/<site>.tar.enc`.
- A site with no write since its last backup is not copied again, and its DB is not opened.
- A site whose copy is already uploaded is not uploaded again.
- A failed upload is tried again at the next tick.
- While S3 is off, a site uploaded before is copied at most one time each interval, not at each tick. Its copy uploads
  at the next tick after S3 is on.
- A live site that is not open is left out. The other sites are backed up.
- Each tick deletes the sites never used, then packages each site just before its backup copy. A site with no write
  is not packaged, as it does not grow.
- If a live site is not uploaded yet, such as a new or restored site, it uploads at the next tick, written or not.
- The control DB records on each site:
  - when the site was last copied, and the size of the copy on disk;
  - when it was last uploaded. If S3 is not connected or the upload fails, this time does not change.

#### Control DB replica

- With S3, the control DB is replicated by Litestream, with its defaults, as it is written.
  - Its writes are in S3 within about a second, at `<host>/litestream/control`.
  - Its last writes are sent when the server stops.
- Over HTTPS, S3 encrypts the replica with SSE-C, with a key made from the replica key of the replica generation of
  keys: the MAC key set of `KEY_SETS`, unless the control DB records a different generation.
- Each generation of keys has its own replica: `KEY_SETS` at `<host>/litestream/control`, and `KEY_SET_<NAME>` at
  `<host>/litestream/control-<NAME>`. A server that never promotes a generation has the same path and key as before.
- A start whose primary generation is not the recorded replica generation moves the replica, with no admin action:
  - it deletes the old files at the primary's path, and removes Litestream's files next to the control DB;
  - it sends the full control DB to the primary's path, with the primary's key, before the server serves;
  - then it records the primary as the replica generation, and logs the move.
  - The record does not change `updated_at` or `updated_by_identity_name` of the server settings.
  - It does not change the replica of the generation before.
  - A promote back, then a start, moves the replica back the same way.
- If the server stops during a move, a replica always restores:
  - before the full control DB is at the new path, the record is unchanged and the replica before restores;
  - after that and before the record, the new replica restores. The next start moves the replica again.
- If S3 fails during a move, the start continues with S3 off, and pages the admin.
- A restore needs only the environment: it reads the replica of each generation that is set, restores the one that
  was written last, and logs its generation. If that one does not restore, it tries the one before.
- Production and staging refuse an `S3_URL` that is not `https://`.
- A start with no `data/db/controldb.sqlite` restores it from the replica; with no replica, it starts a new server.
- The start logs which it does: keeps the control DB there, restores it from the replica, or starts a new one, as
  there is no replica or S3 is off (a warning).
- `cmd/keysets/restore_replica.go <path>` restores it by hand, with the server's config.
  - It only reads the bucket and does not take the S3 lock, so it also works while the server runs.
- A control DB is replicated only to the replica it was restored from, or first replicated to.
  - The file `controldb.sqlite.replica` next to it has that replica's address.
- If a start finds a control DB that is not known to be the replica's, as one made while S3 was off or was another
  bucket or host, it does not replicate it over the replica:
  - If S3 has no replica, the control DB is replicated.
  - If the control DB has no control admin, the server moves it to `controldb.sqlite.replaced-<time>` and restores
    the replica.
  - If the control DB has a control admin, the server starts with S3 off, and logs an error that says how to keep
    one of the two.
  - If S3 gives an error to that check, the server starts with S3 off.
- If the control DB is missing and its write-ahead log is still there, the server moves the log to
  `controldb.sqlite.replaced-<time>-wal` before the restore. The restored control DB has only the replica's data.
- If the control DB's replication cannot start, the server starts with S3 off.
- If the control DB does not open at start, as a file a disk damaged, the server restores it from its replica:
  - The one that does not open is kept as `controldb.sqlite.unopened-<time>`, with its write-ahead log.
  - The admin is paged with an SMS.
  - It is done one time. While a file is kept from an earlier time, the server does not restore again.
  - With no replica, or a restore that fails, the file is put back and the start fails as before.
  - A control DB whose migration fails is not restored: its replica has the same DB.
- A server that starts with S3 off for one of these replicates and backs up nothing until it is fixed and started
  again.
  - The control plane's banner says which, in red.
  - The admin is paged with an SMS.

#### Restore and start

- A missing control DB is restored from its replica on start (see [Control DB replica](#control-db-replica)).
  A restore that fails stops the start.
- A restore decompresses each `.lz4` copy to its `.sqlite` DB.
- A restore (on start, or of an archived site) without a backup at its `.tar.enc` key uses the old backup at the same
  key with `.tar.lz4.enc`: a tar of uncompressed DBs, compressed with LZ4 as a whole.
- `cmd/keysets/decrypt_tar_lz4_enc.go` decrypts and unpacks a backup of either kind, given its object key.
- A start removes only the staging folders that a stopped restore or archive left beside the DBs and backups.
- A start removes the temp file (`.<site>.sqlite.lz4-*`) that a stopped backup left beside the backups.
- A live or disabled site whose DB file is missing, or cannot be opened or migrated, is unavailable. The start goes on
  without it, and serves every other site.
- A site DB that cannot be migrated to the latest migration is unavailable as "migration failed", keeping the migration
  it failed at.
  - Examples: one whose migration fails, or one from a later release.
  - So is one whose restored backup cannot be migrated. Its "Site DB missing" event says migration failed.
- A site DB at the latest migration whose tables, indexes or triggers are not the ones the migrations make on a new DB
  is unavailable as "schema differs".
  - Example: one made before a migration was edited.
  - The error names a statement that differs.
  - So is one whose restored backup differs. Its "Site DB missing" event says schema differs.
- An unavailable site's requests get 503 with `Retry-After`, as a busy server's do, so its uploaders try again.
- The jobs leave an unavailable site out.
- After the start, in the background, each unavailable site:
  - Is restored from its latest S3 backup (one download a site, 16 at a time) and opened.
  - Gives the control admin a "Site DB missing" event: restored, or why not (S3 not working, not in the backup,
    restore failed).
  - One not restored is also logged as an error, and stays unavailable.
- The sites still unavailable are tried again after 1, 2, 4, 8, 16 and 32 minutes, each try logged the same way.
  - After the last, the admin is paged once with a Call, with the sites.
- A site DB that cannot be opened is moved aside while its backup is restored, and put back if the restored DB cannot
  be opened either.
- If the server cannot listen on `HOST_PORT`, it stops as on SIGTERM, with a last backup, then gives the error.
- A site DB that cannot be opened keeps its file and backup. A fixed deploy opens it with its data.
- A site creation that fails part way leaves no site or identities.
- A DB (control, site, workflow, logs or live) with a failed migration, when next opened:
  1. Goes back to the version before that migration. A warning names the DB and both versions.
  2. Is migrated again. If this fails, the error names the DB, migration and reason.

#### Stored record data

- A site keeps records only as fields, never the JSON sent. It also keeps:
  - A hash of a treatment's JSON, to tell a changed resend from an unchanged one.
  - Loop's indefinite duration.
  - A device status's pump and uploader, for fields with no column that Nightguard shows (e.g. AAPS's extended).

#### Packaging of old days

Before it backs up a site written to, at most every hour, the server packages the site's days. See `docs/retention.md`.

- Each UTC day that ended has one `cold_days` row for its CGM glucose: one value for each 5 minutes, in whole
  mg/dL, or none.
  - A 5-minute step holds its newest CGM reading. If two sources read the same glucose, the step holds the
    reading of the best source (as the glucose page shows it).
  - Only `sgv` readings are in it. A deleted reading, a meter reading, and a treatment's glucose are not. A
    treatment's glucose does not take the step of a CGM reading near it.
  - Today is not packaged.
- Each UTC day with a device status has one `cold_days` row for each number its statuses have:

  | Kind | Step | Kept to | From |
  | --- | --- | --- | --- |
  | `iob`, `iob_basal` | 5 minutes | 0.01 U | The loop's IOB, and its basal part |
  | `cob` | 5 minutes | 0.1 g | The loop's COB |
  | `pump_reservoir` | 1 hour | 0.1 U | The pump's reservoir |
  | `pump_battery` | 1 hour | 1 % | The pump's battery |
  | `phone_battery` | 1 hour | 1 % | The battery of the loop's phone, not of a phone with no loop |
  | `pump_suspended` | 5 minutes | 1 | 1 if the pump says it is suspended, 0 if it says it is not |

  - A step holds the number of its newest device status.
  - Today is packaged too, as far as it is.
  - The site is packaged before its device statuses are thinned. A day keeps its values after its device statuses are
    thinned or deleted, and gets the values of a device status written late.
  - A kind with no number in a day has no row.
- Each UTC day that ended has one `cold_days` row for each kind of treatment it has, a value for each 5 minutes:

  | Kind | Kept to | A step holds |
  | --- | --- | --- |
  | `basal_rate` | 0.001 U/hr | The mean basal rate in force: the profile's, with its switches and the temp basals |
  | `insulin_bolus` | 0.001 U | The insulin given as boluses |
  | `insulin_basal` | 0.001 U | The basal insulin injected (long acting insulin) |
  | `carbs` | 0.1 g | The carbs eaten |

  - An extended bolus is in the steps it is given in. If it goes past midnight UTC, the part after is in the next
    day.
  - A step with no insulin or no carbs has no value. A day with no profile has no `basal_rate`.
  - The total of a day's `basal_rate` divided by 12, with `insulin_basal`, is the day's basal. The total of
    `insulin_bolus` is its boluses.
  - The last 2 days that ended are packaged in each run, and each day with a treatment written since the run before.
  - If a treatment is deleted, its day is packaged again without it.
- Each UTC day that ended and has events has one `cold_days` row of kind `events`: a list, oldest first.
  - Events are: a meter reading; a CGM reading with a note; a treatment's glucose; a food intake; an insulin dose a
    loop did not give; a temp target; a profile switch; an activity; a notification; a treatment with no event
    (example: a site change).
  - Not events: a CGM reading with no note, a loop's insulin dose, a temp basal, and a deleted record.
  - An event has `k`, its table, and each column its table's policy keeps that has a value. It always has its
    `id` and `occurred_at`. It does not have the app or device that sent it.
  - An event has the `group_type`, `entered_by` and notes of its treatment, if the event has none of that name,
    and `group_id`, the ID of its treatment.
  - A profile switch has its name, percent, timeshift and duration, and its profile: its basal rates, ratios,
    sensitivities, targets, DIA, units and timezone.
  - An AAPS running mode (`OpenAPS Offline`) has its `mode`, `autoForced`, `reasons`, `originalDuration`,
    `duration`, `durationInMilliseconds` and `reason`.
  - Before its own events, the day has `in_force`: the events from before the day that were in force when it
    started. These are the newest profile switch with no end, each newer profile switch that is not over, and
    the newest temp target if it is not over.
  - A day with no event of its own has a row if something is in force when it starts.
  - If an event is deleted, its day is packaged again without it.
- The body of a row is packed bytes. Its first bytes say its version (1) and its shape (series), and its step and
  scale. A body with a version or a shape the server does not know is an error.
- A run packages only the days that had a CGM reading written, changed or deleted since the run before. A site that
  was never packaged has all its days packaged. The control site's **Package** packages all days.
- If `RETENTION_DELETE_ROWS` is `false`, the server deletes no reading. The default is that it deletes.
- Unless `RETENTION_DELETE_ROWS` is `false`, the server deletes the CGM readings older than `RETENTION_HOT_DAYS` days
  (default 31, minimum 3).
  - Only a reading whose day was packaged after the reading was last written is deleted.
  - Kept as rows: a meter reading, a reading with a note, and a reading a treatment refers to.
  - If a reading is written late for a day whose rows are deleted, the day keeps its values and gets the new one.
  - If a reading of such a day is deleted, its 5-minute step is cleared.
- Each table of a site DB has a retention policy (`data/retention`). A table with no policy fails a test.

#### Cold Storage page

- Cold Storage is a Data page: the last of Data's side tabs, under **Storage**. The page search also finds it. It is
  not in the account menu or the Settings side tabs.
- It is for a site's admins. Other identities do not see its tab (403 from the API).
- It is at `/cold-storage`. The old address, `/usage/cold-days`, and an old address of a day go to it (301).
- It lists the site's cold days in a table, as the Data pages do: the UTC date, the kind (example: `glucose`), the
  shape and version, the step, how many steps have a value, the least and greatest value, the size in bytes, and when
  it was packaged.
- It shows how many cold days the filter has and their total size.
- If no day is packaged, it says so and says when a day is packaged.
- Filters, above the table:
  - **Kind:** all kinds, or one kind the site has (`kind`).
  - **After** and **Before:** only the UTC days after a date (`date_gt`) or before a date (`date_lt`). The days of
    those dates are not included.
  - **Filter** applies them. **Clear** removes them.
  - If a date is not a day (example: `2026-13-01`), the API returns 400.
  - If no day matches, it says "No day matches the filter."
- **Newest first** and **Oldest first** sort the days by date (`order=oldest`). The filter stays.
- It shows 100 cold days. The pager moves through them (`limit`, at most 1000, and `skip`). The filter and the order
  stay.
- If a cold day is marked to be packaged again (a record of its day was deleted for good, or moved), the table and
  the opened day say "To be packaged again", not a date. The opened day says why. The API gives `stale` `true`.
- If a day of events had more events than fit, the table shows how many are not kept, and the opened day says so
  in an amber note. The API gives the number as `dropped`.
- A day of kind `events` shows shape `events`, how many events it has, and no step.
  - Opened, it shows each event: its UTC time, its table, and its kept columns as JSON.
  - If something was in force when the day started, it shows that first, each with its UTC date and time.
- An opened day has links to other cold days, so that the list is not necessary:
  - the day of its kind before it and the day after it, each by its date. If there is none, the button is disabled;
  - each kind that the site has, with its own kind marked. If its UTC day has no cold day of a kind, that button is
    disabled;
  - **AGP report of this day**. If the day is not in the last year, the button is disabled.
  - The buttons are the same and in the same places on each day, so they do not move from day to day.
  - The API gives the dates as `previous` and `next`, and the kinds as `kinds`.
- An opened day of a series is drawn above its values: a mark for each step that has a value, across the UTC day
  from 00:00 to 24:00, from its least value at the bottom to its greatest at the top, with both numbers. A gap in
  the day shows as a gap in the marks. A day of events has no graph.
- A date opens the day: its version, shape, packing (change or change of change, with DEFLATE or not), step,
  scale, values, size and packaged time, then each value with the UTC time its step starts.
  - A value shows as the number that is kept. Glucose is in mg/dL, whatever the units of the site.
- If the server cannot read a day's bytes (example: a version it does not know), the row and the day say "Not
  readable by this server".
- A kind and date with no cold day is 404.
- The page is read only. Its only form is the filter, and there is no API to create, change or delete a cold day.

#### Entries of packaged days

Unless `RETENTION_DELETE_ROWS` is `false`, the Nightscout API makes the CGM `entries` of the days older than
`RETENTION_HOT_DAYS` from `cold_days`.

- A search of `entries`, newest first or oldest first, gives the made entries with the entries that are rows, in
  order of date. `count` and `skip` page through them as one list.
- A made entry has `type` `sgv`, the glucose of its 5-minute step, and the start of the step as its `date`.
- Its `_id` is 24 hex digits: 8 of its time in seconds, then `c01dc01dc01dc01d`. It is the same in each search.
- A 5-minute step that has a row (example: a reading with a note) is given one time, as the row.
- Searches that have made entries: by `date`, by `type` (if `sgv` matches), by `sgv`.
- Searches that have rows only: by `device`, app, `_id`, the time a record was written or changed; a search of
  deleted records; a search sorted by `srvModified` or `srvCreated`; API v3 `history`.
- A made entry is read by its `_id`. If its 5-minute step has no glucose, the API gives 404.
- A delete of a made entry by its `_id` clears its 5-minute step of the cold day. Then it is in no search and no
  report, and its `_id` gives 404.
- A made entry cannot be changed by its `_id`.
- A made treatment is not read or deleted by its `_id` (404).
- If `RETENTION_DELETE_ROWS` is `false`, a search reads rows only.

#### Delete of packaged treatments

Unless `RETENTION_DELETE_ROWS` is `false`, the server deletes the treatments and events older than `RETENTION_HOT_DAYS`
days: insulin doses, food intakes, temp basals, temp targets, activities, notes and profile switches.

- If `RETENTION_DELETE_ROWS` is `false`, the server deletes none.
- Only a row whose day's `events` cold day was written after the row was last written is deleted.
- No row of the last `RETENTION_HOT_DAYS` days is deleted, of any table. Example: an activity of today stays a row.
- Activities, temp targets and notes older than `RETENTION_HOT_DAYS` days are deleted with no 24-hour wait, when
  that cold day has them.
  - A treatment with no event, such as a site change, or with only those events, is deleted at the same time.
  - If the day is packaged again, it keeps their events. A note that a person deleted is not brought back.
  - A temp target in force at midnight stays in force in the next day, after its row is deleted.
- Other rows are deleted only when that cold day is 24 hours old. Their series are made from rows.
  - If a day is packaged again with no change and no row of it written since, its cold days keep their time. A
    second **Package** does not make the wait start again.
- The day's cold days keep the carbs, the insulin, the basal rate and the events of the deleted rows.
- A treatment is deleted with its events. An event of a treatment that is not deleted is not deleted.
- The newest profile switch with no end is not deleted. A profile switch that ends in the hot days is not deleted.
- The newest AAPS running mode (`OpenAPS Offline`) with no end is not deleted. A running mode that ends in the hot
  days is not deleted.
  - Its length is `originalDuration`. If it has no `originalDuration`, its length is its `duration`. A length of 0 is
    no end.
  - A running mode that a newer one with no end replaced, that is over, or that is deleted, is deleted.
- A treatment of the hot days is not deleted.
- If a day has more events than a cold day holds (16 KB packed), the cold day keeps the most important, as many as
  fit, and says how many it does not have (`dropped`). The server logs a warning, and deletes the rows of all.
  - The order: food and insulin a person gave, then a meter reading or a reading with a note, then a profile
    switch or a temp target, then a treatment with no event, then an activity, then a notification.
  - In one group, the oldest are kept first. What was in force when the day started is always kept.
- A day with a row written, but no event, is packaged with no events, so its rows are deleted. Examples: a day
  whose only meal was deleted; a day with only temp basals, on a site with no profile.
- A day with deleted rows is not packaged again. A treatment written later for that day stays a row, and the day's
  cold days do not change.

#### Treatments of packaged days

Unless `RETENTION_DELETE_ROWS` is `false`, the Nightscout API makes the `treatments` of the days older than
`RETENTION_HOT_DAYS` from the days' cold events.

- A search of `treatments`, newest first or oldest first, gives the made treatments with the treatments that are rows, in order
  of date. `count` and `skip` page through them as one list.
- A made treatment has the `_id`, `eventType`, `created_at`, `enteredBy` and notes it had, and what its events
  kept (example: `carbs`, `insulin`, `duration`, `targetTop`, `targetBottom`, `reason`).
- A made AAPS running mode has its `mode`, `autoForced`, `reasons` and `originalDuration`. If it does not, AAPS
  shows the loop as disabled.
- A treatment with two events (example: a meal with its bolus) is one made treatment.
- A treatment that is a row is given one time, as the row.
- Searches that have made treatments: by date (`created_at`, `date`), by `eventType`.
- Searches that have rows only: by another field (example: `carbs`, `insulin`, `enteredBy`, `duration`); a
  search of deleted records; a search sorted oldest first or by `srvModified`; API v3 `history`.
- A made treatment is not found by its `_id` (404).

The API makes the automatic boluses of a loop (a dose saved with `automatic` `true`: Loop's boluses, and the SMBs
of AAPS, Trio and iAPS) from the `insulin_bolus` cold day:

- A made automatic bolus is one treatment for each 5-minute step in which the loop gave insulin.
  - Its `insulin` is the insulin of the step, less the insulin that the doses of the cold events give in the step.
  - If the loop gave two boluses in one step, they are one made bolus with their total.
  - If the result is less than 0.002 U, no bolus is made.
- It has `eventType` `Correction Bolus`, `automatic` `true`, `enteredBy` `nighttroop`, and the start of the step as
  its `created_at`.
- Its `_id` is 24 hex digits: 8 of its time in seconds, then `c01dc01dc01dc01d`. It is the same in each search.
- If a step has an automatic bolus that is a row, no bolus is made for that step.
- No bolus is made for a day if its `events` cold day, or one of the 7 days before, has `dropped` events or is not
  there. The doses of a person are then not known.
- A search by `eventType` gives them only if `Correction Bolus` matches.
- A made automatic bolus has `eventType` `Correction Bolus`, whichever app sent it. The cold day keeps the insulin, not
  the type: an AAPS `type` `SMB` or a Trio `SMB` treatment is not kept.
- A temp basal is not made. The `basal_rate` cold day has the rate in force, but not which part was a temp basal.

#### Device status thinning

Before it backs up a site written to, at most every hour, the server thins its device statuses:

- Loop status (`openaps` or `loop`): kept as sent for 1 day. Followers (e.g. LoopFollow) read a day of statuses.
  - If a status is more than 1 day older than now and its device's newest status, the predictions are removed.
  - Predictions are Loop's `predicted.values`, and the `predBGs` in `suggested` and `enacted`.
  - The `consoleLog` and `consoleError` that AAPS sends in `suggested` and `enacted` are removed with the predictions.
  - All other fields stay as sent, e.g. `name`, `timestamp`, `iob`, `cob`, `recommendedBolus`, `enacted`,
    `predicted.startDate`, and `suggested.bg`, `ISF`, `eventualBG`.
  - The status does not get a new `srvModified`.
- Pump as sent: kept only on each device's newest status with one.
  - A newer status without one does not change this.
  - The others keep their pump's battery, reservoir, clock, manufacturer, model, `pumpID`, `suspended` and
    `bolusing`.
  - The Nightscout API returns them as `pump`.
- Statuses kept for each device: all of the last hour, then the newest in each 5 minutes to 7 days old.
  - The device's newest and deleted statuses are kept.
  - All statuses over 7 days old are deleted, also newest and deleted ones.
  - Before a status is thinned or deleted, its IOB, COB, pump reservoir, batteries and whether its pump was
    suspended are packaged into its day's cold days (see Packaging of old days). Those are kept.
- The job reads statuses written since the last backup of the site, or in the last day if that is longer.
  - It also reads statuses that became 1 day old in that time.
- The control site's **Package** reads all statuses.
  - It also clears those older than a day (e.g. a device's newest from before it stopped reports for a day).
- Then the job deletes loop settings that no profile or device status refers to, except each app's last seen.
- After it packages and thins a site, the job shrinks the site's DB if 10% or more of it is free pages. Thus
  the disk space of deleted rows is given back. If less is free, the next records fill the free pages.

#### Thinning of a site far over its size limit

If a site's DB is over 1.5 times its DB size limit (30 MB at the 20 MB default), the backup also thins its
device statuses harder:

- It clears the JSON of device statuses over 1 day old: loop status, override, pump and uploader.
  - Each device's newest status keeps its JSON.
- It changes no other record. A reading, a treatment or an event is deleted only after its day is packaged (see
  Packaging of old days), so no data is lost.
- The job measures the DB without its free pages, to find if the site is over 1.5 times its limit.
- If it changed records, the job records the new DB size. A "Site thinned" event by "size limit" shows the size
  before and after.
- If the DB is not on disk (in memory), or the site has no limit, the job does not do this.
- Records keep their `updated_at`, so clients do not read them again.

#### Rate limits

- Reads and writes are rate limited for each site, identity and IP. Live sessions are capped for each site and identity.
- A Nightscout request that fails auth, or needs none, uses its IP's budget on the site
  (`SITE_UNAUTH_PER_MINUTE_LIMIT`). One with a valid token does not.
  - An IP with no budget left is refused before its token is checked.
- IP limits (requests, sign ins, recoveries and site creation) cover the whole IPv6 /64.

#### Abuse flag

- The server flags a site for abuse if its DB is over 3 times its DB size limit (60 MB for a 20 MB limit).
  - The server uses the DB size on disk at each write, not the size it recorded last.
  - If the size or the limit is not known, the site is not flagged.
- Each write of a flagged site also spends the site's flagged writes limit: 12 a minute, burst 36
  (`SITE_POST_FLAGGED_PER_MINUTE_LIMIT` / `_BURST`).
  - All identities, the site pages and API, the Nightscout API and live updates share this limit.
  - A v1 upload or a live update upload costs one flagged write for each record.
  - Over it: 429, with `Retry-After` and the message `Too many writes: this site's data is far over its storage limit`.
  - Live updates: the write is refused with that message.
- Reads of a flagged site, and sites that are not flagged, do not change.
- Over 4 times its DB size limit (80 MB for a 20 MB limit), each write that adds to the site's DB is refused, however
  many flagged writes it has left, by its DB size on disk then:
  - The Nightscout API's writes, and the site's data and presets created or changed: 429, with `Retry-After: 3600`
    (the hour thinning takes) and the message `This site's data is far over its storage limit, so nothing more is
    stored until some is deleted or the site is thinned`.
  - Live updates (`dbAdd`, `dbUpdate`, `dbUpdateUnset`): refused with that message.
  - Its connectors' syncs and backfills store nothing.
  - Deletes, its settings, identities and sign in and out still work, so the site can be made smaller.
- A request's IP is its TCP peer.
  - Behind a trusted proxy (`TRUSTED_PROXIES`): the hop before it in `X-Forwarded-For`, or on Fly.io `Fly-Client-IP`.
  - Any other peer that sets these headers keeps its own IP's limits.

#### The steps of a request

- One file, `utils/pipeline/pipeline.yml`, has each step that a request goes through before its handler, with the
  status it answers when it refuses, and each list of steps in order: those of every request, those of each router,
  and those of each group of routes. [docs/pipeline.md](docs/pipeline.md) draws them.
- Each router makes its middleware from a list of that file, in the order of the file.
- The code of a router also says which lists follow a list. The server does not start if they are not those of the
  file.
- `docs/pipeline.md` also draws each journey of a request: the lists from the first to the handler, with each step
  numbered in the order that it is done.
- The server does not start if the code of a router gives a step that its list does not have, or if the list has a
  step that the code does not give.

#### Events

- One file, `data/events/events.yml`, has each named event of the server, with whether it is kept in the events
  table, and each listener, with the events it hears. [docs/events.md](docs/events.md) draws who hears what.
- `go generate` makes the Go names of the events and the listeners from that file. Code can publish only an event of
  the file, and can listen only as a listener of the file.
- A listener hears only the events of its `on` list. A listener that the file does not have hears nothing.
- A change of one of a site's rows is an event with the name of the model and the action, for example
  `glucose_reading.created`. It is not kept.

#### Abuse levels

- One file, `utils/levels/levels.yml`, has the score at which each abuse level starts (`site_abuse`), and the size at
  which each level of a site's storage starts, with what the server does at it (`site_storage`).
  [docs/levels.md](docs/levels.md) draws them. The server gets each level from that file.
- Every 5 minutes, the site measurement gives each open site an abuse score from 0 to 1, and keeps it on the site.
- The score has these signals, each from 0 to 1:
  - Size: 0 at or under its DB size limit, 0.4 at 2 times it, 0.8 at 3 times it, 1 at 3.5 times it or more.
    - If the size or the limit is not known, this signal is 0.
  - Connectors: from the most failed syncs in a row (c) of the site's connectors that are on, c ÷ (c + 5), at most 0.39.
    - One failed sync: 0.17. Two in a row: 0.29. Four or more: 0.39.
    - One sync that works sets the connector's count back to 0.
    - A connector that is off is left out.
- Each signal raises the score, and they add up: score = 1 − (1 − size) × (1 − connectors). Only the size can make
  the score 0.4 or more alone.
- The score gives the level:

| Level    | Score        |
|----------|--------------|
| Good     | under 0.2    |
| Fair     | 0.2 to < 0.4 |
| Over use | 0.4 to < 0.6 |
| Abusive  | 0.6 to < 0.8 |
| Blocked  | 0.8 or more  |

- Control admins see each site's level and score on the sites list and the site page.
  - Grey: Good and Fair.
  - Amber: Over use.
  - Red: Abusive and Blocked.
- The server does not treat a site differently by its level yet. The [abuse flag](#abuse-flag) and the
  [thinning of a site far over its size limit](#thinning-of-a-site-far-over-its-size-limit) still use the DB size.

#### Server load

- Past `REQUESTS_IN_FLIGHT_PER_CPU` requests at once and a `REQUESTS_BACKLOG_PER_CPU` queue (up to 5 seconds):
  503 at once, with `Retry-After`.
  - A quarter of each is kept for Nightscout API uploads.
  - New glucose readings have a share before those: a `POST` to the Nightscout API `entries` (v1 or v3) of at most
    16 KiB that gives its `Content-Length`.
    - The share is `REQUESTS_IN_FLIGHT_PER_CPU` divided by 8 more requests at once, with a queue of
      `REQUESTS_BACKLOG_PER_CPU` of its own.
    - When bulk uploads (a backfill, treatments, device statuses) fill the uploads' share, another site's new reading
      is stored at once.
    - A site has one request in this share at a time. Its other uploads use the uploads' share.
    - If this share and its queue are full, a new reading gets 503 with `Retry-After: 5`.
  - Never refused this way, known by route only: `/health`, `/socket.io/` and `/<section>/<collection>/events`.
  - Other requests with `Accept: text/event-stream` are still refused when busy, and time out after 30 seconds.
- Each DB serves many reads at once. One slow read does not stop the others. Writes take turns and do not fail.
- A busy DB keeps its connections open between reads. A quiet site's DB closes all of them.

#### Unknown sites

- A site that does not exist, or is disabled, archived or deleted:
  - Pages and API: 404 `{"status": 404, "message": "site does not exist"}`.
  - Nightscout API: 410 Gone `{"status": 410, "message": "site does not exist"}`.
- A site that cannot be looked up (e.g. the server is too busy): 503 with `Retry-After`.

#### Record and size limits

- Any request returns at most 1000 records: site pages and API, Nightscout API and live updates. A Nightscout API
  search of readings (entries) returns up to 2880.
- A v1 upload holds at most 5000 records. Each 100 past the first costs a write against the site's and identity's
  limits.
- A live update upload holds at most 100.
- A site holds at most 20 live update streams (`/<section>/<collection>/events`) open, and one identity at most 10.
  Past either: 429.
- A Nightscout API delete of a treatment or entry type deletes at most 1000, newest first, and says how many.
- A body over `MAX_REQUEST_BODY_BYTES`: 413. With no length given, reading stops at the limit and it is a bad body.
- A body up to `MAX_REQUEST_BODY_BYTES` is read in full on each router. Example: a v1 upload of 5000 readings (about
  1 MB) stores all 5000.
- A form field name with dots, as `a.b`, nests to 8 levels at most. Dots after the 8th level stay in the last name.
- A site DB uploaded to the control site (`POST /sites/{id}/db`) can be up to 512 MB. A site DB larger than
  `MAX_REQUEST_BODY_BYTES` uploads, and the site has its data.
- Headers over 64 KiB: 431.

#### Security headers

- Every response, on every host: `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`,
  `Content-Security-Policy` with `frame-ancestors 'none'; base-uri 'none'; object-src 'none'`,
  `Referrer-Policy: same-origin`, and `Cross-Origin-Opener-Policy: same-origin`.
- With `HOST_PROTOCOL=https`, also `Strict-Transport-Security: max-age=31536000; includeSubDomains`.
- If the request is to a signed in page or JSON of a site or the control site, the response has
  `Cache-Control: no-store`. After a sign out, Back in the browser does not show the data again.

## Identity

### Roles

- One file, `utils/can/can.yml`, has each rule on what a role can do. The server reads it at its start, and asks it
  for each permission. [docs/permissions.md](docs/permissions.md) shows each rule as a table of the roles.
- The server does not start with a file that names a role that it does not have.

| Role | Signs in to the site | Nightscout API | Changes data | Manages identities and connectors |
| --- | --- | --- | --- | --- |
| Admin | Password and TOTP | No | Yes | Yes |
| User | Password | Yes | Yes | No |
| Read only user | Nightscout token | Yes | No | No |
| Clinician | Password | No | No | No |
| PWD phone (the loop's phone) | Nightscout token | Yes | Yes | No |
| Caregiver device (`device_read_write`) | Nightscout token | Yes | Treatments only | No |
| Read only device | Nightscout token | Yes | No | No |

- An identity has one of these roles, and a control identity is an admin or a reader. The server stores no other role,
  however the identity is made (the site pages, AAPS pairing, setup or recovery).
  - The control DB does not list the roles of a site's identities, so a new role needs no migration. The server's
    code refuses a role it does not know.
  - If a row has a role the code does not know, the identity can do nothing: each request it makes gets 401 or 403.
- A connector has one of the types the code knows (`nightscout`, `dexcom`, `libre`, `virtual`). The control DB does
  not list them.
  - A connector cannot be made with another type (400).
  - If a row has a type the code does not know, its sync fails with an error, which the Connectors page shows.
- The DBs also do not list these values, so a new one needs no migration. The server's code writes only a value it
  knows:
  - A set of loop settings has an app (`loop`, `trio`, `aaps`) and a source (`profile`, `devicestatus`). If a row has
    another app, it is given with no `deviceToken`, and its changes show each number as it was sent.
  - A device status has the loop name `openaps` or `loop`, or none. If a row has another loop name, the Nightscout API
    gives it with no `openaps` and no `loop`.
  - A glucose reading has the type `sgv`, `mbg` or `treatment`. `POST /data/glucose` with another type returns 400,
    and a connector's sync does not keep a reading of another type. If a row has another type:
    - The Glucose page shows the row with its type as it is stored.
    - The summary, the graphs, the alarms and the cold days of glucose do not read the row as glucose.
    - The Nightscout API gives the row as an entry of its type with no `sgv` and no `mbg`.
  - An alarm and snooze machine has an alarm type the code knows. If a row has another alarm type, the checker does
    not read it.
  - Push Credentials and Push Devices have a provider (`apns`, `fcm`). Another provider is refused (400). If a row has
    another provider, no push is sent, and the push fails with an error.
  - The workflow DB does not list the alarm types, and the live DB does not list the connection kinds. The site API
    snoozes only an active alarm (404 for another).
- A Caregiver device is for a carer's or follower's app, such as LoopFollow, Nightguard or T1D Carer. On the
  Nightscout API:
  - It reads everything.
  - It adds, changes and deletes treatments, adds a device status, and reads and writes settings.
  - It cannot add readings or profiles, or change or delete readings, profiles or device statuses: 403.
  - If its treatment has a `glucose`, the reading is a treatment's (`treatment`), as for any identity, also with
    `glucoseType` `Sensor`. The treatment is returned as sent. Alarms and loops do not use it as a CGM reading.
  - If it sends a device status with the `_id` of a stored one to API v1 `POST`, the stored one does not change and is
    the answer.
  - On the socket, `authorize` gives it `write` false and `write_treatment` true. Its `dbAdd`, `dbUpdate`,
    `dbUpdateUnset` and `dbRemove` have the same permissions as on REST. If it does not have the permission, the
    answer is `Not permitted`.
- On the site API, with the JWT from `/api/v2/authorization/request`, a Caregiver device:
  - Reads all the site's data.
  - Adds, changes and deletes event groups, insulin, food, temp basals, temp targets, profile switches, activities and
    notifications.
  - Cannot add, change or delete glucose readings, device statuses, profiles, food presets or loop settings: 403.
  - Cannot put a glucose reading in an event group, as the delete of a group also deletes its events: 403.
  - Changes its own settings, alarms and push registrations.
- The Users & Devices page names it "Caregiver".
- The Users & Devices page has a table, "What each role can do", with a row for each role:
  - what it can do, in plain words;
  - whether it signs in to the site;
  - its permissions on the Nightscout API, as the server gives them (for example `api:*:read`), or None.
  - On a phone, each role is a block, not a row: its name, what it can do, then the other two with their headings
    before them. Nothing is cut off.
- On a phone, each identity's switch and Manage menu stay at the right edge of its table's card, in reach, while
  the table's other columns scroll sideways under them.
- A new site has an admin, a PWD phone and a read only device.
- A site has at most `MAX_IDENTITIES_PER_USER` identities.
- An admin adds a clinician as a user with the Clinician role:
  - A password, but no TOTP or Nightscout token.
  - Any page opens the printable report, with Print and Sign out, and no header, menus or tabs.
  - All else is refused (site data, own settings, password, Nightscout API).
- A clinician's credentials have a **Report link** to copy, `<site>/report?token=…`. They show it when the clinician is
  added, and when its password is reset. Other roles have no report link. There is no other way to get one.
  - The link opens the printable report with no sign in.
  - The link has all it needs: the site and the clinician, signed by the server. Nothing is kept for it.
  - It has no expiry. If the clinician's password is reset, or they are disabled or deleted, it is refused (401).
  - A link of one site does not work on another site. A changed link is refused.
  - The report has Print, and no Sign out. The page sets no cookie, is not cached, and sends no referrer.
  - Each opening is a "Signed in" event of the clinician. The link's token is redacted from the logs.
  - A request that does not open the report is not an event: a request for JSON (404), and a request over the
    site's report limit (429).

### Signing in

#### Password and TOTP

- Admin: password, then TOTP code. Users: password.
- While the password or the TOTP code is checked, its **Sign In** button is disabled. A second click sends nothing.
- The TOTP step accepts only the pre-auth token from the same site's password step.
- TOTP code fields (sign in, setup, a new site's code check) drop typed or pasted letters.
- A screen reader reads a name for each box of a sign in or setup TOTP code, e.g. "Verification code, digit 1 of 6".
- A click on the label of a sign in or setup TOTP code puts the focus in its first box.
- A screen reader reads a name for the button that shows or hides a password.
- A code that is not six digits is refused as wrong.
- A TOTP code signs an identity in once, on the site (page or API) or in control:
  - While it is still valid, it or an earlier code is refused as wrong.
  - Another identity with the same secret can use it.
  - A new site's or the setup page's code check does not use it up.
  - `123123`, the fixed code of dev and test servers, is not one time.

#### Passkeys

- "Sign in with a passkey" on the sign in page signs in the identity whose passkey the browser has, with no name,
  password or TOTP code.
- A passkey works only on its own site's address.
- Stored: only its ID, public key, flags and sign count. Never the authenticator model or attestation.
- A disabled identity's passkey does not sign in.
- Passkey sign ins are rate limited for each IP, and for each site from all IPs at a much higher rate.
- Each passkey sign in or add, on a site or control, finishes once. Its challenge is kept 5 minutes, then removed.
  A repeated finish is refused.
- A passkey sign in or add finishes only from the IP that started it. Each IP keeps its 5 newest unfinished ones.
- If one IP starts many passkey sign ins, it removes only its own oldest. Other IPs' sign ins still finish.
- A passkey sign in or add, on a site or control, reads only the first 64 KiB of its finish. A longer body fails.
- If a passkey counts its sign ins and its count did not go up, the sign in fails and its count is kept. A copy of its
  key answers so. A passkey that counts nothing (always 0), as a synced one, signs in. This is on a site and control.

#### Sign in help

- The sign in page has **Trouble signing in?**, closed until clicked. Opened, it says:
  - a person's username and password come from the site's admin, who can give new ones;
  - an app, such as AAPS, Trio or xDrip+, does not sign in there: it uses the Nightscout URL and its own token;
  - an admin who cannot sign in gets back in with the backup key, with a link to the recover page.

#### Refused sign ins

- Sign in attempts are rate limited for each IP, and for each name from all IPs at a much higher rate
  (`SITE_LOGIN_NAME_PER_MINUTE_*`).
  - Wrong passwords, passkeys or backup keys from one IP use only that IP's attempts.
  - An attempt that one limit refuses uses none of the other.
  - Refused: "Too many sign in attempts. Wait a minute, then try again."
- A sign in reads only the first 1024 bytes of its body. A longer body is a failed sign in, and uses no attempt.
- A disabled identity cannot sign in.
- Same status and message as a wrong password or secret, and a password check all the same:
  - A site or control sign in with a name that does not exist.
  - A Nightscout token whose name or role has no identity, or that is for an admin or an identity with TOTP.
- If a device sends a Nightscout token again in 1 hour, the server uses the result of the first password check.
  - A refused token is refused, and a correct token is accepted, with no second password check.
  - If the identity gets new credentials, the server checks its new token again.
- Site sign in inputs: no placeholders. Marked not valid only after a failed attempt, until the next.
- Devices use their Nightscout token as a token, as an API secret, or for a JWT.
- A JWT is valid from the moment the server gives it. This includes the JWT of a device that was made or reset in the same millisecond.
- The server checks the signature of a site JWT one time, then remembers the result until the JWT expires.
  - Each request still reads the identity: a disabled or deleted identity, or one with new credentials, is refused.
  - A JWT that is not valid is checked each time.
- A sign out, on a site or control, ends that sign in on the server. Its JWT gets 401 after, as a cookie or a Bearer
  token, until it expires.
  - Other sign ins of the same identity, and its devices' JWTs, still work.
  - The server keeps the 100 newest sign outs of each site, so one site cannot remove another site's sign outs.
  - The server keeps sign outs in memory: after a restart, a JWT signed out works again until it expires.

#### End of sessions

- A password or TOTP change signs out the identity's sessions.
- An admin's reset, on the site or in control, also removes its passkeys.
- Disable, delete, or a password or TOTP change also ends the identity's open connections:
  - Socket.IO writes are refused at once, and sockets disconnect within 1 minute.
  - Live update streams end within 30 seconds.
- A page left open after its sign in ends goes to the sign in page when its live updates reconnect. It does not retry
  them again and again.

### Users & Devices

#### Add users and devices

- An admin adds users and devices. Their credentials show one time, in a dialog:
  - Named for the identity, and takes the focus.
  - Each credential has a copy button. "Copy all" copies all of them.
  - Copy buttons, also in device setup steps, show only an icon, named for what it copies (e.g. "Copy Password") for
    screen readers and as tooltip.
  - Closes only after you confirm the credentials are saved. The confirmation warns they never show again. "Go Back"
    keeps it open.
  - Escape or a click beside it shows that warning, and does not close it. After a reset signed you out, only
    "Sign In Again" remains.
- Add User, at the right of the Admins & Users card, opens a modal with two steps: what the person can do, and their
  name. It says to give each person their own sign in.
  - Step 1: User, Read-only user, Clinician or Admin, each with a line in plain words. User is picked to start with.
  - Step 2: the name. Its hint says to use who they are, such as mum or nurse, and not an email address.
  - The whole modal shows with no scrolling, on a phone too.
- Under a new device's credentials and setup steps, a line says that Nighttroop waits for the device to connect.
  - When the device's app first uses its token, the line turns green and says that the device connected. No reload
    is necessary.
  - The device's Last Seen in the table changes at the same time.
  - The page checks every 3 seconds, for at most 10 minutes, and only while the credentials show.
  - A new user's credentials do not have the line.
- On a phone, the name box of Add User and of Add Device does not start the name with a capital letter and does not
  correct it, as the sign in form does not. A username must be typed at sign in exactly as it was added.
- If the server refuses the person or the device, such as for a name the site has, the modal stays open to fix it.
- `/settings/identities/events` sends a new identity as `{}`, so another admin or tab does not get its credentials.
- The server refuses an identity with no role.
- Identity creation is rate limited.

#### How each identity is used

- A badge after each identity's name says how it is used:
  - **Not connected yet** (amber): a device that no app has used.
  - **Not signed in yet** (amber): a person who has not signed in.
  - **Active** (green): it was seen in the last 30 minutes.
  - **Quiet for over a day** (amber): a device that was not seen for more than 24 hours.
  - No badge: a person or a device seen between 30 minutes and 24 hours ago, or a person seen before that.
- An identity that is turned off has no badge. The badge goes as its switch is turned off, and comes back as it is
  turned on.

#### Device clients

- Add Device, at the right of the Devices card, opens a modal with three steps: the app, what it can do, and its name.
  It says to give each device its own identity.
- The whole modal shows with no scrolling, on a phone too.
- Step 1, the app: AAPS, Trio, Loop, xDrip+, xDrip4iOS, Nightguard, SugarPixel, T1D Carer and Other, each a tile with
  its icon and its name. SugarPixel and Other have their first letter in place of an icon.
- Step 2, what it can do: Read, Caregiver or PWD Phone, each with a line in plain words. The app picks the role to
  start with:
  - AAPS, Trio or Loop: PWD Phone, and the other roles cannot be picked. The server refuses them with another role.
  - xDrip+ or xDrip4iOS: PWD Phone, as it sends glucose.
  - T1D Carer: Caregiver.
  - Nightguard, SugarPixel or Other: Read.
- Step 3, the name: the app's name (`nightguard`), or with a number when the site has that name (`nightguard-2`).
  Other starts as `device`. A name that is typed is kept when another app is picked.
- Credentials show numbered setup steps for the client: menus and fields in bold, the Nightscout URL and token filled
  in, each with a copy button.
  - T1D Carer has one box for both. Its steps give one link to paste: the Nightscout URL, then `?token=` and the
    token.
- Any client but Nightguard and Other sets the device's own units to mg/dL. The Nightscout API writes them `mg/dl`
  for every client but Loop, which reads `mg/dL`.
  - The device's alarm pushes do not use these units. They use the site's units.
- Nightguard and Other follow the site's units. Nightguard reads `sgv` as mg/dL and shows the status's
  `settings.units`.
- A device keeps its client (e.g. `loop`, `other`), returned as `client`. Users and a site's first devices have none.

#### Identity list

- A row's switch turns the identity off and on.
- A row's Manage menu has Settings, Reset password, Reset TOTP and Delete, each with its icon. Delete is red and
  apart.
- Actions that do not apply (e.g. to reset or delete yourself) are greyed out. An identity cannot lock itself out.
- Each identity's Manage menu has **Its events** and **Its errors**. Each opens the site's Events or Errors page
  narrowed to the identity's ID, to see what it did and what was refused it. The rows of another identity with the
  same text in its name are not shown.
- Each identity lists the clients (browsers and apps) that used it. It shows as shared when several did.
- A shared device says to give each device its own identity, with a link that opens the Add Device modal.
- From a row, an admin changes the identity's own settings and alarms. A device's units go to followers in its
  Nightscout status.
- Another identity's glucose settings are labelled, shown, followed from the site's and typed in its units (else the
  site's), not the admin's.

#### Credential resets

- An admin resets a device's password. A new Nightscout token comes with it.
  - In a device's Manage menu the reset is **New token & setup steps**. In a person's it is **Reset password**.
  - If the device was added for an app, its new credentials show that app's setup steps again, with the new token
    in them.
- An admin or a user resets its own password on the settings page, the admin its own TOTP. Both sign it out.
- If a device or a read only user resets its own password on the site API, the answer is 403 and its token still
  works. Only an admin gives it a new token.
- Each reset is an event, with who made it.
- The site's backup key, on the recover page, recovers a lost admin password or TOTP.

### My Account

- My Account is in the user menu, for identities that sign in to the website.
- It shows the signed in identity and role, a link to the site setup guide (not on control), and the passkeys,
  each with when added and last used.
- "Add a passkey" makes one on the site's own address, with the browser's fingerprint, face or PIN check.
  - Named for the identity (e.g. admin). No name, email or device of the person is asked for or kept.
  - Not added again if the browser already has one for the identity. At most 10.
- "Remove", after a confirmation, removes a passkey. It no longer signs in.

#### Site email

- A site needs no email. A site's admin can give the site one, to be told about the site by.
- If the server sends email (`RESEND_API_KEY` and `RESEND_FROM` are set), My Account shows an admin a **Site email**
  card. If it does not, or the identity is not an admin, the card is not shown and the API refuses (400, 403).
- **Save and send link** keeps the email, encrypted, as **Not verified**, and sends it a link.
  - The subject is "Verify the email of your Nighttroop site {subdomain}".
  - The email is one address of at most 254 characters. Other text is refused (400).
  - A site is sent one link each hour. Another save in that hour is refused (429), also after the email is removed.
  - The hour starts before the email is sent. Saves at the same time send one link, and the others are refused (429).
  - All sites together send at most `SITE_EMAIL_PER_MINUTE_LIMIT` links a minute (`SITE_EMAIL_PER_MINUTE_BURST` at
    one time). More are refused (429), and keep and send nothing. A save refused by its site's hour does not count.
  - If the client drops its request while the email is sent, the email is sent and the hour starts.
  - If the email cannot be sent, the email is kept as not verified, and the page says to try again. The hour does not
    start.
- The link verifies the email it was sent to, and opens My Account, which shows **Verified**.
  - It needs no sign in. It works one time, for 24 hours.
  - The link is an email link workflow ([docs/workflows.md](docs/workflows.md#email_link)). If the server restarts,
    a link sent before still works.
  - If the email service does not answer before the link's 24 hours end, the email is not sent and the link ends.
  - The workflow DB keeps no email address and no key of a link.
  - If a new primary generation of keys is promoted, a link sent before no longer works. Send a new one.
  - A link with another key, a used link, the link of an email that was changed since, or the link of an email that
    is already verified is refused (400).
- **Remove**, after a confirmation, removes the email.
- An email is none, not verified or verified. The email state machine (`utils/emaillink/email_states.yaml`,
  [docs/state_machines.md](docs/state_machines.md#email)) has these states, for a site's email and a control admin's
  email. Only a verified email is sent emails about its site, or a password to recover.
- The email is not in logs, events or errors. A not verified email is never written to again.
- Getting Started shows an admin, on a server that sends email, **Add an email for the site**, which opens My Account.

### Usage

- Usage (`/usage`) is in the user menu, for an admin only.
- My Account and the General settings do not show it.
- As control's page of the site, it shows:
  - the DB size (measured on open) against its limit;
  - a bar and key of the largest tables with records, size and share, the rest as Other, as last measured.
- The key names each table by the page that shows it, such as Glucose Readings or Device Status, not by its table name.
- On a phone the key fits the window, with no sideways scroll.
- A card, "Set by the server's operator", shows the site's control settings in effect: the DB size limit, the days
  kept as records (the hot days), and the newest records kept of the alarm history while alarms stay active (the
  workflow records). It has no box and no button.
- No route of a site changes a control setting: not the site's settings, an identity's settings or the Nightscout API,
  whatever names a request sends.
- It has no button to package the site. The server packages each site before its backup, and an admin of the
  control site can run that for one site.
- "Download Data" downloads `<site>-<date>.zip`, with a DB snapshot `<site>-<date>.sqlite`.
- A site has only a few downloads a minute.
- The JSON API gives the same storage, in `result`:
  - `GET /usage`: `size_kb`, `limit_kb`, `retention_hot_days`, `max_workflow_records` and `tables`.
  - Each table has `name`, `bytes` and `records`, the largest first, as last measured.
  - If the server cannot measure the tables, `tables` is empty.
  - `GET /usage/download`: the zip of Download Data.

### Own settings and alarms

#### Settings and alarms

- Each identity sets its own units, time zone, language and formats over the site's.
- Each identity has its own alarms. A snooze quiets them only for it.
- `/settings/identity/events` and `/settings/alarms/events` stream only the identity's own changes, and to an admin
  the site's too. To others, a site change comes as `{}`, and
  they read again.
- `/settings/site/events` and `/settings/identity-settings/events` (other identities') stream only to an admin.

#### Push registrations

- Each identity, of any role, registers the apps on its devices for pushes at `/settings/push-registrations` (JSON
  API). Only an admin, a user or a PWD phone registers `loop` or `trio`. Another role gets 403. Each registration has:
  - App: `loop`, `trio`, `loopfollow` or `t1dcarer`.
  - Provider: `apns` or `fcm`.
  - Bundle ID, and if it is a production build.
  - Token: kept encrypted, never returned.
- A token registered again is updated, or moved from another identity of the site. Another site gets its own, and
  cannot take or change this one.
- If another identity registered a token as `loop` or `trio`, the token moves only as `loop` or `trio`. Another app is
  refused (400), so a Caregiver device cannot stop the remote commands.
- An APNs token has 64 to 256 hex characters, in upper or lower case.
- At most 10 an identity, also from profiles uploaded at once. Registering one of them again always works.
- An identity sees, streams (`/settings/push-registrations/events`) and deletes only its own. An admin also gets and
  deletes any of the site's, but its search and stream show only its own.

#### Push Devices page

- Settings, Push Devices (`/settings/push-devices`) lists the registered apps: whose, app and service, bundle ID,
  development build or not, when registered, and last push and error. Never the token.
- An admin sees all of the site's. Others see their own, and get 404 for another's.
- "Test" sends a test push, then shows the new last push, or a toast with why it failed.
- While a test push is sent, its "Test" button is disabled, so one click sends one push.
- "Delete", after a confirmation, removes the row with a "Push Device Deleted" toast, and shows an empty table after
  the last. Pushes stop until its app registers again.

#### Test pushes

- `POST /settings/push-registrations/{id}/test` tests an identity's own registration, or any of the site's for an
  admin.
- It uses the site's push credential for the app, else the server's. With none: refused, saying to add one.
- A test push expires 5 minutes after it is sent (`apns-expiration` with `apns-priority` `10`, or `android.ttl`).
  The control site's test push is the same.
- A token Apple says is gone (410, as `Unregistered` or `ExpiredToken`), or Firebase says is `UNREGISTERED`: the
  registration is deleted (410), on its own site only.
- Apple's 400 `BadDeviceToken` is a token of the other environment (sandbox or production). The registration is not
  deleted.
  - Cause: a TestFlight or App Store build registered with `production` false, or a debug build with `production`
    true.
  - The test push answers 409. Its message says that the build type or the production flag is probably wrong.
  - The registration keeps this message as its last error, after a test push, an alarm push or a Loop remote command.
  - The push is not sent again. The pushes to the other registrations are sent.
- Apple's 400 `DeviceTokenNotForTopic` is a token of another app. It is the same: 409, not deleted, and the message
  says that the bundle ID is probably wrong.
- Another refusal: 502 with Apple's or Firebase's reason. If they cannot be reached: why. Never the device token.
- Each push, and its error, is recorded on the registration. Registering it again (e.g. each Loop or Trio profile
  upload) keeps them.
- A site sends at most `SITE_PUSH_PER_MINUTE_LIMIT` pushes a minute. More are refused (429).
- A push with no credential to send it with does not use the limit.
- Test pushes leave three quarters of `SITE_PUSH_PER_MINUTE_BURST` for the site's alarm pushes and Loop remote
  commands. If only three quarters are left, a test push is refused (429), and an alarm push and a command are sent.
- Alarm pushes leave half of `SITE_PUSH_PER_MINUTE_BURST` for the site's Loop remote commands. If only that half is
  left, an alarm push is not sent and a command is sent.
  - Example: with the default burst of 30, test pushes use 8, alarm pushes use those and 7 more, and commands use all.

#### Loop remote commands

- `POST /api/v2/notifications/loop`, with its `otp`: `Temporary Override`, `Temporary Override Cancel`,
  `Remote Carbs Entry` or `Remote Bolus Entry`.
- Only an identity that can write treatments sends one. Its sender is that identity, not its IP address.
- Pushed as Nightscout does, to the Loop that last uploaded its profile, with the site's push credential for its
  bundle ID, expiring in 5 minutes. Answer: 200 `OK`.
- Only a Loop registered by an enabled admin, user or PWD phone gets the command.
- Remote carbs with a `foodType` (e.g. 🍕) are pushed with it as Loop's `food-type`.
- Refused (400), saying which:
  - A bolus over 30 U.
  - Carbs over 250 g, or absorption over 24 hours.
  - An override over a week, or with no name.
  - Any other event type.
  - A site with no Loop, or no credential for it.
- If Apple refuses the Loop's token as `BadDeviceToken` or `DeviceTokenNotForTopic`: 409, with what is probably wrong.

#### FCM pushes

- An FCM push uses the Firebase service account's OAuth token:
  - Got from Google's token endpoint with a JWT its key signs, never from the JSON's `token_uri`.
  - Used again until five minutes before it expires.
- The key and tokens are never logged or shown.
- If Google refuses the service account: 502 with Google's reason.

