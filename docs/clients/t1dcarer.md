# T1D Carer

## Overview

T1D Carer is a follower app. It shows a person's glucose, and can add carbs, temp targets and profile switches.

- Source: [grahamjenson/carer](https://github.com/grahamjenson/carer), `main` at `748d239` (2026-11-25).
  - `nsclient/` is `lib/nsclient/`. `updaters/` is `lib/services/collection_updaters/`.
- T1D Carer uses only API v3 and the JWT request of API v2. It does not use Socket.IO or the site API.
- Tests: `tests/api/nightscout/carer/flow.http` and `tests/socket/nightscout/aaps_carer.sio`.

## Set up

1. On Users & Devices, add a device for T1D Carer. The role is Caregiver. The device's own units are mg/dL.
2. If the follower must not add carbs, temp targets or profile switches, use a Read device.
3. In T1D Carer, open **Settings**, then **Services**, then **Nightscout**.
4. Paste the link from the device's setup steps in **Set NightScout URL with Token**.
5. Tap **Save**.

- The link is `<Nightscout URL>?token=<Nightscout token>`. T1D Carer has one box for both, and takes the token from
  the `token` query parameter (`lib/services/settings/secure_settings.dart`).
- **Save** asks for a JWT. If the answer is not 200 in 3 seconds, T1D Carer shows why and saves nothing.

## Authentication

```mermaid
sequenceDiagram
    participant C as T1D Carer
    participant N as Nighttroop
    C->>N: GET /api/v2/authorization/request/token=TOKEN
    N-->>C: 200 token, exp
    loop Each 5 seconds
        C->>N: GET /api/v3/lastModified, bearer JWT
        N-->>C: collections
        opt A collection time changed
            C->>N: GET /api/v3/COLLECTION
            N-->>C: result
        end
    end
    Note over C,N: 5 minutes before exp, or after a 401
    C->>N: GET /api/v2/authorization/request/token=TOKEN
    N-->>C: 200 new token, exp
```

1. T1D Carer gets a JWT from `GET /api/v2/authorization/request/token=<token>`, with `token=` in the path.
2. It needs a 200 with `token` and `exp` (seconds). It gets a new JWT 5 minutes before `exp`.
3. It sends each request with `Authorization: bearer <jwt>`, with a lowercase `bearer`.
4. On a 401, it shows an error and gets a new JWT before the next request.
5. It does not show a 500. It shows each other status that is not 200 or 201 as an error with its `message`.

## What T1D Carer sends

Each is a `POST /api/v3/treatments` that needs a 200 or 201.

| Action | Body |
| --- | --- |
| Add carbs | `{eventType: "Carb Correction", carbs, date, mills, app: "carer"}` |
| Add a temp target | `{eventType: "Temporary Target", reason, targetBottom, targetTop, units: "mg/dl", duration, durationInMilliseconds, date, mills, app: "carer"}` |
| Switch profile | `{eventType: "Profile Switch", profile, percentage, timeshift: 0, date, mills, app: "carer"}`, with `duration` and `durationInMilliseconds` if it has an end |

## What T1D Carer reads

T1D Carer reads a collection only when its time in `lastModified` changes.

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

## Limits

- T1D Carer `main` reads by date, as on Nightscout. See the last rows of [Status on Nighttroop](#status-on-nighttroop).
- A build before `372156b` gets a new JWT one hour after `exp`. Thus its first request of each hour gets a 401, and
  the next request works.

## Status on Nighttroop

| Interaction | Nighttroop | Test |
| --- | --- | --- |
| JWT with `token=` in the path; 401 for a bad token | Works | `carer/flow.http` |
| Lowercase `bearer` | Works | `carer/flow.http` |
| `lastModified` | Works | `carer/flow.http` |
| Readings of the last day, and from 10 minutes before the last change | Works | `carer/flow.http` |
| Treatments by `created_at$gte` with an ISO date, the newest first | Works | `carer/flow.http` |
| Newest `Profile Switch`, `Sensor Change`, `Insulin Change` by `eventType$eq` | Works | `carer/flow.http` |
| Newest device status: battery, reservoir, IOB, COB | Works | `carer/flow.http` |
| Profile store | Works: the `units` of each profile are `mmol` or `mg/dl`. See [Profile units](#profile-units) | `carer/flow.http`, `settings/units_labels.http` |
| Carbs, temp target and profile switch from a Caregiver device | Works. AAPS gets each in its history and on its storage socket | `carer/flow.http`, `aaps_carer.sio` |
| A Caregiver device cannot add or delete a reading | Works: 403 | `carer/flow.http`, `settings/identities_caregiver.http` |
| Setup steps on Users & Devices | Works: one link to paste, as the app's one box takes | `site/identity_device_clients.bdd` |
| A treatment changed or deleted more than 10 minutes after its `created_at` | Not seen by T1D Carer `main`, as on Nightscout. Pull requests 7 and 9 of T1D Carer read `/api/v3/<collection>/history/<srvModified>?limit=1000`, which works | `carer/flow.http` |
| Push registration, test push, alarm push and cleared push for app `t1dcarer` | Works on Nighttroop. T1D Carer does not register yet | `carer/flow.http`, `background/check_alarms/push_test.go` |
