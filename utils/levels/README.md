# Levels

`utils/levels` is each set of levels of the server, written in one YAML file, [levels.yml](levels.yml). The library that
reads a set is its own Go module, [modules/levels](../../modules/levels/README.md). A set of
levels is a number that the server measures, and what the server does as the number rises: the size of a site's DB
against its limit, or a site's abuse score. It runs nothing, and it writes nothing.

[docs/levels.md](../../docs/levels.md) draws each set, with its levels and its traits. `go generate` writes it from
the YAML.

- Add each new set to `levels.yml`. Do not write a second file, and do not write a factor or a threshold in Go.
- A set has a `measure` (what the number is), `traits` (what can be true of a thing at a level) and `levels`, from
  the lowest up.
- A level starts at `at` (the number is this or more) or at `over` (the number is more than this). The first level
  has neither.
- A level lists each trait that is true at it. A trait of a lower level is not true at a higher level unless that
  level lists it also.
- `Load` refuses a set with under two levels, a level that does not start above the level before it, a trait that
  the set does not have, and a trait that no level has. The server does not start with such a file.

Use it to ask:

- `levels.Of(name)`: the set. Keep it in a var, as `controldb.StorageLevels`, so a wrong name stops the start.
- `Level(number)`: the level that the number is in.
- `Has(level, trait)`: is the trait true at the level? Ask for a trait, not for a list of levels.
- `With(trait)`: the levels that have the trait.
- `Start(level)`: the number at which the level starts.

Use a state machine ([modules/statemachine](../../modules/statemachine/README.md)) for a thing that moves between states by
rules. Use levels for a thing whose state is only how large a number is.
