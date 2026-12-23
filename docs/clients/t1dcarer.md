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
| Push | **Not possible yet.** T1D Carer `main` has no remote push code, and does not register with Nighttroop. See [Alarms and push](#alarms-and-push) | `carer/flow.http`, `background/check_alarms/push_test.go` (Nighttroop's side only) |
| A treatment changed or deleted more than 10 minutes after its `created_at` | Not seen by T1D Carer `main`, as on Nightscout: it reads by date. Pull requests 7 and 9 of T1D Carer read `/api/v3/<collection>/history/<srvModified>?limit=1000`, which works | `carer/flow.http` |
| A build before `372156b` | It gets a new JWT one hour after `exp`. Thus its first request of each hour gets a 401, and the next request works | |
| A Caregiver device adds or deletes a reading | 403 | `carer/flow.http`, `settings/identities_caregiver.http` |
| A 500 from the server | T1D Carer does not show it | |

## Authentication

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

T1D Carer at `748d239` makes its alarms itself, from the readings it gets:

| State of the app | What the follower gets |
| --- | --- |
| Open, with the screen on | A sound for each alarm of T1D Carer |
| In the background | A local notification, if the phone lets the app read again. At best, that is each 15 minutes |
| Any state | No alarm of Nighttroop. T1D Carer has no remote push code |

Nighttroop sends its alarm pushes only to a registered app. The procedure below is what T1D Carer must do.

### Hosts

| Host | Form | Routes |
| --- | --- | --- |
| Nightscout host | `<site>.ns.<domain>` | The Nightscout API: the JWT request, `/api/v1`, `/api/v3` |
| Site host | `<site>.<domain>` | `/settings/push-registrations`, `/settings/push-devices`, `/data/alarms` |

- T1D Carer is given the Nightscout host only. To get the site host, remove the `.ns` label.
- A site route on the Nightscout host returns 404.

### Register for pushes

This procedure is for the developer of the app.

1. iOS: add the capabilities **Push Notifications** and **Time Sensitive Notifications**.
2. iOS: ask Apple for the critical alerts entitlement.
3. iOS: request the `criticalAlert` authorization with the notification authorization.
4. Android: make the channel `alarms_critical`, with the maximum importance and an alarm sound.
5. Android: make the channel `alarms`, with high importance.
6. Android 13 and later: request the notification permission.
7. Get a JWT: `GET https://<site>.ns.<domain>/api/v2/authorization/request/token=<Nightscout token>`.
8. Get the device token from APNs, or the registration token from Firebase.
9. Send `POST https://<site>.<domain>/settings/push-registrations` with the body below.
10. Make sure that the answer is 201. Keep `result.id`.
11. Do steps 7 to 10 again each time the app starts, and each time the push token changes.
12. When the follower signs out, send `DELETE /settings/push-registrations/{id}`.

**Warning:** Without the critical alerts entitlement, silent mode and a Focus stop the sound of an urgent low. Apple
must approve the entitlement.

- The JWT answer is `{token, exp}`. The JWT is valid for 1 hour.
- Each request to the site host has `Authorization: Bearer <jwt>` and `Accept: application/json`.
- The body is JSON:
  `{"app": "t1dcarer", "provider": "apns", "bundle_id": "nz.t1d.carer", "production": true, "token": "<token>"}`

| Field | Value |
| --- | --- |
| `app` | `t1dcarer` |
| `provider` | `apns` on iOS, `fcm` on Android |
| `bundle_id` | `nz.t1d.carer` |
| `production` | `false` for a debug build, `true` for TestFlight and the App Store. With the wrong value, Apple answers `BadDeviceToken` |
| `token` with `apns` | The APNs device token: 64 to 256 hex characters |
| `token` with `fcm` | The Firebase registration token: 32 to 1024 characters of `A-Z`, `a-z`, `0-9`, `_`, `:` and `-` |

- A registration is for the identity of the device. A token that is registered again is updated.
- An identity has at most 10 registrations. One more is refused (400), as is a bad token or an unknown app.
- Nighttroop keeps the token encrypted, and never returns it.

### Registration routes

All are on the site host.

| Request | Result |
| --- | --- |
| `POST /settings/push-registrations` | 201 with the registration and its `id` |
| `GET /settings/push-registrations` | The registrations of the identity, each with `last_pushed_at` and `last_error` |
| `GET /settings/push-devices` | The same. An admin gets all the registrations of the site |
| `DELETE /settings/push-registrations/{id}` | 200. The pushes to that token stop |
| `POST /settings/push-registrations/{id}/test` | 200, and a usual notification on the phone. It is not a critical alert |

A test push with no Push Credential for the app returns 400, with a `message` that says to add one. If Apple or
Firebase says that the token is gone, the API returns 410 and deletes the registration.

### Set up the site

The admin of each site does this procedure. See also [Go live](../go_live.md#alarms).

1. Open **Settings**, **Push Credentials**, and add a Push Credential for the app `t1dcarer`.
2. Give an APNs key (team ID, key ID, the `.p8` file) or a Firebase service account.
3. Open **Settings**, **Alarms**, and turn on each alarm. Each alarm is off until this is done.

- **Not possible yet:** one Push Credential for all sites. Each site has its own.
- The device can turn on an alarm for its own identity:
  `POST https://<site>.<domain>/settings/identity` with `{"alarm_urgent_low_enabled": "true"}`.

### What a push has

The names in the column "After the push payload change" are fixed. That change is not in Nighttroop yet.

| Part | Today | After the push payload change |
| --- | --- | --- |
| Title and body | `aps.alert` (iOS), `notification` (Android): `title`, `body` | The same |
| Alarm fields | None | `alarm_type` (for example `urgent_low`), `kind` (`started`, `repeated` or `cleared`) and `site`: custom fields on iOS, in `data` on Android |
| iOS category | None | `aps.category` is `NIGHTTROOP_ALARM` |
| iOS, critical alarm | `interruption-level` `critical`, with a critical sound | The same |
| iOS, other alarm | No `interruption-level`, sound `default` | `interruption-level` `time-sensitive` |
| iOS, `cleared` | No `interruption-level`, sound `default` | `interruption-level` `passive`, no sound |
| Android, critical alarm | `android.priority` `HIGH`, `notification_priority` `PRIORITY_MAX`, `default_sound` | `channel_id` `alarms_critical`, priority high |
| Android, other alarm | No priority and no channel | `channel_id` `alarms`, and `android.priority` `HIGH` |
| Collapse ID | `apns-collapse-id` (iOS), `android.collapse_key` and the notification `tag` (Android) | The same |
| Expiry | `apns-expiration` (iOS), `android.ttl` (Android) | The same |

- The critical alarms are urgent low, urgent high, low and predicted low, when they are `started` or `repeated`.
- One alarm has one collapse ID from its start to its clear. Thus a `repeated` or `cleared` push replaces the
  notification before it.
- A `started` or `repeated` push expires after 7 minutes for urgent low and urgent high, 32 minutes for device
  battery, and 17 minutes for the others. A `cleared` push expires after 1 hour.
- The body has the glucose in the units of the identity. For a device added as T1D Carer, it has the units of the site.

### Snooze from the phone

| Request | Result |
| --- | --- |
| `GET https://<site>.<domain>/data/alarms` | Each alarm that is not inactive: `id`, `alerting`, `snoozed_until` |
| `DELETE https://<site>.<domain>/data/alarms/{alarm_type}` | 200. The alarm is snoozed for 30 minutes, at once |
| `GET https://<site>.ns.<domain>/api/v1/notifications/ack?level=2&group=default&time=<ms>` | `OK`. Each alerting alarm of the group, at or below the level, is snoozed for `time` |

- A snooze is for the identity of the device only. The other identities of the site still get the alarm.
- For the no data alarm, the group of the ack is `Time Ago`. Level 1 is warn, and level 2 is urgent.
- An ack does not snooze an alarm that is not alerting. With no `time`, the snooze is 30 minutes. The most is 24 hours.

### Two sets of alarms

- A registered phone gets the alarms of Nighttroop and the alarms of T1D Carer.
- Each set has its own thresholds and its own snoozes.
- Recommendation: when the app is registered, the app stops its own background notifications. The pushes of
  Nighttroop are then the only background alarms.

## What Nighttroop does

Each request and field above works as on Nightscout (`carer/flow.http`, `aaps_carer.sio`): the JWT and a 401 for a
bad token, `lastModified`, readings, treatments by `created_at$gte`, the newest by `eventType$eq`, the newest device
status, the profile store, and the three writes from a Caregiver device.

The setup steps on Users & Devices give one link to paste (`site/identity_device_clients.bdd`).
