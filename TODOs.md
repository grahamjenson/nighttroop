# TODOs

## Before Beta Testing

1. Interventions: the most time in range with the fewest interventions (see "Reasons and interventions" in `REQUIREMENTS.md`).
    1. P3: Temp basals a person set, and pump suspends, on the Review page: an app does not say who set a temp
       basal, so there is no way yet to list only a person's
    1. P2: Check the suggested reasons against real records: count how often a person saves a reason that is not
       the one suggested, by rule, and tune the rules from it
    1. P3: The Review page looks at the last 14 days and lists at most 100 records, with no pages
    1. P2: The Interventions report by the profile's time blocks, with the basal, ratio and sensitivity of each
    1. P3: The Interventions report of a week beside the week before
    1. P2: The Interventions report of a period older than the hot days (`RETENTION_HOT_DAYS`) has no interventions,
       as their rows are deleted: read their records and reasons from the days' cold events
1. SugarQL: one query language for the rules of the codebase (see `docs/sugarql.md`, `utils/sugarql`).
    1. P2: Add the loaders of the other metrics (`basal`, `temp_basal`, `intervention`) to `utils/siteseries`
    1. P4: A read of `alarm_events` (`db.AlarmEvents`) gives all kinds, and reads each cold day of its time, also of
       the days whose rows it has: the summary, which wants only an identity's `snoozed` events, could ask for one
       kind, and for the cold days of only the days with no rows
    1. P4: Nothing shows a site's `alarm_events` (when an alarm was active and for how long, and the rule and
       settings that started it) but the Cold Storage page, for an admin, once a day is packaged
    1. P3: The summary's alarm periods use the settings as they are now, so a quiet part is by the alarms that are on
       now, not those on then: for the alarms that were on, show the `alarm` rows of `alarm_events` (`occurred_at`
       and `duration_ms`, an open row until now, a row the cleanup closed as not exact), and use the rules only for
       the time before the rows were recorded and for the alarms that are off. `db.AlarmEvents` gives the events
       that started in a time range, so it must also give those that started before it and were still active in it
    1. P4: A restart of the server ends every snooze, as the live DB has them, but each `snoozed` row of
       `alarm_events` keeps its full `duration_ms`: keep the snoozes over a restart, or end the rows
    1. P4: The cleanup of open `alarm_events` rows runs at a site's alarm check. A site that has every alarm off
       when the server starts is not checked, so a row a restart left open stays open until an alarm is on again:
       close these rows too, for example when the site is packaged
    1. P3: A check of a site with the device battery alarm reads the statuses of every device of its 4 hours, about
       3 times the cost of a check of the glucose alarms alone: tell a loader the labels a rule asks of, so it reads
       only the alarm's device
1. Cold days and thinning: not holding onto years of full data, keep only the necessary stuff.
    1. P3: A made treatment is not read or deleted by its `_id`: its `_id` does not say which day it is of
    1. P2: A treatment written late for a day whose rows are deleted stays a row for ever: add it to the day's
       cold days and delete it
    1. P3: A report of a site that was never backed up builds each day from rows, which is slow for a year
    1. P2: The Nightscout API makes no temp basal of a packaged day. `basal_rate` is the mean rate in force (the
       profile's, with its switches and the temp basals), so a temp basal is not told from the profile's basal: keep
       the profile's rate each 5 minutes as a new kind of cold day (no column), then make a `Temp Basal` for each run
       of steps where `basal_rate` is not it. The days whose rows are already deleted stay without
    1. P3: A made automatic bolus is the total of its 5 minutes, with no `enteredBy`, `syncIdentifier` or `insulinType`
       of its own, as the insulin series does not keep them
    1. P3: A day gets the part of an extended bolus from the day before only if the day is packaged for another
       reason (it is one of the last 2 days, or has a treatment written)
    1. P2: The 31 hot days are about 11.5 MB of a looping site: no `event_groups` row for an automatic record
    1. P4: A site's DB size on its pages, and for its write limits (3 and 4 times its size limit), counts the free
       pages the site job leaves, under 10% of it: measure it without them, as the thinning of a site far over its
       limit does
1. e2e restore and archive testing
1. Performance testing (cost estimate for running full node)
    1. P3: A Nightscout token (`?token=`, as LoopFollow, xDrip4iOS and Nightguard send on each request) is checked
       with bcrypt again 5 minutes after it was first checked (`utils/security/password_verifier_cache.go`), about
       70 ms each time and most of what such a client costs: decide a longer time, as a JWT from it lasts an hour
    1. P3: Each commit syncs the DB's write-ahead log to disk (`synchronous` is `FULL`, as the DSN in
       `data/sql/gen/db.go` sets none), so a v1 upload of N records is N syncs: decide `NORMAL`, which can lose the
       last commits when the power fails, for the site DBs or only the logs, jobs and live DBs
    1. P4: A Nightscout search of a day of entries (288) spends nearly half its time reading the rows, as
       `SearchGlucoseReadings` and `AllGlucoseReadings` read all 25 columns of each, and a fifth encoding each entry
       as JSON and sorting its fields (`AppendJSON` in `nscollections`): read only the columns the API writes, and
       write a model's fields in their order
    1. P4: A small Nightscout request (`/api/v1/entries.json?count=1`) spends about a fifth of its CPU reading its
       site's row from the control DB (`ControlDB.GetSite` in `serveSite`), as much again on its request log, and an
       eighth verifying its JWT: decide whether a site's row can be kept in memory for a few seconds
1. Register with Resend and PagerDuty and .p8 push notifications to test all.
1. Accounts
    1. P4: Add the icons of SugarPixel, Dexcom and FreeStyle Libre to `server/assets/static/logos`, and put them on the right pages.
    1. P2: Recover a site through its verified email, the recovery request must give the email address exactly.
    1. P4: Sent Emails lists the last 50 emails only, with no next page
    1. P4: Sent Emails should be able to identify the site by the subject line referencing it in

1. Security
    1. P5: The FCM and APNs token caches (`utils/push`) keep the tokens of a deleted site's push credentials until
       4096 others are used, as `DeleteSites` deletes them without their IDs: forget them with `push.Forget`
    1. P2: Add a `script-src` Content-Security-Policy with nonces, as only `frame-ancestors` is set now: the templ and
       htmx pages use inline scripts and handlers (`onclick`, `hx-on`) that would need auditing
    1. Abuse levels: the score and level (`controldb.AbuseLevel`) are shown to control admins only. Check the levels
       are right on real sites first, then act on them, each item its own PR:
        1. P2: Score a site's rate-limit refusals too: a count for each site that halves every hour, of refusals by the
           normal site and identity limits only (not the abuse throttle, nor a Blocked refusal, so they cannot feed
           themselves). Signal c ÷ (c + 50), at most 0.79 alone, and at most 0.79 with the connectors together
        1. P2: Over use: each write also spends 1 from `site_post_flagged` (each record of a batch); thin the site's
           device statuses harder, then delete its packaged rows at once if it is still over use. Replace `FlaggedForAbuse`'s 3 times and
           `hardThinSizeFactor`'s 1.5 times with the levels
        1. P2: Abusive: each write costs 4 from `site_post_flagged`; delete its packaged rows at once
        1. P2: Blocked: refuse every write with 403 and say why, except glucose readings (the site's glucose create, every
           Nightscout `entries` write on v1, v3 and live updates), sign in and out, alarm snooze, Alexa and Google Home,
           and Package; its connectors sync glucose only. Reads are never refused
        1. P2: Delete a site's packaged rows at once only while it is also over its size limit, as deleting does
           not help a site whose level comes from refusals or connectors
        1. P3: Record an event when a site's level changes, and sort the control sites list by abuse score

## Before Prod Deployment

1. P4: Refresh the built in DB-IP country database
1. P1: Test rolling a new keyset, moving to a new encrypted keyset.
1. P3: Define maintenance tasks.
1. P3: Define data processes
1. P2: Define DR recovery processes
1. P1: Freeze the migrations: add `data/sql/MIGRATIONS_FROZEN`, so CI refuses a
       change to a migration on main, and add numbered migrations from then on (docs/migrations.md). Then add a test
       that the last release's DBs migrate to the current schema, comparing each DB's `Schema` with a new one's as
       `cmd/try_migrate_or_delete` does

## Build these things

1. Control pages:
    1. P3: Control Page to verify backup_key, and regenerate a backup_key

1. Site usability:
    1. P5: The dose and carbs boxes of the add and details forms open a phone's full keyboard, as they take a
       negative value and a phone's number keys have no minus sign: decide a way to take back a value with number keys

1. Migrations (from the audit of what happens when one fails):
    1. P1: Decide the deploy tools from the gaps in `docs/deploy.md`, which lists each way a deploy can fail and what
       fixes it, starting with an unavailable site (seeing why, trying a fix on a copy, and restoring, forcing back,
       disabling or deleting it) and a missing control DB starting a new server in setup


1. Tests:
    1. P4: A browser test cannot check a text with a time of day in it that is not now, as the end of an alarm's
       snooze 30 minutes on: `{{ now }}` takes no minutes to add, so a test checks only the words before the time


1. Push notifications (the control DB's `push_credentials` and `push_registrations`):
    1. P3: Add push credentials and registrations to `clients/nighttroop/openapi.json` and its client
    1. P2: A setting for each identity, and each registration, to turn alarm pushes off: an alarm that is on is now
       pushed to every `loopfollow` and `t1dcarer` app its identity registered
    1. P3: Urgent alarms as time-sensitive or critical alerts (APNs `interruption-level`, which needs the app's
       entitlement; FCM `priority` and a channel), and a sound for each alarm
    1. P3: Alarm pushes in the identity's language (`settings.Language`), and with the reading that set the alarm off
    1. P3: Show an identity its alarm events, with the pushes and why one was not sent
    1. P4: Alarm pushes share the half of the push limit that test pushes use, so many test pushes can stop an alarm
       push: give alarms their own part of the limit
    1. P4: When the apps support it, clear an alarm's notification with a silent push, not a "cleared" one
    1. P2: Before any server credential (one with no site) is added: use it only for tokens its app registered itself,
       require its bundle IDs, and limit pushes across the server, as any site could otherwise push to any token. Then
       let the control site's Push Credentials (`POST /push-credentials`) add one with no `site_id`, which it refuses
       until then


1. Nightscout API:
    1. P3: Add the v2 `basal` property watch faces read: the profile's basal now (`sitemodels.Profiles.BasalAt`) and
       the temp basal running, as `display` and `current` (`basal`, `tempbasal`, `totalbasal`, `treatment`)
    1. P4: The v2 `pump`, `openaps` and `loop` properties read only the newest loop device status of the last 20
       minutes. Nightscout reads 6 hours (2 for the pump), so it also has a pump with no loop, and an earlier
       enacted when the newest status has none
    1. P4: A suspended pump (`PUMP_SUSPEND`) of 0 minutes is a basal of 0 in the summaries until the next temp basal;
       also end it at a `Resume Pump` event, kept as an event group, for a Loop that does not send the suspend again
       with its duration
    1. P4: Food, insulin and temp targets added on the site are not Nightscout treatments until grouped, so AAPS and
       other clients do not see them. Decide whether adding one on its page also adds its group
    1. P4: Only write a treatment's events that changed, rather than every one on each update
    1. P4: Keep when a site's settings last changed, for API v3 lastModified
    1. P5: Let the site clear a sensor change's sensor code or transmitter ID, as an empty one keeps what it had
    1. P4: A temp basal sent as a percent with no absolute (AAPS on a percent pump) is given back with no `absolute`
       or `temp`, as Nightscout gives it, so Loop's NightscoutKit drops it. Check what LoopFollow and Loop Caregiver
       show for one
    1. P5: A zero temp sent as a percent (-100, a multiplier of 0) cannot be saved in its edit form, as the Basal (%)
       field takes at least 1%: let it be edited, or show its basal percent as read only

1. Backups:
    1. P2: Keep a dated daily copy of each written site (`<host>/sites/<site>/daily/<date>`), so the hourly versions
       of its backup can be kept a day or two
    1. P3: Delete a deleted site's backup (`<host>/sites/<site>.tar.enc`) from S3; only never used sites are deleted now
    1. P3: Delete the old batch backups (`<host>/backup/<batch>.tar.enc`) from the bucket by hand, once every site has a
       backup of its own; the server no longer reads them
    1. P4: Remove the restore's fallback to the old `.tar.lz4.enc` backups (`s3utils.LegacyKey`). Lifecycle rules
       expire only replaced versions (30 days for sites, 90 for control), and nothing replaces an object at an old
       key, so it stays. First, once every batch and the control DB has a `.tar.enc` backup, delete their old keys.
       Then upload each old archive again as `.tar.enc`, or keep the fallback for archives.
    1. P3: Restoring an archived site reads only its copy here if there is one, so a damaged copy fails each time
       though S3 has a good one: download it when the copy does not decompress. Also refuse a restore of a site that
       is unavailable, as a second restore can delete the DB kept for it

1. Database:
    1. P4: Make `go generate` fail for a bare value that an indexed column equals in a query with an `ORDER BY`, as
       SQLite prepares such a query again on each run (data/sql/README.md); it fails now only for a bare `LIMIT`
    1. P5: Check the limits of the columns only an update writes (who updated a record, a site's and an identity's
       settings, a connector's sync), which `TestSiteDataLimits` and `TestControlDataLimits` leave out

1. Site pages:
    1. P3: Narrow a site's Events, Errors and Logs pages to one identity: the API takes `identity_id`, the pages
       have no field for it, and Manage's **Its events** and **Its errors** still search by name
    1. P4: The details of a profile, a device status and a loop's settings have no Delete button, as they have no
       `addmodal` edit form: add one, so they too are deleted on a phone with no scroll of the table to the row's icon
