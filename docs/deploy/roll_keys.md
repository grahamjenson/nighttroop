# Roll `KEY_SETS` to new keys

A key roll gives the server new keys and keeps every stored secret readable. No person or app gets new credentials.

```mermaid
flowchart LR
    k1["Old entry: old keys"] -- "steps 1 to 4" --> k2["Entry of step 3: old and new keys"]
    k2 -- "1 hour, then steps 8 to 10" --> k3["Entry of step 9: new keys only"]
    k3 -- "go back" --> k2
    k2 -. "never go back" .-> k1
    k3 -- "1 week with no problem" --> done["Delete the 2 older entries"]
```

## When to roll

- A person who knows `KEY_SETS` must not know it any more.
- `KEY_SETS` was shown: in a log, a screen share, a commit or a message. Then also change the S3 keys
  (`S3_ACCESS_KEY`, `S3_SECRET_KEY`): a roll does not change the MAC key set, and the old file key still reads old
  backups.
- Your policy gives a time limit for keys.

Do not roll during the deploy of a new version.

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

5. Read the logs. At its start, the server encrypts each stored secret again with the new key.

   ```sh
   fly logs --app <app> --no-tail | grep "Stored secrets"
   ```

   Check: the line `Stored secrets are all encrypted with the primary key of KEY_SETS` shows `re-encrypted=<count>`.
6. Do the [checks](#checks).

**Warning:** After step 4, do not use the old entry again. It cannot read what the new key encrypted.

### Remove the old keys

If you do not do steps 7 to 13, the server works with the value of step 2 permanently. The old keys can then still
read the stored secrets of a copy of the control DB made before the roll.

7. Wait 1 hour or more after step 4. Each sign in from before the roll has then ended.
8. Make the value that has only the new encryption and JWT keys:

   ```sh
   NEW="$(KEY_SETS="$BOTH" go run cmd/keysets/roll_keysets.go -drop-old)"
   ```

9. Save `$NEW` in the password manager as a new entry. Keep the entry of step 3.
10. Give it to the server:

    ```sh
    fly secrets set --app <app> KEY_SETS="$NEW"
    ```

11. Read the logs as in step 5. Check: the line shows `re-encrypted=0`.
12. Do the [checks](#checks) again.
13. After a week with no problem, delete the old entry and the entry of step 3 from the password manager.

## Checks

1. Make sure that the logs have the line of step 5, and no line `KEY_SETS cannot decrypt stored secrets`.
2. Sign in to the control plane with your password and TOTP code.
3. Sign in to a site with a password and a TOTP code.
4. On the control plane, open **Connectors**. Make sure that connectors sync, and no connector shows a new failed sync.
5. On a site with a phone, make sure that the device status of the phone continues to arrive.
6. On a site with Push Credentials, send a test push from **Push Devices**.
7. Write to a site. After an hour, make sure that its control page shows a **Backup uploaded** time after the roll.

## Go back

| When | What to do |
| --- | --- |
| After step 4, before step 10 | Nothing. The value of step 2 reads all that the old and new keys made. |
| After step 10 | Set `KEY_SETS` to the entry of step 3. It reads all that the value of step 8 reads. |
| You set the old entry after step 4 | Set the entry of step 3. No secret was changed or lost. |

## Failures

| Problem | Result | Fix |
| --- | --- | --- |
| Old keys removed before a start with both values (step 4 not done), or `KEY_SETS` replaced with new keys | Server starts. SMS to the admin: `KEY_SETS cannot decrypt stored secrets`. The log names each secret: column, site, row, connector. No connector sync, no push, no sign in with TOTP. Nightscout tokens of apps work. No data lost. | Set the value that has the old keys (entry of step 3, or the old entry). The start reads the secrets, and encrypts them again if the value has a new primary key. |
| `KEY_SETS` has no file key that made a backup | A restore of that site fails with a decrypt error | Set a value that has that key. `roll_keysets.go` never removes a file key. |
| `KEY_SETS` has a new MAC key set | The control DB replica cannot be read. Nightscout host MACs change. | Put back the old MAC key set. `roll_keysets.go` never changes it. |
| The server stops while it encrypts the secrets again | Some secrets have the new key, some the old. Both can be read. | None. The next start continues. |
| The value is cut short when you paste it | No start: `KEY_SETS cannot be read` | Set the full value from the password manager. |

## How `KEY_SETS` works

`KEY_SETS` is four key sets in one line, with a comma between them. The **primary key** of a key set encrypts and
signs. Every key of a key set decrypts and verifies.

| Key set | Use | A roll adds a new primary key | The old keys are removed |
| --- | --- | --- | --- |
| 1. Encryption | Secrets in the control DB, Nightscout tokens | Yes | Yes, in step 8 |
| 2. File | Backups and archives of sites in S3 | Yes | No, never |
| 3. JWT | Sign-ins | Yes | Yes, in step 8 |
| 4. MAC | The SSE-C key of the control DB replica, Nightscout host MACs | No | No |

`cmd/keysets/roll_keysets.go` reads `KEY_SETS` from the environment and prints the new value. `-drop-old` removes
the old encryption and JWT keys. The server image has it as `roll_keysets`.

## Key uses

What the code does with each key set, by its position in `KEY_SETS`. The code comments point to this section.

```mermaid
flowchart LR
    ks["KEY_SETS"] --> k1["1. Encryption: AES-256-GCM"]
    ks --> k2["2. File: streaming AES-256-GCM"]
    ks --> k3["3. JWT: HS256"]
    ks --> k4["4. MAC: HMAC-SHA256"]
    k1 --> u1["EncryptFor, DecryptFor: 8 purposes"]
    k2 --> u2["Backups and archives in S3"]
    k3 --> u3["signJWT: 5 audiences"]
    k4 --> u4["ReplicaKey, MACFor"]
```

| Node | File and function |
| --- | --- |
| KEY_SETS | `utils/security/encryption.go`: `ConfigCreateEncryptionKeys`. `cmd/keysets/create_keysets.go` makes a new value. |
| EncryptFor, DecryptFor | `utils/security/encryption.go`: `EncryptFor`, `DecryptFor`, `Purpose`, `associatedData` |
| Backups and archives | `utils/security/encryption.go`: `EncryptingWriterFor`, `DecryptingReaderFor`. `utils/s3utils/s3.go`: `createTar`, `ExtractTar` |
| signJWT | `utils/security/jwt.go`: `signJWT`, `createJWTPrimitives`. `assume.go`, `report_link.go` |
| ReplicaKey, MACFor | `utils/security/encryption.go`: `ReplicaKey`, `MACFor` |

### 1. Encryption key set

Each ciphertext has its purpose and its site in its associated data. It decrypts only for that purpose and site.

| Purpose | What it encrypts | Where the ciphertext is |
| --- | --- | --- |
| `connector` | The URL or username, and the password, of a connector | `site_connectors.url_or_username_enc`, `password_enc` |
| `totp` | A TOTP secret | `site_identities.totp_secret_enc`, `control_identities.totp_secret_enc` |
| `push_secret` | The secret of Push Credentials | `push_credentials.secret_enc` |
| `push_token` | The push token of a device | `push_registrations.token_enc` |
| `site_email` | The email address of a site | `sites.email_enc` |
| `control_email` | The email address of a control admin | `control_identities.email_enc` |
| `nightscout_token` | The Nightscout token of an identity | In the app. The control DB has only a digest of it. |
| `welcome_passkey` | The site of a passkey offer on a new site (15 minutes) | A cookie |

`nightscout_host` is also a `Purpose`, but it is for `MACFor` (key set 4), not for encryption.

### 3. JWT key set

| Audience | Use | Lifetime | Made by |
| --- | --- | --- | --- |
| `control` | Sign in to the control plane | 1 hour | `GenerateControlJWTToken` |
| `user` | Sign in to a site, and the JWT of an app | 1 hour | `GenerateUserJWTToken` |
| `preauth` | The TOTP step of a sign in | 5 minutes | `GeneratePreAuthJWTToken` |
| `assume` | The link of a control admin to sign in as an identity | 1 minute | `GenerateAssumeJWTToken` |
| `report` | The report link of a clinician | No end | `GenerateReportJWTToken` |

### What a roll and a drop change

| Key set | `RollKeySets` (steps 2 to 4) | `DropOldKeySets` (step 8) | What the drop removes |
| --- | --- | --- | --- |
| 1. Encryption | Adds a key and makes it primary. The start encrypts the 6 stored purposes again (`ReEncryptSecrets`, `data/db/key_roll.go`). | Deletes each key that is not primary | An old Nightscout token no longer decrypts: the server finds it by its digest. A welcome passkey cookie ends. A stored secret that the start did not encrypt again cannot be read. |
| 2. File | Adds a key and makes it primary | No change | Nothing |
| 3. JWT | Adds a key and makes it primary | Deletes each key that is not primary | Each JWT that an old key signed: sign-ins, and each `report` link made before the roll. |
| 4. MAC | No change | No change | Nothing |

Both functions are in `utils/security/roll.go`. `cmd/keysets/roll_keysets.go` calls them.

## What a roll does to each secret

| Secret | Rolled? | What a person must do |
| --- | --- | --- |
| In the control DB: connector URL, username and password; Push Credentials and push tokens; TOTP secrets; emails | Yes: the start encrypts each again | Nothing |
| Nightscout token in an app (AAPS, Loop, Trio, xDrip+, followers) | No: the server finds it by a digest made with no key | Nothing |
| Passwords, backup keys, passkeys, push token hashes | No: made with no key | Nothing |
| Sign in of a browser | Ends when the old keys are removed | Sign in again |
| JWT of an app (1 hour) | Ends when the old keys are removed | Nothing: the app gets a new JWT with its Nightscout token |
| In progress: TOTP step of a sign in (5 minutes), link to sign in as an identity (1 minute), passkey offer on a new site (15 minutes) | Ends when the old keys are removed | Start it again |
| Site backups and archives in S3 | New backups use the new key. Old backups stay readable. | Nothing |
| Control DB replica in S3, Nightscout host MACs (MAC key set) | No | Nothing |
| Email verification links (in memory) | Each restart of the server ends them | Send the link again |

## Limits

- The MAC key set does not roll. Its primary key makes the SSE-C key of the control DB replica, and S3 can read the
  replica only with that key. To protect the replica, change the S3 keys.
- The file key set keeps its old keys. A site with no writes, and an archived site, keep the backup that an old key
  made. To remove an old file key safely, every backup and archive must first be made again. No tool does this.
- The server encrypts at most 1000 secrets in each read of the control DB, and continues until none is left.
