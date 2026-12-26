package sitelife_test

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"nighttroop.t1d.nz/utils/sitelife"
)

// Each change is made only from the states of the site it is made from, and each workflow ends after its change
func TestChange(t *testing.T) {
	m, err := sitelife.Machine()
	require.NoError(t, err)
	from := map[string][]string{"disable": {"live"}, "enable": {"disabled"}, "archive": {"disabled"}, "close": {"live"},
		"restore": {"archived"}, "unused": {"live", "disabled"}}
	for event, states := range from {
		for _, state := range []string{"live", "disabled", "archived", "deleted"} {
			s, _, err := m.Start(sitelife.Site{State: state}, 0)
			require.NoError(t, err)
			s, _, err = m.Step(s, workflow.Input{At: 1, Event: event, Payload: sitelife.Event("alice")})
			require.NoError(t, err)
			if assert.Contains(t, []string{"done", "archiving", "restoring", "deleting", "refused"}, s.State) && s.State == "refused" {
				assert.NotContains(t, states, state, "%s of a site that is %s", event, state)
			} else {
				assert.Contains(t, states, state, "%s of a site that is %s", event, state)
			}
		}
	}
}

// The site's state machine is the one list of its states and moves: the column's CHECK has its states, each change of
// the site workflow makes one of its moves, and each query that moves a site's row from a state to another is one of its
// moves. A query that changes the state with no state in its WHERE is checked by its move in Go (db.MoveSite). A query
// that reads more than one state reads a trait's states.
func TestTheSitesStatesAreTheStateMachines(t *testing.T) {
	states := sitelife.States
	schema, err := os.ReadFile("../../data/sql/controldb/schema_gen.sql")
	require.NoError(t, err)
	check := regexp.MustCompile(`state TEXT NOT NULL CHECK \(state IN \(([^)]*)\)\)`).FindSubmatch(schema)
	require.NotNil(t, check)
	assert.ElementsMatch(t, slices.Collect(maps.Keys(states.States)), strings.Split(strings.ReplaceAll(string(check[1]), "'", ""), ", "))

	m, err := sitelife.Machine()
	require.NoError(t, err)
	for event, state := range m.Definition.States[m.Definition.Start].On {
		assert.NotEmpty(t, m.Definition.States[state].Move, "the workflow's change %s makes a move", event)
	}

	queries, err := os.ReadFile("../../data/sql/controldb/queries/sites.sql")
	require.NoError(t, err)
	// A comment can have a ";" in it, so only the names of the queries are kept of the comments
	queries = regexp.MustCompile(`(?m)^\s*--(?: name:)?.*$`).ReplaceAllFunc(queries, func(line []byte) []byte {
		if strings.Contains(string(line), "-- name:") {
			return line
		}
		return nil
	})
	moved := regexp.MustCompile(`(?s)-- name: (\w+)[^;]*?state = '(\w+)'[^;]*?WHERE[^;]*?state = '(\w+)'[^;]*;`)
	found := moved.FindAllSubmatch(queries, -1)
	require.Len(t, found, 3, "DisableSite, EnableSite and HydrateSite")
	for _, query := range found {
		name, to, from := string(query[1]), string(query[2]), string(query[3])
		if to == from {
			continue // a query of a state, not a move
		}
		_, err := states.Change(from, to)
		assert.NoError(t, err, "%s moves a site from %s to %s", name, from, to)
	}

	// A query that reads the sites in more than one state reads the states of a trait, as db_here's
	traits := map[string]string{}
	for trait := range states.Traits {
		traits[strings.Join(states.With(trait), ",")] = trait
	}
	lists := regexp.MustCompile(`state IN \(([^)]*)\)`).FindAllSubmatch(queries, -1)
	require.NotEmpty(t, lists)
	for _, list := range lists {
		names := strings.Split(strings.ReplaceAll(strings.ReplaceAll(string(list[1]), "'", ""), " ", ""), ",")
		slices.Sort(names)
		assert.Contains(t, traits, strings.Join(names, ","), "the states %s are a trait's", names)
	}
}
