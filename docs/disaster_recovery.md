# Disaster recovery

How to recover a production Nighttroop server. **Gap** marks a recovery that has no command or page
([Gaps](#gaps)). The control site is `https://control.<HOST_NAME>`.

## Find the procedure

```mermaid
flowchart TD
    A{What is wrong?}
    A -->|The server does not answer| B{"Machine or volume lost?"}
    B -->|Yes| C[The machine or its volume is lost]
    B -->|No| D["Production guide: Troubleshooting"]
    A -->|A site answers 503| E[One site DB is unavailable]
    A -->|Data is wrong or missing| F{Cause?}
    F -->|A deploy| G[A bad deploy wrote bad data]
    F -->|A person| H[A person deleted data]
    A -->|"S3 banner, or S3 errors"| I{"Bucket or objects lost?"}
    I -->|Yes| J[The S3 bucket is lost]
    I -->|No| K["Maintenance: The banner"]
    A -->|An admin cannot sign in| L{Which admin?}
    L -->|Control admin| M["Control admin: password or TOTP"]
    L -->|"Site's admin"| N["Site's admin: password or TOTP"]
```

- Outside this file: [production guide](deploy/prod_flyio/README.md), [maintenance](maintenance.md#the-banner).
- Not in the tree: [The S3 credentials leak](#the-s3-credentials-leak), [`KEY_SETS` is lost](#key_sets-is-lost).

## Before a disaster

Do these steps one time. Without them, some disasters have no recovery.

1. Keep `KEY_SETS` in a password manager, and a second copy in a different place.
2. Keep `HOST_NAME`, `S3_URL`, `S3_BUCKET`, `S3_ACCESS_KEY` and `S3_SECRET_KEY` with it.
3. Make a second control admin on the control site's **Admins** page.
4. Add a passkey and a verified email on the control site's **Account** page.
5. Set up paging ([maintenance](maintenance.md#paging)).
6. Tell each site's owner to keep the backup key that the site shows one time.

## The machine or its volume is lost

**Warning:** Do not run setup on the new server. If the logs show `SET UP NIGHTTROOP`, stop the machine and do not
enter the setup code. The server did not find its replica, and is a new, empty server.

1. Get `KEY_SETS`, `HOST_NAME` and the S3 settings from the password manager.
2. Make the machine and its volume with the same settings
   ([production guide](deploy/prod_flyio/README.md), Restore the server from S3).
3. Read the start logs: `fly logs --app <app>`.
4. Find `Control DB restored from its replica in S3` in the logs.
5. Find `Unavailable site's DB restored from its backup` for each site.
6. Sign in to the control site with the same credentials as before.
7. Open **Events**. Each restored site has one `Site db missing` event with `restored` true.
8. Tell each site's owner that up to 1 hour of data can be missing.

**Check:** No red banner shows `Sites unavailable`, and **Sites** marks no site `Unavailable`. If a site stays
unavailable, do [One site DB is corrupt or unavailable](#one-site-db-is-corrupt-or-unavailable), from step 2.

### If the start fails

| Log line | Cause | Fix |
| --- | --- | --- |
| `Control DB has no replica in S3, so the server starts with a new control DB` | Wrong `HOST_NAME` or `S3_BUCKET`. Replica: `<HOST_NAME>/litestream/control`. | Correct the setting. Start again. |
| `Control DB is missing and S3 is off, so the server starts with a new control DB` | `S3_URL` not set | Set it. Start again. |
| `S3_URL is set but S3 is not working` | Wrong S3 keys or URL, or S3 is down | Correct them. Start again. |
| `cannot restore the control DB from its replica` | S3 failed, or wrong `KEY_SETS` | Read the error. Put back the correct `KEY_SETS`, or start again. |

## One site DB is corrupt or unavailable

```mermaid
flowchart TD
    A[Restart the server] --> B{"The site's Site db missing event?"}
    B -->|restored is true| C["Stop: the site is restored"]
    B -->|No event| D["The DB opened: see the Gap"]
    B -->|The banner lists the site| E{Reason in the event?}
    E -->|not_in_backup| F[Use New Empty DB]
    E -->|restore_failed| G[Restore an older backup]
    E -->|s3_not_working| H["Correct S3, then restart"]
    G -->|No backup opens| I["Download DB, repair, Upload DB"]
    I -->|No repair is possible| F
```

**Warning:** Use **New Empty DB** last. It loses the site's data, and keeps only its identities.

1. Restart the server: `fly machine restart --app <app>`.
2. Sign in to the control site. Open **Events**, and find the site's `Site db missing` event.
3. If the event has `restored` true, stop.
4. If the banner lists the site, open its page (**Sites**, then the site).
5. Do the fix for the reason in the event:

   | Reason | Cause | Fix |
   | --- | --- | --- |
   | `not_in_backup` | No backup in S3, such as a site made 1 minute before the loss | **New Empty DB** |
   | `restore_failed` | Download failed, or backup does not open | **Backups in S3**: **Restore** the newest backup before the damage |
   | `s3_not_working` | S3 is off | Correct S3. Restart the server. |

6. If no backup opens, use **Download DB**, repair the file, and use **Upload DB**.
7. If nothing can be repaired, use **New Empty DB**.

**Check:** The banner does not list the site.

- These actions are only on the page of an unavailable site. **Backups in S3** lists the newest 100 versions.
- The server tries for about 1 hour, then stops. Restart it to try again.
- The DB that did not open stays as `<site>.sqlite.unopened-<time>`.
- **Gap:** A damaged DB that still opens gives errors on the site's pages (see **Errors**), has no event, and no page
  restores it. Do [A bad deploy wrote bad data](#a-bad-deploy-wrote-bad-data).

## A bad deploy wrote bad data

1. Release a fixed version ([deploy.md](deploy.md), fix forward). An older version cannot open migrated DBs.
2. For a site, [read an old backup](#read-an-old-backup-of-a-site), and enter the data again.

- **Gap:** No page restores an old backup to a site that is not unavailable.
- **Gap:** The control DB has no old copies that a tool restores. `restore_replica.go` and the start restore only
  the newest state.

### Read an old backup of a site

These steps do not change the server. S3 keeps each backup 30 days.

1. List the versions:
   `aws s3api list-object-versions --endpoint-url <S3_URL> --bucket <S3_BUCKET> --prefix <HOST_NAME>/sites/<site>.tar.enc`.
2. Get one:
   `aws s3api get-object --endpoint-url <S3_URL> --bucket <S3_BUCKET> --key <HOST_NAME>/sites/<site>.tar.enc --version-id <id> site.tar.enc`.
3. Decrypt it, with `KEY_SETS` in the environment and the exact object key:
   `go run cmd/keysets/decrypt_tar_lz4_enc.go <HOST_NAME>/sites/<site>.tar.enc < site.tar.enc`.
4. Open `<site>.sqlite` with a SQLite tool.

## A person deleted data by mistake

| Deleted | Where it is | Recovery |
| --- | --- | --- |
| Record, soft delete (site page or Nightscout API) | Site DB, marked deleted, `RETENTION_HOT_DAYS` (31 days; device status: 7) | **Gap:** no page. The app uploads it again with the same identifier. |
| Record, deleted for good by the Nightscout API | S3 backups older than the delete, 30 days | [Read an old backup](#read-an-old-backup-of-a-site). Enter it again. |
| Readings and treatments older than 31 days | Cold days ([retention](retention.md)). Not deleted. | None. Reports show them. |
| Site, by its admin (**Delete Site**) | Archived: on the volume and in S3 | Control site, **Archived Sites**, **Restore** |
| Site's data, by **New Empty DB** | `.unopened-<time>` beside the new DB. S3 versions, 30 days. | **Gap:** no page. Use a shell on the machine. |

## The S3 bucket is lost

**Warning:** Do this at once. The volume has all the data, but a volume loss with no backups loses everything.

1. Make a new bucket. If the bucket is there but its objects are deleted, go to step 3.
2. Set `S3_BUCKET`, `S3_URL` and the keys ([production guide](deploy/prod_flyio/README.md), Set the secrets).
3. Restart the server. It sets versioning and the lifecycle rules, and replicates the control DB.
4. On the control site, make sure that no `S3` banner shows.
5. Wait 1 hour.

**Check:** On **Sites**, **Backup Uploaded** of each site in use is newer than the restart.

- A site that nobody writes gets no backup in the new bucket.
- An archived site has its archive only on the volume, in `data/backup`.
- **Gap:** No command uploads every site and every archive again.

## The S3 credentials leak

A person with the keys can read, replace and delete objects, and take the server's lock. If `KEY_SETS` did not leak,
the data in the backups did not leak ([S3 objects](#s3-objects)).

1. In the S3 provider, make new keys and delete the old keys.
2. Set `S3_ACCESS_KEY` and `S3_SECRET_KEY` ([production guide](deploy/prod_flyio/README.md), Set the secrets).
3. Restart the server.
4. In the provider, examine the bucket for deleted or replaced objects.
5. If objects were deleted, do steps 3 to 5 of [The S3 bucket is lost](#the-s3-bucket-is-lost).

**Check:** No `S3` banner shows on the control site.

## `KEY_SETS` is lost

**Cannot be recovered.** Nothing makes the same keys again ([what needs it](#what-needs-key_sets)).

1. If the machine still runs, read the value: `fly ssh console --app <app> -C "printenv KEY_SETS"`.
2. Save the value in the password manager.
3. If the value is gone and the volume is good, copy `data/db/site/<letter>/<site>.sqlite` with a shell on the
   machine. These files are not encrypted, and hold glucose and treatments.

- **Gap:** No tool puts such a file into a new server.
- To change `KEY_SETS` on purpose, see [Roll `KEY_SETS`](deploy/roll_keys.md).

## The control admin loses their password or TOTP

| Lost | Condition | Recovery |
| --- | --- | --- |
| Password | Verified email, and the server sends email (`RESEND_API_KEY`, `RESEND_FROM`) | Sign in page, **Forgot your password?**. The TOTP code is still necessary. |
| Password or TOTP | The admin has a passkey | Sign in with the passkey. |
| Password or TOTP | A second admin can sign in | Second admin: **Admins**, **Reset password** or **Reset TOTP** |
| TOTP | Only admin, with a passkey | Sign in with the passkey. **Admins**: add an admin, use its credentials. |
| TOTP | Only admin, no passkey | **Cannot be recovered. Gap:** no command resets a control admin. |

- A reset removes the admin's passkeys.
- The setup code does not help: the server gives one only while it has no admin.

## A site's admin loses their password or TOTP

**Warning:** Make sure that the person is the site's owner before you reset. A reset gives full access to the site's
data. If the owner has no backup key and cannot prove who they are, give nobody access.

| Who | Steps |
| --- | --- |
| The site's owner, with the backup key | Open `https://<HOST_NAME>/recover`. Enter the site ID and the backup key. |
| A control admin | Site's page on the control site, **Identities**: **Reset password** or **Reset TOTP**. Send the credentials by a safe channel. |

- The recovery page gives a new password, TOTP secret and backup key. A backup key works one time.
- The recovery page turns off the site's other admins, and removes the admin's passkeys.
- **Gap:** A site cannot be recovered by its verified email (TODOs, Accounts).

## Reference

### Recovery points and times

Recovery point: the age of the newest backup. Data written after it is lost.

| Disaster | Recovery point | Recovery time | Cannot be recovered |
| --- | --- | --- | --- |
| Machine or volume lost | Control DB: 1 second. Site: 1 hour 1 minute. Correct stop: 0. | Machine build, then about 2 minutes | Site writes after the last backup. Logs, events, errors, job history. |
| One site DB | 1 hour 1 minute | One restart, then seconds | Writes after the restored backup |
| Bad deploy | Site: each hourly backup, 30 days. Control DB: none. | **Gap** | Bad data in the control DB |
| Deleted data | Record: 0 for 31 days. Site: 0. | Site: minutes. Record: **Gap**. | Record deleted for good over 30 days ago |
| S3 bucket lost | 0, while the volume is good | One restart | Backups of sites not written again. S3 copy of each archive. |
| S3 credentials leak | 0 | One restart | Nothing |
| `KEY_SETS` lost | None | None | [What needs `KEY_SETS`](#what-needs-key_sets) |
| An admin cannot sign in | 0 | Minutes | Only control admin, no passkey, lost TOTP: **Gap** |

### Backups

- The control DB goes to S3 in 1 second, and at a stop.
- A written site goes to S3 when its backup is 1 hour old (`SITE_BACKUP_INTERVAL_IN_SECONDS`), and at a stop. The
  site job checks each minute, 500 sites a run. A new site goes in the first minute.
- S3 keeps a replaced site backup 30 days (`SITE_BACKUP_RETENTION_DAYS`), and control DB files 90 days.
- With the banner `S3 not connected`, `S3 is not working` or `S3 is off`, nothing is backed up.
- **Gap:** If S3 stops while the server runs, no banner shows it and no page is sent. Each upload that fails is an
  error on **Errors**. The backups can be old with no warning.

### Start with an empty volume

The server recovers with no person ([deploy.md](deploy.md), steps 5.2 to 5.7).

- Lock wait (`<HOST_NAME>/server.lock`) after a stop that was not correct: 60 seconds.
- Control DB restore: seconds. The start stops after 15 minutes.
- Sites: about 2 ms each to open. Then the server accepts requests, and restores 16 sites at a time: about 7 ms
  each, plus the download. An unavailable site answers 503.
- Tries for sites still unavailable: after 1, 2, 4, 8, 16 and 32 minutes.
- Measured: 300 empty sites in 2.1 seconds, on 4 CPUs, with S3 in memory.
- **Gap:** The restore is not measured against a real S3 store, or with sites of 20 MB.
- Archived sites stay archived, in S3. The jobs, logs and live DBs start empty.

### S3 objects

- Site backups and archives (`.tar.enc`) are encrypted with `KEY_SETS` before the upload.
- S3 encrypts the control DB replica with a key made from `KEY_SETS` (SSE-C).
- Object names are not encrypted. They contain the site IDs.

### What needs `KEY_SETS`

| Without `KEY_SETS` | Data |
| --- | --- |
| Cannot be decrypted | Site backups and archives in S3. Connector credentials, push keys and tokens, emails. |
| S3 does not give it | Control DB replica |
| Not accepted | TOTP codes: nobody signs in with a password. Nightscout tokens: no app uploads or reads. Sign-in cookies and tokens. |

### Tests

Tests prove these procedures: machine or volume lost, site DB missing, S3 bucket emptied, hourly backup, backup at a
stop, S3 lifecycle rules, archive and restore. To run the restore tests, see
[maintenance](maintenance.md#restore-test).

**Not tested:** The tests use an S3 in memory (`testutils.FakeS3`), which does not encrypt the control DB's replica
(no SSE-C).

## Gaps

Each gap has a **Gap** mark in its section. [TODOs.md](../TODOs.md), Operations, lists the gaps in priority order.
