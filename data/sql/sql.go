package sql

// go generate, for each DB's folder:
// 1. gensql.go writes z_db_gen.go (open, migrate, back up), schema_gen.sql from the up migrations, the sqlc code of
//    the queries, and with -limits z_limits.go
// 2. getters.go writes z_getters.go, the Get and Set methods of the models that hand-written code names
// 3. goverter writes z_converter.go from converter.go
// Then check.go runs every query, checks every table is STRICT and its JSON columns CHECK json_valid, migrates each
// DB down, lints the migrations and runs them with rows at their limits.

//go:generate go run ./gen/gensql.go  -folder controldb -limits
//go:generate go run ./gen/gensql.go  -folder sitedb -limits
//go:generate go run ./gen/gensql.go  -folder jobsdb
//go:generate go run ./gen/gensql.go  -folder logsdb
//go:generate go run ./gen/gensql.go  -folder livedb
//go:generate go run ./gen/gensql.go  -folder alarmsdb -limits
//go:generate go run ./gen/gensql.go  -folder workflowdb -limits

//go:generate go run ./gen/getters.go -folder controldb
//go:generate go run ./gen/getters.go -folder sitedb
//go:generate go run ./gen/getters.go -folder jobsdb
//go:generate go run ./gen/getters.go -folder logsdb
//go:generate go run ./gen/getters.go -folder livedb
//go:generate go run ./gen/getters.go -folder alarmsdb
//go:generate go run ./gen/getters.go -folder workflowdb

//go:generate go tool goverter gen ./controldb
//go:generate go tool goverter gen ./sitedb
//go:generate go tool goverter gen ./jobsdb

//go:generate go run ./gen/check.go
