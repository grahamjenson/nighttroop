# AAPS (AndroidAPS)

AAPS is an Android closed loop app. This page is for NSClient v3 in AAPS 3.4, and gives what differs in AAPS 4.0 and
in NSClient v1.

- Checked against [nightscout/AndroidAPS](https://github.com/nightscout/AndroidAPS) at tag `3.4.2.6` (NSClient v3
  and v1) and tag `4.0.0` (commit `f77abd9`; NSClient v3 only).
- Tests: `tests/api/nightscout/aaps/*.http` and `tests/socket/nightscout/aaps_*.sio`. `aaps/go_live_34.http` is the
  full sequence of an AAPS 3.4 phone on a new site.
- A real AAPS phone on the production server is not tested. See [Go live](../go_live.md).

## Set up

1. For a master (the phone with the pump), add a device for AAPS. It is always the PWD Phone, and can write.
2. For a follower (AAPSClient), add a device as Other. A read only token is sufficient.
3. In AAPS, select NSClient v3 and set the URL to the site's Nightscout host.
4. Set the token to the device's Nightscout token. It must have 17 characters or more.
5. With NSClient v1, put the token in the API secret field.

**Connect to websockets** and **Receive profile store** are on by default. Each other **Receive** switch is off.

## Differences and limits

| What | Result | Test |
| --- | --- | --- |
| Nighttroop refuses (400) a reading, treatment or food | AAPS does not send it again: the record is lost on the site. The site's client errors show it. See [Upload statuses](#upload-statuses) | `go_live_34.http` |
| The URL or token of AAPS changes | AAPS does not upload its history to the new server. See [URL or token change](#url-or-token-change) | `background/connectors` `TestNightscoutConnectorCopiesAreUpdatedByTheIdentifierAAPSHas` |
| A temp target, carbs or insulin added on one of the site's data pages | AAPS does not get it. It is not a Nightscout treatment until it is in an event group | `go_live_34.http` |
| `eventType` `Mbg`, `Temporary Target Cancel`, `Temp Basal Start`, `Temp Basal End` | Refused (400). AAPS has the names, but makes no record of these types | None |
| A finger stick from xDrip+ (an `mbg` entry) | AAPS does not get it, as on Nightscout: AAPS reads finger sticks only from BG Check treatments | `finger_sticks.http`, `aaps_storage_finger_stick.sio` |
| A treatment with insulin and carbs (xDrip+, careportal) | AAPS reads only its insulin, as on Nightscout | `careportal_download.http` |
| Another app uploads AAPS's reading again (an xDrip+ follower) | The copy overwrites AAPS's reading, as on Nightscout | `xdrip/follower_echo.http` |
| Device statuses over 1 hour old | One for each device in each 10 minutes. See [Device status](#device-status) | `data/db` `TestThinningOldDeviceReports` |

More differences from Nightscout are in [What Nighttroop does](#what-nighttroop-does).

## Authentication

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

- AAPS sends `Date: <ms>` (Nighttroop ignores it) and `Authorization: Bearer <jwt>` on each request.
- On a 401 or 403, AAPS gets a JWT and sends the request again, one time.
- The JWT request has no `Authorization` header. Its response needs `token`, `iat` and `exp`.
- If the JWT request gets a 401 or 403, AAPS shows "invalid access token" and stops.
- AAPS calls `https://<host>/api/`: it makes the URL lowercase, and removes `https://` and a `/` at the end.

## Formats

- AAPS reads `sgv` as mg/dL and ignores `units`. It knows only `mg/dl` and `mmol`: each other spelling, such as
  `mmol/L`, is mg/dL to it.
- The Nightscout API always gives glucose, temp targets, BG checks and profiles in mg/dL, for all units of the
  identity or site.
- A device added for AAPS writes `units` as `mg/dl`. Another device writes units as it first sent them.
- Query keys keep their `$` (`date$gt`).
- A read is `{"result": …}`. A create, patch or delete response has `identifier`, `isDeduplication`,
  `deduplicatedIdentifier` and `lastModified` at the top level.
- AAPS ignores unknown keys (such as `programmed`, which Nighttroop adds to a bolus for Loop), and skips a
  treatment with an unknown `eventType`.
- **Caution:** Do not give a fraction in an `Int` or `Long` field. The page fails, and AAPS asks for it again
  without end. Nighttroop gives whole numbers on API v3 and the storage socket for `duration`, `protein`, `fat`,
  `preBolus` and `percentage`, and gives no `timestamp` (`int_fields.http`, `duration_ms.http`).

## What AAPS sends

| When | Request |
| --- | --- |
| A reading or calibration | `POST /api/v3/entries` |
| A treatment | `POST /api/v3/treatments` |
| A record changed / invalidated | `PATCH` (without `date` and `utcOffset`) / `DELETE /api/v3/<collection>/<id>` |
| Each loop | `POST /api/v3/devicestatus` |
| A food | `POST /api/v3/food`. Never an update or delete |
| Profile changed | `POST /api/v3/profile` with `app: AAPS` |

AAPS sends a 400 "Bad or missing utcOffset field" again with `utcOffset: 0`.

### Upload statuses

| Status | AAPS |
| --- | --- |
| 200, 201 | Keeps `identifier` as the record's Nightscout id |
| 400, for a reading, treatment or food | Logs `FAIL`. **The record is not sent again** |
| 400, for a device status or profile store | Stops the upload of that kind. It sends the same one again at each upload, and no newer one goes |
| 404 | For an update or delete: done |
| 401, 403 | Gets a new JWT and sends the request again, one time. A 401 or 403 for the token stops the client |
| Other 4xx (413, 429) | Stops the upload. It sends the same record again at the next upload. A rate limit loses nothing |
| 5xx, no answer | Tries 3 times, 100 ms apart. Then as other 4xx |

### Bodies

- AAPS leaves nulls out, and sends `false` and `0`. A create sets `app: AAPS`. An update sends `identifier`.
- Each treatment has `date` (ms), `utcOffset` (minutes), `isValid`, `isReadOnly` and `eventType`, and the pump's
  `pumpId`, `pumpType`, `pumpSerial` and `endId` if known.
- Event types: `Meal Bolus`, `Correction Bolus`, `Carb Correction`, `Temp Basal`, `Temporary Target`,
  `Profile Switch`, `OpenAPS Offline` (running mode), `Bolus Wizard`, `Combo Bolus` (extended bolus), `Note`, and
  therapy events such as `Site Change`, `Sensor Change`, `BG Check`, `Exercise`, `Announcement`.
- A therapy event type that Nightscout does not have (for example `Battery Empty`) has `eventType` `<none>`, which
  Nighttroop keeps.
- An effective profile switch is a `Note` with `profileJson`, `originalProfileName`, `originalCustomizedName`,
  `originalTimeshift`, `originalPercentage`, `originalDuration` and `originalEnd`. AAPS reads it back as one only
  with all of them.
- A reading has `units: "mg/dl"`. A calibration is an `mbg` with `isCalibration: true` and `sensorMgdlAtPairing`.
- `go_live_34.http` and `sync_v3.http` have each body with all its fields.

### Temp basal percent

`percent` is the **change** from the basal, in AAPS, Nightscout and Nighttroop.

- AAPS always sends `rate`, absolute, in U/hr. For a temp basal set in U/hr, it also sends `absolute`.
- For one set as a percent of the basal (Dana, Combo, Insight pumps), AAPS sends `percent = rate - 100` and no
  `absolute`: 50% is `-50`, 120% is `20`, a zero temp is `-100`.
- AAPS reads `absolute` first. If there is none, the rate is `percent + 100`. NSClient v1 does the same.
- Nighttroop keeps `rate`, and a `multiplier` of `1 + percent / 100` for each percent from -100 up. It returns
  `rate`, `absolute`, and the same `percent` if it has one (`sync_v3.http`, `treatments/temp_basal_percent.http`).
- If a value is not there, Nighttroop uses the profile basal at the start × multiplier, as Nightscout does.

## What AAPS reads

| When | Request | What AAPS needs |
| --- | --- | --- |
| Each sync, first | `GET /api/v3/status` | `apiPermissions`: six collections, each a string of `c`, `r`, `u`, `d`. A master uploads only if all are `crud` |
| Each sync | `GET /api/v3/lastModified` | `collections` as numbers. AAPS reads `foods`, not Nightscout's `food`, so it is always 0 |
| Entries, first load | `GET /api/v3/entries?sort=date&date$gt=<ms>&limit=500`, from 100 days ago, then from the newest `date` | Only `type` `sgv` |
| Entries, later loads | `GET /api/v3/entries/history/<ms>?limit=500`, from the last `ETag` | `isValid: false` is a deletion. The `ETag` `W/"<ms>"` is the next `<ms>`. AAPS stops when it does not change |
| Treatments | `GET /api/v3/treatments?sort=created_at&created_at$gt=<ISO>&limit=500`, then `/history/<ms>?limit=500` | As entries |
| Master: the newest device status | `GET /api/v3/devicestatus/history/<now-7min>` | `uploaderBattery` and `pump.battery.percent` as Int |
| Client: the last 48 hours | The same, paged from the newest `srvModified` | AAPS skips pump data without `pump.clock` |
| Foods | `GET /api/v3/food?limit=1000` | Only `type` `food`; `carbs`, `gi`, `energy`, `protein`, `fat` as Int |
| Profiles | `GET /api/v3/profile?sort$desc=date&limit=1`, then `/history/<ms>?limit=10` | In a history list, **the last** is the newest. Only `units` `mmol` is mmol/L |

`created_at$gt` is the treatment time, as in Nightscout. `srvCreated$gt` is when it arrived.

## Socket.IO

AAPS uses socket.io-client-java 2.1.2 (`EIO=4`), on `<url>/storage` and `<url>/alarm`.

| Namespace | AAPS emits | AAPS listens for |
| --- | --- | --- |
| `/storage` | `subscribe` `{"accessToken": <token>, "collections": ["devicestatus", "entries", "profile", "treatments", "foods", "settings"]}`. It reads `success` from the ack | `create` and `update` (`colName`, `doc`; it drops a frame without `doc.srvModified`), `delete` (`colName`, `identifier`) |
| `/alarm`, if alarm or announcement notifications are on | `subscribe` `{"accessToken": <token>}`. For a snoozed alarm, `ack` with `level`, `group`, `silenceMillis` | `announcement`, `alarm`, `urgent_alarm`, `clear_alarm`: `level`, `group`, `title`, `message`, `eventName` |

The socket sends the token, not the JWT.

## URL or token change

- AAPS makes a new client and new sockets. It does not clear which records it uploaded, or their Nightscout ids.
- AAPS does not upload a record that has a Nightscout id again, also after **Full synchronization**. Thus only
  records made after the change go to the new server.
- An update or delete of an older record goes to the new server with the id that the old server gave. If the new
  server does not have it, the answer is 404, and AAPS does not send it again.
- A Nighttroop site that copied the old Nightscout with its connector has each record under that id.
- **Full synchronization** first offers to delete AAPS's own records older than 93 days. It then loads the last 100
  days from the server again.

## AAPS 4.0

NSClient v3 in AAPS 4.0 is the same as in 3.4, with these differences:

- If the status does not give full permissions, AAPS asks `GET /api/v2/authorization/debug/check/api:settings:create`
  and `…:update`. 200 is yes, 401 or 403 is no. Other statuses fail the status.
- A client needs read on all collections, and create and update on `settings`.
- `GET /api/v3/devicestatus/history/<now-7min>` has `?limit=500`.
- AAPS reads a quoted number as a number.
- Client control: `GET/POST/PATCH/PUT/DELETE /api/v3/settings[/<id>]` for `aaps`, `aaps-state` and
  `aaps_clientcontrol_*`, and `/api/v2/authorization/roles` and `/subjects` with an admin token, for client pairing
  and remote commands.
- AAPS 4.0 has no NSClient v1.

## NSClient v1 (AAPS 3.4 and older)

Socket.IO only, on the default namespace, only over `https`. Use NSClient v3: the go-live tests are for it.

- AAPS emits `authorize` with `"secret": <SHA1 of the API secret>`, `"client": "Android_AAPS"`, `"history": 48`,
  `"status": true` and `"from": <newest ms it has>`. Nighttroop finds a device token by its SHA1.
- AAPS reads `read`, `write`, `write_treatment` from the ack, and writes only if permitted.
- AAPS listens for the alarm events, and `dataUpdate`. In `profiles`, the last is the newest.
- AAPS writes with `dbAdd` (it reads `_id` from the first item of the ack array) and `dbUpdate` (it reads
  `result: "success"`).
- If the status `versionNum` is less than 150000 (15.0.0), AAPS shows "Unsupported Nightscout version". Nighttroop
  gives `version` `15.0.9`, `versionNum` `150009` and `apiVersion` `3.0.4` (`server_version.http`).
- Tests: `aaps_v1.sio`, `db_writes.sio`.

## What Nighttroop does

Unless a row says otherwise, Nighttroop keeps each field and returns it as sent, as Nightscout does.

**Works as on Nightscout**, with its tests:

- Authentication, `status`, permissions of a read only token, `lastModified`: `auth_v3.http`.
- Entries, treatments, device status, food and profile store (create, duplicate, search, history with `ETag`, patch,
  delete, calibrations, each field of [Bodies](#bodies)): `sync_v3.http`, `flow_v3.http`,
  `glucose_event_types.http`, `temp_basal_end_id.http`, `food_portion.http`, `utc_offset.http`.
- Pages of over 500, the oldest first: `first_load_paging.http`, `history_paging.http`.
- An identity in mmol/L gets mg/dL: `units/*.http`.
- A second delete of a treatment is a 200: `delete_again.http`. A read of a deleted document is a 410, and a 404
  only when it was never kept or is deleted permanently: `v3/read_deleted.http`, `created_deleted.http`.
- `/storage` and `/alarm`: `aaps_storage.sio`, `storage.sio`, `alarm.sio`, `aaps_alarm.sio`. T1D Carer's writes on
  `/storage`: `aaps_carer.sio`.

**Specific behaviour:**

| Interaction | Nighttroop | Test |
| --- | --- | --- |
| `filtered` and `unfiltered` of 0, sent with each reading | Not kept, and left out. AAPS does not read them | `flow_v3.http` |
| A treatment's `glucose` (Bolus Wizard, Carb Correction, Question, BG Check) | Kept as the treatment's glucose (`reading_type` `treatment`), not an entry. AAPS with NSClient as its BG source loops on an entry | `treatment_glucose.http`, `aaps_storage_treatment_glucose.sio` |
| A v1 delete by type (`DELETE /api/v1/entries/sgv`) of more than 500 entries | Each entry is deleted on its own, so a history page of 500 is not all one `srvModified` | `delete_type_history_test.go` |
| Bolus Wizard bolus and carbs: two Meal Boluses at the same `date` | Two treatments, each with its own identifier. Nightscout replaces the insulin with the carbs | `wizard_dedup_v3.http` |
| A bolus with `isBasalInsulin` | Summaries and reports count it as basal | `sync_v3.http` |
| `profileJson` `iCfg` of a profile switch | Returned from the switch's `icfg`, or kept from the `profileJson` | `profile_switch_icfg.http` |
| `bolusCalculatorResult` | Returned exactly as sent. Left out if not JSON or over 4096 characters | `bolus_wizard.http` |
| Bolus Wizard with `glucose` 0 | Kept without a glucose reading. The site's client errors show it | `bolus_wizard.http` |
| BG check with `glucoseType` `Manual` | Kept as a finger stick, and `Manual` returned | `bg_check_manual.http` |
| Profile Switch from the site, the careportal or T1D Carer | `timeshift` in ms on API v3 and the storage socket (a site switch of under an hour is 0). No `profileJson`, so AAPS switches to its own profile of that name | `profile_switch_timeshift.http`, `careportal_profile_switch.http`, `aaps_storage.sio`, `summary_switch_by_name.http` |
| Temp basal on a percent pump (`percent` and `rate`, no `absolute`) | Kept as a percent. Returned with `percent` and `rate` at its start, and no `absolute` or `temp` | `percent_pump_temp_basal.http` |
| Running mode older than `RETENTION_HOT_DAYS` days | Made again with its `mode`, `autoForced`, `reasons` and `originalDuration`. An empty `reasons` is left out | `packaged_entries_test.go` |
| `durationInMilliseconds` | Kept if within a minute of `duration`. A temp target ended early ends to the millisecond. API v1 gives the nearest whole minutes | `duration_ms.http`, `duration_v1_whole.http` |
| `eventType` `SettingsExport` | Kept as a Note | `settings_export.http` |
| A create with `isValid` false (a treatment deleted offline) | Kept deleted, sent as a delete | `created_deleted.http`, `aaps_storage.sio` |
| A treatment or profile store without `enteredBy` | `enteredBy` is its `app`, `AAPS` | `entered_by.http`, `loop/profile.http` |
| Extended bolus (`Combo Bolus`) | Returned as `enteredinsulin` with no `insulin`, `splitNow` 0, `splitExt` 100 and `relative`. `isEmulatingTempBasal` is not kept. A careportal Combo Bolus keeps its `insulin` as the dose at once | `combo_bolus.http`, `extended_emulated.http`, `summary_extended_bolus.bdd` |
| `pumpId` | Returned as a string. AAPS reads it into its `Long` | `sync_v3.http` |
| Profile store read back | `units` of each profile are `mmol` or `mg/dl`. `created_at` is to the millisecond | `go_live_34.http`, `settings/units_labels.http` |
| `/alarm` `announcement` added on the site | Its notification's notes are the message | `aaps_alarm.sio` |
| Client control `settings` documents | Kept as sent, shared by the site's identities. Keys up to 128 characters | `running_config.http` |
| Client control QR pairing (v2 roles and subjects) | A subject is a device that reads everything and writes only `settings`. Its `accessToken` is in the subjects for 10 minutes after it is added | `qr_pairing.http` |

### Device status

| Age of the status | Nighttroop | Test |
| --- | --- | --- |
| Each device's newest status with a pump | The pump object comes back as sent | `sync_v3.http` |
| Older | The pump is made again from `clock`, `reservoir`, `battery.percent`, `manufacturer`, `model`, `pumpID`, `suspended` and `bolusing`, without `status` or `extended` | `data/db` `TestThinningClearsOldPumps` |
| Over 1 hour | Each device keeps its newest status in each 10 minutes. Statuses a client already has are not changed | `data/db` `TestThinningOldDeviceReports` |
| Over 1 day | `openaps` has no `predBGs` in `suggested` and `enacted`. The `srvModified` is the same | `loopfollow/devicestatus_day.http` |
