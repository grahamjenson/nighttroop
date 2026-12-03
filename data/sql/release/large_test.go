package release_test

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/gen"
	"nighttroop.t1d.nz/data/sql/migrateup"
	"nighttroop.t1d.nz/data/sql/release"
	"nighttroop.t1d.nz/data/sql/sitedb"
)

// largeDays is how many days of a looping site the large site DB has, at the rows a day docs/retention.md measured
const largeDays = 365

// BenchmarkMigrateLargeSite times migrations on a site DB on disk with a year of a looping site's rows that are not
// thinned or deleted: a CGM reading each 5 minutes, and a device status each 5 minutes from each of two phones, with a
// loop status of 1 KB. A migration runs at the start, before the server is healthy, so a slow one on every site is a
// slow or failed deploy; see docs/migrations.md.
//
//   - "since the last release" are the migrations after the release snapshot's (data/sql/release/sitedb.sql). The DB is
//     migrated down to the release's first, so each needs a down migration that undoes it. With no snapshot, or no
//     migration after it, nothing runs.
//   - "rebuild <table>" makes one of the two largest tables again, as "Changing a table" in docs/migrations.md does:
//     the most a migration of one table costs.
//
// It takes about 2 minutes, most of it to make the DB, so it is not in a test run:
//
//	go test ./data/sql/release -run '^$' -bench MigrateLargeSite -benchtime 1x -timeout 30m
func BenchmarkMigrateLargeSite(b *testing.B) {
	ctx := b.Context()
	path := filepath.Join(b.TempDir(), "large.sqlite")
	db, err := sitedb.OpenSqliteDB(path, 0)
	require.NoError(b, err)
	defer db.Close()
	require.NoError(b, sitedb.MigrateUp(db))

	const fiveMinutes = int64(5 * 60 * 1000)
	status := `{"reason":"` + strings.Repeat("r", 1000) + `"}`
	loop, iob, battery := "openaps", 1.5, 80.0
	phones := []*string{new("openaps://phone"), new("openaps://follower")}
	for day := range int64(largeDays) {
		// A transaction a day, as one of a year holds every row in memory
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(b, err)
		insert := sitedb.New(tx)
		for i := day * 288; i < (day+1)*288; i++ {
			_, err := insert.CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: fmt.Sprint("reading", i), Mgdl: 120,
				ReadingType: "sgv", OccurredAt: i * fiveMinutes, CreatedByDeviceName: phones[0], CreatedByIdentityName: "phone"})
			require.NoError(b, err)
			for p, phone := range phones {
				_, err := insert.CreateDeviceReport(ctx, sitedb.CreateDeviceReportParams{ID: fmt.Sprint("status", p, "-", i),
					DeviceBatteryPercent: &battery, LoopIob: &iob, LoopCob: &iob, LoopStatusJson: &status, LoopName: &loop,
					OccurredAt: i * fiveMinutes, CreatedByDeviceName: phone, CreatedByIdentityName: "phone"})
				require.NoError(b, err)
			}
		}
		require.NoError(b, tx.Commit())
	}
	size := int64(0)
	for _, file := range []string{path, path + "-wal"} {
		stat, err := os.Stat(file)
		require.NoError(b, err)
		size += stat.Size()
	}
	made := fmt.Sprintf("a site DB of %d days: %d readings, %d device statuses, %d MB", largeDays, largeDays*288, largeDays*576, size>>20)

	site := release.DBs[1]
	require.Equal(b, "sitedb", site.Name)
	latest, err := migrateup.Latest(sitedb.Migrations)
	require.NoError(b, err)
	schema, err := sitedb.Schema(ctx, db)
	require.NoError(b, err)

	// timed migrates db to a version with the migrations, not timed, then up to their last, timed
	timed := func(b *testing.B, d release.DB, from uint) {
		for b.Loop() {
			b.StopTimer()
			require.NoError(b, migrateTo(d, db, from))
			b.StartTimer()
			start := time.Now()
			require.NoError(b, d.MigrateUp(db))
			b.Logf("migrated %s in %v", made, time.Since(start).Round(time.Millisecond))
		}
	}

	b.Run("since the last release", func(b *testing.B) {
		snapshot, err := os.ReadFile("sitedb.sql")
		if errors.Is(err, fs.ErrNotExist) {
			b.Skip("There is no release yet (no data/sql/release/sitedb.sql), so no migration since it")
		}
		require.NoError(b, err)
		released, err := site.Open()
		require.NoError(b, err)
		defer released.Close()
		from, err := gen.MakeRelease(released, string(snapshot))
		require.NoError(b, err)
		b.Logf("the last release is at migration %d of %d", from, latest)
		timed(b, site, from)
	})

	for _, table := range []string{"device_reports", "glucose_readings"} {
		b.Run("rebuild "+table, func(b *testing.B) {
			// The site's migrations and one more, which makes the table again with its indexes, from the schema's own SQL.
			// Its down migration has nothing to undo.
			// A comment in the table can end a line with ";", so its statement is read to its end, not to the first ";"
			start, indexes := strings.Index(schema, "CREATE TABLE "+table+" ("), ""
			require.GreaterOrEqual(b, start, 0, "the schema has the table")
			end := start + strings.Index(schema[start:], "\n) STRICT;\n") + len("\n) STRICT;\n")
			for _, line := range strings.SplitAfter(schema, "\n") {
				if strings.HasPrefix(line, "CREATE ") && strings.Contains(line, " ON "+table+"(") {
					indexes += line
				}
			}
			require.NotEmpty(b, indexes, "the schema has the table's indexes")
			up := "PRAGMA defer_foreign_keys = ON;\nCREATE TEMP TABLE large_copy AS SELECT * FROM " + table + ";\nDROP TABLE " + table + ";\n" +
				schema[start:end] + "INSERT INTO " + table + " SELECT * FROM large_copy;\nDROP TABLE large_copy;\n" + indexes
			fsys := fstest.MapFS{}
			require.NoError(b, fs.WalkDir(sitedb.Migrations, "migrations", func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				data, err := fs.ReadFile(sitedb.Migrations, path)
				fsys[path] = &fstest.MapFile{Data: data}
				return err
			}))
			name := fmt.Sprintf("migrations/%06d_rebuild", latest+1)
			fsys[name+".up.sql"] = &fstest.MapFile{Data: []byte(up)}
			fsys[name+".down.sql"] = &fstest.MapFile{Data: []byte("SELECT 1;")}
			d := site
			d.Migrations = fsys
			d.MigrateUp = func(db *sql.DB) error { return migrateup.Up("sitedb", db, fsys) }
			timed(b, d, latest)
			// The DB is as the migrations make it again, for the next
			require.NoError(b, migrateTo(d, db, latest))
			rebuilt, err := sitedb.Schema(ctx, db)
			require.NoError(b, err)
			require.NoError(b, migrateup.CheckSchema("sitedb", rebuilt, schema))
		})
	}
}
