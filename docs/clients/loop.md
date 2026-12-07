# Loop

[Loop](https://github.com/LoopKit/Loop) is an iOS automated insulin delivery app. It uploads its data, and reads
only the profile.

- Checked against NightscoutKit `6efa02d4` (main), NightscoutService `2cef4896`, Loop `b05f7be3`, LoopKit
  `b5c5cfbd` and OmniBLE `29358d59` (dev).
- Loop uses only API v1: no API v3, JWT or Socket.IO. Remote commands get to Loop as Apple pushes.
- Tests: `tests/api/nightscout/loop/`. They send Loop's headers and bodies, and examine what Loop reads back.

## Set up

1. On the site's Users & Devices, add a device with the Loop client. It is the PWD phone, in mg/dL.
2. In Loop, open Settings, Services, Nightscout.
3. In **Site URL**, enter the site's Nightscout host, `https://<site>.ns.<host>`.
4. In **API Secret**, enter the PWD phone's Nightscout token.
5. For remote commands, add the APNs key of your Apple developer team in Push Credentials.

## Differences and limits

| What | Result | Test |
| --- | --- | --- |
| A URL with a path or `?token=` | Loop uses only the scheme, host and port | |
| A read only device | `GET /api/v1/experiments/test` gets a 401, so Loop does not save it. Nighttroop returns `{"status":"ok"}` only for an identity that can upload readings | `loop/auth.http` |
| A device made before Nighttroop kept the digest of its token's SHA-1 | It needs one password reset | |
| A status other than 200 (201 too), or a POST response with fewer objects than sent | Loop uploads the data again | |
| A batch with up to 10 records that Nighttroop cannot store | Nighttroop stores the rest ([rule](xdrip.md#entries)). The 200 has fewer objects, so Loop sends the batch again. The stored records are duplicates, so only the bad ones are left out each time | `v1/batch_left_out.http` |
| A `Temporary Override` | Kept as a temp target. An indefinite one is a week, given back with `durationType` `indefinite` | `loop/override_indefinite.http` |
| A `duration` with a fraction of a minute | Kept to the millisecond. Only a device added for Loop gets the fraction back on API v1 (1.6666666666666667). Each other client gets whole minutes (2) | `loop/fractional_durations.http` |
| A `loop` object over 1 day old | It has no `predicted.values` | `loopfollow/devicestatus_day.http` |
| `userLastModifiedAt`, `reservoir_display_override`, `reservoir_level_override` | Not kept | |
| `secondsFromGMT` | Comes back only on the device's newest status | |

## Authentication

- Each request sends `api-secret: <lowercase SHA-1 hex of the API Secret field>`, `Content-Type: application/json`
  and `Accept: application/json`. There is no `token` query or `Authorization` header.
- Nighttroop finds the device whose token has that SHA-1. See [xDrip+](xdrip.md#authentication).
- On save, Loop calls `GET /api/v1/experiments/test`. 200 is OK. 401 shows "Unauthorized". Other statuses show the
  status and body.

## Formats

- A POST response must be a JSON array with as many objects as sent. Loop reads each `_id` as a string.
- Loop reads no headers.
- Loop sends dates in UTC ISO 8601 with no fractional seconds (`2026-11-02T09:00:00Z`). It reads dates with or
  without fractional seconds, with a `Z` or an offset.
- A glucose entry's `date`, and its `sgv` or `mbg`, can have a fraction. There is no `units` field: mg/dL.

## What Loop sends

One POST has all data since the last 200, up to 1000 records. Nighttroop takes a v1 POST of up to 5000 records.
Each 100 records after the first cost a write against the rate limits of the site and identity.

| Data | Request and body | Nighttroop |
| --- | --- | --- |
| Glucose | `POST /api/v1/entries`: `date`, `dateString`, `type` (`sgv`, or `mbg` for a value the user entered), `sgv` / `mbg`, `device`, `trend` (1 to 9), `direction`, `trendRate`, `isCalibration` | Stores the `trend` of the `direction`, and gives both back. A `trend` sent alone gives the `direction` |
| Carbs | `POST /api/v1/treatments`, `Carb Correction`: `carbs` (integer g), `absorptionTime` (minutes), `foodType`, `userEnteredAt`, `syncIdentifier` (a UUID) | Gives `userEnteredAt` back in UTC. Loop needs `absorptionTime` to read a carb entry back |
| Bolus | `Correction Bolus`: `type` (`normal`, or `square` for 30 minutes or longer), `insulin`, `programmed`, `unabsorbed` 0, `duration`, `automatic`, `insulinType`, `syncIdentifier` | Keeps each. LoopFollow shows an `automatic` bolus as an SMB |
| Temp basal, suspend | `Temp Basal`: `temp` `absolute`, `rate` and `absolute` (U/hr), `duration`, `amount`, `automatic`. A suspend has `rate` 0, `reason` `suspend` | Keeps each |
| Override | `Temporary Override`: `_id` (its UUID, upper case), `reason`, `duration` or `durationType` `indefinite`, `correctionRange` ([low, high] mg/dL), `insulinNeedsScaleFactor`, `remoteAddress` | A v1 POST with an `_id` replaces the record with it, or creates it |
| Pump and CGM events, failed remote command | `Site Change`, `Note`, `Sensor Start` | |
| Device status | `POST /api/v1/devicestatus`: `device` `loop://<iPhone name>`, `created_at`, `loop`, `pump`, `uploader`, `override` | Gives `loop` and `override` back as sent. Keeps the pump's battery, reservoir, `clock`, `manufacturer`, `model`, `pumpID`, `suspended`, `bolusing`, and the uploader's battery, `isCharging`, `name`, `timestamp`, also after it clears the pump as sent from all but the newest status |
| Profile | `POST /api/v1/profile`, no `_id`: `defaultProfile`, `startDate`, `mills` (a string), `units`, `enteredBy` `Loop`, `isAPNSProduction`, `loopSettings`, `store` | Registers `loopSettings.deviceToken`, `bundleIdentifier` and `isAPNSProduction` as a `loop` push registration for the uploading identity. Keeps `loopSettings.scheduleOverride` as an override preset, `targetRange` in mg/dL |

Each treatment has `created_at` and `timestamp` (the same ISO date), `enteredBy` (`loop://<iPhone name>`, or `Loop`
/ `Loop (via remote command)` for an override) and `eventType`.

### Edits and deletes

| Record | Edit | Delete |
| --- | --- | --- |
| Carbs (posted with no `_id`; Loop keeps the returned `_id`) | `PUT /api/v1/treatments` with that `_id` in the body. A new time moves the record | `DELETE /api/v1/treatments/<_id>` |
| Doses (posted with no `_id`) | Loop posts a dose again when it ends: same `syncIdentifier` and date, final `duration` and `amount` or `insulin`. This replaces the stored dose and keeps its `_id`, as in Nightscout | A finished dose by its `_id` |
| Overrides (posted with `_id`) | Posted again with that `_id` | `DELETE /api/v1/treatments/<UUID>` |

### A dose's `syncIdentifier`

- Omnipod: hex of `"<doseType> <units> <ISO date>"`, 60 to 70 characters.
- Medtronic: the pump history record's bytes in hex, about 16 to 26 characters, or 32 for a dose not yet in the
  history.
- **Caution:** Do not cut an identifier to 36 characters. Two Omnipod temp basals of the same rate have the same
  first 36 characters, and creates dedup by identifier.
- Nighttroop keeps an identifier over 36 characters (up to 256) as the first 36 hex characters of its SHA-256.
  `loop/treatments.http` posts two such temp basals and makes sure that both are kept.

## What Loop reads

`GET /api/v1/profile/current`, when Loop is set up from Nightscout. It must be one object, not an array.

- Loop needs `_id`, `startDate`, `units`, `enteredBy`, `defaultProfile`, `store`, and `loopSettings` with
  `dosingEnabled` and `overridePresets`.
- Each profile needs `timezone` as `ETC/GMT±N`, `dia`, and each schedule's `timeAsSeconds` and `value`.
- If AAPS or the careportal sent a newer profile, it comes back with Loop's last `loopSettings`
  (`loopfollow/shared_profile.http`). See [LoopFollow](loopfollow.md).

NightscoutKit also has these reads, which Loop does not use. Each works:

| Function | Request |
| --- | --- |
| `fetchGlucose` | `GET /api/v1/entries?find[dateString][$gte]=<ISO>&find[dateString][$lte]=<ISO>&count=<n>`. Always mg/dL |
| `fetchTreatments` | `GET /api/v1/treatments?find[created_at][$gte]=...&find[created_at][$lte]=...&count=<n>`. `timestamp` is `created_at`, `programmed` the insulin given, `temp` `absolute` |
| `fetchDeviceStatus` | `GET /api/v1/devicestatus?find[created_at][$gte]=...&find[created_at][$lte]=...&count=<n>` |
| `fetchProfiles` | `GET /api/v1/profiles?find[startDate][$gte]=...&find[startDate][$lte]=...&count=<n>` |
| Remote commands | `POST /api/v2/notifications/loop`, string values: `eventType` `Temporary Override`, `Temporary Override Cancel`, `Remote Bolus Entry` or `Remote Carbs Entry`, with `otp`. Nighttroop pushes it to the Loop that last uploaded its profile, with the site's APNs key for the bundle ID (`loop/remote_commands.http`) |

## What Nighttroop does

All the above works. Tests in `tests/api/nightscout/loop/`: `auth.http`, `entries.http`, `treatments.http`,
`devicestatus.http`, `profile.http`, `utc_offset.http`, `override_indefinite.http`, `fractional_durations.http`,
`remote_commands.http`.

- `utcOffset` of treatments, device statuses and profiles is the site timezone's offset. A device status uses its
  pump's `secondsFromGMT`.
- A profile's `enteredBy` comes back as sent, `Loop`.
- `find[created_at]` is the event time.
