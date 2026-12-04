# Alarms

How the server checks alarms and sends pushes, and the states of one alarm. The code comments point to these
sections.

- `utils/alarms` decides. It does no I/O. `background/check_alarms` reads, keeps and sends.
- An alarm is active while its SugarQL rule is true of the series of the site ([docs/sugarql.md](sugarql.md)).
- Each identity has its own alarms and its own state. The state is in the `alarms` table of the live DB.

## Check

From a new reading to the kept state:

```mermaid
flowchart TD
    change["Event: GlucoseReading or DeviceReport"] --> pending["Add the site to pending"]
    pending --> check["Checker.Check, each 5 s"]
    snoozed["Sites with a snoozed alerting alarm"] --> check
    all["Each 60 s: sites with alarms on or kept"] --> check
    check --> site["checkSite, for each site"]
    site --> kept["loadKept: state from live DB"]
    kept --> on["alarmsToCheck: settings of each identity"]
    on --> series["siteseries.Last: one series"]
    series --> decide["alarms.Check, for each identity"]
    decide --> keep["keep: write changed state"]
    keep --> publish["publishChange"]
    decide --> push["push: the notifications"]
    check --> sweep["sweep, after the first check of a site"]
```

| Node | File and function |
| --- | --- |
| Event, pending | `background/check_alarms/checker.go`: `NewChecker` (`Events.SubscribeAll`) |
| Checker.Check | `checker.go`: `SetupCron`, `Check`. One check runs at a time (`checkLock`). |
| Sites with a snoozed alerting alarm | Query `SnoozedAlertingSiteIDs` (`data/sql/livedb/queries/alarms.sql`) |
| Sites with alarms on or kept | Queries `GetSiteIDsWithAlarms` (`data/sql/controldb/queries/sites.sql`) and `AlarmSiteIDs` (live DB) |
| checkSite, loadKept, alarmsToCheck | `checker.go`. `utils/alarms/settings.go`: `FromSettings` |
| siteseries.Last | `utils/siteseries/siteseries.go`: `Last`. The series is 240 minutes long (`seriesLength`). |
| alarms.Check | `utils/alarms/alarms.go`: `Check`, `IsActive` |
| keep | `checker.go`: `keep`. Queries `UpsertAlarm`, `DeleteAlarm` |
| publishChange | `checker.go`: `publishChange`, `record`, `closeAlarmEvents` |
| push | `background/check_alarms/push.go`: `push`, `pushAlarm` |
| sweep | `checker.go`: `sweep` |

- `alarmsToCheck` reads the settings of the site one time, then the settings of each enabled identity over them.
- An identity that turned each alarm off, but has kept state, gets one more check with no alarms. That check clears
  its state.
- `forget` deletes the kept state of an identity that is not checked, such as one that is disabled or deleted.
- `checkSite` publishes an `Alarm` event if the check has a notification, or if the alerting alarms changed.

### What a change writes

| Change | Event to the page streams | Logs DB | `alarm_events` of the site |
| --- | --- | --- | --- |
| Not active to active | `Created` | `AlarmCreatedEvent` | A new open event, with the rule and its values |
| Active to not active | `Deleted` | `AlarmDeletedEvent` | The open event gets its end time |
| Starts or stops alerting, while active | `Updated` | None | None |

### Sweep

The server empties the live DB when it stops. Thus an alarm that was active then has an open event with no end.

- `sweep` runs at the first check of a site after a start, and at the first check after a check that failed.
- It closes, at the time now, each open event whose alarm is not active in the live DB since the start of the event.
- The event records that the cleanup closed it.

### Push

```mermaid
flowchart TD
    notes["Notifications of one check"] --> go["Goroutine: check does not wait"]
    go --> lock["Lock of the site"]
    lock --> regs["Registrations of the identity"]
    regs --> app{"App shows alarms, and has a credential?"}
    app -- "No" --> skip["Skip, no record"]
    app -- "Yes" --> limit{"Within the push limit of the site?"}
    limit -- "Yes" --> send["push.Send"]
    limit -- "No" --> refused["errPushLimit"]
    send --> record["RecordAlarmEvent: pushed"]
    refused --> record
```

| Node | File and function |
| --- | --- |
| Goroutine, lock of the site | `background/check_alarms/push.go`: `push` (`pushing.Go`, `pushLocks`, `pushTimeout`) |
| Registrations, app, credential | `push.go`: `pushAlarm`. `utils/consts`: `AlarmPushApps`. `utils/push/send.go`: `CredentialFor` |
| Push limit | `utils/httputils/rates.go`: `SiteTestPushWithinRateLimit` |
| push.Send | `utils/push/send.go`: `Send` |
| RecordAlarmEvent | `data/db/alarm_events.go`: `RecordAlarmEvent` |

- The lock keeps the pushes of a site in the sequence of its checks. Thus "cleared" does not arrive before "started".
- The sends of one check have 20 seconds, including the wait for the lock. After that time they fail.
- A push that fails is logged and recorded with its error. The server does not send it again.
- An alarm push takes from the push limit only while more than half of its burst is free. The other half stays for
  other pushes, such as the remote commands of Loop.
- Each push of one alarm, while it stays active, has the same collapse ID. On the device, a repeat replaces the start.

## States

The states of one alarm type of one identity.

```mermaid
stateDiagram-v2
    [*] --> NotActive
    NotActive --> Alerting: Rule true, not snoozed, not quieted
    NotActive --> ActiveSilent: Rule true, snoozed or quieted
    ActiveSilent --> Alerting: Snooze ends, louder alarm not active
    Alerting --> ActiveSilent: Snoozed, or louder alarm active
    Alerting --> Alerting: Repeat after RepeatMs
    Alerting --> NotActive: Rule false
    ActiveSilent --> NotActive: Rule false
```

| State | In code |
| --- | --- |
| NotActive | `AlarmState.ActiveSince == 0`. The alarm is not in `Result.Active`. |
| ActiveSilent | In `Result.Active`, not in `Result.Alerting` |
| Alerting | In `Result.Alerting`: `now >= SnoozedUntil` and the `QuietedBy` alarm is not active |

All of this is in `utils/alarms/alarms.go`: `Check`.

### Notifications

| Notification | When |
| --- | --- |
| `Started` | The alarm is alerting, `RepeatMs` or more passed since `NotifiedAt`, and it did not notify since it became active |
| `Repeated` | The alarm is alerting, `RepeatMs` or more passed since `NotifiedAt`, and it did notify since it became active |
| `Cleared` | The rule becomes false, and the alarm did notify since it became active |

- `RepeatMs` is 5 minutes for the urgent low and the urgent high, 30 minutes for the device battery, and 15 minutes
  for the others.
- `NotifiedAt` stays after the alarm stops. An alarm that stops and starts again in less than `RepeatMs` alerts, but
  sends no `Started` until `RepeatMs` passed.
- An alarm that was silent for all its active time sends no `Cleared`.

### Quiet

| Alarm | Quieted by (`QuietedBy`) |
| --- | --- |
| `low` | `urgent_low` |
| `predicted_low` | `low` |
| `high` | `urgent_high` |
| The others | None |

- The louder alarm quiets only if it is turned on and its rule is true. Its own snooze does not matter: a louder
  alarm that is active and snoozed still quiets.
- The quiet is one level only. An active `urgent_low` does not quiet `predicted_low` directly.
- `QuietPeriods` gives the quiet times of history with the same rule, for the Summary page. It does not know snoozes.

### Snooze

| Fact | Where |
| --- | --- |
| A snooze is `SnoozedUntil` of one alarm type of one identity. | `AlarmState`, live DB `alarms.snoozed_until` |
| The banner button (`DELETE /data/alarms/{type}`) snoozes that type for 30 minutes. | `server/siteapi/sitecollections/sitedata/alarms.go`: `DeleteRow`, `snoozeFor` |
| A Nightscout ack snoozes each type of its group up to its level. The default is 30 minutes, the maximum 24 hours. | `server/nightscoutapi/nsutils/alarms.go`: `SnoozeAlarms`. `alarms.MaxSnooze` |
| Only `SnoozeAlarm` writes a snooze. The checker does not change it. | `data/sql/livedb/queries/alarms.sql`: `SnoozeAlarm`, `UpsertAlarm` |
| The snooze ends when `now >= SnoozedUntil`. No other change ends it. | `alarms.go`: `Check` |
| The next 5 second check stops the alert for the other clients of the identity. | `checker.go`: `Check` (`SnoozedAlertingSiteIDs`) |

- A snooze stays if the alarm stops and starts again. The alarm does not alert until the snooze ends.
- A louder alarm does not end the snooze of a quieter alarm. Each type has its own `SnoozedUntil`: a snoozed `low`
  stays snoozed when `urgent_low` becomes active, and `urgent_low` alerts if it is not snoozed.
- `Check` keeps the state of an alarm that is not active only while its snooze, or its repeat time, continues.
