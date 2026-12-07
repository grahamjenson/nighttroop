-- Undoes 000001_init_schema.up.sql: every table, the last made first, so a table is dropped before
-- those it refers to. A table's indexes are dropped with it. `go generate` checks that nothing is left.
DROP TABLE IF EXISTS job_stats_daily;
DROP TABLE IF EXISTS jobs;
