# xDrip4iOS

xDrip4iOS is an iOS CGM app. As a **master** it uploads readings, calibrations, treatments and the uploader's
battery, and syncs treatments in the two directions. As a **Nightscout follower** it downloads readings. The two
modes read the profile and the latest device statuses.

- Checked against [xdripswift](https://github.com/JohanDegraeve/xdripswift) at `ba37f26` (October 2026). It uses
  only API v1.
- Tests: `tests/api/nightscout/xdrip4ios/`.

## Set up

1. On Users & Devices, add a device for xDrip4iOS. Its units are mg/dL.
2. For a master, use a PWD phone. For follow only, use a read only device.
3. Open its credentials. They show these steps, with its URL and token to copy.
4. Set **URL** to the site's Nightscout host, for example `https://<site>.ns.<host>`.
5. Set **Token** to the device's Nightscout token.
6. Leave **API_SECRET** empty, or put the token in it.
7. Set **Units** to mg/dL.

## Differences and limits

| What | Result | Test |
| --- | --- | --- |
| A Caregiver device (`device_read_write`) as the master | It cannot upload, rewrite or delete readings (403), and the Test button gets 401. Use a PWD phone | `tests/api/nighttroop/settings/identities_caregiver.http` |
| An API_SECRET that is not the token | 401. Nighttroop has no API secret, and takes the SHA1 only of a device's token | `auth.http` |
| Follower service status (`GET /api/v1/status.json` without credentials) | **Will not fix:** 401, as from a Nightscout with `AUTH_DEFAULT_ROLES=denied`. The app shows a fetch error. A 200 would let LoopFollow connect without a token | `auth.http` |
| The Test button (`GET /api/v1/experiments/test`) | Nightscout needs an admin. Nighttroop needs an identity that can upload readings. A read only token gets 401 | `auth.http` |
| `cal` records | Accepted, but not stored. The `mbg` of a calibration is kept | `uploader.http` |
| A batch with up to 10 treatments that Nighttroop cannot store | Nighttroop stores and returns the rest ([rule](xdrip.md#entries)). The app uploads each bad one again at each sync | |
| A delete of readings with another filter, or no date filter | 400, so it never deletes more than asked. A delete is a soft delete, at most 1000 a request | `deletes.http` |
| History import | A search gives at most 1000 treatments or device statuses, and 2880 readings, by design | No test |
| Carbs | They come back as a `Carb Correction`. The app reads carbs from `carbs`, with each event type | `treatments.http` |

## Authentication

- Each request has `?token=<token>` when a token is set.
- With an API_SECRET, the app also sends `api-secret` with its lowercase hex SHA1. Nighttroop reads the query token
  first, so a wrong secret does not interfere.
- The Test button sends no query. It sends `api-secret: <SHA1 of the secret>`, or with no secret,
  `api-secret: <token>` as it is. Nighttroop accepts a token in `api-secret`.
- A URL with user info (`https://secret@host`) sets the API_SECRET. The app removes a `/` at the end of the URL and
  any `/api/v1`.

## Formats

- The app sends `sgv` in whole mg/dL with no `units`, and the follower reads `sgv` as mg/dL. The Nightscout API
  always gives mg/dL.
- For a device added for xDrip4iOS, the Nightscout API writes mg/dL as `mg/dl`, so a BG check comes back as the
  `120` `mg/dl` it sent (`tests/api/nighttroop/settings/units_labels.http`).
- For another device, its first upload in `mg/dl` sets its label to `mg/dl`. With `mg/dL`, the app reads 110 as
  1982, and sends the BG check again each 15 s (`tests/api/nighttroop/settings/units_label_learned.http`).
- Success is any 2xx, unless a row says otherwise.
- **Caution:** In the profile and device status, one missing required field or one value of the wrong type fails
  the full decode.

## What xDrip4iOS sends

| Data | When | Request | Nighttroop |
| --- | --- | --- | --- |
| Readings | Master, after each new reading | `POST /api/v1/entries`: at most 300, oldest first, at most 7 days back. Each has `_id` (24 random characters), `device`, `date`, `dateString`, `sysTime`, `type: "sgv"`, `sgv`, `direction`, `filtered`, `unfiltered`, `noise` | Ignores the duplicates of a batch sent again. The app also takes a 500 with `description.code` 66 as a success |
| Calibrations | Master, each new calibration | `POST /api/v1/entries`: a `cal` (`slope`, `intercept`, `scale`), then an `mbg` | Keeps the `mbg` |
| Uploader battery | Master, if the battery changed | `POST /api/v1/devicestatus` `{"uploader": {"name": "transmitter", "battery": 85}}`. For a Dexcom, `battery` is the phone's | Keeps it as `uploaderBattery` |
| Sensor start | Master, LibreLinkUp follower | `POST /api/v1/treatments` `{"_id": "..", "eventType": "Sensor Start", "created_at": "..", "enteredBy": "xDrip4iOS"}` | Keeps its `_id`, and ignores a second upload |
| Treatments | Master, or a follower that uploads, at most each 10 s | See [Treatment sync](#treatment-sync) | |
| Reading delete | The user deletes a reading | `DELETE /api/v1/entries.json?find[type]=sgv` with `find[date][$gte]` and `find[date][$lte]`. A rebuild sends up to 50 `find[date][$in][]` | Returns `deletedCount` |
| Reading rewrite | The user smooths or rebuilds readings | A post to `/api/v1/entries` without `_id`. The app relies on the Nightscout upsert on `sysTime` and `type` | Gives the stored reading of that date, type and device the new values (`rewrite.http`) |

### Treatment sync

The app takes the last 50 local treatments, then does these steps:

1. Upload new ones: `POST /api/v1/treatments`, an array. Each has `enteredBy` and `eventTime` (ISO with ms, no
   `created_at`). Nighttroop uses `eventTime` as the `created_at`.
2. Upload edits: `PUT /api/v1/treatments`, one treatment, with its `_id` in the body.
3. Download: `GET /api/v1/treatments?find[created_at][$gte]=<24 hours ago>`, no `count`. Nighttroop, as Nightscout,
   gives the newest 1000 (`xdrip/default_counts.http`). The app needs `_id` and `created_at`.
4. Find deletions: `GET /api/v1/treatments?find[_id]=<id>&count=1` for each uploaded treatment that step 3 did not
   return. Only a 2xx with `[]` hides it in the app.
5. Delete: `DELETE /api/v1/treatments/<id>`. If it shares its `_id` with others, a `PUT` without the deleted part.

- Event types: `Bolus` (`insulin`), `Carbs` (`carbs`), `Exercise` (`duration`), `BG Check` (`glucose`,
  `units: "mg/dl"`, `glucoseType: "Finger"`, or `"Finger: 6.7 mmol/L"` for an mmol/L user), `Temp Basal` (`rate`,
  `duration`), `Note` (`notes`), and site change, sensor start and pump battery change.
- The response of step 1 must be a JSON array. The app matches each document to an upload by `created_at` to the
  millisecond, type, value and notes, to learn its `_id`. It uploads a treatment that does not match again at the
  next sync.

## What xDrip4iOS reads

| Data | Request | Notes |
| --- | --- | --- |
| Readings (follower, each reading interval) | `GET /api/v1/entries/sgv.json?count=<n>&find[date][$gte]=<ms>&token=<token>`, `n` up to 1921 | Needs a 200 and an array. Reads only `sgv` and `date`, as numbers. Nighttroop gives up to 2880 |
| Profile (each sync) | `GET /api/v1/profile` | Nighttroop gives the newest 10 stores, as Nightscout does. Required: `_id`, `defaultProfile`, `startDate` (a string), `store`. In the default profile: `basal`, `carbratio`, `sens`, `target_low`, `target_high` as arrays of `{time, value, timeAsSeconds (integer)}`, `timezone`, `dia`, `units` |
| Device status (each sync) | `GET /api/v1/devicestatus`, no `count` | Nighttroop gives the newest 10 (`xdrip/default_counts.http`). Integers: `mills`, `uploaderBattery`, `utcOffset`, `uploader.battery`, `pump.battery.percent` and each `duration` |
| History import, one day at a time | `GET /api/v1/entries/sgv.json`, `/api/v1/treatments.json`, `/api/v1/devicestatus.json` with a `count` of 2000, 1000 and 1000, and `GET /api/v1/profile` | If a response is as long as the `count`, the app splits the day in half and asks again |

## What Nighttroop does

All the above works. Tests in `tests/api/nightscout/xdrip4ios/`: `auth.http`, `uploader.http`, `treatments.http`,
`follower.http`, `deletes.http`, `rewrite.http`. Also `tests/api/nighttroop/settings/identity_clients_units.http`
and `tests/socket/nightscout/db_writes.sio` (`find[_id]` of a deleted treatment is `[]`).
