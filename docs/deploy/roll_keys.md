# Roll `KEY_SETS` to new keys

A key roll gives the server new keys and keeps every stored secret readable. No person or app gets new credentials.

## How `KEY_SETS` works

`KEY_SETS` is four key sets in one line, with a comma between them. Each key set can hold more than one key:

- The **primary key** of a key set encrypts and signs.
- Every key of a key set decrypts and verifies.

| Key set | Use | A roll adds a new primary key | The old keys are removed |
| --- | --- | --- | --- |
| 1. Encryption | Secrets in the control DB, Nightscout tokens | Yes | Yes, in step 8 |
| 2. File | Backups and archives of sites in S3 | Yes | No, never |
| 3. JWT | Sign-ins | Yes | Yes, in step 8 |
| 4. MAC | The SSE-C key of the control DB replica, Nightscout host MACs | No | No |

Two scripts in `cmd/keysets` change `KEY_SETS`. They read it from the environment and print the new value:

- `roll_keysets.go` adds the new primary keys.
- `roll_keysets.go -drop-old` removes the old encryption and JWT keys.

The server image has both, as `roll_keysets`.

## What a roll does to each secret

| Secret | Type | With the new key added | With the old keys removed |
| --- | --- | --- | --- |
| Connector URL, username and password (Dexcom, Libre, Nightscout) | Encrypted in the control DB | The start encrypts it again | It works |
| Push Credentials (APNs key, FCM account) and push tokens of apps | Encrypted in the control DB | The start encrypts it again | It works |
| TOTP secrets of site identities and control admins | Encrypted in the control DB | The start encrypts it again | It works |
| Emails of sites and control admins | Encrypted in the control DB | The start encrypts it again | It works |
| Nightscout token in an app (AAPS, Loop, Trio, xDrip+, followers) | Encrypted, kept by the app. The control DB has its digest, made with no key. | It works | It works: the server finds it by its digest |
| Passwords, backup keys, passkeys, push token hashes | Hashes and public keys, made with no key | No change | No change |
| Sign-in of a browser, and the JWT of an app (1 hour) | Signed | It works | A sign-in older than the roll ends. The person signs in again. An app gets a new JWT with its Nightscout token. |
| TOTP step of a sign-in (5 minutes), link to sign in as an identity (1 minute), passkey offer on a new site (15 minutes) | Signed or encrypted, in the browser | It works | It ends. The person starts it again. |
| Site backups and archives in S3 | Encrypted with the file key set | Old backups stay. New backups use the new key. | They can be read: the file key set keeps its old keys |
| Control DB replica in S3 | Encrypted by S3, with a key from the MAC key set | No change | No change |
| Nightscout host MACs | Made with the MAC key set | No change | No change |

- No app needs a new Nightscout token. No person needs a new password or TOTP secret.
- Email verification links are kept in memory. Each restart of the server ends them. Send the link again.

## When to roll

- A person who knows `KEY_SETS` must not know it any more.
- `KEY_SETS` was shown: in a log, a screen share, a commit or a message.
- Your policy gives a time limit for keys.

If `KEY_SETS` was shown, also change the S3 keys (`S3_ACCESS_KEY_ID`, `S3_ACCESS_SECRET_KEY`). A roll does not
change the MAC key set, and old backups stay readable with the old file key.

Do not roll during the deploy of a new version. Do one change at a time.

## Procedure on Fly.io

`<app>` is the name of the Fly app. Each `fly secrets set` restarts the server: it does not answer for some seconds.

### Add the new keys

1. Get the current `KEY_SETS` from the password manager. Put it in your shell:

   ```sh
   read -rs KEY_SETS && export KEY_SETS
   ```

2. Make the value that has the old keys and the new keys:

   ```sh
   BOTH="$(go run cmd/keysets/roll_keysets.go)"
   ```

3. Save `$BOTH` in the password manager as a new entry. Keep the old entry.
4. Give it to the server:

   ```sh
   fly secrets set --app <app> KEY_SETS="$BOTH"
   ```

5. When the server starts, it encrypts each stored secret again with the new key. Read the logs:

   ```sh
   fly logs --app <app> --no-tail | grep "Stored secrets"
   ```

   The line `Stored secrets are all encrypted with the primary key of KEY_SETS` shows `re-encrypted=<count>`.
6. Do the [checks](#checks).

**Warning:** After step 4, do not use the old entry again. It cannot read what the new key encrypted.

### Remove the old keys

7. Wait 1 hour or more after step 4. Sign-ins from before the roll then have ended by themselves.
8. Make the value that has only the new encryption and JWT keys:

   ```sh
   NEW="$(KEY_SETS="$BOTH" go run cmd/keysets/roll_keysets.go -drop-old)"
   ```

9. Save `$NEW` in the password manager as a new entry. Keep the entry of step 3.
10. Give it to the server:

    ```sh
    fly secrets set --app <app> KEY_SETS="$NEW"
    ```

11. Read the logs as in step 5. The line shows `re-encrypted=0`.
12. Do the [checks](#checks) again.
13. After a week with no problem, delete the old entry and the entry of step 3 from the password manager.

If you skip steps 7 to 13, the server works with the value of step 2 permanently. The old keys can then still read
the stored secrets of a copy of the control DB made before the roll.

## Procedure on a VPS

Use the same steps, with these commands:

- Steps 2 and 8, with no Go on the VPS:
  `docker run --rm -e KEY_SETS --entrypoint roll_keysets ghcr.io/grahamjenson/nighttroop:<version>`. For step 8, add
  `-drop-old`, and set `KEY_SETS` to the value of step 2.
- Steps 4 and 10: change `KEY_SETS` in `/opt/nighttroop/nighttroop.env`, then run `docker compose up -d`.
- Steps 5 and 11: `docker compose logs nighttroop | grep "Stored secrets"`.

## Checks

1. The log line of step 5 is there, and there is no line `KEY_SETS cannot decrypt stored secrets`.
2. Sign in to the control plane with your password and TOTP code.
3. Sign in to a site with a password and a TOTP code.
4. On the control plane, open **Connectors**. Connectors sync, and no new connector shows a failed sync.
5. On a site with a phone, the phone's device status continues to arrive. Its Nightscout token was not changed.
6. On a site with Push Credentials, send a test push from **Push Devices**.
7. An hour after a write to a site, its control page shows a **Backup uploaded** time that is after the roll.

## Failures

| Problem | Result | Fix |
| --- | --- | --- |
| The old keys are removed before a start with both values (step 4 skipped), or `KEY_SETS` is replaced with new keys | The server starts. It pages the admin with an SMS: `KEY_SETS cannot decrypt stored secrets`. The log names each secret: its column, site, row and connector. Connectors do not sync, pushes are not sent, and sign-ins with TOTP are refused. Nightscout tokens of apps continue to work. No data is lost: each secret stays as it is. | Set `KEY_SETS` to the value that has the old keys (the entry of step 3, or the old entry). The start then reads the secrets, and encrypts them again if the value has a new primary key. |
| `KEY_SETS` has no key of the file key set that made a backup | A restore of that site fails with a decrypt error | Set `KEY_SETS` to a value that has that key. `roll_keysets.go` never removes a file key. |
| `KEY_SETS` has a new MAC key set | The server cannot read the control DB replica, and Nightscout host MACs change | Put back the old MAC key set. `roll_keysets.go` never changes it. |
| The server stops while it encrypts the secrets again | Some secrets have the new key, some the old. Both can be read. | None. The next start continues. |
| The value is cut short when it is pasted | The server does not start: `KEY_SETS cannot be read` | Set the full value from the password manager. |

## Go back

- **After step 4, before step 10:** There is nothing to go back to. The value of step 2 reads all that the old keys
  and the new keys made. Stop here if you do not want to continue.
- **After step 10:** Set `KEY_SETS` to the entry of step 3 again. It reads all that the value of step 8 reads.
- **Never** set the old entry again after step 4. If you did, set the entry of step 3: no secret was changed or lost.

## Limits

- The MAC key set does not roll. Its primary key makes the SSE-C key of the control DB replica, and S3 can read the
  replica only with that key. To protect the replica, change the S3 keys.
- The file key set keeps its old keys. A site that is not written to, and an archived site, keep the backup that an
  old key made. To remove an old file key safely, every backup and archive must first be made again. No tool does this.
- The server encrypts at most 1000 secrets in each read of the control DB, and continues until none is left.
