# Disaster recovery

How to recover a production Nighttroop server from each disaster. **Gap** marks a recovery that has no command or
page yet ([Gaps](#gaps)).

- [docs/deploy.md](deploy.md) has what is backed up, and what the server does at each start.
- [The Fly.io production guide](deploy/prod_flyio/README.md) has the commands that make and start the machine, and
  the procedure to change `KEY_SETS`.

## Words

| Word | Meaning |
| --- | --- |
| Recovery point | How old the newest backup can be. Data written after it is lost. |
| Recovery time | How long the recovery takes, from the first step to a server that serves the data. |
| Control site | `https://control.<HOST_NAME>`, where a control admin signs in. |

## Summary

| Disaster | Recovery point | Recovery time | Cannot be recovered |
| --- | --- | --- | --- |
| [The machine or its volume is lost](#the-machine-or-its-volume-is-lost) | Control DB: 1 second. Each site: 1 hour and 1 minute. | The time to make a machine, then about 2 minutes | Site writes after each site's last backup. All logs, events, errors and job history. |
| [One site DB is corrupt or unavailable](#one-site-db-is-corrupt-or-unavailable) | 1 hour and 1 minute | One restart, then seconds | Writes after the backup that is restored |
| [A bad deploy wrote bad data](#a-bad-deploy-wrote-bad-data) | A site: each hourly backup of the last 30 days. Control DB: none. | **Gap** | Bad data in the control DB |
| [A person deleted data by mistake](#a-person-deleted-data-by-mistake) | A record: 0 for 31 days. A site: 0. | Minutes for a site. **Gap** for a record. | A record deleted for good more than 30 days ago |
| [The S3 bucket is lost](#the-s3-bucket-is-lost) | 0, while the volume is good | One restart | The backups of sites that are not written again. The S3 copy of each archive. |
| [The S3 credentials leak](#the-s3-credentials-leak) | 0 | One restart | Nothing |
| [`KEY_SETS` is lost](#key_sets-is-lost) | None | None | Every S3 backup, every TOTP secret, every encrypted credential |
| [The control admin loses their password or TOTP](#the-control-admin-loses-their-password-or-totp) | 0 | Minutes | The only admin, with no passkey, loses their TOTP: **Gap** |
| [A site's admin loses their password or TOTP](#a-sites-admin-loses-their-password-or-totp) | 0 | Minutes | Nothing, while the control admin can sign in |

### Where the recovery points come from

| Data | Backup | Code |
| --- | --- | --- |
| Control DB | Litestream sends each write to S3 within a second, and the last writes at a stop. | `data/replica/replica.go` (`Start`, `Close`) |
| Site DB | Each minute, the site job backs up each site that was written, if its last backup is 1 hour old (`SITE_BACKUP_INTERVAL_IN_SECONDS`). | `background/backup_sites/job.go` (`checkEvery`, `BackupWrittenSites`) |
| Site DB, at a stop | The server backs up each site that was written after its last backup. | `startup/startup.go` (`shutdown`), `BackupToS3` |
| New site | The site job uploads it in the first minute. | `BackupSitesNotUploaded` |
| Old versions | S3 keeps each replaced site backup 30 days (`SITE_BACKUP_RETENTION_DAYS`), and control DB files 90 days. | `utils/s3utils/s3.go` (`RetentionRules`) |

- The recovery points are true only while S3 works. If the control site shows `S3 not connected`, `S3 is not
  working` or `S3 is off`, nothing is backed up.
- If S3 stops while the server runs, no banner shows it and no page is sent. Each failed upload is an error on the
  control site's **Errors** page. **Gap.**
- One run of the site job backs up 500 sites at most. A server with more sites due in one minute backs up the others
  in the next minutes.

## Before a disaster

Do these steps one time. Without them, some disasters have no recovery.

1. Keep `KEY_SETS` in a password manager, and a second copy in a different place.
2. Keep `HOST_NAME`, `S3_URL`, `S3_BUCKET`, `S3_ACCESS_KEY` and `S3_SECRET_KEY` with it.
3. Make a second control admin on the control site's **Admins** page.
4. Add a passkey and a verified email on the control site's **Account** page.
5. Set up paging ([docs/maintenance.md](maintenance.md#paging)).
6. Tell each site's owner to keep the backup key that the site shows one time.

## The machine or its volume is lost

- **Lost at most:** 1 second of the control DB. 1 hour and 1 minute of each site's writes. If the server stopped
  correctly before the loss, nothing.
- **Cannot be recovered:** the jobs, logs and live DBs (events, errors, logs, job history). They start empty.
- **Recovery time:** the time to make the machine, then the start. The start is automatic.

### What the server does at start

A server with an empty volume, S3 and the same settings recovers by itself
([deploy.md 5.2 to 5.7](deploy.md#step-5-start-the-new-version)):

1. It tests S3. It takes the lock `<HOST_NAME>/server.lock`.
   - If the lost server did not stop correctly, the start waits 60 seconds for its lock.
2. It restores the control DB from its replica, because `data/db/controldb.sqlite` is missing.
3. It opens the control DB. Each site with no DB file is unavailable (`DB missing`).
4. It accepts requests. An unavailable site answers 503.
5. In the background, it restores each unavailable site from its S3 backup, 16 at a time.
6. It tries the sites that are still unavailable again after 1, 2, 4, 8, 16 and 32 minutes.

Archived sites stay archived. Their archives are in S3.

### What a person does

1. Do not run setup on the new server.
2. Get `KEY_SETS`, `HOST_NAME` and the S3 settings from the password manager.
3. Make the machine and its volume with the same settings
   ([production guide](deploy/prod_flyio/README.md)).
4. Read the start logs: `fly logs --app <app>`.
5. Find `Control DB restored from its replica in S3` in the logs.
6. Find `Unavailable site's DB restored from its backup` for each site.
7. Sign in to the control site with the same credentials as before.
8. Make sure that the red banner does not show `Sites unavailable`.
9. Open **Events**. Each restored site has one `Site db missing` event with `restored` true.
10. Open **Sites**. Make sure that no site is marked `Unavailable`.
11. Tell each site's owner that up to 1 hour of data can be missing.

**Warning:** If the logs show `SET UP NIGHTTROOP`, stop the machine and do not enter the setup code. The server did
not find its replica, and is a new, empty server.

| Log line | Cause | Fix |
| --- | --- | --- |
| `Control DB has no replica in S3, so the server starts with a new control DB` | `HOST_NAME` or `S3_BUCKET` is not that of the lost server. The replica is at `<HOST_NAME>/litestream/control`. | Correct the setting, and start again. The server moves the empty control DB away, and restores the replica. |
| `Control DB is missing and S3 is off, so the server starts with a new control DB` | `S3_URL` is not set. | Set it, and start again. |
| `S3_URL is set but S3 is not working` | The S3 keys or the URL are wrong, or S3 is down. The server does not start. | Correct them, and start again. |
| `cannot restore the control DB from its replica` | S3 failed during the restore, or `KEY_SETS` is not that of the lost server. The server does not start. | Read the error. Put back the correct `KEY_SETS`, or start again. |

### Sites that stay unavailable

The control site's banner lists them, with why. Open the site's page (**Sites**, then the site).

| Reason in the site's `Site db missing` event | Meaning | Fix |
| --- | --- | --- |
| `not_in_backup` | S3 has no backup of the site. For example, it was made in the last minute before the loss. | Use **New Empty DB**. The site is served again, empty, with its identities. |
| `restore_failed` | The download failed, or the backup does not open. | In **Backups in S3**, use **Restore** on an older backup. |
| `s3_not_working` | S3 is off. | Correct S3, and restart the server. |

After the last try (about 1 hour), the server does not try again until the next start. Restart it to try again.

### How long it takes for N sites

| Step | Time | Source |
| --- | --- | --- |
| Wait for the lock of a server that did not stop correctly | 60 seconds | `lockStaleAfter`, `utils/s3utils/lock.go` |
| Restore the control DB | Seconds. The start stops after 15 minutes. | `restoreTimeout`, `data/replica/replica.go` |
| Open N sites | About 2 ms for each site | [deploy.md 5.6](deploy.md#56-open-every-site) |
| Restore N sites | 16 at a time. About 7 ms for each site, plus the download of its backup. | Measured: 300 empty sites in 2.1 seconds, on 4 CPUs, with S3 in memory |

- Thus 10 sites are back in less than a second, and 1000 sites in about 7 seconds, plus the downloads.
- **Gap:** The restore is not measured against a real S3 store, or with sites of 20 MB.

## One site DB is corrupt or unavailable

- **Lost at most:** the site's writes after its last backup: 1 hour and 1 minute.
- **Recovery time:** one restart, then seconds.

The server finds a DB that does not open only at start. If a DB is damaged while the server runs, the site's pages
give errors. The control site's **Errors** page has them, with the site ID.

1. Restart the server: `fly machine restart --app <app>`.
2. Sign in to the control site. Open **Events**, and find the site's `Site db missing` event.
3. If the event has `restored` true, the server restored the site from its latest S3 backup. Stop here.
4. If there is no event, the DB opened. See the **Gap** below.
5. If the banner lists the site, open its page (**Sites**, then the site).
6. In **Backups in S3**, use **Restore** on the newest backup before the damage.
7. If no backup opens, use **Download DB**, repair the file, and use **Upload DB**.
8. If nothing can be repaired, use **New Empty DB**. The site's data is lost, and its identities are kept.

- The server keeps the DB that did not open, as `<site>.sqlite.unopened-<time>`.
- **Backups in S3** lists the newest 100 versions. S3 keeps each version 30 days.
- These actions are only on the page of an unavailable site.
- **Gap:** A damaged DB that still opens is not unavailable, so no page restores it. See
  [the next disaster](#a-bad-deploy-wrote-bad-data).

## A bad deploy wrote bad data

First, release a fixed version ([deploy.md, fix forward](deploy.md#after-a-version-serves-fix-forward)). An older
version cannot open DBs that a newer version migrated.

| Bad data in | Old copies | Recovery |
| --- | --- | --- |
| A site DB | Each backup of the site, 30 days, in S3 as versions of `<HOST_NAME>/sites/<site>.tar.enc` | **Gap:** no page restores a version to a site that is not unavailable. |
| The control DB | None that a tool can restore | **Gap:** `restore_replica.go` and the start restore only the newest state. |

To read a site's data as it was, without a change to the server:

1. List the versions:
   `aws s3api list-object-versions --endpoint-url <S3_URL> --bucket <S3_BUCKET> --prefix <HOST_NAME>/sites/<site>.tar.enc`.
2. Get one:
   `aws s3api get-object --endpoint-url <S3_URL> --bucket <S3_BUCKET> --key <HOST_NAME>/sites/<site>.tar.enc --version-id <id> site.tar.enc`.
3. Decrypt it, with `KEY_SETS` in the environment:
   `go run cmd/keysets/decrypt_tar_lz4_enc.go <HOST_NAME>/sites/<site>.tar.enc < site.tar.enc`.
4. Open `<site>.sqlite` with a SQLite tool.

The key in step 3 must be the object key exactly, because the backup is encrypted for that key.

## A person deleted data by mistake

| What was deleted | Where it is now | How to get it back |
| --- | --- | --- |
| A record, on a site page or by the Nightscout API (a soft delete) | Its row is in the site DB, marked deleted, while it is younger than `RETENTION_HOT_DAYS` (31 days; a device status: 7 days). | **Gap:** no page restores it. The app that made it can upload it again: a create with the same identifier replaces the deleted record. |
| A record, deleted for good by the Nightscout API | In the site's S3 backups that are older than the delete, for 30 days | Read it from an old backup ([steps](#a-bad-deploy-wrote-bad-data)), and enter it again. |
| CGM readings and treatments older than 31 days | Not deleted by a person: the site job keeps them as cold days ([docs/retention.md](retention.md)). | Nothing to do. Reports show them. |
| A site, by its admin (**Delete Site**) | The site is archived, not deleted: its archive is on the volume and in S3. | The control site's **Archived Sites** page, **Restore**. |
| A site's data, by a control admin (**New Empty DB**) | The DB that did not open is beside the new one, as `.unopened-<time>`. The S3 versions stay 30 days. | A shell on the machine. **Gap:** no page. |

## The S3 bucket is lost

- **Lost at most:** nothing, while the volume is good. The DBs on the volume are complete.
- **At risk until fixed:** a volume loss with no backups loses everything.

1. Make a new bucket. The server sets versioning and the lifecycle rules at start.
2. Set `S3_BUCKET`, `S3_URL` and the keys ([production guide](deploy/prod_flyio/README.md)).
3. Restart the server.
4. On the control site, make sure that no `S3` banner shows.
5. Wait 1 hour. On **Sites**, make sure that **Backup Uploaded** of each site in use is newer than the restart.

- The control DB replicates to the new bucket at the start, because the bucket has no replica.
- If the bucket is there but its objects are deleted, do steps 3 to 5 only.
- A site uploads again only after it is written. A site that nobody writes has no backup in the new bucket.
- An archived site has its archive only on the volume, in `data/backup`.
- **Gap:** no command uploads every site and every archive again.

## The S3 credentials leak

A person with the keys can read, replace and delete objects, and take the server's lock.

| Object | Protection |
| --- | --- |
| Site backups and archives (`.tar.enc`) | Encrypted with `KEY_SETS` before the upload. They cannot be read without it. |
| Control DB replica | Encrypted by S3 with a key made from `KEY_SETS` (SSE-C). S3 does not give it without that key. |
| Object names | Not encrypted. They contain the site IDs. |

1. In the S3 provider, make new keys and delete the old keys.
2. Set `S3_ACCESS_KEY` and `S3_SECRET_KEY` ([production guide](deploy/prod_flyio/README.md)).
3. Restart the server.
4. On the control site, make sure that no `S3` banner shows.
5. In the provider, examine the bucket for deleted or replaced objects.

If `KEY_SETS` did not leak, the data in the backups did not leak. If objects were deleted, also do steps 3 to 5 of
[The S3 bucket is lost](#the-s3-bucket-is-lost).

## `KEY_SETS` is lost

**Cannot be recovered.** Nothing makes the same keys again.

| What needs `KEY_SETS` | Result without it |
| --- | --- |
| Site backups and archives in S3 | Cannot be decrypted |
| The control DB's replica in S3 | S3 does not give it |
| TOTP secrets of each identity and each control admin | No TOTP code is accepted, so nobody signs in with a password |
| Connector credentials, push keys and tokens, emails | Cannot be decrypted |
| Nightscout tokens of the apps | Not accepted, so no app uploads or reads |
| Sign-in cookies and tokens | Not valid |

- If the machine still runs, the value is in it. Read it now and save it:
  `fly ssh console --app <app> -C "printenv KEY_SETS"`.
- The site DBs on the volume are not encrypted. If the volume is good, a shell on the machine can copy
  `data/db/site/<letter>/<site>.sqlite`. Glucose and treatments are in these files.
- **Gap:** no tool puts such a file into a new server.
- To change `KEY_SETS` on purpose, see the [production guide](deploy/prod_flyio/README.md).

## The control admin loses their password or TOTP

| Lost | Condition | Recovery |
| --- | --- | --- |
| Password | The admin has a verified email, and the server sends email (`RESEND_API_KEY`, `RESEND_FROM`). | On the control sign in page, **Forgot your password?**. The link gives a new password. The TOTP code is still necessary. |
| Password or TOTP | The admin has a passkey. | Sign in with the passkey. |
| Password or TOTP | A second admin can sign in. | The second admin opens **Admins**, and uses **Reset password** or **Reset TOTP**. |
| TOTP | The only admin, with a passkey | Sign in with the passkey. On **Admins**, add a new admin, and use its credentials. |
| TOTP | The only admin, with no passkey | **Cannot be recovered. Gap:** no command resets a control admin. |

- A reset removes the admin's passkeys.
- The setup code does not help: the server gives one only while it has no admin.
- Thus do [Before a disaster](#before-a-disaster), steps 3 and 4.

## A site's admin loses their password or TOTP

| Who | Steps |
| --- | --- |
| The site's owner, with the site's backup key | Open `https://<HOST_NAME>/recover`. Enter the site ID and the backup key. |
| A control admin | Open the site's page on the control site. In **Identities**, use **Reset password** or **Reset TOTP**. Send the new credentials to the owner by a safe channel. |

- The recovery page gives the admin a new password and TOTP secret, and the site a new backup key. It turns off the
  site's other admins, and removes the admin's passkeys.
- The backup key works one time.
- **Warning:** Make sure that the person is the site's owner before you reset. A reset gives full access to the
  site's data.
- **Gap:** A site cannot be recovered by its verified email (TODOs, Accounts).
- If the owner has no backup key and cannot prove who they are, the site's data stays, and nobody gets access.

## Tests

| What is proved | Test |
| --- | --- |
| A server that lost its volume restores the control DB and each site from S3 with no person, and an archived site from its archive | `TestALostVolumeIsRestoredFromS3` (`startup/restore_volume_test.go`) |
| After every object of the bucket is deleted, a restart replicates the control DB again, and a written site is backed up again | `TestAnEmptiedBucketIsFilledAgainFromTheVolume` (`startup/restore_volume_test.go`) |
| A missing control DB is restored from its replica. The start logs what it does. | `TestRestoreControlDBIsLogged` (`startup/restore_control_test.go`) |
| A control DB that does not open is restored, and the admin is paged | `TestRestoreUnopenedControlDB` |
| A missing site DB is restored from its backup. A site with no backup stays unavailable. | `TestRestoreUnavailableSites` (`data/db/controldb_test.go`) |
| The retries, and the page after the last | `TestKeepRestoringUnavailableSites` (`data/db/site_unavailable_test.go`) |
| The stop backs up every written site and every new site | `TestBackupToS3BacksUpEverySitePastATicksLimit`, `TestBackupToS3UploadsASiteNotUploadedYet` (`background/backup_sites/job_test.go`) |
| Only a site written after its last backup, 1 hour ago, is backed up | `TestBackupWrittenSitesBacksUpOnlyDirtySites` |
| The control site archives and restores a site | `tests/bdd/control/archive_restore.bdd` |
| The page of an unavailable site lists its backups in S3 | `tests/bdd/unavailable/backups.bdd` |
| The S3 lifecycle rules | `TestRetentionRules` (`utils/s3utils/s3_test.go`) |

The tests use an S3 in memory (`testutils.FakeS3`). It does not encrypt the control DB's replica (no SSE-C).

## Gaps

The most important first.

1. **No page restores an older backup to a site that is not unavailable.** A bad deploy, a mistake or a damaged DB
   that opens has no recovery without a shell.
2. **S3 that stops while the server runs is not shown or paged.** The backups can be old with no warning.
3. **The control DB is restored only to its newest state.** Bad data in it stays.
4. **The only control admin, with no passkey, cannot recover a lost TOTP.**
5. **No command uploads every site and archive again** to a new bucket.
6. **No page restores a deleted record.**
7. **No tool puts a site DB file into a different server**, such as after `KEY_SETS` is lost.
8. **The restore is not measured** with a real S3 store and large sites.
9. **A site is not recovered by its verified email.**
