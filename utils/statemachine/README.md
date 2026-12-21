# State machines

`utils/statemachine` is the states that a thing can be in, and the moves between them, written in YAML. It is a
layer of rules. It runs nothing, and it writes nothing.

[docs/state_machines.md](../../docs/state_machines.md) draws each state machine of the server, with its states and
its moves. `go generate` writes it from the YAML: add a new machine to `gen/docs/main.go`.

- Use it to ask:
  - `Can(state, move)`: is the move allowed from the state? If not, the error is a `*MoveError` that wraps
    `ErrNotAllowed`, and says why.
  - `Move(state, move)`: the state that the move goes to.
  - `MovesFrom(state)`: the moves allowed from the state.
  - `Change(from, to)`: the move that a proposed change of state is, as a write or a request gives it.
  - `Has(state, trait)`: is the trait true of a thing in the state? Ask for a trait, not for a list of states.
- The code that makes a move asks the machine first, then writes the new state itself.
- Attach a machine to a struct with a method that gives it the struct's state, as `controlmodels.Site.Can` does.

## State machines and workflows

- A workflow (`utils/workflow`) does work in order, in the background: it waits, tries again, and records what it did.
- A state machine is the rules of a thing's states. A workflow that moves a thing asks its state machine if the move
  is allowed.
- A workflow names its thing's state machine (`machine: site`), and each state that makes a move names it
  (`move: close`). The workflow asks the machine before it runs the state's task, and refuses a move the machine does
  not allow ([utils/workflow](../workflow/README.md)).
- The site's state machine is `utils/sitelife/site_states.yaml`. The site workflow (`utils/sitelife/site.yaml`) does
  each of its moves.

## YAML

```yaml
name: door
description: A door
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

- A move has the states it is allowed from (`from`), and the state it goes to (`to`).
- `Load` refuses a machine with no name, states or moves, a move that names a state the machine does not have, a
  move from no state, and a state that no move is from or to.
