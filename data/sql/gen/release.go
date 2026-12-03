package gen

import (
	"database/sql"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"
)

// ReleaseSnapshot is the SQL that makes db's schema again on a new DB, at the migration db is at: each table, then each
// index, view and trigger, as sqlite_master has it, and the version in schema_migrations. Kept at a release, it is
// what that release's DBs are, for MigrateRelease to migrate with the migrations of a later one.
func ReleaseSnapshot(db *sql.DB) (string, error) {
	rows, err := db.Query(`SELECT sql FROM sqlite_master WHERE sql IS NOT NULL AND name NOT LIKE 'sqlite_%'
		ORDER BY CASE type WHEN 'table' THEN 0 WHEN 'index' THEN 1 WHEN 'view' THEN 2 ELSE 3 END, name`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	snapshot := ""
	for rows.Next() {
		var stmt string
		if err := rows.Scan(&stmt); err != nil {
			return "", err
		}
		snapshot += stmt + ";\n"
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	version, err := releaseVersion(db)
	return snapshot + fmt.Sprintf("INSERT INTO schema_migrations (version, dirty) VALUES (%d, false);\n", version), err
}

// releaseVersion is the migration db is at
func releaseVersion(db *sql.DB) (version uint, err error) {
	return version, db.QueryRow(`SELECT version FROM schema_migrations WHERE NOT dirty`).Scan(&version)
}

// MakeRelease makes db, a new DB, the DB of a release from its snapshot, and gives the migration it is at
func MakeRelease(db *sql.DB, snapshot string) (uint, error) {
	if _, err := db.Exec(snapshot); err != nil {
		return 0, fmt.Errorf("cannot make a DB from the release's snapshot: %w", err)
	}
	return releaseVersion(db)
}

// MigrateRelease makes db, a new DB, the DB of a release from its snapshot, adds rows with every column at its limits,
// see SeedLimits, and migrates it with migrateUp, which runs migrations. It fails if a migration after the release's
// cannot take a row the release allowed, or loses or changes one, unless it says "-- changes rows of <table>".
func MigrateRelease(db *sql.DB, snapshot string, migrations fs.FS, migrateUp func(*sql.DB) error) error {
	version, err := MakeRelease(db, snapshot)
	if err != nil {
		return err
	}
	if err := SeedLimits(db); err != nil {
		return err
	}
	before, err := tableRows(db)
	if err != nil {
		return err
	}
	if err := migrateUp(db); err != nil {
		return fmt.Errorf("cannot migrate the DB of the release, at migration %d, with rows at their limits: %w", version, err)
	}
	after, err := tableRows(db)
	if err != nil {
		return err
	}
	files, err := fs.Glob(migrations, "migrations/*.up.sql")
	if err != nil {
		return err
	}
	later := ""
	for _, file := range files {
		number, _, _ := strings.Cut(path.Base(file), "_")
		if n, err := strconv.ParseUint(number, 10, 64); err != nil || uint(n) <= version {
			continue
		}
		text, err := fs.ReadFile(migrations, file)
		if err != nil {
			return err
		}
		later += string(text) + "\n"
	}
	return keptRows(before, after, later)
}
