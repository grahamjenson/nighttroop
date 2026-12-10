# Roll the keys: generations

A **generation** is one set of keys that are made together. `KEY_SETS` is the first generation. Each server has it,
and most servers never have a different one. To roll the keys, you add a generation as a new secret,
`KEY_SET_<NAME>`. You never edit a secret that is set.

A roll has three stages:

1. [Add a generation](#add-a-generation-on-flyio).
2. [Promote it](#promote-a-generation).
3. [Migrate the stored secrets](#migrate-the-stored-secrets). This stage is optional.

The control DB replica and the backups [follow by themselves](#the-replica-and-the-backups-follow).

**Warning:** Keep every `KEY_SET_<NAME>` and `KEY_SETS` forever, on the server and in the password manager. Each
generation is the only one that reads the backups, archives, replica files and secrets that it encrypted.

## Generations

| | `KEY_SETS` | `KEY_SET_<NAME>` |
| --- | --- | --- |
| What it is | The first generation | A generation that you add to roll the keys |
| Necessary | Yes. Without it the server does not start: `KEY_SETS is not set`. | No |
| Made by | `go run cmd/keysets/create_keysets.go` | `go run cmd/keysets/create_keysets.go <NAME>` |
| Format | Four key sets in one line, with a comma between them: encryption, file, JWT, MAC | One word: base64 of JSON with a `version` and one key for each job |
| Keys | Encryption, file, JWT, index, replica. The MAC key set does the index job and the replica job. | Encryption, file, JWT, replica. No index key. |

`<NAME>` is 1 to 32 characters of `A-Z`, `0-9` and `_`, and is not `KEY_SETS`. Use the year and a letter, for
example `2027A`. The server reads at most 16 `KEY_SET_<NAME>` variables.

## Jobs

| Job | Use | Which generation does it |
| --- | --- | --- |
| `encryption` | Secrets in the control DB, Nightscout tokens | The primary encrypts. Each generation decrypts. |
| `file` | Backups and archives of sites in S3 | The primary encrypts. Each generation decrypts. |
| `jwt` | Sign-ins | The primary signs. Each generation verifies. |
| `index` | Nightscout host MACs (`site_connectors.url_host_mac`) | Always `KEY_SETS`. It never moves, because a stored MAC cannot be made again without the host. |
| `replica` | The SSE-C key of the control DB replica in S3 | The replica generation. Each start makes it the primary. |

- The **primary** generation and the **replica** generation are not in the environment. The control DB records them
  (`server_settings.key_sets_json`).
- If the control DB records none, `KEY_SETS` is both. Thus a new `KEY_SET_<NAME>` never makes itself the primary,
  whatever its name.
- A control admin changes the primary generation on the **Keys** page ([Promote a generation](#promote-a-generation)).
- The server changes the replica generation to the primary when it starts.

## Add a generation on Fly.io

`<app>` is the name of the Fly app. `fly secrets set` restarts the server: it does not answer for some seconds.

1. Make the generation:

   ```sh
   go run cmd/keysets/create_keysets.go 2027A
   ```

   It prints one line: `KEY_SET_2027A=<value>`.
2. Save that line in the password manager as a new entry. Do not change the entry of `KEY_SETS` or of a different
   generation.
3. Give it to the server:

   ```sh
   fly secrets set --app <app> KEY_SET_2027A='<value>'
   ```

4. Read the logs:

   ```sh
   fly logs --app <app> --no-tail | grep "Generations of keys"
   ```

   Check: the line shows `generations="[KEY_SETS 2027A]"` and `primary=KEY_SETS`.
5. Do the [checks](#checks).

If `KEY_SETS` and each `KEY_SET_<NAME>` of the server are in your environment, step 1 also makes sure that the new
keys do not have the Tink key ID of a key that the server has.

## Checks

1. Make sure that the logs have no line `No generation of keys decrypts some stored secrets`.
2. Sign in to the control plane with your password and TOTP code.
3. Sign in to a site with a password and a TOTP code.
4. On the control plane, open **Connectors**. Make sure that connectors sync, and no connector shows a new failed sync.
5. On a site with Push Credentials, send a test push from **Push Devices**.

## Promote a generation

A promote makes one generation the primary. The server does not restart, and no person is signed out.

1. [Add the generation](#add-a-generation-on-flyio) and do the [checks](#checks).
2. Sign in to the control plane as an admin. A read only admin sees the page, but cannot promote.
3. Open the user menu, then **Keys**.
4. Make sure that the page lists the new generation, and that a different generation shows **Primary**.
5. In the row of the new generation, select **Promote**, then **Continue**.
6. Make sure that the row of the new generation shows **Primary**.
7. Do the [checks](#checks).

| After a promote | What the server does |
| --- | --- |
| A secret that is saved (connector, Push Credentials, push token, TOTP secret, email) | Encrypts it with the new primary |
| A backup or archive that is written to S3 | Encrypts it with the new primary |
| A sign-in, and a new report link | Signs it with the new primary |
| A stored secret, a backup and an archive from before | Reads each with the generation that encrypted it. Does not change them. |
| A sign-in and a report link from before | Accepts them |
| The control DB replica | No change until the next start. The page says that the replica moves then. |
| Nightscout host MACs | No change. `KEY_SETS` always makes them. |

- The **Stored secrets start with** column shows the first 6 characters of each ciphertext that the generation
  encrypts. It is not a secret.
- The page shows no key.
- The promote is a `Generation of keys promoted` event, with the admin, the old primary and the new primary.
- The log has the line `Promoted a generation of keys to the primary` with `from`, `to` and `by`.
- The server writes the record, then uses the new primary. If it stops between the two, the next start uses the
  recorded primary. Nothing is lost.

## Migrate the stored secrets

A migrate encrypts stored secrets again with the primary generation. There are three separate actions. No action
moves the secrets of a different group.

| Action | What it moves |
| --- | --- |
| **Migrate** in the row of a site | The stored secrets of that site |
| **Migrate all sites** | The stored secrets of each site, one site at a time. Not the control plane. |
| **Migrate control** | The stored secrets of no site: TOTP secrets and emails of control admins, and Push Credentials for every site |

1. [Promote the generation](#promote-a-generation).
2. Open **Keys**. The table **Stored secrets of** shows each site that has secrets to move.
3. In the row of one site, select **Migrate**, then **Continue**.
4. Wait until the page shows `The last move ended`.
5. Make sure that the row of the site is not in the table.
6. Sign in to that site. Make sure that its connectors sync and a test push arrives.
7. Select **Migrate all sites**, then **Continue**.
8. Wait until the page shows `The last move ended` and **All sites** shows 100%.
9. Select **Migrate control**, then **Continue**.
10. Wait until the page shows `The last move ended` and the top line shows 100%.
11. Do the [checks](#checks).

A migrate is optional: each generation is kept, so each stored secret stays readable without it.

- A move changes only ciphertexts. No person is signed out, and a verified email stays verified.
- A move encrypts 100 secrets, then waits 1 second. Thus 5000 sites take about 90 minutes.
- Only one move runs at a time. While it runs, the page shows the secrets moved and the sites finished.
- Each move is a `Stored secrets moved to the primary generation of keys` event, with the admin, the scope, the
  generations and the counts. The log has the line `Moved stored secrets to the primary generation of keys`.
- The table shows the first 50 sites that have secrets to move.

| Problem | Result | Fix |
| --- | --- | --- |
| The server restarts during a move | The move ends. Each secret stays readable. The page shows a percent below 100. | Select the action again. |
| A promote during a move | The move stops. The page shows `The last move stopped`. Each secret stays readable. | Select the action again. It moves to the new primary. |
| The page shows `No generation of keys decrypts ...` | A generation was lost by mistake. Those secrets are not moved. The percent stays below 100. | Set the `KEY_SET_<NAME>` that has their key again. Then migrate again. |
| A second move is started while one runs | Refused (400). Nothing changes. | Wait until the first move ends. |
| A read only admin sends a migrate | Refused (403). Nothing changes. | Sign in as an admin. |

## The replica and the backups follow

No action moves the control DB replica or a backup.

| Data | What the server does |
| --- | --- |
| The control DB replica | At each start, if the primary is not the replica generation, the server moves the replica to the primary. |
| A site backup | Each new backup is encrypted with the primary. It replaces the backup of that site in S3. |
| An archive of a site | An archive that is written after the promote is encrypted with the primary. |
| A backup or archive from before the promote | It stays with the generation that wrote it. This is correct, because each generation is kept. |

The move of the replica at a start:

1. The server deletes the old files at the path of the primary, if a replica was there before.
2. It sends the full control DB to that path, with the SSE-C key of the primary.
3. It records the primary as the replica generation. The log has the line
   `Control DB's replica moved to the primary generation of keys`.

- The replica of `KEY_SETS` is at `<host>/litestream/control`. The replica of a `KEY_SET_<NAME>` is at
  `<host>/litestream/control-<NAME>`.
- The server does not change the replica of the old generation. It stays in S3.
- A restore reads the replica of each generation that is set, and restores the one that was written last. The log
  has the line `Control DB restored from the replica written to last`, with the generation.
- `go run cmd/keysets/restore_replica.go <path>` does the same restore. It needs `KEY_SETS` and each
  `KEY_SET_<NAME>`, and no control DB.

| If the server stops | Result | Fix |
| --- | --- | --- |
| Before the full control DB is in S3 at the new path | The record does not change. The replica of the old generation restores. | None. The next start moves the replica again. |
| After that, before the record | The two replicas restore. A restore uses the new one. | None. The next start moves the replica again. |
| S3 fails during the move | Start with S3 off: `The control DB's replication could not start`. SMS to the admin. | Start the server again when S3 works. |

## Go back

| Stage | Instruction |
| --- | --- |
| Added, not promoted | Do nothing. A generation that is not the primary encrypts nothing. Keep its secret. |
| Promoted | On **Keys**, promote the earlier generation again. Each generation reads what it encrypted and signed. The replica moves back at the next start. |
| Migrated | Promote the earlier generation again, then migrate again. The stored secrets move to it. |

## Failures

| Problem | Result | Fix |
| --- | --- | --- |
| `KEY_SETS` is not set, also when a `KEY_SET_<NAME>` is | No start: `KEY_SETS cannot be read: KEY_SETS is not set` | Set `KEY_SETS` from the password manager. |
| A value is empty, cut short, or not made by `create_keysets.go` | No start: `KEY_SET_<NAME> cannot be read`, with the cause | Set the full value from the password manager. |
| A name that is not permitted, more than 16 generations, a missing or unknown job, or a key of the wrong type | No start. The error gives the variable. | Make the generation again with `create_keysets.go`. |
| Two generations have a key with the same Tink key ID for one job (example: one value set with two names) | No start: `... have encryption keys with the same Tink key ID` | Unset the new secret, which no server used. Make the generation again. |
| The control DB records a primary or replica generation that is not set | No start: `the control DB records <NAME> as the primary generation of keys, and KEY_SET_<NAME> is not set`. The server never encrypts with a different key. | Set `KEY_SET_<NAME>` from the password manager. |
| A generation that is not the primary is lost by mistake while it still has stored secrets | Server starts. SMS to the admin: `No generation of keys decrypts some stored secrets`. The log names each secret: column, site, row, connector. No data lost. | Set the `KEY_SET_<NAME>` again. |
| A promote names a generation that the server does not have, a disabled generation, or the primary | Refused (400), with the cause. Nothing changes. | Add the generation first. |
| A read only admin sends a promote | Refused (403). Nothing changes. | Sign in as an admin. |
| A generation is lost by mistake while S3 has a backup or an archive that it encrypted | A restore of that site fails with a decrypt error | Set the `KEY_SET_<NAME>` again. |
| A generation is lost by mistake, and the newest control DB replica is its replica | A restore of the control DB uses an older replica of a different generation, or finds none | Set the `KEY_SET_<NAME>` again. Restore again. |
| A public key of `.env.dev` is in `KEY_SETS` or a `KEY_SET_<NAME>` (not development) | No start | Make new keys. |

No error message contains a key.

## What the server does at each start

1. It reads `KEY_SETS` and each `KEY_SET_<NAME>`, and refuses the values of the table above.
2. If the control DB is missing, it restores the replica that was written last, of the generations that are set.
3. It opens the control DB, and uses the primary generation and the replica generation that the DB records.
4. If the primary is not the replica generation, it [moves the replica](#the-replica-and-the-backups-follow).
5. It counts the stored secrets of each generation. The first 6 characters of a ciphertext identify its key.
   It logs `A generation of keys decrypts each stored secret` with `secrets=map[<generation>:<count>]`.
6. If a stored secret has the key of no generation, it pages the admin and names the secret.

A start does not encrypt a stored secret again. Thus a restart after a promote moves no stored secret.

## Key uses

What the code does with each job.

| Use | File and function |
| --- | --- |
| Read and merge the generations | `utils/security/generations.go`: `ReadGenerations`, `UseKeySets`. `data/db/server_settings.go`: `LoadKeySets`. |
| Promote | `data/db/server_settings.go`: `PromoteKeySet`. `server/controlapi/keys.go`. `utils/security/generations.go`: `UseKeySets` |
| Stored secrets of each generation | `data/db/key_roll.go`: `StoredSecretsByGeneration` |
| Migrate the stored secrets | `data/db/key_roll.go`: `MigrateSecrets`. `server/controlapi/keys.go`: `MigrateSecretsHandler`. Queries: `data/sql/controldb/queries/key_roll.sql` |
| EncryptFor, DecryptFor | `utils/security/encryption.go`: `EncryptFor`, `DecryptFor`, `Purpose`, `associatedData` |
| Backups and archives | `utils/security/encryption.go`: `EncryptingWriterFor`, `DecryptingReaderFor`. `utils/s3utils/s3.go`: `createTar`, `ExtractTar` |
| signJWT | `utils/security/jwt.go`: `signJWT`, `createJWTPrimitives`. `assume.go`, `report_link.go` |
| ReplicaKey, MACFor | `utils/security/encryption.go`: `ReplicaKey`, `MACFor` |
| Move and restore the replica | `data/replica/replica.go`: `Start`, `Restore`. `data/db/controldb.go`: `Replicate` |

### Encryption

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

`nightscout_host` is also a `Purpose`, but it is for `MACFor` (the index job), not for encryption.

### JWT

| Audience | Use | Lifetime | Made by |
| --- | --- | --- | --- |
| `control` | Sign in to the control plane | 1 hour | `GenerateControlJWTToken` |
| `user` | Sign in to a site, and the JWT of an app | 1 hour | `GenerateUserJWTToken` |
| `preauth` | The TOTP step of a sign in | 5 minutes | `GeneratePreAuthJWTToken` |
| `assume` | The link of a control admin to sign in as an identity | 1 minute | `GenerateAssumeJWTToken` |
| `report` | The report link of a clinician | No end | `GenerateReportJWTToken` |

## What does not use a key

| Secret | Why |
| --- | --- |
| Nightscout token in an app (AAPS, Loop, Trio, xDrip+, followers) | The server finds it by a digest made with no key, also when it cannot decrypt it |
| Passwords, backup keys, passkeys, push token hashes | Made with no key |
| Email verification links | In memory. Each restart of the server ends them. |
