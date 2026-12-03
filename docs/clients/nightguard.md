# Nightguard

## Overview

[Nightguard](https://github.com/nightscout/nightguard) is an iOS and watchOS Nightscout follower, with widgets,
complications, alarms and a few care actions.

- Nightguard polls API v3, with API v1 as the fallback. It does not use Socket.IO.
- Nightguard makes its alarms and snoozes on the phone, and sends nothing about them to Nightscout. Its background
  push service is its own, not Nightscout.
- Source: commit `608be1b` (2026-10-24). Files are under `nightguard/`. Functions with no file are in
  `external/NightscoutService.swift`, and numbers are its lines.
- Tests: `tests/api/nightscout/nightguard/`.

## Set up

1. Add a device for Nightguard. Its units follow the site's, as for Other.
   - For care actions, use the Caregiver role (`device_read_write`). It writes treatments only. If not, Read is
     sufficient.
2. In Nightguard, set the Nightscout URL to `https://<site>.ns.<host>`.
3. Set the token to the device's Nightscout token.
4. To show other units on one device, change that identity's units in its settings.

The "force v1" setting sends everything to v1.

## Authentication

```mermaid
flowchart TD
    A["GET /api/v3/version, no token"] -->|2xx| B[Use v3]
    A -->|404 or 405| C["Use v1: ?token= in the query"]
    A -->|other| D[Read fails]
    B --> E["Get JWT: /api/v2/authorization/request/token=..."]
    E --> F[Send request with Bearer JWT]
    F -->|401| G["Get new JWT, try one time"]
    F -->|"GET: 404, 405, timeout, no connection"| C
```

- Nightguard keeps the token apart from the URL (`UserDefaultsRepository.cleanBaseURL`, `normalizedToken`, which also
  removes a `token=` prefix).
- **Version check** (`NightscoutAPIClient.requestV3`, line 158; `determineV3Support`, line 256): Nightguard caches the
  result for each server for the life of the app.
- **v3** (`obtainJWT`, line 497): a JWT from `GET /api/v2/authorization/request/token=<token>`, sent as
  `Authorization: Bearer <jwt>`.
  - Nightguard reads `token` (a non-empty string) from the JWT response.
  - It decodes `exp` from the JWT's payload, and caches the JWT until a minute before then.
  - With no token, it calls v3 without one, and uses v1 on a 401.
- **v1** (`performLegacy`, line 447; `UserDefaultsRepository.getUrlWithPathAndQueryParameters`): the token is a
  `token` query parameter, after the others. There is no `api-secret` header.
- **Fallback:** only GET reads go from v3 to v1. Writes never do.
- **Headers:** `Accept: application/json` and no caching. `Content-Type: application/json` with a body.
- **Query:** parameters sorted by name and URL-encoded (`|` as `%7C`, `[` and `]` as `%5B` and `%5D`).

## Formats

- **Glucose is mg/dL.** Nightguard reads each `sgv` and `mbg` as mg/dL, and never reads an entry's `units`. The
  Nightscout API always gives mg/dL.
- Nightguard shows glucose in the status's `settings.units` (the identity's own): mmol/L on an mmol/L site.
- **Milliseconds:** Swift `Double`s written with `"\(value)"`, so always with a fraction. For example
  `1761234567890.0` or `1761234567890.123`. The report's are whole.
- **ISO times** are from `ISO8601DateFormatter`, for example `2026-11-02T09:15:00Z`.
- **Responses:** Nightguard takes a v3 response out of `result`. v3 and v1 responses must be a JSON array.

## What Nightguard sends

Care actions (`createTreatment`, 2045). They need a token.

- v3: `POST /api/v3/treatments` with the JWT.
- v1: `POST /api/v1/treatments?now=(Function)&token=…`. The `now` is a Swift function's description, not a time.
- Each 2xx is a success. Each other status shows as an error.
- Each body also has `date` and `mills` as **strings** of milliseconds (`Date.toUTCMillis`), `created_at` as an ISO
  time, and `app` and `enteredBy` as `"nightguard"`.

| Action | Body |
| --- | --- |
| `createTemporaryTarget` (1986) | `eventType: "Temporary Target"`, `duration`, `reason`, `targetBottom`, `targetTop` (whole mg/dL), `units: "mg/dl"` |
| `deleteTemporaryTarget` (1998) | `eventType: "Temporary Target"`, `duration: 0`, `reason: "Canceled"` |
| `createCarbsCorrection` (2016) | `eventType: "Carb Correction"`, `carbs`, `duration: 0` |
| Cannula, sensor and battery changes (`createChangeTreatment`, 2036) | `eventType` `Site Change`, `Sensor Change` or `Pump Battery Change`, `notes: ""`, `carbs: null`, `insulin: null`, at the time picked |

## What Nightguard reads

### Units

`GET /api/v1/status.json?token=…` (`readLegacyStatus`, 1083; `units(from:)`, 1104).

- Nightguard reads the units when the URL is set, and on the watch, unless the units are set by hand.
- It reads `settings.units` as a string: with "mg" in it, mg/dL; each other value, mmol/L; none, it fails.
- It reads no thresholds: alarms are set in the app.

### Glucose

| Function | v3 query (`GET /api/v3/entries`) | v1 query (`GET /api/v1/entries.json`) |
| --- | --- | --- |
| `readEntriesHead` (874), the 48 h stream | `date$gte=<ms>&fields=identifier,_id,date,dateString,mills,type,sgv,mbg,direction,units&limit=500&sort$desc=date&type$in=sgv\|mbg` | `count=500` |
| `readLatestEntriesHybrid` (947), current value | as above with `limit=<2…100>`, no `date$gte` | `count=<limit>`, sent at the same time as v3 |
| `readCurrentData` (1602) | `fields=identifier,_id,date,dateString,sgv,direction,units&limit=2&sort$desc=date` | `count=2` |
| `readChartData` (824) | `fields=date,sgv&limit=20&sort$desc=date` | `count=20` |
| `readChartDataWithinPeriodOfTime` (1150), a day, yesterday, today, statistics | `date$gte=<ms>&date$lt=<ms>&fields=date,dateString,mills,type,sgv,mbg,direction&sort$desc=date&type$in=sgv\|mbg`, then `skip=<n>` | `count=1440&find[date][$gte]=<ms>&find[date][$lt]=<ms>`, moving `$lt` back to the oldest it has |
| Report (`report/ReportDataProvider.swift`, `fetchPages`, 83) | `date$gte`, `date$lt` as whole ms, `limit=1000&sort$desc=date&type$in=sgv\|mbg`, `skip` | `count=1000&find[date][$gte]&find[date][$lt]` |

- **Paging stops** on an empty page, a page whose oldest date gets to the start, a page no older than the last, or
  32 pages.
- **Each entry** (`parseEntryRecords`, 1024; `entryTimestampMillis`, 1368):
  - Time: from `date`, then `dateString`, then `mills`. A number of milliseconds (seconds if under 1e11),
    `{"$date"…}`, or an ISO string.
  - `sgv` and `mbg`: numbers or strings of numbers, in mg/dL. An entry with an `sgv` is a CGM reading. One with only
    an `mbg` is a meter reading.
  - `direction` (`DoubleUp` … `DoubleDown`), `type`, `identifier` and `_id`: strings.
- **Current value:** the newest `sgv`. The delta is its difference from the one before.

### IOB, COB, uploader battery and delta

`GET /api/v2/properties?token=…` (`loadPropertiesEnrichment`, 1707), after each current value. No `Accept` header,
10 s timeout. All fields are optional, and
Nightguard ignores each error.

| Field | Value |
| --- | --- |
| `upbat.display` | a string, such as `"88%"`, from the newest device status with a battery in the last 30 minutes |
| `iob.display` | anything, shown with a `U` after it |
| `cob.display` | a number or a string of one, shown as whole grams |
| `delta.mgdl` | a number or a string of one |
| `delta.display` | a string, such as `"+6"` |

The properties also have `pump`, `openaps` and `loop`, in Nightscout's shapes, for watch faces. Nightguard does not
read them.

### Pump

`GET /api/v1/devicestatus.json?count=5&token=…` (`readDeviceStatus`, 2084; `deviceStatusData`, 2110), always v1. From
the first status with a `pump`:

- `pump.reservoir`: a number of units.
- `pump.extended` (AAPS): `ActiveProfile` (a string); `BaseBasalRate` and `TempBasalAbsoluteRate` (numbers, `Double`
  only) for the temp basal percent; `TempBasalRemaining` (whole minutes). Without it, only the reservoir shows.

### Treatments

| Data (function) | v3 query (`GET /api/v3/treatments`) | v1 query |
| --- | --- | --- |
| Age of `Site Change` (5 days back), `Sensor Change` (14) and `Pump Battery Change` (40) (`readLastTreatementEventTimestamp`, 1885) | `created_at$gte=<ISO>&eventType$eq=<type>&fields=created_at,date&limit=1&sort$desc=created_at` | `GET /api/v1/treatments?count=1&find[created_at][$gte]=<ISO>&find[eventType]=<type>` |
| Temp target, 1 day back (`readLastTemporaryTarget`, 1938) | `created_at$gte=<ISO>&eventType$eq=Temporary%20Target&limit=1&sort$desc=created_at` | `GET /api/v1/treatments?count=1&find[created_at][$gte]=<ISO>&find[eventType]=Temporary%20Target` |
| Today's carbs and boluses (`readLatestTreatements`, 2133) | `created_at$gte=<start of day>&eventType$in=Carb Correction\|Meal Bolus\|Correction Bolus\|Bolus Wizard&limit=500&sort$desc=created_at` | `GET /api/v1/treatments.json?count=500&find[created_at][$gte]=<start of day>` |

- **Ages:** Nightguard reads `created_at` as a string (`yyyy-MM-dd'T'HH:mm:ssZ`, or with `.SSS`), else `date`. It
  ignores one older than asked for. With none, the age is from now.
- **Temp target:** `TemporaryTarget.parse` (`external/model/TemporaryTarget.swift`) reads `targetTop` and
  `targetBottom` (numbers; mmol/L if `units` has "mol" in it, else mg/dL; 100 if missing), `duration` (minutes) and
  `created_at` (a string). The target is active until `created_at` plus `duration`.
- **Carbs and boluses:** Nightguard filters by `eventType` and `created_at` again, and reads `carbs` and `insulin`.

### Report

`report/ReportDataProvider.swift`. For entries, see [Glucose](#glucose).

- **Treatments** (`fetchPages`, 83):
  - v3 `created_at$gte=<ISO>&created_at$lt=<ISO>&limit=1000&sort$desc=created_at`, then `skip`.
  - v1 `/api/v1/treatments.json?count=1000&find[created_at][$gte]&find[created_at][$lt]`.
  - `decodeTreatments` (208) reads `created_at`, `eventType`, `carbs`, `insulin`, `duration`, `absolute` or `rate`,
    `percent`, `profile`, `targetBottom`, `targetTop`, `units`, `isSMB`, `type`, and `_id` or `identifier`.
- **Profiles** (`loadProfiles`, 148): `GET /api/v1/profile.json?count=1000`, then `find[startDate][$lt]=<ISO>`.
  - `decodeProfiles` (229) reads `startDate`, `store`, `defaultProfile`, `timezone` and `units`.
  - In each profile: `dia`, `carbs_hr`, `units`, `timezone`, and `basal`, `carbratio`, `sens`, `target_low` and
    `target_high` as lists of a `value` with a `time` (`HH:MM`) or `timeAsSeconds`.

## Limits

- The v3 version check must be public. A 401 there fails each read, with no fallback.
- Nightguard sends `eventType$eq`, not `eventType`.
- v3 and v1 run in parallel for the current value. The newer answer wins.
- A device added for Nightguard before it followed the site's units keeps mg/dL until its units are changed.

## Status on Nighttroop

| Interaction | Nighttroop |
| --- | --- |
| JWT from `/api/v2/authorization/request/token=…`, and Bearer on v3 | Works |
| v1 with `?token=` | Works |
| `GET /api/v3/version` without a token | Works |
| `status.json` `settings.units` | Works |
| v3 and v1 entries, with their `fields`, `type$in`, `limit`, `skip`, `count` and sort | Works |
| Date filters with a fraction (`date$gte=…0.25`, `find[date][$lt]=…0.0`) | Works |
| A meter reading's entry | Works: it has no `sgv`, so Nightguard does not read it as a CGM reading |
| v2 properties `upbat`, `iob`, `cob`, `delta` | Works |
| Device status `pump.reservoir` and `pump.extended` (profile, temp basal) | Works |
| Temp target, site, sensor and battery change reads, with `eventType$eq` | Works: only that type comes back |
| `created_at` filters and sort on treatments | Works: the time of the treatment, not the upload time |
| Today's carbs and boluses | Works |
| Report treatments and profiles | Works |
| Care writes through v3 and v1, with string `date` and `mills` | Works. `enteredBy` comes back as the identity, not "nightguard" |
| Units of a device added for Nightguard | Works: the device follows the site's units (matrix round 2 finding R2-12) |
| Socket.IO | Not used |
