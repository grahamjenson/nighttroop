// Package release keeps each DB's schema as of the last production release, in <db>.sql, and tests that a DB of that
// release migrates to the schema the migrations make on a new DB; see docs/migrations.md. The live DB is only ever in
// memory, so no release leaves one to migrate.
package release

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"

	"nighttroop.t1d.nz/data/sql/alarmsdb"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/gen"
	"nighttroop.t1d.nz/data/sql/jobsdb"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
)

// DB is a kind of DB kept on disk: its migrations, and how a new one is opened, migrated and its schema read
type DB struct {
	Name       string
	Migrations fs.FS
	Open       func() (*sql.DB, error)
	MigrateUp  func(*sql.DB) error
	Schema     func(context.Context, *sql.DB) (string, error)
}

// DBs are the kinds of DB kept on disk
var DBs = []DB{
	{"controldb", controldb.Migrations, controldb.OpenInMemorySqliteDB, controldb.MigrateUp, controldb.Schema},
	{"sitedb", sitedb.Migrations, sitedb.OpenInMemorySqliteDB, sitedb.MigrateUp, sitedb.Schema},
	{"jobsdb", jobsdb.Migrations, jobsdb.OpenInMemorySqliteDB, jobsdb.MigrateUp, jobsdb.Schema},
	{"logsdb", logsdb.Migrations, logsdb.OpenInMemorySqliteDB, logsdb.MigrateUp, logsdb.Schema},
	{"alarmsdb", alarmsdb.Migrations, alarmsdb.OpenInMemorySqliteDB, alarmsdb.MigrateUp, alarmsdb.Schema},
	{"workflowdb", workflowdb.Migrations, workflowdb.OpenInMemorySqliteDB, workflowdb.MigrateUp, workflowdb.Schema},
}

const header = "-- The schema of this DB as of the last production release; see docs/migrations.md.\n" +
	"-- Written by `go run ./cmd/release_snapshot`. Do not edit.\n"

// Write writes the snapshot of each DB, made new by its migrations, into folder as <db>.sql
func Write(folder string) error {
	for _, d := range DBs {
		db, err := d.Open()
		if err != nil {
			return err
		}
		defer db.Close()
		if err := d.MigrateUp(db); err != nil {
			return err
		}
		snapshot, err := gen.ReleaseSnapshot(db)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(folder, d.Name+".sql"), []byte(header+snapshot), 0o644); err != nil {
			return err
		}
	}
	return nil
}
