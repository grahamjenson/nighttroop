# Alarms

This page is the design of the alarms. Each alarm of each identity is a state machine. Each snooze of each identity
is a state machine too. The two kinds of machine use the same terms and the same rules.

The code is in `utils/alarms` (the machines, with no I/O), `utils/alarms/alarming` (the alarming workflow that keeps
the machines of one identity), `data/db/alarms.go` (the reads and writes of the workflow DB) and
`background/check_alarms` (the checker and the pushes).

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

No other transition is allowed. A machine does not go from a state to the same state, but for `repeat`. The state
machine `alarm` (`utils/alarms/alarm_states.yaml`, [state_machines.md](state_machines.md#alarm)) has the moves, and
`Step` asks it for each transition. Its trait `active` is the states of a true rule, and `heard` is `alerting`.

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
- The state machine `alarm_snooze` (`utils/alarms/snooze_states.yaml`,
  [state_machines.md](state_machines.md#alarm_snooze)) has the moves: `snooze` and `wake`.
- A snooze is at most 24 hours (`alarms.MaxSnooze`).
- A site has at most 2000 snoozes of an alarm in 24 hours (`db.MaxSnoozeTransitionsADay`). A snooze over that is
  refused with 429. The workflow DB is not in the size limit of a site. The count is of the alarms that the snoozes
  asked for (`db.CountSnoozes`).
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
  | `started`, `repeated` of a critical alarm | `interruption-level` `critical`, the critical sound | `channel_id` `alarms_critical`, `default_sound`, `PRIORITY_MAX`, and `android.priority` `HIGH` |
  | `started`, `repeated` of the other alarms | `interruption-level` `time-sensitive`, `sound` `default` | `channel_id` `alarms`, and `android.priority` `HIGH` |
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
- A push is an effect of the alarming workflow (`push`). The step that makes the push keeps its payload: the alarm,
  the notification, when, and when the alarm became active.
- The push of a glucose alarm says the newest glucose reading of the check (`reading_mgdl`), in the identity's units.
  A device added for a client that sets the device's own units to mg/dL (`consts.MGDLClients`, for example T1D Carer)
  gets the reading in the site's units (`ContextSettings.GetAlarmUnits`): its own units are for its Nightscout API.
  If the reading is more than 12 minutes old, the push also says its age in minutes (`reading_minutes`).
- The workflow runner gives the push to the checker (`Checker.sendPush`). The checker starts the push and does not
  wait for it. The runner keeps the notification and its collapse ID as the result of the effect. When the push is
  done, the checker keeps what each registration got as the result (`ControlDB.RecordPush`).
- The checker sends the push to each registration at the same time. A registration gets one push at a time, in the
  order of the checks (`Checker.turn`).
- If a send fails and can pass (`push.RetryError`), the checker sends it again, at most 2 times (`push.Retry`). After
  that the machine does not send it again: the next push is the repeat.
- If a push is tried and fails, the result has each send with its `error`.
- Only a device token that Apple (410) or Firebase (`UNREGISTERED`) says is gone has its registration deleted.
- If Apple answers 400 `BadDeviceToken`, the token is of the other environment. The registration stays, and its last
  error on the Push Devices page says that the app's build type or its production flag is probably wrong. The push
  is not sent again.
- If no push is tried, the result has no sends, and the Alarm Events page shows no push time. The identity has no
  registration, or the app has no push credential.
- If the identity has "Push Notifications" on and no registration of an app that shows alarms, the check says so
  (`no_phone` in the check). The alarming workflow then moves the alarm with no push effect. The transition keeps
  `no_phone`, and the Alarm Events page shows that the push reached no phone because no device is registered.
- If a `started` or `repeated` push reaches no device, the checker records the reason as `no_phone` in the result. It also records one error of the site (kind `alarm_push`), which the Errors page shows.
  - The reasons are `no_device`, `no_credential`, `credential`, `token`, `service`, `limit` and `failed`. See
    REQUIREMENTS "Alarm pushes".
  - `no_device` is not an error: an identity does not need a phone.
  - The site gets the error one time for each start of the alarm, and again only if the reason changes.
  - A push that reaches a device is not an error. If one of its sends failed, `not_all` has the reason.

### Stop and start

A deploy stops the server and starts a new one. A push must not be lost between the two.

| When | What the checker does |
|---|---|
| The server stops | It starts no new check and no new push. It waits for the pushes in progress, at most 25 seconds. |
| The server starts | The workflow runner sends each push effect that is not sent and not expired. |

- The stop waits after the background jobs stop and before the last backup. Thus the push is recorded before the DBs
  close. A push service that does not answer delays the stop by at most 25 seconds (`check_alarms.StopTimeout`).
- A push that the checker does not start, because it stopped, fails its first try (`tries: 2`). The runner tries it
  again after 10 seconds: the next server sends it. Its expiry stops a push that is too old.
- A push of a wait that ended reads the people of the site again, for the reading and the units. A push of a check
  uses the people of the check.
- A push effect is sent one time. Thus the start and a check do not send one push two times.

## Storage

Each alarming workflow is in the workflow DB (`data/db/workflowdb.sqlite`), not in the site DB.

- The workflow DB is on disk. Thus the state of every machine stays when the server restarts.
- The workflow DB is not backed up. It can be empty after a deploy to a new machine, or if it does not open (the
  server makes it again, empty).
  - Then the next check of each site starts its active alarms again, from `inactive`. Each pushes `started` again.
  - The snoozes and the transitions before it are lost. A snooze that is lost does not stop its alarm.
- Each workflow has its `site_id` and its `identity_id`. The code always gets the `site_id` from the site's context,
  never from a request.
- Thus the checker finds the sites to check with one query (`OpenWorkflowSites`). It does not open each site DB.

| What | Where |
|---|---|
| The machines of an identity | The context of its open alarming workflow: `machines`. |
| Each transition of a machine | The record of the step that made it: the `details` of the move out of the task. |
| Each push and what it sent | The `push` effect of the step, and its result. |
| Each notify of the pages | The `notify` of the context after the step. |

- A transition has the alarm, its old and new state, its `reason`, and when it occurred. A snooze to `snoozed` has its
  `until`. A transition of an alarm from `inactive` has the rule as text and its values. A transition that pushes has
  the notification.
- A read makes each transition again from the records (`db.AlarmTransitions`, `db.SnoozeTransitions`). A transition
  ends at the next transition of its machine.
- A machine that is not in the context is `inactive` or `awake`.
- A machine with a state that the code does not know is read as `inactive` by the alarm banner.

### Steps

1. A check or a snooze is an event of the identity's alarming workflow. If the identity has no open workflow, the event
   starts one (`db.AddWorkflowEventOrStart`).
2. The workflow runner steps the workflow (`RunWorkflow`). A step reads the context, moves the machines, and writes the
   new context, its record and its effects in one transaction.
3. The runner's `OnMoved` publishes the notify of the step. Then the runner sends the `push` effects.

- A snooze from a request does steps 1 to 3 at once. Its transaction is not the transaction of the request.
- The checker asks the rules before step 1. Thus a write transaction does not wait for the series.
- The checker gives an event only if the check is not the last check of the workflow, or a repeat or the end of a
  snooze is due (`Alarming.Due`). Most checks change nothing, so they write nothing.
- A wait on time does not move the machines. The check of each minute finds a repeat or the end of a snooze. A wait
  of a day with no event, or a check when the workflow is a day old and an alarm is active or snoozed, ends the workflow
  in `renewed`. A new workflow goes on from its context, by the newest version of the workflow. Its first state,
  `starting`, finds the machines, and goes on from them. The workflows that ended in `renewed` stay, as the pages read
  their records. They are trimmed after `TransitionDays`, as other ended workflows are.

## Checker

The checker gives the checks to the alarming workflows. Two cron jobs and the changes run it. One check runs at a time.
A check checks one site on each CPU core at a time.

| Job | Each | Sites |
|---|---|---|
| `CheckAlarmsOfNewReadings` | 5 seconds | Each site with a new glucose reading or a new device status since the last check. |
| `CheckAlarmsOfChanges` | Change | The same sites, at once after a reading or a device status. It is not a cron job. |
| `check_alarms` | Minute | Those sites, each live site with an alarm on, and each site with an open alarming workflow. It is a workflow that its schedule starts ([workflows](workflows.md#check_alarms)), not a cron job. |

- The event handler only marks the site, and the time of a new reading. It does not block the publisher. Many marks
  make one check.
- Thus a new reading or a new device status changes the alarms at once. A snooze steps its workflow at once, with no
  check.
- A check reads the newest reading of each glucose. Readings within 60 seconds and 10 mg/dL are one glucose
  (`glucose.CleanReadings`), and a summary shows the first of them. The check uses the newest of them
  (`Clean.Newest`), so a sensor that reads each minute starts its alarm at each reading.
- If two sources read one glucose, the check uses only the source that the summary keeps. A later reading of the
  other source does not change the alarms. Thus a difference between two sensors is not a rise or a drop.
- The event also signals `CheckAlarmsOfChanges`. Many signals during a check make one more check.
- `CheckAlarmsOfNewReadings` checks the same sites if `CheckAlarmsOfChanges` does not run, as in the tests.
- `check_alarms` changes the alarms that wait on time in at most 1 minute: a rule that becomes true with no new data
  (no data), a change of settings, and an identity turned on or off. A repeat and the end of a snooze are waits of the
  workflow.
- A check that fails is logged. The next check of the site tries again. If a check of `check_alarms` fails, its
  workflow ends in `failed`, so the Workflows page of the control site shows it.
- A busy server refuses uploads with 503, and an uploader can wait minutes before it sends again. A small upload of
  new glucose readings has its own share of the server, so bulk uploads do not delay its alarm
  ([Request load](config.md#request-load)).
- A site that is not live (disabled, archived or deleted) has its alarm machines moved to `inactive`, with no push. A
  disabled or deleted identity is the same. Its check is `silent`.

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

A step keeps what it tells in the `notify` of its context. The runner's `OnMoved` publishes it once the step is kept
(`db.notifyAlarms`):

- a model change of each alarm that became active (`created`), changed state or was snoozed (`updated`), or became
  inactive (`deleted`), for the alarm banner and the summary;
- one `alarm` event of the identity if its notifications or alerting alarms changed, for the Nightscout `/alarm`
  socket.

- A notify is published one time, and is not tried again. If the server stops before it is published, a page reads
  the alarms as they are when it connects again.

The runner's `OnMoved` of the workflow (`db.ControlDB.logAlarmMoves`) writes the events of Logs & Events from the
transitions of each step:

- `alarm_created` for each alarm that became active, and `alarm_deleted` for each alarm that became inactive;
- one `alarm_snoozed` event for the alarms that a person snoozed in the step, from the site or Nightscout. An alarm
  that the snooze did not snooze, as a Nightscout ack of an alarm that stopped alerting, is not in it.
- These events are written once the step is kept, whatever occurs to the notify.

A Nightscout client shows one alarm. Thus, when an urgent alarm clears and the alarm that it made quiet notifies, the
`/alarm` socket sends `clear_alarm` first, and then the `alarm` of the alarm that alerts now.

## Retention

- A record is kept for 90 days from when it occurred. Then the `trim_workflows` job deletes it. A workflow that ended
  is deleted 90 days after it ended.
- An open workflow is not deleted, because its context is the state of its machines.
- A workflow keeps at most its 10,000 newest records (`controldb.DefaultMaxWorkflowRecords`).
- A control admin can set a different number for one site, from 100 to 100,000: the control setting
  `max_workflow_records`, "Workflow records" on the site's page of the control site.
- After each step that moves a workflow, the server deletes its older records, at most 100 for each step.
- If the number becomes lower, the server deletes the oldest records of each workflow of the site. The deleted
  records do not come back. If the number becomes higher, no record is deleted.
- If the delete fails, the step is kept and the alarms continue. The server writes a warning to the log. The next
  step deletes the records.

With 10,000 records:

| Alarm that does not clear | Records each day | Its transitions that the pages show |
| --- | --- | --- |
| Repeats each 15 minutes or more | 96 or fewer | Each one of 90 days |
| Repeats each 5 minutes (`urgent_low`, `urgent_high`) | 288 | Those of its last 35 days |
| Its check changes each minute | 1440 | Those of its last 7 days |
- The transitions are not packaged into cold days.
- When a site is deleted, its workflows are deleted.
- When an identity is deleted, its workflows are deleted. This includes the identity that a site recovery removes
  because it has the name of the admin.

## Alarming workflow

`utils/alarms/alarming` is the alarms of one identity as a workflow (`modules/workflow`), in the workflow DB.

[Workflows](workflows.md#alarming) has its diagram, its events and its effects, with a link to the Go that runs each
change of its state. `go generate` writes that file from `alarming.yaml` and the Go, and CI fails if the file is not
the same.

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
- Each minute, the checker sends a `check` to each open alarming workflow, if the check changed or a repeat or the
  end of a snooze is due (`Alarming.Due`). Thus a repeat or the end of a snooze is at most 1 minute late.
- A `check` uses its own rules. Thus an alarm that cleared does not push `repeated` before it pushes `cleared`.
- A snooze that ended keeps its alarming workflow open until the next `check`. That check can start an alarm, so it
  is not lost.
- After `snooze`, `check` moves the alarms at once with the rules of the last check, which are at most 1 minute old.
- A Nightscout ack snoozes only the alarms that alert (`only_alerting`).

What it keeps and sends:

- Its context has the alarm machines, the snooze machines, the last check and the periods of each machine. A page
  reads the periods. It keeps the newest 30 periods.
- `check` and `snooze` move the machines with `alarms.Step` and `Machines.Snooze`. Thus an alarming workflow pushes as
  `alarms.Step` does, if each gets the same checks and snoozes at the same times.
- `TestAlarmingPushesAsAlarmsStepDoes` compares the two with random checks and snoozes. Each event is one step,
  also at the time a repeat is due or a snooze ends.
- A check has the rule of each alarm as text (`rules`), with the identity's settings. A transition from `inactive`
  keeps it.
- Each push is an effect. It expires as the push does: `RepeatMs` and 2 minutes, or 1 hour for `cleared`.
- A snooze or a check of an identity with no open alarming workflow uses `db.AddWorkflowEventOrStart`. It starts one
  alarming workflow, also if two events arrive at the same time.

## Reads

| Reader | What it reads |
|---|---|
| Alarm banner (`/data/alarms`) | The machines of the open alarming workflow that are not `inactive`, with their snoozes. |
| Summary | The periods of the alarms that are on, with their quiet and snoozed parts, from the alarm transitions. The periods of the alarms that are off from the rules. |
| Interventions report | The alarms that started (`rule`, to an active state) and the snoozes, of the last 90 days. |
| Alarm Events page | The alarm and snooze transitions, the newest first, of the last 90 days. |
