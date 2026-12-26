# State machines

`github.com/grahamjenson/nighttroop/modules/statemachine` is the states that a thing can be in, and the moves between them, written in YAML. It is a
layer of rules. It runs nothing, and it writes nothing: the code that makes a move asks the machine first, then writes
the new state itself. It imports only a YAML parser.

Use a state machine for a thing that moves between states by rules. Use levels ([levels](../levels/README.md)) for a
thing whose state is only how large a number is. Use a workflow ([workflow](../workflow/README.md)) to do the work of
a move in order, in the background.

## YAML

```yaml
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
```

- `start` is the state that a new thing is in. Go that makes a thing with no state gives it `Start`.
- A move has the states it is allowed from (`from`), and the state it goes to (`to`).
- A trait is declared in `traits`, with what it is. A state has only declared traits, and each declared trait is on a
  state. `Has` panics on a trait that is not declared, as a misspelled trait would else be false for each state.
  `With(trait)` gives the states that have it.
- `Load` refuses a machine with no name, start, states or moves, a move that names a state the machine does not have, a
  move from no state, a state that no move is from or to, a state that the moves do not reach from the start, and a
  trait that is not declared or that no state has.

## Go

```go
//go:embed door_states.yaml
var yml []byte

var door = statemachine.MustLoad(yml)

state := door.Start                      // "shut"
state, err := door.Move(state, "open")   // "open", nil
err = door.Can(state, "open")            // a *MoveError that wraps ErrNotAllowed
if door.Has(state, "passable") { }       // true
```

| Call | What it gives |
| --- | --- |
| `Load(yml)` | The machine, or an error |
| `MustLoad(yml)` | The same, but it panics. Use it for a file that the program embeds and a test loads |
| `Can(state, move)` | `nil` if the move is allowed from the state. If not, a `*MoveError` that wraps `ErrNotAllowed` and says why |
| `Move(state, move)` | The state that the move goes to |
| `MovesFrom(state)` | The moves allowed from the state |
| `Change(from, to)` | The move that a proposed change of state is, as a write or a request gives it |
| `Has(state, trait)` | If the trait is true of a thing in the state |
| `With(trait)` | The states that have the trait |
| `Mermaid()` | The machine as a Mermaid state diagram, for a document |

- Attach a machine to a struct with a method that gives it the state of the struct: `func (d Door) Can(move string)
  error { return door.Can(d.State, move) }`.
- Do not compare a state with the name of a state to know what a thing can do. Ask the machine: `Has` for a trait,
  `Can` for a move. Then a new state needs a change to the YAML only.

[example_test.go](example_test.go) is this example, as a test.

## In Nighttroop

[docs/state_machines.md](../../docs/state_machines.md) draws each state machine of the server, with its states and
its moves. `go generate` writes it from the YAML (`utils/docsgen/statemachines`).

- Name a machine's YAML `<thing>_states.yaml`, and embed it in a Go file beside it with `//go:embed`. The generator
  finds each such file. It fails on a file that `Load` refuses, or that no Go file beside it embeds.
- The table of moves says the workflow states that make each move, from each workflow YAML that names the machine
  (`machine:` and `move:`). It fails if a workflow names a machine that no file is.
- It also links each call in the server's Go that asks a machine for a move by its name: `Can` or `Move` of the
  machine's variable (the one `MustLoad` makes from its YAML) with the move as text, or a function or method that
  passes its argument to one, as `controlmodels.Site.Can`. It fails on a call that names a move the machine does not
  have. A move with no link is one that Go makes without asking for it by name, as `alarms.Step` asks by `Change`.
  A call in the Go that templ generates links to the same call in its `.templ` file.
- In the same way, the table of traits links each call that asks for a trait by its name: `Has` or `With`. It fails on
  a call that names a trait the machine does not have. At run time, `Has` panics on such a trait.
- The methods that ask a machine are, for example, `alarms.State.Heard`, `controlmodels.Site.Served` and
  `controlmodels.Site.Can`.

### State machines and workflows

- A workflow (`modules/workflow`) does work in order, in the background: it waits, tries again, and records what it did.
- A state machine is the rules of a thing's states. A workflow that moves a thing asks its state machine if the move
  is allowed.
- A workflow names its thing's state machine (`machine: site`), and each state that makes a move names it
  (`move: close`). The workflow asks the machine before it runs the state's task, and refuses a move the machine does
  not allow ([modules/workflow](../workflow/README.md)).
- The site's state machine is `utils/sitelife/site_states.yaml`. The site workflow (`utils/sitelife/site.yaml`) does
  each of its moves.
- The alarming workflow keeps many machines, one alarm and one snooze of each alarm type, so it names no machine.
  Its task `check` moves them by `alarms.Step`, which asks `alarms.Alarms` and `alarms.Snoozes` for each move.
