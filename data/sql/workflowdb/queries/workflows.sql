-- The workflows of each site (modules/workflow), their records, their events not yet read, and their effects. Only
-- data/db writes them, each step in one transaction. Each query is of one workflow or one site, but those that find
-- or delete rows of every site for the server's upkeep, and the open workflows of a kind.

-------
-- CREATE
--------

-- name: CreateWorkflow :exec
-- Starts a workflow. The open workflows index refuses a second open one of a kind of the same thing.
INSERT INTO workflows (id, kind, version, site_id, identity_id, subject, state, context_json, seq, entered_at, wake_at,
    started_at, updated_at, ended_at)
VALUES (sqlc.arg('ID'), sqlc.arg('Kind'), sqlc.arg('Version'), sqlc.arg('SiteID'), sqlc.arg('IdentityID'),
    sqlc.arg('Subject'), sqlc.arg('State'), sqlc.arg('ContextJson'), sqlc.arg('Seq'), sqlc.arg('EnteredAt'),
    sqlc.narg('WakeAt'), sqlc.arg('StartedAt'), sqlc.arg('UpdatedAt'), sqlc.narg('EndedAt'));

-- name: CreateWorkflowRecord :exec
INSERT INTO workflow_records (workflow_id, seq, from_state, to_state, record_json, occurred_at)
VALUES (sqlc.arg('WorkflowID'), sqlc.arg('Seq'), sqlc.arg('FromState'), sqlc.arg('ToState'), sqlc.arg('RecordJson'),
    sqlc.arg('OccurredAt'));

-- name: CreateWorkflowEvent :exec
INSERT INTO workflow_events (workflow_id, event, payload_json, occurred_at)
VALUES (sqlc.arg('WorkflowID'), sqlc.arg('Event'), sqlc.narg('PayloadJson'), sqlc.arg('OccurredAt'));

-- name: CreateWorkflowEffect :exec
-- An effect to send now. A step that is run again gives it the same key, so it is not added twice.
INSERT INTO workflow_effects (workflow_id, effect_key, name, payload_json, attempts, next_attempt_at, expires_at,
    occurred_at)
VALUES (sqlc.arg('WorkflowID'), sqlc.arg('EffectKey'), sqlc.arg('Name'), sqlc.narg('PayloadJson'), 0,
    sqlc.arg('OccurredAt'), sqlc.narg('ExpiresAt'), sqlc.arg('OccurredAt'))
ON CONFLICT (workflow_id, effect_key) DO NOTHING;

-------
-- READ
--------

-- name: GetWorkflow :one
SELECT * FROM workflows WHERE id = sqlc.arg('ID');

-- name: SearchWorkflows :many
-- The workflows of every site, the one that started last first, for the control site, each with how many of its
-- effects were not sent: only the site's when SiteID is set, only those of the kind when Type is set, only those with
-- Search in their ID when it is set, and with Failed only those that ended in the state failed or have an effect that
-- was not sent
SELECT sqlc.embed(w), CAST((SELECT COUNT(*) FROM workflow_effects AS e WHERE e.workflow_id = w.id AND e.sent_at IS NULL
        AND e.next_attempt_at = 253402300799999) AS INTEGER) AS failed_effects
FROM workflows AS w
WHERE (CAST(sqlc.narg('SiteID') AS TEXT) IS NULL OR w.site_id = sqlc.narg('SiteID'))
AND (CAST(sqlc.narg('Type') AS TEXT) IS NULL OR w.kind = sqlc.narg('Type'))
AND (CAST(sqlc.narg('Search') AS TEXT) IS NULL OR instr(w.id, sqlc.narg('Search')) > 0)
AND (CAST(sqlc.arg('Failed') AS INTEGER) = 0 OR (w.ended_at IS NOT NULL AND w.state = 'failed') OR EXISTS (
    SELECT 1 FROM workflow_effects AS f WHERE f.workflow_id = w.id AND f.sent_at IS NULL AND f.next_attempt_at = 253402300799999))
ORDER BY w.rowid DESC
LIMIT CAST(sqlc.arg('Limit') AS INTEGER) OFFSET CAST(sqlc.arg('Skip') AS INTEGER);

-- name: SearchSiteWorkflows :many
-- The workflows of one site, the one that started last first, for the site's own page, as SearchWorkflows gives
-- them. It gives no workflow of another site, nor of the server.
SELECT sqlc.embed(w), CAST((SELECT COUNT(*) FROM workflow_effects AS e WHERE e.workflow_id = w.id AND e.sent_at IS NULL
        AND e.next_attempt_at = 253402300799999) AS INTEGER) AS failed_effects
FROM workflows AS w
WHERE w.site_id = CAST(sqlc.arg('SiteID') AS TEXT) AND w.site_id <> ''
AND (CAST(sqlc.narg('Type') AS TEXT) IS NULL OR w.kind = sqlc.narg('Type'))
AND (CAST(sqlc.narg('Search') AS TEXT) IS NULL OR instr(w.id, sqlc.narg('Search')) > 0)
AND (CAST(sqlc.arg('Failed') AS INTEGER) = 0 OR (w.ended_at IS NOT NULL AND w.state = 'failed') OR EXISTS (
    SELECT 1 FROM workflow_effects AS f WHERE f.workflow_id = w.id AND f.sent_at IS NULL AND f.next_attempt_at = 253402300799999))
ORDER BY w.started_at DESC, w.id DESC
LIMIT CAST(sqlc.arg('Limit') AS INTEGER) OFFSET CAST(sqlc.arg('Skip') AS INTEGER);

-- name: WorkflowSummaries :many
-- For each kind, its workflows of every site, or of one site with SiteID: how many, how many are open, how many
-- failed (they ended in the state failed, or have an effect that was not sent), and when the last one started
SELECT w.kind, COUNT(*) AS total, CAST(COALESCE(SUM(w.ended_at IS NULL), 0) AS INTEGER) AS open,
    CAST(COALESCE(SUM((w.ended_at IS NOT NULL AND w.state = 'failed') OR EXISTS (
        SELECT 1 FROM workflow_effects AS f WHERE f.workflow_id = w.id AND f.sent_at IS NULL AND f.next_attempt_at = 253402300799999)), 0) AS INTEGER) AS failed,
    CAST(MAX(w.started_at) AS INTEGER) AS last_started_at
FROM workflows AS w
WHERE (CAST(sqlc.narg('SiteID') AS TEXT) IS NULL OR w.site_id = sqlc.narg('SiteID'))
GROUP BY w.kind ORDER BY w.kind LIMIT 200;

-- name: GetSiteWorkflow :one
-- A workflow of one site by its ID: no row for a workflow of another site, or of the server
SELECT * FROM workflows WHERE id = CAST(sqlc.arg('ID') AS TEXT) AND site_id = CAST(sqlc.arg('SiteID') AS TEXT) AND site_id <> '';

-- name: WorkflowEffectsOf :many
-- A workflow's effects, the newest first, to show how each went
SELECT * FROM workflow_effects WHERE workflow_id = CAST(sqlc.arg('WorkflowID') AS TEXT)
ORDER BY occurred_at DESC, effect_key LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: GetOpenWorkflow :one
-- The open workflow of a kind of a thing of a site, if there is one
SELECT * FROM workflows WHERE kind = CAST(sqlc.arg('Kind') AS TEXT) AND site_id = CAST(sqlc.arg('SiteID') AS TEXT)
    AND identity_id = CAST(sqlc.arg('IdentityID') AS INTEGER) AND subject = CAST(sqlc.arg('Subject') AS TEXT)
    AND ended_at IS NULL;

-- name: OpenWorkflows :many
-- The open workflows of a kind, of every site, as each identity that is alarming now
SELECT * FROM workflows WHERE kind = CAST(sqlc.arg('Kind') AS TEXT) AND ended_at IS NULL
ORDER BY site_id, identity_id, subject LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: SiteWorkflowsOfRange :many
-- A site's workflows of a kind that were open in a time, newest first, as the alarms of a page, or with IdentityID,
-- of one of its identities
SELECT * FROM workflows WHERE site_id = CAST(sqlc.arg('SiteID') AS TEXT) AND kind = CAST(sqlc.arg('Kind') AS TEXT)
    AND started_at < CAST(sqlc.arg('To') AS INTEGER)
    AND (ended_at IS NULL OR ended_at >= CAST(sqlc.arg('From') AS INTEGER))
    AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR identity_id = sqlc.narg('IdentityID'))
ORDER BY started_at DESC, id DESC LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: SiteOpenWorkflows :many
-- A site's open workflows of a kind, as the identities that are alarming now
SELECT * FROM workflows WHERE kind = CAST(sqlc.arg('Kind') AS TEXT) AND site_id = CAST(sqlc.arg('SiteID') AS TEXT)
    AND ended_at IS NULL
ORDER BY identity_id, subject LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: OpenWorkflowSites :many
-- The sites with an open workflow of a kind, as the sites with an identity that is alarming now
SELECT DISTINCT site_id FROM workflows WHERE kind = CAST(sqlc.arg('Kind') AS TEXT) AND ended_at IS NULL
LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: SiteWorkflowRecordsOfRange :many
-- The records of a site's workflows of a kind from From up to To, newest first, with the identity of each, or with
-- IdentityID of one identity, or with Event only those of steps by that event. The site's workflows open in the time
-- are found first, so only their records are read.
SELECT workflow_records.workflow_id, workflow_records.seq, workflow_records.record_json, workflow_records.occurred_at,
    workflows.identity_id
FROM workflows JOIN workflow_records ON workflow_records.workflow_id = workflows.id
WHERE workflows.site_id = CAST(sqlc.arg('SiteID') AS TEXT) AND workflows.kind = CAST(sqlc.arg('Kind') AS TEXT)
    AND workflows.started_at < CAST(sqlc.arg('To') AS INTEGER)
    AND (workflows.ended_at IS NULL OR workflows.ended_at >= CAST(sqlc.arg('From') AS INTEGER))
    AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR workflows.identity_id = sqlc.narg('IdentityID'))
    AND workflow_records.occurred_at >= CAST(sqlc.arg('From') AS INTEGER)
    AND workflow_records.occurred_at < CAST(sqlc.arg('To') AS INTEGER)
    AND (CAST(sqlc.narg('Event') AS TEXT) IS NULL OR json_extract(workflow_records.record_json, '$.input.event') = sqlc.narg('Event'))
ORDER BY workflow_records.occurred_at DESC, workflow_records.seq DESC LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: CountSiteWorkflowEventItems :one
-- How many items the arrays at Path of the payloads of a site's events of a workflow kind have, of the events read
-- from Since, of one identity with IdentityID or else of the site: the alarms that its snoozes of a day snoozed
SELECT CAST(COALESCE(SUM(json_array_length(workflow_records.record_json, CAST(sqlc.arg('Path') AS TEXT))), 0) AS INTEGER) AS items
FROM workflows JOIN workflow_records ON workflow_records.workflow_id = workflows.id
WHERE workflows.site_id = CAST(sqlc.arg('SiteID') AS TEXT) AND workflows.kind = CAST(sqlc.arg('Kind') AS TEXT)
    AND (workflows.ended_at IS NULL OR workflows.ended_at >= CAST(sqlc.arg('Since') AS INTEGER))
    AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR workflows.identity_id = sqlc.narg('IdentityID'))
    AND workflow_records.occurred_at >= CAST(sqlc.arg('Since') AS INTEGER)
    AND json_extract(workflow_records.record_json, '$.input.event') = CAST(sqlc.arg('Event') AS TEXT);

-- name: SiteWorkflowEffectsOfRange :many
-- The effects of a name of a site's workflows of a kind from From up to To, as the pushes of the alarms of a page
SELECT workflow_effects.* FROM workflows JOIN workflow_effects ON workflow_effects.workflow_id = workflows.id
WHERE workflows.site_id = CAST(sqlc.arg('SiteID') AS TEXT) AND workflows.kind = CAST(sqlc.arg('Kind') AS TEXT)
    AND workflows.started_at < CAST(sqlc.arg('To') AS INTEGER)
    AND (workflows.ended_at IS NULL OR workflows.ended_at >= CAST(sqlc.arg('From') AS INTEGER))
    AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR workflows.identity_id = sqlc.narg('IdentityID'))
    AND workflow_effects.name = CAST(sqlc.arg('Name') AS TEXT)
    AND workflow_effects.occurred_at >= CAST(sqlc.arg('From') AS INTEGER)
    AND workflow_effects.occurred_at < CAST(sqlc.arg('To') AS INTEGER)
LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: LastWorkflowEffectResult :one
-- The result of a workflow's newest effect of a name, before the effect Before, whose result has Field equal to
-- Value and has NotNull: the push of one start of an alarm that reached no phone before this one
SELECT result_json FROM workflow_effects WHERE workflow_id = CAST(sqlc.arg('WorkflowID') AS TEXT)
    AND name = CAST(sqlc.arg('Name') AS TEXT) AND effect_key <> CAST(sqlc.arg('Before') AS TEXT)
    AND occurred_at <= CAST(sqlc.arg('At') AS INTEGER)
    AND json_extract(result_json, '$.collapse_id') = CAST(sqlc.arg('CollapseID') AS TEXT)
    AND json_extract(result_json, '$.no_phone') IS NOT NULL
ORDER BY occurred_at DESC, effect_key DESC LIMIT 1;

-- name: DueWorkflowsByWake :many
-- The open workflows whose wait has ended by Now, of every site, soonest first: a page of those after the last one
-- read (AfterWake, AfterID), so a workflow that stays due does not hide those after it
SELECT id, wake_at FROM workflows
WHERE ended_at IS NULL AND wake_at IS NOT NULL AND wake_at <= CAST(sqlc.arg('Now') AS INTEGER)
    AND wake_at >= CAST(sqlc.arg('AfterWake') AS INTEGER)
    AND (wake_at > CAST(sqlc.arg('AfterWake') AS INTEGER) OR id > CAST(sqlc.arg('AfterID') AS TEXT))
ORDER BY wake_at, id LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: DueWorkflowsByEvent :many
-- The events not yet read of the open workflows, of every site, oldest first: a page of those after the event After
SELECT workflow_events.id, workflow_events.workflow_id FROM workflow_events
WHERE workflow_events.id > CAST(sqlc.arg('After') AS INTEGER)
    AND (SELECT workflows.ended_at IS NULL FROM workflows WHERE workflows.id = workflow_events.workflow_id)
ORDER BY workflow_events.id LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: WorkflowEvents :many
-- A workflow's events not yet read, oldest first
SELECT * FROM workflow_events WHERE workflow_id = CAST(sqlc.arg('WorkflowID') AS TEXT) ORDER BY id
LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: CountWorkflowEvents :one
SELECT COUNT(*) FROM workflow_events WHERE workflow_id = CAST(sqlc.arg('WorkflowID') AS TEXT);

-- name: WorkflowRecords :many
-- A workflow's records, newest first
SELECT * FROM workflow_records WHERE workflow_id = CAST(sqlc.arg('WorkflowID') AS TEXT) ORDER BY seq DESC
LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: DueWorkflowEffects :many
-- The effects not yet sent whose next attempt is by Now, and that have not expired, of every site, soonest first
SELECT * FROM workflow_effects WHERE sent_at IS NULL AND next_attempt_at <= CAST(sqlc.arg('Now') AS INTEGER)
    AND (expires_at IS NULL OR expires_at > CAST(sqlc.arg('Now') AS INTEGER))
ORDER BY next_attempt_at LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: UrgentWorkflowEffects :many
-- The due effects, of every site, that expire soonest: a run sends them before the others, as an urgent push expires
-- soonest. An effect with no expiry is not one of them, and DueWorkflowEffects gives the oldest, so none waits for ever.
SELECT * FROM workflow_effects WHERE sent_at IS NULL AND next_attempt_at <= CAST(sqlc.arg('Now') AS INTEGER)
    AND expires_at > CAST(sqlc.arg('Now') AS INTEGER)
ORDER BY expires_at, next_attempt_at LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: WorkflowDueEffects :many
-- A workflow's effects not yet sent whose next attempt is by Now, and that have not expired, soonest first
SELECT * FROM workflow_effects WHERE workflow_id = CAST(sqlc.arg('WorkflowID') AS TEXT) AND sent_at IS NULL
    AND next_attempt_at <= CAST(sqlc.arg('Now') AS INTEGER)
    AND (expires_at IS NULL OR expires_at > CAST(sqlc.arg('Now') AS INTEGER))
ORDER BY next_attempt_at, effect_key;

-- name: GetWorkflowEffect :one
SELECT * FROM workflow_effects WHERE workflow_id = sqlc.arg('WorkflowID') AND effect_key = sqlc.arg('EffectKey');

-- name: ExpiredWorkflowEffects :many
-- The effects not sent that have expired by Now and are not parked, of every site: a page of those after the last one
-- read (AfterAttempt, AfterID). An effect that is parked has the last time there is as its next attempt, so it is
-- past what this and DueWorkflowEffects read of the index of the effects to send.
SELECT * FROM workflow_effects
WHERE sent_at IS NULL AND next_attempt_at < 253402300799999
    AND next_attempt_at >= CAST(sqlc.arg('AfterAttempt') AS INTEGER)
    AND (next_attempt_at > CAST(sqlc.arg('AfterAttempt') AS INTEGER) OR workflow_id > CAST(sqlc.arg('AfterID') AS TEXT))
    AND expires_at IS NOT NULL AND expires_at <= CAST(sqlc.arg('Now') AS INTEGER)
ORDER BY next_attempt_at, workflow_id LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: CountLateWorkflows :one
-- What the runner did not do in its time, of every site, for the readiness check, each count at most Limit:
-- Workflows are the open workflows whose wait ended before WorkflowsBefore, or with an event from before it that is
-- one of the Limit oldest not yet read. Effects are those of the Limit effects to send next that are from before
-- EffectsBefore and have not expired, whatever their next attempt, so one that is tried again and again is counted.
-- Failed are those of the Limit newest effects that are parked, as given up or expired, that are from FailedAfter or
-- later. Each reads an index, of the workflows that wake, of the events by ID, and of the effects not sent, and no
-- more than Limit of its rows.
SELECT
    (SELECT COUNT(*) FROM (
        SELECT late.id FROM (SELECT workflows.id FROM workflows WHERE workflows.ended_at IS NULL
            AND workflows.wake_at IS NOT NULL AND workflows.wake_at < CAST(sqlc.arg('WorkflowsBefore') AS INTEGER)
            ORDER BY workflows.wake_at LIMIT CAST(sqlc.arg('Limit') AS INTEGER)) AS late
        UNION
        SELECT unread.workflow_id FROM (SELECT workflow_events.workflow_id, workflow_events.occurred_at
            FROM workflow_events ORDER BY workflow_events.id LIMIT CAST(sqlc.arg('Limit') AS INTEGER)) AS unread
        WHERE unread.occurred_at < CAST(sqlc.arg('WorkflowsBefore') AS INTEGER))) AS workflows,
    (SELECT COUNT(*) FROM (SELECT workflow_effects.occurred_at, workflow_effects.expires_at FROM workflow_effects
        WHERE workflow_effects.sent_at IS NULL AND workflow_effects.next_attempt_at < 253402300799999
        ORDER BY workflow_effects.next_attempt_at LIMIT CAST(sqlc.arg('Limit') AS INTEGER)) AS pending
        WHERE pending.occurred_at < CAST(sqlc.arg('EffectsBefore') AS INTEGER)
            AND (pending.expires_at IS NULL OR pending.expires_at > CAST(sqlc.arg('Now') AS INTEGER))) AS effects,
    (SELECT COUNT(*) FROM (SELECT workflow_effects.occurred_at FROM workflow_effects
        WHERE workflow_effects.sent_at IS NULL AND workflow_effects.next_attempt_at = 253402300799999
        ORDER BY workflow_effects.rowid DESC LIMIT CAST(sqlc.arg('Limit') AS INTEGER)) AS parked
        WHERE parked.occurred_at >= CAST(sqlc.arg('FailedAfter') AS INTEGER)) AS failed;

-------
-- UPDATE
--------

-- name: StepWorkflow :execrows
-- Moves a workflow, only if its seq is still Was, so of two steps of it at once, one moves it and the other none
UPDATE workflows SET state = sqlc.arg('State'), context_json = sqlc.arg('ContextJson'), seq = sqlc.arg('Seq'),
    entered_at = sqlc.arg('EnteredAt'), wake_at = sqlc.narg('WakeAt'), updated_at = sqlc.arg('UpdatedAt'),
    ended_at = sqlc.narg('EndedAt')
WHERE id = sqlc.arg('ID') AND seq = sqlc.arg('Was') AND ended_at IS NULL;

-- name: SentWorkflowEffect :exec
-- An effect was sent, with what it sent to each
UPDATE workflow_effects SET sent_at = CAST(sqlc.arg('SentAt') AS INTEGER), result_json = sqlc.narg('ResultJson'), attempts = attempts + 1
WHERE workflow_id = sqlc.arg('WorkflowID') AND effect_key = sqlc.arg('EffectKey');

-- name: SetWorkflowEffectResult :exec
-- What an effect sent once it is done, as a push records what each phone was sent after the runner handed it on
UPDATE workflow_effects SET result_json = sqlc.narg('ResultJson')
WHERE workflow_id = sqlc.arg('WorkflowID') AND effect_key = sqlc.arg('EffectKey');

-- name: RetryWorkflowEffect :exec
-- An effect was not sent, and is tried again at NextAttemptAt
UPDATE workflow_effects SET next_attempt_at = sqlc.arg('NextAttemptAt'), result_json = sqlc.narg('ResultJson'),
    attempts = attempts + 1
WHERE workflow_id = sqlc.arg('WorkflowID') AND effect_key = sqlc.arg('EffectKey');

-- name: GiveUpWorkflowEffect :exec
-- An effect whose last try failed: it expires At, so it is not sent, with why it failed. It is parked, as what gave
-- it up gives its workflow the failed event.
UPDATE workflow_effects SET expires_at = CAST(sqlc.arg('At') AS INTEGER), result_json = sqlc.narg('ResultJson'),
    attempts = attempts + 1, next_attempt_at = 253402300799999
WHERE workflow_id = sqlc.arg('WorkflowID') AND effect_key = sqlc.arg('EffectKey');

-- name: ParkWorkflowEffect :execrows
-- An effect that expired before it was sent leaves the effects to send, one time: it is no rows if it was sent or
-- parked since it was read
UPDATE workflow_effects SET next_attempt_at = 253402300799999
WHERE workflow_id = sqlc.arg('WorkflowID') AND effect_key = sqlc.arg('EffectKey') AND sent_at IS NULL
    AND next_attempt_at < 253402300799999;

-- name: MoveWorkflowEvents :exec
-- The events that a workflow that continues did not read, to the workflow that goes on from it, in their order
UPDATE workflow_events SET workflow_id = CAST(sqlc.arg('To') AS TEXT) WHERE workflow_id = CAST(sqlc.arg('From') AS TEXT);

-------
-- DELETE
--------

-- name: DeleteWorkflowEvent :exec
DELETE FROM workflow_events WHERE id = sqlc.arg('ID');

-- name: DeleteWorkflowEvents :exec
-- The events a workflow that ended did not read
DELETE FROM workflow_events WHERE workflow_id = sqlc.arg('WorkflowID');

-- name: DeleteWorkflowRecordsUpTo :execrows
-- At most 100 records of one workflow up to the step Seq, oldest first, so a workflow keeps only its newest records.
-- It runs after each step that adds a record, in a write of its own, so it deletes one record, or 100 of a workflow
-- that has more than its site keeps (max_workflow_records of the site's control settings).
DELETE FROM workflow_records WHERE workflow_records.workflow_id = CAST(sqlc.arg('WorkflowID') AS TEXT)
    AND workflow_records.seq IN (SELECT old.seq FROM workflow_records AS old
        WHERE old.workflow_id = CAST(sqlc.arg('WorkflowID') AS TEXT) AND old.seq <= CAST(sqlc.arg('Seq') AS INTEGER)
        ORDER BY old.seq LIMIT 100);

-- name: DeleteOldWorkflows :execrows
-- At most 10000 workflows of every site that ended before Before, with their records, events and effects
DELETE FROM workflows WHERE workflows.id IN (
    SELECT old.id FROM workflows AS old WHERE old.ended_at IS NOT NULL AND old.ended_at < CAST(sqlc.arg('Before') AS INTEGER) LIMIT 10000);

-- name: DeleteAllWorkflows :exec
-- Every workflow, with its records, events and effects: staging starts with none. The runs of the cron jobs and the
-- daily stats stay.
DELETE FROM workflows;

-- name: DeleteOldWorkflowsOfKinds :execrows
-- At most 10000 workflows of Kinds that ended before Before, with their records, events and effects: the YAML of
-- each kind says how long its workflows are kept (keep), as those of the jobs a shorter time than the others
DELETE FROM workflows WHERE workflows.id IN (
    SELECT old.id FROM workflows AS old WHERE old.ended_at IS NOT NULL AND old.ended_at < CAST(sqlc.arg('Before') AS INTEGER)
        AND old.kind IN (sqlc.slice('Kinds')) LIMIT 10000);

-- name: WorkflowStatsOfDays :many
-- For each day (UTC) and kind, the workflows that ended from From: how many, how many ended in the state failed, and
-- the sum of their durations in ms and of the squares, for the daily stats (job_stats_daily)
SELECT CAST(strftime('%Y-%m-%d', ended_at / 1000, 'unixepoch') AS TEXT) AS day, kind, COUNT(*) AS total,
    CAST(COALESCE(SUM(state = 'failed'), 0) AS INTEGER) AS failed,
    CAST(COALESCE(SUM(ended_at - started_at), 0) AS REAL) AS duration_sum,
    CAST(COALESCE(SUM((ended_at - started_at) * (ended_at - started_at)), 0) AS REAL) AS duration_squared_sum
FROM workflows WHERE ended_at IS NOT NULL AND ended_at >= CAST(sqlc.arg('From') AS INTEGER)
GROUP BY day, kind;

-- name: EffectStatsOfDays :many
-- For each day (UTC), kind of workflow and effect, the effects made from From that are done: how many, how many were
-- not sent (given up, or expired first), and the sum of how long they took in ms and of the squares, for the daily
-- stats. An effect that is still to be sent, or to be tried again, is not counted yet.
SELECT CAST(strftime('%Y-%m-%d', e.occurred_at / 1000, 'unixepoch') AS TEXT) AS day, w.kind, e.name, COUNT(*) AS total,
    CAST(COALESCE(SUM(e.sent_at IS NULL), 0) AS INTEGER) AS failed,
    CAST(COALESCE(SUM(COALESCE(e.sent_at, e.expires_at, e.occurred_at) - e.occurred_at), 0) AS REAL) AS duration_sum,
    CAST(COALESCE(SUM((COALESCE(e.sent_at, e.expires_at, e.occurred_at) - e.occurred_at)
        * (COALESCE(e.sent_at, e.expires_at, e.occurred_at) - e.occurred_at)), 0) AS REAL) AS duration_squared_sum
FROM workflow_effects AS e JOIN workflows AS w ON w.id = e.workflow_id
WHERE e.occurred_at >= CAST(sqlc.arg('From') AS INTEGER) AND (e.sent_at IS NOT NULL OR e.next_attempt_at = 253402300799999)
GROUP BY day, w.kind, e.name;

-- name: FailedEffectsOfDays :many
-- The newest effects made from From that were not sent, newest first, each with its workflow, its site and why, so
-- the daily stats say what failed, and for which site
SELECT CAST(strftime('%Y-%m-%d', e.occurred_at / 1000, 'unixepoch') AS TEXT) AS day, w.kind, e.name, e.workflow_id, w.site_id,
    e.result_json
FROM workflow_effects AS e JOIN workflows AS w ON w.id = e.workflow_id
WHERE e.occurred_at >= CAST(sqlc.arg('From') AS INTEGER) AND e.sent_at IS NULL AND e.next_attempt_at = 253402300799999
ORDER BY e.occurred_at DESC LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: DeleteOldWorkflowRecords :execrows
-- At most 10000 records of every site from before Before, of any workflow: one that is still open keeps only its
-- newer records, and of those only its newest (DeleteWorkflowRecordsUpTo)
DELETE FROM workflow_records WHERE workflow_records.rowid IN (
    SELECT old.rowid FROM workflow_records AS old WHERE old.occurred_at < sqlc.arg('Before') LIMIT 10000);

-- name: DeleteOldWorkflowEffects :execrows
-- The effects of every site from before Before, of any workflow, so a workflow that stays open does not keep each
-- effect it sent: one not sent by then is never sent, as its tries are over long before. The table has no index by
-- time, so this reads only the 10000 effects added first, which are the oldest, not each effect.
DELETE FROM workflow_effects WHERE workflow_effects.occurred_at < CAST(sqlc.arg('Before') AS INTEGER)
    AND workflow_effects.rowid IN (SELECT old.rowid FROM workflow_effects AS old ORDER BY old.rowid LIMIT 10000);

-- name: DeleteContinuedWorkflows :exec
-- The workflows of a kind of a thing that ended in State, a state that continues, but Keep, the one that just
-- continued, with their records, events and effects
DELETE FROM workflows WHERE site_id = CAST(sqlc.arg('SiteID') AS TEXT) AND kind = CAST(sqlc.arg('Kind') AS TEXT)
    AND identity_id = CAST(sqlc.arg('IdentityID') AS INTEGER) AND subject = CAST(sqlc.arg('Subject') AS TEXT)
    AND state = CAST(sqlc.arg('State') AS TEXT) AND ended_at IS NOT NULL AND id <> CAST(sqlc.arg('Keep') AS TEXT);

-- name: DeleteSiteWorkflows :exec
-- Every workflow of a site that is deleted or, with IdentityID, of one of its identities that is deleted, with their
-- records, events and effects, but those of the kind Keep: the site's own workflow, whose effect deletes the site, ends
-- in its deleted state and is deleted 90 days later
DELETE FROM workflows WHERE site_id = sqlc.arg('SiteID') AND kind <> CAST(sqlc.arg('Keep') AS TEXT)
    AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR identity_id = sqlc.narg('IdentityID'));
