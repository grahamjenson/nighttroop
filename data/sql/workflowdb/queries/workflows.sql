-- The workflows of each site (utils/workflow), their records, their events not yet read, and their effects. Only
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

-- name: DueWorkflows :many
-- The open workflows to step, of every site: those whose wait has ended by Now, and those with an event to read
SELECT id FROM workflows WHERE ended_at IS NULL AND wake_at IS NOT NULL AND wake_at <= CAST(sqlc.arg('Now') AS INTEGER)
UNION
SELECT workflow_id FROM workflow_events
LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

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

-- name: RetryWorkflowEffect :exec
-- An effect was not sent, and is tried again at NextAttemptAt
UPDATE workflow_effects SET next_attempt_at = sqlc.arg('NextAttemptAt'), result_json = sqlc.narg('ResultJson'),
    attempts = attempts + 1
WHERE workflow_id = sqlc.arg('WorkflowID') AND effect_key = sqlc.arg('EffectKey');

-- name: GiveUpWorkflowEffect :exec
-- An effect whose last try failed: it expires At, so it is not sent, with why it failed
UPDATE workflow_effects SET expires_at = CAST(sqlc.arg('At') AS INTEGER), result_json = sqlc.narg('ResultJson'),
    attempts = attempts + 1
WHERE workflow_id = sqlc.arg('WorkflowID') AND effect_key = sqlc.arg('EffectKey');

-------
-- DELETE
--------

-- name: DeleteWorkflowEvent :exec
DELETE FROM workflow_events WHERE id = sqlc.arg('ID');

-- name: DeleteOldWorkflows :execrows
-- At most 10000 workflows of every site that ended before Before, with their records, events and effects
DELETE FROM workflows WHERE workflows.id IN (
    SELECT old.id FROM workflows AS old WHERE old.ended_at IS NOT NULL AND old.ended_at < CAST(sqlc.arg('Before') AS INTEGER) LIMIT 10000);

-- name: DeleteOldWorkflowRecords :execrows
-- At most 10000 records of every site from before Before, of the workflows that are still open
DELETE FROM workflow_records WHERE workflow_records.rowid IN (
    SELECT old.rowid FROM workflow_records AS old WHERE old.occurred_at < sqlc.arg('Before') LIMIT 10000);

-- name: DeleteSiteWorkflows :exec
-- Every workflow of a site that is deleted or, with IdentityID, of one of its identities that is deleted, with their
-- records, events and effects, but those of the kind Keep: the site's own workflow, whose effect deletes the site, ends
-- in its deleted state and is deleted 90 days later
DELETE FROM workflows WHERE site_id = sqlc.arg('SiteID') AND kind <> CAST(sqlc.arg('Keep') AS TEXT)
    AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR identity_id = sqlc.narg('IdentityID'));
