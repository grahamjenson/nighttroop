-- The schema of this DB as of the last production release; see docs/migrations.md.
-- Written by `go run ./cmd/release_snapshot`. Do not edit.
CREATE TABLE alarm_transitions (
    id TEXT PRIMARY KEY CHECK(length(id) <= 36),
    site_id TEXT NOT NULL CHECK(length(site_id) <= 32 AND site_id <> ''),
    identity_id INTEGER NOT NULL CHECK(identity_id >= 0),
    alarm_type TEXT NOT NULL CHECK(length(alarm_type) <= 32 AND alarm_type <> ''),
    state TEXT NOT NULL CHECK(length(state) <= 32 AND state <> ''),
    reason TEXT NOT NULL CHECK(length(reason) <= 32 AND reason <> ''),
    details_json TEXT CHECK(length(details_json) <= 2048 AND json_valid(details_json)),
    push_notification_json TEXT CHECK(length(push_notification_json) <= 2048 AND json_valid(push_notification_json)),
    push_notification_at INTEGER CHECK(push_notification_at BETWEEN 0 AND 253402300799999),
    occurred_at INTEGER NOT NULL CHECK(occurred_at BETWEEN 0 AND 253402300799999),
    ended_at INTEGER CHECK(ended_at BETWEEN 0 AND 253402300799999)
) STRICT;
CREATE TABLE alarms (
    site_id TEXT NOT NULL CHECK(length(site_id) <= 32 AND site_id <> ''),
    identity_id INTEGER NOT NULL CHECK(identity_id >= 0),
    alarm_type TEXT NOT NULL CHECK(length(alarm_type) <= 32 AND alarm_type <> ''),
    state TEXT NOT NULL CHECK(length(state) <= 32 AND state <> ''),
    -- The open row of alarm_transitions, which is this state
    transition_id TEXT NOT NULL CHECK(length(transition_id) <= 36),
    since INTEGER NOT NULL CHECK(since BETWEEN 0 AND 253402300799999),
    active_since INTEGER NOT NULL CHECK(active_since BETWEEN 0 AND 253402300799999),
    notified_at INTEGER NOT NULL CHECK(notified_at BETWEEN 0 AND 253402300799999),
    PRIMARY KEY (site_id, identity_id, alarm_type)
) STRICT;
CREATE TABLE schema_migrations (version uint64,dirty bool);
CREATE TABLE snooze_transitions (
    id TEXT PRIMARY KEY CHECK(length(id) <= 36),
    site_id TEXT NOT NULL CHECK(length(site_id) <= 32 AND site_id <> ''),
    identity_id INTEGER NOT NULL CHECK(identity_id >= 0),
    alarm_type TEXT NOT NULL CHECK(length(alarm_type) <= 32 AND alarm_type <> ''),
    state TEXT NOT NULL CHECK(length(state) <= 32 AND state <> ''),
    reason TEXT NOT NULL CHECK(length(reason) <= 32 AND reason <> ''),
    until INTEGER CHECK(until BETWEEN 0 AND 253402300799999),
    occurred_at INTEGER NOT NULL CHECK(occurred_at BETWEEN 0 AND 253402300799999),
    ended_at INTEGER CHECK(ended_at BETWEEN 0 AND 253402300799999)
) STRICT;
CREATE TABLE snoozes (
    site_id TEXT NOT NULL CHECK(length(site_id) <= 32 AND site_id <> ''),
    identity_id INTEGER NOT NULL CHECK(identity_id >= 0),
    alarm_type TEXT NOT NULL CHECK(length(alarm_type) <= 32 AND alarm_type <> ''),
    state TEXT NOT NULL CHECK(length(state) <= 32 AND state <> ''),
    -- The open row of snooze_transitions, which is this state
    transition_id TEXT NOT NULL CHECK(length(transition_id) <= 36),
    since INTEGER NOT NULL CHECK(since BETWEEN 0 AND 253402300799999),
    until INTEGER NOT NULL CHECK(until BETWEEN 0 AND 253402300799999),
    PRIMARY KEY (site_id, identity_id, alarm_type)
) STRICT;
CREATE INDEX alarm_transitions_occurred_at_idx ON alarm_transitions(occurred_at);
CREATE INDEX alarm_transitions_site_idx ON alarm_transitions(site_id, occurred_at, identity_id);
CREATE INDEX alarms_state_idx ON alarms(state, site_id);
CREATE INDEX snooze_transitions_occurred_at_idx ON snooze_transitions(occurred_at);
CREATE INDEX snooze_transitions_site_idx ON snooze_transitions(site_id, occurred_at, identity_id);
CREATE INDEX snoozes_state_idx ON snoozes(state, site_id);
CREATE UNIQUE INDEX version_unique ON schema_migrations (version);
INSERT INTO schema_migrations (version, dirty) VALUES (1, false);
