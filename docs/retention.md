# Retention: hot rows and cold days

**Status:** steps 1 to 4e are built. The server packages the CGM glucose of each day, what a loop's phone reports
(IOB, COB, reservoir, batteries), the treatments (basal rate, insulin, carbs), and the day's events into
`cold_days`. The Nightscout API makes `entries` and `treatments` from packaged days. It deletes the packaged rows older than the hot days, unless
`RETENTION_DELETE_ROWS` is `false`. The other steps are the plan. See [Build order](#build-order).

## The problem, measured

A test wrote 7 days of a looping site into a site DB: a CGM, two phones that report, a temp basal each 5 minutes
and an automatic bolus each 10 minutes. SQLite's `dbstat` gave the size of each table, with its indexes.

| Table | Rows a day | Bytes a row | KB a day |
| --- | --- | --- | --- |
| `device_reports` (before the hourly thinning) | 576 | 406 | 229 |
| `event_groups` | 440 | 442 | 190 |
| `glucose_readings` | 290 | 222 | 63 |
| `temp_basals` | 288 | 189 | 53 |
| `insulin_doses` | 152 | 192 | 29 |
| All tables | | | **595** |

The test's loop status is small. A real loop's status is up to 8 KB for each report, so a real site writes more
than this before the thinning.

What the numbers say:

- A looping site writes about 0.6 MB a day. The 20 MB limit is full in about 5 weeks, less what the device report
  thinning takes back.
- **A row costs about 200 bytes, whatever is in it.** A glucose reading is 2 bytes of information. Its ID, its
  times, its names and its 3 indexes are the other 220.
- **A treatment costs two rows.** The `event_groups` row of a temp basal (442 bytes, 12 indexes) is larger than the
  temp basal (189 bytes).
- Thus to delete columns or thin rows is not enough. The cost is the row.

## The idea

A site's data has two forms.

| Form | What it is | For |
| --- | --- | --- |
| **Hot rows** | The tables of today: one row for each record, as the app sent it, with indexes | The last 31 days (`RETENTION_HOT_DAYS`): what apps sync, and what a person edits |
| **Cold days** | One row for each kind of data for each UTC day, as packed bytes | All days: what a person looks back at |

To **package** a day is to write its cold days from its hot rows. A packaged day is not final: it is written again
when its rows change. (To **pack** is a different word here: it is how the values of a day become bytes.) A day is packaged after it ends, and again when
its rows change. The rows are deleted when they are older than the hot days. One job does it, for all tables,
from one table of policies.

| | Hot rows | Cold day |
| --- | --- | --- |
| A day of CGM glucose | 61 KB | 173 bytes (tested) |
| A day of a looping site | about 370 KB, without device reports | about 2 KB (estimate) |
| A year of a looping site | 135 MB | about 0.7 MB (estimate) |

## Five rules

1. **Each table has a shape.** The shape is the form its rows take in a cold day, and says what packaging does. A
   table with no policy fails a test (`TestEveryTableHasAPolicy`), so a new table needs a decision.
2. **A cold day is the truth, not a summary.** Reports, statistics and charts are built from cold days and can be
   built again at any time. There is no "frozen" summary that cannot be made again.
3. **A row is deleted only if its cold day was written after the row was last written.**
4. **One reader.** Pages, reports and the API ask one function for a series or for the events of a time range. It
   reads hot rows, cold days, or both. No caller knows where the border is.
5. **Each policy says what is lost**, in words a person can read. The site shows these words.

## Shapes

| Shape | What it is | Packaging does | Tables |
| --- | --- | --- | --- |
| `series` | A number on a clock: a CGM's glucose, a loop's IOB | Folds the rows into series on a grid | `glucose_readings`, `temp_basals`, `device_reports` |
| `events` | What a person did or decided, a few each day | Puts the rows into the day's event list, with the columns the policy keeps. Folds numbers into series. | `insulin_doses`, `food_intakes`, `activities`, `temp_targets`, `profile_switches`, `notification_events`, `event_groups` |
| `events`, in its own cold day | What happened to an alarm | Puts the rows into the day's alarm event list (see [Alarm events](#alarm-events)) | `alarm_events` |
| `dictionary` | A value many records repeat | Kept one time, by its hash, while a record refers to it | `loop_settings` |
| `config` | A list a person manages | Never packaged | `food_presets`, `profile_presets`, `general_settings` |
| `derived` | Built from the other tables | A cache. Built again when needed. | `summary_period` |
| `cold` | The cold days | Already small | `cold_days` |

- A table can give two shapes. `glucose_readings` gives the `glucose` series from its `sgv` readings. Its finger
  pricks (`mbg`), the glucose of its treatments (`treatment`) and its readings with a note are events.
- `data/retention/policy.go` has the policy of each table: its shape, its series, the columns its events keep,
  and what is lost.

## Cold days

One table holds all cold data:

```sql
CREATE TABLE cold_days (
    kind TEXT NOT NULL CHECK(length(kind) <= 32),  -- a series ('glucose'), 'events', or 'alarm_events'
    date TEXT NOT NULL CHECK(length(date) = 10),   -- the UTC day
    body BLOB NOT NULL CHECK(length(body) <= 16384),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,                   -- when it was last packaged
    PRIMARY KEY (kind, date)
) STRICT;
```

- The key is `(kind, date)`, so a year of one series is 365 rows that are side by side on disk.
- **A cold day is a UTC day.** Each day has the same steps. A change of the site's timezone, or of the clocks,
  changes nothing that is stored. A local day is read from the two UTC days it is in.
- `body` is packed bytes, not JSON, to be as small as possible.

### The first bytes: version and shape

A cold day is kept for years, so each body says what it is.

| Byte | What | Values |
| --- | --- | --- |
| 1 | Version | `1` |
| 2 | Shape | `1` series, `2` events |
| 3 | How a series was packed | bit 1: change of the change; bit 2: DEFLATE |
| Then, for a series | Step in seconds, scale, number of steps | 3 varints |

- A body is read by what it says it is, not by what the policy is now. If the step of a series changes later,
  old days are still read with their own step.
- To change the form, add a version and read each old version as it was written. Never change what an old
  version means. A day gets the new version only when it is packaged again.
- A body with a version, a shape or a packing the code does not know is an error, not a day of wrong numbers.

### A series

A series is one number through the day on a grid: one value for each step, or none.

| Series | From | Step | Kept to | A step holds |
| --- | --- | --- | --- | --- |
| `glucose` | `glucose_readings` (CGM, `sgv`) | 5 min | 1 mg/dL | The newest reading of the best source |
| `iob`, `iob_basal`, `cob` | `device_reports` | 5 min | 0.01 U, 0.1 g | The newest report |
| `basal_rate` | The profile, its switches, and `temp_basals` | 5 min | 0.001 U/hr | The mean rate in force |
| `insulin_bolus` | `insulin_doses` | 5 min | 0.001 U | The total: a loop's and a person's boluses, an extended one as it is given |
| `insulin_basal` | `insulin_doses` of basal insulin | 5 min | 0.001 U | The total of long acting insulin injected |
| `carbs` | `food_intakes` | 5 min | 0.1 g | The total |
| `pump_reservoir`, `pump_battery`, `phone_battery` | `device_reports` | 1 hour | | The newest report |
| `pump_suspended` | `device_reports` | 5 min | 1 | 1 if the newest report says the pump is suspended, 0 if it says it is not |

Treatments are on the 5-minute grid, not each hour:

- A day in India (+5:30) or Nepal (+5:45) starts in the middle of a UTC hour. Its daily dose is exact from
  5-minute values.
- `basal_rate` keeps what the loop did, not only how much. The basal given in a day is the sum of its values
  divided by 12, with `insulin_basal`.
- A step with no insulin or carbs has no value, so these series are a few bytes on most days.
- The manual boluses are also events (step 4b), so a loop's boluses are `insulin_bolus` less those.

`PackGrid` (`data/retention/grid.go`) packs a day:

1. One bit for each step: it has a value, or not.
2. Each value as a whole number (value × scale), written as its change from the value before, or as the change
   of that change. Small numbers take 1 byte.
3. DEFLATE over the result.
4. It tries each way and keeps the smallest.

| A day of glucose (276 readings, an hour with none) | Bytes |
| --- | --- |
| As rows, with indexes | 61,272 |
| JSON, each value | 1,122 |
| JSON, changes | 747 |
| Packed changes | 313 |
| **Packed changes, DEFLATE (built)** | **173** |

A smooth series is smaller: a day of IOB is 107 bytes in the test. A new series is one line in the policy
table. It needs no column and no migration.

### The day's events

`kind = 'events'` is the list of the day's events: meals, manual boluses, finger pricks, notes, temp targets,
profile switches, site and sensor changes. Each event keeps its ID, its time, its values, its notes and who made it.
A treatment and its `event_groups` row become one entry.

- Automatic records (temp basals, a loop's boluses) are not in the list. They are in the series. A CGM reading is
  in the list only if it has a note.
- A treatment's glucose (`reading_type` `treatment`) is in the list, not in the `glucose` series, whatever its
  `glucoseType`. Thus it is not merged with a CGM reading near it, and the CGM reading is not deleted.
- **Built** (`packageEventsDay`, `data/db/package_events.go`). The body has shape `2`: the events as a JSON list, with
  DEFLATE when that is smaller. JSON, as an event has other columns for each table.
- An event is `k`, its table, and each column of its row that its table's policy keeps (`Keep` in `policy.go`) and
  that has a value. So the policy table is what decides what is kept. A test checks each `Keep` column is real.
- The columns of an event's treatment (`group_type`, `entered_by`) are added where the event has none of that
  name, and `group_id`, the treatment's own ID, which an app knows it by.
- An AAPS running mode (an `OpenAPS Offline`) keeps its `mode`, `auto_forced`, `reasons`, `original_duration_ms`
  and `duration_ms`. If AAPS gets one without them, it reads the loop as disabled with no end.
- A cold day holds 16 KB packed, some thousands of events. If a day has more, the most important are kept, and the
  day's body says how many are not (`dropped`). The server logs a warning. The rows of all of them are deleted.
  - The order: food and insulin a person gave; a meter reading or a reading with a note; a profile switch or a
    temp target; a treatment with no event (example: a site change); an activity; a notification.
  - In one group, the oldest are kept first. What was in force when the day started is always kept.
- A day's events are built from its rows alone. Thus a day whose rows are deleted is not packaged again.

### Alarm events

`alarm_events` has one row for each thing that happens to an alarm of an identity. A row has when the thing
started (`occurred_at`) and how long it lasted (`duration_ms`). `updated_at` is when the row was last written.

| `kind` | What | `duration_ms` | `details_json` | Written by |
| --- | --- | --- | --- | --- |
| `alarm` | The alarm was active from `occurred_at` | Not set while the alarm is active (the row is open). Set when the alarm stops. | The rule (`rule`) and the settings that made it true (`vars`). `closed` is `cleanup` if the cleanup closed the row. | The alarm check |
| `snoozed` | The identity had the alarm snoozed from `occurred_at` | How long the snooze is. Made shorter if a new snooze replaces it. | None | The alarm banner, and a Nightscout ack |
| `pushed` | The server sends, or cannot send, a push notification of the alarm | Never set | The registration (`registration_id`, `app`), `notification` (`started`, `repeated`, `cleared`), `collapse_id`, and `error` if not sent | The alarm check, after it |

- **The close.** When an alarm stops, the alarm check sets the `duration_ms` of its open row in one update, with no
  read: the open `alarm` row of that identity and type that started when the alarm became active. The index
  `alarm_events_open_idx` has only the open rows.
- **The cleanup** closes an open row whose alarm is not active. The live DB has the active alarms only while the
  server runs, so a row stays open if the server stops while its alarm is active. A row also stays open if its close
  fails. The cleanup writes `"closed":"cleanup"` into `details_json`, because the end is not exact.

  | When | What the cleanup closes | The end it writes |
  | --- | --- | --- |
  | An alarm starts | Each open row of that identity and type, in one update with no read | The start of the new row |
  | The first check of a site after the server starts | Each open row of the site that is not an active alarm of the live DB | The time of that check |
  | The first check of a site that does not fail, after a check of the site that failed | The same | The time of that check |

- **A snooze ends early only when a new snooze of the same identity and alarm replaces it.** The alarm check does
  not end a snooze when the alarm stops, or when a louder alarm starts.

- **Hot for 7 days** (`retention.AlarmEventsHotDays`), as a device status is. If `RETENTION_HOT_DAYS` is less than
  7, the rows are hot for that number of days.
- **Its own cold day:** `kind = 'alarm_events'`. The body has shape `2`, as the day's events have, with the events
  the oldest first and nothing in force. Thus the alarms of a day take no space from the meals and doses of that day.
- **Built** (`packageAlarmEvents`, `data/db/alarm_events.go`). A day is packaged after it ends, when a row of it was
  written since the last run (`updated_at`). A row is of the UTC day it started in, for any duration.
- Unless `RETENTION_DELETE_ROWS` is `false`, a row older than its hot days is deleted when its day's `alarm_events`
  cold day was written after the row was last written. There is no 24-hour wait: nothing is made from these rows.
- **An open `alarm` row is never deleted.** It stays a row until it is closed, and its day's cold day has it as
  open. There is at most one for each identity and type.
- A day older than its hot days that has a cold day does not have all its rows. When it is packaged again, it
  keeps the events of its cold day, and each row replaces the event with its `id`. Thus a row that was open and is
  now closed is written closed, and is then deleted.
- An event keeps its `id`, `occurred_at`, `duration_ms`, `identity_id`, `alarm_type`, `kind` and `details_json`.
- A cold day written before `duration_ms` has events of the kinds `started` and `cleared`, and `snoozed` events
  with `until_at`. There is no converter, because no server in production has such a day. The reader does not give
  the events of a kind it does not know.
- If a day has more than 16 KB packed, the most important are kept, and the body says how many are not (`dropped`).
  The server logs a warning. The rows of all of them are deleted.
  - The order: the `alarm` and `snoozed` events, those of the loudest alarm first (urgent low, low, low predicted,
    urgent high, high, rising fast, falling fast, no data, device battery); then each push.
  - In one group, the oldest are kept first.
- **The reader** is `db.AlarmEvents`: the alarm events of a time range, of one identity or of the site, the newest
  first. It reads the rows and the cold days, and gives each event one time.
- **The page** is Alarm Events (`/data/alarm-events`). It shows the events of the reader to an admin of the site.

### The delete of treatments and events

Unless `RETENTION_DELETE_ROWS` is `false`, a run deletes the treatments and events older than the hot days.

| Rule | Why |
|---|---|
| A day's `events` cold day is written last, after its treatment series. | It is the mark that the day is packaged. |
| A row is deleted only if its day's `events` cold day was written after the row was last written. | No row is deleted that its cold days do not have. |
| No row of the hot days is deleted, of any table. | The pages and the apps read them as rows. |
| An activity, temp target or note older than the hot days is deleted with no 24-hour wait, when its day's `events` cold day has it, with a treatment of only those events or of none. | They are only events. A day packaged again starts from its `events` cold day and keeps them (`mergeEvents`), merged by ID. |
| A merged event is kept only if no row has its ID, deleted or not. | An event that a person deleted, or moved to another day, is not brought back. |
| Any other row is deleted only when that cold day is 24 hours old (`db.PackagedSettle`). | A backfill writes a day's rows over some runs, and the carbs, insulin and basal rate series are made from rows. |
| A cold day packaged again with no change, and no row of its day written since, is not written again. | Its age stays, so a second Package does not make the wait start again. |
| A day older than the hot days, with an `events` cold day 24 hours old, is not packaged again. | Its rows are not all there. |
| A row written later for such a day stays a row. | The Nightscout API gives it with the day's made treatments. |
| A treatment is deleted first, then each event that no treatment refers to. | An event of a treatment that stays, stays. |
| The newest profile switch with no end, before the hot days, is kept. | The basal rate of the hot days is read from it. |
| A profile switch with an end in the hot days is kept. | The same. |
| The newest AAPS running mode (an `OpenAPS Offline`) with no end, before the hot days, is kept. One with an end in the hot days is kept. | AAPS reads the newest as the mode of the loop now. |
| A meter reading is kept. | It is an event, not a part of the glucose series. |

- The rows deleted: `event_groups`, `insulin_doses`, `food_intakes`, `temp_basals`, `temp_targets`, `activities`,
  `notification_events`, `profile_switches`.
- The site's data pages show only rows. Reports read old days from their cold days.

### What is in force when a day starts

A profile set in March is in force in June, and a temp target can go past midnight. If the rows of the days
before are gone, a day cannot look back for them. So a day's events have two lists (version 2 of the body):

```json
{"in_force":[{"k":"profile_switches","id":"…","name":"Sick day","basal_rates_json":"[…]"}],
 "events":[{"k":"food_intakes","id":"…","carbs":45}]}
```

- `in_force` is: the newest profile switch with no end; each newer profile switch with an end not yet reached;
  and the newest temp target, if it is not over.
- So each cold day is read alone.
- An AAPS running mode is not in `in_force`. Its row is kept while it is in force (see the delete rules above), so
  an app reads it as a row.
- The length of a running mode is `original_duration_ms`. If it has none, its length is its duration. A length of 0
  is no end.
- A day with no event of its own is packaged if something is in force. The last 2 days that ended are packaged in
  each run for this.
- Version 1 of the body, the list of events alone, is still read.

### A profile switch keeps its profile

A profile switch event has the profile it was made with: its basal rates, ratios, sensitivities, targets, DIA,
units and timezone. It is in the event, not in a table of its own.

- AAPS sends the same profile with each switch, so a day can have the same profile many times, and each day has
  it again in `in_force`. DEFLATE makes the copies in one day small. The copies in other days are not shared.
- This is simple: a day is read alone, and there is one table. The cost is about 0.3 to 0.5 KB a day for a site
  with a profile switch in force (an estimate).

## Packaging

Packaging runs for each site before its backup, with the thinning of its device statuses (`packageDays`, `data/db/package.go`).

1. Find the UTC days that ended and had a row written, changed or deleted since the last run. A site that was
   never packaged has all its days.
2. For each day, read its rows and build each series (and, later, the event list) from the policies.
3. If the day's rows can be gone (it is older than the hot days), start from the cold day as it is: a row
   written since takes its step, and a deleted row clears its step. If not, build the day from its rows only.
4. **Check.** Read the new cold day back. It must be equal to what was built. If not, write nothing.
5. Write the cold day.
6. Unless `RETENTION_DELETE_ROWS` is `false`, delete the rows older than the hot days. Only a row whose cold day was
   written after the row was last written is deleted. Thus no row is deleted that its cold day does not have.

- Each day is one write, so a run can stop after a day and continue later.
- Reports will read series, not rows, for all days but today. Thus a day's series is written after the day
  ends, and its rows stay for the hot days.
- For glucose, a CGM reading with a note, or one a treatment refers to, is not deleted. It is an event.
- **Device reports are packaged each run, today too, before they are thinned.** They are thinned from 1 hour old, so
  a day that waits for its end has only each 10 minutes. Their day always starts from the cold day as it is, so
  it keeps each 5 minutes after the rows are thinned and deleted.
- **Treatments are built where the summaries are built** (`sitedata`), with the same code: the profile in force,
  the temp basals, and an extended bolus split over its time and over midnight. `data/db` cannot import that
  package, so it sets `db.TreatmentDaySeries` when the server starts.
- A day's treatment series are packaged when it ends, for the last 2 days, and again for a day with a treatment
  written. They are built from the rows alone.
- The phone's battery is the loop's phone's. A carer's phone reports its own battery, which is not packaged.

### Late data and edits

| Case | What happens |
| --- | --- |
| An app sends a record for a packaged day (a backfill, a new connector with 2 years of history) | It is written as a hot row, as today. The next run packages the day again, with what the day had. |
| A person deletes a CGM reading of a packaged day | Its step of the glucose series is cleared. |
| A person edits or deletes an event of a packaged day (step 4) | The day's event list is written again with the change. |

Thus a cold day is never "frozen". It is only compact.

## Hot days

`RETENTION_HOT_DAYS` says how many days are hot rows (default 31, `retention.DefaultHotDays`).

| Site | Hot days | Why |
| --- | --- | --- |
| Default | 31 | A month of each record as sent: more than the sync window of each app we know |
| Over its size limit (step 6) | Fewer, step by step | The limit holds without deleting information |
| Floor | 3 | Loops read hours; followers read 1 to 2 days |

## What apps get

Apps read through the Nightscout API. Most read the last hours or days, which are hot rows.

| Request | Hot days | Packaged days |
| --- | --- | --- |
| `entries` (CGM) | The rows | **Made from the glucose series:** one entry for each 5-minute step, with an ID made from its time |
| `treatments`: meals, manual boluses, notes, changes | The rows | Made from the day's event list, with their own IDs |
| `treatments`: automatic boluses | The rows | **Made from the insulin series:** one for each 5-minute step, less the doses of the event list |
| `treatments`: temp basals | The rows | None: the basal rate series does not say which part was a temp basal |
| `devicestatus` | The rows | None |
| API v3 `history` (changes since a time) | As today | Packaging is not a change, so nothing is sent again |
| A write or a delete by ID | As today | An event: found in its day's list. A CGM entry: by its time. |

- A tool that reads months (Nightscout Reporter, a clinic's export) gets every 5-minute reading and every meal and
  bolus, as today. It does not get each temp basal.
- A request that makes entries from many packaged days costs CPU. It needs a limit for each request, and the
  existing rate limits.
**Built: `entries`.** `ColdGlucoseReadings` (`data/db/cold_glucose.go`) is the reader of packaged glucose. The
API's search uses it (`SearchWithCold`):

- Unless `RETENTION_DELETE_ROWS` is `false`, and only for the part of a search before the hot days.
- A made entry is at the start of its 5-minute step. Its `_id` is the 8 hex digits of its time and
  `c01dc01dc01dc01d`: the shape of a Nightscout ID, and the same each time.
- A step that still has a row (a reading with a note) is given as the row, not made again.
- A search by date, type or glucose, newest first or oldest first, has made entries. A search by device, app, ID,
  or the time a record was written has rows only. So has a search sorted by `srvModified`.
- A made entry is read and deleted by its `_id`, which has its time. A delete clears its step of the cold day.
  It cannot be changed. A made treatment has no time in its `_id`, so it is not read or deleted by it.

**Built: `treatments`** (`treatments_cold.go`), by the same rules as `entries`:

- A made treatment is built from the cold events with its ID (`group_id`): a meal and its bolus are one treatment.
  It has its own `_id`, its type, its time and what its events kept.
- A search by date or by `eventType`, newest first or oldest first, has made treatments. A search by another field (carbs,
  insulin, `enteredBy`, duration) has rows only.
- An automatic bolus of a loop is made from the insulin series (`data/db/cold_automatic_doses.go`): one for each
  5-minute step, with the insulin of the step less the doses of the event list. See `REQUIREMENTS.md`,
  "Treatments of packaged days".
- A temp basal is not made. The basal rate series does not say which part was a temp basal.

`devicestatus` of packaged days is not made.

## What a person sees (when all steps are built)

- **Reports** (AGP, time in range, daily dose): the same, for any age, and right for a changed target range.
- **Day view of an old day:** the glucose line, IOB and COB, the insulin, basal and carbs totals, and each meal,
  bolus and note. Not each temp basal or automatic bolus.
- **Data pages:** hot rows as today. Older days show the event list, and a note for what is in series.
- **Download Data:** the cold days as CSV files, one for each series, and the events.
- **A "Storage" page:** what each policy keeps and loses.

## To look at the cold days

A site's admin opens **Cold Storage**, the last of the Data pages. It lists each cold day with what its bytes say
they are (version, shape, step) and its size, and opens a day to show each value. It filters by kind and date, and is
read only. See `REQUIREMENTS.md`, "Cold Storage page".

## What is lost

| What | When | Why it is acceptable |
| --- | --- | --- |
| A CGM reading's exact second, raw signal, and app | When its row is deleted | The 5-minute value is what all reports and standards use |
| The readings of a second source of the same glucose | When deleted | One reading for each 5 minutes is kept |
| Each temp basal and automatic bolus | When deleted | The rate and the insulin of each 5 minutes are kept |
| The loop's reasons and predictions | After 1 day (as today) | Only useful to look at the last hours |
| Each device report | By its schedule | IOB, COB, reservoir and batteries are series |
| The app's own IDs of a treatment | When deleted | No app we know uploads again after a month |
| Which app and device made an event | When deleted | The identity is kept |
| The alarm events that do not fit in 16 KB for a day: the pushes first | When packaged | A day holds some hundreds of them |

Nothing a person entered is lost. See Open question 1 for a way to lose nothing at all.

## Size of a site

A looping site, with the measured numbers:

| Part | Size |
| --- | --- |
| 31 hot days at about 370 KB (without device reports) | about 11.5 MB |
| Device reports, thinned as today | about 2 MB |
| Cold days, each year (about 2 KB a day) | about 0.7 MB |
| **After 1 year** | **about 14 MB** |
| **After 9 years** | **about 20 MB** |

- Today the same site is 20 MB after about 5 weeks.
- **The 31 hot days are more than half of 20 MB for a looping site.** The two changes below take them to about
  5.5 MB, and then the site is under 20 MB for 15 years or more.
- A site with a CGM and no loop is about 2 MB hot and 0.3 MB for each year.
- The cold sizes other than glucose and IOB are estimates.

## Hot rows can be cheaper too

Packaging does not help the hot days. Two changes, each on its own, make hot rows smaller:

1. **No `event_groups` row for an automatic record.** A temp basal and an automatic bolus with no notes carry
   nothing a person wrote. Their group row is 190 KB a day, a third of the site. The few fields an app needs back
   (its ID, `entered_by`) can be columns of the record.
2. **Fewer indexes on `event_groups`.** It has 12. Each partial unique index on a member's ID could be one index on
   one `member_id` column.

## Build order

Each step is one PR, and the site works after each one.

| Step | What | Reads change | State |
| --- | --- | --- | --- |
| 1 | `cold_days`, the versioned body, packaging of **glucose**, the delete rule | None | **Built** |
| 2 | The reader of packaged glucose; the Nightscout API makes `entries` from packaged days | `entries` | **Built** |
| 2b | A made entry is read and deleted by its `_id` | `entries` | **Built** |
| 2c | A search of `entries` oldest first has made entries | `entries` | **Built** |
| 2d | A search of `treatments` oldest first has made treatments | `treatments` | **Built** |
| 2e | The site's data pages say that older records are in Reports; the delete of rows is the default | Data pages | **Built** |
| 3 | Device reports fold into `iob`, `iob_basal`, `cob`, reservoir and battery series | None yet: the day view reads them in step 5 | **Built** |
| 4a | The treatment series: `basal_rate`, `insulin_bolus`, `insulin_basal`, `carbs` | None yet | **Built** |
| 4b | Events: the day's list | The Cold Storage page | **Built** |
| 4c | What is in force at the start of a day; a profile switch keeps its profile | The Cold Storage page | **Built** |
| 4d | The Nightscout API makes `treatments` from packaged days | `treatments` | **Built** |
| 4e | The delete of treatment and event rows older than the hot days; a packaged day keeps what it has when its rows are gone | Data pages | **Built** |
| 5a | A summary day built from the series of its cold days (`coldSummaryDaily`), for a day in any timezone | None yet | **Built** |
| 5b | Reports (AGP, time in range, daily dose) read the days built from series; a week or a month is built when read | Reports | **Built** |
| 5b2 | The Summaries page lists days, weeks and months built when read | The Summaries page | **Built** |
| 5c | **Remove the summaries:** the `summary_period` table, the freeze, the builds, **Regenerate summaries**. The stale marks are of cold days | Reports | **Built** |
| 6 | The delete of packaged rows is for all sites, with one number of hot days. The size limit's thinning changes only device reports. The site has no button to package it. | Usage page | **Built** |
| 7 | The Storage page; Download Data as CSV; cheaper hot rows | | |
| 8 | Alarm events: the `alarm_events` table, its own cold day, 7 hot days. The alarm check writes each alarm with its start and duration | None yet | **Built** |

`RETENTION_DELETE_ROWS` is `true` by default: the server deletes the packaged rows older than the hot days. Apps get
the glucose and the treatments of those days from the Nightscout API, the reports read them, and the site's data
pages say that only the hot days are listed.

## What this takes the place of

### Summaries (step 5)

Each field of `summary_period` can be built from cold days:

| Field | From |
| --- | --- |
| The day's glucose line; AGP; time in range and the bands; mean, SD, GMI; counts | The `glucose` series |
| Total daily dose, basal and carbs | `basal_rate`, `insulin_bolus`, `insulin_basal`, `carbs` |
| IOB and COB lines | The `iob` and `cob` series |
| Finger prick count | The day's events |

- An AGP of 90 days reads 90 small rows. It needs no stored AGP.
- **Removed:** the `summary_period` table, `frozen_at`, the builds for a new timezone or week start, **Regenerate
  summaries**, `background/summary_daily`, and `summaries_checked_at` of a site.
- **The stale mark is of cold days.** A record deleted for good, or moved to another day, leaves no row that says
  its day changed. The write sets `updated_at` of the day's cold days to 0. A report builds such a day from rows.
  The next run packages it again, and clears the mark. No row is deleted on a marked cold day, as the delete
  rule needs a cold day written after the row.
- **To keep:** the report maths (percentiles, bands). It reads series, not summary rows.
- **Which days are built from cold days** (`builtSummaryDays`): a day that ended before the UTC day before today.
  A later day is built from rows.
- **A day is never behind its data.** A day with data written since the site was last backed up (less one hour),
  which is when it was last packaged, is built from rows. One query finds those days.
- Unless `RETENTION_DELETE_ROWS` is `false`, a day older than the hot days is always built from cold days.
- A site's day is not a UTC day. `db.ColdSeries` reads a time range of a series from the UTC days it is in.
- What a day built from series does not have: a meter reading in its glucose line. Its count is from the rows.
- **A change a person can see:** the mean and SD are of the 5-minute values, not of each reading. A site with a
  1-minute sensor gets a small difference.

### Thinning (step 6)

This step took the place of truncation, which deleted old data.

| Before | With cold days |
| --- | --- |
| Device reports thinned (10 min, 20 min, hourly) and deleted after 30 days; `utils/thin` | **Kept, shorter.** A report is thinned to one each 5 minutes after an hour, and deleted after 7 days. Its numbers are series, packaged before. |
| A site over 1.5 times its limit: clear the JSON of device reports over a day old | **Kept for device reports only.** The JSON of treatments, doses and profile switches is not cleared. |
| The same site, if still over: delete readings and treatments over 90 days old | **Removed.** It lost data. A row is deleted only once its day is packaged, and that is for all sites. |
| The site's **Truncate** button | **Removed from the site.** The control site's **Package** runs the site job for one site now, for all its data. It does nothing that the job does not do. |
| Delete loop settings no record refers to | **Kept**, in the site job's thinning. |
| Vacuum | **Kept**, for all sites: the job shrinks a DB when 10% or more of it is free pages. |
| The size limit, writes refused at 4 times the limit, the abuse score | **Keep.** Packaging does not help a site that writes too many rows today. |


## Open questions

1. **Lose nothing: an archive.** Before a day's rows are deleted, write them, as sent, to a compressed file for
   each month in the site's S3 folder. "Deleted" then means "not in the site DB", not "gone", and a month could be
   read back. It needs S3, storage for each site, and a way to restore. Is this wanted, as an option of a site?
2. **Hot days:** is 3 a safe floor for each app (AAPS, Trio, Loop, xDrip+)?
3. **Temp basals to apps:** for a packaged day, send one temp basal for each hour, or none?
4. **`iob_basal`:** keep it, or only total IOB?
5. **Profiles:** each profile switch keeps its profile, and each day has it again when it is in force. This was
   chosen over a table that keeps each profile one time: one table, and a day is read alone.
6. **Events for 20 years:** 10 events a day are the largest part of a cold day. Is that acceptable for ever, or
   do events older than N years become counts?
7. **A site's own setting:** can a person choose more hot days if their DB has space?
