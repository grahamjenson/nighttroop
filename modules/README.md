# Modules

Each folder here is a library with its own `go.mod`. It is a Go module of its own, not a package of the server.

| Module | Import | What it is |
| --- | --- | --- |
| [statemachine](statemachine/README.md) | `github.com/grahamjenson/nighttroop/modules/statemachine` | The states of a thing and the moves between them, written in YAML |
| [levels](levels/README.md) | `github.com/grahamjenson/nighttroop/modules/levels` | The levels that a number is in as it rises, written in YAML |
| [workflow](workflow/README.md) | `github.com/grahamjenson/nighttroop/modules/workflow` | Workflows written in YAML, with steps that can be replayed |
| [sugarql](sugarql/README.md) | `github.com/grahamjenson/nighttroop/modules/sugarql` | A query language for rules about values in time |
| [socketio](socketio/README.md) | `github.com/grahamjenson/nighttroop/modules/socketio` | A Socket.IO and Engine.IO server and client |
| [flow](flow/README.md) | `github.com/grahamjenson/nighttroop/modules/flow` | A script language for tests of an API, a socket and pages in a browser |

## Rules

- A module must not import the code of the server (`nighttroop.t1d.nz/...`). Go refuses it.
- A module can import a different module. Only `workflow` does: it imports `statemachine`.
- Do not write the names of the server's packages, tables or files in the code or the comments of a module. The
  README of a module can have one section that says how the server uses it.
- Each module has a `README.md` that says what it is and how to use it, with an example that a test runs
  (`example_test.go`, or `readme_test.go` in `flow`).
- `go test ./...` at the root of the repository does not test the modules. Run `go test ./...` in the folder of the
  module. CI does this for each folder here.

## How to use a module in a different project

The repository is public, so `go get` downloads a module by its import path:

```bash
go get github.com/grahamjenson/nighttroop/modules/statemachine@latest
```

```go
import "github.com/grahamjenson/nighttroop/modules/statemachine"
```

- No tag is necessary. Without one, `@latest` gives the newest commit of the default branch, as a version of the form
  `v0.0.0-<time>-<commit>`.
- `workflow` requires `statemachine` at such a version: a commit of `main`. So a different project can get `workflow`
  with no tag.

## Versions

- The server does not use versions. Its `go.mod` has a `replace` line for each module, so it always builds the code
  of the folder. The `go.mod` of `workflow` has one for `statemachine` in the same way.
- Go does not use a `replace` line of a module that a different project imports. That project gets `statemachine` at
  the commit that `modules/workflow/go.mod` requires.
- When `workflow` needs a change to `statemachine`, merge the change to `statemachine` first. Then, in
  `modules/workflow`, run `go get github.com/grahamjenson/nighttroop/modules/statemachine@main` and merge the new
  `go.mod`.
- A tag is optional. To give a module a version with a name, tag a commit of `main` with the folder of the module
  before the version: `modules/statemachine/v0.1.0`.
