-------
-- CREATE
--------

-- name: InsertLog :exec
INSERT INTO logs (site_id, level, message, attributes, request_id, job_id, created_at, identity_id, identity_name, control_identity_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: InsertEvent :exec
INSERT INTO events (site_id, name, attributes, started_at, finished_at, request_id, job_id, identity_id, identity_name, control_identity_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: InsertError :exec
INSERT INTO errors (site_id, message, attributes, request_id, job_id, identity_id, identity_name, control_identity_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-------
-- READ
--------

-- name: SearchLogs :many
-- Newest first, only the site's, request's, job's, identity's and control admin's when SiteID, RequestID, JobID,
-- IdentityID and ControlIdentityID are set, and only those with
-- Search in their text when it is set
SELECT * FROM logs
WHERE (CAST(sqlc.narg('SiteID') AS TEXT) IS NULL OR site_id = sqlc.narg('SiteID'))
AND (CAST(sqlc.narg('Search') AS TEXT) IS NULL OR instr(lower(message), lower(sqlc.narg('Search'))) > 0 OR instr(lower(attributes), lower(sqlc.narg('Search'))) > 0)
AND (CAST(sqlc.narg('RequestID') AS TEXT) IS NULL OR request_id = sqlc.narg('RequestID'))
AND (CAST(sqlc.narg('JobID') AS TEXT) IS NULL OR job_id = sqlc.narg('JobID'))
AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR identity_id = sqlc.narg('IdentityID'))
AND (CAST(sqlc.narg('ControlIdentityID') AS INTEGER) IS NULL OR control_identity_id = sqlc.narg('ControlIdentityID'))
ORDER BY id DESC
LIMIT CAST(sqlc.arg('Limit') AS INTEGER) OFFSET CAST(sqlc.arg('Skip') AS INTEGER);

-- name: SearchEvents :many
-- Newest first, filtered as SearchLogs is, and only those named Type when it is set
SELECT * FROM events
WHERE (CAST(sqlc.narg('SiteID') AS TEXT) IS NULL OR site_id = sqlc.narg('SiteID'))
AND (CAST(sqlc.narg('Type') AS TEXT) IS NULL OR name = sqlc.narg('Type'))
AND (CAST(sqlc.narg('Search') AS TEXT) IS NULL OR instr(lower(name), lower(sqlc.narg('Search'))) > 0 OR instr(lower(attributes), lower(sqlc.narg('Search'))) > 0)
AND (CAST(sqlc.narg('RequestID') AS TEXT) IS NULL OR request_id = sqlc.narg('RequestID'))
AND (CAST(sqlc.narg('JobID') AS TEXT) IS NULL OR job_id = sqlc.narg('JobID'))
AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR identity_id = sqlc.narg('IdentityID'))
AND (CAST(sqlc.narg('ControlIdentityID') AS INTEGER) IS NULL OR control_identity_id = sqlc.narg('ControlIdentityID'))
ORDER BY id DESC
LIMIT CAST(sqlc.arg('Limit') AS INTEGER) OFFSET CAST(sqlc.arg('Skip') AS INTEGER);

-- name: SearchErrors :many
-- Newest first, filtered as SearchLogs is, and only those of the kind Type when it is set
SELECT * FROM errors
WHERE (CAST(sqlc.narg('SiteID') AS TEXT) IS NULL OR site_id = sqlc.narg('SiteID'))
AND (CAST(sqlc.narg('Type') AS TEXT) IS NULL OR json_extract(attributes, '$.kind') = sqlc.narg('Type'))
AND (CAST(sqlc.narg('Search') AS TEXT) IS NULL OR instr(lower(message), lower(sqlc.narg('Search'))) > 0 OR instr(lower(attributes), lower(sqlc.narg('Search'))) > 0)
AND (CAST(sqlc.narg('RequestID') AS TEXT) IS NULL OR request_id = sqlc.narg('RequestID'))
AND (CAST(sqlc.narg('JobID') AS TEXT) IS NULL OR job_id = sqlc.narg('JobID'))
AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR identity_id = sqlc.narg('IdentityID'))
AND (CAST(sqlc.narg('ControlIdentityID') AS INTEGER) IS NULL OR control_identity_id = sqlc.narg('ControlIdentityID'))
ORDER BY id DESC
LIMIT CAST(sqlc.arg('Limit') AS INTEGER) OFFSET CAST(sqlc.arg('Skip') AS INTEGER);

-- name: GetLog :one
SELECT * FROM logs WHERE id = sqlc.arg('ID');

-- name: GetEvent :one
SELECT * FROM events WHERE id = sqlc.arg('ID');

-- name: GetError :one
SELECT * FROM errors WHERE id = sqlc.arg('ID');

-- The site's own rows, for its logs pages. SearchLogs and SearchErrors with SiteID set match the same rows, but
-- their optional SiteID keeps SQLite from using the (site_id, id) index, so they walk every site's rows.
--
-- A search, or a filter that reads the attributes or is by identity, looks through only the site's newest 10,000 rows: from the id of
-- its 10,000th newest, or every row when it has fewer. A site can fill a table with its own rows, as every request
-- logs one, and reading all of them would take a site's admin most of a second of CPU per search. Without a search
-- the (site_id, id) index pages through every row cheaply.

-- name: SearchSiteLogs :many
-- Newest first, only those with Search in their text when it is set
SELECT own.* FROM logs own
WHERE own.site_id = CAST(sqlc.arg('SiteID') AS TEXT)
AND own.id >= CASE WHEN CAST(sqlc.narg('Search') AS TEXT) IS NULL AND CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL THEN 0 ELSE COALESCE((SELECT newest.id FROM logs newest
  WHERE newest.site_id = CAST(sqlc.arg('SiteID') AS TEXT) ORDER BY newest.id DESC LIMIT 1 OFFSET 9999), 0) END
AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR own.identity_id = sqlc.narg('IdentityID'))
AND (CAST(sqlc.narg('Search') AS TEXT) IS NULL OR instr(lower(own.message), lower(sqlc.narg('Search'))) > 0 OR instr(lower(own.attributes), lower(sqlc.narg('Search'))) > 0)
ORDER BY own.id DESC
LIMIT CAST(sqlc.arg('Limit') AS INTEGER) OFFSET CAST(sqlc.arg('Skip') AS INTEGER);

-- name: SearchSiteErrors :many
-- Newest first, only those of the kind Type when it is set, and only those with Search in their text when it is set
SELECT own.* FROM errors own
WHERE own.site_id = CAST(sqlc.arg('SiteID') AS TEXT)
AND own.id >= CASE WHEN CAST(sqlc.narg('Search') AS TEXT) IS NULL AND CAST(sqlc.narg('Type') AS TEXT) IS NULL AND CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL THEN 0
  ELSE COALESCE((SELECT newest.id FROM errors newest WHERE newest.site_id = CAST(sqlc.arg('SiteID') AS TEXT) ORDER BY newest.id DESC
  LIMIT 1 OFFSET 9999), 0) END
AND (CAST(sqlc.narg('Type') AS TEXT) IS NULL OR json_extract(own.attributes, '$.kind') = sqlc.narg('Type'))
AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR own.identity_id = sqlc.narg('IdentityID'))
AND (CAST(sqlc.narg('Search') AS TEXT) IS NULL OR instr(lower(own.message), lower(sqlc.narg('Search'))) > 0 OR instr(lower(own.attributes), lower(sqlc.narg('Search'))) > 0)
ORDER BY own.id DESC
LIMIT CAST(sqlc.arg('Limit') AS INTEGER) OFFSET CAST(sqlc.arg('Skip') AS INTEGER);

-- name: SearchSiteEvents :many
-- Newest first, the site's own events, which is all a site may see, only those named Type when it is set
SELECT own.* FROM events own
WHERE own.site_id = CAST(sqlc.arg('SiteID') AS TEXT)
AND own.id >= CASE WHEN CAST(sqlc.narg('Search') AS TEXT) IS NULL AND CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL THEN 0 ELSE COALESCE((SELECT newest.id FROM events newest
  WHERE newest.site_id = CAST(sqlc.arg('SiteID') AS TEXT) ORDER BY newest.id DESC LIMIT 1 OFFSET 9999), 0) END
AND (CAST(sqlc.narg('Type') AS TEXT) IS NULL OR own.name = sqlc.narg('Type'))
AND (CAST(sqlc.narg('IdentityID') AS INTEGER) IS NULL OR own.identity_id = sqlc.narg('IdentityID'))
AND (CAST(sqlc.narg('Search') AS TEXT) IS NULL OR instr(lower(own.name), lower(sqlc.narg('Search'))) > 0
  OR instr(lower(own.attributes), lower(sqlc.narg('Search'))) > 0)
ORDER BY own.id DESC
LIMIT CAST(sqlc.arg('Limit') AS INTEGER) OFFSET CAST(sqlc.arg('Skip') AS INTEGER);

-- name: GetSiteEvent :one
SELECT * FROM events
WHERE id = sqlc.arg('ID') AND site_id = sqlc.arg('SiteID');

-- name: GetSiteLog :one
SELECT * FROM logs WHERE id = sqlc.arg('ID') AND site_id = sqlc.arg('SiteID');

-- name: GetSiteError :one
SELECT * FROM errors WHERE id = sqlc.arg('ID') AND site_id = sqlc.arg('SiteID');

-------
-- DELETE
--------

-- name: TrimLogs :execresult
-- Deletes all but the newest Keep rows. A row's id is one more than the newest's and rows are only deleted oldest
-- first, so the newest Keep are those within Keep of the newest id, which is read from the end of the table rather
-- than walking back over Keep rows on every trim.
DELETE FROM logs WHERE id <= (SELECT MAX(newest.id) FROM logs newest) - CAST(sqlc.arg('Keep') AS INTEGER);

-- name: TrimEvents :execresult
-- Deletes all but the newest Keep rows, as TrimLogs does
DELETE FROM events WHERE id <= (SELECT MAX(newest.id) FROM events newest) - CAST(sqlc.arg('Keep') AS INTEGER);

-- name: TrimErrors :execresult
-- Deletes all but the newest Keep rows, as TrimLogs does
DELETE FROM errors WHERE id <= (SELECT MAX(newest.id) FROM errors newest) - CAST(sqlc.arg('Keep') AS INTEGER);

-- name: TrimLogsBefore :execresult
-- Deletes the rows older than Before. Rows are written in the order of their times, so those are the rows before the
-- oldest row kept, which is read from the start of the table, or every row when none is kept.
DELETE FROM logs WHERE id < COALESCE(
    (SELECT MIN(kept.id) FROM logs kept WHERE kept.created_at >= CAST(sqlc.arg('Before') AS INTEGER)),
    (SELECT MAX(newest.id) + 1 FROM logs newest));

-- name: TrimEventsBefore :execresult
-- Deletes the rows that started before Before, as TrimLogsBefore does
DELETE FROM events WHERE id < COALESCE(
    (SELECT MIN(kept.id) FROM events kept WHERE kept.started_at >= CAST(sqlc.arg('Before') AS INTEGER)),
    (SELECT MAX(newest.id) + 1 FROM events newest));

-- name: TrimErrorsBefore :execresult
-- Deletes the rows older than Before, as TrimLogsBefore does
DELETE FROM errors WHERE id < COALESCE(
    (SELECT MIN(kept.id) FROM errors kept WHERE kept.created_at >= CAST(sqlc.arg('Before') AS INTEGER)),
    (SELECT MAX(newest.id) + 1 FROM errors newest));

-- name: RecentConnectorEvents :many
-- The newest events of one of the site's connectors, by the connector_type the sync events record
SELECT * FROM events
WHERE site_id = CAST(sqlc.arg('SiteID') AS TEXT) AND json_extract(attributes, '$.connector_type') = sqlc.arg('ConnectorType')
ORDER BY id DESC
LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: RecentConnectorErrors :many
-- The newest errors of one of the site's connectors
SELECT * FROM errors
WHERE site_id = CAST(sqlc.arg('SiteID') AS TEXT) AND json_extract(attributes, '$.kind') = 'connector' AND json_extract(attributes, '$.connector_type') = sqlc.arg('ConnectorType')
ORDER BY id DESC
LIMIT CAST(sqlc.arg('Limit') AS INTEGER);
