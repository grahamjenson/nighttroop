package workflow_test

import (
	"fmt"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"github.com/grahamjenson/nighttroop/modules/workflow/examples"
)

// A program keeps the snapshot and the record of each step, sends the effects of the record, and steps the workflow
// again when an event comes or the time of its wait passes
func Example() {
	machine, err := workflow.Load(examples.YAML("email"), examples.EmailFuncs)
	if err != nil {
		panic(err)
	}

	// Start the workflow: its task sends a link, and it waits
	at := int64(1_000)
	snapshot, record, err := machine.Start(examples.Email{}, at)
	fmt.Println(snapshot.State, len(record.Effects), record.Effects[0].Name, err)

	// An event moves it
	snapshot, record, err = machine.Step(snapshot, workflow.Input{At: at + 60_000, Event: "verified"})
	fmt.Println(record.From, "->", snapshot.State, err)
	// Output:
	// waiting 1 email <nil>
	// waiting -> verified <nil>
}
