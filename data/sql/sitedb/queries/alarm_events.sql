-- name: CreateAlarmEvent :exec
-- One thing that happened to an identity's alarm, written once: it started, cleared, was snoozed or was pushed
INSERT INTO alarm_events (id, identity_id, alarm_type, kind, until_at, details_json, occurred_at)
VALUES (sqlc.arg('ID'), sqlc.arg('IdentityID'), sqlc.arg('AlarmType'), sqlc.arg('Kind'), sqlc.narg('UntilAt'), sqlc.narg('DetailsJson'), sqlc.arg('OccurredAt'));

-- name: AlarmEventsOfRange :many
-- The alarm events that occurred from From to before To, of one identity or, with none, of the site, the newest first
SELECT * FROM alarm_events
WHERE occurred_at >= sqlc.arg('From') AND occurred_at < sqlc.arg('To')
    AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR identity_id = sqlc.narg('IdentityID'))
ORDER BY occurred_at DESC, id DESC LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: AlarmEventDaysWrittenSince :many
-- The UTC days, as days since 1970, that ended before Before and had an alarm event written since Since: the days
-- whose alarm events are packaged again. The table has only the last days, so all of it is read.
SELECT DISTINCT CAST(occurred_at / 86400000 AS INTEGER) AS day FROM alarm_events
WHERE created_at >= sqlc.arg('Since') AND occurred_at < sqlc.arg('Before') ORDER BY 1 LIMIT 5000;

-- name: DeletePackagedAlarmEvents :execrows
-- The alarm events from before Before whose day's alarm events were packaged after they were written
DELETE FROM alarm_events
WHERE alarm_events.occurred_at < sqlc.arg('Before')
AND EXISTS (SELECT 1 FROM cold_days WHERE kind = 'alarm_events' AND date = date(alarm_events.occurred_at / 1000, 'unixepoch')
    AND cold_days.updated_at >= alarm_events.created_at);
