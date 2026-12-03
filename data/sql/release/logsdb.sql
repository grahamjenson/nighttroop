-- The schema of this DB as of the last production release; see docs/migrations.md.
-- Written by `go run ./cmd/release_snapshot`. Do not edit.
CREATE TABLE errors (
    id INTEGER PRIMARY KEY,
    site_id TEXT CHECK(length(site_id) <= 32),
    message TEXT NOT NULL CHECK(length(message) <= 1024),
    attributes TEXT CHECK(length(attributes) <= 16384 AND json_valid(attributes)),
    request_id TEXT CHECK(length(request_id) <= 64),
    job_id TEXT CHECK(length(job_id) <= 32),
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    identity_id INTEGER,
    identity_name TEXT CHECK(length(identity_name) <= 64),
    control_identity_id INTEGER
) STRICT;
CREATE TABLE events (
    id INTEGER PRIMARY KEY,
    site_id TEXT CHECK(length(site_id) <= 32),
    name TEXT NOT NULL CHECK(length(name) <= 64),
    attributes TEXT CHECK(length(attributes) <= 4096 AND json_valid(attributes)),
    started_at INTEGER NOT NULL,
    finished_at INTEGER CHECK(finished_at >= started_at),
    request_id TEXT CHECK(length(request_id) <= 64),
    job_id TEXT CHECK(length(job_id) <= 32),
    identity_id INTEGER,
    identity_name TEXT CHECK(length(identity_name) <= 64),
    control_identity_id INTEGER
) STRICT;
CREATE TABLE logs (
    id INTEGER PRIMARY KEY,
    site_id TEXT CHECK(length(site_id) <= 32),
    level TEXT NOT NULL CHECK(level IN ('debug', 'info', 'warn', 'error')),
    message TEXT NOT NULL CHECK(length(message) <= 1024),
    attributes TEXT CHECK(length(attributes) <= 262144 AND json_valid(attributes)),
    request_id TEXT CHECK(length(request_id) <= 64),
    job_id TEXT CHECK(length(job_id) <= 32),
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    identity_id INTEGER,
    identity_name TEXT CHECK(length(identity_name) <= 64),
    control_identity_id INTEGER
) STRICT;
CREATE TABLE schema_migrations (version uint64,dirty bool);
CREATE INDEX errors_job ON errors (job_id) WHERE job_id IS NOT NULL;
CREATE INDEX errors_request ON errors (request_id) WHERE request_id IS NOT NULL;
CREATE INDEX errors_site ON errors (site_id, id);
CREATE INDEX events_job ON events (job_id) WHERE job_id IS NOT NULL;
CREATE INDEX events_request ON events (request_id) WHERE request_id IS NOT NULL;
CREATE INDEX events_site ON events (site_id, id);
CREATE INDEX logs_job ON logs (job_id) WHERE job_id IS NOT NULL;
CREATE INDEX logs_request ON logs (request_id) WHERE request_id IS NOT NULL;
CREATE INDEX logs_site ON logs (site_id, id);
CREATE UNIQUE INDEX version_unique ON schema_migrations (version);
INSERT INTO schema_migrations (version, dirty) VALUES (1, false);
