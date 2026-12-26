# Retention: hot rows and cold days

| Word | Meaning |
| --- | --- |
| **Hot row** | One row for each record, as the app sent it. |
| **Hot days** | The newest days, which have hot rows: 31 (`RETENTION_HOT_DAYS`). |
| **Cold day** | One row of `cold_days` for each kind of data for each UTC day, as packed bytes. |
| **Package** | Write the cold days of a day from its hot rows. |

- The site job packages each site before its backup, at most every hour. It then deletes rows and thins.
- A day is packaged after it ends, and again when its rows change. A cold day is kept for the life of the site.
- A row is deleted only if its cold day was written after the row was last written.
- The alarm machines and their transitions are not in the site DB, and are not packaged. The workflow DB keeps a
  transition 90 days. See [docs/alarms.md](alarms.md#retention).

## What reads rows and what reads cold days

| Reader | Hot days | Older days |
| --- | --- | --- |
| Nightscout API | Rows | `entries` and `treatments` made from cold days ([What apps get](#what-apps-get)) |
| Reports, summaries | Cold days for a day that ended before yesterday (UTC). Rows for a later day, and for a day written since the last package. | Cold days |
| Data pages | Rows | Nothing. Each page says so, with a link to Reports. |
| Cold Storage page (a site admin, read only) | Cold days | Cold days |

- Report rules: `REQUIREMENTS.md`, [Days built when read](../REQUIREMENTS.md#days-built-when-read).
- A report's mean and SD are of the 5-minute values. A glucose line from cold days has no meter reading.
- If a record is deleted for good, or moved to another day, the server marks the cold days of that day
  (`updated_at` 0). Reports read a marked day from rows. The next run packages it again. No row of it is deleted
  before that.

## The policy of each table

`data/retention/policy.go` has the policy of each table. A table with no policy fails `TestEveryTableHasAPolicy`.

| Table | Hot days | Packaged as | Rows deleted | Never deleted |
| --- | --- | --- | --- | --- |
| `glucose_readings` | 31 | CGM (`sgv`): the `glucose` series. Meter readings, treatment glucose and readings with a note: events. | CGM readings | A meter reading. A CGM reading with a note, or one a treatment refers to. |
| `device_reports` | 7, thinned after 1 hour | The `iob`, `iob_basal`, `cob`, `pump_suspended`, `pump_reservoir`, `pump_battery`, `phone_battery` series | All, by [Thinning](#thinning-step-6) | |
| `temp_basals` | 31 | The `basal_rate` series | After the 24-hour wait | |
| `insulin_doses` | 31 | The `insulin_bolus` and `insulin_basal` series. Manual doses: also events. | After the wait | |
| `food_intakes` | 31 | The `carbs` series, and events | After the wait | |
| `activities`, `temp_targets`, `notification_events` | 31 | Events | An activity, temp target or note: no wait. Others: after the wait. | |
| `profile_switches` | 31 | Events, each with its profile | After the wait | The newest with no end, before the hot days. One with an end in the hot days. |
| `event_groups` (a treatment) | 31 | One entry with its event | With its events | The newest AAPS running mode (`OpenAPS Offline`) with no end. One with an end in the hot days. |
| `loop_settings` | | Not packaged | When no record refers to a set ([docs/loop_settings.md](loop_settings.md#thinning)) | Each app's last seen set |
| `food_presets`, `profile_presets`, `general_settings` | | Not packaged | Never | |

### Series

One value for each step of a UTC day, or none.

| Series | Step | Kept to | A step holds |
| --- | --- | --- | --- |
| `glucose` | 5 min | 1 mg/dL | The newest CGM reading of the best source |
| `iob`, `iob_basal`, `cob` | 5 min | 0.01 U, 0.1 g | The newest device status |
| `pump_suspended` | 5 min | 1 | 1 or 0, from the newest device status that says |
| `pump_reservoir`, `pump_battery`, `phone_battery` | 1 hour | | The newest device status. The phone is the loop's phone, not a carer's. |
| `basal_rate` | 5 min | 0.001 U/hr | The mean rate in force: the profile, its switches and the temp basals |
| `insulin_bolus` | 5 min | 0.001 U | The total: a loop's and a person's boluses, an extended one as it is given |
| `insulin_basal` | 5 min | 0.001 U | The total of long acting insulin injected |
| `carbs` | 5 min | 0.1 g | The total |

### Events

`kind = 'events'` is the list of what a person did in the day: meals, manual boluses, finger pricks, notes, temp
targets, profile switches, site and sensor changes.

- An event keeps the columns its policy names (`Keep`), and its treatment's `group_id`, `group_type` and `entered_by`.
- Automatic records (temp basals, a loop's boluses) are in the series only.
- An AAPS running mode keeps its `mode`, `auto_forced`, `reasons`, `original_duration_ms` and `duration_ms`. Without
  them, AAPS reads the loop as disabled with no end.
- Each day also has what was in force at its start (`in_force`): the profile switches not ended, and the newest temp
  target if it is not over. Thus each cold day is read alone.
- A profile switch keeps its profile. This is about 0.3 to 0.5 KB a day (an estimate).

## Packaging

Rules: `REQUIREMENTS.md`, [Packaging of old days](../REQUIREMENTS.md#packaging-of-old-days). Code: `packageDays`
in `data/db/package.go`.

| Case | What happens |
| --- | --- |
| A day ends | The next run packages it. Today is not packaged, except device statuses. |
| Device statuses | Packaged each run, today too, before they are thinned. |
| An app sends a record for a packaged day (example: a backfill) | It is a hot row. The next run packages the day again. |
| A person deletes a CGM reading of a packaged day | Its step of the series is cleared. |
| A person edits or deletes an event of a packaged day | The event list is written again. |
| The day is older than the hot days | The run starts from the cold day as it is. A row written since replaces its step or event. |
| The day is older than the hot days and its `events` cold day is 24 hours old | It is not packaged again. A row written later stays a row. |
| The new cold day, read back, is not equal to what was built | Nothing is written. |

## When a row is deleted

- The rows that are kept, and the rows that wait, are in [The policy of each table](#the-policy-of-each-table).
- The cold day of a treatment or event row is the day's `events` cold day. It is written last, after the series.
- The 24-hour wait (`db.PackagedSettle`) is there because a backfill writes the rows of a day over some runs.
- A cold day packaged again with no change is not written again, so the wait does not start again.
- A treatment is deleted first, then each event that no treatment refers to.
- An event of a cold day is kept on a new package only if no row has its ID, deleted or not. Thus a deleted event
  does not come back.
- Rules: `REQUIREMENTS.md`, [Delete of packaged treatments](../REQUIREMENTS.md#delete-of-packaged-treatments).

## Workflow records of one site

The alarm history of a site is in the records of its workflows, in the workflow DB. It is not in the site DB.

- Each workflow keeps at most its 10,000 newest records.
- A site has its own number if a control admin sets `max_workflow_records` in its control settings, from 100 to
  100,000.
- A lower number deletes the oldest records of each workflow of the site, at most 100 at each step. The deleted
  records do not come back.
- A higher number deletes nothing.
- Rules: [docs/alarms.md](alarms.md#retention).

## Hot days of one site

A site has its own hot days if a control admin sets `retention_hot_days` in its control settings
(`sites.control_settings_json` in the control DB). If not, it has `RETENTION_HOT_DAYS`.

The server calculates one time for a site, the start of its hot days. It deletes packaged rows before this time, and
it reads the days before this time from cold days. Thus the delete and the read always agree.

| Change | Result |
| --- | --- |
| Fewer hot days | Reads use the cold days of the older days at once. A reading that is still a row is given one time. The next packaging run deletes the rows. |
| More hot days | Deleted rows do not come back. The start of the hot days stays where it was, and 1 day later, until the new number of days is after it. The control settings keep this time as `retention_cold_before`. |
| `RETENTION_HOT_DAYS` changes | Only the sites with no hot days of their own change. |

**Warning:** Do not make `RETENTION_HOT_DAYS` larger on a server that deleted rows. No `retention_cold_before` is set
for an environment change, so the days between the old and the new start are not read until they are older than the new hot days.
Set the hot days of each site on the control site.

## Limits

- `RETENTION_HOT_DAYS`: default 31, minimum 3. It is the number of hot days of each site with none of its own.
- A control admin can set the hot days of one site, from 3 to 3650, on the site's page of the control site. See
  [Hot days of one site](#hot-days-of-one-site).
- `RETENTION_DELETE_ROWS` is one value for all sites.
- A series on a page has at most 31 days (`MaxRange` in `modules/sugarql/series.go`). The hot days do not change this.
- The body of a cold day is at most 16384 bytes packed. Measured, one day holds one of these:
  - About 500 short events (example: a meter reading, or a manual bolus).
  - About 270 meals, each with carbs and a bolus.
  - About 120 to 230 notes of 200 characters. Text that repeats packs smaller.
- If a day has more, the cold day keeps the most important, and says how many it does not have (`dropped`). The
  server logs a warning. The rows of all of them are deleted.
- Alarm transitions are not in a cold day. They are in the workflow DB ([docs/alarms.md](alarms.md)).

| Cold day | Kept first |
| --- | --- |
| `events` | What was in force; food and insulin a person gave; a meter reading or a reading with a note; a profile switch or a temp target; a treatment with no event; an activity; a notification |

In one group, the oldest are kept first.

## What apps get

| Nightscout request | Hot days | Packaged days |
| --- | --- | --- |
| `entries` (CGM) | Rows | One made entry for each 5-minute step, with an `_id` made from its time |
| `treatments`: meals, manual boluses, notes, changes | Rows | Made from the event list, with their own IDs |
| `treatments`: automatic boluses | Rows | One for each 5-minute step of `insulin_bolus`, less the doses of the event list |
| `treatments`: temp basals | Rows | None |
| `devicestatus` | Rows | None |
| API v3 `history` | No change | Packaging is not a change, so nothing is sent again |

- If `RETENTION_DELETE_ROWS` is `false`, the API makes nothing.
- Only a search by date, by type (`eventType` for treatments) or by glucose has made records. Other searches have
  rows only.
- A made entry is read and deleted by its `_id`, and cannot be changed. A made treatment is not read or deleted by
  its `_id`.
- Rules: `REQUIREMENTS.md`, [Entries of packaged days](../REQUIREMENTS.md#entries-of-packaged-days) and
  [Treatments of packaged days](../REQUIREMENTS.md#treatments-of-packaged-days).

## What is lost

| What | When | Why it is acceptable |
| --- | --- | --- |
| A CGM reading's exact second, raw signal, and app | When its row is deleted | The 5-minute value is what all reports and standards use |
| The readings of a second source of the same glucose | When deleted | One reading for each 5 minutes is kept |
| Each temp basal and automatic bolus | When deleted | The rate and the insulin of each 5 minutes are kept |
| The loop's predictions and console logs | After 1 day | Only useful to look at the last hours |
| Each device status | By [Thinning](#thinning-step-6) | IOB, COB, reservoir and batteries are series |
| The app's own IDs of a treatment | When deleted | No app we know uploads again after a month |
| Which app and device made an event | When deleted | The identity is kept |
| The events over the [limit](#limits) of a day | When packaged | A day holds some hundreds of events |

Nothing a person entered is lost, unless a day is over the limit.

## Size of a site

A test wrote 7 days of a looping site: a CGM, two phones that report, a temp basal each 5 minutes and an automatic
bolus each 10 minutes. Sizes are from SQLite's `dbstat`, with indexes.

| Table | Rows a day | Bytes a row | KB a day |
| --- | --- | --- | --- |
| `device_reports` (before the thinning) | 576 | 406 | 229 |
| `event_groups` | 440 | 442 | 190 |
| `glucose_readings` | 290 | 222 | 63 |
| `temp_basals` | 288 | 189 | 53 |
| `insulin_doses` | 152 | 192 | 29 |
| All tables | | | **595** |

A real loop status is larger than the test's, so a real site writes more before the thinning. Measured, as stored:

| Loop status | Bytes |
| --- | --- |
| Loop: 80 predicted glucoses | about 2200 |
| Trio: suggested and enacted, each with 4 predictions of 48 glucoses | about 4100 |
| AAPS: suggested, with 4 predictions of 48 glucoses and its console log | about 4100 |
| AAPS: suggested and enacted | about 8200 |

- `device_reports.loop_status_json` takes 16384 characters. If a status is larger, the server leaves out a field of
  it. If no one field is sufficient, the server leaves out the status, with its IOB and COB.
- After the thinning, each loop phone has about 2000 statuses (7 days). At 3.5 KB each, they are about 7 MB.
- If all are at the limit, they are about 33 MB. Then the site is over 1.5 times its size limit, and
  [Thinning](#thinning-step-6) clears the JSON of the statuses over 1 day old: about 4.7 MB stays.

| A looping site | Size |
| --- | --- |
| 31 hot days at about 370 KB (without device statuses) | about 11.5 MB |
| Device statuses, thinned | about 2 MB |
| Cold days, each year (about 2 KB a day) | about 0.7 MB |
| **After 1 year** | **about 14 MB** |
| **After 9 years** | **about 20 MB** |

- A site with a CGM and no loop is about 2 MB hot and 0.3 MB for each year.
- Measured: a day of glucose is 173 bytes packed, and a day of IOB is 107 bytes. The other cold sizes are
  estimates.

### Thinning (step 6)

The site job thins after it packages:

| What | Rule |
| --- | --- |
| Device statuses | Each device keeps all of the last hour, then its newest in each 5 minutes. All over 7 days old are deleted. |
| A loop status over 1 day old | Its predictions are removed, and the `consoleLog` and `consoleError` of AAPS. |
| A site over 1.5 times its size limit | The JSON of device statuses over 1 day old is cleared. No other record changes. |
| Loop settings | The sets that no record refers to are deleted. |
| The DB file | The job shrinks it when 10% or more is free pages. |

- The control site's **Package** runs the site job for one site, for all its data. The site has no such button.
- Rules: `REQUIREMENTS.md`, [Device status thinning](../REQUIREMENTS.md#device-status-thinning) and
  [Thinning of a site far over its size limit](../REQUIREMENTS.md#thinning-of-a-site-far-over-its-size-limit).

## Settings and code

| Setting | Doc |
| --- | --- |
| `RETENTION_HOT_DAYS`, `RETENTION_DELETE_ROWS` | [docs/config.md](config.md#logs-and-alerts) |

| Code | What |
| --- | --- |
| `data/retention` | The policies, and the bytes of a cold day: version, shape, `PackGrid`, `PackEvents` |
| `data/db/package.go`, `package_events.go` | Packaging and the delete of rows |
| `data/db/cold_glucose.go`, `cold_automatic_doses.go`, `cold_series.go` | The readers of cold days |

- A cold day says its own version and shape in its first bytes. To change the form, add a version. Never change what
  an old version means.
- A body the code does not know is an error.

## Not built

- A Storage page that shows what each policy keeps and loses.
- Download Data as CSV. Download Data gives the site DB, which has `cold_days` as packed bytes.
- Data pages for days older than the hot days. The Cold Storage page shows those days.
- `devicestatus` and temp basals of packaged days in the Nightscout API.
- A limit for a request that makes entries from many packaged days. Only the rate limits apply.
- An archive of deleted rows in S3, so that nothing is lost.
- A site's own `RETENTION_DELETE_ROWS`.
- Cheaper hot rows: no `event_groups` row for an automatic record (190 KB a day), and fewer than its 12 indexes.
  Estimate: the 31 hot days become about 5.5 MB.

Not decided:

- Is 3 a safe minimum of hot days for each app (AAPS, Trio, Loop, xDrip+)?
- Is `iob_basal` necessary, or only the total IOB?
- Do events older than some years become counts?
