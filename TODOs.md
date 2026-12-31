# TODOs

## Before Beta Testing

1. Cold days and thinning: not holding onto years of full data, keep only the necessary stuff.
    1. P2: A treatment written late for a day whose rows are deleted stays a row for ever: add it to the day's
       cold days and delete it
    1. P2: The Nightscout API makes no temp basal of a packaged day. `basal_rate` is the mean rate in force (the
       profile's, with its switches and the temp basals), so a temp basal is not told from the profile's basal: keep
       the profile's rate each 5 minutes as a new kind of cold day (no column), then make a `Temp Basal` for each run
       of steps where `basal_rate` is not it. The days whose rows are already deleted stay without
    1. P2: The 31 hot days are about 11.5 MB of a looping site: no `event_groups` row for an automatic record
1. e2e restore and archive testing
1. Performance testing (cost estimate for running full node)
    1. P3: Each commit syncs the DB's write-ahead log to disk (`synchronous` is `FULL`, as the DSN in
       `data/sql/gen/db.go` sets none), so a v1 upload of N records is N syncs: decide `NORMAL`, which can lose the
       last commits when the power fails, for the site DBs or only the logs, jobs and live DBs
    1. P3: Measure what xDrip+, AAPS, Loop and Trio do with a 503 and its `Retry-After` on a phone: none is known to
       read the header, so each sends again at its next upload, which can be 5 minutes later
1. Register with Resend and PagerDuty and .p8 push notifications to test all.
1. Accounts
    1. P2: Recover a site through its verified email, the recovery request must give the email address exactly.

1. Security
    1. P2: Add a `script-src` Content-Security-Policy with nonces, as only `frame-ancestors` is set now: the templ and
       htmx pages use inline scripts and handlers (`onclick`, `hx-on`) that would need auditing
    1. P4: A sign out refuses its JWT only on the server that has it in memory, until a restart: keep the sign outs
       in the control DB if a JWT that is signed out must stay refused after a deploy
    1. P3: All sites share one limit of email links (`SITE_EMAIL_PER_MINUTE_*`), so many sites made to use it up hold
       back the links of other sites: give a new site, or one flagged for abuse, a smaller share
    1. Abuse levels: the score and level (`controldb.AbuseLevel`) are shown to control admins only. Check the levels
       are right on real sites first, then act on them, each item its own PR:
        1. P2: Score a site's rate-limit refusals too: a count for each site that halves every hour, of refusals by the
           normal site and identity limits only (not the abuse throttle, nor a Blocked refusal, so they cannot feed
           themselves). Signal c ÷ (c + 50), at most 0.79 alone, and at most 0.79 with the connectors together
        1. P2: Over use: each write also spends 1 from `site_post_flagged` (each record of a batch); thin the site's
           device statuses harder, then delete its packaged rows at once if it is still over use. Replace `FlaggedForAbuse`'s 3 times and
           the 1.5 times of `thinned` in `utils/levels/levels.yml` with the levels
        1. P2: Abusive: each write costs 4 from `site_post_flagged`; delete its packaged rows at once
        1. P2: Blocked: refuse every write with 403 and say why, except glucose readings (the site's glucose create, every
           Nightscout `entries` write on v1, v3 and live updates), sign in and out, alarm snooze, Alexa and Google Home,
           and Package; its connectors sync glucose only. Reads are never refused
        1. P2: Delete a site's packaged rows at once only while it is also over its size limit, as deleting does
           not help a site whose level comes from refusals or connectors

## Before Prod Deployment

1. P3: Keys page: show every site that has stored secrets to move in pages, and find one site. It lists the first 50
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
    1. P3: A larger `RETENTION_HOT_DAYS` leaves the days whose rows are deleted not read: keep the start of the hot
       days, as a larger number of hot days of one site does (`retention_cold_before`)
    1. P3: Run `govulncheck` in CI, and propose dependency and base image updates
    1. P3: Measure a restore of many large sites from a real S3 store
    1. P3: A deleted site keeps its connectors, with their encrypted credentials, and its email in the control DB

1. P1: T1D Carer registers for pushes: see `docs/clients/t1dcarer.md`. T1D Carer (`main`) has no remote push code,
       so an alarm push to `t1dcarer` reaches no phone. Its own alarms sound while the app is open, and in the
       background are a notification at best each 15 minutes
1. P2: A temp target, carbs or insulin added on a data page is not a Nightscout treatment until it is in an event
       group, so AAPS does not get it (`tests/api/nightscout/aaps/go_live_34.http`)

## Build these things

1. API versions (`/api/v1`, `server/public_router.go`):
    1. P3: Only `POST /api/v1/site` is in v1. Choose which of these get a v1 path: sign in and token; push
       registrations, push devices, alarms and snooze (`docs/clients/t1dcarer.md` tells T1D Carer to call their
       paths with no version); glucose and summary; site and identity settings

1. Control pages:
    1. P3: Control Page to verify backup_key, and regenerate a backup_key

1. Connectors:
    1. P2: A Nightscout backfill that fails keeps nothing to start from: the next fetches the same days from their
       start, so an old site too slow for a range in 50 seconds never backfills (a smaller `BACKFILL_DAYS` helps).
       Backfill a day at a time, newest first with each day's entries last, so each press keeps the days it finished

1. Migrations (from the audit of what happens when one fails):
    1. P1: Decide the deploy tools from the gaps in `docs/deploy.md`, which lists each way a deploy can fail and what
       fixes it, starting with an unavailable site (seeing why, trying a fix on a copy, and restoring, forcing back,
       disabling or deleting it)

1. Alarm machines (`docs/alarms.md`):
    1. P2: The workflow DB, with the alarms, is not backed up to S3. A deploy to a new machine or volume starts with it
       empty: each active alarm pushes `started` again with a new collapse ID, and the snoozes are lost. Back it up and
       restore it as the control DB is, or at least the open workflows
    1. P3: An uploader that sends one request for each reading of its backlog, the oldest first, still starts and
       clears an alarm for a low of the last 12 minutes that is over: the check cannot know that a newer reading
       comes. The item below (hold the "cleared" push) would make it one alarm; or check which uploaders send a
       backlog this way, and ask them for one batch
    1. P4: A reading dated up to 15 minutes after now is the current reading to the alarms until its time, so a wrong
       one can hide a low for up to 15 minutes
    1. P3: If two sources read within 60 seconds and 10 mg/dL, the alarms use only the source that the summary keeps
       (direct, then Nightscout, Dexcom, Libre). A lower reading of the other source starts no alarm until the kept
       source reads it: at most one reading interval. Decide if a threshold alarm must use the lowest of them
    1. P3: Glucose that goes over and under a threshold sounds the alarm each time it starts again (an urgent alarm,
       each 2 minutes at one reading a minute). Hold the "cleared" push until the alarm has stayed inactive for some
       minutes, so a short clear is one alarm on the phone. The machine must keep "cleared, not yet told", which
       needs a new column or state after the migrations freeze, and a check each minute of a site with such a machine

1. Workflows (`modules/workflow`, kept in the workflow DB by `data/db/workflows.go`, run by `data/db/workflow_runner.go`)
    1. P3: A workflow keeps its 10,000 newest records, or what a control admin set for its site
       (`max_workflow_records`, 100 to 100,000), about 15 MB of an alarming workflow with 10,000,
       but an identity has no limit of records: an alarm that starts and clears each minute makes a new workflow each
       time, about 2000 records a day, 190,000 of 90 days. Its effects have no limit of their own either: an urgent alarm
       that does not clear keeps 288 a day (`push`), 25,920 of 90 days, about 8 MB. Hold a clear for some
       minutes (see Alarms), and keep only the newest effects of a workflow that the pages read
    1. P4: A workflow whose wait ended, and whose step by the time fails or is refused, reads each of its events
       after the time, so each event is deleted with that error before the workflow ends or the step passes
    1. P3: `/ready` shows a workflow runner that is late and workflows that are stuck (`workflows`), but nothing
       pages a person, and no control page and no metric shows them: add a banner of the control site and a gauge
       (`utils/metrics`), and page when the runner is late
    1. P4: The runner sends the effects of 32 workflows at a time with no share for each site: one site with many
       workflows whose senders do not answer takes the places of the others for 20 seconds
    1. P4: A sender that does not return when its context ends holds its place and its workflow's lock: the runner
       does not leave it

1. Tests:
    1. P3: The push tests of `background/check_alarms` (`push_test.go`, `push_retry_test.go`,
       `push_no_phone_test.go`) fail on a busy machine: a push that Apple was sent is not yet in the alarm's
       transitions, or a repeat is recorded two times. 8 copies of the package's tests at one time failed 30 of about
       400 runs of them, and `TestAnAlarmIsPushedAsItStartsRepeatsAndClears` failed one time in a `go test ./...`
       beside another. Find what the rig's `check` does not wait for, or if the runner sends an effect two times.
       On a machine of 4 cores they did not fail in about 900 runs (8 to 12 copies at one time, some beside 8
       processes that use all the CPU), at `main` or at the commit that added this item

1. Push notifications (the control DB's `push_credentials` and `push_registrations`):
    1. P3: A sound for each alarm. T1D Carer and LoopFollow need Apple's critical alerts entitlement, or the critical
       alarm pushes do not sound in silent mode
    1. P2: Check the alarm pushes on a real iPhone and a real Android phone: a critical and a time-sensitive alarm in
       a Focus, the `alarms_critical` and `alarms` channels, a silent "cleared", and an iPhone registered through FCM
    1. P3: The test push is not critical, so it does not show that a critical alarm sounds in silent mode
    1. P3: An admin sees an alarm push that reached no phone only on the Errors page. Show it on the summary, as a
       connector that fails is shown, and tell the admin by email or push
    1. P3: A registration that Apple refuses with `BadDeviceToken` or `DeviceTokenNotForTopic` is kept and is sent
       each alarm push, which Apple refuses again: stop its alarm pushes until it registers again or a test push passes,
       and tell its identity in the app or on the site, as only the Push Devices page shows its last error
    1. P2: Check the expiry of an alarm push on a real iPhone and a real Android phone: turn the phone off, start an
       alarm, and turn the phone on after the expiry. No test can show what Apple and Firebase do with it
    1. P2: Before any server credential (one with no site) is added: use it only for tokens its app registered itself,
       require its bundle IDs, and limit pushes across the server, as any site could otherwise push to any token. Then
       let the control site's Push Credentials (`POST /push-credentials`) add one with no `site_id`, which it refuses
       until then

1. Nightscout API:
    1. P4: A suspended pump (`PUMP_SUSPEND`) of 0 minutes is a basal of 0 in the summaries until the next temp basal;
       also end it at a `Resume Pump` event, kept as an event group, for a Loop that does not send the suspend again
       with its duration

1. Backups:
    1. P2: Keep a dated daily copy of each written site (`<host>/sites/<site>/daily/<date>`), so the hourly versions
       of its backup can be kept a day or two
    1. P3: Delete a deleted site's backup (`<host>/sites/<site>.tar.enc`) from S3; only never used sites are deleted now
    1. P3: Delete the old batch backups (`<host>/backup/<batch>.tar.enc`) from the bucket by hand, once every site has a
       backup of its own; the server no longer reads them

