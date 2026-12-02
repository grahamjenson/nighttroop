package sugarql

import "time"

// This file replays rules over the history a series holds: when a rule was true, and what a change to a rule, or
// to the settings its variables are, would have changed. Nothing is kept between buckets, as an answer is of the
// series alone, so a replay asks exactly what a check asks.

// Period is a time a rule's answer was the same for: from when its first bucket starts to when its last ends
type Period struct {
	From, To time.Time
}

// Periods are the times a rule was True, the oldest first, each as long as it stayed True: when an alarm of the rule
// would have been active
func (s *Series) Periods(q Query, vars Vars) ([]Period, error) {
	if err := bound(s.Schema, vars, q); err != nil {
		return nil, err
	}
	var periods []Period
	for i := range s.buckets {
		if truth, _ := q.eval(s, i, vars); truth != True {
			continue
		}
		if n := len(periods); n > 0 && periods[n-1].To.Equal(s.Time(i)) {
			periods[n-1].To = s.Time(i + 1)
		} else {
			periods = append(periods, Period{From: s.Time(i), To: s.Time(i + 1)})
		}
	}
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
	for i := range s.buckets {
		was, _ := before.eval(s, i, beforeVars)
		is, _ := after.eval(s, i, afterVars)
		if was == is {
			continue
		}
		if n := len(changes); n > 0 && changes[n-1].To.Equal(s.Time(i)) && changes[n-1].Before == was && changes[n-1].After == is {
			changes[n-1].To = s.Time(i + 1)
		} else {
			changes = append(changes, Change{Period: Period{From: s.Time(i), To: s.Time(i + 1)}, Before: was, After: is})
		}
	}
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
