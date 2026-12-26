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

- A version of a module is a Git tag with the folder of the module before the version: `modules/statemachine/v0.1.0`.
  Go finds only tags of this form for a module in a folder.
- Without a tag, `@latest` gives the newest commit of the default branch.
- `workflow` requires `statemachine` at a version, so `statemachine` must have its tag before a different project can
  get `workflow`.

## Versions

- To release a module, tag a commit of `main`: `git tag modules/<name>/v0.<minor>.<patch>`, then push the tag.
- Change the minor number for a change that breaks the API, while the major number is 0.
- When `statemachine` gets a new tag that `workflow` needs, change the version in `modules/workflow/go.mod`, then
  tag `workflow`.
- The server does not use the tags. Its `go.mod` has a `replace` line for each module, so it always builds the code
  of the folder. The `go.mod` of `workflow` has one for `statemachine` in the same way. Go does not use a `replace`
  line of a module that a different project imports.
