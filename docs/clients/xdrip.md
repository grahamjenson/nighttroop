# xDrip+ (Android)

## Overview

[xDrip+](https://github.com/NightscoutFoundation/xDrip) is an Android CGM app. It has two Nightscout modes.

| Mode | What it does | Source |
| --- | --- | --- |
| **Nightscout Sync (REST-API)** | Uploads readings, treatments and device status. Downloads treatments | `utilitymodels/NightscoutUploader.java`, from `utilitymodels/UploaderTask.java` and `UploaderQueue.java` |
| **Nightscout Follower** | A data source. Reads the readings, treatments and device status of a site | `cgm/nsfollow/NightscoutFollow.java` |

- xDrip+ uses only API v1: no Socket.IO or API v3.
- Not supported: the "MongoDB" upload. It writes to a database directly, and Nighttroop has no equivalent.
- Source: commit `c42cf55c`. Paths are under `app/src/main/java/com/eveningoutpost/dexdrip/`.
- Tests: `tests/api/nightscout/xdrip/`.

## Set up

1. Add a device for xDrip+. Its units are mg/dL.
   - Uploader: use the PWD Phone role. A Caregiver device (`device_read_write`) cannot upload readings (403).
   - Follower: Read is sufficient.
2. Copy the device's Nightscout token (URL safe).
3. Uploader: set the base URL to `https://<token>@<subdomain>.ns.<host>/api/v1/`. Put a space between URLs.
4. Follower: set the URL to `https://<token>@<site>`. xDrip+ adds a missing `/api/v1/`
   (`cgm/nsfollow/utils/NightscoutUrl.java` `getURI`).
5. On a follower, turn Nightscout upload off. See [Limits](#limits).

## Authentication

xDrip+ sends:

- The URL with the user info removed (`baseURI.replaceFirst("//[^@]+@", "//")`, `NightscoutUploader.java:499`).
- The SHA1 of the user info, lowercase hex, in `api-secret`: uploader `Hashing.sha1()` (`:508`; `:407` for
  downloads), follower `getHashedSecret`.
- Follower only: `User-Agent: xDrip+ <version>` (`NightscoutFollow.java:48-62`).
- No `token` query and no `Authorization` header. Nighttroop sees the token only as its SHA1.

Nighttroop:

- Keeps the SHA256 of each token's SHA1 (`site_identities.nightscout_token_digest`), and finds a 40 character
  `api-secret` by it.
- Gives a new token and digest on a password reset.
- Returns 401 in JSON for a wrong secret. A read only token reads, and gets a 403 on a write.

## What xDrip+ sends

Nightscout Sync. `UploaderTask` collects queued readings, meter readings, calibrations and treatments (at most 300 of
each) and calls `NightscoutUploader.uploadRest`. It sends the requests below, in this order, to each base URL, with
`api-secret`.

### Status check

`GET status.json` (`doStatusUpdate`, `:216`), at first use, then daily (an hour after an error):

- xDrip+ reads only `version` (`getNightscoutVersion`, `:206`), and keeps the body. `0.6`, `0.7` or `0.8` stops
  treatment downloads.
- Nighttroop sends `version` `15.0.9`, which is permitted.
- xDrip+ uses gzip on `X-Powered-By` with `Express` or `ASP.NET`, or `Accept-Encoding` with `gzip`
  (`checkGzipSupport`, `:1069`). Nighttroop sends neither, so bodies are not gzipped.

### Entries

`POST entries` (`doRESTUploadTo`, `:557`): one JSON array of all queued records, readings first,
`Content-Type: application/json`:

| Type | Fields (`populateV1API...`) |
| --- | --- |
| `sgv` (`:662`) | `device`, `date` (ms), `dateString`, `sysTime`, `sgv` (whole mg/dL), `delta` (mg/dL per 5 min, 3 decimals), `direction`, `type`, `filtered` and `unfiltered` (raw x 1000), `rssi` (100), `noise` (1 to 4) |
| `mbg` (`:710`, `:727`) | `device`, `type`, `date`, `dateString`, `mbg` (mg/dL, can have decimals), `sysTime` |
| `cal` (`:745`) | `device`, `type`, `date`, `dateString`, `slope`, `intercept`, `scale`, `sysTime`. Not sent when the slope is 0 |

- `device`: `xDrip-<collection method>` (for example `xDrip-DexcomG5`), plus the source with
  `nightscout_device_append_source_info`.
- `dateString`, `sysTime`: `yyyy-MM-dd'T'HH:mm:ss.SSSZ` in the phone's zone (for example
  `2026-11-02T23:00:00.000+1300`).
- `direction`: `DoubleUp` ... `DoubleDown`, `NONE`, `NOT COMPUTABLE` or `NotComputable`.
- `delta`: kept and given back as sent. A `delta` out of -1000 to 1000 is left out, and the reading kept.
- A calibration is also sent as an `mbg`, unless a blood test is within a minute of it.

**Response:** xDrip+ reads only the status code. On a non-2xx it marks nothing as done. It sends the full batch,
larger each time, again with the next reading, until its queue entries are a week old. Until then, it sends no
device status and no treatments.

Nighttroop leaves these out of a batch and stores the rest. The site's client errors show a batch with an entry left
out, with the counts and the reasons.

| Entry | Nighttroop |
| --- | --- |
| A `cal` | Left out |
| A reading dated more than 15 minutes after now (X10) | Left out |
| A reading of 0 or less, or over 1000 mg/dL | Left out |
| A `sgv` of 1 to 12 (a CGM error code) | Left out. Trio reads one as a severe low |
| An unknown type | Left out, up to 10 a batch |
| Only readings of 0 (a failing sensor) | `200 []`, nothing stored |
| A batch with nothing else stored | Refused |

- Each v1 batch, such as activity, uses this rule.
- Treatments (`PUT`, one at a time) and device statuses (one object) are not batches. One with a problem is refused.

### Device status

`POST devicestatus` (`postDeviceStatus`, `:1119`), after a good entries upload. One object (not an array) for each
battery (`utilitymodels/NightscoutBatteryDevice.java`): the phone (always), a bridge (`bridge_battery`), a Wi-Fi uploader,
the Dexcom transmitter (`send_ob1dex_tx_battery_to_nightscout`).

```json
{"device": "Test Phone", "uploader": {"battery": 87, "type": "PHONE"}}
{"device": "G6 Transmitter", "uploader": {"days": 50, "daysEstimate": "50 / 100", "status": "OK", "voltagea": 285,
 "voltageb": 275, "temperature": 30, "battery": "50 days (voltage: 285/275)", "lastQueried": 1793613019000,
 "type": "DEXCOM_TRANSMITTER"}}
```

- The transmitter's `battery` is text. xDrip+ logs a failure and ignores it.
- Watch faces and followers read the newest numeric `battery` of the last 30 minutes, from any device:
  `/api/v2/properties` (`upbat`) and `/pebble` (`battery`).

### Treatments

With `send_treatments_to_nightscout`, each insert and update is a `PUT treatments` of one object (`postTreatments`,
`:795`; `populateV1APITreatmentEntry`, `:773`, then `:884`):

```json
{"timestamp": 1793612539000, "eventType": "<none>", "enteredBy": "xdrip", "notes": "pizza",
 "uuid": "8c5f0c3a-1b2d-4e6f-9a7b-0c1d2e3f4a5b", "carbs": 45.0, "insulin": 4.5,
 "insulinInjections": "[{\"units\":4.5,\"insulin\":\"Novorapid\"}]", "created_at": "2026-11-02T09:42:19Z",
 "sysTime": "2026-11-02T22:42:19.000+1300", "_id": "8c5f0c3a1b2d4e6f9a7b0c1d"}
```

- `eventType`: `<none>` for bolus, carbs and note (`models/Treatments.java:228`); `Sensor Start` / `Sensor Stop`
  (`:399`, `:424`).
- `_id`: `uuid_to_id(uuid)` (`:245`), the uuid without dashes, cut to 24.
- `timestamp`: ms. `created_at`: whole seconds. Nighttroop keeps the time from `timestamp`, to the ms.
- `insulinInjections`: a JSON string, only for multiple injections.
- `notes`: left out when empty. `carbs`, `insulin`: always there, 0 when none.
- `enteredBy`: `xdrip` or `xdrip pos:<n>`. xDrip+ does not send back treatments from Nightscout (`enteredBy` ends
  `via Nightscout`).
- **Errors:** xDrip+ sends one at a time, and the first non-2xx stops the rest. A 404 shows "Please ensure careportal
  plugin is enabled". The upload still counts as a success, so xDrip+ marks all queued treatments as done.

Delete:

1. xDrip+ sends `GET treatments.json?find[uuid]=<uuid>`.
2. It takes the `_id` of the first result. If there is no result, it stops and does not try again.
3. It sends `DELETE treatments/<_id>`.

### Activity

`POST activity` (`postHeartRate`, `postStepsCount`, `postMotionTracking`, `:923`), only in engineering mode with
`use_pebble_health`. Arrays of up to 500 of
`{"type": "hr-bpm", "timeStamp", "created_at", "bpm", "accuracy"}`, `{"type": "steps-total", ..., "steps"}` and
`{"type": "motion-class", ..., "class"}`.

Nighttroop keeps `type` as the activity type, `bpm` as the heart rate (0 to 300), `class` as the motion's name. It
drops `accuracy`.

## What xDrip+ reads

### Treatment download

- When: with `cloud_storage_api_download_enable`, after each upload, at most one time a minute
  (`doRESTtreatmentDownload`, `:354`).
- Request: `GET treatments`, no query, header `BROKEN-If-Modified-Since` (the name makes the server ignore it).
- 304: skipped. 200: xDrip+ keeps `Last-Modified`, and skips the body if `Etag` is the same.
- `NightscoutTreatments.processTreatmentResponse` reads: `_id` (required), `uuid`, `eventType`, `enteredBy` (starts
  with `xdrip`: its own), `created_at` (ISO 8601, required), `carbs`, `insulin`, `insulinInjections`, `notes`; for a
  finger stick `glucoseType` `Finger`, `glucose`, `units` (`mmol` or mg/dL).
- xDrip+ does not add a treatment again when it matches a known one by uuid, `_id`, or time within a minute with the
  same amounts.
- Nighttroop, as Nightscout, gives the newest 100 treatments (`xdrip/default_counts.http`).

### Nightscout Follower

`NightscoutFollow.work`, about each reading interval. All `GET`, absolute paths, with `api-secret` and `User-Agent`.
Gson parses: whole numbers accept decimals and text; `{}` is an empty list.

| Call | When | Reads |
| --- | --- | --- |
| `/api/v1/entries.json?count=10&rr=<now ms>` | No reading yet | Entries (below) |
| `/api/v1/entries.json?count=2880&find[date][$gt]=<ms>&rr=<now ms>` | Since the latest reading, at most a day back | Entries |
| `/api/v1/treatments` | `nsfollow_download_treatments`, at most one time a minute | As the [treatment download](#treatment-download) |
| `/api/v1/devicestatus.json?count=1` | Each 5 minutes | `uploaderBattery`, else `uploader.battery`; `isCharging`; `pump.battery.percent`; `pump.reservoir` |

- **Entries:** the follower uses `date` (ms, else `sysTime` or `dateString`), `sgv` (mg/dL, whole number),
  `filtered`, `unfiltered`, `noise`. It reads but does not use `_id`, `delta`, `direction`, `device`, `rssi`, `type`.
- Each entry is a reading, for each `type`, unless another is within 10 seconds
  (`cgm/nsfollow/EntryProcessor.java`). Thus a finger stick (`mbg`, no `sgv`) is a reading of 0.
- `rr` stops caches.
- A 4xx on device status turns it off for 6 hours.

## Limits

- **Units:** xDrip+ sends mg/dL without `units`. Nighttroop takes an entry without `units` as mg/dL, as Nightscout
  does, for each value: 39 (a sensor's LOW) and lower stay low (`low_sgv.http`).
- **Units, follower:** the follower reads `sgv` as mg/dL. The Nightscout API always gives mg/dL.
- **Times:** `dateString` has an offset without a colon (`+1300`). It wins over `date` when there is no `utcOffset`.
  The two are the same time.
- **AAPS:** does not get an xDrip+ blood test (`mbg`), and reads only the insulin of a Meal Bolus with carbs, as on
  Nightscout. See [AAPS](aaps.md#status-on-nighttroop).
- **Returned treatments:** no `insulinInjections`. For `<none>`, the eventType of its amounts: `Meal Bolus` (insulin
  and carbs), `Carb Correction`, `Correction Bolus`, or `Note` (no amounts). xDrip+ finds its own by `uuid`.
- **Gaps:** a reading search gives at most 2880, newest first, so the follower gets all of them after a gap.
- **`rr`:** an unknown query parameter, logged and ignored. It is not a filter. An unknown `find[...]` is a filter
  that gives nothing.
- **Follower with Nightscout upload on:** it uploads each reading it downloads (whole `sgv`, `Flat`, device
  `xDrip-NSFollower Nightscout Follow`).
  - Same as Nightscout: the copy overwrites the looper's reading, its device too. Nightscout sets the fields sent
    over the entry with the same date and type. Test: `xdrip/follower_echo.http`.
  - With a Caregiver token, its readings are refused (403). xDrip+ then sends the batch again, and sends no device
    status or treatments.
- **Old API:** not supported. It is a URL without `/v1/` and without a secret, so no `api-secret`
  (`doLegacyRESTUploadTo`, `:544`). Writes need a token.

## Status on Nighttroop

| Interaction | Nighttroop |
| --- | --- |
| **Authentication** | |
| `api-secret` as the SHA1 of a device token | Works |
| **Entries** | |
| `GET status.json` | Works |
| Entries of `sgv` and `mbg` | Works. Duplicates are ignored |
| A batch with an entry that cannot be stored | The rest are stored. See [Entries](#entries) |
| A careportal `BG Check` sent back as an `mbg`, device `careportal via Nightscout` | Works: one entry, as on Nightscout. The BG Check's glucose is the treatment's (`reading_type` `treatment`), not an entry. The BG Check keeps it |
| **Device status** | |
| Phone and bridge battery in `uploader.battery` | Works |
| Dexcom transmitter (text `battery`) | The battery is left out, and the status kept. The site's client errors show it. Its other uploader fields (`days`, `daysEstimate`, `status`, `voltagea`, `voltageb`, `resistance`, `resistance_status`, `temperature`, `lastQueried`, `type`) come back as sent |
| `upbat` in `/api/v2/properties` and the `/pebble` battery | Works: from a status of any device, not only a loop's. Test: `xdrip/battery.http` |
| **Treatments** | |
| `Sensor Start`, and again to update | Works |
| `Sensor Stop` | Works: kept as a sensor change |
| eventType `<none>` (bolus, carbs, note) | Works: kept as a Note |
| `<none>` with insulin or carbs | Works: returned as `Meal Bolus`, `Carb Correction` or `Correction Bolus`. Test: `xdrip/none_amounts.http` |
| A careportal treatment with no id, in the same second as a `<none>` bolus | Works: kept apart, with its own `enteredBy` and notes |
| `notes` with HTML (for example `<b>bold</b>`) | Works: given back as sent, tags too |
| `find[uuid]=`, then `DELETE treatments/<_id>` | Works. Each other unknown `find[...]` gives nothing, so deletes nothing |
| Delete of a downloaded treatment (for example a careportal note, Undo last) | Works: records without an `_id` get an ObjectId-shaped one. xDrip+ deletes only a 24 character `_id` (a MongoDB ObjectId) |
| `enteredBy` and `uuid` | Works: given back as sent, so xDrip+ matches its own |
| Treatment download with `Last-Modified` and `Etag` | Works |
| **Activity** | |
| Steps, heart rate and motion | Works |
| **Follower** | |
| `entries.json?count=10` and `find[date][$gt]` | Works: always mg/dL |
| `treatments`, and `devicestatus.json?count=1` with `uploaderBattery` | Works |
| `mbg` entries | Same as Nightscout: they have no `sgv`, so the follower reads a finger stick as a reading of 0 |
