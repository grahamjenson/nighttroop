# AAPS (AndroidAPS)

## Overview

AAPS is an Android closed loop app. It has two Nightscout clients.

| Client | AAPS version | Uses | Source read |
| --- | --- | --- | --- |
| NSClient v3 | 4.0, and 3.x with "Use API v3" | API v3, a JWT from API v2, Socket.IO | Tag `4.0.0` (commit `f77abd9`, the same as `master` on 2026-11-02). For AAPS 3.4: tag `3.4.2.6`, see [NSClient v3 in AAPS 3.4](#nsclient-v3-in-aaps-34) |
| NSClient v1 | 3.4 and older. AAPS 4.0 removed it | Socket.IO only | Tag `3.4.2.6`, see [NSClient v1](#nsclient-v1-aaps-34-and-older) |

- Source: [nightscout/AndroidAPS](https://github.com/nightscout/AndroidAPS). Paths start at the repository root.
  - `core/nssdk/.../` is `core/nssdk/src/commonMain/kotlin/app/aaps/core/nssdk/`.
  - `nsclientV3/` is `plugins/sync/src/commonMain/kotlin/app/aaps/plugins/sync/nsclientV3/`.
- Tests: `tests/api/nightscout/aaps/*.http` and `tests/socket/nightscout/aaps_*.sio`.
- `aaps/go_live_34.http` is the full sequence of an AAPS 3.4 phone on a new site.

## Set up

1. For a master (the phone with the pump), add a device for AAPS. It is always the PWD Phone, and can write.
2. For a follower (AAPSClient), add a device as Other. A read only token is sufficient.
3. In AAPS, set the URL to the site's Nightscout host.
   - AAPS adds `https://` if there is no scheme, and `/api/` after it (`core/nssdk/.../networking/NsUrl.kt:21`).
4. Set the token to the device's Nightscout token.
5. In AAPS 3.4 with NSClient v1, put the token in the API secret field.

## Authentication

NSClient v3. For NSClient v1, see [NSClient v1](#nsclient-v1-aaps-34-and-older).

```mermaid
sequenceDiagram
    participant A as AAPS
    participant N as Nighttroop
    A->>N: GET /api/v3/status, Bearer empty
    N-->>A: 401
    A->>N: GET /api/v2/authorization/request/TOKEN
    N-->>A: 200 token, iat, exp
    A->>N: GET /api/v3/status, Bearer JWT
    N-->>A: 200 apiPermissions
    A->>N: GET /api/v3/lastModified
    N-->>A: collections
    loop Each collection, until the ETag does not change
        A->>N: GET /api/v3/COLLECTION/history/MS (first load: a search)
        N-->>A: documents, ETag
    end
    A->>N: POST /api/v3/COLLECTION
    N-->>A: 200 or 201, identifier
    A->>N: /storage subscribe, accessToken TOKEN
    N-->>A: create, update, delete
```

Source: `core/nssdk/.../networking/NsAuth.kt`.

1. AAPS sends `Date: <now in milliseconds>` and `Authorization: Bearer <jwt>` (lines 46–47).
   - Nighttroop ignores `Date`. The JWT is empty until AAPS has one.
2. On a **401 or 403** (line 127), AAPS examines the body for the Nightscout date tolerance message (line 55).
3. AAPS gets a JWT from `GET /api/v2/authorization/request/<token>` (line 98).
   - The request has the host only: no sub path and no `Authorization` header.
4. AAPS sends the request again, one time, with the new JWT (lines 63–65).

- The JWT response needs `token`, `iat` and `exp` (`core/nssdk/.../remotemodel/RemoteAuthResponse.kt`).
- If the JWT request gets a 401 or 403, AAPS shows "invalid access token" and does not try again.
- The socket `subscribe` sends the token, not the JWT.

## Formats

### Glucose units

- AAPS reads `sgv` as mg/dL and ignores `units` (`nsclientV3/extensions/GlucoseValueExtension.kt` `NSSgvV3.toGV`).
- AAPS knows only `mg/dl` and `mmol` (`core/nssdk/.../localmodel/entry/NsUnits.kt`, `GlucoseUnit.fromText` in
  `core/data`). Other units, such as `mmol/L`, are mg/dL to it.
- The Nightscout API always gives glucose, temp targets, BG checks and profiles in mg/dL, as Nightscout does, for
  all units of the identity or site.
- Uploads work in all units: AAPS labels them `mg/dl`.

### Requests and responses

- Endpoints: `core/nssdk/.../networking/NightscoutApi.kt`. Response handling: `core/nssdk/.../NSAndroidClientImpl.kt`.
- Query keys keep their `$` (`date$gt`, not `date%24gt`).
- A v3 read is `{"result": …}`.
- A create, patch or delete response has `identifier`, `isDeduplication`, `deduplicatedIdentifier` and
  `lastModified` at the top level, not only in `result` (`remotemodel/RemoteStatusResponse.kt`,
  `RemoteCreateUpdateResponse`).
- JSON is lenient (`core/nssdk/.../NsSdkJson.kt`): AAPS ignores unknown keys, reads a quoted number as a number, and
  skips an unknown `eventType`.
- **Caution:** Do not give a fraction in an `Int` or `Long` field. The full page fails, and AAPS asks for that page
  again without end.

## What AAPS sends

| When | Request | AAPS needs |
| --- | --- | --- |
| A reading or calibration | `POST /api/v3/entries` | 200 or 201, and `identifier`. AAPS sends a 400 "Bad or missing utcOffset field" again with `utcOffset: 0` (`NSAndroidClientImpl.kt:226`) |
| Reading changed / invalidated | `PATCH /api/v3/entries/<id>` without `date` and `utcOffset` / `DELETE /api/v3/entries/<id>` | 2xx, or 404 as done (line 259). Other statuses stop the upload queue until it works |
| A treatment | `POST /api/v3/treatments` | As entries. AAPS logs a 400 and **skips the record permanently**. A status other than 200, 201, 400 or 404 stops the upload, to try again (`NSClientV3Plugin.kt:1079–1091`) |
| Treatment changed / invalidated | `PATCH` / `DELETE /api/v3/treatments/<id>` | As entries |
| Each loop | `POST /api/v3/devicestatus` | 200 or 201 |
| A food | `POST /api/v3/food`. Never an update or delete (`NightscoutApi.kt:216`) | 200 or 201 |
| Profile changed | `POST /api/v3/profile` with `app: AAPS` added | 200 or 201 |
| Client control (4.0) | `GET/POST/PATCH/PUT/DELETE /api/v3/settings[/<id>]` for `aaps`, `aaps-state`, `aaps_clientcontrol_*`; `/api/v2/authorization/roles` and `/subjects` with an admin token | Client pairing and remote commands |

For AAPS 3.4, see [What AAPS does with each status of an upload](#what-aaps-does-with-each-status-of-an-upload).

### Bodies

From `core/nssdk/.../mapper/TreatmentMapper.kt` (`toRemoteTreatment`, line 397) and
`nsclientV3/extensions/*Extension.kt`.

- AAPS leaves nulls out, and sends `false` and `0`. A create sets `app: AAPS`. An update sends `identifier`.
- Each treatment has `date` (ms), `utcOffset` (minutes), `isValid`, `isReadOnly` and `eventType`.
- If AAPS knows them, a treatment also has the pump's `pumpId`, `pumpType`, `pumpSerial` and `endId`.

| Record | `eventType` and fields |
| --- | --- |
| **Bolus** | `Meal Bolus`, `Correction Bolus`: `insulin`, `type` (`NORMAL`, `SMB`, `PRIMING`), `isBasalInsulin` |
| **Carbs** | `Carb Correction`, `Meal Bolus`: `carbs`, `duration` (min), `durationInMilliseconds` |
| **Temp Basal** | `type` (`NORMAL`, `EMULATED_PUMP_SUSPEND`, `PUMP_SUSPEND`, `SUPERBOLUS`, `FAKE_EXTENDED`). See [Temp basal percent](#temp-basal-percent) |
| **Temporary Target** | `targetTop`, `targetBottom` in mg/dL with `units: "mg/dl"`, `reason`, `duration`, `durationInMilliseconds` |
| **Profile Switch** | `profile`, `profileJson` (a JSON string), `originalProfileName`, `originalDuration`, `duration`, `durationInMilliseconds`, `timeshift` (ms), `percentage` (Int) |
| **Effective profile switch** | A `Note` with `profileJson`, `originalProfileName`, `originalCustomizedName`, `originalTimeshift`, `originalPercentage`, `originalDuration`, `originalEnd`. AAPS reads it back as one only with all of them (`TreatmentMapper.kt:198`) |
| **Running mode** | `OpenAPS Offline`: `duration`, `durationInMilliseconds`, `reason`, `mode`, `autoForced`, `reasons`, `originalDuration` |
| **Therapy events** | `Site Change`, `Sensor Change`, `BG Check`, `Note`, `Exercise`, `Announcement`, …: `duration`, `durationInMilliseconds`, `glucose`, `glucoseType`, `units`, `enteredBy`, `location`, `arrow`, `notes` |
| **Bolus Wizard** | `bolusCalculatorResult` (a JSON string), `glucose` |
| **Extended bolus** | `Combo Bolus`: `enteredinsulin`, `relative` (U/hr), `splitNow: 0`, `splitExt: 100`, `isEmulatingTempBasal`. Or a `Temp Basal` with it in `extendedEmulated` |
| **Entries** | `type: "sgv"`, `sgv` (mg/dL), `date`, `device`, `direction`, `noise`, `filtered`, `unfiltered`, `units: "mg/dl"`. Calibration: `type: "mbg"`, `mbg`, `sensorMgdlAtPairing`, `isCalibration: true` |
| **Device status** | `date`, `device` (`openaps://<phone>`), `uploaderBattery`, `isCharging`, `uploader: {}`, `pump.{clock,reservoir,battery,status,extended}`, `openaps.{suggested,enacted,iob}`, `configuration` |

### Temp basal percent

`percent` is the **change** from the basal, in AAPS, Nightscout and Nighttroop.

| Who | What | Source |
| --- | --- | --- |
| AAPS sends | `rate`: always absolute, U/hr | `TB.toNSTemporaryBasal`, `nsclientV3/extensions/TemporaryBasalExtension.kt:27–44` (`convertedToAbsolute`, line 34) |
| AAPS sends, set in U/hr | Also `absolute` | Line 36 |
| AAPS sends, set as a percent of the basal (Dana, Combo, Insight pumps) | `percent = rate - 100`, no `absolute`. 50% is `percent: -50`, 120% is `percent: 20`, a zero temp is `percent: -100` | Line 37. Comments: `NSTemporaryBasal.kt:32` "when sending to NS (rate - 100)", `RemoteTreatment.kt:61` "Eventual basal change in percent" |
| AAPS sends | No `isAbsolute` (not a `RemoteTreatment` field) | |
| AAPS reads | `isAbsolute = absolute != null`, `rate = absolute ?: percent + 100`. `absolute` has priority. A percent alone is a change | `RemoteTreatment.toTreatment`, `TreatmentMapper.kt:167–196` |
| AAPS 3.4 v1 sends | `rate` (absolute) and `absolute`, or `percent: rate - 100` | `TB.toJson`, `plugins/sync/src/main/kotlin/app/aaps/plugins/sync/nsclient/extensions/TemporaryBasalExtension.kt:23–26` |
| AAPS 3.4 v1 reads | `absolute`, else `percent + 100` | `temporaryBasalFromJson`, lines 54–62 |

Nighttroop:

- Keeps `rate` (U/hr), and a `multiplier` of `1 + percent / 100` (0.5 for -50) for each percent from -100 up.
- Keeps the rate AAPS sent, which followers read first, as `absolute`.
- If there is no rate, uses the profile basal at the start × multiplier, as Nightscout does.
- If there is no percent, calculates it the same way.
- Returns `rate`, `absolute`, and the same `percent` if it has one.

## What AAPS reads

| When | Request | AAPS reads or needs |
| --- | --- | --- |
| Each sync, first | `GET /api/v3/status` | `version`, `apiVersion`, `srvDate`, `storage.{storage,version}`, `apiPermissions` (`RemoteStatusResponse`): six collections, each a string of `c`, `r`, `u`, `d`. A master uploads only if all are `crud`. A client needs read on all, and create and update on `settings` (`localmodel/ApiPermissions.kt`, `NSClientV3Plugin.kt:534`) |
| Status not full | `GET /api/v2/authorization/debug/check/api:settings:create` and `…:update` | 200 yes, 401 or 403 no. Other statuses fail the status (`NSAndroidClientImpl.kt:119`) |
| Each sync | `GET /api/v3/lastModified` | `collections.{devicestatus,entries,profile,treatments,foods,settings}` as numbers (`remotemodel/LastModified.kt`). `foods`, not Nightscout's `food`, so always 0 |
| Entries, first load | `GET /api/v3/entries?sort=date&date$gt=<ms>&limit=500`: from 100 days ago (`NSClientV3Plugin.kt:185,232`), then from the newest `date`. No other filter, so pages of 500, the oldest first | `type` (must be `sgv`), `sgv`, `date`, `identifier`, `direction`, `utcOffset`, `isValid`, `srvModified` (`mapper/SvgMapper.kt`) |
| Entries, later loads | `GET /api/v3/entries/history/<ms>?limit=500`, from the last `ETag` | The same. `isValid: false` is a deletion. The `ETag` `W/"<ms>"`, read by position (`NsHttpResponse.kt:58`), is the next `<ms>`. AAPS stops when the ETag does not change (`workers/LoadBgRunner.kt`) |
| Treatments, first load | `GET /api/v3/treatments?sort=created_at&created_at$gt=<ISO>&limit=500` | See [Bodies](#bodies) |
| Treatments, later loads | `GET /api/v3/treatments/history/<ms>?limit=500` | As entries, with the `ETag` |
| Master: the newest device status | `GET /api/v3/devicestatus/history/<now-7min>?limit=500` | `srvModified`, `date`, `device`, `uploaderBattery` (Int), `isCharging`, `pump.{clock,reservoir,battery.percent (Int),status.status,extended}`, `openaps.{suggested,enacted,iob}` (`remotemodel/RemoteDeviceStatus.kt`) |
| Client: all of the last 48 hours | The same, paged from the newest `srvModified` (`workers/LoadDeviceStatusRunner.kt`) | AAPS skips pump data without `pump.clock` (`nsclientV3/data/NSDeviceStatusHandler.kt:225`) |
| Foods | `GET /api/v3/food?limit=1000` | Only `type` `food`; `carbs`, `gi`, `energy`, `protein`, `fat` as Int (`remotemodel/RemoteFood.kt`, `mapper/FoodMapper.kt`) |
| Profiles, first load | `GET /api/v3/profile?sort$desc=date&limit=1` | The store as JSON: `defaultProfile`, `startDate`, `store`, `srvModified` (`workers/LoadProfileStoreRunner.kt`) |
| Profiles, later loads | `GET /api/v3/profile/history/<ms>?limit=10` | **The last** in the list, as the newest |

## Socket.IO

NSClient v3 uses socket.io-client-java 2.1.2 (`EIO=4`) when "Use websockets" is on. It connects to two namespaces of
the site URL (`nsclientV3/ws/SocketNsConnection.kt:136–170`).

**`/storage`**:

1. On connect, AAPS emits `subscribe` `{"accessToken": <token>, "collections": ["devicestatus", "entries",
   "profile", "treatments", "foods", "settings"]}`.
2. AAPS reads `success` from the ack (`nsclientV3/ws/NsConnectHandler.kt:53–73`).
3. AAPS listens for `create` and `update` (`colName`, `doc`, `doc.srvModified`), and `delete` (`colName`,
   `identifier`) (`nsclientV3/ws/NsFrameHandler.kt:88–223`). It drops a frame without `doc.srvModified`.
4. AAPS acts on treatments, entries, device statuses, profiles, foods (as `foods`) and settings.

**`/alarm`**, if alarm or announcement notifications are on:

1. AAPS emits `subscribe` `{"accessToken": <token>}`.
2. AAPS listens for `announcement`, `alarm`, `urgent_alarm`, `clear_alarm`: `level`, `group`, `title`, `message`,
   `eventName` (`nsclientV3/NSAlarmObject.kt`).
3. AAPS acks a snoozed alarm with `emit("ack", level, group, silenceMillis)`
   (`jvmSharedMain/.../ws/SocketIoNsSocket.kt:51`).

## NSClient v3 in AAPS 3.4

From tag `3.4.2.6`: `core/nssdk/src/main/kotlin/app/aaps/core/nssdk/` and
`plugins/sync/src/main/kotlin/app/aaps/plugins/sync/nsclientV3/`. The requests and bodies are those above, with these
differences:

- AAPS reads JSON with Gson. An unknown `eventType` is null, and AAPS skips its treatment.
- A fraction in an `Int` or `Long` field fails the page, as in 4.0.
- There is no `GET /api/v2/authorization/debug/check/...`. A master uploads only if all six `apiPermissions` are
  `crud`.
- `GET /api/v3/devicestatus/history/<now-7min>` has no `limit`.
- The URL: AAPS makes it lowercase, removes `https://` and a `/` at the end, and calls `https://<host>/api/`
  (`NSClientV3Plugin.setClient`). The sockets are `<url>/storage` and `<url>/alarm`.
- The token must have 17 characters or more.
- **Connect to websockets** and **Receive profile store** are on by default. Each other **Receive** switch is off.
- AAPS uploads each therapy event. A type that Nightscout does not have (for example `Battery Empty`) has
  `eventType` `<none>`, which Nighttroop keeps.

### What AAPS does with each status of an upload

`NSClientV3Plugin.dbOperation*` and `NSAndroidClientImpl`:

| Status | AAPS |
| --- | --- |
| 200, 201 | Keeps `identifier` as the record's Nightscout id. Goes to the next record |
| 400, for a reading, a treatment or a food | Logs `FAIL` and goes to the next record. **The record is not sent again** |
| 400, for a device status or a profile store | Stops the upload of that kind. The same one is sent again at each upload, and no newer one goes |
| 404 | For an update or delete: done. Goes to the next record |
| 401, 403 | Gets a new JWT and sends the request again, one time. A 401 or 403 for the token stops the client |
| Other 4xx (413, 429) | Stops the upload. The same record is sent again at the next upload |
| 5xx, no answer | Tries 3 times, 100 ms apart. Then stops the upload, and sends the record again at the next upload |

- A rate limit (429) loses nothing.
- A 400 loses the record on the site. The site's client errors show it.

### What AAPS does when its URL or token changes

`NSClientV3Plugin` (on a preference change) and `DataSyncSelectorV3`:

- AAPS makes a new client and new sockets. It does not clear which records it uploaded, or their Nightscout ids.
- AAPS does not upload a record that has a Nightscout id again, also after **Full synchronization**: "new record
  with existing NS id => must be coming from NS => ignore" (`DataSyncSelectorV3.processChangedBoluses`, and the same
  for each kind).
- Thus AAPS does not upload its history to a new server. Only records made after the change go to it.
- An update or delete of an older record goes to the new server with the id that the old server gave. If the new
  server does not have it, the answer is 404, and AAPS does not send it again.
- A Nighttroop site that copied the old Nightscout with its connector has each record under that id
  (`background/connectors` `TestNightscoutConnectorCopiesAreUpdatedByTheIdentifierAAPSHas`).
- **Full synchronization** first offers to delete AAPS's own records older than 93 days. It then loads the last 100
  days from the server again.

## NSClient v1 (AAPS 3.4 and older)

Socket.IO only, no REST: socket.io-client-java 2.1.2 on the default namespace, only over `https`
(`plugins/sync/src/main/kotlin/app/aaps/plugins/sync/nsclient/services/NSClientService.kt:277–300`).

1. On connect, AAPS emits `authorize` `{"client": "Android_AAPS", "history": 48, "status": true, "from": <newest ms
   it has>, "secret": <SHA1 of the API secret>}` (lines 361–375).
   - Nighttroop finds a token by its SHA1, as for `api-secret`, so a device token works. `aaps_v1.sio` sends the
     token's SHA1.
2. AAPS reads `read`, `write`, `write_treatment` from the ack (`nsclient/acks/NSAuthAck.kt`), and writes only if
   permitted.
3. AAPS listens (lines 286–290, 466–580) for `announcement`, `alarm`, `urgent_alarm`, `clear_alarm`, and
   `dataUpdate`: `status`, `profiles` (the last is the newest), `treatments` (`action` `update` or `remove`),
   `devicestatus`, `food`, `mbgs`, `cals`, `sgvs`, `delta`.
   - If the status `versionNum` is less than 150000 (15.0.0), AAPS shows "Unsupported Nightscout version"
     (`nsclient/data/NSSettingsStatusImpl.kt:152`).
4. AAPS writes with `dbAdd` `{collection, data}`, and reads `_id` from the first item of the ack array
   (`nsclient/acks/NSAddAck.kt`).
5. AAPS writes with `dbUpdate` `{collection, _id, data}`, and reads `result: "success"`
   (`nsclient/acks/NSUpdateAck.kt`).
6. AAPS acks alarms with `ack`, as in v3 (line 630).

## Limits

- `pumpId` comes back as a string. AAPS reads it into its `Long` all the same.
- AAPS ignores `programmed`, which Nighttroop adds to a bolus for Loop (`ignoreUnknownKeys`,
  `core/nssdk/.../NsSdkJson.kt`).
- `created_at$gt` is the treatment time, as in Nightscout. `srvCreated$gt` is when it arrived.

## Status on Nighttroop

Unless a row says otherwise, Nighttroop keeps each field and returns it as sent.

| Interaction | Nighttroop | Test |
| --- | --- | --- |
| **Authentication** | | |
| JWT from `/api/v2/authorization/request/<token>`; 401 without one or for a bad token | Works | `auth_v3.http` |
| `/api/v3/status` fields | Works | `auth_v3.http` |
| Nightscout `version` (AAPS shows it), in v3 `status` and `version`, and v1 status `version` and `versionNum` | Works: `15.0.9` and `150009` in all. `apiVersion` is `3.0.4` in all | `server_version.http` |
| `/api/v3/status` permissions of a read only token | Works: the real permissions | `auth_v3.http` `read_status` |
| `/api/v2/authorization/debug/check/<permission>` | Works | `auth_v3.http` |
| `/api/v3/lastModified` | Works | `auth_v3.http`, `sync_v3.http` |
| **Entries and paging** | | |
| Create, duplicate, search by date, history with `ETag`, patch, delete, deletion in history | Works | `sync_v3.http` |
| `filtered` and `unfiltered` of 0, sent with every reading | Not kept (0 is no raw signal) and left out. AAPS does not read them | `flow_v3.http` |
| AAPS's reading uploaded again by another app or identity (an xDrip+ follower) | Same as Nightscout: the copy overwrites AAPS's reading (whole `sgv`, `Flat`, the follower's device). The fields it does not send are kept | `xdrip/follower_echo.http` |
| Calibrations (`isCalibration`, `sensorMgdlAtPairing`) | Works: kept with the mbg. A follower reads a calibration as one | `sync_v3.http` |
| Entries and treatments of an identity in mmol/L | Works: always mg/dL | `units/*.http` |
| First loads over 500 documents | Works: sorted by date, the oldest first | `first_load_paging.http` |
| A treatment's `glucose` (a Bolus Wizard or Carb Correction with no `glucoseType`, a Question with `Sensor`, a BG Check) | Works: kept as the treatment's glucose (`reading_type` `treatment`), not an entry, as on Nightscout. The treatment keeps its `glucose`. AAPS with NSClient as its BG source loops on an entry, and stores an `mbg` as a calibration | `treatment_glucose.http`, `aaps_storage_treatment_glucose.sio` |
| History over 500 documents, and profile history's newest | Works: the oldest `srvModified` first | `history_paging.http` |
| History after a v1 delete by type (`DELETE /api/v1/entries/sgv`) of more than 500 entries | Works: each entry is deleted on its own, as a delete by a query is, so a page of 500 is not all one `srvModified` | `delete_type_history_test.go` |
| **Treatments** | | |
| Bolus and SMB `type`, carbs, temp target, profile switch, BG check, delete in history | Works | `sync_v3.http`, `flow_v3.http` |
| A treatment with both insulin and carbs, such as a Meal Bolus from xDrip+ or the careportal (`RemoteTreatment.toTreatment` makes one record, insulin first) | Same as Nightscout: one document. AAPS reads only its insulin | `careportal_download.http` |
| Finger sticks from xDrip+ (an `mbg` entry only; AAPS reads only `sgv` entries and takes finger sticks from BG Check treatments) | Same as Nightscout: the `mbg` is only an entry. API v3 searches, history and the storage socket give it with the entries, not the treatments, so AAPS does not get it. A careportal BG Check is a treatment | `finger_sticks.http`, `aaps_storage_finger_stick.sio` |
| Bolus Wizard bolus and carbs: two Meal Boluses at the same `date` | Works: two treatments, each with its own identifier. The bolus keeps its insulin (Nightscout replaces it with the carbs). A delete of the carbs deletes only them | `wizard_dedup_v3.http` |
| Bolus `icfg` and `isBasalInsulin` (without them, AAPS uses its settings' insulin and a bolus is not basal: `BolusExtension.kt` `NSBolus.toBolus`) | Works. Nighttroop summaries and reports count a basal insulin bolus as basal, not as a bolus | `sync_v3.http` |
| Profile switch and effective profile switch `profileJson` `iCfg` (AAPSClient reads the insulin from it: `pureProfileFromJson`) | Works: returned from the switch's `icfg`, or kept from the `profileJson` when there is no `icfg` | `profile_switch_icfg.http` |
| Bolus Wizard `bolusCalculatorResult` (AAPS restores the record from it, or drops the record: `TreatmentMapper.kt:270`) | Works: returned exactly as sent. Left out if not JSON or over 4096 characters | `bolus_wizard.http` |
| Bolus Wizard with no BG (`glucose` 0) | Works: kept without a glucose reading. The site's client errors show the glucose left out | `bolus_wizard.http` |
| BG check with `glucoseType` `Manual` (a finger stick typed in, `TE.MeterType.MANUAL`) | Works: kept as a finger stick, and `Manual` returned | `bg_check_manual.http` |
| Profile Switch from the site, the careportal or T1D Carer (`timeshift` in hours) | Works: API v3 and the storage socket give it in ms, as AAPS reads it. A site switch of under an hour is given as 0 | `profile_switch_timeshift.http` |
| `units` as AAPS writes them | Works: a device added for AAPS writes `mg/dl`. Another device writes units as it first sent them, `mg/dl` once AAPS uploads | `bolus_wizard.http` |
| Temp basal at, over or under 100% (any `percent` from -100), and its update | Works: kept as a multiplier | `sync_v3.http`, `treatments/temp_basal_percent.http` |
| Temp basal on a percent pump (`percent` and `rate`, no `absolute`) across a profile switch end or a basal schedule block | Works: kept as a percent, not as its rate at its start. The summary and daily dose use its percent of the scheduled basal each minute, as AAPS does. Returned with `percent` and `rate` at its start, and no `absolute` or `temp`, so AAPS reads it as a percent. An update of its `duration` keeps it a percent | `percent_pump_temp_basal.http` |
| Temp basal `type` (for example `PUMP_SUSPEND`) | Works: a follower shows a suspended pump | `sync_v3.http` |
| Profile switch and effective profile switch `original*` | Works: a follower reads an effective profile switch as one, not a Note | `sync_v3.http` |
| Running mode `mode`, `autoForced`, `reasons`, `originalDuration` | Works: a follower reads its mode, not UNKNOWN. An empty `reasons` is left out | `sync_v3.http` |
| Running mode older than `RETENTION_HOT_DAYS` days (a packaged day) | Works: made with its `mode`, `autoForced`, `reasons` and `originalDuration`. The newest with no end, and one not over, stay rows | `packaged_entries_test.go` |
| `durationInMilliseconds` of a temp target ended early, extended carbs, therapy events | Works if within a minute of `duration`. A temp target ended early ends to the millisecond | `duration_ms.http` |
| `eventType` `SettingsExport` | Kept as a Note | `settings_export.http` |
| Careportal or T1D Carer profile switch (`profile`, no `profileJson`) | Works: returned with no `profileJson`, so AAPS switches to its own profile of that name. The site summary, reports and a percent temp basal read the profile of that name in the profile store, with its `timeshift` and `percentage` | `careportal_profile_switch.http`, `aaps_storage.sio`, `summary_switch_by_name.http` |
| Treatment download (`RemoteTreatment.timestamp` is a Long) | Works: API v3 and the storage socket give no `timestamp`. AAPS drops a page with the ISO date that API v1 gives Loop | `careportal_download.http`, `aaps_storage.sio` |
| Treatment deleted offline, uploaded as a create with `isValid` false (`DataSyncSelectorV3`) | Works: kept deleted, sent as a delete | `created_deleted.http`, `aaps_storage.sio` |
| Delete of a treatment that a follower already deleted | Works: 200, as Nightscout returns | `delete_again.http`, `sync_v3.http` |
| Read of a deleted entry, treatment or device status (`GET /api/v3/<collection>/<id>`) | Works: 410, as Nightscout returns. 404 only when it was never kept or is deleted permanently | `v3/read_deleted.http`, `created_deleted.http` |
| Treatment or profile store without `enteredBy` (Meal Bolus, Carb Correction, Profile Switch, profile) | Works: `enteredBy` is its `app`, `AAPS` | `entered_by.http`, `loop/profile.http` |
| Extended bolus (`Combo Bolus` with `enteredinsulin` and no `insulin`; `TreatmentMapper.kt` reads `insulin` first) | Works. See [Extended bolus](#extended-bolus) | `combo_bolus.http`, `extended_emulated.http`, `summary_extended_bolus.bdd` |
| `glucose` and `glucoseType` on a Question, therapy event, Exercise or Carb Correction | Works: kept | `glucose_event_types.http` |
| Temp basal or extended bolus ended by a patch with `endId` (the pump's id of the record that ended it) | Works: `endId` kept and returned, as `pumpId` is | `temp_basal_end_id.http` |
| Treatment ended early (`duration` 0, `durationInMilliseconds` 43491); `RemoteTreatment.duration` is a Long | Works: API v3 and the storage socket give whole minutes. The fraction is kept for Loop | `duration_ms.http`, `aaps_storage.sio` |
| Temp target or temp basal ended early (`PATCH` of `duration` 2 and `durationInMilliseconds` 120750) | Works: API v1 gives the nearest whole minutes, 2, not 2.0125 | `duration_v1_whole.http` |
| A treatment's `protein`, `fat`, `preBolus` or `percentage` with a fraction, from the site or a careportal (each an `Int` in `RemoteTreatment`) | Works: API v3 and the storage socket give whole numbers | `int_fields.http` |
| A temp target, carbs or insulin added on one of the site's data pages | Not a Nightscout treatment until it is in an event group, so AAPS does not get it. One added as an event group is | `go_live_34.http` |
| `eventType` `Mbg`, `Temporary Target Cancel`, `Temp Basal Start`, `Temp Basal End` | Refused (400). AAPS has the names, and makes no record of these types itself | None |
| **Device status, food and profiles** | | |
| Device status: create, history with `srvModified` | Works | `sync_v3.http`, `flow_v3.http` |
| Device status `openaps` over 1 day old, in the client's 48 hours | As sent, without `predBGs` in `suggested` and `enacted`, and with the same `srvModified` | `loopfollow/devicestatus_day.http` |
| Device statuses over 1 hour old, in the client's 48 hours | Each device keeps its newest status in each 10 minutes (`utils/thin`). Thus a client that loads its 48 hours gets 1 status in each 10 minutes for the part over 1 hour old. Statuses it already has are not changed | `data/db` `TestThinningOldDeviceReports` |
| Device status `pump.clock`, `pump.status`, `pump.extended` | Works on each device's newest status with a pump: the pump object comes back as sent (the master reads only the newest). On older statuses the pump is made again from its columns: `clock`, `reservoir`, `battery.percent`, `manufacturer`, `model`, `pumpID`, `suspended` and `bolusing`, without `status` or `extended`. `pump.clock` is kept, so a client does not skip their pump data | `sync_v3.http`, `data/db` `TestThinningClearsOldPumps` |
| Food: create | Works | `sync_v3.http` |
| Food: read | Works: `type` `food`, `portion`, `utcOffset`, `unit`, `gi`, `hidden`, `hideafteruse` and `position` | `sync_v3.http`, `food_portion.http`, `utc_offset.http` |
| Profile store: create, newest, history | Works | `sync_v3.http`, `flow_v3.http`, `history_paging.http` |
| Profile store read back: the `units` of each profile in `store` (`pureProfileFromJson`: only `mmol` is mmol/L) | Works: `mmol` or `mg/dl`. AAPS reads `mmol/L` as mg/dL | `go_live_34.http`, `settings/units_labels.http` |
| Profile store read back: `created_at` | Works: to the millisecond, so AAPS does not load its own upload as "edited in NS" | `go_live_34.http` |
| **Socket.IO and client control** | | |
| `/storage` subscribe, `create`, `update`, `delete` | Works | `aaps_storage.sio`, `storage.sio` |
| `/alarm` subscribe, alarms, `clear_alarm`, `ack` | Works | `alarm.sio`, `aaps_alarm.sio` |
| `/alarm` `announcement` | Works | `aaps_alarm.sio` |
| `/alarm` `announcement` added on the site | Works: its notification's notes are the message | `aaps_alarm.sio` |
| Client control: `settings` documents | Kept as sent, shared by the site's identities. Keys up to 128 characters, for `aaps_clientcontrol_<kind>_<client UUID>` | `running_config.http` |
| Client control: v2 roles and subjects (QR pairing) | Works: a subject is a device that reads everything and writes only `settings`, as the `aaps-client` role says. Its `accessToken` is in the subjects for 10 minutes after it is added | `qr_pairing.http` |
| T1D Carer's carbs, temp target and profile switch, on `/storage` | Works | `aaps_carer.sio` |
| v1 `authorize` with the SHA1 of the secret | Works | `aaps_v1.sio` |
| v1 `authorize` payload, `dataUpdate`, `dbAdd`, `dbUpdate` | Works | `aaps_v1.sio`, `db_writes.sio` |

### Extended bolus

- An AAPS `Combo Bolus` is kept as a dose of 0 at once and an extended dose over its duration.
- It is returned as `enteredinsulin` with no `insulin`, `splitNow` 0, `splitExt` 100 and `relative`, so AAPSClient
  does not drop it.
- A careportal Combo Bolus keeps its `insulin` as the dose at once, and the rest of `enteredinsulin` as extended.
  Thus AAPS takes only the part given at once as a bolus.
- The total daily dose counts the extended dose over its duration.
- A Temp Basal's `extendedEmulated` is kept and returned as sent. Thus AAPSClient reads an emulated extended bolus
  as one, not as a temp basal.
- A Combo Bolus's `isEmulatingTempBasal` is not kept: AAPS sends it false, and reads none as false.
- The summary shows the extended part, as "1 U over 1 h".
