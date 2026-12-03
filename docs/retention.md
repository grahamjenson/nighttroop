# Retention: hot rows and cold days

```mermaid
flowchart LR
    write["An app or a person writes a record"] --> hot["Hot rows: the tables"]
    hot -- "The site job packages the day" --> cold["cold_days"]
    hot -- "Older than the hot days" --> deleted["The row is deleted"]
    hot --> api["Nightscout API"]
    cold --> api
    hot --> reports["Reports"]
    cold --> reports
    hot --> pages["Data pages"]
    cold --> storage["Cold Storage page"]
```

| Word | Meaning |
| --- | --- |
| **Hot row** | One row for each record, as the app sent it, with indexes. |
| **Hot days** | The newest days, which have hot rows: 31 (`RETENTION_HOT_DAYS`). |
| **Cold day** | One row of `cold_days` for each kind of data for each UTC day, as packed bytes. All days have them. |
| **Package** | Write the cold days of a day from its hot rows. |
| **Pack** | Make bytes from the values of a day. |

- The server packages a day after it ends, and again when its rows change. Thus a cold day is never final.
- The server deletes the packaged rows older than the hot days, unless `RETENTION_DELETE_ROWS` is `false`.
- One job does this for all tables, from one table of policies (`data/retention/policy.go`).
- [Not built](#not-built) lists the parts of the plan that are not built.

| Who reads | Hot days | Older days |
| --- | --- | --- |
| Nightscout API | Rows | `entries` and `treatments` made from cold days. See [What apps get](#what-apps-get). |
| Reports | Cold days, or rows for a day not packaged yet. See [Summaries](#summaries). | Cold days |
| Data pages | Rows | Nothing |
| Cold Storage page, Alarm Events page | Cold days (Alarm Events: also rows) | Cold days |

## The size of rows, measured

A test wrote 7 days of a looping site into a site DB: a CGM, two phones that report, a temp basal each 5 minutes
and an automatic bolus each 10 minutes. SQLite's `dbstat` gave the size of each table, with its indexes.

| Table | Rows a day | Bytes a row | KB a day |
| --- | --- | --- | --- |
| `device_reports` (before the thinning) | 576 | 406 | 229 |
| `event_groups` | 440 | 442 | 190 |
| `glucose_readings` | 290 | 222 | 63 |
| `temp_basals` | 288 | 189 | 53 |
| `insulin_doses` | 152 | 192 | 29 |
| All tables | | | **595** |

- The loop status of the test is small. A real loop status is up to 8 KB, so a real site writes more.
- A row is about 200 bytes, whatever is in it. A glucose reading is 2 bytes of information.
- A treatment is two rows: the `event_groups` row of a temp basal (442 bytes, 12 indexes) and the temp basal (189
  bytes).
- A day of a looping site is about 370 KB as rows (without device statuses), and about 2 KB as cold days (estimate).
- A year is 135 MB as rows, and about 0.7 MB as cold days (estimate).

## Five rules

1. **Each table has a shape**, which says what packaging does to its rows. A table with no policy fails a test
   (`TestEveryTableHasAPolicy`).
2. **A cold day is the truth, not a summary.** Reports are built from cold days, and can be built again at any time.
3. **A row is deleted only if its cold day was written after the row was last written.**
4. **One reader.** Pages, reports and the API ask one function for a series or for the events of a time range.
5. **Each policy says what is lost**, in words a person can read.

## Shapes

| Shape | What it is | Packaging does | Tables |
| --- | --- | --- | --- |
| `series` | A number on a clock: a CGM's glucose, a loop's IOB | Folds the rows into series on a grid | `glucose_readings`, `temp_basals`, `device_reports` |
| `events` | What a person did or decided, a few each day | Puts the rows into the day's event list, with the columns the policy keeps. Folds numbers into series. | `insulin_doses`, `food_intakes`, `activities`, `temp_targets`, `profile_switches`, `notification_events`, `event_groups` |
| `events`, in its own cold day | What happened to an alarm | Puts the rows into the day's alarm event list (see [Alarm events](#alarm-events)) | `alarm_events` |
| `dictionary` | A value many records repeat | Kept one time, by its hash, while a record refers to it | `loop_settings` |
| `config` | A list a person manages | Never packaged | `food_presets`, `profile_presets`, `general_settings` |
| `derived` | Built from the other tables | A cache. Built again when needed. | None |
| `cold` | The cold days | Already small | `cold_days` |

- A table can give two shapes. `glucose_readings` gives the `glucose` series from its `sgv` readings. Its finger
  pricks (`mbg`), the glucose of its treatments (`treatment`) and its readings with a note are events.

## Cold days

`cold_days` has one row for each `kind` (a series such as `glucose`, `events`, or `alarm_events`) and `date`:

- The key is `(kind, date)`, so a year of one series is 365 rows that are side by side on disk.
- **`date` is a UTC day.** A change of the site's timezone, or of the clocks, changes nothing that is stored. A
  local day is read from the two UTC days it is in.
- `body` is packed bytes, not JSON, and at most 16384 bytes.
- `updated_at` is when the day was last packaged.

### The first bytes: version and shape

| Byte | What | Values |
| --- | --- | --- |
| 1 | Version | A series: `1`. Events: `2` (`1` is still read). |
| 2 | Shape | `1` series, `2` events |
| 3 | How a series was packed | bit 1: change of the change; bit 2: DEFLATE |
| Then, for a series | Step in seconds, scale, number of steps | 3 varints |

- A body is read by what it says it is, not by what the policy is now. Thus old days are still read with their own
  step.
- To change the form, add a version and read each old version as it was written. Never change what an old version
  means. A day gets the new version only when it is packaged again.
- A body with a version, a shape or a packing the code does not know is an error.

### A series

A series is one number through the day on a grid: one value for each step, or none.

| Series | From | Step | Kept to | A step holds |
| --- | --- | --- | --- | --- |
| `glucose` | `glucose_readings` (CGM, `sgv`) | 5 min | 1 mg/dL | The newest reading of the best source |
| `iob`, `iob_basal`, `cob` | `device_reports` | 5 min | 0.01 U, 0.1 g | The newest device status |
| `basal_rate` | The profile, its switches, and `temp_basals` | 5 min | 0.001 U/hr | The mean rate in force |
| `insulin_bolus` | `insulin_doses` | 5 min | 0.001 U | The total: a loop's and a person's boluses, an extended one as it is given |
| `insulin_basal` | `insulin_doses` of basal insulin | 5 min | 0.001 U | The total of long acting insulin injected |
| `carbs` | `food_intakes` | 5 min | 0.1 g | The total |
| `pump_reservoir`, `pump_battery`, `phone_battery` | `device_reports` | 1 hour | | The newest device status |
| `pump_suspended` | `device_reports` | 5 min | 1 | 1 if the newest device status says the pump is suspended, 0 if it says it is not |

- Treatments are on the 5-minute grid. A day in India (+5:30) or Nepal (+5:45) starts in the middle of a UTC hour,
  and its daily dose is exact from 5-minute values.
- The basal given in a day is the sum of its `basal_rate` values divided by 12, with `insulin_basal`.
- A step with no insulin or carbs has no value, so these series are a few bytes on most days.
- The manual boluses are also events. Thus the boluses of a loop are `insulin_bolus` less those.
- `phone_battery` is of the loop's phone. A carer's phone reports its own battery, which is not packaged.
- A new series is one line in the policy table. It needs no column and no migration.

`PackGrid` (`data/retention/grid.go`) packs a day:

1. One bit for each step: it has a value, or not.
2. Each value as a whole number (value × scale), written as its change from the value before, or as the change
   of that change.
3. DEFLATE over the result.
4. It tries each way and keeps the smallest.

A day of glucose (276 readings, an hour with none) is 61,272 bytes as rows with indexes, 1,122 bytes as JSON, and
173 bytes packed. A day of IOB is 107 bytes packed in the test.

### The day's events

`kind = 'events'` is the list of the day's events: meals, manual boluses, finger pricks, notes, temp targets,
profile switches, site and sensor changes (`packageEventsDay`, `data/db/package_events.go`).

- The body has shape `2`: JSON, with DEFLATE when that is smaller.
- A treatment and its `event_groups` row become one entry.
- An event is `k` (its table) and each column that its table's policy keeps (`Keep` in `policy.go`) and that has a
  value. A test checks that each `Keep` column is real.
- The columns of an event's treatment (`group_type`, `entered_by`) are added where the event has none of that name.
  So is `group_id`, the treatment's own ID, which an app knows it by.
- Automatic records (temp basals, a loop's boluses) are not in the list. They are in the series.
- A CGM reading is in the list only if it has a note.
- A treatment's glucose (`reading_type` `treatment`) is in the list, not in the `glucose` series, whatever its
  `glucoseType`. Thus it is not merged with a CGM reading near it, and the CGM reading is not deleted.
- An AAPS running mode (an `OpenAPS Offline`) keeps its `mode`, `auto_forced`, `reasons`, `original_duration_ms`
  and `duration_ms`. If AAPS gets one without them, it reads the loop as disabled with no end.

A cold day holds 16 KB packed: some thousands of events. If a day has more:

- The most important are kept, and the body says how many are not (`dropped`). The server logs a warning.
- The rows of all of them are deleted.
- The order: food and insulin a person gave; a meter reading or a reading with a note; a profile switch or a temp
  target; a treatment with no event (example: a site change); an activity; a notification.
- In one group, the oldest are kept first. What was in force when the day started is always kept.

### What is in force when a day starts

A profile set in March is in force in June, and a temp target can go past midnight. Thus the events of a day have
two lists (version 2 of the body), and each cold day is read alone:

```json
{"in_force":[{"k":"profile_switches","id":"…","name":"Sick day","basal_rates_json":"[…]"}],
 "events":[{"k":"food_intakes","id":"…","carbs":45}]}
```

- `in_force` is: the newest profile switch with no end; each newer profile switch with an end not yet reached;
  and the newest temp target, if it is not over.
- A day with no event of its own is packaged if something is in force. For this, each run packages the last 2 days
  that ended.
- An AAPS running mode is not in `in_force`. Its row is kept while it is in force
  ([When a row is deleted](#when-a-row-is-deleted)), so an app reads it as a row.
- The length of a running mode is `original_duration_ms`. If it has none, its length is its duration. A length of 0
  is no end.

### A profile switch keeps its profile

A profile switch event has the profile it was made with: its basal rates, ratios, sensitivities, targets, DIA,
units and timezone. The profile is in the event, not in a table of its own.

- Each day has the profile again in `in_force`. DEFLATE makes the copies in one day small. The copies in other days
  are not shared.
- This is about 0.3 to 0.5 KB a day for a site with a profile switch in force (an estimate).

### Alarm events

`alarm_events` has one row for each thing that happens to an alarm of an identity: when it started (`occurred_at`),
how long it lasted (`duration_ms`), and when the row was last written (`updated_at`).

| `kind` | What | `duration_ms` | `details_json` | Written by |
| --- | --- | --- | --- | --- |
| `alarm` | The alarm was active from `occurred_at` | Not set while the alarm is active (the row is open). Set when the alarm stops. | The rule (`rule`) and the settings that made it true (`vars`). `closed` is `cleanup` if the cleanup closed the row. | The alarm check |
| `snoozed` | The identity had the alarm snoozed from `occurred_at` | How long the snooze is. Made shorter if a new snooze replaces it. | None | The alarm banner, and a Nightscout ack |
| `pushed` | The server sends, or cannot send, a push notification of the alarm | Never set | The registration (`registration_id`, `app`), `notification` (`started`, `repeated`, `cleared`), `collapse_id`, and `error` if not sent | The alarm check, after it |

**The close.** When an alarm stops, the alarm check sets the `duration_ms` of its open row in one update, with no
read. The index `alarm_events_open_idx` has only the open rows.

**The cleanup** closes an open row whose alarm is not active. A row stays open if the server stops while its alarm
is active (the live DB has the active alarms only while the server runs), or if its close fails. The cleanup writes
`"closed":"cleanup"` into `details_json`, because the end is not exact.

| When | What the cleanup closes | The end it writes |
| --- | --- | --- |
| An alarm starts | Each open row of that identity and type, in one update with no read | The start of the new row |
| The first check of a site after the server starts | Each open row of the site that is not an active alarm of the live DB | The time of that check |
| The first check of a site that does not fail, after a check of the site that failed | The same | The time of that check |

**A snooze ends early only when a new snooze of the same identity and alarm replaces it.** The alarm check does
not end a snooze when the alarm stops, or when a louder alarm starts.

**The cold day** (`packageAlarmEvents`, `data/db/alarm_events.go`):

- The rows are hot for 7 days (`retention.AlarmEventsHotDays`), as a device status is. If `RETENTION_HOT_DAYS` is
  less than 7, they are hot for that number of days.
- The kind is `alarm_events`, with shape `2`: the events, the oldest first, and nothing in force. Thus the alarms of
  a day use no space of the meals and doses of that day.
- A day is packaged after it ends, when a row of it was written since the last run (`updated_at`). A row is of the
  UTC day it started in, for any duration.
- An event keeps its `id`, `occurred_at`, `duration_ms`, `identity_id`, `alarm_type`, `kind` and `details_json`.
- A day older than its hot days that has a cold day does not have all its rows. When it is packaged again, it keeps
  the events of its cold day, and each row replaces the event with its `id`. Thus a row that was open and is now
  closed is written closed, and is then deleted.
- If a day has more than 16 KB packed, the rule is that of [the day's events](#the-days-events). The order: the
  `alarm` and `snoozed` events, those of the loudest alarm first (urgent low, low, low predicted, urgent high, high,
  rising fast, falling fast, no data, device battery); then each push.
- A cold day written before `duration_ms` has events of the kinds `started` and `cleared`, and `snoozed` events
  with `until_at`. There is no converter, because no server in production has such a day. The reader does not give
  the events of a kind it does not know.

**The reader** is `db.AlarmEvents`: the alarm events of a time range, of one identity or of the site, the newest
first. It reads the rows and the cold days, and gives each event one time.

**The page** is Alarm Events (`/data/alarm-events`). It shows the events of the reader to an admin of the site.

## Packaging

Packaging runs for each site before its backup, with the thinning of its device statuses (`packageDays`,
`data/db/package.go`).

1. Find the UTC days that ended and had a row written, changed or deleted since the last run. A site that was
   never packaged has all its days.
2. For each day, read its rows and build each series and the event list from the policies.
3. If the day is older than the hot days, start from the cold day as it is: a row written since replaces its step,
   and a deleted row clears its step. If not, build the day from its rows only.
4. Read the new cold day back. It must be equal to what was built. If not, write nothing.
5. Write the cold day.
6. Delete rows ([When a row is deleted](#when-a-row-is-deleted)).

- Each day is one write, so a run can stop after a day and continue later.
- **Device statuses are packaged each run, today too, before they are thinned.** Their day always starts from the
  cold day as it is. Thus it keeps each 5 minutes after the rows are thinned and deleted.
- **Treatment series are built where the summaries are built** (`sitedata`), with the same code: the profile in
  force, the temp basals, and an extended bolus split over its time and over midnight. `data/db` cannot import that
  package, so it sets `db.TreatmentDaySeries` when the server starts.
- The treatment series of a day are packaged when it ends, for the last 2 days, and again for a day with a
  treatment written. They are built from the rows alone.
- The events of a day are built from its rows alone. Thus a day whose rows are deleted is not packaged again.

### Late data and edits

| Case | What happens |
| --- | --- |
| An app sends a record for a packaged day (a backfill, a new connector with 2 years of history) | It is written as a hot row. The next run packages the day again, with what the day had. |
| A person deletes a CGM reading of a packaged day | Its step of the glucose series is cleared. |
| A person edits or deletes an event of a packaged day | The day's event list is written again with the change. |

## When a row is deleted

```mermaid
flowchart TD
    off{"Is RETENTION_DELETE_ROWS false?"} -- Yes --> stay["The row stays"]
    off -- No --> old{"Is the row older than its hot days?"}
    old -- No --> stay
    old -- Yes --> packaged{"Was its cold day written after the row?"}
    packaged -- No --> stay
    packaged -- Yes --> kept{"Is it a row that is kept?"}
    kept -- Yes --> stay
    kept -- No --> wait{"Does it wait 24 hours?"}
    wait -- No --> gone["The row is deleted"]
    wait -- "Yes, and the cold day is 24 hours old" --> gone
    wait -- "Yes, and the cold day is newer" --> later["A later run deletes it"]
```

| Rows | Cold day that must have them | Wait 24 hours (`db.PackagedSettle`) |
| --- | --- | --- |
| CGM readings | `glucose` | No |
| `alarm_events` | `alarm_events` | No: nothing is made from these rows |
| An activity, temp target or note, with a treatment of only those events or of none | `events` | No |
| Other rows of `event_groups`, `insulin_doses`, `food_intakes`, `temp_basals`, `temp_targets`, `activities`, `notification_events`, `profile_switches` | `events` | Yes |

Rows that are kept:

| Row | Why |
| --- | --- |
| A row of the hot days, of any table | The pages and the apps read them as rows. |
| A CGM reading with a note, or one a treatment refers to | It is an event. |
| A meter reading | It is an event, not a part of the glucose series. |
| An open `alarm` row. There is at most one for each identity and type. | It stays a row until it is closed, and its day's cold day has it as open. |
| The newest profile switch with no end, before the hot days. A profile switch with an end in the hot days. | The basal rate of the hot days is read from it. |
| The newest AAPS running mode (an `OpenAPS Offline`) with no end, before the hot days. One with an end in the hot days. | AAPS reads the newest as the mode of the loop now. |
| An event of a treatment that stays | A treatment is deleted first, then each event that no treatment refers to. |
| A row written later for a day that is not packaged again | The Nightscout API gives it with the day's made treatments. |

The rules for treatments and events:

| Rule | Why |
| --- | --- |
| A day's `events` cold day is written last, after its treatment series. | It is the mark that the day is packaged. |
| The 24-hour wait | A backfill writes a day's rows over some runs, and the carbs, insulin and basal rate series are made from rows. |
| A cold day packaged again with no change, and no row of its day written since, is not written again. | Its age stays, so a second Package does not make the wait start again. |
| A day older than the hot days, with an `events` cold day 24 hours old, is not packaged again. | Its rows are not all there. |
| A day packaged again starts from its `events` cold day and keeps its activities, temp targets and notes (`mergeEvents`), merged by ID. | Their rows can be deleted with no wait. |
| A merged event is kept only if no row has its ID, deleted or not. | An event that a person deleted, or moved to another day, is not brought back. |

## Hot days

`RETENTION_HOT_DAYS` says how many days are hot rows, for all sites.

| | Hot days | Why |
| --- | --- | --- |
| Default (`retention.DefaultHotDays`) | 31 | More than the sync window of each app we know |
| Minimum (`retention.MinHotDays`) | 3 | Loops read hours; followers read 1 to 2 days |

## What apps get

Apps read through the Nightscout API. Most read the last hours or days, which are hot rows.

| Request | Hot days | Packaged days |
| --- | --- | --- |
| `entries` (CGM) | The rows | **Made from the glucose series:** one entry for each 5-minute step, with an ID made from its time |
| `treatments`: meals, manual boluses, notes, changes | The rows | Made from the day's event list, with their own IDs |
| `treatments`: automatic boluses | The rows | **Made from the insulin series:** one for each 5-minute step, less the doses of the event list |
| `treatments`: temp basals | The rows | None: the basal rate series does not say which part was a temp basal |
| `devicestatus` | The rows | None |
| API v3 `history` (changes since a time) | No change | Packaging is not a change, so nothing is sent again |
| A write or a delete by ID | No change | An event: found in its day's list. A CGM entry: by its time. |

- A request that makes entries from many packaged days uses CPU. It needs a limit for each request, and the
  existing rate limits.
- The API makes entries and treatments only for the part of a search before the hot days, and not if
  `RETENTION_DELETE_ROWS` is `false`.

**`entries`** (`ColdGlucoseReadings` in `data/db/cold_glucose.go`, used by `SearchWithCold`):

- A made entry is at the start of its 5-minute step. Its `_id` is the 8 hex digits of its time and
  `c01dc01dc01dc01d`: the shape of a Nightscout ID, and the same each time.
- A step that still has a row (a reading with a note) is given as the row.
- A search by date, type or glucose, newest first or oldest first, has made entries.
- A search by device, app, ID, or the time a record was written has rows only. So has a search sorted by
  `srvModified`.
- A made entry is read and deleted by its `_id`. A delete clears its step of the cold day. A made entry cannot be
  changed.

**`treatments`** (`treatments_cold.go`):

- A made treatment is built from the cold events with its ID (`group_id`): a meal and its bolus are one treatment.
  It has its own `_id`, its type, its time and what its events kept.
- A made treatment has no time in its `_id`, so it is not read or deleted by it.
- A search by date or by `eventType`, newest first or oldest first, has made treatments.
- A search by another field (carbs, insulin, `enteredBy`, duration) has rows only.
- The code for an automatic bolus is `data/db/cold_automatic_doses.go`. See `REQUIREMENTS.md`, "Treatments of
  packaged days".

## What a person sees (when all steps are built)

- **Reports** (AGP, time in range, daily dose): the same, for any age, and correct for a changed target range.
- **Day view of an old day:** the glucose line, IOB and COB, the insulin, basal and carbs totals, and each meal,
  bolus and note. Not each temp basal or automatic bolus.
- **Data pages:** hot rows. Older days show the event list, and a note for what is in series.
- **Download Data** and **a "Storage" page:** see [Not built](#not-built).

Built: the site's data pages show only rows, and say that older records are in Reports.

## To look at the cold days

1. Sign in as an admin of the site.
2. Open **Cold Storage**, the last of the Data pages.
3. Filter by kind and date.
4. Open a day to see each value.

The page is read only. It shows what the bytes of each cold day say they are (version, shape, step) and its size.
See `REQUIREMENTS.md`, "Cold Storage page".

## What is lost

| What | When | Why it is acceptable |
| --- | --- | --- |
| A CGM reading's exact second, raw signal, and app | When its row is deleted | The 5-minute value is what all reports and standards use |
| The readings of a second source of the same glucose | When deleted | One reading for each 5 minutes is kept |
| Each temp basal and automatic bolus | When deleted | The rate and the insulin of each 5 minutes are kept |
| The loop's reasons and predictions | After 1 day | Only useful to look at the last hours |
| Each device status | By its schedule ([Thinning](#thinning-step-6)) | IOB, COB, reservoir and batteries are series |
| The app's own IDs of a treatment | When deleted | No app we know uploads again after a month |
| Which app and device made an event | When deleted | The identity is kept |
| The alarm events that do not fit in 16 KB for a day: the pushes first | When packaged | A day holds some hundreds of them |

Nothing a person entered is lost. See [Open questions](#open-questions), 1, for a way to lose nothing at all.

## Size of a site

A looping site, with the measured numbers:

| Part | Size |
| --- | --- |
| 31 hot days at about 370 KB (without device statuses) | about 11.5 MB |
| Device statuses, thinned | about 2 MB |
| Cold days, each year (about 2 KB a day) | about 0.7 MB |
| **After 1 year** | **about 14 MB** |
| **After 9 years** | **about 20 MB** |

- The 31 hot days are more than half of 20 MB for a looping site.
- A site with a CGM and no loop is about 2 MB hot and 0.3 MB for each year.
- The cold sizes other than glucose and IOB are estimates.

## Summaries

There is no table of summaries. A report builds each day from cold days:

| Field | From |
| --- | --- |
| The day's glucose line; AGP; time in range and the bands; mean, SD, GMI; counts | The `glucose` series |
| Total daily dose, basal and carbs | `basal_rate`, `insulin_bolus`, `insulin_basal`, `carbs` |
| IOB and COB lines | The `iob` and `cob` series |
| Finger prick count | The day's events |

- An AGP of 90 days reads 90 small rows. A week or a month is built when read.
- **Built from cold days** (`builtSummaryDays`): a day that ended before the UTC day before today. A later day is
  built from rows.
- **A day is never behind its data.** The site was last packaged when it was last backed up. A day with data
  written since then (less one hour) is built from rows. One query finds those days.
- Unless `RETENTION_DELETE_ROWS` is `false`, a day older than the hot days is always built from cold days.
- A site's day is not a UTC day. `db.ColdSeries` reads a time range of a series from the UTC days it is in.
- A day built from series has no meter reading in its glucose line. Its count is from the rows.
- The mean and SD are of the 5-minute values, not of each reading. A site with a 1-minute sensor gets a small
  difference.

**The stale mark:**

1. A record deleted for good, or moved to another day, leaves no row that says its day changed.
2. Thus the write sets `updated_at` of the day's cold days to 0.
3. A report builds such a day from rows.
4. The next run packages the day again, and clears the mark.
5. No row is deleted on a marked cold day: the delete rule needs a cold day written after the row.

### Thinning (step 6)

The site job thins before each backup:

| What | Rule |
| --- | --- |
| Device statuses | One each 5 minutes after an hour. Deleted after 7 days. Their numbers are series, packaged before. |
| A site over 1.5 times its size limit | The JSON of device statuses over a day old is cleared. The JSON of treatments, doses and profile switches is not. |
| Loop settings | Those no record refers to are deleted ([docs/loop_settings.md](loop_settings.md#thinning)). |
| Vacuum | The job shrinks a DB when 10% or more of it is free pages. |

- No reading or treatment is deleted because a site is over its limit. A row is deleted only after its day is
  packaged, and that is for all sites.
- The site has no button to package it. The control site's **Package** runs the site job for one site.
- The size limit, the refusal of writes at 4 times the limit, and the abuse score stay: packaging does not help a
  site that writes too many rows today.

## Not built

- **The Storage page:** what each policy keeps and loses.
- **Download Data as CSV:** the cold days, one file for each series, and the events.
- **Cheaper hot rows.** Packaging does not help the hot days. Two changes, each on its own, make the 31 hot days
  about 5.5 MB. The site is then under 20 MB for 15 years or more.
  1. No `event_groups` row for an automatic record. A temp basal and an automatic bolus with no notes have nothing
     a person wrote. Their group rows are 190 KB a day, a third of the site. The few fields an app needs back (its
     ID, `entered_by`) can be columns of the record.
  2. Fewer indexes on `event_groups`. It has 12. Each partial unique index on a member's ID could be one index on
     one `member_id` column.

## Open questions

1. **Lose nothing: an archive.** Before the rows of a day are deleted, write them, as sent, to a compressed file for
   each month in the site's S3 folder. A month could be read back. It needs S3, storage for each site, and a way to
   restore. Is this wanted, as an option of a site?
2. **Hot days:** is 3 a safe minimum for each app (AAPS, Trio, Loop, xDrip+)?
3. **Temp basals to apps:** for a packaged day, send one temp basal for each hour, or none?
4. **`iob_basal`:** keep it, or only total IOB?
5. **Events for 20 years:** 10 events a day are the largest part of a cold day. Is that acceptable for ever, or
   do events older than N years become counts?
6. **A site's own setting:** can a person choose more hot days if their DB has space?
