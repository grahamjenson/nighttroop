
-- name: SearchJobs :many
SELECT * FROM jobs
ORDER BY id DESC
LIMIT CAST(sqlc.arg('Limit') AS INTEGER) OFFSET CAST(sqlc.arg('Skip') AS INTEGER);

-- name: FindJob :one
SELECT
    *
FROM
    jobs
WHERE
    id = ?;


------
-- READ
------

------------
-- Job Stats
------------

-- name: GetJobsToBeSummarised :many
SELECT * FROM jobs
WHERE
    job_status IN ('completed', 'failed')
    AND remaining_attempts = 0
    AND created_at <= (CAST(unixepoch('subsec') * 1000 AS INTEGER) - CAST(sqlc.arg('SecondsAgo') AS INTEGER) * 1000); -- created_at is in milliseconds



------
-- DELETE
------

-- name: DeleteJobsByIds :exec
DELETE FROM jobs
WHERE id IN (sqlc.slice('ids'));



------
-- CRON
------

-- name: InsertSuccessfulCronJob :exec
INSERT INTO
    jobs (
        queue,
        job,
        consumer_fetched_at, -- started at
        job_status,
        finished_at, -- finished at
        created_at,
        updated_at,
        remaining_attempts
    )
VALUES
    (
        "cron",
        ?,
        ?,
        'completed',
        CAST(unixepoch('subsec') * 1000 AS INTEGER),
        CAST(unixepoch('subsec') * 1000 AS INTEGER),
        CAST(unixepoch('subsec') * 1000 AS INTEGER),
        0
    );

-- name: InsertFailedCronJob :exec
INSERT INTO
    jobs (
        queue,
        job,
        consumer_fetched_at, -- started at
        errors,
        run_id,
        job_status,
        finished_at, -- finished at
        created_at,
        updated_at,
        remaining_attempts
    )
VALUES
    (
        "cron",
        ?,
        ?,
        ?,
        ?,
        'failed',
        CAST(unixepoch('subsec') * 1000 AS INTEGER),
        CAST(unixepoch('subsec') * 1000 AS INTEGER),
        CAST(unixepoch('subsec') * 1000 AS INTEGER),
        0
    );