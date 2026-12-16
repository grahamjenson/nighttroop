-- The alarm and snooze machines of each site's identities (docs/alarms.md). Only data/db writes them, each transition
-- in one transaction with its machine's row. Each query is of one site, but those that find or delete rows of every
-- site for the server's upkeep.

-------
-- CREATE
--------

-- name: UpsertAlarm :exec
-- Keeps an alarm machine's state, with its open transition
INSERT INTO alarms (site_id, identity_id, alarm_type, state, transition_id, since, active_since, notified_at)
VALUES (sqlc.arg('SiteID'), sqlc.arg('IdentityID'), sqlc.arg('AlarmType'), sqlc.arg('State'), sqlc.arg('TransitionID'),
    sqlc.arg('Since'), sqlc.arg('ActiveSince'), sqlc.arg('NotifiedAt'))
ON CONFLICT (site_id, identity_id, alarm_type) DO UPDATE SET
    state = excluded.state,
    transition_id = excluded.transition_id,
    since = excluded.since,
    active_since = excluded.active_since,
    notified_at = excluded.notified_at;

-- name: UpsertSnooze :exec
-- Keeps a snooze machine's state, with its open transition
INSERT INTO snoozes (site_id, identity_id, alarm_type, state, transition_id, since, until)
VALUES (sqlc.arg('SiteID'), sqlc.arg('IdentityID'), sqlc.arg('AlarmType'), sqlc.arg('State'), sqlc.arg('TransitionID'),
    sqlc.arg('Since'), sqlc.arg('Until'))
ON CONFLICT (site_id, identity_id, alarm_type) DO UPDATE SET
    state = excluded.state,
    transition_id = excluded.transition_id,
    since = excluded.since,
    until = excluded.until;

-- name: CreateAlarmTransition :exec
-- Opens an alarm machine's new state, with no ended_at
INSERT INTO alarm_transitions (id, site_id, identity_id, alarm_type, state, reason, details_json, push_notification_json, occurred_at)
VALUES (sqlc.arg('ID'), sqlc.arg('SiteID'), sqlc.arg('IdentityID'), sqlc.arg('AlarmType'), sqlc.arg('State'), sqlc.arg('Reason'),
    sqlc.narg('DetailsJson'), sqlc.narg('PushNotificationJson'), sqlc.arg('OccurredAt'));

-- name: CreateSnoozeTransition :exec
-- Opens a snooze machine's new state, with no ended_at
INSERT INTO snooze_transitions (id, site_id, identity_id, alarm_type, state, reason, until, occurred_at)
VALUES (sqlc.arg('ID'), sqlc.arg('SiteID'), sqlc.arg('IdentityID'), sqlc.arg('AlarmType'), sqlc.arg('State'), sqlc.arg('Reason'),
    sqlc.narg('Until'), sqlc.arg('OccurredAt'));

-------
-- READ
--------

-- name: SiteAlarms :many
-- Every alarm machine of a site, which a check reads in its transaction
SELECT * FROM alarms WHERE site_id = sqlc.arg('SiteID') ORDER BY identity_id, alarm_type LIMIT 10000;

-- name: SiteSnoozes :many
-- Every snooze machine of a site, which a check reads in its transaction
SELECT * FROM snoozes WHERE site_id = sqlc.arg('SiteID') ORDER BY identity_id, alarm_type LIMIT 10000;

-- name: IdentityAlarms :many
SELECT * FROM alarms WHERE site_id = sqlc.arg('SiteID') AND identity_id = sqlc.arg('IdentityID') ORDER BY alarm_type LIMIT 100;

-- name: IdentitySnoozes :many
SELECT * FROM snoozes WHERE site_id = sqlc.arg('SiteID') AND identity_id = sqlc.arg('IdentityID') ORDER BY alarm_type LIMIT 100;

-- name: SitesWithMachinesOn :many
-- The sites with an alarm machine that is not inactive, or a snooze machine that is not awake: those the checker must
-- check though no alarm of theirs is on, as one was turned off while it was active
SELECT site_id FROM alarms WHERE state <> 'inactive'
UNION
SELECT site_id FROM snoozes WHERE state <> 'awake'
LIMIT 100000;

-- name: AlarmTransitionsOfRange :many
-- A site's alarm transitions that occurred from From to before To, of one identity or, with none, of all, the newest first
SELECT * FROM alarm_transitions
WHERE site_id = sqlc.arg('SiteID') AND occurred_at >= sqlc.arg('From') AND occurred_at < sqlc.arg('To')
    AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR identity_id = sqlc.narg('IdentityID'))
ORDER BY occurred_at DESC, id DESC LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: SnoozeTransitionsOfRange :many
-- A site's snooze transitions that occurred from From to before To, of one identity or, with none, of all, the newest first
SELECT * FROM snooze_transitions
WHERE site_id = sqlc.arg('SiteID') AND occurred_at >= sqlc.arg('From') AND occurred_at < sqlc.arg('To')
    AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR identity_id = sqlc.narg('IdentityID'))
ORDER BY occurred_at DESC, id DESC LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: CountSnoozeTransitionsSince :one
-- How many snooze transitions of a site, of one identity or, with none, of all, occurred from Since, to cap how many
-- a site and each of its identities write
SELECT COUNT(*) FROM snooze_transitions WHERE site_id = sqlc.arg('SiteID') AND occurred_at >= sqlc.arg('Since')
    AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR identity_id = sqlc.narg('IdentityID'));

-- name: UnsentAlarmPushes :many
-- The open alarm transitions of every site that occurred from Since, and have a push that was never tried: those
-- whose push a server that stopped did not send, which the next server sends as it starts. The index of occurred_at
-- finds them, so a start reads only the transitions from Since.
SELECT * FROM alarm_transitions
WHERE occurred_at >= sqlc.arg('Since') AND ended_at IS NULL
    AND push_notification_json IS NOT NULL AND push_notification_at IS NULL
ORDER BY occurred_at, id LIMIT 1000;

-- name: LastAlarmPushNoPhone :one
-- The newest push of one start of an identity's alarm (its collapse ID, from Since to At) that reached no device: the
-- site is told of a start that reaches no device one time for each reason, not at each repeat
SELECT push_notification_json FROM alarm_transitions
WHERE site_id = sqlc.arg('SiteID') AND occurred_at >= sqlc.arg('Since') AND occurred_at <= sqlc.arg('At') AND identity_id = sqlc.arg('IdentityID')
    AND json_extract(push_notification_json, '$.collapse_id') = CAST(sqlc.arg('CollapseID') AS TEXT)
    AND json_extract(push_notification_json, '$.no_phone') IS NOT NULL
ORDER BY occurred_at DESC, id DESC LIMIT 1;

-------
-- UPDATE
--------

-- name: EndAlarmTransition :execrows
-- Closes an alarm machine's open transition at EndedAt, as it goes to another state
UPDATE alarm_transitions SET ended_at = MAX(CAST(sqlc.arg('EndedAt') AS INTEGER), occurred_at)
WHERE id = sqlc.arg('ID') AND site_id = sqlc.arg('SiteID') AND ended_at IS NULL;

-- name: EndSnoozeTransition :execrows
-- Closes a snooze machine's open transition at EndedAt, as it goes to another state
UPDATE snooze_transitions SET ended_at = MAX(CAST(sqlc.arg('EndedAt') AS INTEGER), occurred_at)
WHERE id = sqlc.arg('ID') AND site_id = sqlc.arg('SiteID') AND ended_at IS NULL;

-- name: PushedAlarmTransition :exec
-- Records that a transition's push was sent, and what each device was sent
UPDATE alarm_transitions SET push_notification_at = sqlc.arg('PushNotificationAt'), push_notification_json = sqlc.arg('PushNotificationJson')
WHERE id = sqlc.arg('ID') AND site_id = sqlc.arg('SiteID');

-------
-- DELETE
--------

-- name: DeleteOldAlarmTransitions :execrows
-- At most 10000 closed alarm transitions of every site that started before Before. An open one is its machine's
-- state, so it is kept however old it is.
DELETE FROM alarm_transitions WHERE alarm_transitions.id IN (
    SELECT old.id FROM alarm_transitions AS old WHERE old.occurred_at < sqlc.arg('Before') AND old.ended_at IS NOT NULL LIMIT 10000);

-- name: DeleteOldSnoozeTransitions :execrows
-- At most 10000 closed snooze transitions of every site that started before Before
DELETE FROM snooze_transitions WHERE snooze_transitions.id IN (
    SELECT old.id FROM snooze_transitions AS old WHERE old.occurred_at < sqlc.arg('Before') AND old.ended_at IS NOT NULL LIMIT 10000);

-- name: DeleteSiteAlarms :exec
-- Every alarm machine of a site that is deleted or, with IdentityID, of one of its identities that is deleted
DELETE FROM alarms WHERE site_id = sqlc.arg('SiteID')
    AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR identity_id = sqlc.narg('IdentityID'));

-- name: DeleteSiteSnoozes :exec
DELETE FROM snoozes WHERE site_id = sqlc.arg('SiteID')
    AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR identity_id = sqlc.narg('IdentityID'));

-- name: DeleteSiteAlarmTransitions :exec
DELETE FROM alarm_transitions WHERE site_id = sqlc.arg('SiteID')
    AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR identity_id = sqlc.narg('IdentityID'));

-- name: DeleteSiteSnoozeTransitions :exec
DELETE FROM snooze_transitions WHERE site_id = sqlc.arg('SiteID')
    AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR identity_id = sqlc.narg('IdentityID'));
