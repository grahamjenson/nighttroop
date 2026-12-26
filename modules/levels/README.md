# Levels

`github.com/grahamjenson/nighttroop/modules/levels` reads sets of levels from YAML. A set of levels is a number that a program measures, and what is true
as the number rises: how full a disk is, or how many times a client failed. It runs nothing, and it writes nothing.
It imports only a YAML parser.

Use levels for a thing whose state is only how large a number is. Use a state machine
([statemachine](../statemachine/README.md)) for a thing that moves between states by rules.

## YAML

One file has one or more sets, each by its name:

```yaml
disk:
  description: How full the disk is
  measure: The used part of the disk, from 0 to 1
  traits:
    warn: Tell the operator
    read_only: Refuse each write
  levels:
    - name: ok
    - name: high
      at: 0.8
      traits: [warn]
    - name: full
      over: 0.95
      traits: [warn, read_only]
```

- A set has a `measure` (what the number is), `traits` (what can be true at a level) and `levels`, from the lowest up.
- A level starts at `at` (the number is this or more) or at `over` (the number is more than this). The first level
  has neither.
- A level lists each trait that is true at it. A trait of a lower level is not true at a higher level unless that
  level lists it also.

## Go

```go
//go:embed levels.yml
var yml []byte

var disk = levels.MustLoad(yml)["disk"]

level := disk.Level(0.9)            // "high"
if disk.Has(level, "read_only") { } // false
```

| Call | What it gives |
| --- | --- |
| `Load(yml)` | Each set of the file, by its name, or an error |
| `MustLoad(yml)` | The same, but it panics. Use it for a file that the program embeds and a test loads |
| `set.Level(number)` | The name of the level that the number is in |
| `set.Has(level, trait)` | If the trait is true at the level. Ask for a trait, not for a list of levels |
| `set.With(trait)` | The levels that have the trait |
| `set.Start(level)` | The number at which the level starts |
| `set.Mermaid()` | The set as a Mermaid flowchart, for a document |

- `Load` refuses a set with under two levels, a level that does not start above the level before it, a trait that
  the set does not have, and a trait that no level has.
- `Has` and `Start` panic on a level or a trait that the set does not have. Such a name is a mistake in the code, and
  a wrong name would else be false at each level.
- A number that is not a number (NaN) is in the first level.

[example_test.go](example_test.go) is this example, as a test.

## In Nighttroop

The sets of the server are in [utils/levels](../../utils/levels/README.md).
