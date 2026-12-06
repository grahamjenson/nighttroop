-- Live state the server keeps only while it runs. This DB is always in memory and never backed up, so it starts
-- empty each time the server does.

-- A connection a site's identity holds open, kept while it is open, so a site can hold only so many. An event stream
-- is one of a collection's.
CREATE TABLE connections (
    id INTEGER PRIMARY KEY,
    site_id TEXT NOT NULL CHECK(length(site_id) <= 32),
    identity_id INTEGER NOT NULL,
    kind TEXT NOT NULL CHECK(length(kind) BETWEEN 1 AND 32), -- what the code opens: event_stream, the only kind so far
    collection TEXT NOT NULL CHECK(length(collection) <= 64),
    opened_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
) STRICT;

CREATE INDEX connections_site ON connections (site_id, kind);

-- A check of the server's resources, every 30 seconds, kept a few days for the control site's graphs, the time in
-- milliseconds. CPU is the mean percent of every core since the last check and the longest it was pegged at 100%;
-- memory and disk are percents used, of their totals in bytes, null where they cannot be read; goroutines is how many
-- the server was running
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
