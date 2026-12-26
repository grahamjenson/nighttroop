// Package examples are workflows written for the workflow package: an alarm that snoozes and escalates, a connector
// that backs off, and an email to verify, which ends. z_diagrams.md draws each.
package examples

import (
	"embed"

	"github.com/grahamjenson/nighttroop/modules/workflow"
)

//go:embed *.yaml
var files embed.FS

// YAML is an example's YAML
func YAML(name string) []byte {
	b, err := files.ReadFile(name + ".yaml")
	if err != nil {
		panic(err)
	}
	return b
}

// AlarmMachine, ConnectorMachine and EmailMachine are the examples with their Go tasks
func AlarmMachine() (*workflow.Machine[Alarm], error) {
	return workflow.Load(YAML("alarm"), AlarmFuncs)
}

func ConnectorMachine() (*workflow.Machine[Connector], error) {
	return workflow.Load(YAML("connector"), ConnectorFuncs)
}

func EmailMachine() (*workflow.Machine[Email], error) {
	return workflow.Load(YAML("email"), EmailFuncs)
}
