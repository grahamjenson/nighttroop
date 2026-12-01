package buckets

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The ways to ask a rule, for a test that gives every variable a value and loads without error

func isAt(t testing.TB, s *Series, q Query, at time.Time, vars Vars) bool {
	is, err := s.At(q, at, vars)
	require.NoError(t, err)
	return is
}

func isNow(t testing.TB, s *Series, q Query, vars Vars) bool {
	is, err := s.Now(q, vars)
	require.NoError(t, err)
	return is
}

func where(t testing.TB, s *Series, q Query, vars Vars) []time.Time {
	times, err := s.Where(q, vars)
	require.NoError(t, err)
	return times
}

func matchesOf(t testing.TB, s *Series, q Query, vars Vars) []Match {
	matches, err := s.Matches(q, vars)
	require.NoError(t, err)
	return matches
}

func periods(t testing.TB, s *Series, q Query, vars Vars) []Period {
	periods, err := s.Periods(q, vars)
	require.NoError(t, err)
	return periods
}

func changes(t testing.TB, s *Series, before Query, beforeVars Vars, after Query, afterVars Vars) []Change {
	changes, err := s.Compare(before, beforeVars, after, afterVars)
	require.NoError(t, err)
	return changes
}

func first(t testing.TB, rules Rules, s *Series, at time.Time, vars Vars) string {
	name, err := rules.First(s, at, vars)
	require.NoError(t, err)
	return name
}

func renames(t testing.TB, rules Rules, s *Series, at []time.Time, beforeVars Vars, after Rules, afterVars Vars) []Renamed {
	renamed, err := rules.Compare(s, at, beforeVars, after, afterVars)
	require.NoError(t, err)
	return renamed
}
