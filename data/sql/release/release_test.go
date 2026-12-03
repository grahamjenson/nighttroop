package release_test

import (
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/sqlite"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/gen"
	"nighttroop.t1d.nz/data/sql/migrateup"
	"nighttroop.t1d.nz/data/sql/release"
	"nighttroop.t1d.nz/data/sql/sitedb"
)

// snapshotOf is d's release snapshot in folder. Until the migrations are frozen there may be none, and the test is
// skipped, saying so. Once they are (data/sql/MIGRATIONS_FROZEN), a release has DBs, so a missing snapshot fails.
func snapshotOf(t *testing.T, folder string, d release.DB) string {
	t.Helper()
	snapshot, err := os.ReadFile(filepath.Join(folder, d.Name+".sql"))
	if errors.Is(err, fs.ErrNotExist) {
		if _, frozen := os.Stat("../MIGRATIONS_FROZEN"); frozen != nil {
			t.Skipf("There is no release yet: no data/sql/release/%s.sql, and the migrations are not frozen. "+
				"The first production release adds both; see docs/migrations.md.", d.Name)
		}
		require.FailNowf(t, "no release snapshot", "The migrations are frozen (data/sql/MIGRATIONS_FROZEN), but "+
			"data/sql/release/%s.sql is not there. Run `go run ./cmd/release_snapshot` at the release's commit.", d.Name)
	}
	require.NoError(t, err)
	return string(snapshot)
}

// newDB is a new DB of d's kind, not migrated
func newDB(t *testing.T, d release.DB) *sql.DB {
	t.Helper()
	db, err := d.Open()
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}

// migrateTo migrates db with d's migrations to a version, not to the last
func migrateTo(d release.DB, db *sql.DB, version uint) error {
	src, err := iofs.New(d.Migrations, "migrations")
	if err != nil {
		return err
	}
	driver, err := sqlite.WithInstance(db, &sqlite.Config{})
	if err != nil {
		return err
	}
	m, err := migrate.NewWithInstance("iofs", src, "sqlite", driver)
	if err != nil {
		return err
	}
	if err := m.Migrate(version); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return err
	}
	return nil
}

// migrates is nil when a DB of the release, with rows at their limits in each table, migrates to the schema d's
// migrations make on a new DB, compared as cmd/try_migrate_or_delete and the server compare a DB's
func migrates(t *testing.T, d release.DB, snapshot string) error {
	t.Helper()
	db := newDB(t, d)
	if err := gen.MigrateRelease(db, snapshot, d.Migrations, d.MigrateUp); err != nil {
		return err
	}
	schema, err := d.Schema(t.Context(), db)
	require.NoError(t, err)
	made := newDB(t, d)
	require.NoError(t, d.MigrateUp(made))
	newSchema, err := d.Schema(t.Context(), made)
	require.NoError(t, err)
	return migrateup.CheckSchema(d.Name+" of the last release, migrated,", schema, newSchema)
}

// isOfItsMigrations is nil when the snapshot is the schema d's migrations make up to the snapshot's version, so the
// snapshot is of the migrations a release ran, and none of them was edited after
func isOfItsMigrations(t *testing.T, d release.DB, snapshot string) error {
	t.Helper()
	released := newDB(t, d)
	version, err := gen.MakeRelease(released, snapshot)
	if err != nil {
		return err
	}
	made := newDB(t, d)
	if err := migrateTo(d, made, version); err != nil {
		return err
	}
	// Both read the same way, as the snapshot was
	schema, err := gen.ReleaseSnapshot(released)
	require.NoError(t, err)
	madeSchema, err := gen.ReleaseSnapshot(made)
	require.NoError(t, err)
	return migrateup.CheckSchema(d.Name+" release snapshot", schema, madeSchema)
}

// A DB of the last release, with rows in each table, migrates to the schema a new DB has
func TestLastReleaseMigratesToTheCurrentSchema(t *testing.T) {
	for _, d := range release.DBs {
		t.Run(d.Name, func(t *testing.T) {
			require.NoError(t, migrates(t, d, snapshotOf(t, ".", d)))
		})
	}
}

// The snapshot is the schema of the migrations up to its version. It is not when a migration was edited after the
// snapshot was written, as when a schema change merges after the snapshots of the first release were made: run
// `go run ./cmd/release_snapshot` again then, before the release. After the release, the migration must not change.
func TestReleaseSnapshotIsOfItsMigrations(t *testing.T) {
	for _, d := range release.DBs {
		t.Run(d.Name, func(t *testing.T) {
			require.NoError(t, isOfItsMigrations(t, d, snapshotOf(t, ".", d)),
				"If no release has this schema yet, run `go run ./cmd/release_snapshot`. If one has, put the migration back and add a new one.")
		})
	}
}

// The snapshots written now are of the migrations as they are, and their DBs migrate, with nothing to run
func TestWriteSnapshotsOfTheCurrentMigrations(t *testing.T) {
	folder := t.TempDir()
	require.NoError(t, release.Write(folder))
	for _, d := range release.DBs {
		snapshot := snapshotOf(t, folder, d)
		require.NoError(t, isOfItsMigrations(t, d, snapshot), d.Name)
		require.NoError(t, migrates(t, d, snapshot), d.Name)
	}
}

const (
	firstUp = `CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT NOT NULL CHECK(length(name) <= 10)) STRICT;
CREATE INDEX t_name ON t (name);
CREATE VIEW t_vw AS SELECT * FROM t;`
	// t made again with another limit on name, keeping its rows, as docs/migrations.md says to
	rebuild = `CREATE TEMP TABLE t_copy AS SELECT * FROM t;
DROP TABLE t;
CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT NOT NULL CHECK(length(name) <= %LIMIT%)) STRICT;
INSERT INTO t SELECT * FROM t_copy;
DROP TABLE t_copy;
CREATE INDEX t_name ON t (name);`
)

// kind is a kind of DB with the up migrations given, by number from 1
func kind(ups ...string) release.DB {
	fsys := fstest.MapFS{}
	for i, up := range ups {
		fsys["migrations/00000"+string(rune('1'+i))+"_m.up.sql"] = &fstest.MapFile{Data: []byte(up)}
	}
	return release.DB{Name: "testdb", Migrations: fsys, Open: sitedb.OpenInMemorySqliteDB, Schema: sitedb.Schema,
		MigrateUp: func(db *sql.DB) error { return migrateup.Up("testdb", db, fsys) }}
}

func TestMigratingARelease(t *testing.T) {
	// The release ran only the first migration
	first := kind(firstUp)
	released := newDB(t, first)
	require.NoError(t, first.MigrateUp(released))
	snapshot, err := gen.ReleaseSnapshot(released)
	require.NoError(t, err)
	require.Contains(t, snapshot, "VALUES (1, false)", "the snapshot has the release's migration")

	replace := func(limit string) string { return strings.ReplaceAll(rebuild, "%LIMIT%", limit) }
	for _, tt := range []struct {
		name     string
		ups      []string
		migrates string // the error migrating the release's DB, or none
		isOf     string // the error of the snapshot not being of its migrations, or none
	}{
		{name: "no later migration", ups: []string{firstUp}},
		{name: "a later migration adds a column", ups: []string{firstUp, `ALTER TABLE t ADD COLUMN nick TEXT;`}},
		{name: "a later migration makes a table again with a wider limit", ups: []string{firstUp, replace("20")}},
		{name: "a later migration cannot take a row the release allowed", ups: []string{firstUp, replace("5")},
			migrates: "CHECK constraint failed"},
		{name: "a later migration loses rows", ups: []string{firstUp, `DELETE FROM t;`},
			migrates: "a row of t was lost or changed"},
		{name: "a later migration says it changes rows", ups: []string{firstUp, "-- changes rows of t\nDELETE FROM t;"}},
		{name: "the release's migration was edited", ups: []string{strings.ReplaceAll(firstUp, "<= 10", "<= 20")},
			migrates: "schema is not the one its migrations make", isOf: "schema is not the one its migrations make"},
		{name: "the release's migration was edited, and one added", ups: []string{strings.ReplaceAll(firstUp, "<= 10", "<= 20"), `ALTER TABLE t ADD COLUMN nick TEXT;`},
			migrates: "schema is not the one its migrations make", isOf: "schema is not the one its migrations make"},
		{name: "the release's migration is not there", ups: nil, migrates: "file does not exist", isOf: "file does not exist"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := kind(tt.ups...)
			for _, check := range []struct {
				want string
				err  error
			}{{tt.migrates, migrates(t, d, snapshot)}, {tt.isOf, isOfItsMigrations(t, d, snapshot)}} {
				if check.want == "" {
					require.NoError(t, check.err)
				} else {
					require.ErrorContains(t, check.err, check.want)
				}
			}
		})
	}
}
