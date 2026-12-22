// Package statemachine is the states a thing can be in and the moves between them, written in YAML. It runs nothing:
// it says if a move or a change of state is allowed, what moves a state has, and what a state is. The code that makes
// a move asks it first, and writes the new state itself. A workflow (utils/workflow) is how a move is done in order,
// in the background; a state machine is the rules of the moves.
package statemachine

//go:generate go run ./gen/docs

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"gopkg.in/yaml.v3"
)

// Machine is a state machine as its YAML gives it. Each move has a name, the states it is allowed from, and the state
// it goes to. A state has traits: what is true of a thing in it, which code asks for in place of a list of states.
// Traits are each trait, with what it is: a state has only these. Start is the state a new thing is in, and from which
// the moves reach each state.
type Machine struct {
	Name        string            `yaml:"name"`
	Description string            `yaml:"description"`
	Start       string            `yaml:"start"`
	Traits      map[string]string `yaml:"traits"`
	States      map[string]State  `yaml:"states"`
	Moves       map[string]Move   `yaml:"moves"`
}

// State is one state of a machine: what it is, and its traits
type State struct {
	Description string   `yaml:"description"`
	Traits      []string `yaml:"traits"`
}

// Move is one move of a machine: what it does, the states it is allowed from, and the state it goes to
type Move struct {
	Description string   `yaml:"description"`
	From        []string `yaml:"from"`
	To          string   `yaml:"to"`
}

// ErrNotAllowed is a move or a change of state that the machine does not allow. A MoveError wraps it.
var ErrNotAllowed = errors.New("not allowed")

// MoveError is a move, or a change of state, that the machine does not allow from a state
type MoveError struct {
	Machine, State, Move, To string
}

func (e *MoveError) Error() string {
	switch {
	case e.Move == "":
		return fmt.Sprintf("%s: no move from %s to %s", e.Machine, e.State, e.To)
	case e.To == "":
		return fmt.Sprintf("%s: there is no move %s", e.Machine, e.Move)
	}
	return fmt.Sprintf("%s: %s is not allowed from %s", e.Machine, e.Move, e.State)
}

func (e *MoveError) Unwrap() error { return ErrNotAllowed }

// Load reads a machine from YAML, and is an error if a move names a state it does not have, a state is in no move or
// cannot be reached from the start, or a state has a trait that the machine does not have
func Load(yml []byte) (*Machine, error) {
	m := &Machine{}
	if err := yaml.Unmarshal(yml, m); err != nil {
		return nil, fmt.Errorf("state machine: %w", err)
	}
	if m.Name == "" || len(m.States) == 0 || len(m.Moves) == 0 {
		return nil, fmt.Errorf("state machine %q: needs a name, states and moves", m.Name)
	} else if _, ok := m.States[m.Start]; !ok {
		return nil, fmt.Errorf("state machine %s: its start %q is not one of its states", m.Name, m.Start)
	}
	used := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(m.Moves)) {
		move := m.Moves[name]
		if len(move.From) == 0 {
			return nil, fmt.Errorf("state machine %s: move %s is from no state", m.Name, name)
		}
		for _, state := range append(slices.Clone(move.From), move.To) {
			if _, ok := m.States[state]; !ok {
				return nil, fmt.Errorf("state machine %s: move %s names the state %q, which it does not have", m.Name, name, state)
			}
			used[state] = true
		}
	}
	had := map[string]bool{}
	for _, state := range slices.Sorted(maps.Keys(m.States)) {
		if !used[state] {
			return nil, fmt.Errorf("state machine %s: no move is from or to the state %s", m.Name, state)
		}
		for _, trait := range m.States[state].Traits {
			if _, ok := m.Traits[trait]; !ok {
				return nil, fmt.Errorf("state machine %s: the state %s has the trait %q, which the machine does not have", m.Name, state, trait)
			}
			had[trait] = true
		}
	}
	for _, trait := range slices.Sorted(maps.Keys(m.Traits)) {
		if !had[trait] {
			return nil, fmt.Errorf("state machine %s: no state has the trait %s", m.Name, trait)
		}
	}
	reached, next := map[string]bool{m.Start: true}, []string{m.Start}
	for ; len(next) > 0; next = next[1:] {
		for _, move := range m.MovesFrom(next[0]) {
			if to := m.Moves[move].To; !reached[to] {
				reached[to], next = true, append(next, to)
			}
		}
	}
	for _, state := range slices.Sorted(maps.Keys(m.States)) {
		if !reached[state] {
			return nil, fmt.Errorf("state machine %s: no moves reach the state %s from its start %s", m.Name, state, m.Start)
		}
	}
	return m, nil
}

// MustLoad is Load of a machine that the binary embeds, which a test loads, so it cannot fail at a start
func MustLoad(yml []byte) *Machine {
	m, err := Load(yml)
	if err != nil {
		panic(err)
	}
	return m
}

// Can is nil if the move is allowed from the state, else a MoveError
func (m *Machine) Can(state, move string) error {
	_, err := m.Move(state, move)
	return err
}

// Move is the state that the move goes to from the state, or a MoveError if it is not allowed from it
func (m *Machine) Move(state, move string) (string, error) {
	def, ok := m.Moves[move]
	if !ok {
		return "", &MoveError{Machine: m.Name, State: state, Move: move}
	} else if !slices.Contains(def.From, state) {
		return "", &MoveError{Machine: m.Name, State: state, Move: move, To: def.To}
	}
	return def.To, nil
}

// MovesFrom are the moves allowed from the state, by name
func (m *Machine) MovesFrom(state string) []string {
	var moves []string
	for _, name := range slices.Sorted(maps.Keys(m.Moves)) {
		if slices.Contains(m.Moves[name].From, state) {
			moves = append(moves, name)
		}
	}
	return moves
}

// Change is the move that changes from one state to another, as a write proposes it, the first by name if more than
// one does, or a MoveError if none does
func (m *Machine) Change(from, to string) (string, error) {
	for _, name := range m.MovesFrom(from) {
		if m.Moves[name].To == to {
			return name, nil
		}
	}
	return "", &MoveError{Machine: m.Name, State: from, To: to}
}

// Has is whether a thing in the state has the trait. A trait that the machine does not have is a mistake in the code
// that asks, as a misspelled one, which would else be false for each state, so it panics.
func (m *Machine) Has(state, trait string) bool {
	if _, ok := m.Traits[trait]; !ok {
		panic(fmt.Sprintf("state machine %s: there is no trait %q", m.Name, trait))
	}
	return slices.Contains(m.States[state].Traits, trait)
}

// With are the states that have the trait, by name
func (m *Machine) With(trait string) []string {
	var states []string
	for _, name := range slices.Sorted(maps.Keys(m.States)) {
		if m.Has(name, trait) {
			states = append(states, name)
		}
	}
	return states
}
