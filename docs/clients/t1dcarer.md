# T1D Carer and Nighttroop

## Overview

How T1D Carer uses the Nightscout API, and the Nighttroop status of each interaction.

- Source: [grahamjenson/carer](https://github.com/grahamjenson/carer), `main` at `748d239` (2026-11-25).
- `nsclient/` is `lib/nsclient/`. `updaters/` is `lib/services/collection_updaters/`.
- Tests: `tests/api/nightscout/carer/flow.http` and `tests/socket/nightscout/aaps_carer.sio`.
- T1D Carer uses only API v3 and the JWT request of API v2. It does not use Socket.IO or the site API.

## Set up

1. On Users & Devices, add a device for T1D Carer. The role is Caregiver. The device's own units are mg/dL.
2. In T1D Carer, open **Settings**, then **Services**, then **Nightscout**.
3. Paste the link from the device's setup steps in **Set NightScout URL with Token**, and tap **Save**.
   - The link is `<Nightscout URL>?token=<Nightscout token>`. T1D Carer has one box for both, and takes the token
     from the `token` query parameter (`lib/services/settings/secure_settings.dart`).
   - **Save** asks for a JWT. If the answer is not 200 in 3 seconds, T1D Carer shows why and saves nothing.
4. Use a Read device if the follower must not add carbs, temp targets or profile switches.

## Authentication

1. T1D Carer gets a JWT from `GET /api/v2/authorization/request/token=<token>`, with `token=` in the path.
2. It needs a 200 with `token` and `exp` (seconds). It gets a new JWT 5 minutes before `exp`.
3. It sends each request with `Authorization: bearer <jwt>`, with a lowercase `bearer`.
4. On a 401, it shows an error and gets a new JWT before the next request.
5. A 500 is not shown. Each other status that is not 200 or 201 is shown as an error with its `message`.

- A build before `372156b` gets a new JWT one hour after `exp`. Thus its first request of each hour gets a 401, and
  the next request works.

## Requests

T1D Carer asks for `lastModified` each 5 seconds. It reads a collection only when its time in `lastModified` changes.

| When | Request | T1D Carer reads |
| --- | --- | --- |
| Each 5 seconds | `GET /api/v3/lastModified` | `result.collections.{entries,treatments,devicestatus,profile}` |
| Start: readings | `GET /api/v3/entries?sort$desc=date&date$gte=<24 hours ago, ms>&limit=576` | `identifier`, `sgv` (mg/dL, not 0), `date` |
| Readings changed | The same, from 10 minutes before the `lastModified` time | The same |
| Start: treatments | `GET /api/v3/treatments?sort$desc=created_at&created_at$gte=<24 hours ago, ISO>&limit=500` | See [Treatments](#treatments) |
| Treatments changed | The same, from 10 minutes before the `lastModified` time | The same |
| Start | `GET /api/v3/treatments?sort$desc=date&eventType$eq=<type>&limit=1` for `Profile Switch`, `Sensor Change` and `Insulin Change` | The newest of each, of any age |
| Start, and device status changed | `GET /api/v3/devicestatus?sort$desc=date&limit=1` | `uploaderBattery`, `isCharging`, `pump.reservoir`, `openaps.iob.{iob,basaliob}`, `openaps.suggested.COB` |
| Start, and profile changed | `GET /api/v3/profile?sort$desc=date&limit=1` | `identifier`, `date`, `defaultProfile`, and each profile in `store` |
| Add carbs | `POST /api/v3/treatments` `{eventType: "Carb Correction", carbs, date, mills, app: "carer"}` | 200 or 201 |
| Add a temp target | `POST /api/v3/treatments` `{eventType: "Temporary Target", reason, targetBottom, targetTop, units: "mg/dl", duration, durationInMilliseconds, date, mills, app: "carer"}` | 200 or 201 |
| Switch profile | `POST /api/v3/treatments` `{eventType: "Profile Switch", profile, percentage, timeshift: 0, date, mills, app: "carer"}`, with `duration` and `durationInMilliseconds` if it has an end | 200 or 201 |

### Treatments

| `eventType` | Fields T1D Carer needs |
| --- | --- |
| `Meal Bolus`, `Correction Bolus` | `insulin`, `carbs`, `type` (`SMB` is an automatic bolus) |
| `Carb Correction` | `carbs` |
| `Temp Basal` | `absolute` or `rate`, `duration` or `durationInMilliseconds` |
| `Temporary Target` | `targetBottom`, `targetTop`, `units` (only `mmol` is mmol/L), a duration |
| `Profile Switch` | `originalDuration`, `originalProfileName`, `percentage`, `profileJson`: all four, or it is ignored |
| `Note` | `originalDuration`, `originalProfileName`, `originalPercentage`, `profileJson`: an AAPS effective profile switch |
| `Sensor Change`, `Insulin Change` | `date` |

### Profile units

- T1D Carer reads the `units` of each profile in the `store`. Only `mmol` is mmol/L. Each other spelling is mg/dL.
- Nighttroop gives a profile in the units it was uploaded in, with `units` as `mmol` or `mg/dl`.

## Alarms and push

- T1D Carer makes its alarms itself, from the readings it gets. They sound while the app is open.
- T1D Carer `main` has no push code. It does not register with Nighttroop, and Nighttroop sends it no push.
- Nighttroop is ready for a build that registers: app `t1dcarer`, bundle ID `nz.t1d.carer`, with the same JWT, at
  `POST /settings/push-registrations` on the site's host. See REQUIREMENTS.md, "Push registrations" and "Alarm pushes".

## Status on Nighttroop

| Interaction | Status | Test |
| --- | --- | --- |
| JWT with `token=` in the path; 401 for a bad token | Works | `carer/flow.http` |
| Lowercase `bearer` | Works | `carer/flow.http` |
| `lastModified` | Works | `carer/flow.http` |
| Readings of the last day, and from 10 minutes before the last change | Works | `carer/flow.http` |
| Treatments by `created_at$gte` with an ISO date, the newest first | Works | `carer/flow.http` |
| Newest `Profile Switch`, `Sensor Change`, `Insulin Change` by `eventType$eq` | Works | `carer/flow.http` |
| Newest device status: battery, reservoir, IOB, COB | Works | `carer/flow.http` |
| Profile store | Fixed: the `units` of each profile are `mmol` or `mg/dl` (were `mmol/L`, so T1D Carer read targets of 5 mmol/L as 5 mg/dL) | `carer/flow.http`, `settings/units_labels.http` |
| Carbs, temp target and profile switch from a Caregiver device | Works. AAPS gets each in its history and on its storage socket | `carer/flow.http`, `aaps_carer.sio` |
| A Caregiver device cannot add or delete a reading | Works: 403 | `carer/flow.http`, `settings/identities_caregiver.http` |
| Setup steps on Users & Devices | Fixed: one link to paste, as the app's one box takes (were a URL and a token for two boxes the app does not have) | `site/identity_device_clients.bdd` |
| A treatment changed or deleted more than 10 minutes after its `created_at` | Not seen by T1D Carer `main`, as on Nightscout: it reads by date. Pull requests 7 and 9 of T1D Carer read `/api/v3/<collection>/history/<srvModified>?limit=1000`, which works | `carer/flow.http` |
| Push registration, test push, alarm push and cleared push for app `t1dcarer` | Works on Nighttroop. T1D Carer does not register yet | `carer/flow.http`, `background/check_alarms/push_test.go` |
