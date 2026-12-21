# TODOs

## Before Beta Testing

1. Interventions report: the alarms and snoozes
    1. P3: It counts the alarms and snoozes of the identity that reads it only: a carer does not see those of the
       person with diabetes. Choose whose to count, or count the site's alarms one time each
    1. P3: It does not say which alarm was active (low, high, no data), or for how long (`ended_at`): sort the
       alarms by side, and show the time under alarm as part of how hard the period was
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
    1. P3: Each commit syncs the DB's write-ahead log to disk (`synchronous` is `FULL`, as the DSN in
       `data/sql/gen/db.go` sets none), so a v1 upload of N records is N syncs: decide `NORMAL`, which can lose the
       last commits when the power fails, for the site DBs or only the logs, jobs and live DBs
    1. P3: A busy server keeps a share for new glucose readings sent to the Nightscout API `entries` only
       (`newReadingsSite` in `server/main_router.go`): a reading sent as a live update (`dbAdd`) is never refused, but
       one sent to a site's own API (`POST /data/glucose`) waits with the page loads. Give it the same share if an app
       uploads that way
    1. P3: Measure what xDrip+, AAPS, Loop and Trio do with a 503 and its `Retry-After` on a phone: none is known to
       read the header, so each sends again at its next upload, which can be 5 minutes later
    1. P4: A Nightscout search of a day of entries (288) spends nearly half its time reading the rows, as
       `SearchGlucoseReadings` and `AllGlucoseReadings` read all 25 columns of each: read only the columns the API
       writes, and measure with `BenchmarkSearchDayOfEntries` in `nscollections`
    1. P5: `AppendJSON` in `nscollections` sorts the fields of every model but `Entry`, which declares them in the order
       of their JSON names (`sortFields`): if a search of treatments or device statuses is slow, declare theirs so too
    1. P4: A small Nightscout request (`/api/v1/entries.json?count=1`) spends about a fifth of its CPU reading its
       site's row from the control DB (`ControlDB.GetSite` in `serveSite`), and as much again on its request log:
       decide whether a site's row can be kept in memory for a few seconds
1. Register with Resend and PagerDuty and .p8 push notifications to test all.
1. Accounts
    1. P4: Add the icons of SugarPixel, Dexcom and FreeStyle Libre to `server/assets/static/logos`, and put them on the right pages.
    1. P2: Recover a site through its verified email, the recovery request must give the email address exactly.
    1. P4: Sent Emails should be able to identify the site by the subject line referencing it in

1. Security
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

1. P3: Key generations: a move of stored secrets is in memory, so a restart ends it and the admin starts it again.
       Start it again at the start, from a record of how far it is, if a roll of many sites needs it
1. P3: Keys page: show every site that has stored secrets to move in pages, and find one site. It lists the first 50
1. P4: Key generations: stop using a generation (`disabled` in `key_sets_json`). Its variable is still kept forever
1. P3: Roll the keys of the staging server one time with docs/deploy/roll_keys.md, as only tests have rolled keys
1. P1: Freeze the migrations at the production deploy, after every schema change before it: merge pull request
       #1570, which adds `data/sql/MIGRATIONS_FROZEN` and the first release's snapshots (first run
       `go run ./cmd/release_snapshot` again), so CI refuses a change to a migration on main, and add numbered
       migrations from then on (docs/migrations.md)
1. P1: Do the Fly.io production install (`docs/deploy/prod_flyio`) one time on a second app before the release: the
       `flyio` image, `aus.fly.toml` and the Deploy production workflow are not yet run on Fly. Include a deploy that
       fails its health check, a rollback, and a restore from S3 to an empty volume, and record how long each takes
1. P2: Production environments (one server for each datacenter, `docs/deploy/prod_flyio`): the home page of one
       does not send a person to the environment nearest them, a site cannot move from one environment to another,
       and the Deploy production workflow cannot deploy a tag to only one environment
1. P3: The Nightscout connector refuses `ntr.nz` and `nighttroop.nz` by their names in the code (`utils/httputils`): a server on
       another domain does not refuse it, and does not refuse its own other servers
1. P2: Make a volume snapshot in the Deploy production workflow before each deploy, and wait until it is created
1. P3: Test Tigris as the S3 store of a Fly.io server (SSE-C, conditional writes, versioning, lifecycle rules)
1. Operations (the gaps of `docs/disaster_recovery.md`, `docs/maintenance.md` and `docs/data_processes.md`):
    1. P0: Set up paging: `PAGERDUTY_ROUTING_KEY`, a person on call, and a test page (docs/maintenance.md, Paging)
    1. P0: An outside monitor of `/health`, as a stopped machine or a server that does not answer pages nobody
    1. P1: Restore a site that is not unavailable from an older version of its backup (the control site's Backups in
       S3 is only on an unavailable site's page): the only way back from a bad deploy, a damaged DB that opens, or a
       delete by mistake
    1. P1: Show and page S3 that stops working while the server runs, and site backups that fail: the S3 banners show
       the start only, so the backups can be old with no warning
    1. P1: A command that resets a control admin: the only admin, with no passkey, cannot recover a lost TOTP
    1. P2: Delete a used site for good, for a person who asks: its row, identities, connectors and email in the
       control DB, its backup and archive in S3, and its copy in `data/backup`. Delete Site only archives
    1. P2: Restore the control DB to an earlier time: `cmd/keysets/restore_replica.go` and the start restore only its
       newest state
    1. P2: Upload every site and archive again, as to a new bucket: a site not written, and an archive, are not
       uploaded again
    1. P2: Page when a background job stops or fails again and again: only Job Stats shows it
    1. P3: Restore a record a person deleted by mistake, while its row is kept
    1. P4: The default of `max_workflow_records`, 10,000, is probably more than the pages need. Measure what the
       alarm pages read of a long alarm, then lower `controldb.DefaultMaxWorkflowRecords`
    1. P5: A workflow that ended with more records than its site keeps, as the number was lowered after, keeps them
       until `TrimWorkflows` deletes it 90 days later, as only a step deletes old records
    1. P4: More control settings of a site (`sites.control_settings_json`): its rate limits, and its most identities
       and devices
    1. P4: `RETENTION_DELETE_ROWS` for one site, as a control setting, if an operator needs it
    1. P3: A larger `RETENTION_HOT_DAYS` leaves the days whose rows are deleted not read: keep the start of the hot
       days, as a larger number of hot days of one site does (`retention_cold_before`)
    1. P3: Run `govulncheck` in CI, and propose dependency and base image updates
    1. P3: Measure a restore of many large sites from a real S3 store
    1. P3: A deleted site keeps its connectors, with their encrypted credentials, and its email in the control DB
    1. P4: Move one site to a different server, and export what the control DB holds of a site
    1. P4: Delete the DBs moved away before a restore (`*.unopened-<time>`, `*.replaced-<time>`), which stay for ever
    1. P5: Download Data has the cold days as packed bytes only: add them as CSV

1. P1: T1D Carer registers for pushes: see `docs/clients/t1dcarer.md`. T1D Carer (`main`) has no remote push code,
       so an alarm push to `t1dcarer` reaches no phone. Its own alarms sound while the app is open, and in the
       background are a notification at best each 15 minutes
1. P2: A temp target, carbs or insulin added on a data page is not a Nightscout treatment until it is in an event
       group, so AAPS does not get it (`tests/api/nightscout/aaps/go_live_34.http`)
1. P3: The Nightscout API refuses the `eventType` `Mbg`, `Temporary Target Cancel`, `Temp Basal Start` and
       `Temp Basal End` (400), which AAPS reads and Nightscout keeps

## Build these things

1. API versions (`/api/v1`, `server/public_router.go`):
    1. P3: Only `POST /api/v1/site` is in v1. Choose which of these get a v1 path: sign in and token; push
       registrations, push devices, alarms and snooze (`docs/clients/t1dcarer.md` tells T1D Carer to call their
       paths with no version); glucose and summary; site and identity settings

1. Control pages:
    1. P3: Control Page to verify backup_key, and regenerate a backup_key
    1. P4: A notice has three channels (site pages, control site, apps). Add a channel that sends it one time to its
       sites, as an email or a push, when it is added

1. Connectors:
    1. P2: A Nightscout backfill that fails keeps nothing to start from: the next fetches the same days from their
       start, so an old site too slow for a range in 50 seconds never backfills (a smaller `BACKFILL_DAYS` helps).
       Backfill a day at a time, newest first with each day's entries last, so each press keeps the days it finished

1. Site usability:
    1. P5: The dose and carbs boxes of the add and details forms open a phone's full keyboard, as they take a
       negative value and a phone's number keys have no minus sign: decide a way to take back a value with number keys

1. Migrations (from the audit of what happens when one fails):
    1. P1: Decide the deploy tools from the gaps in `docs/deploy.md`, which lists each way a deploy can fail and what
       fixes it, starting with an unavailable site (seeing why, trying a fix on a copy, and restoring, forcing back,
       disabling or deleting it)


1. Alarm machines (`docs/alarms.md`):
    1. P4: A Nightscout ack of an urgent alarm does not snooze the alarm that it quiets (the low under the urgent
       low), so that alarm notifies when the urgent alarm ends. Nightscout's ack of level 2 also acks level 1: decide
       if an ack also snoozes the `quiet` alarms of the alarms that it snoozes
    1. P4: The site's export has no alarm transitions, as they are in the workflow DB: add them to the export as a CSV
    1. P2: The workflow DB, with the alarms, is not backed up to S3. A deploy to a new machine or volume starts with it
       empty: each active alarm pushes `started` again with a new collapse ID, and the snoozes are lost. Back it up and
       restore it as the control DB is, or at least the open workflows
    1. P4: An alarm push of a wait that ended (a repeat) says the newest reading as it is sent, not as the check before
       it: give the push effect the reading of the check
    1. P4: A start that reaches no phone, as no device is registered or the app has no push credential, is not sent
       again when one is added: the next push is the repeat
    1. P4: A server that stops after a push started and before it is recorded loses what the push sent: its effect is
       sent, so the next server does not send it again
    1. P4: A change of settings through the Nightscout v3 `settings` API publishes no event, so it changes the alarms
       at the next check, up to a minute later: publish one
    1. P3: An uploader that sends one request for each reading of its backlog, the oldest first, still starts and
       clears an alarm for a low of the last 12 minutes that is over: the check cannot know that a newer reading
       comes. The item below (hold the "cleared" push) would make it one alarm; or check which uploaders send a
       backlog this way, and ask them for one batch
    1. P3: A stored reading dated more than 15 minutes after now is not in an alarm's series, but it is still the
       newest reading to the summary's current glucose and to Nightscout's `pebble` and `properties`
       (`AlarmGlucoseReadings`), and Nightscout `entries` still gives it to followers. Leave it out there too, or
       soft delete such rows
    1. P4: A reading dated up to 15 minutes after now is the current reading to the alarms until its time, so a wrong
       one can hide a low for up to 15 minutes
    1. P4: A check holds the alarms while a backlog of old readings arrives (`Checker.held`) from arrival times kept
       in memory: a server that restarts during a backlog checks its first readings as before. An old reading that
       starts an alarm has no oldest age: an urgent low of 3 hours ago with no newer reading still pushes, and says
       its age
    1. P3: If two sources read within 60 seconds and 10 mg/dL, the alarms use only the source that the summary keeps
       (direct, then Nightscout, Dexcom, Libre). A lower reading of the other source starts no alarm until the kept
       source reads it: at most one reading interval. Decide if a threshold alarm must use the lowest of them
    1. P4: The summary's current glucose is the first reading of a minute of one source, not the newest that the
       alarms use: with a sensor that reads each minute, the page can be 1 minute behind the alarm
    1. P3: Glucose that goes over and under a threshold sounds the alarm each time it starts again (an urgent alarm,
       each 2 minutes at one reading a minute). Hold the "cleared" push until the alarm has stayed inactive for some
       minutes, so a short clear is one alarm on the phone. The machine must keep "cleared, not yet told", which
       needs a new column or state after the migrations freeze, and a check each minute of a site with such a machine

1. Workflows (`utils/workflow`, kept in the workflow DB by `data/db/workflows.go`, run by `data/db/workflow_runner.go`)
    1. P4: The alarm transitions are made again from the records at each read (`db.AlarmTransitions`), and a read of a
       time reads the records of each workflow open in it. Keep the periods of the context (`Alarming.Periods`) for
       the summary, and read them in place of the records, if a read is slow
    1. P5: A server from before the alarms moved to the workflow DB keeps `db/alarmsdb.sqlite` on its disk. Delete it
       at the start, if a server still has one
    1. P4: A `snooze` moves the alarms with the rules of the last check, at most 1 minute old, so it can push a
       `repeated` of an alarm that cleared in that minute: send a `check` with each snooze
    1. P4: Show a person the records of their workflow (`workflow.Explain`), so they see why an alarm pushed
    1. P5: `site_connectors.backfill_started_at` is not written or read: the open backfill workflow
       (`utils/backfilling`) is the lock of a connector's backfill. Drop the column at the next migration
    1. P4: No job uses the `liteq` queue now that connector syncs are workflows (`utils/syncing`). Delete
       `background/liteq` and the queue's queries of the jobs DB (`QueueJob*`, `MarkJobsForConsumer`, `ResetJobs`)
    1. P4: A connector's sync writes about 6 rows of the workflow DB, each minute of each connector, and a connector
       of a site not seen in a day still writes them each 5 minutes. Measure the workflow DB's size and writes with
       many connectors. If it is too much, a site's first request after a day could give its connectors' workflows an
       event, so they wait longer until then
    1. P5: The email of a link (`utils/emaillink`) is written by the workflow runner, which does not have the
       language of the request. It is in English. Keep the language in the link's context when a second language is
       added
    1. P4: An email that a control admin sends to a site (`server/controlapi/site_emails.go`) is tried one time, and
       its limit of one a day is in memory. Make it a workflow, as the email links are
    1. P5: The email link workflows of a control admin who is deleted stay open until their time ends. They do
       nothing, as the admin's row is gone
    1. P4: Show a control admin the records of a site's workflow (`utils/sitelife`) on the site's page: who disabled,
       archived or restored it, and why an archive failed
    1. P4: The site workflow has no wait: a site with no writes for `DISABLE_AFTER_INACTIVITY_DAYS` only gets a badge.
       Disable it, then archive it, by a wait of the site workflow, if a control admin wants that
    1. P5: A site that is unavailable (its DB is missing or does not open) is kept in memory, not in the site workflow,
       and its restores are tried by `KeepRestoringUnavailableSites`
    1. P3: A workflow keeps its 10,000 newest records, or what a control admin set for its site
       (`max_workflow_records`, 100 to 100,000), about 15 MB of an alarming workflow with 10,000,
       but an identity has no limit of records: an alarm that starts and clears each minute makes a new workflow each
       time, about 2000 records a day, 190,000 of 90 days. Its effects have no limit of their own either: an urgent alarm
       that does not clear keeps 288 a day (`push`), 25,920 of 90 days, about 8 MB. Hold a clear for some
       minutes (see Alarms), and keep only the newest effects of a workflow that the pages read
    1. P4: A wait that ends in a task that returns an error or panics fails at each run, with an error log each 5
       seconds, as there is no event to delete. Its workflow stops no other. Only a step that the DB limits refuse
       ends its workflow. A deploy can correct a task, so try such a step less often, not each run
    1. P4: A workflow whose wait ended, and whose step by the time fails or is refused, reads each of its events
       after the time, so each event is deleted with that error before the workflow ends or the step passes
    1. P5: A workflow that the DB limits ended (a record with `refused`) is only in the log. Show it to a control
       admin, with the records of the site's workflows
    1. P3: `/ready` shows a workflow runner that is late and workflows that are stuck (`workflows`), but nothing
       pages a person, and no control page and no metric shows them: add a banner of the control site and a gauge
       (`utils/metrics`), and page when the runner is late
    1. P5: An effect that expired and whose kind is not added to the runner is not parked, and is in no count of
       `/ready`
    1. P4: The runner sends the effects of 32 workflows at a time with no share for each site: one site with many
       workflows whose senders do not answer takes the places of the others for 20 seconds
    1. P4: A sender that does not return when its context ends holds its place and its workflow's lock: the runner
       does not leave it

1. State machines (`utils/statemachine`):
    1. P5: docs/state_machines.md says "Go, not a workflow" for a move that Go code makes, as an email's `verify`.
       Link the Go that asks the machine for the move, as docs/workflows.md links the sender of an effect
    1. P5: Run a move's listeners, such as its log events (`db.logSiteMoves`), from the state machine when the move's
       effect writes the row, if code other than the site workflow moves sites. Now only the workflow moves them
    1. P4: The Connectors page and control's connectors page each work out how a connector's syncs go (working,
       failing, stopped) from its counts, in two ways that do not agree: a connector turned off by its person while it
       fails is Off on one and Disabled after failing on the other. Give them one function
1. Tests:
    1. P4: A browser test cannot check a text with a time of day in it that is not now, as the end of an alarm's
       snooze 30 minutes on: `{{ now }}` takes no minutes to add, so a test checks only the words before the time
    1. P3: The push tests of `background/check_alarms` (`push_test.go`, `push_retry_test.go`,
       `push_no_phone_test.go`) fail on a busy machine: a push that Apple was sent is not yet in the alarm's
       transitions, or a repeat is recorded two times. 8 copies of the package's tests at one time failed 30 of about
       400 runs of them, and `TestAnAlarmIsPushedAsItStartsRepeatsAndClears` failed one time in a `go test ./...`
       beside another. Find what the rig's `check` does not wait for, or if the runner sends an effect two times


1. Push notifications (the control DB's `push_credentials` and `push_registrations`):
    1. P3: A sound for each alarm. T1D Carer and LoopFollow need Apple's critical alerts entitlement, or the critical
       alarm pushes do not sound in silent mode
    1. P2: Check the alarm pushes on a real iPhone and a real Android phone: a critical and a time-sensitive alarm in
       a Focus, the `alarms_critical` and `alarms` channels, a silent "cleared", and an iPhone registered through FCM
    1. P3: An alarm that is not critical has FCM's normal `android.priority`, so Android can delay it in Doze
    1. P3: The test push is not critical, so it does not show that a critical alarm sounds in silent mode
    1. P3: Alarm pushes in the identity's language (`settings.Language`)
    1. P4: A device added for a mg/dL client (`consts.MGDLClients`) gets its alarm pushes in the site's units. A carer
       who reads other units than the site cannot choose them for the pushes: add a setting for it if one asks
    1. P3: Show an identity its own alarm transitions, with the pushes and why one was not sent: the Alarm Events page
       (`/data/alarm-events`) and the error of a push that reached no phone show them only to an admin
    1. P3: An admin sees an alarm push that reached no phone only on the Errors page. Show it on the summary, as a
       connector that fails is shown, and tell the admin by email or push
    1. P4: The reason a push service refused a push is `credential` for 401 and 403 and `token` for its other
       refusals (`check_alarms.whyNot`). Give `utils/push` an error type with the status and reason of each refusal
    1. P4: Alarm Events page: say "Not sent: Push Notifications are off" for an identity with the setting off. The
       transition does not record why it has no sends
    1. P4: Alarm Events page: filter by identity, alarm, machine and state, and page past the newest 1000 by date
    1. P4: When the apps support it, clear an alarm's notification with a silent push, not a "cleared" one
    1. P4: Test pushes and Loop remote commands are sent once: send them again as alarm pushes are (`push.Retry`)
    1. P3: A registration that Apple refuses with `BadDeviceToken` or `DeviceTokenNotForTopic` is kept and is sent
       each alarm push, which Apple refuses again: stop its alarm pushes until it registers again or a test push passes,
       and tell its identity in the app or on the site, as only the Push Devices page shows its last error
    1. P4: An FCM push whose OAuth token request gets no answer from Google is not sent again, as
       `golang.org/x/oauth2` does not say why it failed
    1. P2: Check the expiry of an alarm push on a real iPhone and a real Android phone: turn the phone off, start an
       alarm, and turn the phone on after the expiry. No test can show what Apple and Firebase do with it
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

1. Database:
    1. P4: Make `go generate` fail for a bare value that an indexed column equals in a query with an `ORDER BY`, as
       SQLite prepares such a query again on each run (data/sql/README.md); it fails now only for a bare `LIMIT`
    1. P5: Check the limits of the columns only an update writes (who updated a record, a site's and an identity's
       settings, a connector's sync), which `TestSiteDataLimits` and `TestControlDataLimits` leave out
