# Migrations

```mermaid
flowchart TD
    start["I must change a schema"] --> frozen{"Is data/sql/MIGRATIONS_FROZEN on main?"}
    frozen -- No --> edit["Edit 000001_init_schema.up.sql"]
    frozen -- Yes --> what{"What changes?"}
    what -- "A new table or column" --> add["Add migration 00000N"]
    what -- "A column or CHECK" --> rebuild["Add migration 00000N: make the table again"]
    what -- "Rows" --> rows["Add migration 00000N: safe to run twice"]
    edit --> first["Run go generate ./..."]
    first --> pr
    add --> gen["Run go generate ./..."]
    rebuild --> gen
    rows --> gen
    gen --> site{"Is it a site table?"}
    site -- Yes --> measure["Measure it on a large site DB"]
    site -- No --> pr["Open the pull request"]
    measure --> pr
```

After the migrations are frozen, the `No` branch no longer applies.

- Each DB's schema comes from the numbered SQL files in `data/sql/<db>/migrations`.
- [golang-migrate](https://github.com/golang-migrate/migrate) runs them in order each time the server opens the DB.
- A DB keeps its version in `schema_migrations`, and runs only the files after it.

## Until the first production deploy: `000001` can change

- Each DB's whole schema is its `000001_init_schema.up.sql`. Edit it to change the schema.
- Staging, the only server with data, deletes its DBs (`cmd/try_migrate_or_delete`) and starts from the new `000001`
  when a DB:
  - cannot be migrated and prepared, or
  - has a schema (each table, index, trigger and view's SQL in `sqlite_master`) unlike the one the migrations make on
    a new DB. Thus even a changed `CHECK` or `CREATE TABLE` comment resets staging.

## From the first production deploy: never change a migration that is on main

- A DB at version 1 never runs `000001` again. Older DBs keep the old schema: an older control DB cannot start ("no
  such column"), and an older site DB fails some queries or keeps old rules (example: a `CHECK`).
- The first production deploy adds `data/sql/MIGRATIONS_FROZEN`. Once it is on a pull request's base branch, CI fails
  a pull request that changes, deletes or renames a base branch migration (`cmd/check_migrations.sh`, also runs
  locally).
- `MIGRATIONS_FROZEN` is a marker. The checks read only that it is there, not its text.
- The pull request that adds `MIGRATIONS_FROZEN` also adds the snapshots of the first release (see
  [The DBs of the last release must migrate](#the-dbs-of-the-last-release-must-migrate)).

### To change a schema

1. Add `data/sql/<db>/migrations/00000N_<what>.up.sql`, numbered after the last on the base branch.
   - A DB runs only migrations after its version. A lower number (example: another pull request's merged first)
     never runs on DBs past it. CI fails it (`cmd/check_migrations.sh`, frozen or not): renumber it.
   - Once the migrations are frozen, CI also fails a second migration of a number the base branch has.
   - CI runs only on a push. If another migration merged meanwhile, bring the base branch in, or run the check again,
     before you merge.
2. Add `00000N_<what>.down.sql`, empty if the change cannot be undone. `go generate` migrates down as a check.
3. Run `go generate ./...` (see [What `go generate` checks](#what-go-generate-checks)).
4. Prefer additive changes: a new table, or a new column that can be NULL or has a default. They are the easiest to
   fix forward from, as a build cannot open a DB a newer build migrated (see
   [When a migration fails on a deploy](#when-a-migration-fails-on-a-deploy)).

### What `go generate` checks

- It applies every migration in order to make `schema_gen.sql` for sqlc.
- It tests them on a DB on disk with foreign keys on (`data/sql/gen/migration_check.go`):
  1. At each version, it adds rows with every column at the largest and smallest values its CHECKs allow. Examples:
     the longest text, both ends of a range, the first and last of a list.
  2. It then migrates down a version and up again.
  3. At the end, it migrates down to nothing.

`go generate` fails:

- A migration that narrows a CHECK.
- A down migration that cannot take the rows of its version.
- A step that loses rows of a table, or copies reordered columns with `SELECT *`.
- Rows that break a CHECK it cannot read. The error names the table: teach `migration_check.go` the new form.

Notes:

- To change the rows of a table on purpose, add the line `-- changes rows of <table>`.
- A CHECK it cannot read is not tested at its limit.
- Swapped text columns fail: the rows of each text column use their own letter.
- Swapped number columns do not fail. If a migration swaps columns, name the columns it copies.

### The DBs of the last release must migrate

- `data/sql/release/<db>.sql` is the snapshot of a DB kept on disk (control, site, jobs, logs): its schema as of the
  last production release, and the number of its last migration.
- `go test ./data/sql/release` runs in CI. For each snapshot, it:
  1. Makes a DB from the snapshot.
  2. Adds rows with every column at its limits, as `go generate` does.
  3. Runs the migrations.
  4. Compares the schema with the schema of a new DB, as `cmd/try_migrate_or_delete` does.
- Thus the test fails for a migration that cannot take the rows of the release, or that loses or changes a row without
  the line `-- changes rows of <table>`.
- The test also makes a new DB with the migrations up to the snapshot's number, and compares it with the snapshot.
  Thus an edit to a migration that a release ran fails here too.
- If there is no snapshot and no `MIGRATIONS_FROZEN`, the tests are skipped and say so. If there is
  `MIGRATIONS_FROZEN`, a missing snapshot fails.

To write the snapshots:

1. Check out the commit of the production release.
2. From the repository root, run `go run ./cmd/release_snapshot`.
3. Commit the files in `data/sql/release`.

- Write them for the first release, in the pull request that adds `MIGRATIONS_FROZEN`. If a migration changes before
  that pull request merges, write them again.
- Write them again after a later release to make the test shorter. A snapshot of an older release stays correct: the
  test runs each migration since.

### Measure a migration on a large site DB

A migration runs on each site DB at the start, before the server is healthy. Before you release a migration of a
site table, measure it:

```sh
go test ./data/sql/release -run '^$' -bench MigrateLargeSite -benchtime 1x -timeout 30m
```

- `BenchmarkMigrateLargeSite` makes a site DB on disk (314 MB) with a year of rows, not thinned or deleted: 105120
  glucose readings and 210240 device statuses, each with a loop status of 1 KB. It takes about 2 minutes.
- `since the last release` is the time of the migrations after the snapshot's. The benchmark first migrates the DB
  down to the snapshot's number, so each of those migrations needs a down migration that undoes it.
- `rebuild device_reports` and `rebuild glucose_readings` are the time to make one table again
  ([Changing a table](#changing-a-table)): about 5 to 7 seconds and about 1.5 seconds on a 4-core test machine.
- Multiply the time by the number of sites, and divide by the number of cores: the server opens the sites on all
  cores.
- Compare the result with `wait_timeout` in `fly.toml`: 10 minutes
  ([docs/deploy.md](deploy.md#step-6-wait-for-a-healthy-server)).
- Most sites are smaller: rows older than `RETENTION_HOT_DAYS` are deleted ([docs/retention.md](retention.md)).

## What a migration runs in

- Each file runs in one transaction, on a connection with foreign keys on.
- `BEGIN`, `COMMIT` and `VACUUM` fail.
- `go generate` fails a PRAGMA other than `PRAGMA defer_foreign_keys`:
  - In a transaction, some do nothing and give no error (example: `PRAGMA foreign_keys = OFF`).
  - The others (example: `ignore_check_constraints`) stay on the connection, which the server then uses.

### Dirty DBs

A failed statement rolls the whole file back. But golang-migrate marks the version dirty first, and refuses a dirty
DB. Thus, each time the server opens a DB that is dirty at N (`data/sql/migrateup`), it:

1. Forces the DB back to N-1 (or to no version, if N is the first).
2. Logs a warning that names the DB and both versions.
3. Migrates the DB again. If that fails, the open stops with an error that names the DB, the migration and the cause.

A DB dirty at a version its build has no migration for is not forced back: the server does not know which migration
was applied.

**Caution:** Make a migration that changes rows (example: an `UPDATE`) safe to run twice (example: a `WHERE` that
matches only unchanged rows). golang-migrate clears the dirty mark after the commit. If the server stops between the
two, N is applied but dirty, and the next open runs N again. A migration of only `CREATE`s then fails and stops the
open: correct that DB by hand.

## Changing a table

SQLite cannot change a column or a `CHECK` in place, so make the table again, in one migration:

```sql
-- Foreign keys are checked at commit, when every row referenced is back
PRAGMA defer_foreign_keys = ON;
CREATE TEMP TABLE temp_basals_copy AS SELECT * FROM temp_basals;
DROP TABLE temp_basals;
CREATE TABLE temp_basals (...);              -- its new definition, under its own name
INSERT INTO temp_basals SELECT * FROM temp_basals_copy;
DROP TABLE temp_basals_copy;
CREATE INDEX temp_basals_occurred_at_idx ON temp_basals(occurred_at);  -- dropping the table dropped its indexes
```

- Do not rename a new table over the old one. That fails: the transaction cannot turn foreign keys off, and tables
  such as `event_groups` reference the event tables `ON DELETE RESTRICT`.
- The table keeps its name, so views on it (example: `temp_basals_vw`) and rows that reference it still work.
- Columns copied with `SELECT *` must keep their order. If not, name them.
- `go generate` fails a rebuild that loses rows or puts them in the wrong columns.

## When a migration fails on a deploy

```mermaid
flowchart TD
    fail["A migration fails on a deploy"] --> start{"Does the server start?"}
    start -- No --> db["The error names the DB"]
    db --> either["Roll back by hand, or fix forward"]
    start -- "Yes: /ready shows degraded" --> sites["The error names the sites: they give 503"]
    sites --> forward["Fix forward. Do not roll back."]
```

| What cannot be opened | Result |
| --- | --- |
| The control, jobs, logs or live DB | The server does not start. It writes nothing that a rollback loses. The files are kept. |
| A site's DB (or it is missing) | The site gives 503. The server restores it from its backup, and serves the other sites. |
| A site's DB and its backup | The site keeps its DB, so a fixed release opens it. |
| Every site's DB | The server is healthy and `/ready` shows `degraded`, so the Deploy production workflow fails. |

- **Fly does not roll back.** The machine stays on the new release
  ([docs/deploy.md, step 6](deploy.md#step-6-wait-for-a-healthy-server)).
- **Roll back only before the new release has served**, and by hand
  ([Roll back](deploy/prod_flyio/README.md#roll-back)). The server serves only after it opens and migrates the
  control, jobs, logs and live DBs. Thus a release that never started takes no data.
- **After it has served, fix forward** with a fixed or new migration, or a code fix. The older build cannot open the
  DBs. To go back, you need a volume snapshot from before the release, or S3's backups, and you lose everything
  written since.
- **A fix forward** opens the kept DBs. A DB left dirty is forced back a version and migrated again, with nothing to do
  by hand.
- **Staging** deletes every DB in the cases in
  [Until the first production deploy](#until-the-first-production-deploy-000001-can-change), so it starts empty, not
  with only some DBs or old rules.
