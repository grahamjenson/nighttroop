# Nightguard

[Nightguard](https://github.com/nightscout/nightguard) is an iOS and watchOS Nightscout follower, with widgets,
alarms and a few care actions. It polls API v3, with API v1 as the fallback.

- Checked against commit `608be1b` (2026-10-24).
- Tests: `tests/api/nightscout/nightguard/`.
- Nightguard makes its alarms on the phone. It sends nothing about them to the server, and does not use Socket.IO.

## Set up

1. Add a device for Nightguard. Its units follow the site's, as for Other.
2. For care actions, use the Caregiver role (`device_read_write`). If not, Read is sufficient.
3. In Nightguard, set the Nightscout URL to `https://<site>.ns.<host>`.
4. Set the token to the device's Nightscout token.
5. To show other units on one device, change that identity's units in its settings.

## Differences and limits

| What | Result |
| --- | --- |
| `enteredBy` of a care action | Comes back as the identity, not "nightguard" |
| A device added for Nightguard before it followed the site's units (R2-12) | It keeps mg/dL until its units are changed |
| A 401 on `GET /api/v3/version` | Each read fails, with no fallback. Nighttroop serves it without a token |
| v3 and v1 for the current value | Nightguard asks the two at the same time. The newer answer wins |
| A write | It never goes from v3 to v1 |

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

- Nightguard caches the version check for each server for the life of the app. The "force v1" setting sends
  everything to v1.
- v3: the JWT is from `GET /api/v2/authorization/request/token=<token>`, sent as `Authorization: Bearer <jwt>`.
  Nightguard reads `token`, decodes `exp` from the JWT's payload, and caches the JWT until a minute before then.
- With no token, Nightguard calls v3 without one, and uses v1 on a 401.
- v1: the token is a `token` query parameter. There is no `api-secret` header.

## Formats

- Nightguard reads each `sgv` and `mbg` as mg/dL, and never reads an entry's `units`. The Nightscout API always
  gives mg/dL. An entry with an `sgv` is a CGM reading. One with only an `mbg` is a meter reading.
- Nightguard shows glucose in the units of `GET /api/v1/status.json` `settings.units` (the identity's own): with
  "mg" in it, mg/dL; each other value, mmol/L; none, it fails.
- Date filters in milliseconds always have a fraction (`1761234567890.0`). The report's are whole.
- ISO times have no fractional seconds (`2026-11-02T09:15:00Z`).
- Query parameters are sorted by name and URL-encoded (`|` as `%7C`).
- Nightguard takes a v3 response out of `result`. Each response must be a JSON array.

## What Nightguard sends

Care actions, with a token: `POST /api/v3/treatments` with the JWT, or
`POST /api/v1/treatments?now=(Function)&token=…`. Each 2xx is a success.

Each body has `date` and `mills` as **strings** of milliseconds, `created_at` as an ISO time, and `app` and
`enteredBy` as `"nightguard"`.

| Action | Body |
| --- | --- |
| Temp target | `eventType: "Temporary Target"`, `duration`, `reason`, `targetBottom`, `targetTop` (whole mg/dL), `units: "mg/dl"` |
| Cancel a temp target | `eventType: "Temporary Target"`, `duration: 0`, `reason: "Canceled"` |
| Carbs | `eventType: "Carb Correction"`, `carbs`, `duration: 0` |
| Cannula, sensor and battery changes | `eventType` `Site Change`, `Sensor Change` or `Pump Battery Change`, `notes: ""`, `carbs: null`, `insulin: null` |

## What Nightguard reads

| Data | v3 | v1 |
| --- | --- | --- |
| Glucose, the 48 h stream | `GET /api/v3/entries?date$gte=<ms>&fields=identifier,_id,date,dateString,mills,type,sgv,mbg,direction,units&limit=500&sort$desc=date&type$in=sgv\|mbg` | `GET /api/v1/entries.json?count=500` |
| Current value | The same with `limit=<2…100>` and no `date$gte`, or `fields=…&limit=2` | `count=<limit>` |
| Chart | `fields=date,sgv&limit=20&sort$desc=date` | `count=20` |
| A day, statistics | `date$gte=<ms>&date$lt=<ms>&fields=…&sort$desc=date&type$in=sgv\|mbg`, then `skip=<n>` | `count=1440&find[date][$gte]=<ms>&find[date][$lt]=<ms>` |
| Report entries | `date$gte`, `date$lt`, `limit=1000&sort$desc=date&type$in=sgv\|mbg`, `skip` | `count=1000&find[date][$gte]&find[date][$lt]` |
| Age of `Site Change` (5 days back), `Sensor Change` (14), `Pump Battery Change` (40) | `GET /api/v3/treatments?created_at$gte=<ISO>&eventType$eq=<type>&fields=created_at,date&limit=1&sort$desc=created_at` | `GET /api/v1/treatments?count=1&find[created_at][$gte]=<ISO>&find[eventType]=<type>` |
| Temp target, 1 day back | The same with `eventType$eq=Temporary%20Target` and no `fields` | The same with `find[eventType]=Temporary%20Target` |
| Today's carbs and boluses | `created_at$gte=<start of day>&eventType$in=Carb Correction\|Meal Bolus\|Correction Bolus\|Bolus Wizard&limit=500&sort$desc=created_at` | `GET /api/v1/treatments.json?count=500&find[created_at][$gte]=<start of day>` |
| Report treatments | `created_at$gte=<ISO>&created_at$lt=<ISO>&limit=1000&sort$desc=created_at`, then `skip` | `/api/v1/treatments.json?count=1000&find[created_at][$gte]&find[created_at][$lt]` |
| Report profiles | — | `GET /api/v1/profile.json?count=1000`, then `find[startDate][$lt]=<ISO>` |
| IOB, COB, uploader battery, delta | — | `GET /api/v2/properties?token=…`: `upbat.display`, `iob.display`, `cob.display`, `delta.mgdl`, `delta.display`. All optional |
| Pump | — | `GET /api/v1/devicestatus.json?count=5&token=…`: `pump.reservoir`, and `pump.extended` (AAPS) with `ActiveProfile`, `BaseBasalRate`, `TempBasalAbsoluteRate`, `TempBasalRemaining` |

- Paging stops on an empty page, a page whose oldest date gets to the start, a page no older than the last, or 32
  pages.
- An entry's time is from `date`, then `dateString`, then `mills`.
- `upbat` is from the newest device status with a battery in the last 30 minutes.
- A temp target's `targetTop` and `targetBottom` are mmol/L if `units` has "mol" in it, else mg/dL.

## What Nighttroop does

All the above works: the public `version`, the JWT, v1 with `?token=`, `fields`, `type$in`, `eventType$eq`, `skip`,
date filters with a fraction, string `date` and `mills`, and `created_at` filters on the time of the treatment.
A meter reading's entry has no `sgv`. Tests in `tests/api/nightscout/nightguard/`: `connect.http`, `entries.http`,
`treatments.http`, `devicestatus.http`, `properties_loop.http`, `report.http`, `units.http`.
