# Data processes

How to do each data task on a production Nighttroop server, and what the server keeps. **Gap** marks a task that has
no command or page ([Gaps](#gaps)).

- The control site is `https://control.<HOST_NAME>`.
- For a lost server or lost data, see [disaster recovery](disaster_recovery.md#find-the-procedure).

## Find the procedure

```mermaid
flowchart TD
    A{What is the task?}
    A -->|Give a person their data| B["Export all of a site's data"]
    A -->|Remove a site| C{Was the site used?}
    C -->|No| D[The site job deletes it]
    C -->|"Yes, keep the data"| E[Archive the site]
    C -->|"Yes, delete the data"| F[Delete a site for good]
    A -->|Get an archived site back| G[Restore the site]
    A -->|Move sites| H{"Same HOST_NAME, KEY_SETS, bucket?"}
    H -->|Yes| I["Disaster recovery: machine is lost"]
    H -->|No| J["Gap: copy with a connector"]
    A -->|"Correct, stop or shrink"| K[Change or correct data]
```

## Export all of a site's data

| Who | Steps |
| --- | --- |
| The site's admin | Sign in to the site. Open **Usage**, in the menu under your name. Use **Download Data**. |
| A control admin | Open the site's page on the control site (**Sites**, then the site). Use **Download DB**. |

Both give the same file: `<site>-<date>.zip`, with `<site>-<date>.sqlite` in it.

| In the file | Not in the file |
| --- | --- |
| Every table of the site DB, as it is at that moment: readings, treatments, device statuses, profiles, presets, loop settings, alarm events | Identities, usernames and credentials |
| The cold days, as packed bytes (`cold_days.body`) | The site's settings and each identity's settings in the control DB |
| Rows marked deleted | Connectors, push registrations and passkeys |
| | The site's email |
| | The site's events, errors and logs |

- A site allows 1 download a minute (`SITE_DOWNLOAD_PER_MINUTE_LIMIT`).
- An archived site has no DB on the server. Restore it before the download.
- **Gap:** The file has cold days only as packed bytes, not as CSV. The site's **Cold Storage** page shows each value.
- **Gap:** No export has the data that the control DB holds for a site.

## Archive and restore a site

An archived site is not served, synced or backed up. Its data is kept.

### Archive

| Who | Steps |
| --- | --- |
| The site's admin | The site's settings, **Delete Site**. The site is archived, not deleted. |
| A control admin | The site's page: **Disable**, then **Archive**. |

- Archive uploads a compressed copy of the site DB to `<HOST_NAME>/archive/site/<letter>/<site>.tar.enc`.
- Then it marks the site `archived`, and deletes the site DB (`ArchiveSite`, `data/db/controldb.go`).
- It keeps the copy as `data/backup/site/<letter>/<site>.sqlite.lz4`.
- Archive needs S3. Without S3, it is refused.
- The identities, credentials, connectors, push registrations, email and site ID stay in the control DB.
- The site's backup (`<HOST_NAME>/sites/<site>.tar.enc`) stays in S3.
- The site's pages answer 404, and its Nightscout API answers 410.

### Restore

1. On the control site, open **Archived Sites**.
2. Use **Restore** on the site.
3. If the message is `Site Restored, but Unavailable`, open the site's page and use its actions
   ([disaster recovery](disaster_recovery.md#one-site-db-is-corrupt-or-unavailable)).

- Restore reads the copy on the server first, then the archive in S3.
- The site is live again, with the same identities and credentials. The server uploads its backup in the next minute.

## Delete a site for good

| Site | What deletes it |
| --- | --- |
| A site never used: never written to, and not seen for `DELETE_AFTER_INACTIVITY_MINS` (a week) | The site job, each minute |
| Any other site | **Gap:** nothing. **Delete Site** archives it. |

### Delete a site that was used

Do this for a person who asks.

1. If the person wants their data, give it to them first ([export](#export-all-of-a-sites-data)).
2. Tell the site's admin to delete each connector on the site's connector pages. This clears its credentials.
3. Tell the site's admin to remove the site's email in the site's account settings.
4. Archive the site ([steps](#archive)).
5. With the S3 provider's tool, delete every version of the site's 2 objects:
   `<HOST_NAME>/sites/<site>.tar.enc` and `<HOST_NAME>/archive/site/<letter>/<site>.tar.enc`.
6. Open a shell on the machine. Run `ls data/backup` to make sure of the path in step 7.
7. Delete `data/backup/site/<letter>/<site>.sqlite.lz4`.

- After step 7, the health data is gone from the server and from S3.
- **Gap:** The site's row, identities, push registrations and passkeys stay in the control DB. The site still shows
  in **Archived Sites**, and its **Restore** fails.
- **Gap:** The control DB's replica keeps replaced files 90 days.
- **Gap:** No page deletes the file in step 7.

### What the delete of a site never used removes

`DeleteSites`, `data/db/controldb.go`:

| Removed | Not removed |
| --- | --- |
| The site DB file, and its copy in `data/backup` | The site's row in the control DB, with state `deleted`, its settings and (**Gap**) its email |
| Its identities, with their passwords, TOTP secrets, passkeys and push registrations | **Gap:** its connectors in the control DB, with their encrypted credentials |
| Its push credentials, and the tokens that the server keeps in memory for them | **Gap:** its backup in S3, until a person deletes it there |
| | Its events, errors and logs, until newer rows replace them |

The site ID is not used again.

## Move a site to a different server

| Move | How |
| --- | --- |
| Every site, to a new machine with the same `HOST_NAME`, `KEY_SETS` and bucket | Stop the old server. Start the new one. It restores from S3 ([disaster recovery](disaster_recovery.md#the-machine-or-its-volume-is-lost)). |
| One site, to a server with a different `HOST_NAME` or `KEY_SETS` | **Gap:** no tool. |

- **Warning:** Stop the old server before the new one starts. If two servers use one bucket, the second waits for
  the lock.
- A backup is encrypted for its object name, which starts with `HOST_NAME`. A server with a different `HOST_NAME`
  cannot read it.

### Copy one site without a tool

1. On the new server, make a site.
2. On the new site, add a **Nightscout** connector with the old site's Nightscout URL and Nightscout token.
3. Use **Backfill** again and again. Each one gets 7 more days (`BACKFILL_DAYS`).
4. Enter the settings, alarms and identities again.

- This copies what the Nightscout API gives: readings, treatments and the current profiles.
- It copies device statuses only of the last 30 days.
- It does not copy identities, settings or credentials.

## Change or correct data

| Task | How |
| --- | --- |
| Correct or delete a record | The site's data pages, by an identity with the role for it. A delete is a soft delete. |
| Give a person new credentials | [Disaster recovery](disaster_recovery.md#a-sites-admin-loses-their-password-or-totp) |
| Stop a site at once | The site's control page, **Disable**. The data is kept. **Enable** serves it again. |
| Make a site smaller | The site's control page, **Package** ([maintenance](maintenance.md#site-size)) |
| Tell every site something | The control site's **Site Banners** page |

## Where a site's data is

| Data | Place | Encrypted |
| --- | --- | --- |
| Glucose, treatments, device statuses, profiles, notes, alarm events, cold days | The site DB: `data/db/site/<letter>/<site>.sqlite` | No |
| The site's row: ID, state, sizes, times, settings, email | The control DB: `data/db/controldb.sqlite` | Only the email |
| Identities (usernames, roles, settings, credentials), connectors, push registrations, push credentials, passkeys | The control DB | See [Personal data](#personal-data) |
| The site's events, errors and logs | The logs DB: `data/db/logsdb.sqlite` | No |
| Active alarms | The live DB, in memory | No |
| A compressed copy of the site DB, or its archive | `data/backup/` | No |
| The site's backup | S3: `<HOST_NAME>/sites/<site>.tar.enc` | Yes, with `KEY_SETS` |
| The site's archive | S3: `<HOST_NAME>/archive/site/<letter>/<site>.tar.enc` | Yes, with `KEY_SETS` |
| The control DB's replica | S3: `<HOST_NAME>/litestream/control` | Yes, by S3, with a key made from `KEY_SETS` (SSE-C) |

The server does not encrypt the DBs on its disk. The volume's own encryption is Fly's.

## Personal data

The server needs no name and no email to make a site. It holds this personal data:

| Data | Where | How it is kept |
| --- | --- | --- |
| Health data: glucose, insulin, carbs, notes, profile names, device names | Site DB, and its backups | Not encrypted on disk. Encrypted in S3. |
| The site's email (optional), a control admin's email (optional) | Control DB, `email_enc` | Encrypted |
| Dexcom or LibreLinkUp username, Nightscout URL | Control DB, `site_connectors.url_or_username_enc` | Encrypted |
| Connector password or Nightscout token | Control DB, `site_connectors.password_enc` | Encrypted |
| The host of a Nightscout connector | Control DB, `url_host_mac` | A MAC, not the host |
| Passwords, backup keys | Control DB, `password_hash`, `backup_key_hash` | A bcrypt hash |
| TOTP secrets | Control DB, `totp_secret_enc` | Encrypted |
| An identity's Nightscout token | Control DB, `nightscout_token_digest` | A digest, not the token |
| Usernames of identities | Control DB, `site_identities.name` | Not encrypted |
| Push tokens of phones | Control DB, `push_registrations.token_enc`, `token_hash` | Encrypted, and a SHA-256 hash |
| Push keys (`.p8`, service account) | Control DB, `push_credentials.secret_enc` | Encrypted |
| Passkeys (public keys) | Control DB, `passkeys` | Not encrypted |
| The country and city of each sign in | Logs DB, `events` | Not encrypted. No IP address is kept. |
| The IP address of each request | The server output (`stdout`) only | As Fly keeps its logs |

- Each encrypted value is encrypted for its purpose and its site. It does not decrypt as a different value or for a
  different site (`utils/security/encryption.go`).
- A site ID is in object names in S3, in the logs, and in Sentry events and PagerDuty pages, if they are set up.
- **Warning:** Do not set `CAPTURE_REQUESTS` in production. It keeps each request's body in the logs DB, and is for
  staging only.

### Other services that get data

| Service | If set | Gets |
| --- | --- | --- |
| S3 | `S3_URL` | Encrypted backups, archives and the replica. Site IDs in object names. |
| Sentry | `SENTRY_DSN` | Each error, with site ID, identity ID and route. Tokens are removed. |
| PagerDuty | `PAGERDUTY_ROUTING_KEY` | Each page, with the site IDs it is about |
| Resend | `RESEND_API_KEY` | The email address and text of each email sent |
| Dexcom, LibreLinkUp, a Nightscout host | A site's connector | The connector's credentials, at each sync |
| Apple, Firebase | A site's push credentials | Push tokens, and the alarm text of each push |
| DB-IP | Never | Nothing. The databases are files in the image. |

### Who can read a site's data

| Who | What | Record |
| --- | --- | --- |
| The site's identities | By their role | A `Signed in` event |
| A control admin | **Download DB**, **Sign in as**, **SugarQL** on the site's page | `Site db downloaded by control` and `Signed in by control` events, which the site's admins see |
| A read-only control admin | Sites, sizes, events, errors and logs. Not the site's data. | None |
| A person with a shell on the machine | Every DB file | None |

## What is kept, and how long

| Data | Kept | Setting |
| --- | --- | --- |
| Records as rows (hot): readings, treatments, events | 31 days. Then the site job deletes the rows of a packaged day. | `RETENTION_HOT_DAYS`, `RETENTION_DELETE_ROWS` |
| Cold days: each day's glucose, IOB, COB, basal, insulin, carbs and events | For the life of the site | None |
| Alarm events as rows | 7 days. Then in the day's cold day, for the life of the site. | `retention.AlarmEventsHotDays` |
| Device statuses | 7 days: one for each 5 minutes after the first hour. Their numbers are in cold days. | [docs/retention.md](retention.md#thinning-step-6) |
| A record that a person deleted (soft delete) | As a row marked deleted, until its rows are deleted as above. It is not in a cold day. | |
| Site backup in S3: the newest | Until the site's next backup replaces it. No time limit. | |
| Site backup in S3: replaced versions | 30 days | `SITE_BACKUP_RETENTION_DAYS` |
| Control DB replica: replaced files | 90 days | `CONTROL_BACKUP_RETENTION_DAYS` |
| An archive, here and in S3 | No time limit | |
| Logs, events, errors | The newest 100,000 rows of each, for all sites together. **Gap:** no time limit, so a site's events can stay long on a small server. | `LOGS_DB_MAX_ROWS_PER_TABLE` |
| A site never used | Deleted after a week | `DELETE_AFTER_INACTIVITY_MINS` |
| A site not used for 7 days | Marked `Inactive` on the control site. Nothing is done to it. | `DISABLE_AFTER_INACTIVITY_DAYS` |

What a packaged day keeps and loses is in [docs/retention.md](retention.md#what-is-lost).

## Gaps

Each gap has a **Gap** mark in its section. [TODOs.md](../TODOs.md), Operations, lists the gaps in priority order.
