// Package levels is each set of levels of the server, written in one YAML file (levels.yml): a number that the server
// measures, the levels that the number is in as it rises, and what is true of a thing at each level. It runs nothing:
// code gives a set its number, gets the level, and asks if the level has a trait, in place of a factor of its own.
// A state machine (modules/statemachine) is for a thing that moves between states by rules; a set of levels is for a
// thing whose state is only how large a number is.
package levels

//go:generate go run ./gen/docs

import (
	_ "embed"
	"fmt"
	"maps"
	"slices"

	"gopkg.in/yaml.v3"
)

//go:embed levels.yml
var yml []byte

// all is each set of levels of the server, by its name
var all = MustLoad(yml)

// Set is one set of levels as the YAML gives it: what it measures, its traits with what each is, and its levels from
// the lowest up
type Set struct {
	Name        string            `yaml:"-"`
	Description string            `yaml:"description"`
	Measure     string            `yaml:"measure"`
	Traits      map[string]string `yaml:"traits"`
	Levels      []Level           `yaml:"levels"`
}

// Level is one level of a set. It starts where the number is At or more, or is more than Over: it has one of them,
// but for the first level, which has neither. Traits are what is true of a thing at the level.
type Level struct {
	Name        string   `yaml:"name"`
	At          *float64 `yaml:"at"`
	Over        *float64 `yaml:"over"`
	Description string   `yaml:"description"`
	Traits      []string `yaml:"traits"`
}

// Of is the set of levels with the name. A set that levels.yml does not have is a mistake in the code that asks, so
// it panics, at the start as the caller keeps the set in a var.
func Of(name string) *Set {
	set, ok := all[name]
	if !ok {
		panic(fmt.Sprintf("levels: there is no set %q", name))
	}
	return set
}

// Names are the names of each set of the server, in order
func Names() []string { return slices.Sorted(maps.Keys(all)) }

// Load reads each set from YAML. It is an error if a set has under two levels, a level but the first does not have
// one of at and over, a level starts below the one before it, or a trait is not one of the set's or is at no level.
func Load(yml []byte) (map[string]*Set, error) {
	sets := map[string]*Set{}
	if err := yaml.Unmarshal(yml, &sets); err != nil {
		return nil, fmt.Errorf("levels: %w", err)
	}
	for name, set := range sets {
		set.Name = name
		if err := set.check(); err != nil {
			return nil, fmt.Errorf("levels %s: %w", name, err)
		}
	}
	return sets, nil
}

func (s *Set) check() error {
	if len(s.Levels) < 2 || s.Measure == "" {
		return fmt.Errorf("needs a measure and two levels or more")
	}
	names, had := map[string]bool{}, map[string]bool{}
	for i, level := range s.Levels {
		switch {
		case level.Name == "" || names[level.Name]:
			return fmt.Errorf("level %d needs a name that no other level has", i+1)
		case (i == 0) != (level.At == nil && level.Over == nil), level.At != nil && level.Over != nil:
			return fmt.Errorf("the first level has no at and no over, and each other level has one of them: see %s", level.Name)
		case i > 1 && level.start() < s.Levels[i-1].start(), i > 1 && level.start() == s.Levels[i-1].start() && (level.Over == nil || s.Levels[i-1].Over != nil):
			return fmt.Errorf("the level %s does not start above %s", level.Name, s.Levels[i-1].Name)
		}
		names[level.Name] = true
		for _, trait := range level.Traits {
			if _, ok := s.Traits[trait]; !ok {
				return fmt.Errorf("the level %s has the trait %q, which the set does not have", level.Name, trait)
			}
			had[trait] = true
		}
	}
	for _, trait := range slices.Sorted(maps.Keys(s.Traits)) {
		if !had[trait] {
			return fmt.Errorf("no level has the trait %s", trait)
		}
	}
	return nil
}

// MustLoad is Load of the sets that the binary embeds, which a test loads, so it cannot fail at a start
func MustLoad(yml []byte) map[string]*Set {
	sets, err := Load(yml)
	if err != nil {
		panic(err)
	}
	return sets
}

// start is the number at which the level starts, 0 for the first level
func (l Level) start() float64 {
	if l.At != nil {
		return *l.At
	} else if l.Over != nil {
		return *l.Over
	}
	return 0
}

// reached is whether the number is in the level or above it
func (l Level) reached(value float64) bool {
	return (l.At != nil && value >= *l.At) || (l.Over != nil && value > *l.Over)
}

// Level is the name of the level that the number is in: the highest that it reaches. A number that is not a number
// is in the first level.
func (s *Set) Level(value float64) string {
	for i := len(s.Levels) - 1; i > 0; i-- {
		if s.Levels[i].reached(value) {
			return s.Levels[i].Name
		}
	}
	return s.Levels[0].Name
}

// Start is the number at which the level starts. A level that the set does not have is a mistake in the code that
// asks, so it panics.
func (s *Set) Start(level string) float64 { return s.level(level).start() }

// Has is whether a thing at the level has the trait. A trait or a level that the set does not have is a mistake in
// the code that asks, as a misspelled one, which would else be false at each level, so it panics.
func (s *Set) Has(level, trait string) bool {
	if _, ok := s.Traits[trait]; !ok {
		panic(fmt.Sprintf("levels %s: there is no trait %q", s.Name, trait))
	}
	return slices.Contains(s.level(level).Traits, trait)
}

// With are the names of the levels that have the trait, from the lowest up
func (s *Set) With(trait string) []string {
	var names []string
	for _, level := range s.Levels {
		if slices.Contains(level.Traits, trait) {
			names = append(names, level.Name)
		}
	}
	return names
}

func (s *Set) level(name string) Level {
	i := slices.IndexFunc(s.Levels, func(l Level) bool { return l.Name == name })
	if i < 0 {
		panic(fmt.Sprintf("levels %s: there is no level %q", s.Name, name))
	}
	return s.Levels[i]
}
