package statemachine_test

import (
	"errors"
	"fmt"

	"github.com/grahamjenson/nighttroop/modules/statemachine"
)

const doorYAML = `
name: door
description: A door
start: shut
traits:
  passable: People can go through
states:
  open:
    description: People can go through
    traits: [passable]
  shut: {}
moves:
  shut:
    description: Shut the door
    from: [open]
    to: shut
  open:
    from: [shut]
    to: open
`

func Example() {
	door := statemachine.MustLoad([]byte(doorYAML))

	state := door.Start
	fmt.Println(state, door.Has(state, "passable"), door.MovesFrom(state))

	state, err := door.Move(state, "open")
	fmt.Println(state, err, door.Has(state, "passable"))

	err = door.Can(state, "open")
	fmt.Println(err, errors.Is(err, statemachine.ErrNotAllowed))
	// Output:
	// shut false [open]
	// open <nil> true
	// door: open is not allowed from open true
}
