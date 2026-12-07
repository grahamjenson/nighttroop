CREATE INDEX connections_site ON connections (site_id, kind);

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

