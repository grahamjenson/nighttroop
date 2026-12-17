# Alarms

This page is the design of the alarms. Each alarm of each identity is a state machine. Each snooze of each identity
is a state machine too. The two kinds of machine use the same terms and the same rules.

The code is in `utils/alarms` (the machines, with no I/O), `data/db/alarms.go` (the tables) and
`background/check_alarms` (the checker).

## Terms

| Term | Meaning |
|---|---|
| Rule | The SugarQL condition of an alarm (`docs/sugarql.md`). The alarm is active while its rule is true. |
| Machine | One alarm, or one snooze, of one identity and one alarm type. |
| State | Where a machine is now. A machine is in one state at a time. |
| Transition | A change of state. It closes the open record of the machine and opens a new record. |
| Reason | Why a transition occurred. Each record has the reason it was opened. |
| Side effect | Work that a transition starts after it is committed, such as a push. |

## Machines

### Alarm machine

Each alarm type of each identity has one alarm machine. All alarm types (`alarms.Types`) use the same machine.

| State | Meaning |
|---|---|
| `inactive` | The rule is false, or the alarm is off. |
| `alerting` | The rule is true, and nothing stops the alarm. The identity hears it. |
| `snoozed` | The rule is true, and the identity snoozed the alarm. |
| `quiet` | The rule is true, and a louder alarm is active too (`QuietedBy`). |

The state of an alarm with a true rule is the first that applies: `quiet`, `snoozed`, `alerting`.

| Reason | Transitions |
|---|---|
| `rule` | `inactive` to an active state, and an active state to `inactive`. |
| `off` | An active state to `inactive`, because the alarm or the identity was turned off. |
| `snooze` | Between `alerting` and `snoozed`, when a snooze starts or ends. |
| `louder` | To or from `quiet`, when the louder alarm starts or stops. From `quiet` to `alerting`, the alarm notifies. |
| `repeat` | `alerting` to `alerting`, when the alarm notifies again. |

No other transition is allowed. A machine does not go from a state to the same state, but for `repeat`.

### Snooze machine

Each alarm type of each identity has one snooze machine. A snooze is of one alarm type.

| State | Meaning |
|---|---|
| `awake` | The alarm is not snoozed. |
| `snoozed` | The alarm is snoozed until `until`. |

| Reason | Transitions |
|---|---|
| `site` | To `snoozed`, from the Snooze button of the alarm banner. |
| `nightscout` | To `snoozed`, from a Nightscout ack. |
| `expired` | `snoozed` to `awake`, at `until`. |
| `woken` | `snoozed` to `awake`, because an urgent alarm of the same side started. |

- A new snooze while the alarm is snoozed goes from `snoozed` to `snoozed`. The new snooze replaces the old one.
- A snooze is at most 24 hours (`alarms.MaxSnooze`).
- A site has at most 2000 snooze transitions in 24 hours (`db.MaxSnoozeTransitionsADay`). A snooze over that is
  refused with 429. The alarms DB is not in the size limit of a site.
- One identity has at most 500 of them (`db.MaxIdentitySnoozeTransitionsADay`). A snooze over that is refused with
  429. Thus one identity cannot stop the snoozes of the other identities of the site.
- A snooze from the Snooze button can start while the alarm is `inactive`. Then the alarm starts as `snoozed`.
- A Nightscout ack has a level (1 is warn, 2 is urgent) and a group. It snoozes only the alarms of the group that are
  `alerting` and are at or below the level. Thus an alarm that starts after the ack notifies.

### Wake when urgent

The setting `alarm_wake_urgent_enabled` is off by default. If it is on, an urgent alarm ends the snoozes of its side.

| Side | Urgent alarm | Snoozes that it ends |
|---|---|---|
| Low | `urgent_low` | `urgent_low`, `low`, `predicted_low`, `fast_drop` |
| High | `urgent_high` | `urgent_high`, `high`, `fast_rise` |

- The urgent alarm must be on, and its rule must be true.
- A snooze ends only if it started before the urgent alarm became active. Thus a snooze of the urgent alarm stays.
- The snooze goes to `awake` with the reason `woken`. Then the alarm goes from `snoozed` to `alerting`.

## Pushes

A push is a side effect of a transition of an alarm machine.

| Notification | When |
|---|---|
| `started` | The machine goes to `alerting`, and it did not notify since the alarm became active. |
| `repeated` | The machine goes to `alerting`, and it notified since the alarm became active. |
| `cleared` | The machine goes to `inactive`, and it notified since the alarm became active. |

The rule of the pushes: the last notification of an `alerting` alarm is `started` or `repeated`. It is never
`cleared`.

| The machine goes to `alerting` | Notification | When |
|---|---|---|
| From `inactive` | `started` | Always. The time of the last notification does not delay it. |
| From `snoozed`, and it did not notify since the alarm became active | `started` | Always. |
| From `quiet`, and it did not notify since the alarm became active | `started` | Always. |
| From `quiet`, and it notified since the alarm became active | `repeated` | Always. The louder alarm clears in the same step. |
| From `snoozed`, and it notified since the alarm became active | `repeated` | Only if `RepeatMs` passed since it last notified. |
| From `alerting` (`repeat`) | `repeated` | Only if `RepeatMs` passed since it last notified. |

- If a `repeated` notification must wait, the first check after `RepeatMs` notifies. Then the machine goes from
  `alerting` to `alerting` with the reason `repeat`.
- `RepeatMs` counts from the last `started` or `repeated` notification.
- A machine that is `snoozed` or `quiet` does not notify. Thus an alarm that clears and starts again during its
  snooze is silent until the snooze ends.

What a phone shows and when it sounds:

| Case | Pushes |
|---|---|
| The alarm clears for one reading, then starts again | `cleared` (no sound), then `started` (sound) with a new collapse ID. |
| Glucose stays near the threshold, and goes over and under it | `cleared` and `started` each time. The alarm sounds each time it starts again. |
| The alarm clears, and stays clear | `cleared` (no sound). No more pushes. |
| An urgent low becomes a low | Urgent low `cleared`, then low `started` or `repeated` (sound), in this order. |

- The low and high alarms start again only after the minutes of the alarm with no reading on the other side of the
  threshold. Thus they do not start again more frequently than that.
- The urgent alarms have no such minutes. With one reading each minute that goes over and under the threshold, an
  urgent alarm starts again each 2 minutes.
- A machine that goes to `inactive` with the reason `off` for a disabled or deleted identity does not push.
- An identity with the setting `notifications_enabled` off does not push. The setting is on by default.
- The `started` and `repeated` pushes of urgent low, urgent high, low and predicted low are critical alerts
  (`alarms.Type.Critical`). They sound in silent mode and in a Focus. See REQUIREMENTS "Alarm pushes".
- What each push tells the phone:

  | Push | APNs `aps` | FCM `android.notification` |
  |---|---|---|
  | `started`, `repeated` of a critical alarm | `interruption-level` `critical`, the critical sound | `channel_id` `alarms_critical`, `default_sound`, `PRIORITY_MAX` |
  | `started`, `repeated` of the other alarms | `interruption-level` `time-sensitive`, `sound` `default` | `channel_id` `alarms` |
  | `cleared` | `interruption-level` `passive`, no `sound` | `channel_id` `alarms`, `PRIORITY_LOW` |
  | Test push | `sound` `default` | `channel_id` `alarms` |

  - Each alarm push has `aps.category` `NIGHTTROOP_ALARM` and the data `alarm_type`, `kind` and `site`. APNs gets
    the data at the top of the payload. FCM gets the data in `data`.
  - The app makes the Android channels `alarms_critical` and `alarms`, and gives the category its Snooze action.
  - Each FCM push has an `apns` part with the same `aps`, the collapse ID and the expiry, for an iPhone that
    registered through FCM.
  - A `cleared` push is sent although the alarm is snoozed. It replaces the alarm on the screen and makes no sound.
- Each push has an expiry. After the expiry, the push service does not try to deliver the push to a device that it
  cannot reach. Thus a device that was off does not show an old alarm as new.

  | Notification | Expiry, from when the push is sent |
  |---|---|
  | `started`, `repeated` | `RepeatMs` of the alarm and 2 minutes: 7, 17 or 32 minutes. |
  | `cleared` | 1 hour. |

  - The next push of the alarm has the same collapse ID, and replaces the push before it. The 2 minutes are for the
    check that finds the repeat (at most 1 minute late) and for the send. Thus one push of an alerting alarm is
    always in its expiry time.
  - A `cleared` push replaces the alarm on the device, so its expiry is longer than that of the alarm.
- The transition record has `push_notification_json` when it is committed: the notification and its collapse ID.
- The push of a glucose alarm says the newest glucose reading of the check (`reading_mgdl`), in the identity's units.
  A device added for a client that sets the device's own units to mg/dL (`consts.MGDLClients`, for example T1D Carer)
  gets the reading in the site's units (`ContextSettings.GetAlarmUnits`): its own units are for its Nightscout API.
  If the reading is more than 12 minutes old, the push also says its age in minutes (`reading_minutes`).
- After the commit, the checker sends the push. Then it sets `push_notification_at`, and adds what each registration
  got to `push_notification_json`.
- The checker sends the push to each registration at the same time. A registration gets one push at a time, in the
  order of the checks (`Checker.turn`).
- If a send fails and can pass (`push.RetryError`), the checker sends it again, at most 2 times (`push.Retry`). After
  that the machine does not send it again: the next push is the repeat.
- If a push is tried and fails, the transition has `push_notification_at`, and each send has its `error`.
- Only a device token that Apple (410) or Firebase (`UNREGISTERED`) says is gone has its registration deleted.
- If Apple answers 400 `BadDeviceToken`, the token is of the other environment. The registration stays, and its last
  error on the Push Devices page says that the app's build type or its production flag is probably wrong. The push
  is not sent again.
- If no push is tried, `push_notification_at` stays empty. The identity has no registration, or the app has no push
  credential, or the server stopped before the send.
- If a `started` or `repeated` push reaches no device, the checker records the reason as `no_phone` in
  `push_notification_json`. It also records one error of the site (kind `alarm_push`), which the Errors page shows.
  - The reasons are `no_device`, `no_credential`, `credential`, `token`, `service`, `limit` and `failed`. See
    REQUIREMENTS "Alarm pushes".
  - The site gets the error one time for each start of the alarm, and again only if the reason changes.
  - A push that reaches a device is not an error. If one of its sends failed, `not_all` has the reason.

### Stop and start

A deploy stops the server and starts a new one. A push must not be lost between the two.

| When | What the checker does |
|---|---|
| The server stops | It starts no new check and no new push. It waits for the pushes in progress, at most 25 seconds. |
| The server starts | It sends each push that was not tried (`PushUnsent`), one time, before its first check. |

- The stop waits after the background jobs stop and before the last backup. Thus the push is recorded before the DBs
  close. A push service that does not answer delays the stop by at most 25 seconds (`check_alarms.StopTimeout`).
- At the start, a push is sent only if all of these are true:
  - `push_notification_at` is empty, and the transition occurred in the last 5 minutes. An older alarm repeats.
  - The transition is the open transition of its machine. Thus a `cleared` of an alarm that started again is not sent.
  - The alarm is not snoozed, the identity is enabled and has "Push Notifications" on, and the site is live.
- The push says the newest glucose reading at the start. The site's push limit and push credentials apply.
- A check sends only the pushes of the transitions that it writes. Thus the start and a check do not send one push
  two times.
- The start reads the transitions of the last 5 minutes with the index of `occurred_at`. It does not read the table.

## Tables

The four tables are in the alarms DB (`data/db/alarmsdb.sqlite`), not in the site DB.

- The alarms DB is on disk. Thus the state of every machine stays when the server restarts.
- The alarms DB is not backed up. It can be empty after a deploy to a new machine, or if it does not open (the server
  makes it again, empty).
  - Then the next check of each site starts its active alarms again, from `inactive`. Each pushes `started` again.
  - The snoozes and the transitions before it are lost. A snooze that is lost does not stop its alarm.
- Each row has its `site_id`. The code always gets the `site_id` from the site's context, never from a request.
- Thus the checker finds the sites to check with one query. It does not open each site DB.

| Table | Rows |
|---|---|
| `alarms` | The current state of each alarm machine: one row for each identity and alarm type. |
| `alarm_transitions` | Each state of each alarm machine: one row for each transition. |
| `snoozes` | The current state of each snooze machine: one row for each identity and alarm type. |
| `snooze_transitions` | Each state of each snooze machine: one row for each transition. |

- A row of `alarms` or `snoozes` has the ID of its open transition (`transition_id`).
- A transition has its `state`, its `reason`, when it occurred (`occurred_at`) and when it ended (`ended_at`).
- The open transition of a machine has no `ended_at`. Each machine has at most one open transition.
- A transition of an alarm to an active state has the rule as text and its values (`details_json`).
- A machine with no row is `inactive` or `awake`, and has no transition.
- A row with a state that the code does not know is read as `inactive` or `awake`. A later version of the server, or
  a damaged row, can write one. Thus it does not stop the checks of the site, and the alarm banner does not show it.

### Atomic transitions

1. Start one write transaction on the alarms DB. SQLite lets one write transaction run at a time.
2. Read the rows of the machines.
3. Calculate the transitions from the rows and the rules.
4. Close each open transition (`ended_at`), write each new transition, and write each row.
5. Commit.
6. Publish the events, and start the side effects.

- A snooze from a request does steps 1 to 6 for the snooze machines only. It does not change an alarm machine. Its
  transaction is not the transaction of the request.
- The checker does steps 1 to 6 for the alarm machines, and for the snooze machines that expire or wake.
- The checker asks the rules before step 1. Thus a write transaction does not wait for the series.
- The checker first does steps 2 and 3 with no transaction. If no machine changes, it does not start the write
  transaction. Most checks change no machine, so they do not make the other writes wait.

## Checker

The checker is the only writer of the alarm machines. Two cron jobs and the changes run it. One check runs at a time.
A check checks one site on each CPU core at a time.

| Job | Each | Sites |
|---|---|---|
| `CheckAlarmsOfNewReadings` | 5 seconds | Each site with a new glucose reading, a new device status or a new snooze since the last check. |
| `CheckAlarmsOfChanges` | Change | The same sites, at once after a reading, a device status or a snooze. It is not a cron job. |
| `CheckAlarms` | Minute | Those sites, each live site with an alarm on, and each site with a machine that is not `inactive` or `awake`. |

- The event handler only marks the site, and the time of a new reading. It does not block the publisher. Many marks
  make one check.
- Thus a new reading, a new device status or a snooze changes the alarms at once.
- A check reads the newest reading of each glucose. Readings within 60 seconds and 10 mg/dL are one glucose
  (`glucose.CleanReadings`), and a summary shows the first of them. The check uses the newest of them
  (`Clean.Newest`), so a sensor that reads each minute starts its alarm at each reading.
- If two sources read one glucose, the check uses only the source that the summary keeps. A later reading of the
  other source does not change the alarms. Thus a difference between two sensors is not a rise or a drop.
- The event also signals `CheckAlarmsOfChanges`. Many signals during a check make one more check.
- `CheckAlarmsOfNewReadings` checks the same sites if `CheckAlarmsOfChanges` does not run, as in the tests.
- `CheckAlarms` changes the alarms that wait on time in at most 1 minute: a repeat, the end of a snooze, a rule that
  becomes true with no new data (no data), a change of settings, and an identity turned on or off.
- A check that fails is logged. The next check of the site tries again.
- A busy server refuses uploads with 503, and an uploader can wait minutes before it sends again. A small upload of
  new glucose readings has its own share of the server, so bulk uploads do not delay its alarm
  ([Request load](config.md#request-load)).
- A site that is not live (disabled, archived or deleted) has its alarm machines moved to `inactive`, with no push.

### Backlog of old readings

An uploader that was offline sends its backlog: often the oldest reading first, as one request or as one request
for each reading. A check that reads only the first readings must not start an alarm for a low that is over.

One request is one change:

- A Nightscout API v1 batch, a socket `dbAdd` of a list and a sync of a connector hold their model changes
  (`SiteContext.HoldModelChanges`). They publish them after the last document is stored.
- Thus the check that the request wakes reads all the readings of the request. It starts with no delay.
- Each document is still stored in its own transaction, and each change is still published, in the same order.
- At most 100 changes are held (`consts.MaxBatchRecords`). Then they are published, and the next are held. Thus a
  batch of 5000 readings does not make an alarm wait for all of it.
- A sync of Dexcom or Libre stores its readings in one transaction, and publishes them after it.

A check holds the alarms of a site (`Checker.held`, `alarms.Input.Held`):

| Condition | Value |
|---|---|
| The newest reading is older than | 12 minutes (`staleAfter`, the hold of `glucose` in SugarQL) |
| A new reading arrived in the last | 30 seconds (`settle`) |
| The first reading of those that arrive was less than | 5 minutes ago (`maxHold`) |

- All 3 conditions must be true. The times of the arrivals are in memory, for each site.
- A check that holds does not ask the rules of the alarms of the readings: all alarms but `device_battery`. An
  alarm that is `inactive` stays `inactive`. An alarm that is active stays active.
- An active alarm still repeats, and still goes to `snoozed`, `quiet` and `inactive` (`off`).
- A site that is held stays marked. `CheckAlarmsOfNewReadings` checks it again each 5 seconds.
- When no reading arrived for 30 seconds, the next check asks the rules. Thus an old urgent low with no newer
  reading starts its alarm 30 to 35 seconds after it arrived. Its push says the age of the reading.
- A newest reading that is 12 minutes old or less is never held. Thus the alarm of a reading of now starts at once.
- The hold is at most 5 minutes, so readings that always arrive old (a clock that is behind) do not stop the alarms.

What a backlog does, with the urgent low on:

| Backlog, the oldest first | One request | One request for each reading |
|---|---|---|
| A low 20 minutes ago, in range now | No push | No push |
| A low 20 minutes ago, low now | `started`, one time, at once | `started`, one time, at the newest reading |
| Under the urgent low 3 times, in range now | No push | No push |
| A low 6 minutes ago, in range now | No push | `started`, then `cleared` |
| The newest reading is a low 20 minutes ago | `started` after 30 to 35 seconds | `started` after 30 to 35 seconds |

- The fourth row is not fixed for one request for each reading. A reading of 6 minutes ago with none newer can be
  the reading of now of a slow uploader. The server cannot know that a newer reading comes without a delay.

### Events

After the commit, the checker publishes:

- a model change of each alarm row that became active (`created`), changed state (`updated`) or became inactive
  (`deleted`), for the alarm banner and the summary;
- one `alarm` event of each identity whose notifications or alerting alarms changed, for the Nightscout `/alarm`
  socket;
- the `alarm_created` and `alarm_deleted` events of Logs & Events.

A Nightscout client shows one alarm. Thus, when an urgent alarm clears and the alarm that it made quiet notifies, the
`/alarm` socket sends `clear_alarm` first, and then the `alarm` of the alarm that alerts now.

## Retention

- A transition is kept for 90 days from when it occurred. Then the `TrimAlarmTransitions` job deletes it.
- An open transition is not deleted, because it is the state of its machine.
- The transitions are not packaged into cold days.
- When a site is deleted, its machines and transitions are deleted.
- When an identity is deleted, its machines and transitions are deleted. This includes the identity that a site
  recovery removes because it has the name of the admin.

## Alarming workflow

`utils/alarms/alarming` is the alarms of one identity as a workflow (`utils/workflow`), in the workflow DB. The checker
does not use it yet.

[utils/alarms/alarming/z_alarming.md](../utils/alarms/alarming/z_alarming.md) has its diagram, its events and its
states. `go generate` writes that file from `alarming.yaml`, and CI fails if the file is not the same as the YAML.

When it starts and ends:

- An alarming workflow starts when an alarm becomes active (`alarming.Opens`), or when the identity snoozes an alarm.
- It ends (`over`) when, after a check or a snooze, no alarm is active and no alarm is snoozed. Thus time can
  change nothing after it ends.
- A snooze whose time passed stays `snoozed` until the next check ends it. A reader must use its `until`.
- If no alarm alerts, an active alarm is snoozed or quiet. A quiet alarm has a louder alarm that alerts or is
  snoozed. Thus `alarming`, `snoozing` and `over` are all the states of an identity.
- The next alarming workflow starts with no machines. An alarm that starts from `inactive` always pushes `started`.
  Thus it needs nothing from the workflow before it.

What moves it:

- Only a `check` event or a `snooze` event moves it. No state waits on a time.
- `check` finds, from the time of the event, each repeat that is due and each snooze that ended, as `alarms.Step` does.
- The checker must send a `check` to each open alarming workflow each minute, and after a change. Thus a repeat or
  the end of a snooze is at most 1 minute late, as it is with `CheckAlarms` today.
- A `check` uses its own rules. Thus an alarm that cleared does not push `repeated` before it pushes `cleared`.
- A snooze that ended keeps its alarming workflow open until the next `check`. That check can start an alarm, so it
  is not lost.
- After `snooze`, `check` moves the alarms at once with the rules of the last check, which are at most 1 minute old.
- A Nightscout ack snoozes only the alarms that alert (`only_alerting`).

What it keeps and sends:

- Its context has the alarm machines, the snooze machines, the last check and the periods of each machine. A page
  reads the periods. It keeps the newest 30 periods.
- `check` and `snooze` move the machines with `alarms.Step` and `Machines.Snooze`. Thus an alarming workflow pushes as
  the alarms DB does, if each gets the same checks and snoozes at the same times.
- `TestAlarmingPushesAsTheAlarmsDBDoes` compares the two with random checks and snoozes. Each event is one step,
  also at the time a repeat is due or a snooze ends.
- Each push is an effect. It expires as the push does: `RepeatMs` and 2 minutes, or 1 hour for `cleared`.
- A snooze or a check of an identity with no open alarming workflow uses `db.AddWorkflowEventOrStart`. It starts one
  alarming workflow, also if two events arrive at the same time.

## Reads

| Reader | What it reads |
|---|---|
| Alarm banner (`/data/alarms`) | The rows of `alarms` that are not `inactive`, with their snoozes. |
| Summary | The periods of the alarms that are on, with their quiet and snoozed parts, from `alarm_transitions`. The periods of the alarms that are off from the rules. |
| Interventions report | The alarms that started (`rule`, to an active state) and the snoozes, of the last 90 days. |
| Alarm Events page | The transitions of both tables, the newest first, of the last 90 days. |
