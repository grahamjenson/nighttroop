# Roll the keys: generations

A **generation** is one set of keys that are made together. `KEY_SETS` is the first generation. Each server has it,
and most servers never have a different one. To roll the keys, you add a generation as a new secret,
`KEY_SET_<NAME>`. You never edit a secret that is set.

**Warning:** This release only reads a new generation. Promote, migrate and deprecate come in the next releases.
Until then, a generation that you add changes nothing: `KEY_SETS` encrypts and signs.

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
| `replica` | The SSE-C key of the control DB replica in S3 | The replica generation. A restore tries the key of each generation. |

- The **primary** generation and the **replica** generation are not in the environment. The control DB records them
  (`server_settings.key_sets_json`).
- If the control DB records none, `KEY_SETS` is both. Thus a new `KEY_SET_<NAME>` never makes itself the primary,
  whatever its name.
- No page changes the record yet. That is the promote step of the next release.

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

**Warning:** Keep each generation's entry while a backup or a secret that it encrypted exists. If a generation is
lost, nothing can read them.

If `KEY_SETS` and each `KEY_SET_<NAME>` of the server are in your environment, step 1 also makes sure that the new
keys do not have the Tink key ID of a key that the server has.

## Checks

1. Make sure that the logs have no line `No generation of keys decrypts some stored secrets`.
2. Sign in to the control plane with your password and TOTP code.
3. Sign in to a site with a password and a TOTP code.
4. On the control plane, open **Connectors**. Make sure that connectors sync, and no connector shows a new failed sync.
5. On a site with Push Credentials, send a test push from **Push Devices**.

## Go back

Remove the secret: `fly secrets unset --app <app> KEY_SET_2027A`. While `KEY_SETS` is the primary, nothing is
encrypted with the new generation, so nothing is lost.

## Failures

| Problem | Result | Fix |
| --- | --- | --- |
| `KEY_SETS` is not set, also when a `KEY_SET_<NAME>` is | No start: `KEY_SETS cannot be read: KEY_SETS is not set` | Set `KEY_SETS` from the password manager. |
| A value is empty, cut short, or not made by `create_keysets.go` | No start: `KEY_SET_<NAME> cannot be read`, with the cause | Set the full value from the password manager. |
| A name that is not permitted, more than 16 generations, a missing or unknown job, or a key of the wrong type | No start. The error gives the variable. | Make the generation again with `create_keysets.go`. |
| Two generations have a key with the same Tink key ID for one job (example: one value set with two names) | No start: `... have encryption keys with the same Tink key ID` | Remove the second secret. Make the generation again. |
| The control DB records a primary or replica generation that is not set | No start: `the control DB records <NAME> as the primary generation of keys, and KEY_SET_<NAME> is not set`. The server never encrypts with a different key. | Set `KEY_SET_<NAME>` from the password manager. |
| A generation that is not the primary is removed while it still has stored secrets | Server starts. SMS to the admin: `No generation of keys decrypts some stored secrets`. The log names each secret: column, site, row, connector. No data lost. | Set the `KEY_SET_<NAME>` again. |
| A generation is removed while S3 has a backup that it encrypted | A restore of that site fails with a decrypt error | Set the `KEY_SET_<NAME>` again. |
| A public key of `.env.dev` is in `KEY_SETS` or a `KEY_SET_<NAME>` (not development) | No start | Make new keys. |

No error message contains a key.

## What the server does at each start

1. It reads `KEY_SETS` and each `KEY_SET_<NAME>`, and refuses the values of the table above.
2. If the control DB is missing, it restores it from the replica. It tries the replica key of each generation.
3. It opens the control DB, and uses the primary generation and the replica generation that the DB records.
4. It encrypts again, with the primary generation, each stored secret that a different generation encrypted. It logs
   `Stored secrets are all encrypted with the primary generation of keys` with `re-encrypted=<count>`. While the
   primary does not change, the count is 0.

## Next releases

| Step | What it does |
| --- | --- |
| Promote | A control admin page makes a generation the primary. New secrets, backups and sign-ins then use it. |
| Migrate | A paced job encrypts the stored secrets again, makes each backup again, and copies the control DB replica to the new replica key. |
| Verify and deprecate | The server shows that nothing needs an old generation. Then you remove its `KEY_SET_<NAME>`. |

`KEY_SETS` stays: the index job always uses it.

## Key uses

What the code does with each job.

| Use | File and function |
| --- | --- |
| Read and merge the generations | `utils/security/generations.go`: `ReadGenerations`, `UseKeySets`. `data/db/server_settings.go`: `LoadKeySets`. |
| EncryptFor, DecryptFor | `utils/security/encryption.go`: `EncryptFor`, `DecryptFor`, `Purpose`, `associatedData` |
| Backups and archives | `utils/security/encryption.go`: `EncryptingWriterFor`, `DecryptingReaderFor`. `utils/s3utils/s3.go`: `createTar`, `ExtractTar` |
| signJWT | `utils/security/jwt.go`: `signJWT`, `createJWTPrimitives`. `assume.go`, `report_link.go` |
| ReplicaKey, MACFor | `utils/security/encryption.go`: `ReplicaKey`, `ReplicaKeys`, `MACFor` |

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
