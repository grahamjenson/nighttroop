-- name: CreateAlarmEvent :exec
-- One thing that happened to an identity's alarm: it became active (with no DurationMs: it is open), was snoozed for
-- DurationMs, or was pushed
INSERT INTO alarm_events (id, identity_id, alarm_type, kind, details_json, occurred_at, duration_ms)
VALUES (sqlc.arg('ID'), sqlc.arg('IdentityID'), sqlc.arg('AlarmType'), sqlc.arg('Kind'), sqlc.narg('DetailsJson'), sqlc.arg('OccurredAt'), sqlc.narg('DurationMs'));

-- name: CloseAlarmEvents :execrows
-- Closes an identity's open alarm of a type at EndedAt, with no read: the one that started at OccurredAt or, with
-- none, each of them. With Cleanup its details say that the cleanup closed it, so its end is not exact. An alarm
-- lasts from no time to the most a row holds.
UPDATE alarm_events SET
    duration_ms = MIN(MAX(CAST(sqlc.arg('EndedAt') AS INTEGER) - occurred_at, 0), 31622400000),
    details_json = CASE WHEN CAST(sqlc.arg('Cleanup') AS BOOLEAN) THEN json_set(COALESCE(details_json, '{}'), '$.closed', 'cleanup') ELSE details_json END,
    updated_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE identity_id = sqlc.arg('IdentityID') AND alarm_type = sqlc.arg('AlarmType') AND kind = 'alarm' AND duration_ms IS NULL
    AND (CAST(sqlc.narg('OccurredAt') AS INTEGER) IS NULL OR occurred_at = sqlc.narg('OccurredAt'));

-- name: OpenAlarmEvents :many
-- The site's open alarms, which the cleanup closes if they are not active: at most one an identity and type
SELECT * FROM alarm_events WHERE kind = 'alarm' AND duration_ms IS NULL ORDER BY identity_id, alarm_type LIMIT 1000;

-- name: EndAlarmSnoozes :exec
-- Ends, at At, an identity's snoozes of an alarm that have not ended, as a new snooze takes their place. A snooze
-- lasts at most a day (alarms.MaxSnooze), so only the events of the day before At are read.
UPDATE alarm_events SET duration_ms = CAST(sqlc.arg('At') AS INTEGER) - occurred_at, updated_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE occurred_at >= sqlc.arg('At') - 86400000 AND occurred_at <= sqlc.arg('At') AND identity_id = sqlc.arg('IdentityID')
    AND alarm_type = sqlc.arg('AlarmType') AND kind = 'snoozed' AND occurred_at + duration_ms > sqlc.arg('At');

-- name: AlarmEventsOfRange :many
-- The alarm events that occurred from From to before To, of one identity or, with none, of the site, the newest first
SELECT * FROM alarm_events
WHERE occurred_at >= sqlc.arg('From') AND occurred_at < sqlc.arg('To')
    AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR identity_id = sqlc.narg('IdentityID'))
ORDER BY occurred_at DESC, id DESC LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: AlarmEventDaysWrittenSince :many
-- The UTC days, as days since 1970, that ended before Before and had an alarm event written since Since: the days
-- whose alarm events are packaged again. An event is of the day it started in. The table has only the last days, so
-- all of it is read.
SELECT DISTINCT CAST(occurred_at / 86400000 AS INTEGER) AS day FROM alarm_events
WHERE updated_at >= sqlc.arg('Since') AND occurred_at < sqlc.arg('Before') ORDER BY 1 LIMIT 5000;

-- name: DeletePackagedAlarmEvents :execrows
-- The alarm events from before Before whose day's alarm events were packaged after they were last written. An open
-- alarm is never deleted: it stays a row until it is closed.
DELETE FROM alarm_events
WHERE alarm_events.occurred_at < sqlc.arg('Before') AND NOT (alarm_events.kind = 'alarm' AND alarm_events.duration_ms IS NULL)
AND EXISTS (SELECT 1 FROM cold_days WHERE kind = 'alarm_events' AND date = date(alarm_events.occurred_at / 1000, 'unixepoch')
    AND cold_days.updated_at >= alarm_events.updated_at);
