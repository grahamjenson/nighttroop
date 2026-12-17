package db

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/data/types"
)

// The sizes the control DB records: each site's DB, each site's tables, and the tables of the server's own DBs.

// RecordSiteSizes measures each site's DB on disk and keeps the sizes that changed, in one transaction, so the sizes
// shown count what syncs write as well as what the site's own requests do. A DB in memory has no size to keep.
func (db *ControlDB) RecordSiteSizes(ctx context.Context, sites []*SiteDB) error {
	tx, err := db.SQLiteDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("cannot record site sizes: %w", err)
	}
	defer tx.Rollback()
	q := db.Queries.WithTx(tx)
	for _, site := range sites {
		if sizeKB := site.EstimatedSizeKB(); sizeKB != nil {
			if err := q.UpdateSiteDBSize(ctx, controldb.UpdateSiteDBSizeParams{EstimatedDbSizeKb: sizeKB, ID: site.Subdomain}); err != nil {
				return fmt.Errorf("cannot record site %s size: %w", site.Subdomain, err)
			}
		}
	}
	return tx.Commit()
}

// RecordSiteSize measures one site's DB on disk now and keeps its size, as RecordSiteSizes does every site's, so a page
// showing it shows now's size rather than the last resource check's. A site whose DB is not open here, or is in
// memory, keeps the size it has.
func (db *ControlDB) RecordSiteSize(ctx context.Context, subdomain string) error {
	site := db.sites.get(subdomain)
	if site == nil {
		return nil
	}
	return db.RecordSiteSizes(ctx, []*SiteDB{site})
}

// RecordSiteTableSizes measures each table of each site's DB from SQLite's dbstat and keeps them in its site, for its
// pages to show without reading the whole DB. A site is measured again only when its DB's size changed since, as dbstat
// reads every page of the DB; one in memory, whose size is not known, is measured each time.
func (db *ControlDB) RecordSiteTableSizes(ctx context.Context, sites []*SiteDB) error {
	var errs []error
	for _, site := range sites {
		sizeKB := site.EstimatedSizeKB()
		if sizeKB != nil && site.tablesMeasuredKB.Load() == *sizeKB {
			continue
		}
		if err := db.recordSiteTableSizes(ctx, site); err != nil {
			errs = append(errs, err)
			continue
		}
		if sizeKB != nil {
			site.tablesMeasuredKB.Store(*sizeKB)
		}
	}
	return errors.Join(errs...)
}

func (db *ControlDB) recordSiteTableSizes(ctx context.Context, site *SiteDB) error {
	sizes, err := site.TableSizes(ctx)
	if err != nil {
		return fmt.Errorf("cannot measure site %s tables: %w", site.Subdomain, err)
	}
	byName := map[string]types.TableSize{}
	for _, size := range sizes {
		byName[size.Name] = types.TableSize{Bytes: size.Bytes, Records: size.Records}
	}
	tables, err := types.NewTableSizes(byName)
	if err != nil {
		return err
	}
	return db.Queries.UpdateSiteTableSizes(ctx, controldb.UpdateSiteTableSizesParams{TableSizesJson: tables, ID: site.Subdomain})
}

// DBTable is a table of one of the server's own DBs: the bytes it and its indexes take, and its records
type DBTable struct {
	Name    string
	Bytes   int64
	Records int64
}

// ServerDB is one of the server's own DBs: its name, its size on disk in KB now, or nil for one in memory, and its
// tables, largest first, as last measured, or none before they have been
type ServerDB struct {
	Name   string
	SizeKB *int64
	Tables []DBTable
}

// measuredTables are a DB's tables, largest first, and its size on disk when they were measured
type measuredTables struct {
	sizeKB *int64
	tables []DBTable
}

// serverDB is one of the server's own DBs by name, with its file and how to measure its tables
type serverDB struct {
	name     string
	path     string
	inMemory bool
	measure  func(context.Context) ([]DBTable, error)
}

// serverDBs are the server's own DBs, the control DB first, then its logs and events, its alarm machines, its
// workflows, its jobs, and what it keeps only while it runs
func (db *ControlDB) serverDBs() []serverDB {
	return []serverDB{
		{"control", db.Path, db.InMemory, func(ctx context.Context) ([]DBTable, error) { return dbTables(db.TableSizes(ctx)) }},
		{"logs", db.Logs.Path, db.Logs.InMemory, func(ctx context.Context) ([]DBTable, error) { return dbTables(db.Logs.TableSizes(ctx)) }},
		{"alarms", db.Alarms.Path, db.Alarms.InMemory, func(ctx context.Context) ([]DBTable, error) { return dbTables(db.Alarms.TableSizes(ctx)) }},
		{"workflows", db.Workflows.Path, db.Workflows.InMemory, func(ctx context.Context) ([]DBTable, error) { return dbTables(db.Workflows.TableSizes(ctx)) }},
		{"jobs", db.Jobs.Path, db.Jobs.InMemory, func(ctx context.Context) ([]DBTable, error) { return dbTables(db.Jobs.TableSizes(ctx)) }},
		{"live", db.Live.Path, db.Live.InMemory, func(ctx context.Context) ([]DBTable, error) { return dbTables(db.Live.TableSizes(ctx)) }},
	}
}

// dbTables are a DB's measured tables as DBTables, as each DB's package has its own TableSize with the same fields
func dbTables[T ~struct {
	Name    string
	Bytes   int64
	Records int64
}](sizes []T, err error) ([]DBTable, error) {
	tables := make([]DBTable, len(sizes))
	for i, size := range sizes {
		tables[i] = DBTable(size)
	}
	return tables, err
}

// RecordServerTableSizes measures each table of each of the server's own DBs from SQLite's dbstat, as
// RecordSiteTableSizes does a site's, and only when the DB's size changed since, or each time for one in memory, as
// dbstat reads every page of the DB
func (db *ControlDB) RecordServerTableSizes(ctx context.Context) error {
	var errs []error
	for _, server := range db.serverDBs() {
		sizeKB := diskSizeKB(server.path, server.inMemory)
		if last, ok := db.measured.Load(server.name); ok && sizeKB != nil && last.(*measuredTables).sizeKB != nil && *last.(*measuredTables).sizeKB == *sizeKB {
			continue
		}
		tables, err := server.measure(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("cannot measure the %s DB's tables: %w", server.name, err))
			continue
		}
		db.measured.Store(server.name, &measuredTables{sizeKB: sizeKB, tables: tables})
	}
	return errors.Join(errs...)
}

// ServerDBs are the server's own DBs, each with its size now and its tables as last measured
func (db *ControlDB) ServerDBs() []ServerDB {
	dbs := []ServerDB{}
	for _, server := range db.serverDBs() {
		size := ServerDB{Name: server.name, SizeKB: diskSizeKB(server.path, server.inMemory)}
		if last, ok := db.measured.Load(server.name); ok {
			size.Tables = last.(*measuredTables).tables
		}
		dbs = append(dbs, size)
	}
	return dbs
}

// SiteTableSizes are the bytes each table of the site's DB takes, its indexes with it, and its records, largest first,
// as last measured, or none before the site's tables have been
func (db *ControlDB) SiteTableSizes(ctx context.Context, subdomain string) ([]sitedb.TableSize, error) {
	site, err := db.Queries.GetSiteInAnyState(ctx, controldb.GetSiteInAnyStateParams{ID: subdomain})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	tables, err := site.TableSizesJson.Tables()
	if err != nil {
		return nil, err
	}
	sizes := []sitedb.TableSize{}
	for name, size := range tables {
		sizes = append(sizes, sitedb.TableSize{Name: name, Bytes: size.Bytes, Records: size.Records})
	}
	slices.SortFunc(sizes, func(a, b sitedb.TableSize) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), strings.Compare(a.Name, b.Name))
	})
	return sizes, nil
}
