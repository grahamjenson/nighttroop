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
| Deadline | The next time a machine can change with no new data, such as a repeat or the end of a snooze. |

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
| `louder` | To or from `quiet`, when the louder alarm starts or stops. |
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
- A snooze can start while the alarm is `inactive`. Then the alarm starts as `snoozed`.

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

- A machine that goes to `alerting` notifies only if `RepeatMs` passed since it last notified. If not, its deadline
  is the time that it can notify. At that time it goes from `alerting` to `alerting` with the reason `repeat`.
- A machine that goes to `inactive` with the reason `off` for a disabled or deleted identity does not push.
- The transition record has `push_notification_json` when it is committed: the notification and its collapse ID.
- After the commit, the checker sends the push. Then it sets `push_notification_at`, and adds what each registration
  got to `push_notification_json`.
- If the push is not sent, `push_notification_at` stays empty. The checker does not send it again.

## Tables

The four tables are in the alarms DB (`data/db/alarmsdb.sqlite`), not in the site DB.

- The alarms DB is on disk. Thus the state of every machine stays when the server restarts.
- The alarms DB is not backed up. If it does not open, the server makes it again, empty. Then the next check of each
  site starts its alarms again.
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

## Checker

The checker is the only writer of the alarm machines. It checks a site when something can change its alarms. Events
make a check fast. A sweep each minute is the safety net.

| Trigger | Example |
|---|---|
| An event of a write | A glucose reading, a device status, a snooze, a change of settings, an identity turned on or off. |
| A deadline of the site | A repeat, the end of a snooze. |
| The sweep, each minute (`SweepAlarms`) | Each live site with an alarm on, and each site with a machine that is not `inactive` or `awake`. |
| The start of the server | The same sites as the sweep. |

- The event handler only marks the site as due. It does not block the publisher.
- A pool of workers checks the due sites. One site has at most one check at a time.
- A site that is marked during its check is checked again after it. Many marks make one check.
- After a check, the site has one timer, at its earliest deadline.
  - The deadlines are the next repeat of each `alerting` alarm, and the `until` of each snooze.
- Thus a snooze takes effect in milliseconds: its event marks the site, and a worker checks it at once.

### Safety net

- The sweep checks a site whose event was lost, or whose write has no event (a setting written through Nightscout
  v3). It waits at most 1 minute.
- The sweep checks a site with a rule that becomes true with no new data, such as no data.
- A check that fails or panics is logged. The next sweep checks the site again.
- A check stops after 30 seconds. Thus a stuck check does not stop its worker.
- The sweep logs a warning if a site waited more than 2 minutes for its check. The workers are stuck or too few.
- A site that is not live (disabled, archived or deleted) has its alarm machines moved to `inactive`, with no push.

### Events

After the commit, the checker publishes:

- a model change of each alarm row that became active (`created`), changed state (`updated`) or became inactive
  (`deleted`), for the alarm banner and the summary;
- one `alarm` event of each identity whose notifications or alerting alarms changed, for the Nightscout `/alarm`
  socket;
- the `alarm_created` and `alarm_deleted` events of Logs & Events.

## Retention

- A transition is kept for 90 days from when it occurred. Then the `TrimAlarmTransitions` job deletes it.
- An open transition is not deleted, because it is the state of its machine.
- The transitions are not packaged into cold days.
- When a site is deleted, its machines and transitions are deleted.

## Reads

| Reader | What it reads |
|---|---|
| Alarm banner (`/data/alarms`) | The rows of `alarms` that are not `inactive`, with their snoozes. |
| Summary | The periods from the rules, and the snoozed parts from `snooze_transitions`. |
| Interventions report | The alarms that started (`rule`, to an active state) and the snoozes, of the last 90 days. |
| Alarm Events page | The transitions of both tables, the newest first, of the last 90 days. |
