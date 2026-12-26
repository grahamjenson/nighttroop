# Levels

`levels.t1d.nz` reads sets of levels from YAML. A set of levels is a number that a program measures, and what is true
as the number rises. It runs nothing, and it writes nothing. It is its own Go module, and it imports no code of the
server.

- A set has a `measure` (what the number is), `traits` (what can be true of a thing at a level) and `levels`, from
  the lowest up.
- A level starts at `at` (the number is this or more) or at `over` (the number is more than this). The first level
  has neither.
- A level lists each trait that is true at it.
- `Load` reads each set of a YAML file. It refuses a set with under two levels, a level that does not start above the
  level before it, a trait that the set does not have, and a trait that no level has.
- `Level(number)`, `Has(level, trait)`, `With(trait)` and `Start(level)` ask a set. `Mermaid()` draws it.

The sets of the server are in [utils/levels](../../utils/levels/README.md).
