# LoopFollow

[LoopFollow](https://github.com/loopandlearn/LoopFollow) is an iOS app to follow a Loop or Trio user. It only
reads: it polls API v1, and listens on Socket.IO to poll sooner.

- Checked against LoopFollow's `main` in November 2026.
- Tests: `tests/api/nightscout/loopfollow/` and `tests/socket/nightscout/loopfollow_live.sio`. They upload as Loop
  and Trio do, then examine the fields LoopFollow decodes.

## Set up

1. Add a device as Other. It works on an mmol/L site too.
2. For remote commands, use a Caregiver token (`device_read_write`). If not, a read only token is sufficient.
3. Give LoopFollow the token, and connect. It shows "OK (Read & Write)" or "OK (Read)".
4. Optional: turn on "Enable WebSocket" to poll sooner.

## Differences and limits

| What | Result |
| --- | --- |
| API secret | Nighttroop has none. LoopFollow's API secret check and token provisioning (`/api/v2/authorization/subjects`) get a 401 |
| Remote commands | They go to the Apple push service, not to Nighttroop. Nighttroop only gives the device token, in the profile, and not to a read only token |
| More than 2880 readings, or 1000 other records, in one search | Not supported: at most the newest, by design. LoopFollow asks for `count=5000` treatments |
| Device statuses over 1 hour old | One for each device in each 10 minutes, until 7 days. Over 1 day, without `loop.predicted.values` and `predBGs`. See [Device status](#device-status) |
| `dbsize` property | Not supported: Nighttroop sends `{}`, and LoopFollow hides the row |
| Nightscout tab (`<site>/?token=`) | Nighttroop does not serve the Nightscout web app. It sends the tab on to the site's own pages, where the user signs in |
| A treatment's sent `timestamp` and `durationType` | Dropped. `timestamp` is the `created_at`. `durationType` `indefinite` comes back while the override as sent is kept, with `duration` 10080 |
| A v1 profile search with no count | The newest 10 stores, as on Nightscout |

## Authentication

- Each request is a `GET` with `?token=<token>` and no headers.
- Connect is `GET /api/v1/status.json?token=`. 200 connects. 401 is "token required" or "invalid token".
- LoopFollow labels the connection from `authorized.permissionGroups`: an exact `*` is "Admin", an exact
  `api:treatments:create` is "Read & Write", else "Read". Nighttroop sends the identity's permissions, plus
  `api:treatments:create` if it can write.
- Socket.IO sends the token as the `token` connect param, and as `secret` in `authorize`.
- Nighttroop keeps a push device token only in the app's push registration, encrypted, and puts it back in each of
  the app's profiles from there.

## Formats

- LoopFollow reads `sgv` and `mbg` as mg/dL. The Nightscout API always gives mg/dL, the profile too.
- LoopFollow sends times as milliseconds, as UTC with no zone (`yyyy-MM-dd'T'HH:mm:ss`), or as ISO 8601.
- LoopFollow reads any zone in `created_at` as UTC. Nighttroop always sends `created_at` in UTC.
- Entries, profiles and ages: one field of the wrong type fails the response.
- Treatments and device statuses: a wrong type drops only that field.
- **Caution:** Give `timestamp` as a string, or leave it out. Give `pump`, `loop` and `openaps` as objects, or leave
  them out. LoopFollow force casts these, and also `loop.predicted.values` and `loop.recommendedTempBasal.timestamp`.
  A number or null crashes the app.

## What LoopFollow reads

| Data | Request | Notes |
| --- | --- | --- |
| Entries, each few minutes | `GET /api/v1/entries.json?count=<days × 4 × 288>&find[date][$gte]=<ms>&find[type][$ne]=cal`. Stats send `find[dateString][$gte]=<ISO 8601>` | Needs `date` (ms). Reads `sgv`, else `mbg`, else `glucose` |
| Treatments | `GET /api/v1/treatments.json?find[created_at][$gte]=<a day ago>&find[created_at][$lte]=<6 hours ahead>&count=5000`, UTC with no zone. The list pages back with `find[created_at][$lt]` and `count=100` | See [Treatments](#treatments) |
| Ages | `find[eventType]=Site Change&find[created_at][$lte]=<now>&count=1`. The same for `Sensor Start` and `Insulin Change`, with `find[created_at][$gte]` 60 days ago | Needs `created_at` as a string |
| Device status, about each 5 minutes | `GET /api/v1/devicestatus.json?count=1`. The treatments list sends `find[created_at][$gte]` and `[$lte]`, 30 minutes before and after, and `count=30` | See [Device status](#device-status) |
| Profile, each 10 minutes | `GET /api/v1/profiles.json?count=1&find[startDate][$lte]=<a minute ahead>`. The remote diagnostics send `?count=1000` | See [Profile](#profile) |
| Database size | `GET /api/v2/properties/dbsize` | |

### Treatments

| `eventType` | What LoopFollow needs |
| --- | --- |
| `Temp Basal` | `absolute` (required), `duration` |
| `Correction Bolus`, `Bolus`, `External Insulin`, `SMB`, `Meal Bolus` | `insulin`. `automatic` true makes it an SMB, and not in the bolus stats |
| `Carb Correction` | `carbs`, `absorptionTime` (Int minutes) |
| `Temporary Override` (Loop), `Exercise` (Trio) | `duration` (5 by default), `durationType`, `correctionRange` as `[Int]` or `targetBottom`/`targetTop` as Int, `insulinNeedsScaleFactor`, `enteredBy`, name from `notes` or `reason` |
| `Temporary Target` | `targetBottom`/`targetTop`, `duration`, `reason`, `enteredBy` (required) |
| `Note`, `BG Check`, `Suspend Pump`, `Resume Pump`, `Site Change`/`Pump Site Change`, `Sensor Start`, `Insulin Change` | `notes`; `glucose`, `units`; the time |

- Trio's `id` drops duplicates.
- Nighttroop returns `enteredBy` and `automatic` as sent (the identity's name if no `enteredBy` was sent).
- Nighttroop returns xDrip+ and Juggluco boluses and carbs (sent as `<none>`) as Meal Bolus, Carb Correction or
  Correction Bolus, not as a Note.

### Device status

- LoopFollow reads the last loop time from `pump.clock` (ISO, no fractional seconds), and reads the reservoir only
  with it.
- It also reads `pump.reservoir`, `manufacturer`, `model`, `pumpID`, `battery.percent`, `bolusIncrement`,
  `uploader.battery`, `uploader.isCharging`, the `loop` object with the top level `override`, and the `openaps`
  object.
- `loop.failureReason` with any value, null too, shows a failure.

Nighttroop:

- Keeps each status as sent for 1 hour. Then each device keeps its newest status in each 10 minutes
  (`utils/thin`), until 7 days (`data/db` `TestThinningOldDeviceReports`).
- Keeps `loop` or `openaps` as sent for 1 day, also when a newer status comes in. After 1 day, it removes only
  `loop.predicted.values`, and `predBGs` in `openaps.suggested` and `openaps.enacted`. LoopFollow then shows no
  prediction (`loopfollow/devicestatus_day.http`).
- Keeps the `srvModified`, so a client that has the status does not read it again.
- Gives `pump.pumpID` from the pump as sent on the newest status, and from its own column on older ones. Gives
  `pump.bolusIncrement` only while the status as sent is kept.
- LoopFollow caches the history of statuses on disk and fetches only missing spans. Thus only a new history load
  gets the thinned history: a new install, a changed Nightscout URL, or a gap after the app was suspended for over
  an hour.

### Profile

- Required: `store`, `defaultProfile`, `units`. In each store: `basal`, `sens` and `carbratio` (each `{value,
  time, timeAsSeconds}`), `timezone`, `units`. The store must be called `Default` or `default`.
- Loop remote commands: `loopSettings.deviceToken`, `bundleIdentifier`, `overridePresets` (`name`, `duration` as
  Int, `targetRange`, `insulinNeedsScaleFactor`, `symbol`).
- Trio Remote Control: top level `deviceToken`, `bundleIdentifier`, `isAPNSProduction`, `teamID`, `expirationDate`
  (string), `overridePresets` (`name`, `duration`, `percentage`, `target` in mg/dL).
- If the newest profile is from AAPS or the careportal, and has no `loopSettings` and no Trio remote settings,
  Nighttroop adds Loop's last `loopSettings`. Its `store` and `defaultProfile` stay as sent
  (`loopfollow/shared_profile.http`).
- With `count`, Nighttroop gives that many stores, newest first.

## Socket.IO

Socket.IO-Client-Swift 16 (EIO=4), long polling, then websocket, when "Enable WebSocket" is on.

1. LoopFollow connects to the default namespace, with `token` as a connect param.
2. It emits `authorize` `{client: "LoopFollow", history: 1, secret: <token>}`, with no ack.
3. On `connected`, it polls the device status three times slower, and the profile each 30 minutes.
4. On a `dataUpdate` with no `delta`, it fetches all. With `delta: true`, it fetches only the collections in it:
   `sgvs` or `mbgs`, `devicestatus`, `treatments`, `profiles`.

## What Nighttroop does

All the above works, but for the rows of [Differences and limits](#differences-and-limits). Tests:
`loopfollow/connect.http`, `loop.http`, `trio.http`, `device_tokens.http`, `devicestatus_day.http`,
`shared_profile.http`, `loopfollow_live.sio`.
