-- Workflows are state machines (utils/workflow), each of one thing of a site: an identity's alarms, or with a subject,
-- such as a connector's type, another thing of it. A workflow's row is its state and its context: the context is all
-- that its Go tasks keep, so no other table is read to step it. Each step is one transaction: it moves the row, only
-- if its seq is the one read, adds its record and its effects, and deletes the event it read. A state, an event and an
-- effect are not a list here, so a new one needs no migration: each workflow's YAML lists them. site_id is always the
-- site's own, from the request or the checker: '' is for a workflow of the server, not of a site, which data/db does
-- not start yet, and no site's ID is ''. An effect's result is its next event's payload, and a record keeps a step's
-- event and effects, so an effect takes what an event does and a record more. This DB is not backed up: a record is
-- kept 90 days. A workflow's context also keeps what a page shows of it, as the periods an alarm was low, so a page
-- reads a site's workflows of a time.

-- workflows are each workflow: open until it moves to an end state (ended_at). seq is how many steps moved it, and
-- wake_at is when its wait ends, if it waits for a time.
CREATE TABLE workflows (
    id TEXT PRIMARY KEY CHECK(length(id) <= 36 AND id <> ''),
    kind TEXT NOT NULL CHECK(length(kind) <= 64 AND kind <> ''), -- the workflow's name in its YAML
    version INTEGER NOT NULL CHECK(version BETWEEN 1 AND 1000000), -- the version of its YAML and tasks
    site_id TEXT NOT NULL CHECK(length(site_id) <= 32), -- '' for a workflow of the server, not of a site
    identity_id INTEGER NOT NULL CHECK(identity_id >= 0), -- 0 for a workflow of the site, not of an identity
    subject TEXT NOT NULL CHECK(length(subject) <= 64),
    state TEXT NOT NULL CHECK(length(state) <= 64 AND state <> ''),
    context_json TEXT NOT NULL CHECK(length(context_json) <= 16384 AND json_valid(context_json)),
    seq INTEGER NOT NULL CHECK(seq >= 1),
    entered_at INTEGER NOT NULL CHECK(entered_at BETWEEN 0 AND 253402300799999),
    wake_at INTEGER CHECK(wake_at BETWEEN 0 AND 253402300799999),
    started_at INTEGER NOT NULL CHECK(started_at BETWEEN 0 AND 253402300799999),
    updated_at INTEGER NOT NULL CHECK(updated_at BETWEEN 0 AND 253402300799999),
    ended_at INTEGER CHECK(ended_at BETWEEN 0 AND 253402300799999)
) STRICT;

-- workflow_records are each step that moved a workflow, as utils/workflow records it: its input, each move and why,
-- and its effects. They are what a person is shown of why the workflow is where it is, and what a replay checks.
CREATE TABLE workflow_records (
    workflow_id TEXT NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
    seq INTEGER NOT NULL CHECK(seq >= 1),
    from_state TEXT NOT NULL CHECK(length(from_state) <= 64), -- '' for the step that started it
    to_state TEXT NOT NULL CHECK(length(to_state) <= 64 AND to_state <> ''),
    record_json TEXT NOT NULL CHECK(length(record_json) <= 65536 AND json_valid(record_json)),
    occurred_at INTEGER NOT NULL CHECK(occurred_at BETWEEN 0 AND 253402300799999),
    PRIMARY KEY (workflow_id, seq)
) STRICT;

-- workflow_events are the events a workflow has not yet read, as a snooze or a reading, oldest first. A step that reads
-- one deletes it, and its record keeps it as its input.
CREATE TABLE workflow_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    workflow_id TEXT NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
    event TEXT NOT NULL CHECK(length(event) <= 64 AND event <> ''),
    payload_json TEXT CHECK(length(payload_json) <= 16384 AND json_valid(payload_json)), -- as a check of each alarm
    occurred_at INTEGER NOT NULL CHECK(occurred_at BETWEEN 0 AND 253402300799999)
) STRICT;

-- workflow_effects are each effect a step sent, as a push, by its key, so what sends it sends it at least one time and
-- a phone that gets it twice shows it one time. sent_at is when it was sent, and result_json what it sent to each. An
-- effect not sent by expires_at is not sent, as a push that is old news.
CREATE TABLE workflow_effects (
    workflow_id TEXT NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
    effect_key TEXT NOT NULL CHECK(length(effect_key) <= 32 AND effect_key <> ''),
    name TEXT NOT NULL CHECK(length(name) <= 64 AND name <> ''),
    payload_json TEXT CHECK(length(payload_json) <= 16384 AND json_valid(payload_json)),
    attempts INTEGER NOT NULL CHECK(attempts BETWEEN 0 AND 1000),
    next_attempt_at INTEGER NOT NULL CHECK(next_attempt_at BETWEEN 0 AND 253402300799999),
    sent_at INTEGER CHECK(sent_at BETWEEN 0 AND 253402300799999),
    result_json TEXT CHECK(length(result_json) <= 16384 AND json_valid(result_json)),
    expires_at INTEGER CHECK(expires_at BETWEEN 0 AND 253402300799999),
    occurred_at INTEGER NOT NULL CHECK(occurred_at BETWEEN 0 AND 253402300799999),
    PRIMARY KEY (workflow_id, effect_key)
) STRICT;

-- One open workflow of a kind of each thing, so two checks cannot both start one
CREATE UNIQUE INDEX workflows_open_idx ON workflows(kind, site_id, identity_id, subject) WHERE ended_at IS NULL;
-- The open workflows whose wait ends at a time, soonest first
CREATE INDEX workflows_wake_idx ON workflows(wake_at) WHERE ended_at IS NULL AND wake_at IS NOT NULL;
-- A site's workflows of a kind, newest first, and the ended workflows old enough to delete
CREATE INDEX workflows_site_idx ON workflows(site_id, kind, started_at);
CREATE INDEX workflows_ended_idx ON workflows(ended_at) WHERE ended_at IS NOT NULL;
-- The records old enough to delete, of every workflow
CREATE INDEX workflow_records_occurred_at_idx ON workflow_records(occurred_at);
-- A workflow's events, oldest first
CREATE INDEX workflow_events_workflow_idx ON workflow_events(workflow_id, id);
-- The effects to send, soonest first
CREATE INDEX workflow_effects_due_idx ON workflow_effects(next_attempt_at) WHERE sent_at IS NULL;

-- The runs of the cron jobs and the daily stats of the jobs and the workflows

-- A run of a cron job, kept about a minute, until it is summed into job_stats_daily
CREATE TABLE jobs (
    id INTEGER NOT NULL,
    queue TEXT NOT NULL CHECK(length(queue) <= 64),
    job TEXT NOT NULL CHECK(length(job) <= 256),
    job_status TEXT NOT NULL DEFAULT 'queued' CHECK(job_status IN ('queued', 'fetched', 'completed', 'failed')),
    execute_after INTEGER NOT NULL DEFAULT 0,
    remaining_attempts INTEGER NOT NULL DEFAULT 1,
    consumer_fetched_at INTEGER NOT NULL DEFAULT 0,
    finished_at INTEGER NOT NULL DEFAULT 0,
    deduping_key TEXT NOT NULL DEFAULT '' CHECK(length(deduping_key) <= 256),
    errors TEXT NOT NULL DEFAULT "[]" CHECK(length(errors) <= 51200 AND json_valid(errors)),
    run_id TEXT CHECK(length(run_id) <= 32), -- a failed run's job_id, which its logs have
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (id)
) STRICT;

-- The stats of one day of a cron job (queue cron) or of a kind of workflow (queue workflow), for reports
CREATE TABLE job_stats_daily (
    day_queue_job TEXT NOT NULL, -- YYYY-MM-DD::queue::job

    total_jobs INTEGER NOT NULL DEFAULT 0,
    total_success INTEGER NOT NULL DEFAULT 0,
    total_failed INTEGER NOT NULL DEFAULT 0,

    duration_sum REAL NOT NULL DEFAULT 0,
    duration_squared_sum REAL NOT NULL DEFAULT 0,

    errors TEXT  NOT  NULL  DEFAULT  "[]" CHECK(length(errors) <= 51200 AND json_valid(errors)),
    failed_run_ids_json TEXT NOT NULL DEFAULT "[]" CHECK(length(failed_run_ids_json) <= 1024 AND json_valid(failed_run_ids_json)), -- the day's last failed runs' job_ids

    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch() AS INTEGER)),
    updated_at INTEGER NOT NULL DEFAULT (CAST(unixepoch() AS INTEGER)),

    PRIMARY KEY (day_queue_job)
) STRICT;
