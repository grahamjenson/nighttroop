# T1D Carer

T1D Carer is a follower app. It shows a person's glucose, and can add carbs, temp targets and profile switches.

- Checked against [grahamjenson/carer](https://github.com/grahamjenson/carer), `main` at `748d239` (2026-11-25).
- T1D Carer uses only API v3 and the JWT request of API v2. It does not use Socket.IO or the site API.
- Tests: `tests/api/nightscout/carer/flow.http` and `tests/socket/nightscout/aaps_carer.sio`.
- A real T1D Carer phone on the production server is not tested. See [Go live](../go_live.md).

## Set up

1. On Users & Devices, add a device for T1D Carer. The role is Caregiver. The device's own units are mg/dL.
2. If the follower must not add carbs, temp targets or profile switches, use a Read device.
3. In T1D Carer, open **Settings**, then **Services**, then **Nightscout**.
4. Paste the link from the device's setup steps in **Set NightScout URL with Token**.
5. Tap **Save**.

- The link is `<Nightscout URL>?token=<Nightscout token>`. T1D Carer has one box for the two.
- **Save** asks for a JWT. If the answer is not 200 in 3 seconds, T1D Carer shows why and saves nothing.

## Differences and limits

| What | Result | Test |
| --- | --- | --- |
| Push | **Not possible yet.** T1D Carer `main` has no push code, and does not register with Nighttroop. Its alarms sound only while the app is open. See [Alarms and push](#alarms-and-push) | `carer/flow.http`, `background/check_alarms/push_test.go` (Nighttroop's side only) |
| A treatment changed or deleted more than 10 minutes after its `created_at` | Not seen by T1D Carer `main`, as on Nightscout: it reads by date. Pull requests 7 and 9 of T1D Carer read `/api/v3/<collection>/history/<srvModified>?limit=1000`, which works | `carer/flow.http` |
| A build before `372156b` | It gets a new JWT one hour after `exp`. Thus its first request of each hour gets a 401, and the next request works | |
| A Caregiver device adds or deletes a reading | 403 | `carer/flow.http`, `settings/identities_caregiver.http` |
| A 500 from the server | T1D Carer does not show it | |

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

- The JWT request has `token=` in the path. It needs a 200 with `token` and `exp` (seconds).
- Each request has `Authorization: bearer <jwt>`, with a lowercase `bearer`.
- On a 401, T1D Carer shows an error and gets a new JWT before the next request.
- T1D Carer shows each status that is not 200, 201 or 500 as an error with its `message`.

## What T1D Carer sends

Each is a `POST /api/v3/treatments` that needs a 200 or 201. AAPS gets each in its history and on its storage
socket.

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
| Start, and readings changed | `GET /api/v3/entries?sort$desc=date&date$gte=<ms>&limit=576`, from 24 hours ago, then from 10 minutes before the `lastModified` time | `identifier`, `sgv` (mg/dL, not 0), `date` |
| Start, and treatments changed | `GET /api/v3/treatments?sort$desc=created_at&created_at$gte=<ISO>&limit=500`, from the same times | See the next table |
| Start | `GET /api/v3/treatments?sort$desc=date&eventType$eq=<type>&limit=1` for `Profile Switch`, `Sensor Change` and `Insulin Change` | The newest of each, of any age |
| Start, and device status changed | `GET /api/v3/devicestatus?sort$desc=date&limit=1` | `uploaderBattery`, `isCharging`, `pump.reservoir`, `openaps.iob.{iob,basaliob}`, `openaps.suggested.COB` |
| Start, and profile changed | `GET /api/v3/profile?sort$desc=date&limit=1` | `identifier`, `date`, `defaultProfile`, and each profile in `store` |

| `eventType` | Fields T1D Carer needs |
| --- | --- |
| `Meal Bolus`, `Correction Bolus` | `insulin`, `carbs`, `type` (`SMB` is an automatic bolus) |
| `Carb Correction` | `carbs` |
| `Temp Basal` | `absolute` or `rate`, `duration` or `durationInMilliseconds` |
| `Temporary Target` | `targetBottom`, `targetTop`, `units` (only `mmol` is mmol/L), a duration |
| `Profile Switch` | `originalDuration`, `originalProfileName`, `percentage`, `profileJson`: all four, or it is ignored |
| `Note` | `originalDuration`, `originalProfileName`, `originalPercentage`, `profileJson`: an AAPS effective profile switch |
| `Sensor Change`, `Insulin Change` | `date` |

**Profile units:** T1D Carer reads the `units` of each profile in the `store`. Only `mmol` is mmol/L. Nighttroop
gives a profile in the units it was uploaded in, with `units` as `mmol` or `mg/dl` (`settings/units_labels.http`).

## Alarms and push

- T1D Carer makes its alarms itself, from the readings it gets.
- Nighttroop is ready for a build that registers: app `t1dcarer`, bundle ID `nz.t1d.carer`, with the same JWT, at
  `POST /settings/push-registrations` on the site's host. The registration, test push, alarm push and cleared push
  work on Nighttroop. See REQUIREMENTS.md, "Push registrations" and "Alarm pushes".

## What Nighttroop does

Each request and field above works as on Nightscout (`carer/flow.http`, `aaps_carer.sio`): the JWT and a 401 for a
bad token, `lastModified`, readings, treatments by `created_at$gte`, the newest by `eventType$eq`, the newest device
status, the profile store, and the three writes from a Caregiver device.

The setup steps on Users & Devices give one link to paste (`site/identity_device_clients.bdd`).
