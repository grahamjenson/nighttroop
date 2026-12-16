# Nighttroop SQL

The data layer is generated code: SQLc, goverter and the scripts in `gen`. `go generate ./...` makes it
(`sql.go`).

- Each query is a prepared statement, written in SQL. There is no ORM.
- Add a query to the `queries` folder of its database. Then call the generated method.

| Folder | Database |
| ------ | -------- |
| `controldb` | Control |
| `sitedb` | One site. Each site has its own. |
| `jobsdb` | Jobs |
| `logsdb` | Logs |
| `livedb` | Live |
| `alarmsdb` | Alarms |
| `workflowdb` | Workflows |

## Keep a query prepared

The server prepares each query one time and then uses it again. If SQLite reads a bound value when it plans a
query, SQLite prepares the query again on each run. Such a query takes 3 to 6 times as long
(`BenchmarkReadsByKey` and `BenchmarkReadsBySite` in `data/db`).

SQLite reads these bound values when it plans:

- A bare `LIMIT` or `OFFSET` value. `go generate` fails for it.
- A bare value that a column equals (example: `group_type = ?`). The exception is a lookup on one table by its
  primary key or a unique index.

To prevent this, put the value in a `CAST` (example: `group_type = CAST(sqlc.arg('GroupType') AS TEXT)`). SQLite
does not read a `CAST` when it plans, and it uses the same index.
