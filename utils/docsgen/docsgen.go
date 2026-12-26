// Package docsgen has the generators of docs/statemachines.md and docs/workflows.md. They are in the server's module,
// not in modules/statemachine and modules/workflow, as they read the server's Go and YAML, and go generate does not
// run in a module of its own
package docsgen

//go:generate go run ./statemachines
//go:generate go run ./workflows
