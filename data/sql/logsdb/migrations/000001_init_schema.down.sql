-- Undoes 000001_init_schema.up.sql: every table, the last made first, so a table is dropped before
-- those it refers to. A table's indexes are dropped with it. `go generate` checks that nothing is left.
DROP TABLE IF EXISTS errors;
DROP TABLE IF EXISTS events;
DROP TABLE IF EXISTS logs;
