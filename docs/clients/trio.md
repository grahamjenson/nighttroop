# Trio

[Trio](https://github.com/nightscout/Trio) is an iOS closed loop app (oref). It uploads its data, and downloads
carbs and temp targets that others enter. It can also use Nightscout as its CGM.

- Checked against the `main` branch of Trio and of [iAPS](iaps.md), which is almost the same.
- Trio uses only API v1: no Socket.IO, API v2 or API v3.
- Tests: `tests/api/nightscout/trio/`. They send the token's SHA1 in `api-secret`, as Trio does.

## Set up

1. On the site, use Add Device and select Trio as the client. This makes a PWD Phone device in mg/dL.
2. In Trio, enter the site URL.
3. Enter the device's Nightscout token as the API secret.

## Differences and limits

| What | Result |
| --- | --- |
| A URL with a path or `?token=` | Trio keeps only the scheme, host and port. A server under a path does not work |
| No secret in Trio | Its connection check, `GET /api/v1/treatments.json`, gets a 401: Nighttroop needs a token |
| A batch with up to 10 records that Nighttroop cannot store | Nighttroop stores the rest and returns a 200 ([rule](xdrip.md#entries)). Trio marks the batch as uploaded and does not send the bad records again |
| `uploader.battery` -100 (iOS does not know the battery) | The device status is kept without it. The site's client errors show it |
| A device status over 1 day old | `openaps` has no `predBGs` in `suggested` and `enacted`. `pump` has only the clock, battery percent and reservoir when the JSON as sent is not kept |
| A delete with a filter Nighttroop does not take for a delete | 400, so it does not delete more than asked |
| Another app's copy of Trio's reading | The last copy's values and device overwrite the reading, as on Nightscout. The fields it does not send are kept |
| A profile uploaded in mg/dL, imported by an mmol/L user who then changes to mmol/L | Targets and ISF are about 64% too high in Trio (FP-1, Trio T3/B3). The profile comes back in the units it was uploaded in |

## Authentication

- Each request sends `api-secret: <SHA1 hex of the secret>`. There is no `token` parameter, `Authorization` header
  or JWT.
- Nighttroop takes a device's token in `api-secret`, or its SHA1. See [xDrip+](xdrip.md#authentication). It keeps
  no SHA1 digest for an admin or an identity with TOTP.

## Formats

- Trio reads `sgv`, `targetTop` and `targetBottom` as mg/dL. The Nightscout API always gives mg/dL.
- Trio uploads the profile in the user's units, labelled `mg/dl` or `mmol`. On import, it finds mmol/L from
  `units`, or from targets of 39 or less.
- Trio reads a date only from an ISO 8601 string with a time zone, with or without fractional seconds. A number, or
  a date without a zone, fails.
- Nighttroop writes `created_at`, `timestamp`, `dateString` and `startDate` as `2026-11-01T12:00:00.000Z`. Thus
  Trio's glucose delete finds a reading by the `dateString` it sent.
- **Caution:** One field of the wrong type, or one missing required field, fails the full list in Trio.

## What Trio sends

Trio uploads when data changes, in batches of 100, as a `POST`. It ignores the response body. It marks records as
uploaded only on a 2xx (the profile: only on a 200). If not, it tries again later.

| Upload | Body | Nighttroop |
| --- | --- | --- |
| Glucose, `/api/v1/entries.json` | `{ id (UUID), sgv, direction, date (ms), dateString, unfiltered, filtered, glucose, type: "sgv" }`, or `{ id, mbg, date, dateString, type: "mbg" }`. In mg/dL | Keeps `id` as the identifier |
| Pump history, `/api/v1/treatments.json` | `SMB`, `Bolus`, `External Insulin` (`insulin`); `Temp Basal` (`rate`, `absolute` in U/hr, `duration` in min); `Note` with `PumpSuspend` or `PumpResume`; `Insulin Change`; `Site Change`; `Announcement` for a pump alarm (`duration: 30`). Each has `created_at`, `enteredBy: "Trio"`, `id`. One batch has all kinds | Keeps `SMB` and `External Insulin` as insulin doses with their type |
| Carbs | `{ eventType: "Carb Correction", created_at, enteredBy, notes, carbs, fat, protein, foodType, id }` | `notes` and `foodType` come back as sent, also with a new line at the end |
| Sensor start, note, connection check | `Sensor Start`, `Note`. The check is `{ eventType: "Note", enteredBy: "Trio", notes: "Trio connected" }` | |
| Temp target | `{ eventType: "Temporary Target", created_at, duration, enteredBy, notes, targetTop, targetBottom }`, mg/dL, no `units`. An early end has the same `created_at` and the real `duration` | The second replaces the first, as the Nightscout v1 upsert on `created_at` and `eventType` does |
| Override | `{ eventType: "Exercise", created_at, duration, enteredBy, notes }`. `duration: 43200` (30 days) if no end. For a change or end, Trio deletes the first upload, then sends the real duration | Soft deletes the first. A run with the same `created_at`, while the first is kept, replaces it |
| Device status, `/api/v1/devicestatus.json` | `device: "Trio"`, `openaps` (`iob`, `suggested`, `enacted`, `version`, `recommendedBolus`, `dosingMode`), `pump` (`clock`, `battery`, `reservoir`, `status`, `bolusIncrement`), `uploader` (`battery`, `isCharging`). No `created_at` | Uses the arrival time, as Nightscout does. Gives all back as sent for 1 day |
| Profile, `/api/v1/profile.json` | `defaultProfile: "default"`, `startDate`, `mills`, `units`, `enteredBy`, `store.default`, and the push fields `bundleIdentifier`, `deviceToken`, `isAPNSProduction`, `overridePresets`, `teamID`, `expirationDate` | Registers the push fields as a `trio` push registration for the uploading identity (`/settings/push-registrations`). LoopFollow and Trio's remote control use them |

### Deletes

| Record | Request |
| --- | --- |
| Carbs, insulin | `DELETE /api/v1/treatments.json?find[id][$eq]=<Trio's id>` |
| Glucose | `DELETE /api/v1/entries.json?find[$or][0][id][$eq]=<id>&find[$or][1][dateString][$eq]=<ISO date>` |
| Override | `DELETE /api/v1/treatments.json?find[created_at][$eq]=<ISO date>&find[eventType][$eq]=Exercise` |

- Nighttroop soft deletes what the search finds, at most 1000 a request.
- Nighttroop runs each `find[$or]` alternative as its own search. Each needs a date or an id.
- iAPS deletes by other filters. See [iAPS deletes](iaps.md#deletes).

## What Trio reads

Each is a `GET` with `api-secret`. Trio needs a 2xx, but not for glucose: there a body it cannot decode is no
readings.

| Read | Request | Trio needs | Nighttroop |
| --- | --- | --- | --- |
| Carbs, each minute | `/api/v1/treatments.json?find[carbs][$exists]=true&find[$and][0][enteredBy][$ne]=Trio&…&find[created_at][$gt]=<ISO date>`. The `$ne` values are `Trio`, `AndroidAPS`, `openaps://AndroidAPS`, `iAPS`, `loop://iPhone` | `created_at`, `carbs` | Gives only treatments with `carbs`, and leaves out each `enteredBy` (kept as sent) that matches a `$ne`. Thus Trio does not add its own carbs again |
| Temp targets, with the carbs | `find[eventType]=Temporary+Target&find[duration][$exists]=true`, the same `enteredBy` filters and `find[created_at][$gt]` | `_id` (string), `created_at`, `duration`. Trio skips a `created_at` it has, or a `reason` of `Cancel` | Keeps the milliseconds of `created_at`. The `+` decodes to a space |
| Glucose, Nightscout as the CGM | `/api/v1/entries/sgv.json?count=1600&find[dateString][$gte]=<ISO date>`. iAPS also sends `count=500&sort$desc=dateString` | `dateString`. `sgv`, `mbg` and `noise` as integers. `direction` as a Nightscout name: each other string fails the full list | Gives `direction` as a Nightscout name from any case or arrow (`NOT COMPUTABLE` if unknown), `noise` as a whole number, and `trend` only as 0 to 9 (none for `TripleUp` or `TripleDown`) |
| Profile import, in onboarding | `/api/v1/profile.json?count=1` | `Content-Type: application/json`; `_id`, `defaultProfile`, `startDate` (string), `mills` (number), `enteredBy`, `created_at` (string), `store.default` with `dia`, `carbs_hr` (integer), `delay`, `timezone`, `units` and the five schedules of `{ time, value, timeAsSeconds }` | Gives `enteredBy` as the uploading identity |
| Announcements (iAPS only: remote commands such as `bolus: 1`) | `/api/v1/treatments.json?find[eventType]=Announcement&find[enteredBy]=remote&find[created_at][$gte]=<ISO date>` | `created_at`, `enteredBy`, `notes` | Gives only announcements `enteredBy` `remote`, not the pump alarms that iAPS uploads |

- iAPS sends `find[enteredBy][$ne]` five times, not `$and`, and encodes the values two times (`iAPS Watch` arrives
  as `iAPS%20Watch`). This works too.
- `find[created_at]` filters on when the record happened, as in Nightscout. `srvCreated` filters on when it was
  uploaded.

## What Nighttroop does

All uploads, fetches and deletes above work, in mg/dL, for an mmol/L site or identity too. Tests:
`trio/uploads.http`, `trio/fetches.http`, `trio/deletes.http`, `trio/iaps.http`, `trio/cgm_directions.http`,
`trio/cgm_error_codes.http`, `trio/cgm_reupload.http`, `trio/profile_mmol.http`, `trio/device_token.http`,
`trio/devicestatus_loop_time.http`.
