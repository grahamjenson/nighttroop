CREATE INDEX connections_site ON connections (site_id, kind);

CREATE TABLE alarms (
    site_id TEXT NOT NULL CHECK(length(site_id) <= 32),
    identity_id INTEGER NOT NULL,
    -- The alarm's type, as the code names it (alarms.Types): not a list here, as in the site DB's alarm_events. The
    -- checker and a Nightscout ack write only those types, and the site API snoozes only an alarm that is active
    type TEXT NOT NULL CHECK(length(type) BETWEEN 1 AND 32),
    -- active_since is when it became active, or 0 while it is not
    active_since INTEGER NOT NULL,
    notified_at INTEGER NOT NULL,
    snoozed_until INTEGER NOT NULL,
    -- alerting is whether it is active and neither snoozed nor quieted by a louder alarm, so should be heard
    alerting INTEGER NOT NULL CHECK(alerting IN (0, 1)),
    PRIMARY KEY (site_id, identity_id, type)
) STRICT;

CREATE TABLE connections (
    id INTEGER PRIMARY KEY,
    site_id TEXT NOT NULL CHECK(length(site_id) <= 32),
    identity_id INTEGER NOT NULL,
    kind TEXT NOT NULL CHECK(length(kind) BETWEEN 1 AND 32), -- what the code opens: event_stream, the only kind so far
    collection TEXT NOT NULL CHECK(length(collection) <= 64),
    opened_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
) STRICT;

CREATE TABLE resource_readings (
    at INTEGER PRIMARY KEY,
    cpu_percent REAL NOT NULL,
    cpu_pegged_seconds INTEGER NOT NULL,
    memory_percent REAL,
    memory_total_bytes INTEGER,
    disk_percent REAL,
    disk_total_bytes INTEGER,
    goroutines INTEGER NOT NULL
) STRICT;

