-- The alarm and snooze machines of the site's identities (docs/alarms.md). Only data/db writes them, each transition
-- in one transaction with its machine's row.

-------
-- CREATE
--------

-- name: UpsertAlarm :exec
-- Keeps an alarm machine's state, with its open transition
INSERT INTO alarms (identity_id, alarm_type, state, transition_id, since, active_since, notified_at)
VALUES (sqlc.arg('IdentityID'), sqlc.arg('AlarmType'), sqlc.arg('State'), sqlc.arg('TransitionID'), sqlc.arg('Since'),
    sqlc.arg('ActiveSince'), sqlc.arg('NotifiedAt'))
ON CONFLICT (identity_id, alarm_type) DO UPDATE SET
    state = excluded.state,
    transition_id = excluded.transition_id,
    since = excluded.since,
    active_since = excluded.active_since,
    notified_at = excluded.notified_at;

-- name: UpsertSnooze :exec
-- Keeps a snooze machine's state, with its open transition
INSERT INTO snoozes (identity_id, alarm_type, state, transition_id, since, until)
VALUES (sqlc.arg('IdentityID'), sqlc.arg('AlarmType'), sqlc.arg('State'), sqlc.arg('TransitionID'), sqlc.arg('Since'), sqlc.arg('Until'))
ON CONFLICT (identity_id, alarm_type) DO UPDATE SET
    state = excluded.state,
    transition_id = excluded.transition_id,
    since = excluded.since,
    until = excluded.until;

-- name: CreateAlarmTransition :exec
-- Opens an alarm machine's new state, with no ended_at
INSERT INTO alarm_transitions (id, identity_id, alarm_type, state, reason, details_json, push_notification_json, occurred_at)
VALUES (sqlc.arg('ID'), sqlc.arg('IdentityID'), sqlc.arg('AlarmType'), sqlc.arg('State'), sqlc.arg('Reason'),
    sqlc.narg('DetailsJson'), sqlc.narg('PushNotificationJson'), sqlc.arg('OccurredAt'));

-- name: CreateSnoozeTransition :exec
-- Opens a snooze machine's new state, with no ended_at
INSERT INTO snooze_transitions (id, identity_id, alarm_type, state, reason, until, occurred_at)
VALUES (sqlc.arg('ID'), sqlc.arg('IdentityID'), sqlc.arg('AlarmType'), sqlc.arg('State'), sqlc.arg('Reason'),
    sqlc.narg('Until'), sqlc.arg('OccurredAt'));

-------
-- READ
--------

-- name: SiteAlarms :many
-- Every alarm machine of the site, which a check reads in its transaction
SELECT * FROM alarms ORDER BY identity_id, alarm_type LIMIT 10000;

-- name: SiteSnoozes :many
-- Every snooze machine of the site, which a check reads in its transaction
SELECT * FROM snoozes ORDER BY identity_id, alarm_type LIMIT 10000;

-- name: IdentityAlarms :many
SELECT * FROM alarms WHERE identity_id = sqlc.arg('IdentityID') ORDER BY alarm_type;

-- name: IdentitySnoozes :many
SELECT * FROM snoozes WHERE identity_id = sqlc.arg('IdentityID') ORDER BY alarm_type;

-- name: AlarmTransitionsOfRange :many
-- The alarm transitions that occurred from From to before To, of one identity or, with none, of the site, the newest first
SELECT * FROM alarm_transitions
WHERE occurred_at >= sqlc.arg('From') AND occurred_at < sqlc.arg('To')
    AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR identity_id = sqlc.narg('IdentityID'))
ORDER BY occurred_at DESC, id DESC LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: SnoozeTransitionsOfRange :many
-- The snooze transitions that occurred from From to before To, of one identity or, with none, of the site, the newest first
SELECT * FROM snooze_transitions
WHERE occurred_at >= sqlc.arg('From') AND occurred_at < sqlc.arg('To')
    AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR identity_id = sqlc.narg('IdentityID'))
ORDER BY occurred_at DESC, id DESC LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: AlarmTransitionDaysWrittenSince :many
-- The UTC days, as days since 1970, that ended before Before and had an alarm transition written since Since: the
-- days whose alarm transitions are packaged again. A transition is of the day it occurred in. The table has only the
-- last days, so all of it is read.
SELECT DISTINCT CAST(occurred_at / 86400000 AS INTEGER) AS day FROM alarm_transitions
WHERE updated_at >= sqlc.arg('Since') AND occurred_at < sqlc.arg('Before') ORDER BY 1 LIMIT 5000;

-- name: SnoozeTransitionDaysWrittenSince :many
-- The UTC days, as AlarmTransitionDaysWrittenSince, of the snooze transitions
SELECT DISTINCT CAST(occurred_at / 86400000 AS INTEGER) AS day FROM snooze_transitions
WHERE updated_at >= sqlc.arg('Since') AND occurred_at < sqlc.arg('Before') ORDER BY 1 LIMIT 5000;

-------
-- UPDATE
--------

-- name: EndAlarmTransition :execrows
-- Closes an alarm machine's open transition at EndedAt, as it goes to another state
UPDATE alarm_transitions SET ended_at = MAX(CAST(sqlc.arg('EndedAt') AS INTEGER), occurred_at), updated_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE id = sqlc.arg('ID') AND ended_at IS NULL;

-- name: EndSnoozeTransition :execrows
-- Closes a snooze machine's open transition at EndedAt, as it goes to another state
UPDATE snooze_transitions SET ended_at = MAX(CAST(sqlc.arg('EndedAt') AS INTEGER), occurred_at), updated_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE id = sqlc.arg('ID') AND ended_at IS NULL;

-- name: PushedAlarmTransition :exec
-- Records that a transition's push was sent, and what each device was sent
UPDATE alarm_transitions SET push_notification_at = sqlc.arg('PushNotificationAt'), push_notification_json = sqlc.arg('PushNotificationJson'),
    updated_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE id = sqlc.arg('ID');

-------
-- DELETE
--------

-- name: DeletePackagedAlarmTransitions :execrows
-- The alarm transitions from before Before whose day was packaged after they were last written. An open transition is
-- never deleted: it stays a row until it is closed.
DELETE FROM alarm_transitions
WHERE alarm_transitions.occurred_at < sqlc.arg('Before') AND alarm_transitions.ended_at IS NOT NULL
AND EXISTS (SELECT 1 FROM cold_days WHERE kind = 'alarm_transitions' AND date = date(alarm_transitions.occurred_at / 1000, 'unixepoch')
    AND cold_days.updated_at >= alarm_transitions.updated_at);

-- name: DeletePackagedSnoozeTransitions :execrows
-- The snooze transitions, as DeletePackagedAlarmTransitions
DELETE FROM snooze_transitions
WHERE snooze_transitions.occurred_at < sqlc.arg('Before') AND snooze_transitions.ended_at IS NOT NULL
AND EXISTS (SELECT 1 FROM cold_days WHERE kind = 'snooze_transitions' AND date = date(snooze_transitions.occurred_at / 1000, 'unixepoch')
    AND cold_days.updated_at >= snooze_transitions.updated_at);
