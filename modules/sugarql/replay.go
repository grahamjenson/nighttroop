package sugarql

import (
	"slices"
	"time"
)

// This file replays rules over the history a series holds: when a rule was true, and what a change to a rule, or
// to the settings its variables are, would have changed. Nothing is kept between times, as an answer is of the
// series alone, so a replay asks exactly what a check asks.

// Period is a time a rule's answer was the same for: From when it started, To when it stopped, the first time it
// was another, or the end of the series
type Period struct {
	From, To time.Time
}

// runs calls a function with each time, of the series, that the answers of rules asked together are the same for,
// the oldest first
func (s *Series) runs(rules []Query, vars []Vars, each func(Period, []Truth)) {
	m := marks{}
	for n, rule := range rules {
		m.add(s.marks(rule, vars[n]), 0)
	}
	var was []Truth
	var since int64
	for _, point := range s.points(m, s.from, s.to) {
		is := make([]Truth, len(rules))
		for n, rule := range rules {
			is[n], _ = rule.eval(s, point, vars[n])
		}
		if was != nil && !slices.Equal(was, is) {
			each(Period{From: s.time(since), To: s.time(point)}, was)
		}
		if was == nil || !slices.Equal(was, is) {
			was, since = is, point
		}
	}
	if was != nil {
		each(Period{From: s.time(since), To: s.To()}, was)
	}
}

// Periods are the times a rule was True, the oldest first, each as long as it stayed True: when an alarm of the rule
// would have been active
func (s *Series) Periods(q Query, vars Vars) ([]Period, error) {
	if err := bound(s.Schema, vars, q); err != nil {
		return nil, err
	}
	var periods []Period
	s.runs([]Query{q}, []Vars{vars}, func(period Period, truth []Truth) {
		if truth[0] == True {
			periods = append(periods, period)
		}
	})
	return periods, s.err
}

// Change is a time for which a rule's answer would be another after a change: what it was Before, and what it is
// After
type Change struct {
	Period
	Before, After Truth
}

// Compare is what a change would have changed in the history the series holds: each time for which the rule before,
// asked with the variables before, and the rule after, with those after, answer differently, the oldest first. The
// rule can be the same and only the variables change, as a low of 75 for one of 70; or the rule can change.
func (s *Series) Compare(before Query, beforeVars Vars, after Query, afterVars Vars) ([]Change, error) {
	if err := bound(s.Schema, beforeVars, before); err != nil {
		return nil, err
	}
	if err := bound(s.Schema, afterVars, after); err != nil {
		return nil, err
	}
	var changes []Change
	s.runs([]Query{before, after}, []Vars{beforeVars, afterVars}, func(period Period, truth []Truth) {
		if truth[0] != truth[1] {
			changes = append(changes, Change{Period: period, Before: truth[0], After: truth[1]})
		}
	})
	return changes, s.err
}

// Renamed is a time whose first rule would be another after a change: the name it had Before and the name it has
// After, each "" with none
type Renamed struct {
	At            time.Time
	Before, After string
}

// Compare is what a change to rules would have changed at each of the times given, as the times of the records a
// reason is suggested for: each whose first rule that is True has another name after the change
func (r Rules) Compare(s *Series, at []time.Time, beforeVars Vars, after Rules, afterVars Vars) ([]Renamed, error) {
	var renamed []Renamed
	for _, t := range at {
		was, err := r.First(s, t, beforeVars)
		if err != nil {
			return nil, err
		}
		is, err := after.First(s, t, afterVars)
		if err != nil {
			return nil, err
		}
		if was != is {
			renamed = append(renamed, Renamed{At: t, Before: was, After: is})
		}
	}
	return renamed, nil
}
