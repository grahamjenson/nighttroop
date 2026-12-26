package sugarql_test

import (
	"fmt"
	"time"

	"github.com/grahamjenson/nighttroop/modules/sugarql"
)

var now = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

// A rule of the metrics that come with the language
func Example() {
	rule := sugarql.MustParse("glucose < 70 and no carbs in last 15m")

	s := sugarql.New(now.Add(-time.Hour), now, time.UTC)
	s.Add(sugarql.GlucoseReading, now.Add(-2*time.Minute), 64)
	answer, err := s.Ask(rule, now, nil)
	fmt.Println(answer.Truth, err)

	s.Add(sugarql.Carbs, now.Add(-5*time.Minute), 15)
	answer, err = s.Ask(rule, now, nil)
	fmt.Println(answer.Truth, err)
	// Output:
	// true <nil>
	// false <nil>
}

// A rule of the metrics of a different program
func Example_schema() {
	s := sugarql.New(now.Add(-time.Hour), now, time.UTC)
	s.Schema = sugarql.Schema{
		"temperature": {Kind: sugarql.State, Hold: 10 * time.Minute},
		"door_opened": {Kind: sugarql.Event},
	}
	s.Set("temperature", now, 31)
	hot, err := s.Now(sugarql.MustParse("temperature > 30 and no door_opened in last 1h"), nil)
	fmt.Println(hot, err)

	_, issues := sugarql.Validate("humidity > 50", sugarql.Check{Metrics: s.Schema})
	fmt.Println(len(issues))
	// Output:
	// true <nil>
	// 1
}
