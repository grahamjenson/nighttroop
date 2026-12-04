# Juggluco

[Juggluco](https://github.com/j-kaltes/Juggluco) is an Android (and Wear OS) app that reads Libre, Dexcom and other
sensors directly. It uploads glucose readings and amounts entered in it (insulin, carbs, other numbers). It reads
nothing back.

- Checked against commit `d8233ce` (2026-10-29).
- Tests: `tests/api/nightscout/juggluco/`. The v1 tests send the token's SHA1 in `api-secret`, as Juggluco does.
- Not in this page: Juggluco as a local web server for watches and other apps.

## Set up

1. In Juggluco, open Settings, Nightscout upload.
2. Set **Nightscout URL** to the site's Nightscout host, for example `https://<site>.ns.<host>`.
3. Set **Secret** to the PWD phone's Nightscout token.
4. Tick **test V3**. This checkbox is only on phones. Wear OS always uses v1.
5. To upload amounts as treatments, turn on **Send amounts**.

## Differences and limits

| What | Result | Test |
| --- | --- | --- |
| A Caregiver device (`device_read_write`) | It cannot upload readings (403) | |
| v3 mode | The secret is in the URL path, as typed. v1 sends its SHA1 | `upload_v3.http` |
| The JWT | Juggluco sends it until its `exp`, also if it stops working before (for example after a password reset). If the JWT request fails, each request fails | |
| A status that is not 200 (v1), or not 200 or 201 (v3) | The upload stops there. Juggluco sends the same data again at the next wake | |
| A delete of a removed amount that does not get a 200 | No amounts go until it works | |
| A fall of 2 mg/dL per minute or faster | Always `DoubleDown`: Juggluco has no `SingleDown` | |
| A reading calibrated in Juggluco below 39 mg/dL | It stays low: `sgv` has no `units`, and Nighttroop takes it as mg/dL, as Nightscout does | |
| Readings and amounts older than 30 days | Juggluco never sends them | |
| An `api-secret` of 40 hex characters | It is the SHA1 of a device's token, not of an admin's or of one with TOTP | `upload_v1.http` |
| Long-acting insulin (`"notes":"Long-Acting"`) | A Correction Bolus with `isBasalInsulin` true. The summary and reports count it as basal. Only the notes are used: `insulinType` is the label the user typed | `long_acting.http` |
| v1 POST of more than 100 readings | Accepted, up to 5000 | None named |

## Authentication

- v1 (default): each request has `api-secret: <lowercase SHA1 hex of the secret>`.
- v3: `GET <url>/api/v2/authorization/request/<secret>`, with no auth header. Juggluco needs a 200 with `token`
  (a string) and `exp` (seconds). It then sends `Authorization: Bearer <token>` until the time is after `exp`.
- Juggluco adds paths to the URL exactly as typed. A URL with a `/` at the end gives `//api/...`, which Nighttroop
  reads as `/api/...` (`trailing_slash.http`).

## What Juggluco sends

Juggluco uploads glucose at each new reading. It uploads glucose, then amounts, when the network comes back and at
**Send now**. **Resend data** sends everything from the last 30 days again. Juggluco uses only the status code.

### Glucose

| | v1 | v3 |
| --- | --- | --- |
| Request | `POST <url>/api/v1/entries`: each sensor's new readings as one array of up to 5000 | `POST <url>/api/v3/entries`: one reading at a time |
| Sent | Only on a 200 | On a 200 or 201 |
| Ids | None | `identifier` (UUID-shaped hex) and `_id` (24 hex), the same when a reading is sent again |
| Nighttroop | 200. A v1 POST accepts up to 5000 | 201, then 200 when sent again. Keeps the `identifier` |

```json
{"type":"sgv","device":"3MH000TEST","dateString":"2026-11-01T23:00:00.000+13:00","date":1793527200000,"sgv":123,
 "delta":-1.500,"direction":"FortyFiveDown","noise":1,"filtered":123000,"unfiltered":123000,"rssi":100}
```

- `sgv`: integer mg/dL, with no `units`. `delta`: mg/dL per 5 minutes. v3 has no `dateString`, `noise`, `filtered`,
  `unfiltered` or `rssi`, and has `app: "Juggluco"` and `utcOffset: 0`.
- `direction` is `""` when there is no trend. Nighttroop leaves it out.
- In a half-hour zone west of UTC, `dateString` has two minus signs (`-03:-30`). Nighttroop reads it as `-03:30`.

### Amounts (treatments)

- Juggluco sends each amount alone, only for kinds the user mapped to a Nightscout category.
- For a new or changed amount, Juggluco first deletes by its id (it ignores the response), then sends. Thus a
  change, also of the time, is a delete and a new post with the same identifier.
- Each amount has `eventType` `<none>`. Insulin has `insulin`, `insulinType` (the label) and `notes` `Long-Acting` or
  `Rapid-Acting`. Carbs have `carbs`. Each other amount has `"notes":"<label> <value>"`.

| | v1 | v3 |
| --- | --- | --- |
| Delete | `DELETE <url>/api/v1/treatments/<_id>` | `DELETE <url>/api/v3/treatments/<identifier>` |
| Send | `PUT <url>/api/v1/treatments` with one object, not an array | `POST <url>/api/v3/treatments` |
| Sent | Only on a 200 | On a 200 or 201 |
| Body | `_id` (24 hex), `date`, `created_at`, `enteredBy: "Juggluco"`, and `null` for the `carbs` or `insulin` it does not have | `identifier` (UUID-shaped), `_id`, `date`, `utcOffset: 0`, `app: "Juggluco"`. No `created_at`, `enteredBy` or nulls |

Nighttroop on v3 (`upload_v3.http`):

- Keeps a `<none>` amount as a Note, with its insulin and carbs.
- Keeps insulin and carbs at the same time as two treatments. With an identifier, only the same identifier is a
  duplicate.
- Replaces a deleted document when a post has the same identifier.

## What Nighttroop does

All the above works. Tests: `upload_v1.http`, `upload_v3.http`, `long_acting.http`, `trailing_slash.http`.
