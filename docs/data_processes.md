# Data processes

How to do each data task on a production Nighttroop server, and what the server keeps. **Gap** marks a task that has
no command or page ([Gaps](#gaps)). The control site is `https://control.<HOST_NAME>`.

## Find the procedure

| Task | Procedure |
| --- | --- |
| Give a person their data | [Export all of a site's data](#export-all-of-a-sites-data) |
| Remove a site that was not used | Nothing. [The site job deletes it](#delete-of-a-site-never-used). |
| Remove a site, and keep its data | [Archive and restore a site](#archive-and-restore-a-site) |
| Remove a site, and delete its data | [Delete a site for good](#delete-a-site-for-good) |
| Get an archived site back | [Archive and restore a site](#archive-and-restore-a-site) |
| Move sites to a server with the same `HOST_NAME`, `KEY_SETS` and bucket | [Disaster recovery: The machine or its volume is lost](disaster_recovery.md#the-machine-or-its-volume-is-lost) |
| Move a site to a different server | [Move a site to a different server](#move-a-site-to-a-different-server) |
| Correct, stop or shrink data | [Change or correct data](#change-or-correct-data) |

For a lost server or lost data, see [disaster recovery](disaster_recovery.md#find-the-procedure).

## Export all of a site's data

| Who | Steps |
| --- | --- |
| The site's admin | Sign in to the site. Open **Usage**, in the menu under your name. Use **Download Data**. |
| A control admin | Open the site's page on the control site (**Sites**, then the site). Use **Download DB**. |

**Check:** The file is `<site>-<date>.zip`, with `<site>-<date>.sqlite` in it ([contents](#the-export-file)).

- A site allows 1 download a minute (`SITE_DOWNLOAD_PER_MINUTE_LIMIT`).
- An archived site has no DB on the server. Restore it before the download.

## Archive and restore a site

An archived site is not served, synced or backed up. Its data is kept ([what archive does](#archive)).

The site workflow ([utils/sitelife](../utils/sitelife/README.md), [diagram](workflows.md#site)) makes each change of a site: disable, enable, archive,
restore and the delete of a site never used. Each change is one workflow, which ends when the change is done, failed
or refused. Its records say who asked for the change, and why an archive failed.

| Who | Steps to archive |
| --- | --- |
| The site's admin | The site's settings, **Delete Site**. The site is archived, not deleted. |
| A control admin | The site's page: **Disable**, then **Archive**. |

**Check:** The site's pages answer 404, and its Nightscout API answers 410. Without S3, archive is refused.

To restore:

1. On the control site, open **Archived Sites**.
2. Use **Restore** on the site.
3. If the message is `Site Restored, but Unavailable`, open the site's page and use its actions
   ([disaster recovery](disaster_recovery.md#one-site-db-is-corrupt-or-unavailable)).

**Check:** The site is live, with the same identities and credentials.

## Delete a site for good

Use this for a person who asks. The site job deletes a site never used, with no person
([what it removes](#delete-of-a-site-never-used)).

**Gap:** Nothing deletes a used site. **Delete Site** archives it.

1. If the person wants their data, give it to them first ([export](#export-all-of-a-sites-data)).
2. Tell the site's admin to delete each connector on the site's connector pages. This clears its credentials.
3. Tell the site's admin to remove the site's email in the site's account settings.
4. Archive the site ([steps](#archive-and-restore-a-site)).
5. With the S3 provider's tool, delete every version of the site's 2 objects:
   `<HOST_NAME>/sites/<site>.tar.enc` and `<HOST_NAME>/archive/site/<letter>/<site>.tar.enc`.
6. Open a shell on the machine. Run `ls data/backup` to make sure of the path in step 7.
7. Delete `data/backup/site/<letter>/<site>.sqlite.lz4`.

**Check:** The health data is gone from the server and from S3.

- **Gap:** The site's row, identities, push registrations and passkeys stay in the control DB. The site still shows
  in **Archived Sites**, and its **Restore** fails.
- **Gap:** The control DB's replica keeps replaced files 90 days.
- **Gap:** No page deletes the file in step 7.

## Move a site to a different server

**Warning:** Stop the old server before the new one starts. If two servers use one bucket, the second waits for the
lock.

| Move | How |
| --- | --- |
| Every site, to a new machine with the same `HOST_NAME`, `KEY_SETS` and bucket | Stop the old server. Start the new one. It restores from S3 ([disaster recovery](disaster_recovery.md#the-machine-or-its-volume-is-lost)). |
| One site, to a server with a different `HOST_NAME` or `KEY_SETS` | **Gap:** no tool. A backup is encrypted for its object name, which starts with `HOST_NAME`. |

### Copy one site without a tool

1. On the new server, make a site.
2. On the new site, add a **Nightscout** connector with the old site's Nightscout URL and Nightscout token.
3. Use **Backfill** again and again. Each one gets 7 more days (`BACKFILL_DAYS`).
4. Enter the settings, alarms and identities again.

**Check:** The new site has the readings, the treatments and the current profiles. It has device statuses only of
the last 30 days, and no identities, settings or credentials.

## Change or correct data

| Task | How |
| --- | --- |
| Correct or delete a record | The site's data pages, by an identity with the role for it. A delete is a soft delete. |
| Give a person new credentials | [Disaster recovery](disaster_recovery.md#a-sites-admin-loses-their-password-or-totp) |
| Stop a site at once | The site's control page, **Disable**. The data is kept. **Enable** serves it again. |
| Make a site smaller | The site's control page, **Package** ([maintenance](maintenance.md#site-size)) |
| Tell every site something | The control site's **Notices** page. Tick the channels: site pages, control site, apps. |

## Reference

### Where a site's data is

[deploy.md](deploy.md), Data and backups, lists each DB file and its backup.

- The server does not encrypt the DBs on its disk. The volume's own encryption is Fly's.
- The control DB has the site's row (ID, state, sizes, times, settings, email), identities, connectors, push
  registrations, push credentials and passkeys. The logs DB has the site's events, errors and logs.
- The alarm and snooze machines, and their transitions, are in the workflow DB, with the site's ID. It is not backed up.
- S3 has the site's backup and archive, encrypted with `KEY_SETS`, and the control DB's replica
  (`<HOST_NAME>/litestream/control`), encrypted by S3 with a key made from `KEY_SETS` (SSE-C).

### Personal data

The server needs no name and no email to make a site.

| Kept as | Data |
| --- | --- |
| Not encrypted on disk, encrypted in S3 | Health data in the site DB: glucose, insulin, carbs, notes, profile names, device names |
| Encrypted, in the control DB | Site's email and control admin's email (optional). Connector username, URL, password or token. TOTP secrets. Push tokens. Push keys (`.p8`, service account). |
| Hash only, in the control DB | Passwords and backup keys (bcrypt). Identity's Nightscout token (digest). Host of a Nightscout connector (MAC). Push tokens (SHA-256). |
| Not encrypted, in the control DB | Usernames of identities. Passkeys (public keys). |
| Not encrypted, in the logs DB | Country and city of each sign in. No IP address is kept. |
| Server output (`stdout`) only, as Fly keeps its logs | IP address of each request |

- Each encrypted value is encrypted for its purpose and its site. It does not decrypt as a different value or for a
  different site.
- A site ID is in object names in S3, in the logs, and in Sentry events and PagerDuty pages, if they are set up.
- **Warning:** Do not set `CAPTURE_REQUESTS` in production. It keeps each request's body in the logs DB, and is for
  staging only.

### Other services that get data

| Service | If set | Gets |
| --- | --- | --- |
| S3 | `S3_URL` | Encrypted backups, archives and the replica. Site IDs in object names. |
| Sentry | `SENTRY_DSN` | Each error, with site ID, identity ID and route. Tokens removed. |
| PagerDuty | `PAGERDUTY_ROUTING_KEY` | Each page, with the site IDs it is about |
| Resend | `RESEND_API_KEY` | Email address and text of each email sent |
| Dexcom, LibreLinkUp, a Nightscout host | A site's connector | The connector's credentials, at each sync |
| Apple, Firebase | A site's push credentials | Push tokens, and the alarm text of each push |
| DB-IP | Never | Nothing. The databases are files in the image. |

### Who can read a site's data

| Who | What | Record |
| --- | --- | --- |
| The site's identities | By their role | `Signed in` event |
| A control admin | **Download DB**, **Sign in as**, **SugarQL** on the site's page | `Site db downloaded by control`, `Signed in by control` events, which the site's admins see |
| A read-only control admin | Sites, sizes, events, errors, logs. Not the site's data. | None |
| A person with a shell on the machine | Every DB file | None |

### What is kept, and how long

What a packaged day keeps and loses is in [docs/retention.md](retention.md#what-is-lost).

| Data | Kept | Setting |
| --- | --- | --- |
| Records as rows: readings, treatments, events | 31 days. Then the site job deletes the rows of a packaged day. | `RETENTION_HOT_DAYS`, `RETENTION_DELETE_ROWS` |
| Cold days: each day's glucose, IOB, COB, basal, insulin, carbs, events | Life of the site | None |
| Alarm and snooze transitions (workflow DB records) | 90 days from when each occurred, then deleted by the `trim_workflows` job. A workflow keeps at most its 10,000 newest records, or the number set for its site. Deleted with the site. | `db.TransitionDays`, the control setting `max_workflow_records` |
| Device statuses | 7 days: one for each 5 minutes after the first hour. Numbers in cold days. | [docs/retention.md](retention.md#thinning-step-6) |
| Soft-deleted record | Row marked deleted, until its rows are deleted as above. Not in a cold day. | |
| Site backup in S3 | Newest: until the next backup. Replaced versions: 30 days. | `SITE_BACKUP_RETENTION_DAYS` |
| Control DB replica: replaced files | 90 days | `CONTROL_BACKUP_RETENTION_DAYS` |
| Archive, here and in S3 | No time limit | |
| Logs, events, errors | Newest 100,000 rows of each, all sites together, and at most 90 days. | `LOGS_DB_MAX_ROWS_PER_TABLE`, `LOGS_DB_MAX_DAYS` |
| Site never used: never written, not seen for a week | Deleted by the site job, each minute | `DELETE_AFTER_INACTIVITY_MINS` |
| Site not used for 7 days | Marked `Inactive` on the control site. Nothing is done to it. | `DISABLE_AFTER_INACTIVITY_DAYS` |

### The export file

- **In the file:** every table of the site DB at that moment (readings, treatments, device statuses, profiles,
  presets, loop settings), the cold days as packed bytes (`cold_days.body`), and rows marked deleted.
- **Not in the file:** identities, usernames, credentials, connectors, push registrations, passkeys, the site's
  email, the site's and each identity's settings, the site's events, errors and logs, and its alarm machines and
  transitions. An admin can see the transitions on the Alarm Events page.
- **Gap:** The file has cold days only as packed bytes, not as CSV. The site's **Cold Storage** page shows each value.
- **Gap:** No export has the data that the control DB holds for a site.

### Archive

- Archive uploads a compressed copy of the site DB to `<HOST_NAME>/archive/site/<letter>/<site>.tar.enc`.
- It marks the site `archived`, keeps the copy as `data/backup/site/<letter>/<site>.sqlite.lz4`, and deletes the
  site DB.
- The site's row, identities, connectors and push registrations stay in the control DB. Its backup stays in S3.
- Restore reads the copy on the server first, then the archive in S3. The server uploads the site's backup in the
  next minute.

### Delete of a site never used

- **Removed:** the site DB file and its copy in `data/backup`, the identities (with their passwords, TOTP secrets,
  passkeys and push registrations), the push credentials, and the tokens kept in memory for them.
- **Not removed:** the site's row in the control DB, with state `deleted` and its settings. The site's events,
  errors and logs, until newer rows replace them.
- **Gap, not removed:** the site's email and its connectors, with their encrypted credentials, in the control DB.
  Its backup in S3, until a person deletes it there.
- The site ID is not used again.

## Gaps

Each gap has a **Gap** mark in its section. [TODOs.md](../TODOs.md), Operations, lists the gaps in priority order.
