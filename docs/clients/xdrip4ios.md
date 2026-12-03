# xDrip4iOS

## Overview

xDrip4iOS is an iOS CGM app. It has two modes.

| Mode | What it does |
| --- | --- |
| **master** | Uploads readings, calibrations, treatments and the uploader's battery. Syncs treatments in the two directions |
| **Nightscout follower** | Downloads readings |

- The two modes read the profile and the latest device statuses, to show a loop's status.
- xDrip4iOS uses only API v1: no Socket.IO.
- Source: [xdripswift](https://github.com/JohanDegraeve/xdripswift) at `ba37f26` (October 2026). Paths are in that
  repository.
- Tests: `tests/api/nightscout/xdrip4ios/`.

## Set up

1. On Users & Devices, add a device for xDrip4iOS. Its units are mg/dL.
   - Master: a PWD phone. A Caregiver device (`device_read_write`) cannot upload readings.
   - Follow only: a read only device.
2. Open its credentials. They show these steps, with its URL and token to copy.
3. Set **URL** to the site's Nightscout host, for example `https://<site>.ns.<host>`.
4. Set **Token** to the device's Nightscout token.
5. Leave **API_SECRET** empty, or put the token in it.
6. Set **Units** to mg/dL.

- The app removes a `/` at the end of the URL and any `/api/v1`, and takes a port from it
  (`SettingsViewNightscoutSettingsViewModel`).
- Nighttroop has no API secret. The app sends only the SHA1 of the API_SECRET, which Nighttroop takes only as the
  SHA1 of a device's token. Each other value gets 401.
- The follower reads `sgv` as mg/dL, with all `units`. The Nightscout API always gives mg/dL.
- The Nightscout API writes mg/dL as `mg/dl` for each device but Loop, so xDrip4iOS reads its BG checks as mg/dL.

## Authentication

- **Query:** `?token=<token>` on each request when a token is set. `NightscoutSyncManager.nightscoutRequest` appends
  it unescaped. `uploadDataAndGetResponse` and `Endpoint.getEndpointForLatestNSEntries` use `URLQueryItem`.
- **Header:** with an API_SECRET, also `api-secret` (or `API-SECRET`) with its lowercase hex SHA1 (`String.sha1()`).
  Nighttroop reads the query token first, so a wrong secret does not interfere.
- **Test button** (`SettingsViewNightscoutSettingsViewModel.testNightscoutCredentials`): no query.
  - It sends `api-secret: <SHA1 of the secret>`, or with no secret, `api-secret: <token>` as it is.
  - Nighttroop accepts a token in `api-secret`, so a token alone passes.
- A URL with user info (`https://secret@host`) sets the API_SECRET.
- Not used: JWT, the `Authorization` header, `If-Modified-Since`.

## What syncs

- All requests send `Content-Type: application/json` and `Accept: application/json`, but not the follower readings
  download and the status check.
- Success is any 2xx, unless a section says otherwise.

| Data | Mode | When |
| --- | --- | --- |
| Connection test | — | Test button; a change of URL, secret or token |
| Service status | Follower | Each 60 s on its settings page |
| Readings upload | Master | After each new reading |
| Calibrations | Master | Each new calibration |
| Sensor start | Master, LibreLinkUp follower | — |
| Uploader battery | Master | After each reading upload, if the transmitter's or phone's battery changed |
| Treatments | Master, or a follower that uploads | At most each 10 s |
| Reading deletes and rewrites | Master | The user deletes, smooths or rebuilds readings |
| Readings download | Follower | Each reading interval |
| Profile | The two modes | Each sync, at most each 30 s |
| Device status | The two modes | Each sync |
| History | — | The user imports history |

## What xDrip4iOS sends

### Readings upload

`uploadBgReadingsToNightscout`: `POST /api/v1/entries`, an array of at most 300, oldest first, from the last uploaded
one (at most 7 days back). Each is `BgReading.dictionaryRepresentationForNightscoutUpload`:

```json
{"_id": "<24 random letters and digits>", "device": "<transmitter>", "date": 1793612476000,
 "dateString": "2026-11-02T09:41:16.000Z", "sysTime": "2026-11-02T09:41:16.000Z", "type": "sgv",
 "sgv": 118, "direction": "Flat", "filtered": 118000, "unfiltered": 118000, "noise": 1}
```

- `sgv`: whole mg/dL, no `units`.
- The app does not read the response body.
- A 500 with `description.code` 66 (Mongo's duplicate key) is also a success.
- After each other failure, the app sends the readings again. A batch sent two times must succeed: Nighttroop
  ignores the duplicates.

### Calibrations

`uploadCalibrationsToNightscout` (`Calibration+Nightscout.swift`): `POST /api/v1/entries`, a `cal` record for each
new calibration, then an `mbg` record for each:

```json
{"_id": "..", "device": "..", "date": 1793612476000, "dateString": "..", "sysTime": "..", "type": "cal",
 "slope": 1012.5, "intercept": -2034.1, "scale": 1}
{"_id": "..", "device": "..", "date": 1793612476000, "dateString": "..", "sysTime": "..", "type": "mbg", "mbg": 126}
```

Nighttroop keeps the `mbg` finger sticks. It accepts the `cal` records, but does not store them.

### Uploader battery

`uploadTransmitterBatteryInfoToNightscout`: `POST /api/v1/devicestatus` with
`{"uploader": {"name": "transmitter", "battery": 85}}`.

- For a Dexcom, `battery` is the phone's battery (0 to 100). The transmitter's has its own key, for example
  `"batteryVoltage": 301`.
- Nighttroop keeps `uploader.battery` as the device status's `uploaderBattery`.

### Sensor start

`uploadActiveSensorToNightscout` (and `uploadLibreLinkUpSensorStartToNightscout` for a LibreLinkUp follower):
`POST /api/v1/treatments` with
`{"_id": "..", "eventType": "Sensor Start", "created_at": "..", "enteredBy": "xDrip4iOS"}`.

- The app does not read the response.
- Nighttroop keeps its `_id`, and ignores a second upload as a duplicate.

### Treatment sync

`syncWithNightscout` takes the last 50 local treatments, then does these steps:

1. **Upload new ones** (`uploadTreatmentsToNightscout`): `POST /api/v1/treatments`, an array of
   `TreatmentEntry.dictionaryRepresentationForNightscoutUpload`.
2. **Upload edits** (`updateTreatmentToNightscout`): `PUT /api/v1/treatments`, one treatment, with its `_id` in the
   body.
3. **Download** (`getLatestTreatmentsNSResponses`): `GET /api/v1/treatments?find[created_at][$gte]=<24 hours ago>`,
   no `count`.
4. **Find deletions** (`reconcileRemoteTreatmentDeletions`): `GET /api/v1/treatments?find[_id]=<id>&count=1`, one at
   a time, for each uploaded treatment of the last 24 hours that step 3 did not return.
5. **Delete** (`deleteTreatmentAtNightscout`): `DELETE /api/v1/treatments/<id>`. If it shares its `_id` with others, a
   `PUT` without the deleted part.

Step 1. Each treatment has `enteredBy`, `eventTime` (ISO with ms, no `created_at`) and:

| Treatment | Fields |
| --- | --- |
| Insulin | `eventType: "Bolus"`, `insulin` (units) |
| Carbs | `eventType: "Carbs"`, `carbs` (g) |
| Exercise | `eventType: "Exercise"`, `duration` (minutes) |
| BG check | `eventType: "BG Check"`, `glucose` (mg/dL), `units: "mg/dl"`, `glucoseType: "Finger"`, or for an mmol/L user `"Finger: 6.7 mmol/L"` |
| Basal | `eventType: "Temp Basal"`, `rate`, `duration` |
| Note | `eventType: "Note"`, `notes` |
| Site change, sensor start, pump battery change | the `eventType` only |

- A downloaded treatment keeps its `eventType`.
- Treatments with the same `_id` before a `-` (for example a bolus with carbs from Nightscout) are sent as one.
- The response must be a JSON array. `TreatmentNSResponse.fromNightscout` makes one local treatment for each field a
  document has: `carbs`, `insulin`, `glucose` with `units`, `rate` with `duration`, the `duration` of an Exercise, or
  the event type.
- `matchesTreatmentEntry` matches each to an upload, to learn its `_id`. It compares `created_at` to the
  millisecond, type, value and notes. The app uploads a treatment that does not match again at the next sync.
- If a batch has up to 10 treatments that Nighttroop cannot store, Nighttroop stores and returns the rest. See
  [xDrip+](xdrip.md#entries). The app uploads each bad one again at the next sync.

Step 3:

- Nighttroop, as Nightscout, gives the newest 1000 (`xdrip/default_counts.http`).
- The app needs `_id` (string) and `created_at` (ISO, with or without fractional seconds).
- The app adds unknown treatments. It takes each change to a known one's value, time, `enteredBy` or `notes`.

Step 4: only a 2xx with `[]` hides the treatment in the app. Each other response keeps it.

### Reading deletes and rewrites

- **Delete a reading** (`deleteBgReadingFromNightscout`): `DELETE /api/v1/entries.json?find[type]=sgv` with
  `find[date][$gte]` and `find[date][$lte]`. The app reads `n`, `deletedCount` or `result.n`.
- **Smooth or rebuild readings** (`replaceBgReadingsInNightscout`):
  1. The app deletes the readings a rebuild hides, with up to 50 `find[date][$in][]` in each request.
  2. The app posts the new values to `/api/v1/entries` as uploaded, but without `_id`. It relies on the Nightscout
     upsert on `sysTime` and `type` to replace the stored ones.

Nighttroop:

- Gives the stored reading of that date, type and device the new values. A reading sent again with the same values
  stays as it is.
- Soft deletes the readings a delete finds, at most 1000 a request, and returns `deletedCount`.
- Accepts only these filters (and `token`). Each other filter, or no date filter, gets 400. Thus a filter it does not
  understand never deletes more than was asked.

## What xDrip4iOS reads

### Connection checks

- **Test** (`testNightscoutCredentials`): `GET /api/v1/experiments/test`. The app reads the status only.
  - 2xx: verified.
  - 401: "API_SECRET is not valid" or "Token is not valid".
  - 400: shows the body.
  - Nightscout needs an admin. Nighttroop needs an identity that can upload readings: a PWD phone passes. A
    Caregiver or read only token gets 401.
- **Service status** (`FollowerServiceStatusMonitor`): `GET /api/v1/status.json`, no credentials. The app reads
  `status` (`ok` is operational).

### Readings download

`NightscoutFollowManager.performDownload` (`Endpoint+Nightscout.swift`):
`GET /api/v1/entries/sgv.json?count=<n>&find[date][$gte]=<ms>&token=<token>`.

- Header: only `api-secret`, when a secret is set.
- `find[date][$gte]`: the newest stored reading's time, or one day ago.
- `n`: that time span at one reading each 45 s, plus 1. Thus up to 1921.
- The app needs a 200 and a JSON array.
- The app reads only `sgv` (a number, mg/dL) and `date` (a number, ms) of each (`FollowerBgReading.init(json:)`).
- Nighttroop returns at most 2880 readings, so all that the app asks for.

### Profile

`updateProfile`: `GET /api/v1/profile`, decoded with `JSONDecoder` as `[NightscoutProfileResponse]`
(`NightscoutProfileModels.swift`). The app uses the first, if its `startDate` is newer.

- Nighttroop, as Nightscout, gives the newest 10 stores, newest first.
- Required: `_id`, `defaultProfile`, `startDate` (a string) and `store`.
- Required in the default profile (or else the first):
  - `basal`, `carbratio`, `sens`, `target_low`, `target_high`: arrays of
    `{time: string, value: number, timeAsSeconds: integer}`
  - `timezone` (string), `dia` (number)
  - `units` (string, mg/dL when it lowercases to `mg/dl`)
- If one is missing, the full decode fails.

### Device status

`updateDeviceStatus`: `GET /api/v1/devicestatus`, no `count`. Decoded as `[NightscoutDeviceStatusResponse]`
(`NightscoutDeviceStatusModels.swift`).

- Nighttroop, as Nightscout, gives the newest 10, newest first (`xdrip/default_counts.http`).
- Each field is optional. A value of the wrong type fails the full decode.
- Integers: `mills`, `uploaderBattery`, `utcOffset`, `uploader.battery`, `pump.battery.percent` and each `duration`.
- The app reads: `created_at`, `device`, `isCharging`, `uploader`, `uploaderBattery`, `pump` (reservoir, battery,
  status, suspended), and the `openaps` or `loop` IOB, COB, predictions and enacted temp basal.

### History import

`NightscoutImportService`, one day at a time:

- `GET /api/v1/entries/sgv.json`, `/api/v1/treatments.json` and `/api/v1/devicestatus.json`, with `find[date]` or
  `find[created_at]` `$gte` and `$lt`, and a `count` of 2000, 1000 and 1000.
- `GET /api/v1/profile`.
- If a response is as long as the `count`, the app splits the day in half and asks again. Its decoding is lenient.

## Limits

- `enteredBy` comes back as sent, `xDrip4iOS`, as in Nightscout.
- Carbs come back as a `Carb Correction`. The app reads carbs from `carbs`, with each event type.
- A Caregiver device (`device_read_write`) cannot be the master. It writes only treatments, so it cannot upload,
  rewrite or delete readings (403), and the Test button gets 401. Use a PWD phone
  (`tests/api/nighttroop/settings/identities_caregiver.http`).
- **Will not fix:** `GET /api/v1/status.json` without credentials gets 401, as from a Nightscout with
  `AUTH_DEFAULT_ROLES=denied`. The follower service status shows a fetch error. A 200 would let LoopFollow connect
  without a token (`auth.http`).

## Status on Nighttroop

Tests are in `tests/api/nightscout/xdrip4ios/`, unless a path is given.

| Interaction | Nighttroop | Test |
| --- | --- | --- |
| Token in the query, or in `api-secret` for the Test button | Works | `auth.http` |
| The API_SECRET's SHA1 in `api-secret` | Works when the API_SECRET is the token. Each other secret gets 401 | `auth.http`, `tests/api/nightscout/xdrip/` |
| `GET /api/v1/experiments/test` | Works | `auth.http` |
| Readings upload, and the same batch again | Works | `uploader.http` |
| Calibrations, `cal` and `mbg` | Works: a `cal` does not fail the batch | `uploader.http` |
| Uploader battery in `uploader.battery` | Works | `uploader.http` |
| Sensor start and a second upload; `PUT` update; download of the last 24 hours; delete | Works | `treatments.http` |
| Treatments with `eventTime` | Works: `created_at` is the `eventTime` | `treatments.http` |
| `Carbs`, and a BG check from an mmol/L user (`Finger: 6.7 mmol/L`) | Works | `treatments.http` |
| `find[_id]` of a deleted treatment | Works: `[]` | `treatments.http`, `tests/socket/nightscout/db_writes.sio` |
| A BG check matched and downloaded with the same value | Works: for a device added for xDrip4iOS, the Nightscout API writes mg/dL as `mg/dl`. It comes back as the `120` `mg/dl` it sent | `tests/api/nighttroop/settings/units_labels.http` |
| A BG check from a device not added for xDrip4iOS | Works: the device's first upload in `mg/dl` sets its label to `mg/dl`. With `mg/dL`, the app reads 110 as 1982, does not match it, and sends it again each 15 s | `tests/api/nighttroop/settings/units_label_learned.http` |
| Follower readings with `count` and `find[date][$gte]` | Works: always mg/dL | `follower.http`, `tests/api/nighttroop/settings/identity_clients_units.http` |
| Profile and device status | Works | `follower.http` |
| Delete readings by a query | Works: soft deleted, at most 1000 a request | `deletes.http` |
| Rewrite readings by a new post | Works: the stored reading takes the new values | `rewrite.http` |
| History import | Works. A search gives at most 1000 treatments or device statuses, and 2880 readings, by design | No test |
