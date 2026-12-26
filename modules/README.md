# Modules

Each folder here is a library with its own `go.mod`. It is a Go module of its own, not a package of the server.

| Module | Import | What it is |
| --- | --- | --- |
| [statemachine](statemachine/README.md) | `statemachine.t1d.nz` | The states of a thing and the moves between them, written in YAML |
| [levels](levels/README.md) | `levels.t1d.nz` | The levels that a number is in as it rises, written in YAML |
| [workflow](workflow/README.md) | `workflow.t1d.nz` | Workflows written in YAML, with steps that can be replayed |
| [sugarql](sugarql/README.md) | `sugarql.t1d.nz` | A query language for rules about values in time |
| [socketio](socketio/README.md) | `socketio.t1d.nz` | A Socket.IO and Engine.IO server and client |
| [flow](flow/README.md) | `flow.t1d.nz` | A script language for tests of an API, a socket and pages in a browser |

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

The import paths (`workflow.t1d.nz`) are names only. No server answers for them, so `go get` cannot download a module.
A different project gets a copy of the folder and tells Go where it is:

1. Put the folder in the project: copy it, or add this repository as a Git submodule.
2. Add the module to the `go.mod` of the project, with a `replace` line that gives its folder:

   ```
   require statemachine.t1d.nz v0.0.0

   replace statemachine.t1d.nz => ./third_party/nighttroop/modules/statemachine
   ```

3. For `workflow`, do the same for `statemachine`. Go does not use the `replace` line in the `go.mod` of `workflow`
   when a different project imports it.
4. Run `go mod tidy`.

The server uses the modules in the same way: see the `replace` lines in the `go.mod` at the root.
