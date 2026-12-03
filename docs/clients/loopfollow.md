# LoopFollow

## Overview

[LoopFollow](https://github.com/loopandlearn/LoopFollow) is an iOS app to follow a Loop or Trio user.

- LoopFollow almost only reads. It polls the Nightscout API v1, and listens on Socket.IO to poll sooner.
- Remote commands (bolus, carbs, overrides, temp targets) go to the Apple push service (APNS), not to Nightscout.
  Nightscout only gives where to send them, in the profile.
- Source: LoopFollow's `main` in November 2026. Files are under `LoopFollow/`.
- Tests: `tests/api/nightscout/loopfollow/` (`connect.http`, `loop.http`, `trio.http`) and
  `tests/socket/nightscout/loopfollow_live.sio`. They upload as Loop and Trio do, then examine the fields LoopFollow
  decodes.

## Set up

1. Add a device as Other. It works on an mmol/L site too.
   - For remote commands, use a Caregiver token (`device_read_write`). If not, a read only token is sufficient.
   - A Caregiver token reads everything and writes treatments. It cannot change readings, profiles or device
     statuses. LoopFollow sends no uploads, so it needs no more.
2. Give LoopFollow the token. Nighttroop has no API secret.
3. Connect. LoopFollow shows "OK (Read & Write)" or "OK (Read)".
4. Optional: turn on "Enable WebSocket" to poll sooner.

## Authentication

- Each request is a `GET` with `?token=<token>` and no headers (`Helpers/NightscoutUtils.swift`, `constructURL`,
  `createURLRequest`).
- Socket.IO sends the token as the `token` connect param, and as `secret` in `authorize`.

Connect is `GET /api/v1/status.json?token=` (`verifyURLAndToken`):

| Answer | LoopFollow |
| --- | --- |
| 200 | Connects. It labels the connection from `authorized.token` and `authorized.permissionGroups`: an exact `*` is "Admin", an exact `api:treatments:create` is "Read & Write", else "Read" |
| 401 | "token required" with no token, "invalid token" with one. It then does the API secret check |

- Nighttroop sends `authorized` with the identity's permissions, plus `api:treatments:create` if it can write.
- API secret check: `GET /api/v2/authorization/subjects` with the token's SHA-1 in `api-secret` (`verifyAPISecret`).
  On a 200, LoopFollow offers a read only token (`provisionReadOnlyToken`, `POST /api/v2/authorization/subjects`).
  - Nighttroop takes the SHA-1 of a device's token. A token that got a 401 is not one, so this is a 401.

Device tokens for remote commands:

- The profile's device token goes only to an identity that can change the site's data.
- Nighttroop keeps it only in the app's push registration, encrypted, and puts it back in the profile from there.
- Thus each of the app's profiles has the app's current token.

## Formats

- LoopFollow reads `sgv` and `mbg` as mg/dL, as Nightscout stores them (`Extensions/ShareClientExtension.swift`,
  `ShareGlucoseData`). The Nightscout API always gives mg/dL. The profile is also in mg/dL, with its `units`.
- Times sent: milliseconds; UTC with no zone, `yyyy-MM-dd'T'HH:mm:ss` (`Helpers/DateTime.swift`,
  `getDateTimeString`); ISO 8601, with or without fractional seconds.
- Entries, profiles, ages and database size use Swift `Codable`: one field of the wrong type fails the response.
- Treatments and device statuses use `JSONSerialization`: a wrong type drops only that field.
- A wrong type in a field that LoopFollow force casts crashes the app. See the cautions below.

## What LoopFollow sends

Nothing to Nightscout.

- `NightscoutUtils.executePostRequest` has no callers. It is a POST with a JWT from `status.json`'s
  `authorized.token`, to `/api/v2/notifications/loop` for overrides.
- Remote commands go to APNS directly (`Remote/TRC/PushNotificationManager.swift`,
  `Remote/LoopAPNS/LoopAPNSService.swift`), with the device token, bundle and team from the profile.

## What LoopFollow reads

### Entries

- When: each few minutes (`Controllers/Nightscout/BGData.swift`, `webLoadNSBGData`), and for stats
  (`Stats/StatsDataFetcher.swift`, `fetchBGData`).
- Request: `GET /api/v1/entries.json?count=<days × 4 × 288>&find[date][$gte]=<ms>&find[type][$ne]=cal`.
  - `days`: the days shown (1 by default, one more for yesterday's line).
  - Stats send `find[dateString][$gte]=<ISO 8601>` as the date filter.
- Response: newest first, as `ShareGlucoseData`: `sgv` (a number, else `mbg`, else `glucose`, rounded to an Int),
  `date` (ms, required), `direction` (string, optional).

### Treatments

- When: with the BG (`Controllers/Nightscout/Treatments.swift`, `WebLoadNSTreatments`), for stats, and for the
  treatments list (`Treatments/TreatmentsView.swift`).
- Request: `GET /api/v1/treatments.json?find[created_at][$gte]=<a day ago>&find[created_at][$lte]=<6 hours ahead>
  &count=5000`, both UTC with no zone.
  - Stats send ISO times with fractional seconds.
  - The list pages back with `find[created_at][$lt]` and `count=100`.
- Ages: `find[eventType]=Site Change&find[created_at][$lte]=<now>&count=1` (`CAge.swift`). The same for
  `Sensor Start` (`SAge.swift`) and `Insulin Change` (`IAge.swift`), with `find[created_at][$gte]` 60 days ago.
  Each decodes `[{created_at: String}]`, required.
- Response: read with `JSONSerialization`, by `eventType`:

| `eventType` | Fields read |
| --- | --- |
| all | `created_at` or `timestamp`: strings, parsed by `NightscoutUtils.parseDate`, which drops the zone and reads them as UTC. `id` (Trio's) drops duplicates |
| `Temp Basal` | `absolute` (Double, required), `duration` (minutes) |
| `Correction Bolus`, `Bolus`, `External Insulin` | `insulin` (Double). `automatic` true makes it an SMB |
| `SMB` | `insulin` |
| `Meal Bolus` | `insulin`, `carbs` |
| `Carb Correction` | `carbs` (Double), `absorptionTime` (Int minutes) |
| `Temporary Override` (Loop), `Exercise` (Trio) | `duration` (minutes, 5 by default), `durationType` (`indefinite`), `correctionRange` as `[Int]` or `targetBottom`/`targetTop` as Int, `insulinNeedsScaleFactor`, `enteredBy`, name from `notes` or `reason` |
| `Temporary Target` | `targetBottom`/`targetTop` (Double), `duration`, `reason`, `enteredBy` (required) |
| `Note` | `notes` |
| `BG Check` | `glucose` (Double), `units` |
| `Suspend Pump`, `Resume Pump` | the time |
| `Site Change`/`Pump Site Change`, `Sensor Start`, `Insulin Change` | `created_at` |

**Caution:** Give `timestamp` as a string, or leave it out. Bolus, carbs and notes force cast it to a String, so a
number or null crashes the app.

### Device status

- When: about each 5 minutes, slower with the socket connected (`Controllers/Nightscout/DeviceStatus.swift`). The
  treatments list also takes the one nearest a treatment.
- Request: `GET /api/v1/devicestatus.json?count=1`. The list sends `find[created_at][$gte]` and `[$lte]`, 30 minutes
  before and after, with fractional seconds, and `count=30`.
- Response: the first record, read with `JSONSerialization`.

**Caution:** Give `pump`, `loop` and `openaps` as objects, or leave them out. LoopFollow force casts each to an
object, so a null crashes the app.

| Source | Fields read |
| --- | --- |
| Pump | `pump.clock` (ISO, no fractional seconds) is the last loop time. The reservoir is read only with it. `pump.reservoir`, `pump.manufacturer`, `pump.model`, `pump.pumpID` give the reservoir (an Omnipod above 50U shows "50+"). `pump.battery.percent`: pump battery. `pump.bolusIncrement` or a `Dash` model: bolus step |
| Phone | `uploader.battery`, `uploader.isCharging` |
| Loop (`DeviceStatusLoop.swift`) | `loop.failureReason` (any value, even null, shows a failure), `loop.enacted`, `loop.iob.iob`, `loop.cob.cob`, `loop.predicted.values` (`[Double]`, force cast), `loop.recommendedBolus`, `loop.recommendedTempBasal.timestamp` (force cast to a String), `loop.timestamp`; top level `override.active`, `override.multiplier`, `override.currentCorrectionRange.minValue`/`maxValue` |
| Trio, OpenAPS (`DeviceStatusOpenAPS.swift`) | `device`, `openaps.failureReason`, `openaps.iob.iob`. From `openaps.suggested` (else `enacted`): `deliverAt` or `timestamp`, `ISF`, `CR`, `COB` (else from `reason`), `sensitivityRatio`, `eventualBG`, `current_target`, `TDD`, and `predBGs.ZT`, `IOB`, `COB`, `UAM` as `[Double]` |

Nighttroop keeps each status's `loop` or `openaps` as sent for 1 day, also when a newer status comes in:

- After 1 day, it removes only the predictions: `loop.predicted.values`, and `predBGs` in `openaps.suggested` and
  `openaps.enacted`.
- All other fields stay as sent, for example `loop.timestamp`, `loop.recommendedBolus`, `loop.predicted.startDate`,
  `suggested.bg`, `ISF`, `sensitivityRatio`, `eventualBG`, `current_target`, `CR`, `TDD`, `deliverAt`.
- LoopFollow reads `predicted.values` and `predBGs` with optional casts. A status without them shows no prediction.
- The status keeps its `srvModified`, so a client that has it does not read it again.

### Profile

- When: each 10 minutes (30 with the socket), and when the socket says the profile changed (`Task/ProfileTask.swift`,
  `Controllers/Nightscout/Profile.swift`).
- Request: `GET /api/v1/profiles.json?count=1&find[startDate][$lte]=<a minute ahead, with fractional seconds>`.
  - The remote settings' diagnostics get `?count=1000` (`Remote/Settings/RemoteSettingsViewModel.swift`).
- Response: decoded as `NSProfile` (`Controllers/Nightscout/NSProfile.swift`).
  - Required: `store`, `defaultProfile`, `units`. In each store: `basal`, `sens` and `carbratio` (each `{value:
    Double, time: String, timeAsSeconds: Double}`), `timezone`, `units`.
  - The store must be called `Default` or `default`.
  - Loop APNS: `loopSettings.deviceToken`, `bundleIdentifier`, `overridePresets` (`name`, `duration` as Int,
    `targetRange` as `[Double]`, `insulinNeedsScaleFactor`, `symbol`).
  - Trio Remote Control: top level `deviceToken`, `bundleIdentifier`, `isAPNSProduction`, `teamID`, `expirationDate`
    (string), `overridePresets` (`name`, `duration`, `percentage`, `target` in mg/dL).
- On a site that AAPS or the careportal also sends profiles to, the newest profile is not always Loop's.
  - If the newest has no `loopSettings` and no Trio remote settings, Nighttroop adds Loop's last `loopSettings`.
  - Its `store` and `defaultProfile` stay as sent. A read only token gets no `deviceToken`.
  - Test: `loopfollow/shared_profile.http`.

### Database size and Nightscout tab

- Database size: `GET /api/v2/properties/dbsize` (`Controllers/Nightscout/DBSize.swift`), decoded as
  `{dbsize?: {totalDataSize, dataPercentage: Int, details: {maxSize}}}`. Nighttroop has no `dbsize` and sends `{}`,
  so the row is hidden.
- Nightscout tab: a web view of `<site>/?token=` (`ViewControllers/NightScoutViewController.swift`). Nighttroop does
  not serve the Nightscout web app. It sends the tab on to the site's own pages, where the user signs in.

## Socket.IO

`Controllers/Nightscout/NightscoutSocketManager.swift`, when "Enable WebSocket" is on. Socket.IO-Client-Swift 16
(EIO=4), long polling, then websocket.

1. LoopFollow connects to the default namespace, with `token` as a connect param.
2. It emits `authorize` `{client: "LoopFollow", history: 1, secret: <token>}`, with no ack.
3. On `connected`, it is authenticated. It polls the device status three times slower, and the profile each 30
   minutes.
4. On a `dataUpdate` with no `delta` (the first), it fetches all (`NightscoutSocketDataHandler.swift`).
5. On a `dataUpdate` with `delta: true`, it fetches only the collections in it: `sgvs` or `mbgs`, `devicestatus`,
   `treatments`, `profiles`. It reads nothing else.

## Limits

- LoopFollow reads any zone in `created_at` as UTC. Nighttroop always sends `created_at` in UTC.
- A treatment's `timestamp` is its `created_at`, a string, as LoopFollow needs.
- Nighttroop returns `enteredBy` and a bolus's `automatic` as sent (the identity's name if no `enteredBy` was sent).
  It drops a treatment's sent `timestamp` and `durationType`.
- A search returns at most the newest 1000 records, by design. A search of readings returns up to 2880.
- A v1 profile search with no count returns the newest 10 stores, as Nightscout does.

## Status on Nighttroop

| Interaction | Nighttroop |
| --- | --- |
| **Connect** | |
| `status.json` to connect, 200 and 401, and its `authorized`, for "Read & Write" | Works |
| API secret check, token provisioning (`/api/v2/authorization/subjects`) | Not supported (no API secret): a 401 |
| **Entries and treatments** | |
| Entries, `find[date]`, `find[dateString]`, `find[type][$ne]=cal` | Works |
| `sgv` in mg/dL for an identity in mmol/L | Works: always mg/dL |
| More than 2880 entries, or more than 1000 treatments | Not supported: at most the newest, by design |
| Treatments with zoneless `find[created_at]` times; `find[created_at]` on when a treatment or device status happened | Works |
| Loop `Temporary Override`, Trio `SMB`, `Suspend Pump`, `Resume Pump` | Works |
| Override `durationType: indefinite` | Works: kept with `duration` 10080. Given back with `durationType` `indefinite` while the override as sent is kept |
| Bolus `automatic` | Works: kept. An automatic bolus is an SMB, and not in the bolus stats |
| Treatment `enteredBy` | Works: as sent |
| Site, sensor and insulin ages | Works |
| **Device status** | |
| Loop and OpenAPS objects, IOB, COB, predictions; `pump.clock`, `manufacturer`, `model` | Works |
| Statuses older than the newest | Each status is kept as sent for 1 hour. Then each device keeps its newest status in each 10 minutes (`utils/thin`), until 7 days. For `loop` and `openaps`, see [Device status](#device-status). `loopfollow/devicestatus_day.http`, `data/db` `TestThinningOldDeviceReports` |
| History of statuses (`DeviceStatusHistory.swift`): cached on disk as never changing, and only missing spans fetched | Only a new history load gets the thinned history: a new install, a changed Nightscout URL, or a gap filled after the app was suspended for over an hour. That load has 1 loop cycle in each 10 minutes for the part over 1 hour old. Statuses already cached are not changed |
| `pump.pumpID` | Works. On the newest status with a pump, from the pump as sent; on older statuses, from its own column |
| `pump.bolusIncrement` | Works, while the status as sent is kept (as the latest is) |
| `uploader.battery` (Loop and Trio), `uploader.isCharging`, Loop `override` | Works |
| **Profile** | |
| Profile, schedules, Loop's `loopSettings`; Trio remote control settings and override presets | Works |
| Loop's `loopSettings` after AAPS or the careportal sends a newer profile | Works: the newer profile has Loop's last `loopSettings` |
| `deviceToken`s for a read only token | Left out, as they push to the phone. Remote commands need a Caregiver or PWD phone token |
| Profile history for the remote diagnostics | Works: `count` gives that many stores, newest first |
| **Other** | |
| `dbsize` property | Not supported (sends `{}`, the row is hidden) |
| Nightscout tab (`/`) | Works: sent on to the site's pages |
| Socket.IO connect, `authorize` without ack, `connected`, `dataUpdate` and deltas | Works |
| xDrip+ and Juggluco boluses and carbs (sent as `<none>`) | Works: returned as Meal Bolus, Carb Correction or Correction Bolus, not as a Note |
